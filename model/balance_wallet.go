package model

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"gorm.io/gorm"
)

// An unnamed wallet is private to its owner. Only the owner's channel key
// (or the wallet's own token) can be used, never a linked channel's key.
type BalanceWallet struct {
	ID             int      `json:"id"`
	OwnerID        int      `json:"owner_id" gorm:"uniqueIndex"`
	Revision       string   `json:"revision" gorm:"type:varchar(64)"`
	Name           string   `json:"name" gorm:"type:varchar(80)"`
	Mode           string   `json:"mode" gorm:"type:varchar(16)"`
	Endpoint       string   `json:"url" gorm:"type:text"`
	Auth           string   `json:"auth" gorm:"type:varchar(32)"`
	Field          string   `json:"field" gorm:"type:varchar(160)"`
	Currency       string   `json:"currency" gorm:"type:varchar(16)"`
	CreditsPerCNY  *float64 `json:"credits_per_cny,omitempty"`
	Secret         string   `json:"-" gorm:"type:text"`
	RefreshMinutes int      `json:"interval"`
	AutoDisable    bool     `json:"auto_disable"`
	NextAt         int64    `json:"-" gorm:"index"`
	Amount         float64  `json:"amount"`
	CheckedAt      int64    `json:"checked_at"`
	LastError      string   `json:"error" gorm:"type:text"`
}

var ErrWalletConflict = errors.New("Balance settings changed. Reload and try again.")
var ErrWalletLinked = errors.New("Unlink other channels before removing this wallet.")

// Called in the channel deletion transaction after all selected rows have
// been removed. Refuse to orphan members, or erase the unused credential.
func removeOwnedWallets(tx *gorm.DB, ids []int) error {
	var owned []int
	if err := lockForUpdate(tx).Model(&BalanceWallet{}).Where("owner_id IN ?", ids).Pluck("id", &owned).Error; err != nil {
		return err
	}
	if len(owned) == 0 {
		return nil
	}
	var members []int
	if err := lockForUpdate(tx).Model(&Channel{}).Where("balance_wallet_id IN ?", owned).Limit(1).Pluck("id", &members).Error; err != nil {
		return err
	}
	if len(members) != 0 {
		return ErrWalletLinked
	}
	return tx.Delete(&BalanceWallet{}, owned).Error
}

func GetBalanceWallet(id int) (*BalanceWallet, error) {
	var w BalanceWallet
	err := DB.First(&w, "id = ?", id).Error
	return &w, err
}

func SharedBalanceWallets() ([]BalanceWallet, error) {
	var wallets []BalanceWallet
	err := DB.Select("id", "owner_id", "name", "currency", "refresh_minutes", "revision").Where("name <> ? AND owner_id IN (?)", "", DB.Model(&Channel{}).Select("id").Where("balance_wallet_id = balance_wallets.id")).Order("id").Find(&wallets).Error
	return wallets, err
}

func (w *BalanceWallet) Schedule(now int64) {
	w.NextAt = 0
	if w.RefreshMinutes > 0 {
		w.NextAt = now + int64(w.RefreshMinutes)*60
	}
}

// BalanceWalletID is read-only to ordinary GORM channel writes, including
// clones. Only the wallet transaction can attach the link and its snapshot.
func writeWalletSnapshot(tx *gorm.DB, c *Channel, w *BalanceWallet) error {
	info := c.GetOtherInfo()
	if info == nil {
		info = make(map[string]any)
	}
	delete(info, channelBalanceDetailKey)
	updates := map[string]any{"balance_wallet_id": 0, "balance": 0, "balance_updated_time": 0}
	if w != nil {
		detail := ChannelBalanceDetail{WalletName: w.Name, Error: w.LastError, BalanceResult: jsplugin.BalanceResult{Amount: &w.Amount, Currency: w.Currency, Windows: []jsplugin.BalanceWindow{}}}
		info[channelBalanceDetailKey] = detail
		updates["balance_wallet_id"] = w.ID
		updates["balance_updated_time"] = w.CheckedAt
		if w.Currency == "USD" {
			updates["balance"] = w.Amount
		}
	}
	encoded, err := common.Marshal(info)
	if err != nil {
		return err
	}
	updates["other_info"] = string(encoded)
	return tx.Table("channels").Where("id = ?", c.Id).Updates(updates).Error
}

