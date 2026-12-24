package controller

import (
	"cmp"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm/clause"
)

type evaluationRow struct {
	Bill                             *billCheck `json:",omitempty"`
	Balance                          *float64
	BalanceState, BalanceUnit        string
	ChannelID                        int
	Channel, Model                   string
	ProcurementGroup                 string `json:",omitempty"`
	ProcurementGroupID               string `json:",omitempty"`
	CatalogAt, QuotesAt              int64
	Stale, Listed, Configured, Added bool
	Change                           string
	Quotes                           []publicQuote
	Review                           model.UpstreamReview
	Samples                          struct {
		Total, Success, Correct, Matched int
		P95                              float64
	}
	Purchase, Sale              map[string]float64
	ImagePurchase               map[string]float64 `json:",omitempty"`
	Worst, Weighted, InputShare float64
	Limit                       string
	Ready                       bool
}

func firstTierRates(expr string, scale float64) map[string]float64 {
	if expr == "" || !(scale > 0) {
		return nil
	}
	vars := billingexpr.UsedVarsByHash(expr, billingexpr.ExprHashString(expr))
	rates := map[string]float64{}
	for k, p := range map[string]billingexpr.TokenParams{"p": {P: 1}, "c": {C: 1}, "cr": {CR: 1}, "cc": {CC: 1}, "cc1h": {CC1h: 1}, "cc12h": {CC12h: 1}} {
		if !vars[k] {
			continue
		}
		p.Len = 1
		v, _, err := billingexpr.RunExpr(expr, p)
		if err != nil || v < 0 || math.IsInf(v*scale, 0) || math.IsNaN(v) {
			return nil
		}
		rates[k] = v * scale
	}
	return rates
}

func (r *evaluationRow) assess() {
	r.Limit = "pass"
	for _, k := range []string{"p", "c", "cr", "cc", "cc1h", "cc12h"} {
		cost, a := r.Purchase[k]
		sale, b := r.Sale[k]
		if !a && !b && k != "p" && k != "c" {
			continue
		}
		if !a || !b || sale <= 0 {
			r.Limit = "unknown"
			continue
		}
		r.Worst = max(r.Worst, cost/sale)
	}
	if r.Worst > 0.60+1e-10 {
		r.Limit = "over"
	}
	r.Weighted = r.Purchase["p"]*r.InputShare + r.Purchase["c"]*(1-r.InputShare)
	rev := r.Review
	r.Ready = (r.Bill == nil || r.Bill.State == "matched") && r.Limit == "pass" && r.BalanceState != "empty" && r.BalanceState != "unknown" && r.Listed && !r.Stale && r.Change == "" && (rev.Grade == "A" || rev.Grade == "B") && rev.Capability && rev.Performance
}

