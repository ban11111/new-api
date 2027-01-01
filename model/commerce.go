package model

import (
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// A node-local activation file lets operators stage both compatible binaries
// before opening the new checkout to traffic. Never cache activation by node.
func CommerceEnabled() bool {
	if v := ActiveRuntime.Load(); v != nil {
		return *v.Config.Commerce
	}
	if !common.GetEnvOrDefaultBool("STARLACE_COMMERCE", false) {
		return false
	}
	path := os.Getenv("STARLACE_COMMERCE_FLAG")
	if path == "" {
		return true
	}
	data, err := os.ReadFile(path)
	return err == nil && strings.TrimSpace(string(data)) == "true"
}

const partnerRate = 500
const (
	campaignPersonal = "personal"
	campaignPartner  = "partner"
)

type CommerceAccount struct {
	UserID     int   `gorm:"primaryKey;autoIncrement:false" json:"-"`
	Corporate  bool  `json:"corporate"`
	Partner    bool  `json:"partner"`
	SettledFen int64 `json:"settled_fen"`
}

type CommerceAction struct {
	ID          int
	UserID      int `gorm:"index"`
	Actor       int
	Action      string
	InviterID   int
	Retroactive bool
	AmountFen   int64
	Reference   *string `gorm:"uniqueIndex;size:100"`
	CreatedAt   int64
}

type CommerceInfo struct {
	CommerceAccount
	InviterID  int   `json:"inviter_id"`
	PartnerBPS int   `json:"partner_bps"`
	CashFen    int64 `json:"cash_fen"`
}

func commerceInfo(tx *gorm.DB, id int) (CommerceInfo, error) {
	var info CommerceInfo
	var user User
	if err := tx.Select("id", "inviter_id").First(&user, id).Error; err != nil {
		return info, err
	}
	info.InviterID = user.InviterId
	info.PartnerBPS = partnerRate
	if err := tx.Where("user_id = ?", id).Limit(1).Find(&info.CommerceAccount).Error; err != nil {
		return info, err
	}
	info.UserID = id
	if info.Partner {
		var gross int64
		if err := tx.Model(&ReferralPayment{}).Joins("JOIN referrals ON referrals.id = referral_payments.referral_id").Where("referrals.inviter = ?", id).Select("COALESCE(SUM(referral_payments.cash_fen),0)").Scan(&gross).Error; err != nil {
			return info, err
		}
		info.CashFen = gross - info.SettledFen
	}
	return info, nil
}

func GetCommerceInfo(id int) (CommerceInfo, error) { return commerceInfo(DB, id) }

func fixedAmounts(tx *gorm.DB, id int, sandbox bool) ([]int64, bool, error) {
	var account CommerceAccount
	if err := tx.Where("user_id = ?", id).Limit(1).Find(&account).Error; err != nil {
		return nil, false, err
	}
	pending, success, prefix := common.TopUpStatusPending, common.TopUpStatusSuccess, "fde_live_stripe_"
	if sandbox {
		pending, success, prefix = FDESandboxPending, "sandbox_success", "fde_sandbox_stripe_"
	}
	var history struct {
		Trial int64
		Total int64
	}
	err := tx.Model(&TopUp{}).Where("fixed_amounts = ?", true).Select("COUNT(*) AS total, COUNT(CASE WHEN amount = 30 AND status = ? THEN 1 END) AS trial", pending).
		Where("user_id = ? AND status IN ? AND payment_provider = ? AND trade_no >= ? AND trade_no < ?", id, []string{pending, success}, PaymentProviderStripe, prefix, prefix+"g").Scan(&history).Error
	if err != nil {
		return nil, false, err
	}
	if history.Trial > 0 {
		return []int64{}, account.Corporate, nil
	}
	if account.Corporate {
		return []int64{1000, 2000, 5000}, true, nil
	}
	if history.Total > 0 {
		return []int64{100, 200, 500}, false, nil
	}
	return []int64{30, 100, 200, 500}, false, nil
}
func FixedTopUpAmounts(id int, sandbox bool) ([]int64, error) {
	amounts, _, err := fixedAmounts(DB, id, sandbox)
	return amounts, err
}

func paidOrders(tx *gorm.DB, id int) ([]TopUp, error) {
	var orders []TopUp
	const prefix = "fde_live_stripe_"
	err := tx.Where("fixed_amounts = ?", true).Where("user_id = ? AND status = ? AND payment_provider = ? AND payment_method = ? AND trade_no >= ? AND trade_no < ?", id, common.TopUpStatusSuccess, PaymentProviderStripe, PaymentMethodStripe, prefix, prefix+"g").Order("id").Find(&orders).Error
	return orders, err
}

func NetPaidFen(id int) (int64, error) {
	return netPaidFen(DB, id)
}
func netPaidFen(tx *gorm.DB, id int) (int64, error) {
	orders, err := paidOrders(tx, id)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, o := range orders {
		var snapshot FDEOrderSnapshot
		if err := common.UnmarshalJsonStr(o.VIPSnapshot, &snapshot); err != nil {
			return 0, err
		}
		if o.Amount <= 0 || o.Amount > 5000 || snapshot.SessionID == "" {
			continue
		}
		total += max(0, o.Amount*100-snapshot.ReversedFen-snapshot.HeldFen)
	}
	return total, nil
}

func enrollCampaign(tx *gorm.DB, u *User, inviter int, retro bool, boundAt int64) error {
	if !operation_setting.ValidCNYRate(operation_setting.USDExchangeRate) || !operation_setting.ValidCNYRate(common.QuotaPerUnit) {
		return ErrInvalidLinePricing
	}
	var profile CommerceAccount
	if err := tx.Where("user_id = ?", inviter).Limit(1).Find(&profile).Error; err != nil {
		return err
	}
	r := Referral{Invitee: u.Id, Inviter: inviter, Campaign: campaignPersonal, Starts: u.CreatedAt, Ends: u.CreatedAt + 90*86400, HoldSeconds: int64(ReferralDelay / time.Second), Unit: decimal.NewFromFloat(common.QuotaPerUnit).Div(decimal.NewFromFloat(operation_setting.USDExchangeRate)).String()}
	if !retro {
		r.IgnoreBefore = boundAt
	}
	if profile.Partner {
		r.Campaign = campaignPartner
		r.Ends = 0
		r.RateBPS = partnerRate
		r.HoldSeconds = 0
		if r.IgnoreBefore > 0 {
			var prior int64
			if err := tx.Model(&TopUp{}).Where("user_id = ? AND fixed_amounts = ? AND status = ? AND amount > ?", u.Id, true, common.TopUpStatusSuccess, 30).Count(&prior).Error; err != nil {
				return err
			}
			if prior > 0 {
				r.FirstOrderID = -1
			}
		}
	}
	if err := tx.Create(&r).Error; err != nil {
		return err
	}
	if !retro {
		return nil
	}
	orders, err := paidOrders(tx, u.Id)
	if err != nil {
		return err
	}
	for _, o := range orders {
		if err := r.applyPurchase(tx, &o); err != nil {
			return err
		}
	}
	return nil
}

// The amount and account type are frozen during the locked reservation.
// Provider reversals are deducted from the full entitlement, once per order.
func (r *Referral) applyPurchase(tx *gorm.DB, o *TopUp) error {
	if !o.FixedAmounts || !strings.HasPrefix(o.TradeNo, "fde_live_stripe_") || o.Amount == 30 || o.CompleteTime < r.Starts || r.Ends > 0 && o.CompleteTime >= r.Ends {
		return nil
	}
	var s FDEOrderSnapshot
	if err := common.UnmarshalJsonStr(o.VIPSnapshot, &s); err != nil {
		return err
	}
	if s.SessionID == "" || o.Amount <= 0 || o.Amount > 5000 {
		return nil
	}
	p := ReferralPayment{TopUpID: o.Id, ReferralID: r.ID, PaidFen: o.Amount * 100, RefundedFen: s.HeldFen + s.ReversedFen, Due: o.CompleteTime + r.HoldSeconds}
	if p.RefundedFen < 0 || p.RefundedFen > p.PaidFen {
		return ErrInvalidTopUpQuota
	}
	if r.Campaign == campaignPartner {
		if err := r.applyFirstBonus(tx, o); err != nil {
			return err
		}
	}
	if o.CompleteTime < r.IgnoreBefore {
		// A delayed callback can predate an administrator's non-retroactive
		// binding. This payment consumes eligibility but earns no commission.
		return tx.Save(r).Error
	}
	r.NetFen += p.PaidFen - p.RefundedFen
	if r.Campaign == campaignPartner {
		p.CashFen = ((p.PaidFen-p.RefundedFen)*r.RateBPS + 5000) / 10000
	} else {
		unit, err := decimal.NewFromString(r.Unit)
		if err != nil || !unit.IsPositive() {
			return ErrInvalidLinePricing
		}
		fixed := int64(10)
		if s.Corporate {
			fixed = 100
		}
		p.FullQuota, err = common.WalletQuotaFromDecimalStrict(unit.Mul(decimal.NewFromInt(fixed)))
		if err != nil {
			return err
		}
		reversed, err := fdeReversalQuota(p.FullQuota, p.RefundedFen, p.PaidFen)
		if err != nil {
			return err
		}
		p.Pending = p.FullQuota - reversed
		if r.Target > common.MaxWalletQuota-p.Pending {
			return ErrWalletQuotaLimitExceeded
		}
		r.Target += p.Pending
		r.Pending += p.Pending
		if p.Pending > 0 && (r.NextDue == 0 || r.NextDue > p.Due) {
			r.NextDue = p.Due
		}
	}
	if err := tx.Create(&p).Error; err != nil {
		return err
	}
	return tx.Save(r).Error
}

func (r *Referral) reversePurchase(tx *gorm.DB, p *ReferralPayment, fen int64, actor int) error {
	r.NetFen += p.RefundedFen - fen
	p.RefundedFen, p.AdjustedBy, p.AdjustedAt = fen, actor, common.GetTimestamp()
	if r.Campaign == campaignPartner {
		p.CashFen = ((p.PaidFen-fen)*r.RateBPS + 5000) / 10000
	} else {
		reversed, err := fdeReversalQuota(p.FullQuota, fen, p.PaidFen)
		if err != nil {
			return err
		}
		target := p.FullQuota - reversed
		delta := target - p.Credited - p.Pending
		r.Target += delta
		if p.CreditedAt > 0 {
			res := tx.Model(&User{}).Where("id = ? AND quota BETWEEN ? AND ?", r.Inviter, -common.MaxWalletQuota-delta, common.MaxWalletQuota-delta).Updates(map[string]any{"quota": gorm.Expr("quota + ?", delta), "aff_history": gorm.Expr("aff_history + ?", delta)})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return ErrWalletQuotaLimitExceeded
			}
			p.Credited = target
			r.Credited += delta
		} else {
			p.Pending = target
			r.Pending += delta
		}
	}
	if err := tx.Save(p).Error; err != nil {
		return err
	}
	if err := tx.Model(&ReferralPayment{}).Where("referral_id = ? AND pending > 0", r.ID).Select("COALESCE(MIN(due),0)").Scan(&r.NextDue).Error; err != nil {
		return err
	}
	return tx.Save(r).Error
}

