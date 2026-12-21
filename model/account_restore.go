package model

import (
	"fmt"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const RestorePasskeyPurpose = "restore_passkey"
const RestorePurpose = "account_restore"

// A restoration can only use a mailbox the owner previously verified.
// The version and mailbox binding invalidate approvals after account changes.
func RestoreTarget(tx *gorm.DB, id int) (*User, error) {
	var user User
	if id <= 0 {
		return nil, ErrAuthFlowInvalid
	}
	if err := lockForUpdate(tx.Unscoped()).Where("id = ? AND deleted_at IS NOT NULL", id).First(&user).Error; err != nil {
		return nil, err
	}
	if user.Role != common.RoleCommonUser && user.Role != common.RoleAdminUser || user.Email == "" || user.IsProbe {
		return nil, ErrAuthFlowInvalid
	}
	if err := checkEmailClaim(tx, &user); err != nil {
		return nil, err
	}
	return &user, nil
}

func (u *User) RestoreBinding() string {
	return common.GenerateHMAC(fmt.Sprintf("restore:%d:%d:%s:%d", u.Id, u.AuthVersion, NormalizeEmail(u.Email), u.DeletedAt.Time.UnixNano()))
}

func StartRestore(id, operator int) (token string, user *User, err error) {
	err = DB.Transaction(func(tx *gorm.DB) error {
		var e error
		user, e = RestoreTarget(tx, id)
		if e != nil {
			return e
		}
		now := time.Now()
		var pending int64
		if e = tx.Model(&AuthFlow{}).Where("purpose = ? AND user_id = ? AND expires_at > ? AND (created_at > ? OR intent = ?)", RestorePurpose, id, now, now.Add(-time.Minute), "verified").Count(&pending).Error; e != nil {
			return e
		}
		if pending != 0 {
			return ErrAuthFlowInvalid
		}
		if e = tx.Where("purpose = ? AND user_id = ?", RestorePurpose, id).Delete(&AuthFlow{}).Error; e != nil {
			return e
		}
		token, _, e = createAuthFlowWithTx(tx, AuthFlowCreate{Purpose: RestorePurpose, UserId: id, SessionId: uuid.NewString(), Provider: strconv.Itoa(operator), Payload: user.RestoreBinding(), ExpiresAt: now.Add(15 * time.Minute)})
		return e
	})
	return
}

func VerifiedRestore(tx *gorm.DB, id, operator int) *gorm.DB {
	return tx.Where("purpose = ? AND user_id = ? AND provider = ? AND intent = ? AND consumed_at IS NOT NULL AND expires_at > ?", RestorePurpose, id, strconv.Itoa(operator), "verified", time.Now())
}

func RestoreAccount(identity AuthSessionIdentity, id int, requestID string, clearPermissions func(*gorm.DB, int) error) error {
	var version int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
			return err
		}
		var root User
		if err := tx.Select("id", "role").First(&root, identity.UserID).Error; err != nil || root.Role != common.RoleRootUser {
			return ErrAuthFlowInvalid
		}
		user, err := RestoreTarget(tx, id)
		if err != nil {
			return err
		}
		result := VerifiedRestore(tx, id, root.Id).Where("session_id = ? AND payload = ?", requestID, user.RestoreBinding()).Delete(&AuthFlow{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrAuthFlowInvalid
		}
		if err = clearPermissions(tx, id); err != nil {
			return err
		}
		if version, err = IncrementUserAuthVersionWithTx(tx, id); err != nil {
			return err
		}
		if _, err = DeleteUserAccessTokensWithTx(tx, id); err != nil {
			return err
		}
		// Include accounts closed before revocation was introduced. Old keys must
		// never become usable between the commit and a cache refresh.
		if err = tx.Where("user_id = ?", id).Delete(&Token{}).Error; err != nil {
			return err
		}
		if common.RedisEnabled {
			var keys []Token
			if err = tx.Unscoped().Select("id", commonKeyCol).Where("user_id = ?", id).Find(&keys).Error; err != nil {
				return err
			}
			if err = invalidateTokensCache(keys); err != nil {
				return err
			}
		}
		return tx.Unscoped().Model(user).Updates(map[string]any{"deleted_at": nil, "role": common.RoleCommonUser, "access_token": nil, "access_token_created_at": nil}).Error
	})
	if err != nil {
		return err
	}
	BumpSyncTopic(SyncTopicAuthz)
	if err = publishCommittedUserAuthVersion(id, version); err != nil {
		return err
	}
	return invalidateUserCache(id)
}
