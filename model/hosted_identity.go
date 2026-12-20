package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	HostedSignupPurpose   = "hosted_signup"
	microsoftProvider     = "login.microsoftonline.com"
	telegramLoginProvider = "oauth.telegram.org"
)

// For these providers the issuer-scoped claim is the sole ownership record.
// The legacy Telegram profile ID belongs to a separate identity namespace.
func digestProvider(slug string) string {
	switch slug {
	case "microsoft":
		return microsoftProvider
	case "telegram-login":
		return telegramLoginProvider
	}
	return ""
}

// HostedDigestBindings reads all claim-only links in one query. These
// subjects are for server-side checks; expose only the binding flags.
func HostedDigestBindings(tx *gorm.DB, userID int) (map[string]string, error) {
	var claims []ExternalIdentityClaim
	err := tx.Select("provider", "subject").Where("user_id = ? AND provider IN ?", userID, []string{microsoftProvider, telegramLoginProvider}).Find(&claims).Error
	if err != nil {
		return nil, err
	}
	bindings := make(map[string]string, len(claims))
	for _, claim := range claims {
		var slug string
		switch claim.Provider {
		case microsoftProvider:
			slug = "microsoft"
		case telegramLoginProvider:
			slug = "telegram-login"
		default:
			return nil, ErrAuthFlowInvalid
		}
		_, key, err := hostedKey(slug, claim.Subject)
		if err != nil {
			return nil, err
		}
		bindings[slug] = key
	}
	return bindings, nil
}

// The Google issuer is pinned by the token verifier. Namespace our claims
// separately from generic OIDC, even if an existing profile has an oidc_id.
func hostedKey(slug, subject string) (string, string, error) {
	if subject == "" || len(subject) > 255 {
		return "", "", ErrAuthFlowInvalid
	}
	if provider := digestProvider(slug); provider != "" {
		if digest, err := hex.DecodeString(subject); err != nil || len(digest) != sha256.Size {
			return "", "", ErrAuthFlowInvalid
		}
		return provider, subject, nil
	}
	sum := sha256.Sum256([]byte(subject))
	switch slug {
	case "oidc":
		return "accounts.google.com", hex.EncodeToString(sum[:]), nil
	case "github":
		return "github.com", hex.EncodeToString(sum[:]), nil
	}
	return "", "", ErrAuthFlowInvalid
}

func HostedAccount(slug, subject, intent string) (*User, error) {
	provider, key, err := hostedKey(slug, subject)
	if err != nil {
		return nil, err
	}
	// Read ownership and the matching authentication version from one
	// snapshot. An unlink between two queries must not authorize a new session.
	owner := DB.Model(&ExternalIdentityClaim{}).Select("user_id").Where("provider = ? AND subject = ?", provider, key)
	var user User
	err = DB.Where("id = (?)", owner).Take(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	adminGitHubLogin := user.Role == common.RoleAdminUser && slug == "github" && intent == AuthFlowIntentLogin
	if user.Status != common.UserStatusEnabled || (user.Role != common.RoleCommonUser && !adminGitHubLogin) ||
		(slug == "oidc" && user.OidcId != subject) || (slug == "github" && user.GitHubId != subject) {
		return nil, ErrAccountBindingChanged
	}
	return &user, nil
}

func claimHosted(tx *gorm.DB, user *User, slug, subject string) error {
	provider, key, err := hostedKey(slug, subject)
	if err != nil {
		return err
	}
	if user.Role != common.RoleCommonUser || user.Status != common.UserStatusEnabled {
		return ErrAccountBindingChanged
	}
	if digestProvider(slug) != "" {
		old, err := HostedDigestBindings(tx, user.Id)
		if err != nil {
			return err
		}
		if old[slug] != "" {
			return ErrAccountBindingChanged
		}
		return ClaimExternalIdentityWithTx(tx, provider, key, user.Id)
	}
	column, old := "github_id", user.GitHubId
	if slug == "oidc" {
		column, old = "oidc_id", user.OidcId
	}
	if old != "" {
		return ErrAccountBindingChanged
	}
	if err = ClaimExternalIdentityWithTx(tx, provider, key, user.Id); err != nil {
		return err
	}
	var count int64
	if err = tx.Model(&User{}).Where(column+" = ?", subject).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return ErrExternalIdentityAlreadyClaimed
	}
	if err = tx.Model(&User{}).Where("id = ?", user.Id).Update(column, subject).Error; err != nil {
		return err
	}
	if slug == "oidc" {
		user.OidcId = subject
	} else {
		user.GitHubId = subject
	}
	return nil
}

