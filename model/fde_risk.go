package model

import (
	"errors"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Zero disables a limit. Pending orders reserve capacity until Stripe confirms
// expiry or failure. Refunds never reset the rolling gross-payment counter.
type FDELimits struct {
	Single, Daily, Warn int64
	Pending             int64
}

func (o *TopUp) checkFDELimits(tx *gorm.DB, limits FDELimits, fixed bool) (bool, error) {
	prefix, pending, success := "fde_live_stripe_", common.TopUpStatusPending, common.TopUpStatusSuccess
	if o.Status == FDESandboxPending {
		prefix, pending, success = "fde_sandbox_stripe_", FDESandboxPending, "sandbox_success"
	}
	if o.Amount <= 0 || o.Amount > 5000 || limits.Single < 0 || limits.Daily < 0 || limits.Warn < 0 || limits.Pending < 0 || (limits.Single > 0 && o.Amount > limits.Single) {
		return false, ErrTopUpQuotaLimitExceeded
	}
	if fixed {
		amounts, _, err := fixedAmounts(tx, o.UserId, o.Status == FDESandboxPending)
		if err != nil {
			return false, err
		}
		if !slices.Contains(amounts, o.Amount) {
			return false, ErrTopUpQuotaLimitExceeded
		}
	}
	var usage struct{ Gross, OpenCount int64 }
	err := tx.Model(&TopUp{}).Select("COALESCE(SUM(amount), 0) AS gross, COUNT(CASE WHEN status = ? THEN 1 END) AS open_count", pending).
		Where("user_id = ? AND payment_provider = ? AND payment_method = ?", o.UserId, PaymentProviderStripe, PaymentMethodStripe).
		Where("trade_no >= ? AND trade_no < ?", prefix, prefix+"g").
		Where("status = ? OR (status = ? AND complete_time > ?)", pending, success, common.GetTimestamp()-86400).
		Scan(&usage).Error
	if err != nil {
		return false, err
	}
	if usage.Gross < 0 || (limits.Pending > 0 && usage.OpenCount >= limits.Pending) || (limits.Daily > 0 && usage.Gross > limits.Daily-o.Amount) {
		return false, ErrTopUpQuotaLimitExceeded
	}
	return limits.Warn > 0 && usage.Gross <= limits.Warn && usage.Gross > limits.Warn-o.Amount, nil
}

func (o *TopUp) CheckFDELimits(limits FDELimits) error {
	_, err := o.checkFDELimits(DB, limits, CommerceEnabled())
	return err
}

func (o *TopUp) ReserveFDEOrder(rules VIPRules, sessionID string, limits FDELimits) (bool, error) {
	raw, err := common.Marshal(FDEOrderSnapshot{VIPRules: rules, SessionID: sessionID})
	if err != nil {
		return false, err
	}
	o.VIPSnapshot = string(raw)
	var warn bool
	err = DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := lockForUpdate(tx).Select("id").First(&user, o.UserId).Error; err != nil {
			return err
		}
		var limitErr error
		o.FixedAmounts = CommerceEnabled()
		warn, limitErr = o.checkFDELimits(tx, limits, o.FixedAmounts)
		if limitErr != nil {
			return limitErr
		}
		if o.FixedAmounts {
			if o.Amount > 30 && o.Status == common.TopUpStatusPending {
				offer, _, err := FirstBonusOffer(tx, o.UserId)
				if err != nil {
					return err
				}
				o.FirstBonusFen = offer
			}
			var account CommerceAccount
			if err := tx.Where("user_id = ?", o.UserId).Limit(1).Find(&account).Error; err != nil {
				return err
			}
			raw, err := common.Marshal(FDEOrderSnapshot{VIPRules: VIPRules{PaymentCNY: rules.PaymentCNY}, SessionID: sessionID, Corporate: account.Corporate})
			if err != nil {
				return err
			}
			o.VIPSnapshot = string(raw)
		}
		return tx.Create(o).Error
	})
	return warn, err
}

type FDEChange struct {
	Fen     int64  `json:"fen"`
	Status  string `json:"status"`
	Created int64  `json:"created"`
}

