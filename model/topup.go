package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type TopUp struct {
	InvoiceReceipt    string `json:"-" gorm:"type:text"`
	PartnerBonusFen   int64  `json:"partner_bonus_fen"`
	partnerBonusDelta int
	FirstBonusFen     int64  `json:"-" gorm:"-"`
	FixedAmounts      bool   `json:"fixed_amounts"`
	PrincipalQuota    int    `json:"principal_quota" gorm:"default:0"`
	BonusQuota        int    `json:"bonus_quota" gorm:"default:0"`
	VIPLevel          int    `json:"vip_level" gorm:"column:vip_level;default:0"`
	VIPSnapshot       string `json:"-" gorm:"column:vip_snapshot;type:text"`

	Id              int     `json:"id"`
	UserId          int     `json:"user_id" gorm:"index"`
	Amount          int64   `json:"amount"`
	Money           float64 `json:"money"`
	TradeNo         string  `json:"trade_no" gorm:"unique;type:varchar(255);index"`
	PaymentMethod   string  `json:"payment_method" gorm:"type:varchar(50)"`
	PaymentProvider string  `json:"payment_provider" gorm:"type:varchar(50);default:''"`
	CreateTime      int64   `json:"create_time"`
	CompleteTime    int64   `json:"complete_time"`
	Status          string  `json:"status"`
}

const (
	PaymentMethodStripe       = "stripe"
	PaymentMethodCreem        = "creem"
	PaymentMethodWaffo        = "waffo"
	PaymentMethodWaffoPancake = "waffo_pancake"
	PaymentMethodBalance      = "balance"
)

const (
	PaymentProviderEpay         = "epay"
	PaymentProviderStripe       = "stripe"
	PaymentProviderCreem        = "creem"
	PaymentProviderWaffo        = "waffo"
	PaymentProviderWaffoPancake = "waffo_pancake"
	PaymentProviderBalance      = "balance"
)

var (
	ErrPaymentMethodMismatch = errors.New("payment method mismatch")
	ErrTopUpNotFound         = errors.New("topup not found")
	ErrTopUpStatusInvalid    = errors.New("topup status invalid")
	// The quota errors reach the web console, so they carry message keys.
	ErrInvalidTopUpQuota        error = common.NewMessage("Invalid top-up quota")
	ErrTopUpQuotaLimitExceeded  error = common.NewMessage("Top-up quota limit exceeded")
	ErrWalletQuotaLimitExceeded error = common.NewMessage("Wallet quota limit exceeded")
)

func (topUp *TopUp) Insert() error {
	return topUp.InsertWithRules(CurrentVIPRules())
}

func (topUp *TopUp) InsertWithRules(rules VIPRules) error {
	raw, err := common.Marshal(rules)
	if err != nil {
		return err
	}
	topUp.VIPSnapshot = string(raw)
	return DB.Create(topUp).Error
}

func topUpQuotaMaxCurrent(creditedQuota int) (int, error) {
	if creditedQuota <= 0 || creditedQuota > common.MaxWalletQuota {
		return 0, ErrInvalidTopUpQuota
	}
	return common.MaxWalletQuota - creditedQuota, nil
}

// ValidateTopUpQuotaCapacity performs the user-facing pre-payment check. The
// settlement path repeats the same invariant with an atomic conditional
// update, because the wallet balance can change after checkout creation.
func ValidateTopUpQuotaCapacity(userId int, creditedQuota int) error {
	maxCurrentQuota, err := topUpQuotaMaxCurrent(creditedQuota)
	if err != nil {
		return err
	}

	var user User
	if err := DB.Select("quota").Where("id = ?", userId).First(&user).Error; err != nil {
		return err
	}
	if user.Quota > maxCurrentQuota {
		return ErrTopUpQuotaLimitExceeded
	}
	return nil
}

