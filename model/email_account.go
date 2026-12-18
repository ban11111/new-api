package model

import (
	"crypto/rand"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

const verifiedEmailProvider = "verified_email"

// Only completed email challenges may call this. Administrative edits to
// users.email alone cannot turn an arbitrary address into a recovery factor.
func ClaimVerifiedEmail(tx *gorm.DB, id int, email string) error {
	return ClaimExternalIdentityWithTx(tx, verifiedEmailProvider, common.GenerateHMAC("verified-email:"+NormalizeEmail(email)), id)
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
	err := tx.Model(&ExternalIdentityClaim{}).Where("provider = ? AND user_id = ? AND subject = ?", verifiedEmailProvider, user.Id, common.GenerateHMAC("verified-email:"+NormalizeEmail(user.Email))).Count(&count).Error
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
	for range 4 {
		name := "u_" + strings.ToLower(rand.Text()[:16])
		user := User{Username: name, DisplayName: name, Password: password, Email: email, InviterId: inviter, Role: common.RoleCommonUser}
		// A savepoint lets PostgreSQL recover from a generated name collision
		// without releasing the enclosing, single-use registration proof.
		err := tx.Transaction(func(inner *gorm.DB) error { return user.InsertWithTx(inner, inviter) })
		if err != nil {
			var pg *pgconn.PgError
			if errors.Is(err, gorm.ErrDuplicatedKey) || errors.As(err, &pg) && pg.Code == "23505" {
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