type FDEAdjustment struct {
	OrderID         int
	Changed         bool
	NegativeBalance bool
	ReferralExcess  int
}

// IsFDEDisputeID accepts both Stripe dispute prefixes, including the du_
// objects delivered by the wallet sandbox.
func IsFDEDisputeID(id string) bool {
	return len(id) > 3 && (strings.HasPrefix(id, "du_") || strings.HasPrefix(id, "dp_"))
}

func (s *FDEOrderSnapshot) applyChange(id string, next FDEChange, total int64) (bool, error) {
	if next.Fen <= 0 || next.Fen > total || next.Created <= 0 {
		return false, ErrPaymentMethodMismatch
	}
	refund := strings.HasPrefix(id, "re_")
	if refund {
		switch next.Status {
		case "succeeded", "failed", "canceled", "pending", "requires_action":
		default:
			return false, ErrPaymentMethodMismatch
		}
	} else if IsFDEDisputeID(id) {
		switch next.Status {
		case "needs_response", "under_review", "won", "lost", "warning_closed", "warning_needs_response", "warning_under_review", "prevented", "appeal_needs_response", "appeal_under_review":
		default:
			return false, ErrPaymentMethodMismatch
		}
	} else {
		return false, ErrPaymentMethodMismatch
	}
	if s.Changes == nil {
		s.Changes = map[string]FDEChange{}
	}
	if prev, ok := s.Changes[id]; ok {
		if prev.Fen != next.Fen {
			return false, ErrPaymentMethodMismatch
		}
		if next.Created < prev.Created || next.Status == prev.Status {
			return false, nil
		}
		switch prev.Status {
		case "won", "prevented", "failed", "canceled":
			return false, nil
		case "lost":
			if next.Status != "won" {
				return false, nil
			}
		case "warning_closed":
			if strings.HasPrefix(next.Status, "warning_") {
				return false, nil
			}
		case "succeeded":
			if next.Status != "failed" {
				return false, nil
			}
		}
	}
	s.Changes[id] = next
	var refundFen, held, lost int64
	for key, v := range s.Changes {
		if strings.HasPrefix(key, "re_") {
			if v.Status == "succeeded" {
				refundFen += v.Fen
			}
			continue
		}
		switch v.Status {
		case "lost":
			lost += v.Fen
		case "needs_response", "under_review", "appeal_needs_response", "appeal_under_review":
			held += v.Fen
		}
	}
	if refundFen > total {
		return false, ErrPaymentMethodMismatch
	}
	s.ReversedFen = min(total, refundFen+lost)
	s.HeldFen = min(total-s.ReversedFen, held)
	return true, nil
}

// Compute cumulative targets before subtracting prior adjustments so splitting
// a refund into installments cannot accumulate rounding drift.
func fdeReversalQuota(quota int, fen, total int64) (int, error) {
	if quota < 0 || quota > common.MaxWalletQuota || fen < 0 || fen > total || total <= 0 {
		return 0, ErrInvalidTopUpQuota
	}
	return common.WalletQuotaFromDecimalStrict(decimal.NewFromInt(int64(quota)).Mul(decimal.NewFromInt(fen)).DivRound(decimal.NewFromInt(total), 0))
}