func upstreamEvaluation() ([]evaluationRow, bool, error) {
	var channels []model.Channel
	var snapshots []model.UpstreamSnapshot
	var reviews []model.UpstreamReview
	db := model.DB
	if err := db.Select("id", "name", "models", "model_mapping", "group", "base_url").Where("status = ?", common.ChannelStatusEnabled).Order("id").Find(&channels).Error; err != nil {
		return nil, false, err
	}
	if err := db.Find(&snapshots).Error; err != nil {
		return nil, false, err
	}
	if err := db.Find(&reviews).Error; err != nil {
		return nil, false, err
	}
	byChannel := map[int]model.UpstreamSnapshot{}
	for _, s := range snapshots {
		byChannel[s.ChannelID] = s
	}
	byKey := map[string]model.UpstreamReview{}
	for _, v := range reviews {
		byKey[fmt.Sprintf("%d/%s", v.ChannelID, v.Model)] = v
	}
	var costs map[string]string
	dir := os.Getenv("TEXT_BILLING_SHADOW_DIR")
	rules, err := loadProcurementRules(dir)
	if err != nil {
		return nil, false, err
	}
	var history map[string]struct {
		Total, Success, Correct, Matched int
		P95                              float64
	}
	if dir != "" {
		if raw, err := os.ReadFile(filepath.Join(dir, "purchase.json")); err == nil {
			_ = common.Unmarshal(raw, &costs)
		}
		if raw, err := os.ReadFile(filepath.Join(dir, "upstream-history.json")); err == nil {
			_ = common.Unmarshal(raw, &history)
		}
	}
	shares := map[string]float64{}
	if model.LOG_DB != nil {
		var usage []struct {
			ModelName                 string
			Requests, Inputs, Outputs int64
		}
		if err := model.LOG_DB.Model(&model.Log{}).Select("model_name, COUNT(*) AS requests, SUM(prompt_tokens) AS inputs, SUM(completion_tokens) AS outputs").Where("type = ? AND created_at >= ?", model.LogTypeConsume, time.Now().Add(-7*24*time.Hour).Unix()).Group("model_name").Scan(&usage).Error; err != nil {
			return nil, false, err
		}
		for _, u := range usage {
			if u.Inputs+u.Outputs <= 0 {
				continue
			}
			w := min(float64(u.Requests)/100, 1)
			shares[u.ModelName] = .8*(1-w) + w*float64(u.Inputs)/float64(u.Inputs+u.Outputs)
		}
	}
	rows := []evaluationRow{}
	policy := common.CurrentLinePricing()
	for i := range channels {
		ch := &channels[i]
		s := byChannel[ch.Id]
		var ids []string
		var prices publicBook
		var delta upstreamChanges
		var mapping map[string]string
		_ = common.UnmarshalJsonStr(s.Catalog, &ids)
		_ = common.UnmarshalJsonStr(s.Quotes, &prices)
		_ = common.UnmarshalJsonStr(s.Changes, &delta)
		_ = common.UnmarshalJsonStr(ch.GetModelMapping(), &mapping)
		names := map[string]bool{}
		for _, id := range ids {
			names[id] = false
		}
		for _, name := range ch.GetModels() {
			names[name] = true
		}
		for name, configured := range names {
			id := cmp.Or(mapping[name], name)
			key := fmt.Sprintf("%d/%s", ch.Id, name)
			_, listed := slices.BinarySearch(ids, id)
			r := evaluationRow{ChannelID: ch.Id, Channel: ch.Name, Model: name, Configured: configured, Listed: listed, Added: delta.Added[id] > time.Now().Unix()-86400, CatalogAt: s.CatalogAt, QuotesAt: s.QuotesAt, Stale: s.Attempt == 0 || s.CatalogAt < s.Attempt || s.QuotesAt < s.Attempt || s.Attempt < time.Now().Unix()-7*3600, Review: byKey[key], Samples: history[key], Quotes: prices[id]}
			if delta.PriceChanged[id] > r.Review.ReviewedAt {
				r.Change = "price"
			}
			r.Balance, r.BalanceState, r.BalanceUnit = s.Balance, s.BalanceState, s.BalanceUnit
			r.InputShare = .8
			if share, ok := shares[name]; ok {
				r.InputShare = share
			}
			r.Purchase = firstTierRates(costs[key], 1)
			if configured && len(ch.GetGroups()) == 1 {
				expr, _ := billing_setting.GetBillingExpr(name)
				if policy.CustomLine(ch.Group) {
					expr = policy.Custom[ch.Group][name]
				} else if billing_setting.GetBillingMode(name) != billing_setting.BillingModeTieredExpr {
					expr = ""
				}
				r.Sale = firstTierRates(expr, ratio_setting.GetGroupRatio(ch.Group)*policy.ModelMultiplier(ch.Group, name)*operation_setting.USDExchangeRate)
			}
			origin := strings.TrimRight(ch.GetBaseURL(), "/")
			rule := rules[ch.Id].boundTo(delta)
			if configured && rule.matchesChannel(ch.Name, origin) {
				r.ProcurementGroup, r.ProcurementGroupID = rule.Group, rule.GroupID
			}
			if !rule.matchesInvoiceModel(name, id) {
				rule.Verified = nil
			}
			if delta.QuoteOrigin == origin || (len(rule.Verified[name]) > 0 && len(prices[id]) == 0) {
				r.applyProcurement(rule, origin, id)
			}
			if configured && origin == panshiOrigin {
				unit := 0.
				if rule.Origin == origin && rule.Name == ch.Name && rule.matchesInvoiceModel(name, id) {
					unit = rule.Unit
				}
				r.reconcilePanshi(delta.Panshi, id, unit)
			}
			r.assess()
			rows = append(rows, r)
		}
	}
	slices.SortStableFunc(rows, func(a, b evaluationRow) int {
		if a.Model != b.Model {
			return strings.Compare(a.Model, b.Model)
		}
		if a.Ready != b.Ready {
			if a.Ready {
				return -1
			}
			return 1
		}
		if (a.Weighted > 0) != (b.Weighted > 0) {
			if a.Weighted > 0 {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Weighted, b.Weighted)
	})
	return rows, max(byChannel[0].CatalogAt, byChannel[model.UpstreamScheduleID].CatalogAt) > time.Now().Unix(), nil
}

func sendUpstreamSummary(notify func(string) error) error {
	rows, _, err := upstreamEvaluation()
	if err != nil {
		return err
	}
	var opportunities []string
	count := 0
	for _, r := range rows {
		if r.Configured && r.Limit == "over" {
			count++
		}
		if (r.Added || r.Ready) && upstreamID.MatchString(r.Model) && len(opportunities) < 12 {
			opportunities = append(opportunities, fmt.Sprintf("%s #%d", r.Model, r.ChannelID))
		}
	}
	return notify(fmt.Sprintf("🔵 上游日报 · 已配置项超限 %d 项\n新增或合格候选（最多 12 项）\n%s", count, cmp.Or(strings.Join(opportunities, "\n"), "暂无")))
}

func GetUpstreamEvaluation(c *gin.Context) {
	rows, syncing, err := upstreamEvaluation()
	if err != nil {
		common.ApiErrorT(c, "Operation failed")
		return
	}
	common.ApiSuccess(c, gin.H{"rows": rows, "syncing": syncing})
}

func SaveUpstreamReview(c *gin.Context) {
	var review model.UpstreamReview
	if c.ShouldBindJSON(&review) != nil || !slices.Contains([]string{"A", "B", "C", "?"}, review.Grade) || len(review.Evidence) > 2000 || strings.TrimSpace(review.Evidence) == "" || !upstreamID.MatchString(review.Model) || review.ChannelID <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	var ch model.Channel
	var snapshot model.UpstreamSnapshot
	if err := model.DB.Select("id", "models").Where("id = ? AND status = ?", review.ChannelID, common.ChannelStatusEnabled).First(&ch).Error; err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if !slices.Contains(ch.GetModels(), review.Model) {
		var ids []string
		if model.DB.First(&snapshot, "channel_id = ?", review.ChannelID).Error != nil || common.UnmarshalJsonStr(snapshot.Catalog, &ids) != nil || !slices.Contains(ids, review.Model) {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}
	review.Reviewer = c.GetInt("id")
	review.ReviewedAt = time.Now().Unix()
	if err := model.DB.Clauses(clause.OnConflict{UpdateAll: true}).Create(&review).Error; err != nil {
		common.ApiErrorT(c, "Operation failed")
		return
	}
	common.ApiSuccess(c, review)
}
