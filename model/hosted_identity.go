package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const HostedSignupPurpose = "hosted_signup"

// The Google issuer is pinned by the token verifier. Namespace our claims
// separately from generic OIDC, even if an existing profile has an oidc_id.
func hostedKey(slug, subject string) (string, string, error) {
	if subject == "" || len(subject) > 255 {
		return "", "", ErrAuthFlowInvalid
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

func HostedAccount(slug, subject string) (*User, error) {
	provider, key, err := hostedKey(slug, subject)
	if err != nil {
		return nil, err
	}
	var claim ExternalIdentityClaim
	err = DB.Where("provider = ? AND subject = ?", provider, key).Take(&claim).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var user User
	if err = DB.First(&user, claim.UserId).Error; err != nil {
		return nil, err
	}
	if user.Status != common.UserStatusEnabled || user.Role != common.RoleCommonUser ||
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

func unlinkHosted(tx *gorm.DB, userID int, slug string, otherEnabled bool) error {
	var user User
	if err := lockForUpdate(tx).First(&user, userID).Error; err != nil {
		return err
	}
	column, subject, other, otherSlug := "github_id", user.GitHubId, user.OidcId, "oidc"
	if slug == "oidc" {
		column, subject, other, otherSlug = "oidc_id", user.OidcId, user.GitHubId, "github"
	}
	provider, key, err := hostedKey(slug, subject)
	if err != nil {
		return ErrAccountBindingChanged
	}
	password := common.PasswordLoginEnabled && user.Password != "" && checkEmailClaim(tx, &user) == nil
	if !password {
		if !otherEnabled || other == "" {
			return ErrLastLoginMethod
		}
		otherProvider, otherKey, err := hostedKey(otherSlug, other)
		if err != nil {
			return err
		}
		var count int64
		if err = tx.Model(&ExternalIdentityClaim{}).Where("provider = ? AND subject = ? AND user_id = ?", otherProvider, otherKey, userID).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return ErrLastLoginMethod
		}
	}
	result := tx.Where("provider = ? AND subject = ? AND user_id = ?", provider, key, userID).Delete(&ExternalIdentityClaim{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrAccountBindingChanged
	}
	if _, err = IncrementUserAuthVersionWithTx(tx, userID); err != nil {
		return err
	}
	return tx.Model(&User{}).Where("id = ?", userID).Update(column, "").Error
}

func UnlinkHostedIdentity(identity AuthSessionIdentity, slug string, otherEnabled bool) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
			return err
		}
		return unlinkHosted(tx, identity.UserID, slug, otherEnabled)
	})
}