func BindHostedIdentity(identity AuthSessionIdentity, slug, subject string) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
			return err
		}
		var user User
		if err := tx.First(&user, identity.UserID).Error; err != nil {
			return err
		}
		if err := checkEmailClaim(tx, &user); err != nil {
			return err
		}
		return claimHosted(tx, &user, slug, subject)
	})
}

// The mailbox challenge (when required), pending provider proof, new user,
// and both identity claims commit together or not at all.
func CreateHostedAccount(tx *gorm.DB, token string, pending *AuthFlow, subject, email, password string, inviter int) (*User, error) {
	if pending == nil || token == "" || pending.Purpose != HostedSignupPurpose || !common.EmailSignupOpen() {
		return nil, ErrAuthFlowInvalid
	}
	flow, err := consumeAuthFlowWithTx(tx, token, AuthFlowMatch{Purpose: HostedSignupPurpose, Provider: pending.Provider, Intent: EmailSignup})
	if err != nil || flow.Id != pending.Id || flow.Payload != pending.Payload {
		return nil, ErrAuthFlowInvalid
	}
	if password != "" {
		if err = common.ValidateEmailAccountPassword(password); err != nil {
			return nil, err
		}
	}
	user, err := insertVerifiedAccount(tx, email, password, inviter)
	if err != nil {
		return nil, err
	}
	if err = claimHosted(tx, user, pending.Provider, subject); err != nil {
		return nil, err
	}
	return user, nil
}

// Verify legacy columns against their corresponding claims before treating
// another login method as usable. A stale ID cannot protect against lockout.
func hostedBinding(tx *gorm.DB, user *User, slug string) (ExternalIdentityClaim, error) {
	var claim ExternalIdentityClaim
	if provider := digestProvider(slug); provider != "" {
		claim.Provider = provider
		bindings, err := HostedDigestBindings(tx, user.Id)
		claim.Subject = bindings[slug]
		return claim, err
	}
	var subject string
	switch slug {
	case "github":
		subject = user.GitHubId
	case "oidc":
		subject = user.OidcId
	default:
		return claim, ErrAccountBindingChanged
	}
	if subject == "" {
		return claim, nil
	}
	provider, key, err := hostedKey(slug, subject)
	if err != nil {
		return claim, err
	}
	err = tx.Where("provider = ? AND subject = ? AND user_id = ?", provider, key, user.Id).Take(&claim).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return claim, nil
	}
	return claim, err
}

func unlinkHosted(tx *gorm.DB, userID int, slug string, enabled []string) error {
	var user User
	if err := lockForUpdate(tx).First(&user, userID).Error; err != nil {
		return err
	}
	claim, err := hostedBinding(tx, &user, slug)
	if err != nil {
		return err
	}
	if claim.Subject == "" {
		return ErrAccountBindingChanged
	}
	available := common.PasswordLoginEnabled && user.Password != "" && checkEmailClaim(tx, &user) == nil
	if !available {
		for _, other := range enabled {
			if other == slug {
				continue
			}
			alt, err := hostedBinding(tx, &user, other)
			if err != nil {
				return err
			}
			if alt.Subject != "" {
				available = true
				break
			}
		}
	}
	if !available {
		return ErrLastLoginMethod
	}
	result := tx.Where("provider = ? AND subject = ? AND user_id = ?", claim.Provider, claim.Subject, userID).Delete(&ExternalIdentityClaim{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrAccountBindingChanged
	}
	if _, err = IncrementUserAuthVersionWithTx(tx, userID); err != nil {
		return err
	}
	if digestProvider(slug) != "" {
		return nil
	}
	column := "github_id"
	if slug == "oidc" {
		column = "oidc_id"
	}
	return tx.Model(&User{}).Where("id = ?", userID).Update(column, "").Error
}

func UnlinkHostedIdentity(identity AuthSessionIdentity, slug string, enabled []string) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
			return err
		}
		return unlinkHosted(tx, identity.UserID, slug, enabled)
	})
}
