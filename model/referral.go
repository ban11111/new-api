package model

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Each enrollment freezes v1 terms and the conversion rate at signup.
// Turning off enrollment does not forfeit existing rewards.
const (
	ReferralWindow = 30 * 24 * time.Hour
	ReferralDelay  = 24 * time.Hour
)

type Referral struct {
	IgnoreBefore int64  `json:"-"`
	FirstOrderID int    `json:"-"`
	FirstPaidAt  int64  `json:"-"`
	CashFen      int64  `gorm:"-" json:"cash_fen"`
	Campaign     string `json:"campaign,omitempty" gorm:"size:16"`
	ID           int    `json:"id"`
	Invitee      int    `gorm:"uniqueIndex" json:"-"`
	Inviter      int    `gorm:"index" json:"-"`
	Starts       int64  `json:"-"`
	Ends         int64  `json:"ends"`
	MinimumFen   int64  `json:"-"`
	CapFen       int64  `json:"-"`
	RateBPS      int64  `json:"-"`
	HoldSeconds  int64  `json:"-"`
	Unit         string `json:"-"`
	NetFen       int64  `json:"-"`
	Target       int    `gorm:"type:bigint" json:"-"`
	Credited     int    `gorm:"type:bigint" json:"credited"`
	Pending      int    `gorm:"type:bigint" json:"pending"`
	NextDue      int64  `gorm:"index" json:"next_due"`
}

type ReferralPayment struct {
	FullQuota   int `gorm:"type:bigint"`
	CashFen     int64
	ID          int
	TopUpID     int `gorm:"uniqueIndex"`
	ReferralID  int `gorm:"index"`
	PaidFen     int64
	RefundedFen int64
	AdjustedBy  int
	AdjustedAt  int64
	Due         int64
	Pending     int `gorm:"type:bigint"`
	Credited    int `gorm:"type:bigint"`
	CreditedAt  int64
}

func OrdinaryReferralsEnabled() bool {
	return (CommerceEnabled() || common.CurrentLinePricing().Enabled) && common.GetEnvOrDefaultBool("ORDINARY_REFERRALS_ENABLED", true)
}

func (u *User) createInvitedUser(tx *gorm.DB, inviter int) error {
	if err := tx.Create(u).Error; err != nil {
		return err
	}
	if inviter == u.Id && inviter > 0 {
		return ErrInvalidTopUpQuota
	}
	if inviter <= 0 || !OrdinaryReferralsEnabled() {
		return nil
	}
	u.ordinaryReferral = true
	if !operation_setting.ValidCNYRate(operation_setting.USDExchangeRate) || !operation_setting.ValidCNYRate(common.QuotaPerUnit) {
		return ErrInvalidLinePricing
	}
	result := tx.Model(&User{}).Where("id = ? AND status = ?", inviter, common.UserStatusEnabled).Update("aff_count", gorm.Expr("aff_count + 1"))
	if result.Error != nil || result.RowsAffected == 0 {
		return result.Error
	}
	if CommerceEnabled() {
		return enrollCampaign(tx, u, inviter, false, 0)
	}
	unit := decimal.NewFromFloat(common.QuotaPerUnit).Div(decimal.NewFromFloat(operation_setting.USDExchangeRate))
	return tx.Create(&Referral{
		Invitee: u.Id, Inviter: inviter,
		Starts: u.CreatedAt, Ends: u.CreatedAt + int64(ReferralWindow/time.Second),
		MinimumFen: 5000, CapFen: 2000, RateBPS: 500,
		HoldSeconds: int64(ReferralDelay / time.Second), Unit: unit.String(),
	}).Error
}

// Calculate the cumulative entitlement before rounding to wallet units.
// Each order can add at most the difference to the previous entitlement.
func (r *Referral) updateTarget() error {
	r.Target = 0
	if r.NetFen < r.MinimumFen {
		return nil
	}
	unit, err := decimal.NewFromString(r.Unit)
	if err != nil || !unit.IsPositive() {
		return ErrInvalidLinePricing
	}
	fen := decimal.Min(decimal.NewFromInt(r.NetFen).Mul(decimal.NewFromInt(r.RateBPS)).Shift(-4).Round(0), decimal.NewFromInt(r.CapFen))
	r.Target, err = common.WalletQuotaFromDecimalStrict(unit.Mul(fen).Shift(-2))
	return err
}