// creditTopUpQuota atomically enforces the wallet ceiling while adding quota.
// Keeping the predicate and increment in one UPDATE prevents two
// concurrent callbacks from both passing a separate read/check.
func creditTopUpQuota(tx *gorm.DB, userId int, creditedQuota int, updates map[string]any) error {
	maxCurrentQuota, err := topUpQuotaMaxCurrent(creditedQuota)
	if err != nil {
		return err
	}

	updateFields := make(map[string]any, len(updates)+1)
	maps.Copy(updateFields, updates)
	updateFields["quota"] = gorm.Expr("quota + ?", creditedQuota)

	result := tx.Model(&User{}).
		Where("id = ? AND quota <= ?", userId, maxCurrentQuota).
		Updates(updateFields)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		return nil
	}

	var count int64
	if err := tx.Model(&User{}).Where("id = ?", userId).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return gorm.ErrRecordNotFound
	}
	return ErrTopUpQuotaLimitExceeded
}

func (topUp *TopUp) Update() error {
	var err error
	err = DB.Save(topUp).Error
	return err
}

func GetTopUpById(id int) *TopUp {
	var topUp *TopUp
	var err error
	err = DB.Where("id = ?", id).First(&topUp).Error
	if err != nil {
		return nil
	}
	return topUp
}

func GetTopUpByTradeNo(tradeNo string) *TopUp {
	var topUp *TopUp
	var err error
	err = DB.Where("trade_no = ?", tradeNo).First(&topUp).Error
	if err != nil {
		return nil
	}
	return topUp
}

func UpdatePendingTopUpStatus(tradeNo string, expectedPaymentProvider string, targetStatus string) error {
	if tradeNo == "" {
		return errors.New("payment order number not provided")
	}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	return DB.Transaction(func(tx *gorm.DB) error {
		topUp := &TopUp{}
		if err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error; err != nil {
			return ErrTopUpNotFound
		}
		if expectedPaymentProvider != "" && topUp.PaymentProvider != expectedPaymentProvider {
			return ErrPaymentMethodMismatch
		}
		if topUp.Status != common.TopUpStatusPending {
			return ErrTopUpStatusInvalid
		}

		topUp.Status = targetStatus
		return tx.Save(topUp).Error
	})
}