func ApplyCommerceAction(a CommerceAction) error {
	if a.Actor <= 0 || a.UserID <= 0 || !CommerceEnabled() {
		return ErrInvalidTopUpQuota
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		ids := []int{a.UserID}
		if a.Action == "bind" {
			if a.InviterID <= 0 || a.InviterID == a.UserID {
				return ErrInvalidTopUpQuota
			}
			ids = append(ids, a.InviterID)
		}
		slices.Sort(ids)
		var users []User
		if err := lockForUpdate(tx).Select("id", "created_at", "status", "inviter_id").Where("id IN ?", ids).Order("id").Find(&users).Error; err != nil {
			return err
		}
		if len(users) != len(ids) {
			return gorm.ErrRecordNotFound
		}
		info, err := commerceInfo(tx, a.UserID)
		if err != nil {
			return err
		}
		switch a.Action {
		case "upgrade":
			info.Corporate = true
		case "partner":
			info.Partner = true
		case "settle":
			if !info.Partner || a.AmountFen <= 0 || a.AmountFen > info.CashFen || a.Reference == nil || len(*a.Reference) > 100 || strings.TrimSpace(*a.Reference) == "" {
				return ErrInvalidTopUpQuota
			}
			info.SettledFen += a.AmountFen
		case "bind":
			if info.InviterID != 0 {
				return ErrInvalidTopUpQuota
			}
			var u User
			for _, x := range users {
				if x.Id == a.UserID {
					u = x
				} else if x.Status != common.UserStatusEnabled {
					return ErrInvalidTopUpQuota
				}
			}
			seen := map[int]bool{u.Id: true}
			for ancestor := a.InviterID; ancestor > 0; {
				if seen[ancestor] || len(seen) > 1024 {
					return ErrInvalidTopUpQuota
				}
				seen[ancestor] = true
				var parent User
				if err := tx.Select("inviter_id").First(&parent, ancestor).Error; err != nil {
					return err
				}
				ancestor = parent.InviterId
			}
			if err := tx.Model(&u).Update("inviter_id", a.InviterID).Error; err != nil {
				return err
			}
			if err := tx.Model(&User{}).Where("id = ?", a.InviterID).Update("aff_count", gorm.Expr("aff_count + 1")).Error; err != nil {
				return err
			}
			if err := enrollCampaign(tx, &u, a.InviterID, a.Retroactive, common.GetTimestamp()); err != nil {
				return err
			}
		default:
			return errors.New("invalid action")
		}
		if a.Action != "bind" {
			if err := tx.Save(&info.CommerceAccount).Error; err != nil {
				return err
			}
		}
		return tx.Create(&a).Error
	})
	if err == nil && a.Action == "bind" && a.Retroactive {
		_ = invalidateUserCache(a.UserID)
	}
	return err
}