// ApplyFDEChange stores the signed object's state and wallet deltas together.
// It never issues a refund at Stripe. Sandbox accounting stays in the snapshot.
func ApplyFDEChange(trade, sessionID, id string, change FDEChange, total int64, sandbox bool) (FDEAdjustment, error) {
	var result FDEAdjustment
	var inviter int
	var delta int
	var order TopUp
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockFDEOrder(tx, trade, &order); err != nil {
			return err
		}
		status, prefix := common.TopUpStatusSuccess, "fde_live_stripe_"
		if sandbox {
			status, prefix = "sandbox_success", "fde_sandbox_stripe_"
		}
		var s FDEOrderSnapshot
		if order.Status != status || !strings.HasPrefix(trade, prefix) || order.PaymentProvider != PaymentProviderStripe || order.PaymentMethod != PaymentMethodStripe || order.Amount <= 0 || order.Amount > 5000 || order.Amount*100 != total || order.PrincipalQuota <= 0 || order.BonusQuota < 0 || order.PrincipalQuota > common.MaxWalletQuota-order.BonusQuota || common.UnmarshalJsonStr(order.VIPSnapshot, &s) != nil || s.SessionID != sessionID {
			return ErrPaymentMethodMismatch
		}
		result.OrderID = order.Id
		changed, err := s.applyChange(id, change, total)
		if err != nil || !changed {
			return err
		}
		result.Changed = true
		blocked := s.ReversedFen + s.HeldFen
		quota, err := fdeReversalQuota(order.PrincipalQuota+order.BonusQuota, blocked, total)
		if err != nil {
			return err
		}
		principal, err := fdeReversalQuota(order.PrincipalQuota, blocked, total)
		if err != nil {
			return err
		}
		delta = s.WithheldQuota - quota
		vipDelta := s.WithheldPrincipal - principal
		s.WithheldQuota, s.WithheldPrincipal = quota, principal
		raw, err := common.Marshal(s)
		if err != nil {
			return err
		}
		updates := map[string]any{"vip_snapshot": string(raw)}
		if order.FixedAmounts && order.BonusQuota > 0 {
			updates["partner_bonus_fen"] = firstBonusFen - (firstBonusFen*blocked+total/2)/total
		}
		if err = tx.Model(&order).Updates(updates).Error; err != nil {
			return err
		}
		if sandbox {
			return nil
		}
		var u User
		if err = lockForUpdate(tx).Select("id", "quota", "vip_principal", "inviter_id").First(&u, order.UserId).Error; err != nil {
			return err
		}
		if u.Quota < -common.MaxWalletQuota || u.Quota > common.MaxWalletQuota || u.VIPPrincipal < 0 || u.VIPPrincipal > common.MaxWalletQuota || u.Quota+delta < -common.MaxWalletQuota || u.Quota+delta > common.MaxWalletQuota || u.VIPPrincipal+int64(vipDelta) < 0 || u.VIPPrincipal+int64(vipDelta) > common.MaxWalletQuota {
			return ErrWalletQuotaLimitExceeded
		}
		result.NegativeBalance = u.Quota+delta < 0
		if delta != 0 || vipDelta != 0 {
			update := tx.Table("users").Where("id = ? AND quota = ? AND vip_principal = ?", u.Id, u.Quota, u.VIPPrincipal).Updates(map[string]any{"quota": u.Quota + delta, "vip_principal": u.VIPPrincipal + int64(vipDelta)})
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected != 1 {
				return ErrModelPricingConflict
			}
		}
		if u.InviterId != 0 {
			var p ReferralPayment
			err = tx.Where("top_up_id = ?", order.Id).First(&p).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			inviter = u.InviterId
			result.ReferralExcess, err = adjustReferralPayment(tx, order, blocked, 0)
		}
		return err
	})
	if err == nil && inviter > 0 {
		_ = invalidateUserCache(inviter)
	}
	if err == nil && result.Changed && !sandbox && delta != 0 {
		if cacheIncrUserQuota(order.UserId, int64(delta)) != nil {
			common.SysError(common.LogText("Stripe wallet cache adjustment failed for order %d", order.Id))
			_ = invalidateUserCache(order.UserId)
		}
	}
	return result, err
}

// A late success may reassign a gift from another order. Lock the buyer
// first so simultaneous refunds cannot hold the old order while waiting
// for the same buyer. Legacy and sandbox orders have no transferable gift.
func lockFDEOrder(tx *gorm.DB, trade string, o *TopUp) error {
	var owner TopUp
	if err := tx.Select("user_id", "fixed_amounts").Where("trade_no = ?", trade).First(&owner).Error; err != nil {
		return err
	}
	if owner.FixedAmounts {
		var u User
		if err := lockForUpdate(tx).Select("id").First(&u, owner.UserId).Error; err != nil {
			return err
		}
	}
	return lockForUpdate(tx).Where("trade_no = ? AND user_id = ?", trade, owner.UserId).First(o).Error
}
