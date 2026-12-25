package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// TextAdjustment is a durable receipt, including for statements that require no
// debit. A provider charge and a gateway sale can each be closed only once.
type TextAdjustment struct {
	ID            int
	ProviderRef   string `gorm:"size:128;not null;uniqueIndex"`
	RequestID     string `gorm:"size:64;not null;uniqueIndex"`
	OriginalLogID int    `gorm:"not null;uniqueIndex"`
	ActualCost    string `gorm:"size:40;not null"`
	OriginalQuota int
	Delta         int
	CreatedAt     int64
}

var ErrStatementReview = errors.New("text statement requires review")

// ReconcileTextStatement locks the original invoice before computing the delta. A
// separate log database cannot participate in this atomic wallet transaction.
// It returns the committed delta, including zero for a replay.
func ReconcileTextStatement(channel int, ref, cost string, input, output int, quote func(Log) (int, error)) (int, error) {
	if DB != LOG_DB || !common.UsingMainDatabase(common.DatabaseTypePostgreSQL) || common.BatchUpdateEnabled || ref == "" || cost == "" || input <= 0 || output <= 0 || input > common.MaxQuota-output || channel != 48 && channel != 15 {
		return 0, ErrStatementReview
	}
	var charged int
	var token Token
	var report *QuotaData
	err := DB.Transaction(func(tx *gorm.DB) error {
		var rows []Log
		if err := lockForUpdate(tx).Where("channel_id = ? AND upstream_request_id = ? AND type = ?", channel, ref, LogTypeConsume).Limit(2).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) != 1 {
			return ErrStatementReview
		}
		sale := rows[0]
		if sale.RequestId == "" || sale.TokenId <= 0 || sale.UserId <= 0 || sale.Quota < 0 || channel == 48 && sale.ModelName != "gemini-4-neon" || channel == 15 && sale.ModelName != "gemini-4-hydrogen" {
			return ErrStatementReview
		}
		target, err := quote(sale)
		if err != nil {
			return err
		}
		if target <= 0 || target > common.MaxQuota {
			return ErrStatementReview
		}
		receipt := TextAdjustment{ProviderRef: ref, RequestID: sale.RequestId, OriginalLogID: sale.Id, ActualCost: cost, OriginalQuota: sale.Quota, Delta: max(0, target-sale.Quota)}
		var prior TextAdjustment
		found := tx.Where("provider_ref = ? OR request_id = ? OR original_log_id = ?", ref, sale.RequestId, sale.Id).Limit(1).Find(&prior)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected != 0 {
			if prior.ProviderRef != ref || prior.OriginalLogID != sale.Id || prior.RequestID != sale.RequestId || prior.ActualCost != cost || prior.Delta != receipt.Delta || prior.OriginalQuota != sale.Quota {
				return ErrStatementReview
			}
			return nil
		}
		var count int64
		if err := tx.Model(&Log{}).Where("request_id = ? AND type IN ?", sale.RequestId, []int{LogTypeConsume, LogTypeRefund}).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return ErrStatementReview
		}
		if err := tx.Create(&receipt).Error; err != nil {
			return err
		}
		delta := receipt.Delta
		if delta == 0 {
			return nil
		}
		if err := lockForUpdate(tx).Where("id = ? AND user_id = ? AND status = ?", sale.TokenId, sale.UserId, common.TokenStatusEnabled).First(&token).Error; err != nil {
			return err
		}
		// Historical statement adjustments remain restricted to the probe account.
		var probe User
		if err := lockForUpdate(tx).Select("id").Where("id = ? AND username = ? AND display_name = ?", sale.UserId, "starlace-probe", "Production probe").First(&probe).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrStatementReview
			}
			return err
		}
		if err := debitTextWallet(tx, sale, token, delta); err != nil {
			return err
		}
		other := NewLogOther()
		other.SetPublic("billing_mode", "adjusted_token")
		other.SetPublic("adjusted_quota", delta)
		other.SetPublic("billing_source", "wallet")
		other.SetPublic("original_request_id", sale.RequestId)
		other.SetAdmin("statement_adjustment", receipt)
		other.SetAdmin("statement_input_tokens", input)
		other.SetAdmin("statement_output_tokens", output)
		other.SetPublic("original_quota", sale.Quota)
		other.SetPublic("reconciled_quota", target)
		content := other.setContent([]*common.Message{common.NewMessage("Supplemental charge for the original text request")})
		adjustment := Log{UserId: sale.UserId, Username: sale.Username, TokenId: token.Id, TokenName: sale.TokenName, ChannelId: sale.ChannelId,
			Type: LogTypeConsume, RequestId: common.NewRequestId(), ModelName: sale.ModelName, Group: sale.Group, CreatedAt: common.GetTimestamp(), Quota: delta, Content: content, Other: other.JSONString()}
		if err := tx.Create(&adjustment).Error; err != nil {
			return fmt.Errorf("record adjustment: %w", err)
		}
		if common.DataExportEnabled {
			// Preserve the request and token counts of the original sale.
			report = &QuotaData{UserID: sale.UserId, Username: sale.Username, ModelName: sale.ModelName,
				CreatedAt: adjustment.CreatedAt - adjustment.CreatedAt%3600, UseGroup: sale.Group, TokenID: token.Id, ChannelID: sale.ChannelId, NodeName: common.NodeName, Quota: delta}
		}
		charged = delta
		if err := invalidateTokenCacheForMutation(token.Key); err != nil {
			return err
		}
		return invalidateUserCache(sale.UserId)
	})
	if err != nil {
		return 0, err
	}
	if charged > 0 {
		if report != nil {
			CacheQuotaDataLock.Lock()
			logQuotaDataCache(report)
			CacheQuotaDataLock.Unlock()
		}
		// Drop any snapshot populated while the transaction was still uncommitted.
		return charged, errors.Join(invalidateUserCache(token.UserId), invalidateTokenCacheForMutation(token.Key))
	}
	return 0, nil
}

