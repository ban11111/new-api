package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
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

// ReconcileSixoner locks the original invoice before computing the delta. A
// separate log database cannot participate in this atomic wallet transaction.
func ReconcileSixoner(ref, cost string, quote func(Log) (int, error)) error {
	if DB != LOG_DB || !common.UsingMainDatabase(common.DatabaseTypePostgreSQL) || common.BatchUpdateEnabled || ref == "" || cost == "" {
		return ErrStatementReview
	}
	var token Token
	var report *QuotaData
	err := DB.Transaction(func(tx *gorm.DB) error {
		var rows []Log
		if err := lockForUpdate(tx).Where("channel_id = ? AND upstream_request_id = ? AND type = ?", 48, ref, LogTypeConsume).Limit(2).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) != 1 {
			return ErrStatementReview
		}
		sale := rows[0]
		if sale.RequestId == "" || sale.TokenId <= 0 || sale.UserId <= 0 || sale.Quota <= 0 || sale.ModelName != "gemini-4-neon" {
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
		if !token.UnlimitedQuota && token.RemainQuota < delta {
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
		other := NewLogOther()
		other.SetPublic("billing_mode", "adjusted_token")
		other.SetPublic("adjusted_quota", delta)
		other.SetPublic("billing_source", "wallet")
		other.SetPublic("original_request_id", sale.RequestId)
		other.SetAdmin("statement_adjustment", receipt)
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
		if err := invalidateTokenCacheForMutation(token.Key); err != nil {
			return err
		}
		return invalidateUserCache(sale.UserId)
	})
	if err == nil && token.Id > 0 {
		if report != nil {
			CacheQuotaDataLock.Lock()
			logQuotaDataCache(report)
			CacheQuotaDataLock.Unlock()
		}
		// Drop any snapshot populated while the transaction was still uncommitted.
		return errors.Join(invalidateUserCache(token.UserId), invalidateTokenCacheForMutation(token.Key))
	}
	return err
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
	err := query.Select("id", "channel_id", "model_name", "created_at", "upstream_request_id", "prompt_tokens", "completion_tokens", "quota", "other").
		Where("id > ? AND created_at BETWEEN ? AND ? AND channel_id = ? AND type = ? AND model_name = ? AND quota > 0 AND upstream_request_id <> ''", after, since, until, 48, LogTypeConsume, "gemini-4-neon").
		Order("id ASC").Limit(30).Find(&logs).Error
	return logs, err
}