const firstBonusFen int64 = 1000

// InvitationPreview describes the offer for a new signup. Only enrollment
// determines the actual campaign, even if the inviter changes after this check.
type InvitationPreview struct {
	Valid         bool  `json:"valid"`
	FirstBonusFen int64 `json:"first_bonus_fen,omitempty"`
}

func PreviewInvitation(code string, live bool) (InvitationPreview, error) {
	if len(code) < 4 || len(code) > 32 || !OrdinaryReferralsEnabled() {
		return InvitationPreview{}, nil
	}
	var inviter User
	result := DB.Select("id").Where("aff_code = ? AND status = ?", code, common.UserStatusEnabled).Limit(1).Find(&inviter)
	if result.Error != nil || result.RowsAffected == 0 {
		return InvitationPreview{}, result.Error
	}
	preview := InvitationPreview{Valid: true}
	if live && CommerceEnabled() {
		var account CommerceAccount
		if err := DB.Select("partner").Where("user_id = ?", inviter.Id).Limit(1).Find(&account).Error; err != nil {
			return InvitationPreview{}, err
		}
		if account.Partner {
			preview.FirstBonusFen = firstBonusFen
		}
	}
	return preview, nil
}

// An offer is a preview. Multiple pending checkouts may qualify, but only
// one successful payment owns the credit, ordered by Stripe event time.
func FirstBonusOffer(tx *gorm.DB, userID int) (int64, int, error) {
	var r Referral
	result := tx.Where("invitee = ? AND campaign = ? AND first_order_id = ?", userID, campaignPartner, 0).Limit(1).Find(&r)
	if result.Error != nil || result.RowsAffected == 0 {
		return 0, 0, result.Error
	}
	q, err := r.partnerBonusQuota()
	return firstBonusFen, q, err
}

