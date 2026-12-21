package model

import (
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const LinePricingOption = "LinePricing"

var ErrInvalidLinePricing = common.NewMessage("Invalid pricing or membership settings")

type VIPRules struct {
	PaymentCNY   string            `json:"payment_cny,omitempty"`
	MinimumQuota []int64           `json:"minimum_quota,omitempty"`
	Version      int64             `json:"version"`
	Enabled      bool              `json:"enabled"`
	Levels       []common.VIPLevel `json:"levels"`
}

func (r VIPRules) valid() bool {
	if !r.Enabled && len(r.Levels) == 0 {
		return true
	}
	if len(r.Levels) != 11 || r.Levels[0] != (common.VIPLevel{}) {
		return false
	}
	for i := 1; i < len(r.Levels); i++ {
		l, prev := r.Levels[i], r.Levels[i-1]
		if l.Threshold <= prev.Threshold || l.Threshold > common.MaxWalletQuota || l.BonusBPS < prev.BonusBPS || l.BonusBPS > common.MaxWalletQuota {
			return false
		}
	}
	return true
}

func CurrentVIPRules() VIPRules {
	if CommerceEnabled() {
		return VIPRules{}
	}
	return vipRulesFor(common.CurrentLinePricing())
}

// Keep the displayed thresholds and the qualifying lower bounds together in
// the order snapshot. Two deposits rounded to wallet units can otherwise be
// one unit short of the same amount paid as a single deposit.
func vipRulesFor(p *common.LinePricing) VIPRules {
	r := VIPRules{Version: p.Version, Enabled: p.Enabled && p.BonusEnabled, Levels: p.Levels}
	if !r.Enabled || !operation_setting.ValidCNYRate(operation_setting.USDExchangeRate) || !operation_setting.ValidCNYRate(common.QuotaPerUnit) {
		return r
	}
	unit := decimal.NewFromFloat(common.QuotaPerUnit)
	rate := decimal.NewFromFloat(operation_setting.USDExchangeRate)
	r.MinimumQuota = make([]int64, len(p.Levels))
	for i, l := range p.Levels {
		if i == 0 {
			continue
		}
		fen := decimal.NewFromInt(l.Threshold).Mul(rate).Shift(2).DivRound(unit, 0)
		minimum := fen.Sub(decimal.New(5, -1)).Mul(unit).Div(rate.Shift(2)).Ceil()
		r.MinimumQuota[i] = max(1, minimum.IntPart())
	}
	return r
}

func (r VIPRules) Level(total int64) int {
	if !r.Enabled {
		return 0
	}
	for i := len(r.Levels) - 1; i > 0; i-- {
		threshold := r.Levels[i].Threshold
		if len(r.MinimumQuota) == len(r.Levels) {
			threshold = r.MinimumQuota[i]
		}
		if total >= threshold {
			return i
		}
	}
	return 0
}

type VIPQuote struct {
	Principal int `json:"principal"`
	Bonus     int `json:"bonus"`
	Total     int `json:"total"`
	Level     int `json:"level"`
}

func (r VIPRules) Quote(previous int64, principal int) (VIPQuote, error) {
	q := VIPQuote{Principal: principal, Total: principal}
	if principal <= 0 || principal > common.MaxWalletQuota || previous < 0 || previous > common.MaxWalletQuota-int64(principal) {
		return q, ErrInvalidTopUpQuota
	}
	if !r.Enabled {
		return q, nil
	}
	if !r.valid() {
		return q, ErrInvalidLinePricing
	}
	q.Level = r.Level(previous + int64(principal))
	bonus, err := common.WalletQuotaFromDecimalStrict(decimal.NewFromInt(int64(principal)).Mul(decimal.NewFromInt(r.Levels[q.Level].BonusBPS)).Shift(-4))
	if err != nil || bonus < 0 || bonus > common.MaxWalletQuota-principal {
		return q, ErrTopUpQuotaLimitExceeded
	}
	q.Bonus = bonus
	q.Total += bonus
	return q, nil
}

func validateLinePricing(p *common.LinePricing) error {
	if p.Enabled && !operation_setting.ValidCNYRate(operation_setting.USDExchangeRate) {
		return ErrInvalidLinePricing
	}
	if !(VIPRules{Enabled: p.BonusEnabled, Levels: p.Levels}).valid() {
		return ErrInvalidLinePricing
	}
	for group, ratios := range p.ModelRatios {
		if !ratio_setting.ContainsGroupRatio(group) || p.CustomLine(group) {
			return ErrInvalidLinePricing
		}
		for name, ratio := range ratios {
			if name == "" || strings.TrimSpace(name) != name || !(ratio > 0 && ratio <= 1) {
				return ErrInvalidLinePricing
			}
		}
	}
	for group, prices := range p.Custom {
		if (p.Enabled && !ratio_setting.ContainsGroupRatio(group)) || prices == nil {
			return ErrInvalidLinePricing
		}
		for name, expr := range prices {
			if strings.TrimSpace(name) == "" || name != strings.TrimSpace(name) || strings.TrimSpace(expr) == "" {
				return ErrInvalidLinePricing
			}
			if err := validateModelPricing(name, PricingValues{"billing_setting.billing_mode": "tiered_expr", "billing_setting.billing_expr": expr}, nil); err != nil {
				return err
			}
		}
	}
	for name, s := range p.Sources {
		u, err := url.Parse(s.URL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || name == "" || len(s.Fingerprint) != 64 {
			return ErrInvalidLinePricing
		}
		if d, err := time.Parse(time.DateOnly, s.Date); err != nil || d.After(time.Now().Add(24*time.Hour)) {
			return ErrInvalidLinePricing
		}
	}
	return nil
}

type LinePricingPreview struct {
	Totals       map[int]int64                 `json:"totals"`
	Review       []int                         `json:"review"`
	Distribution [11]int                       `json:"distribution"`
	Overrides    map[string]map[string]float64 `json:"overrides"`
}

// Old Stripe orders used Money, Creem stored quota units directly and other
// gateways stored wallet units. Never infer a provider from an unknown method.
func (o *TopUp) principal() (int, error) {
	// New orders freeze the quoted principal. A unit change between checkout
	// and the callback must not change the purchased balance.
	if o.PrincipalQuota > 0 && o.VIPSnapshot != "" {
		return o.PrincipalQuota, nil
	}
	amount := decimal.NewFromInt(o.Amount)
	unit := decimal.NewFromFloat(common.QuotaPerUnit)
	switch o.PaymentProvider {
	case PaymentProviderStripe:
		amount = decimal.NewFromFloat(o.Money).Mul(unit)
	case PaymentProviderCreem:
	case PaymentProviderEpay, PaymentProviderWaffo, PaymentProviderWaffoPancake:
		amount = amount.Mul(unit)
	default:
		return 0, ErrInvalidTopUpQuota
	}
	return common.WalletQuotaFromDecimalStrict(amount)
}

func PreviewLinePricing(p *common.LinePricing, apply bool) (*LinePricingPreview, error) {
	if err := validateLinePricing(p); err != nil {
		return nil, err
	}
	rules := vipRulesFor(p)
	preview := &LinePricingPreview{Totals: map[int]int64{}, Overrides: ratio_setting.GetGroupRatioSetting().GroupGroupRatio.ReadAll()}
	groupPricingOptionMutex.Lock()
	defer groupPricingOptionMutex.Unlock()
	err := DB.Transaction(func(tx *gorm.DB) error {
		if apply {
			seed := Option{Key: LinePricingOption, Value: "{}"}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
				return err
			}
			var current Option
			if err := lockForUpdate(tx).Where(commonKeyCol+" = ?", LinePricingOption).First(&current).Error; err != nil {
				return err
			}
			var old common.LinePricing
			if common.UnmarshalJsonStr(current.Value, &old) != nil || p.Version != old.Version {
				return ErrModelPricingConflict
			}
		}
		if len(p.Sources) > 0 {
			values, _, _, err := readModelPricingMaps(tx)
			if err != nil {
				return err
			}
			for name, src := range p.Sources {
				if src == common.CurrentLinePricing().Sources[name] {
					continue
				}
				effective := effectiveModelPricing(values, name)
				if src.Fingerprint != ModelPricingVersion(effective) {
					return ErrModelPricingConflict
				}
				if effective["ModelRatio"] == nil && effective["ModelPrice"] == nil && effective["billing_setting.billing_expr"] == nil {
					return ErrInvalidLinePricing
				}
			}
		}
		var rows []TopUp
		// Subscription mirrors have neither wallet units nor a provider.
		err := tx.Where("status = ? AND (amount <> 0 OR payment_provider <> '') AND (principal_quota IS NULL OR principal_quota = 0)", common.TopUpStatusSuccess).FindInBatches(&rows, 500, func(_ *gorm.DB, _ int) error {
			ids := make([]int, 0, len(rows))
			for _, o := range rows {
				ids = append(ids, o.UserId)
			}
			var active []int
			if err := tx.Model(&User{}).Where("id IN ?", ids).Pluck("id", &active).Error; err != nil {
				return err
			}
			known := make(map[int]bool, len(active))
			for _, id := range active {
				known[id] = true
			}
			for _, o := range rows {
				principal, err := o.principal()
				// Legacy manual Creem completions multiplied Amount by QuotaPerUnit.
				// The order doesn't say whether it went through that path.
				if err != nil || principal <= 0 || !known[o.UserId] || o.Amount <= 0 || o.PaymentProvider == PaymentProviderCreem {
					preview.Review = append(preview.Review, o.Id)
					continue
				}
				if apply && p.Enabled {
					result := tx.Model(&TopUp{}).Where("id = ? AND (principal_quota IS NULL OR principal_quota = 0)", o.Id).Update("principal_quota", principal)
					if result.Error != nil {
						return result.Error
					}
					if result.RowsAffected != 1 {
						return ErrModelPricingConflict
					}
				}
				if preview.Totals[o.UserId] > common.MaxWalletQuota-int64(principal) {
					return ErrInvalidTopUpQuota
				}
				preview.Totals[o.UserId] += int64(principal)
			}
			return nil
		}).Error
		if err != nil {
			return err
		}
		var users []User
		err = tx.Select("id", "vip_principal").FindInBatches(&users, 500, func(_ *gorm.DB, _ int) error {
			for _, u := range users {
				delta := preview.Totals[u.Id]
				if u.VIPPrincipal > common.MaxWalletQuota-delta {
					return ErrInvalidTopUpQuota
				}
				total := u.VIPPrincipal + delta
				if total > 0 {
					preview.Totals[u.Id] = total
				}
				preview.Distribution[rules.Level(total)]++
				if apply && p.Enabled && delta > 0 {
					result := tx.Table("users").Where("id = ? AND vip_principal <= ?", u.Id, common.MaxWalletQuota-delta).Update("vip_principal", gorm.Expr("vip_principal + ?", delta))
					if result.Error != nil {
						return result.Error
					}
					if result.RowsAffected != 1 {
						return ErrInvalidTopUpQuota
					}
				}
			}
			return nil
		}).Error
		if err != nil || !apply {
			return err
		}
		next := *p
		next.Version++
		raw, err := common.Marshal(next)
		if err != nil {
			return err
		}
		return tx.Model(&Option{}).Where(commonKeyCol+" = ?", LinePricingOption).Update("value", string(raw)).Error
	})
	if err == nil && apply {
		p.Version++
		snapshot := *p
		common.PublishLinePricing(&snapshot)
		BumpSyncTopic(SyncTopicOptions)
		RefreshPricing()
	}
	return preview, err
}

// Call after the payment row has been locked and marked successful inside tx.
// Serialize distinct orders for the same user before calculating the new tier.
func (o *TopUp) credit(tx *gorm.DB, amount *int, updates map[string]any, paidCNY ...string) error {
	var u User
	if err := lockForUpdate(tx).Select("id", "vip_principal", "inviter_id").First(&u, o.UserId).Error; err != nil {
		return err
	}
	var rules VIPRules
	if o.VIPSnapshot != "" {
		if err := common.UnmarshalJsonStr(o.VIPSnapshot, &rules); err != nil {
			return err
		}
	}
	quote, err := rules.Quote(u.VIPPrincipal, *amount)
	if err != nil {
		return err
	}
	if err = creditTopUpQuota(tx, o.UserId, quote.Total, updates); err != nil {
		return err
	}
	result := tx.Table("users").Where("id = ? AND vip_principal = ?", o.UserId, u.VIPPrincipal).Update("vip_principal", u.VIPPrincipal+int64(*amount))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrModelPricingConflict
	}
	o.PrincipalQuota, o.BonusQuota, o.VIPLevel = quote.Principal, quote.Bonus, quote.Level
	*amount = quote.Total
	if err := tx.Save(o).Error; err != nil {
		return err
	}
	// Only signed processor callbacks supply the amount. Manual completions,
	// redemptions, subscriptions and bonus credits cannot earn commission.
	if u.InviterId > 0 && len(paidCNY) == 1 && rules.PaymentCNY != "" {
		return o.recordReferral(tx, paidCNY[0], rules.PaymentCNY)
	}
	return nil
}

func VIPPrincipalForUser(id int) (int64, error) {
	var user User
	err := DB.Select("vip_principal").First(&user, id).Error
	return user.VIPPrincipal, err
}