func walletMembers(tx *gorm.DB, id int) ([]*Channel, error) {
	var members []*Channel
	err := lockForUpdate(tx).Omit("key").Where("balance_wallet_id = ?", id).Order("id").Find(&members).Error
	return members, err
}

// SaveBalanceWallet attaches an existing shared wallet, replaces an owner's
// config after a successful probe, or restores built-in queries (next == nil).
func SaveBalanceWallet(channel *Channel, previous string, next *BalanceWallet) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		var old BalanceWallet
		if channel.BalanceWalletID != 0 {
			if err := lockForUpdate(tx).First(&old, channel.BalanceWalletID).Error; err != nil {
				return err
			}
			if old.Revision != previous {
				return ErrWalletConflict
			}
		}
		var current Channel
		if err := lockForUpdate(tx).First(&current, channel.Id).Error; err != nil {
			return err
		}
		if current.BalanceWalletID != channel.BalanceWalletID || current.Key != channel.Key || current.GetBaseURL() != channel.GetBaseURL() || current.Type != channel.Type {
			return ErrWalletConflict
		}
		if old.OwnerID == channel.Id {
			members, err := walletMembers(tx, old.ID)
			if err != nil {
				return err
			}
			if len(members) > 1 && (next == nil || next.OwnerID != channel.Id || next.Name == "") {
				return ErrWalletLinked
			}
			if next != nil && next.OwnerID == channel.Id {
				next.ID = old.ID
				if err := tx.Select("*").Updates(next).Error; err != nil {
					return err
				}
				for _, m := range members {
					if err := writeWalletSnapshot(tx, m, next); err != nil {
						return err
					}
				}
				return nil
			}
			if err := tx.Delete(&old).Error; err != nil {
				return err
			}
		}
		if next != nil {
			if next.OwnerID == channel.Id {
				if err := tx.Create(next).Error; err != nil {
					return err
				}
			} else {
				var dest BalanceWallet
				if err := lockForUpdate(tx).First(&dest, next.ID).Error; err != nil {
					return err
				}
				if dest.Name == "" || dest.Revision != next.Revision {
					return ErrWalletConflict
				}
				next = &dest
			}
		} else if old.ID == 0 {
			return nil
		}
		return writeWalletSnapshot(tx, &current, next)
	})
}

// RecordWalletResult locks only while publishing, never during the network
// request. A stale query cannot overwrite a revised wallet or a detached link.
func RecordWalletResult(w *BalanceWallet, amount float64, failure string) ([]*Channel, error) {
	var members []*Channel
	err := DB.Transaction(func(tx *gorm.DB) error {
		var latest BalanceWallet
		if err := lockForUpdate(tx).First(&latest, w.ID).Error; err != nil {
			return err
		}
		if latest.Revision != w.Revision {
			return ErrWalletConflict
		}
		now := time.Now().Unix()
		latest.LastError = failure
		if failure == "" {
			latest.Amount = amount
			latest.CheckedAt = now
		}
		latest.Schedule(now)
		if err := tx.Select("amount", "checked_at", "last_error", "next_at").Updates(&latest).Error; err != nil {
			return err
		}
		var err error
		members, err = walletMembers(tx, w.ID)
		if err != nil {
			return err
		}
		for _, c := range members {
			if err := writeWalletSnapshot(tx, c, &latest); err != nil {
				return err
			}
		}
		*w = latest
		return nil
	})
	return members, err
}

func HasDueBalanceWallets(now int64) bool {
	var id int
	return DB.Model(&BalanceWallet{}).Where("next_at > 0 AND next_at <= ?", now).Limit(1).Pluck("id", &id).Error == nil && id > 0
}

func DueBalanceWallets(ctxTime int64) ([]BalanceWallet, error) {
	var wallets []BalanceWallet
	err := DB.Where("next_at > 0 AND next_at <= ?", ctxTime).Order("next_at").Limit(100).Find(&wallets).Error
	return wallets, err
}

func ClaimBalanceWallet(w *BalanceWallet, now int64) (bool, error) {
	result := DB.Model(&BalanceWallet{}).Where("id = ? AND revision = ? AND next_at = ?", w.ID, w.Revision, w.NextAt).Update("next_at", now+int64(w.RefreshMinutes)*60)
	return result.RowsAffected == 1, result.Error
}