// PendingSixonerLogs pages past unresolved rows and revisits them on the next
// pass. Both zero-delta and paid receipts permanently exclude their sale.
func PendingSixonerLogs(since, until int64, after int) ([]Log, error) {
	var logs []Log
	query := DB.Model(&Log{})
	if DB.Migrator().HasTable(&TextAdjustment{}) {
		receipts := DB.Model(&TextAdjustment{}).Select("original_log_id")
		query = query.Where("id NOT IN (?)", receipts)
	}
	err := query.Select("id", "is_stream", "request_id", "user_id", "token_id", "channel_id", "model_name", "created_at", "upstream_request_id", "prompt_tokens", "completion_tokens", "quota", "other").
		Where(`id > ? AND created_at BETWEEN ? AND ? AND channel_id = ? AND type = ? AND model_name = ? AND (quota > 0 OR (quota = 0 AND is_stream AND other LIKE '%"disconnect_receipt"%')) AND upstream_request_id <> ''`, after, since, until, 48, LogTypeConsume, "gemini-4-neon").
		Order("id ASC").Limit(30).Find(&logs).Error
	return logs, err
}

// The caller has locked the token. Balance, usage and the corresponding
// receipt are committed together, including when two gateways race.
func debitTextWallet(tx *gorm.DB, sale Log, token Token, delta int) error {
	if delta <= 0 || delta > common.MaxQuota || token.UserId != sale.UserId || token.Id != sale.TokenId {
		return ErrStatementReview
	}
	if token.ExpiredTime > 0 && token.ExpiredTime <= common.GetTimestamp() || !token.UnlimitedQuota && token.RemainQuota < delta {
		return ErrStatementReview
	}
	result := tx.Model(&User{}).Where("id = ? AND status = ? AND quota >= ?", sale.UserId, common.UserStatusEnabled, delta).Updates(map[string]any{
		"quota": gorm.Expr("quota - ?", delta), "used_quota": gorm.Expr("used_quota + ?", delta),
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrStatementReview
	}
	result = tx.Model(&Token{}).Where("id = ?", token.Id).Updates(map[string]any{"remain_quota": gorm.Expr("remain_quota - ?", delta), "used_quota": gorm.Expr("used_quota + ?", delta)})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrStatementReview
	}
	result = tx.Model(&Channel{}).Where("id = ?", sale.ChannelId).Update("used_quota", gorm.Expr("used_quota + ?", delta))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrStatementReview
	}

	return nil
}

// TextFraction is an append-only wallet ledger for positive charges rounded
// to zero. The user row serializes writers, even across different API keys.
type TextFraction struct {
	ID        int64  `gorm:"index:idx_text_fraction_wallet,priority:2"`
	UserID    int    `gorm:"not null;index:idx_text_fraction_wallet,priority:1"`
	RequestID string `gorm:"size:64;not null;uniqueIndex"`
	Amount    string `gorm:"size:16;not null"`
	Remainder string `gorm:"size:16;not null"`
	Debit     int
}