func (o *TopUp) recordReferral(tx *gorm.DB, payment, quoted string) error {
	if payment == "" || o.Amount <= 0 || o.PaymentProvider == "" || o.PaymentProvider == PaymentProviderBalance {
		return nil
	}
	var r Referral
	result := lockForUpdate(tx).Where("invitee = ? AND starts <= ? AND (ends > ? OR ends = 0)", o.UserId, o.CompleteTime, o.CompleteTime).Limit(1).Find(&r)
	if result.Error != nil || result.RowsAffected == 0 {
		return result.Error
	}
	if r.Campaign != "" {
		return r.applyPurchase(tx, o)
	}
	limit, err := decimal.NewFromString(quoted)
	if err != nil || !limit.IsPositive() {
		return nil
	}
	paid, err := decimal.NewFromString(payment)
	if err != nil || !paid.IsPositive() {
		return nil
	}
	paid = decimal.Min(paid, limit, decimal.NewFromInt(5000))
	p := ReferralPayment{TopUpID: o.Id, ReferralID: r.ID, PaidFen: paid.Shift(2).IntPart(), Due: o.CompleteTime + r.HoldSeconds}
	r.NetFen += p.PaidFen
	if err := r.updateTarget(); err != nil {
		return err
	}
	p.Pending = max(0, r.Target-r.Credited-r.Pending)
	r.Pending += p.Pending
	if p.Pending > 0 && (r.NextDue == 0 || p.Due < r.NextDue) {
		r.NextDue = p.Due
	}
	if err := tx.Create(&p).Error; err != nil {
		return err
	}
	return tx.Save(&r).Error
}

// Record the cumulative amount confirmed refunded by support. This never
// initiates a refund or debits a wallet. Paid excess offsets future earnings
// for this invitation and is returned for review.
func AdjustReferralRefund(trade string, fen int64, actor int) (int, error) {
	var excess int
	err := DB.Transaction(func(tx *gorm.DB) error {
		var order TopUp
		if err := tx.Select("id", "user_id").Where("trade_no = ?", trade).First(&order).Error; err != nil {
			return err
		}
		if actor <= 0 {
			return ErrInvalidTopUpQuota
		}
		var err error
		excess, err = adjustReferralPayment(tx, order, fen, actor)
		return err
	})
	return excess, err
}

// Actor zero denotes a verified provider adjustment, including releases.
func adjustReferralPayment(tx *gorm.DB, order TopUp, fen int64, actor int) (int, error) {
	var excess int
	var r Referral
	if err := lockForUpdate(tx).Where("invitee = ?", order.UserId).First(&r).Error; err != nil {
		return 0, err
	}
	var p ReferralPayment
	if err := lockForUpdate(tx).Where("top_up_id = ? AND referral_id = ?", order.Id, r.ID).First(&p).Error; err != nil {
		return 0, err
	}
	if actor == 0 && p.AdjustedBy > 0 && fen < p.RefundedFen {
		return 0, ErrInvalidTopUpQuota
	}
	if fen < 0 || fen > p.PaidFen || (actor > 0 && (fen == 0 || fen < p.RefundedFen)) {
		return 0, ErrInvalidTopUpQuota
	}
	if fen == p.RefundedFen {
		excess = max(0, r.Credited-r.Target)
		return excess, nil
	}
	if r.Campaign != "" {
		if actor > 0 {
			return 0, ErrInvalidTopUpQuota
		}
		return 0, r.reversePurchase(tx, &p, fen, actor)
	}
	r.NetFen -= fen - p.RefundedFen
	p.RefundedFen, p.AdjustedBy, p.AdjustedAt = fen, actor, common.GetTimestamp()
	if err := tx.Save(&p).Error; err != nil {
		return 0, err
	}
	if err := r.updateTarget(); err != nil {
		return 0, err
	}
	excess = max(0, r.Credited-r.Target)
	// Replay net purchases in order. A refund can move qualification to a later day.
	var rows []ReferralPayment
	if err := lockForUpdate(tx).Where("referral_id = ?", r.ID).Order("due, id").Find(&rows).Error; err != nil {
		return 0, err
	}
	r.NetFen, r.Pending, r.NextDue = 0, 0, 0
	for i := range rows {
		row := &rows[i]
		r.NetFen += row.PaidFen - row.RefundedFen
		if err := r.updateTarget(); err != nil {
			return 0, err
		}
		pending := max(0, r.Target-r.Credited-r.Pending)
		if pending != row.Pending {
			if err := tx.Model(row).Update("pending", pending).Error; err != nil {
				return 0, err
			}
		}
		r.Pending += pending
		if pending > 0 && r.NextDue == 0 {
			r.NextDue = row.Due
		}
	}
	return excess, tx.Save(&r).Error
}

