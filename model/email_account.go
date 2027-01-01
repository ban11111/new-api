package model

import (
	"errors"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

const verifiedEmailProvider = "verified_email"

// Only completed email challenges may call this. Administrative edits to
// users.email alone cannot turn an arbitrary address into a recovery factor.
func ClaimVerifiedEmail(tx *gorm.DB, id int, email string) error {
	return ClaimExternalIdentityWithTx(tx, verifiedEmailProvider, common.GenerateHMACWithKey([]byte(common.StorageKey()), "verified-email:"+NormalizeEmail(email)), id)
}

func verifyEmailOwner(tx *gorm.DB, email string, identity AuthSessionIdentity) error {
	var user User
	if err := lockForUpdate(tx).First(&user, identity.UserID).Error; err != nil {
		return err
	}
	if user.AuthVersion != identity.UserAuthVersion || user.Role != common.RoleCommonUser ||
		user.Status != common.UserStatusEnabled || NormalizeEmail(user.Email) != email {
		return ErrAuthFlowInvalid
	}
	var count int64
	if err := tx.Model(&User{}).Where("LOWER(email) = ?", email).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return ErrAuthFlowInvalid
	}
	return checkEmailClaim(tx, &user)
}

func checkEmailClaim(tx *gorm.DB, user *User) error {
	var count int64
	err := tx.Model(&ExternalIdentityClaim{}).Where("provider = ? AND user_id = ? AND subject = ?", verifiedEmailProvider, user.Id, common.GenerateHMACWithKey([]byte(common.StorageKey()), "verified-email:"+NormalizeEmail(user.Email))).Count(&count).Error
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrAuthFlowInvalid
	}
	return nil
}

func EmailRecoveryTarget(email string) EmailCodeTarget {
	target := EmailCodeTarget{Intent: EmailPassword}
	user, err := GetUniqueUserByEmail(email)
	if err == nil && user.Role == common.RoleCommonUser && user.Status == common.UserStatusEnabled && checkEmailClaim(DB, user) == nil {
		target.Identity = AuthSessionIdentity{UserID: user.Id, UserAuthVersion: user.AuthVersion}
	}
	return target
}

// Email identifiers never fall back to a username owned by another account.
// A username is accepted only for an existing administrative account.
func EmailPasswordLogin(identifier, password string) (*User, error) {
	identifier = strings.TrimSpace(identifier)
	var user *User
	var err error
	if strings.Contains(identifier, "@") {
		user, err = GetUniqueUserByEmail(identifier)
		if err == nil {
			err = checkEmailClaim(DB, user)
		}
	} else {
		user = &User{}
		err = DB.Where("username = ? AND role >= ?", identifier, common.RoleAdminUser).Take(user).Error
	}
	if err != nil || user == nil || user.Password == "" {
		// Match the cost of a failed ordinary authentication without using a
		// reusable placeholder hash that could ever authorize a session.
		_, _ = common.HashAccountPassword("unavailable-account")
		return nil, ErrInvalidCredentials
	}
	if password == "" || !common.ValidatePasswordAndHash(password, user.Password) || user.Status != common.UserStatusEnabled {
		return nil, ErrInvalidCredentials
	}
	return user, nil
}

func CreateEmailAccount(tx *gorm.DB, email, password string, inviter int) (*User, error) {
	if err := common.ValidateEmailAccountPassword(password); err != nil {
		return nil, err
	}
	return insertVerifiedAccount(tx, email, password, inviter)
}

// Call only after checking a verified mailbox. Passwordless inserts require
// the caller to claim a login identity before this transaction commits.
func insertVerifiedAccount(tx *gorm.DB, email, password string, inviter int) (*User, error) {
	email = NormalizeEmail(email)
	if common.Validate.Var(email, "required,email,max=50") != nil {
		return nil, ErrAuthFlowInvalid
	}
	// Legacy usernames can occupy an address without proving ownership.
	var taken int64
	if err := tx.Unscoped().Model(&User{}).Where("LOWER(username) = ?", email).Count(&taken).Error; err != nil {
		return nil, err
	}
	if taken != 0 {
		return nil, ErrEmailAlreadyTaken
	}
	// The invite code is still generated randomly. Retry only its collision,
	// using a savepoint so the registration proof stays in this transaction.
	for range 4 {
		user := User{Username: email, Password: password, Email: email, InviterId: inviter, Role: common.RoleCommonUser}
		err := tx.Transaction(func(inner *gorm.DB) error { return user.InsertWithTx(inner, inviter) })
		if err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "idx_users_aff_code" {
				continue
			}
			return nil, err
		}
		if err := ClaimVerifiedEmail(tx, user.Id, email); err != nil {
			return nil, err
		}
		return &user, nil
	}
	return nil, gorm.ErrDuplicatedKey
}

var ErrRecoveryFactor = errors.New("second factor required for recovery")

// ResetVerifiedPassword runs only inside the locked, email-verified transaction.
// It never issues a session or disables an enrolled factor.
func ResetVerifiedPassword(tx *gorm.DB, id int, password string, verify func() error) error {
	if err := common.ValidateEmailAccountPassword(password); err != nil {
		return err
	}
	state, err := getUserVerificationState(tx, id, true)
	if err != nil {
		return err
	}
	if state.HasTwoFA {
		if state.TwoFALocked || verify == nil || verify() != nil {
			return ErrRecoveryFactor
		}
	} else if state.HasPasskey {
		// This release has no passkey recovery ceremony.
		return ErrAuthFlowInvalid
	}
	hash, err := common.HashAccountPassword(password)
	if err != nil {
		return err
	}
	if _, err := IncrementUserAuthVersionWithTx(tx, id); err != nil {
		return err
	}
	return tx.Model(&User{}).Where("id = ?", id).Update("password", hash).Error
}

// MigrateEmailUsernames only considers the former random names issued by
// verified signup. Run explicitly after all gateways use email usernames.
func MigrateEmailUsernames(tx *gorm.DB) ([]int, error) {
	var candidates []User
	if err := lockForUpdate(tx).Select("id", "email", "username", "display_name").
		Where("role = ? AND username LIKE ?", common.RoleCommonUser, "u%").
		Order("id").Find(&candidates).Error; err != nil {
		return nil, err
	}
	generated := regexp.MustCompile(`^u_[a-z2-7]{16}$`)
	var changed []int
	for _, user := range candidates {
		if !generated.MatchString(user.Username) {
			continue
		}
		email := NormalizeEmail(user.Email)
		if user.Email != email || common.Validate.Var(email, "required,email,max=50") != nil {
			continue
		}
		if err := checkEmailClaim(tx, &user); err != nil {
			if errors.Is(err, ErrAuthFlowInvalid) {
				continue
			}
			return nil, err
		}
		var conflicts int64
		if err := tx.Unscoped().Model(&User{}).Where("id <> ? AND (LOWER(email) = ? OR LOWER(username) = ?)", user.Id, email, email).Count(&conflicts).Error; err != nil {
			return nil, err
		}
		if conflicts != 0 {
			continue
		}
		updates := map[string]any{"username": email}
		if user.DisplayName == user.Username {
			updates["display_name"] = ""
		}
		if err := tx.Model(&user).Updates(updates).Error; err != nil {
			return nil, err
		}
		changed = append(changed, user.Id)
	}
	return changed, nil
}