func (r *Referral) partnerBonusQuota() (int, error) {
	unit, err := decimal.NewFromString(r.Unit)
	if err != nil || !unit.IsPositive() {
		return 0, ErrInvalidLinePricing
	}
	q, err := common.WalletQuotaFromDecimalStrict(unit.Mul(decimal.NewFromInt(firstBonusFen)).Shift(-2))
	if err != nil || q <= 0 {
		return 0, ErrInvalidLinePricing
	}
	return q, nil
}

// The user is locked before any FDE order. If a callback arrives late, move
// the existing award rather than crediting a second one. A refund never
// restores eligibility, even when the award is fully reversed.
func (r *Referral) applyFirstBonus(tx *gorm.DB, o *TopUp) error {
	if r.FirstOrderID < 0 || r.FirstOrderID > 0 && (o.CompleteTime > r.FirstPaidAt || o.CompleteTime == r.FirstPaidAt && o.Id >= r.FirstOrderID) {
		return nil
	}
	quota, err := r.partnerBonusQuota()
	if err != nil {
		return err
	}
	var previousNet int
	if r.FirstOrderID > 0 {
		var previous TopUp
		if err := lockForUpdate(tx).Where("user_id = ?", o.UserId).First(&previous, r.FirstOrderID).Error; err != nil {
			return err
		}
		if previous.BonusQuota != quota {
			return ErrInvalidTopUpQuota
		}
		previousNet, err = previous.setPartnerBonus(tx, 0)
		if err != nil {
			return err
		}
	}
	var nextNet int
	r.FirstOrderID, r.FirstPaidAt = -1, o.CompleteTime
	if o.CompleteTime >= r.IgnoreBefore {
		nextNet, err = o.setPartnerBonus(tx, quota)
		if err != nil {
			return err
		}
		r.FirstOrderID = o.Id
	}
	delta := previousNet + nextNet
	if delta != 0 {
		res := tx.Model(&User{}).Where("id = ? AND quota BETWEEN ? AND ?", o.UserId, -common.MaxWalletQuota-delta, common.MaxWalletQuota-delta).Update("quota", gorm.Expr("quota + ?", delta))
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrWalletQuotaLimitExceeded
		}
	}
	o.partnerBonusDelta = delta
	return nil
}