func SettleReferrals(now int64) error {
	var ids []int
	if err := DB.Model(&Referral{}).Where("next_due > 0 AND next_due <= ?", now).Order("next_due, id").Limit(500).Pluck("id", &ids).Error; err != nil {
		return err
	}
	var failures []error
	for _, id := range ids {
		var r Referral
		var credit int
		err := DB.Transaction(func(tx *gorm.DB) error {
			if err := lockForUpdate(tx).First(&r, id).Error; err != nil {
				return err
			}
			if r.NextDue == 0 || r.NextDue > now {
				return nil
			}
			var payments []ReferralPayment
			if err := lockForUpdate(tx).Where("referral_id = ? AND pending > 0", id).Order("due, id").Find(&payments).Error; err != nil {
				return err
			}
			r.NextDue = 0
			for i := range payments {
				p := &payments[i]
				if p.Due > now {
					r.NextDue = p.Due
					break
				}
				credit += p.Pending
				p.Credited, p.CreditedAt, p.Pending = p.Pending, now, 0
				if err := tx.Save(p).Error; err != nil {
					return err
				}
			}
			if credit <= 0 || credit > r.Pending || credit > r.Target-r.Credited {
				return ErrInvalidTopUpQuota
			}
			eligible := tx.Where("status = ? AND aff_history <= ?", common.UserStatusEnabled, common.MaxWalletQuota-credit)
			if err := creditTopUpQuota(eligible, r.Inviter, credit, map[string]any{"aff_history": gorm.Expr("aff_history + ?", credit)}); err != nil {
				return err
			}
			r.Pending -= credit
			r.Credited += credit
			return tx.Save(&r).Error
		})
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if credit > 0 {
			syncCreditUserQuotaCache(r.Inviter, credit, common.LogText("referral reward"))
		}
	}
	return errors.Join(failures...)
}

type ReferralSummary struct {
	Partner    bool       `json:"partner" gorm:"-"`
	PartnerBPS int        `json:"partner_bps" gorm:"-"`
	CashFen    int64      `json:"cash_fen" gorm:"-"`
	SettledFen int64      `json:"settled_fen" gorm:"-"`
	Enabled    bool       `json:"enabled" gorm:"-"`
	Credited   int64      `json:"credited"`
	Pending    int64      `json:"pending"`
	NextDue    int64      `json:"next_due"`
	Qualified  int64      `json:"qualified"`
	Total      int64      `json:"total"`
	Items      []Referral `json:"items" gorm:"-"`
}

func GetReferralSummary(id, offset int) (ReferralSummary, error) {
	var s ReferralSummary
	q := DB.Model(&Referral{}).Where("inviter = ?", id)
	err := q.Session(&gorm.Session{}).Select(`COUNT(*) AS total,
 COALESCE(SUM(credited),0) AS credited, COALESCE(SUM(pending),0) AS pending,
 COALESCE(MIN(NULLIF(next_due,0)),0) AS next_due,
 COUNT(CASE WHEN target > 0 OR (campaign = 'partner' AND net_fen > 0) THEN 1 END) AS qualified`).Scan(&s).Error
	if err == nil && s.Total > 0 {
		err = q.Order("id DESC").Offset(offset).Limit(10).Find(&s.Items).Error
	}
	if err == nil && CommerceEnabled() {
		info, e := GetCommerceInfo(id)
		if e != nil {
			return s, e
		}
		s.Partner, s.PartnerBPS, s.CashFen, s.SettledFen = info.Partner, info.PartnerBPS, info.CashFen, info.SettledFen
		var ids []int
		for _, item := range s.Items {
			if item.Campaign == campaignPartner {
				ids = append(ids, item.ID)
			}
		}
		if len(ids) > 0 {
			var rows []struct {
				ReferralID int
				CashFen    int64
			}
			if err := DB.Model(&ReferralPayment{}).Select("referral_id, SUM(cash_fen) AS cash_fen").Where("referral_id IN ?", ids).Group("referral_id").Scan(&rows).Error; err != nil {
				return s, err
			}
			totals := make(map[int]int64, len(rows))
			for _, row := range rows {
				totals[row.ReferralID] = row.CashFen
			}
			for i := range s.Items {
				s.Items[i].CashFen = totals[s.Items[i].ID]
			}
		}
	}
	s.Enabled = OrdinaryReferralsEnabled()
	return s, err
}