// RechargeEpay 原子完成易支付订单：订单行锁、状态校验、成功更新与用户额度增加
// 在同一个事务内完成，因此同一订单的并发/重复回调（包括多实例部署下）最多充值一次。
// alreadyDone=true 表示订单此前已完成，本次为幂等重复回调。
// 进程内的 LockOrder 只是优化，正确性由本函数的数据库行锁保证。
func RechargeEpay(tradeNo string, actualPaymentMethod string, callerIp string, payment ...ProcessorPayment) (alreadyDone bool, err error) {
	if tradeNo == "" {
		return false, errors.New("payment order number not provided")
	}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	var quotaToAdd int
	topUp := &TopUp{}
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error; err != nil {
			return ErrTopUpNotFound
		}
		if topUp.PaymentProvider != PaymentProviderEpay {
			return ErrPaymentMethodMismatch
		}
		if topUp.Status == common.TopUpStatusSuccess {
			alreadyDone = true
			return nil
		}
		if topUp.Status != common.TopUpStatusPending {
			return ErrTopUpStatusInvalid
		}
		if actualPaymentMethod != "" && topUp.PaymentMethod != actualPaymentMethod {
			topUp.PaymentMethod = actualPaymentMethod
		}
		var quotaErr error
		quotaToAdd, quotaErr = topUp.principal()
		if quotaErr != nil || quotaToAdd <= 0 {
			return ErrInvalidTopUpQuota
		}
		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}
		return topUp.credit(tx, &quotaToAdd, nil, topUp.recordProcessorPayment(payment)...)
	})
	if err != nil {
		if !errors.Is(err, ErrTopUpNotFound) && !errors.Is(err, ErrPaymentMethodMismatch) && !errors.Is(err, ErrTopUpStatusInvalid) {
			common.SysError(common.LogText("epay topup failed: %s", err.Error()))
		}
		return false, err
	}
	if alreadyDone {
		return true, nil
	}
	syncCreditUserQuotaCache(topUp.UserId, quotaToAdd, common.LogText("epay topup"))

	common.SysLog(common.LogText("Epay top-up succeeded trade_no=%s user_id=%d quota_to_add=%d money=%.2f", topUp.TradeNo, topUp.UserId, quotaToAdd, topUp.Money))
	RecordTopupLog(topUp.UserId, common.NewMessage("Online top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{"quota": logger.FormatQuota(quotaToAdd), "amount": fmt.Sprintf("%f", topUp.Money)}), callerIp, topUp.PaymentMethod, PaymentProviderEpay)
	return false, nil
}

func Recharge(referenceId string, customerId string, callerIp string, payment ...ProcessorPayment) (err error) {
	if referenceId == "" {
		return errors.New("payment order number not provided")
	}

	var quota int
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		err := lockForUpdate(tx).Where(refCol+" = ?", referenceId).First(topUp).Error
		if err != nil {
			return errors.New("top-up order not found")
		}

		if topUp.PaymentProvider != PaymentProviderStripe {
			return ErrPaymentMethodMismatch
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("invalid top-up order status")
		}

		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		err = tx.Save(topUp).Error
		if err != nil {
			return err
		}

		quota, err = topUp.principal()
		if err != nil || quota <= 0 {
			return ErrInvalidTopUpQuota
		}
		return topUp.credit(tx, &quota, map[string]any{
			"stripe_customer": customerId,
		}, topUp.recordProcessorPayment(payment)...)
	})

	if err != nil {
		common.SysError(common.LogText("topup failed: %s", err.Error()))
		return errors.New("top-up failed")
	}
	syncCreditUserQuotaCache(topUp.UserId, quota, common.LogText("stripe topup"))

	RecordTopupLog(topUp.UserId, common.NewMessage("Online top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{"quota": logger.FormatQuota(quota), "amount": topUp.Amount}), callerIp, topUp.PaymentMethod, PaymentMethodStripe)

	return nil
}

// topUpQueryWindowSeconds 限制充值记录查询的时间窗口（秒）。
const topUpQueryWindowSeconds int64 = 30 * 24 * 60 * 60

// topUpQueryCutoff 返回允许查询的最早 create_time（秒级 Unix 时间戳）。
func topUpQueryCutoff() int64 {
	return common.GetTimestamp() - topUpQueryWindowSeconds
}

func GetUserTopUps(userId int, pageInfo *common.PageInfo) (topups []*TopUp, total int64, err error) {
	// Start transaction
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	cutoff := topUpQueryCutoff()

	// Get total count within transaction
	err = tx.Model(&TopUp{}).Where("user_id = ? AND create_time >= ?", userId, cutoff).Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Get paginated topups within same transaction
	err = tx.Where("user_id = ? AND create_time >= ?", userId, cutoff).Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topups).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Commit transaction
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return topups, total, nil
}

// searchTopUpCountHardLimit 搜索充值记录时 COUNT 的安全上限，
// 防止对超大表执行无界 COUNT 触发 DoS。
const searchTopUpCountHardLimit = 10000

// Historical merchant references included the owner's ID. Search must use
// the same public form as the response, including for wildcard queries.
func legacyOrderReferences(userID int) [][2]string {
	id := strconv.Itoa(userID)
	return [][2]string{
		{"USR" + id + "NO", "USR***NO"},
		{"WAFFO-" + id + "-", "WAFFO-***-"},
		{"WAFFO_PANCAKE-" + id + "-", "WAFFO_PANCAKE-***-"},
		{"WAFFO_PANCAKE_SUB-" + id + "-", "WAFFO_PANCAKE_SUB-***-"},
	}
}

// MaskOwner applies only to self-service response rows, never persisted orders.
func (o *TopUp) MaskOwner() {
	for _, pair := range legacyOrderReferences(o.UserId) {
		o.TradeNo = strings.ReplaceAll(o.TradeNo, pair[0], pair[1])
	}
	o.UserId = 0
}