// Use the same cumulative proportional rounding as ApplyFDEChange, including
// partial refunds and outstanding disputes that predate a retroactive bind.
func (o *TopUp) setPartnerBonus(tx *gorm.DB, quota int) (int, error) {
	var s FDEOrderSnapshot
	if !o.FixedAmounts || o.Amount <= 30 || o.Amount > 5000 || o.PrincipalQuota <= 0 || quota < 0 || quota > common.MaxWalletQuota-o.PrincipalQuota || common.UnmarshalJsonStr(o.VIPSnapshot, &s) != nil {
		return 0, ErrInvalidTopUpQuota
	}
	blocked, total := s.HeldFen+s.ReversedFen, o.Amount*100
	withdrawn, err := fdeReversalQuota(o.PrincipalQuota+quota, blocked, total)
	if err != nil {
		return 0, err
	}
	delta := quota - o.BonusQuota + s.WithheldQuota - withdrawn
	s.WithheldQuota = withdrawn
	raw, err := common.Marshal(s)
	if err != nil {
		return 0, err
	}
	o.VIPSnapshot = string(raw)
	o.BonusQuota = quota
	o.PartnerBonusFen = 0
	if quota > 0 {
		o.PartnerBonusFen = firstBonusFen - (firstBonusFen*blocked+total/2)/total
	}
	return delta, tx.Model(o).Updates(map[string]any{"bonus_quota": quota, "partner_bonus_fen": o.PartnerBonusFen, "vip_snapshot": o.VIPSnapshot}).Error
}