// FractionalWalletEnabled requires the receipt, wallet and consume log to
// commit together. Separate log stores retain their normal rounding behavior.
func FractionalWalletEnabled() bool {
	return DB == LOG_DB && common.UsingMainDatabase(common.DatabaseTypePostgreSQL) && !common.BatchUpdateEnabled
}

func recordFractionalSale(log *Log, other *LogOther, amount string, settled *int) (bool, error) {
	fraction, err := decimal.NewFromString(amount)
	if err != nil || !fraction.IsPositive() || fraction.GreaterThanOrEqual(decimal.New(5, -1)) || fraction.Exponent() < -12 ||
		settled == nil || *settled != 0 || log.RequestId == "" || log.Quota != 0 || log.UserId <= 0 || log.TokenId <= 0 || log.ChannelId <= 0 || other == nil ||
		!FractionalWalletEnabled() {
		return false, ErrStatementReview
	}
	var token Token
	var replay, uncollected bool
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Where("id = ? AND user_id = ? AND status = ?", log.TokenId, log.UserId, common.TokenStatusEnabled).First(&token).Error; err != nil {
			return err
		}
		var user User
		if err := lockForUpdate(tx).Select("id", "quota").Where("id = ? AND status = ?", log.UserId, common.UserStatusEnabled).First(&user).Error; err != nil {
			return err
		}
		var prior TextFraction
		found := tx.Where("request_id = ?", log.RequestId).Limit(1).Find(&prior)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected != 0 {
			if prior.UserID != log.UserId || prior.Amount != amount {
				return ErrStatementReview
			}
			*settled = prior.Debit
			replay = true
			return nil
		}
		var count int64
		if err := tx.Model(&Log{}).Where("request_id = ? AND type IN ?", log.RequestId, []int{LogTypeConsume, LogTypeRefund}).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return ErrStatementReview
		}
		var last TextFraction
		result := tx.Where("user_id = ?", log.UserId).Order("id DESC").Limit(1).Find(&last)
		if result.Error != nil {
			return result.Error
		}
		one := decimal.NewFromInt(1)
		sum := fraction
		if result.RowsAffected != 0 {
			remainder, err := decimal.NewFromString(last.Remainder)
			if err != nil || remainder.IsNegative() || remainder.GreaterThanOrEqual(one) {
				return ErrStatementReview
			}
			sum = sum.Add(remainder)
		}
		if sum.GreaterThanOrEqual(one) && (user.Quota < 1 || !token.UnlimitedQuota && token.RemainQuota < 1 || token.ExpiredTime > 0 && token.ExpiredTime <= common.GetTimestamp()) {
			// Preserve the zero sale without carrying a failed debit into a later request.
			uncollected = true
			other.SetAdmin("fractional_uncollected", amount)
			log.Other = other.JSONString()
			return tx.Create(log).Error
		}
		if sum.GreaterThanOrEqual(one) {
			if err := debitTextWallet(tx, *log, token, 1); err != nil {
				return err
			}
			log.Quota = 1
			sum = sum.Sub(one)
			if err := invalidateTokenCacheForMutation(token.Key); err != nil {
				return err
			}
			if err := invalidateUserCache(log.UserId); err != nil {
				return err
			}
		}
		receipt := TextFraction{UserID: log.UserId, RequestID: log.RequestId, Amount: amount, Remainder: sum.String(), Debit: log.Quota}
		if err := tx.Create(&receipt).Error; err != nil {
			return err
		}
		other.SetPublic("fractional_quota", amount)
		other.SetPublic("fractional_debit", log.Quota)
		other.SetAdmin("fractional_ledger", receipt)
		*settled = log.Quota
		log.Other = other.JSONString()
		return tx.Create(log).Error
	})
	if err != nil {
		*settled = 0
	}
	if err == nil && !replay && log.Quota > 0 {
		if cacheErr := errors.Join(invalidateUserCache(log.UserId), invalidateTokenCacheForMutation(token.Key)); cacheErr != nil {
			common.SysError("fractional sale cache refresh failed")
		}
	}
	if err == nil && uncollected {
		return false, ErrStatementReview
	}
	return replay, err
}