func SearchUserTopUps(userId int, keyword string, pageInfo *common.PageInfo, allTime bool) (topups []*TopUp, total int64, err error) {
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	query := tx.Model(&TopUp{}).Where("user_id = ?", userId)
	if !allTime {
		query = query.Where("create_time >= ?", topUpQueryCutoff())
	}
	if keyword != "" {
		pattern, perr := sanitizeLikePattern(keyword)
		if perr != nil {
			tx.Rollback()
			return nil, 0, perr
		}
		reference := gorm.Expr("trade_no")
		for _, pair := range legacyOrderReferences(userId) {
			reference = gorm.Expr("REPLACE(?, ?, ?)", reference, pair[0], pair[1])
		}
		query = query.Where("? LIKE ? ESCAPE '!'", reference, pattern)
	}

	if err = query.Limit(searchTopUpCountHardLimit).Count(&total).Error; err != nil {
		tx.Rollback()
		common.SysError(common.LogText("failed to count search topups: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to search top-up records")
	}

	if err = query.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topups).Error; err != nil {
		tx.Rollback()
		common.SysError(common.LogText("failed to search topups: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to search top-up records")
	}

	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}
	return topups, total, nil
}

type TopUpFilters struct {
	InvoiceReview string `form:"invoice_review" binding:"omitempty,oneof=pending"`
	Keyword       string `form:"keyword"`
	Status        string `form:"status" binding:"omitempty,oneof=success pending failed expired sandbox_success sandbox_pending sandbox_failed sandbox_expired"`
	Start         *int64 `form:"start_timestamp" binding:"omitempty,gte=0"`
	End           *int64 `form:"end_timestamp" binding:"omitempty,gte=0"`
}

type TopUpSummary struct {
	PendingReviews   int64
	Total            int
	SuccessfulAmount decimal.Decimal
}

// GetAllTopUps uses the same filters for the full summary and the requested page.
func GetAllTopUps(ctx context.Context, filters TopUpFilters, pageInfo *common.PageInfo) ([]*TopUp, TopUpSummary, error) {
	var summary TopUpSummary
	tx := DB.WithContext(ctx)
	query := tx.Model(&TopUp{})
	if filters.InvoiceReview == "pending" {
		query = pendingInvoices(query)
	}
	if filters.Start != nil {
		query = query.Where("create_time >= ?", *filters.Start)
	}
	if filters.End != nil {
		query = query.Where("create_time <= ?", *filters.End)
	}
	if filters.Status != "" {
		query = query.Where("status = ?", filters.Status)
	}
	keyword := strings.TrimSpace(filters.Keyword)
	if keyword != "" {
		pattern, perr := sanitizeLikePattern(keyword)
		if perr != nil {
			return nil, summary, perr
		}
		// Keep numeric lookups exact so short IDs do not match unrelated usernames.
		numeric := strings.Trim(keyword, "0123456789") == ""
		namePattern := pattern
		if !numeric && len(keyword) >= 2 && !strings.Contains(keyword, "%") {
			namePattern = "%" + pattern + "%"
		}
		owners := tx.Model(&User{}).Select("id").Where("LOWER(username) LIKE LOWER(?) ESCAPE '!'", namePattern)
		match := tx.Where("(trade_no LIKE ? ESCAPE '!' OR user_id IN (?))", pattern, owners)
		if numeric {
			if id, err := strconv.Atoi(keyword); err == nil && id > 0 {
				match = match.Or("user_id = ?", id)
			}
		}
		query = query.Where(match)
	}

	// Match the payment shown on the order. The snapshot preserves the CNY
	// price at checkout even when the gateway charged a different currency.
	paid := "CAST(money AS DECIMAL(24,2))"
	if common.CurrentLinePricing().Enabled {
		snapshot := "json_extract(NULLIF(vip_snapshot, ''), '$.payment_cny')"
		if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
			snapshot = "(NULLIF(vip_snapshot, '')::json ->> 'payment_cny')"
		} else if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
			snapshot = "JSON_UNQUOTE(" + snapshot + ")"
		}
		paid = "COALESCE(CAST(NULLIF(" + snapshot + ", '') AS DECIMAL(24,2)), " + paid + ")"
	}
	stats := "COUNT(*) AS total, COALESCE(SUM(CASE WHEN status = ? THEN " + paid + " ELSE 0 END), 0) AS successful_amount"
	var orders []*TopUp
	err := tx.Transaction(func(db *gorm.DB) error {
		if err := pendingInvoices(db.Model(&TopUp{})).Count(&summary.PendingReviews).Error; err != nil {
			return err
		}
		filtered := db.Model(&TopUp{}).Where(query).Session(&gorm.Session{})
		if err := filtered.Select(stats, common.TopUpStatusSuccess).Scan(&summary).Error; err != nil {
			return err
		}
		return filtered.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&orders).Error
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		common.SysError(common.LogText("failed to search topups: %s", err.Error()))
		return nil, summary, common.NewMessage("Failed to search top-up records")
	}
	return orders, summary, nil
}

// ManualCompleteTopUp 管理员手动完成订单并给用户充值
func ManualCompleteTopUp(tradeNo string, callerIp string) error {
	if tradeNo == "" {
		return common.NewMessage("Order number not provided")
	}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	var userId int
	var quotaToAdd int
	var payMoney float64
	var paymentMethod string

	err := DB.Transaction(func(tx *gorm.DB) error {
		topUp := &TopUp{}
		// 行级锁，避免并发补单
		if err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error; err != nil {
			return common.NewMessage("Top-up order does not exist")
		}

		// 幂等处理：已成功直接返回
		if topUp.Status == common.TopUpStatusSuccess {
			return nil
		}

		if topUp.Status != common.TopUpStatusPending || CommerceEnabled() && strings.HasPrefix(tradeNo, "fde_") {
			return common.NewMessage("Order is not pending payment and cannot be completed")
		}

		var quotaErr error
		if topUp.PaymentProvider == "" {
			// Legacy orders predate the provider column.
			quotaToAdd, quotaErr = common.WalletQuotaFromDecimalStrict(
				decimal.NewFromInt(topUp.Amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)),
			)
		} else {
			quotaToAdd, quotaErr = topUp.principal()
		}
		if quotaErr != nil || quotaToAdd <= 0 {
			return ErrInvalidTopUpQuota
		}

		// 标记完成
		topUp.CompleteTime = common.GetTimestamp()
		topUp.InvoiceReceipt = "manual"
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}

		// 增加用户额度（立即写库，保持一致性）
		if err := topUp.credit(tx, &quotaToAdd, nil); err != nil {
			return err
		}

		userId = topUp.UserId
		payMoney = topUp.Money
		paymentMethod = topUp.PaymentMethod
		return nil
	})

	if err != nil {
		return err
	}

	// 事务外记录日志，避免阻塞
	if userId == 0 {
		return nil
	}
	syncCreditUserQuotaCache(userId, quotaToAdd, common.LogText("manual topup"))
	RecordTopupLog(userId, common.NewMessage("Administrator completed the order, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{"quota": logger.FormatQuota(quotaToAdd), "amount": fmt.Sprintf("%f", payMoney)}), callerIp, paymentMethod, "admin")
	return nil
}
func RechargeCreem(referenceId string, customerEmail string, customerName string, callerIp string, payment ...ProcessorPayment) (err error) {
	if referenceId == "" {
		return errors.New("payment order number not provided")
	}

	var quota int
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		err := lockForUpdate(tx).Where(refCol+" = ?", referenceId).First(topUp).Error
		if err != nil {
			return errors.New("top-up order not found")
		}

		if topUp.PaymentProvider != PaymentProviderCreem {
			return ErrPaymentMethodMismatch
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("invalid top-up order status")
		}

		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		err = tx.Save(topUp).Error
		if err != nil {
			return err
		}

		// Creem 直接使用 Amount 作为充值额度（整数）
		quota, err = topUp.principal()
		if err != nil || quota <= 0 {
			return ErrInvalidTopUpQuota
		}

		// 构建更新字段，优先使用邮箱，如果邮箱为空则使用用户名
		updateFields := map[string]any{}

		// 如果有客户邮箱，尝试更新用户邮箱（仅当用户邮箱为空时）
		if customerEmail != "" {
			// 先检查用户当前邮箱是否为空
			var user User
			err = tx.Where("id = ?", topUp.UserId).First(&user).Error
			if err != nil {
				return err
			}

			// 如果用户邮箱为空，则更新为支付时使用的邮箱
			if user.Email == "" {
				updateFields["email"] = customerEmail
			}
		}

		return topUp.credit(tx, &quota, updateFields, topUp.recordProcessorPayment(payment)...)
	})

	if err != nil {
		common.SysError(common.LogText("creem topup failed: %s", err.Error()))
		return errors.New("top-up failed")
	}
	syncCreditUserQuotaCache(topUp.UserId, quota, common.LogText("creem topup"))

	RecordTopupLog(topUp.UserId, common.NewMessage("{{provider}} top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{"provider": "Creem", "quota": quota, "amount": fmt.Sprintf("%.2f", topUp.Money)}), callerIp, topUp.PaymentMethod, PaymentMethodCreem)

	return nil
}

func RechargeWaffo(tradeNo string, callerIp string, payment ...ProcessorPayment) (err error) {
	if tradeNo == "" {
		return errors.New("payment order number not provided")
	}

	var quotaToAdd int
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error
		if err != nil {
			return errors.New("top-up order not found")
		}

		if topUp.PaymentProvider != PaymentProviderWaffo {
			return ErrPaymentMethodMismatch
		}

		if topUp.Status == common.TopUpStatusSuccess {
			return nil // 幂等：已成功直接返回
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("invalid top-up order status")
		}

		quotaToAdd, err = topUp.principal()
		if err != nil || quotaToAdd <= 0 {
			return ErrInvalidTopUpQuota
		}

		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}

		return topUp.credit(tx, &quotaToAdd, nil, topUp.recordProcessorPayment(payment)...)
	})

	if err != nil {
		common.SysError(common.LogText("waffo topup failed: %s", err.Error()))
		return errors.New("top-up failed")
	}
	syncCreditUserQuotaCache(topUp.UserId, quotaToAdd, common.LogText("waffo topup"))

	if quotaToAdd > 0 {
		RecordTopupLog(topUp.UserId, common.NewMessage("{{provider}} top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{"provider": "Waffo", "quota": logger.FormatQuota(quotaToAdd), "amount": fmt.Sprintf("%.2f", topUp.Money)}), callerIp, topUp.PaymentMethod, PaymentMethodWaffo)
	}

	return nil
}

func RechargeWaffoPancake(tradeNo string, payment ...ProcessorPayment) (err error) {
	if tradeNo == "" {
		return errors.New("payment order number not provided")
	}

	var quotaToAdd int
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		err := lockForUpdate(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error
		if err != nil {
			return errors.New("top-up order not found")
		}

		if topUp.PaymentProvider != PaymentProviderWaffoPancake {
			return ErrPaymentMethodMismatch
		}

		if topUp.Status == common.TopUpStatusSuccess {
			return nil
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("invalid top-up order status")
		}

		quotaToAdd, err = topUp.principal()
		if err != nil || quotaToAdd <= 0 {
			return ErrInvalidTopUpQuota
		}

		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}

		return topUp.credit(tx, &quotaToAdd, nil, topUp.recordProcessorPayment(payment)...)
	})

	if err != nil {
		common.SysError(common.LogText("waffo pancake topup failed: %s", err.Error()))
		return errors.New("top-up failed")
	}
	syncCreditUserQuotaCache(topUp.UserId, quotaToAdd, common.LogText("waffo pancake topup"))

	if quotaToAdd > 0 {
		RecordLog(topUp.UserId, LogTypeTopup, common.NewMessage("{{provider}} top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{"provider": "Waffo Pancake", "quota": logger.FormatQuota(quotaToAdd), "amount": fmt.Sprintf("%.2f", topUp.Money)}))
	}

	return nil
}

const FDESandboxPending = "sandbox_pending"

// Keep the provider lookup key out of the public trade number and API responses.
// Embedding preserves the original pricing snapshot used by credit.
type FDEOrderSnapshot struct {
	Corporate         bool                 `json:"fde_corporate,omitempty"`
	Changes           map[string]FDEChange `json:"fde_changes,omitempty"`
	ReversedFen       int64                `json:"fde_reversed_fen,omitempty"`
	HeldFen           int64                `json:"fde_held_fen,omitempty"`
	WithheldQuota     int                  `json:"fde_withheld_quota,omitempty"`
	WithheldPrincipal int                  `json:"fde_withheld_principal,omitempty"`
	VIPRules
	SessionID string `json:"fde_checkout_session"`
}

func PendingFDEOrders(ctx context.Context, sandbox bool, cutoff int64, after int) ([]TopUp, error) {
	status, prefix := common.TopUpStatusPending, "fde_live_stripe_"
	if sandbox {
		status, prefix = FDESandboxPending, "fde_sandbox_stripe_"
	}
	var orders []TopUp
	// A literal prefix range keeps underscores from acting as LIKE wildcards.
	err := DB.WithContext(ctx).Select("id", "trade_no", "vip_snapshot", "amount", "fixed_amounts").
		Where("id > ? AND status = ? AND create_time <= ?", after, status, cutoff).
		Where("payment_provider = ? AND payment_method = ?", PaymentProviderStripe, PaymentMethodStripe).
		Where("trade_no >= ? AND trade_no < ?", prefix, prefix+"g").
		Order("id ASC").Limit(50).Find(&orders).Error
	return orders, err
}

// SettleFDETopUp applies only a signed, session-bound CNY payment. The
// conditional transition also protects SQLite, where FOR UPDATE is unavailable.
func SettleFDETopUp(tradeNo string, amount int64, status, callerIP string, sandbox bool, paidAt ...int64) error {
	pending := common.TopUpStatusPending
	if sandbox {
		pending = FDESandboxPending
		status = "sandbox_" + status
	}
	var order TopUp
	var credited int
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockFDEOrder(tx, tradeNo, &order); err != nil {
			return err
		}
		if order.PaymentProvider != PaymentProviderStripe || order.Amount != amount || order.PrincipalQuota <= 0 || order.VIPSnapshot == "" {
			return ErrPaymentMethodMismatch
		}
		if order.Status != pending {
			if order.Status == status || order.Status == common.TopUpStatusSuccess || order.Status == "sandbox_success" {
				return nil
			}
			return ErrTopUpStatusInvalid
		}
		if order.FixedAmounts && status == common.TopUpStatusSuccess && (len(paidAt) != 1 || paidAt[0] <= 0) {
			return ErrPaymentMethodMismatch
		}
		order.Status, order.CompleteTime = status, common.GetTimestamp()
		if len(paidAt) > 0 && paidAt[0] > 0 && status == common.TopUpStatusSuccess {
			order.CompleteTime = paidAt[0]
		}
		result := tx.Model(&TopUp{}).Where("id = ? AND status = ?", order.Id, pending).Updates(map[string]any{"status": status, "complete_time": order.CompleteTime})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrTopUpStatusInvalid
		}
		if sandbox || status != common.TopUpStatusSuccess {
			return nil
		}
		credited = order.PrincipalQuota
		return order.credit(tx, &credited, nil, fmt.Sprintf("%d.00", amount))
	})
	if err != nil || credited == 0 {
		return err
	}
	credited += order.partnerBonusDelta
	syncCreditUserQuotaCache(order.UserId, credited, common.LogText("stripe topup"))
	RecordTopupLog(order.UserId, common.NewMessage("Online top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}", map[string]any{"quota": logger.FormatQuota(credited), "amount": amount}), callerIP, PaymentMethodStripe, PaymentProviderStripe)
	return nil
}
