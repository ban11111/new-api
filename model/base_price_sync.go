package model

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	BasePriceSyncOption = "BasePriceSync"
	BasePricePresetPath = "/llm-metadata/api/newapi/ratio_config-v1-base.json"
	baseMode            = "billing_setting.billing_mode"
	baseExpr            = "billing_setting.billing_expr"
)

type PriceSchedule struct {
	ReferenceOnly bool  `json:"reference_only"`
	Enabled       bool  `json:"enabled"`
	Hour          int   `json:"hour"`
	Interval      int   `json:"interval"`
	Next          int64 `json:"next"`
}

var priceZone = time.FixedZone("UTC+8", 8*3600)

func (s *PriceSchedule) advance(now time.Time) error {
	if s.Hour < 0 || s.Hour > 23 || !slices.Contains([]int{1, 6, 12, 24}, s.Interval) {
		return ErrInvalidLinePricing
	}
	s.Next = 0
	if s.Enabled {
		d := now.In(priceZone)
		slot := time.Date(d.Year(), d.Month(), d.Day(), s.Hour%s.Interval, 0, 0, 0, priceZone)
		for !slot.After(now) {
			slot = slot.Add(time.Duration(s.Interval) * time.Hour)
		}
		s.Next = slot.Unix()
	}
	return nil
}

type BasePriceState struct {
	Catalog  *CatalogReport                `json:"catalog,omitempty"`
	Version  int64                         `json:"version"`
	Schedule PriceSchedule                 `json:"schedule"`
	Sources  map[string]common.PriceSource `json:"sources,omitempty"`
	History  []PriceRun                    `json:"history"`
	Pending  []PriceDiff                   `json:"pending"`
}

type PriceRun struct {
	Failed     []string    `json:"failed,omitempty"`
	ID         int64       `json:"id"`
	At         int64       `json:"at"`
	Action     string      `json:"action"`
	Failure    string      `json:"failure,omitempty"`
	Missing    []string    `json:"missing,omitempty"`
	Unchanged  int         `json:"unchanged"`
	Changes    []PriceDiff `json:"changes"`
	RolledBack bool        `json:"rolled_back,omitempty"`
}

type PriceDiff struct {
	URL         string              `json:"url,omitempty"`
	Exchange    float64             `json:"exchange,omitempty"`
	Verified    bool                `json:"verified,omitempty"`
	SourceOnly  bool                `json:"source_only,omitempty"`
	Name        string              `json:"name"`
	Reason      string              `json:"reason,omitempty"`
	Before      string              `json:"before"`
	After       string              `json:"after"`
	Version     string              `json:"version"`
	Saved       PricingValues       `json:"saved,omitempty"`
	PriorSource *common.PriceSource `json:"prior_source,omitempty"`
}

type PriceFeed struct {
	Publishers  map[string][]OfficialRate
	Failed      []string
	URL         string
	Failure     string
	Expressions map[string]string
	Reference   map[string]map[string]float64
}

type PriceSyncRequest struct {
	ReferenceOnly *bool         `json:"reference_only,omitempty"`
	Version       int64         `json:"version"`
	Action        string        `json:"action"`
	Schedule      PriceSchedule `json:"schedule"`
	Digest        string        `json:"digest"`
	Model         string        `json:"model"`
	Run           int64         `json:"run"`
}

var syncState atomic.Pointer[BasePriceState]

func currentSync() *BasePriceState {
	if s := syncState.Load(); s != nil {
		return s
	}
	return &BasePriceState{Schedule: PriceSchedule{Hour: 4, Interval: 24}}
}

func publishPriceSync(s *BasePriceState) {
	for {
		prev := syncState.Load()
		if prev != nil && s.Version <= prev.Version {
			return
		}
		if syncState.CompareAndSwap(prev, s) {
			return
		}
	}
}

func PriceSyncDue() bool {
	s := currentSync().Schedule
	return common.CurrentLinePricing().Enabled && s.Enabled && s.Next > 0 && s.Next <= time.Now().Unix()
}

func basePriceSource(name, fingerprint string) *common.PriceSource {
	if src, ok := common.CurrentLinePricing().Sources[name]; ok && src.Fingerprint == fingerprint {
		return &src
	}
	if src, ok := currentSync().Sources[name]; ok && src.Fingerprint == fingerprint {
		return &src
	}
	return nil
}

func decodePriceSync(raw string) (*BasePriceState, error) {
	s := &BasePriceState{Schedule: PriceSchedule{Hour: 4, Interval: 24}}
	err := common.UnmarshalJsonStr(raw, s)
	return s, err
}

func ReadPriceSync(db *gorm.DB) (*BasePriceState, error) {
	var row Option
	if err := db.Where(commonKeyCol+" = ?", BasePriceSyncOption).Find(&row).Error; err != nil {
		return nil, err
	}
	if row.Key == "" {
		return decodePriceSync("{}")
	}
	return decodePriceSync(row.Value)
}

// A shared model has a global base and completely independent custom prices.
// Multiple channels on the same line still contribute only one base price.
func BasePriceModels(db *gorm.DB, policy *common.LinePricing) (map[string]bool, error) {
	var rows []Ability
	if err := db.Select(commonGroupCol+", model").Where("enabled = ?", true).Find(&rows).Error; err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, a := range rows {
		if a.Model != "" {
			_, custom := policy.Custom[a.Group]
			// A multiplier was quoted against a specific preset. Do not silently
			// substitute a different provider's rate on a scheduled refresh.
			names[a.Model] = names[a.Model] || (!custom && policy.ModelMultiplier(a.Group, a.Model) == 1)
		}
	}
	return names, nil
}

// Only simple sums of unit rates, fixed prices and known tiers
// may be imported. Never evaluate arbitrary remote expressions. Retain the
// complete condition tree and dimension order when comparing coefficients.
var (
	wrappedFixed   = regexp.MustCompile(`^tier\(\s*"[a-zA-Z0-9_.-]+"\s*,\s*(fixed\([0-9.]+\))\s*\)$`)
	priceTerm      = regexp.MustCompile(`^(p|c|cr|cc|cc1h|cc12h|ai|ao|img|img_cr|img_o|ai_cr)\s*\*\s*([0-9]+(?:\.[0-9]+)?)$`)
	priceTier      = regexp.MustCompile(`^tier\(\s*"[a-zA-Z0-9_.-]+"\s*,\s*([^()]+)\)\s*`)
	priceCondition = regexp.MustCompile(`^len\s*(?:<=|<|>=|>)\s*[1-9][0-9]{0,9}\s*\?\s*`)
	priceFixed     = regexp.MustCompile(`^fixed\(\s*([0-9]+(?:\.[0-9]+)?)\s*\)$`)
)

type rateCard struct {
	free  bool
	shape string
	rates []decimal.Decimal
	first map[string]float64
}

func parsePriceCard(expr string) (rateCard, bool) {
	var card rateCard
	if len(expr) > 4096 {
		return card, false
	}
	rest := strings.TrimSpace(expr)
	peak := strings.HasPrefix(rest, deepSeekPeak+" ? ")
	if peak {
		rest = strings.TrimPrefix(rest, deepSeekPeak+" ? ")
	}
	if m := wrappedFixed.FindStringSubmatch(rest); m != nil {
		rest = m[1]
	}
	if m := priceFixed.FindStringSubmatch(rest); m != nil {
		v, err := decimal.NewFromString(m[1])
		return rateCard{shape: "fixed", rates: []decimal.Decimal{v}, free: v.IsZero()}, !peak && err == nil && v.LessThanOrEqual(decimal.NewFromInt(1000000))
	}
	for tier := 0; tier < 16; tier++ {
		cond := priceCondition.FindString(rest)
		rest = rest[len(cond):]
		if peak {
			if cond != "" || tier > 1 {
				return card, false
			}
			if tier == 0 {
				cond = "peak?"
			}
		}
		sum := rest
		m := priceTier.FindStringSubmatch(rest)
		if m != nil {
			sum = m[1]
			rest = rest[len(m[0]):]
		} else if cond != "" || tier > 0 {
			return card, false
		} else {
			rest = ""
		}
		card.shape += "|" + strings.Join(strings.Fields(cond), "")
		rates := map[string]float64{}
		amounts := map[string]decimal.Decimal{}
		for term := range strings.SplitSeq(sum, "+") {
			part := priceTerm.FindStringSubmatch(strings.TrimSpace(term))
			if part == nil {
				return card, false
			}
			v, err := decimal.NewFromString(part[2])
			if _, dup := amounts[part[1]]; dup || err != nil || v.GreaterThan(decimal.NewFromInt(1000000)) || v.IsPositive() && v.InexactFloat64() == 0 {
				return card, false
			}
			card.free = card.free || v.IsZero()
			amounts[part[1]] = v
			rates[part[1]] = v.InexactFloat64()
		}
		for _, k := range slices.Sorted(maps.Keys(amounts)) {
			card.shape += ":" + k
			card.rates = append(card.rates, amounts[k])
		}
		if tier == 0 {
			card.first = rates
		}
		if cond == "" {
			return card, rest == ""
		}
		if !strings.HasPrefix(rest, ":") {
			return card, false
		}
		rest = strings.TrimSpace(rest[1:])
	}
	return card, false
}

func (card rateCard) confirmedBy(ref map[string]float64) bool {
	if ref["p"] <= 0 || ref["c"] <= 0 || len(ref) != len(card.first) || len(card.rates) != len(ref) {
		return false
	}
	for key, v := range ref {
		rate, ok := card.first[key]
		if !ok || v <= 0 || rate != v {
			return false
		}
	}
	return true
}

func priceReviewReason(old, next rateCard) string {
	if old.shape != next.shape {
		return "structure"
	}
	for i, v := range old.rates {
		if next.rates[i].Sub(v).Abs().GreaterThan(v.Mul(decimal.New(3, -1))) {
			return "limit"
		}
	}
	return ""
}

func priceRevision(values map[string]map[string]any, name string) string {
	return ModelPricingVersion(PricingValues{"configured": modelPricingValues(values, name), "effective": effectiveModelPricing(values, name)})
}

func (run PriceRun) Digest() string { return ModelPricingVersion(PricingValues{"run": run}) }

func planBasePrices(values map[string]map[string]any, names map[string]bool, feed PriceFeed) PriceRun {
	run := PriceRun{Failure: feed.Failure, Failed: feed.Failed}
	if feed.Failure != "" {
		return run
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if !names[name] {
			continue
		}
		prev := effectiveModelPricing(values, name)
		before, _ := prev[baseExpr].(string)
		src := basePriceSource(name, ModelPricingVersion(prev))
		d := PriceDiff{Name: name, Before: before, After: feed.Expressions[name], URL: feed.URL, Version: priceRevision(values, name)}
		rows := feed.Publishers[name]
		if len(rows) > 0 {
			d.URL = rows[0].URL
			if rows[0].Currency == "CNY" {
				d.Exchange = operation_setting.USDExchangeRate
			}
			d.After = publisherExpression(rows, d.Exchange)
		} else if src != nil && !src.Preset && src.URL != feed.URL {
			// A missing publisher page cannot downgrade an already confirmed tariff.
			d.After = ""
		}
		next, valid := parsePriceCard(d.After)
		if !valid || d.After == "" {
			run.Missing = append(run.Missing, name)
			continue
		}
		saved := modelPricingValues(values, name)
		draft := maps.Clone(saved)
		draft[baseMode], draft[baseExpr] = billing_setting.BillingModeTieredExpr, d.After
		if validateModelPricing(name, draft, saved) != nil {
			run.Missing = append(run.Missing, name)
			continue
		}
		old, ok := parsePriceCard(before)
		if prev[baseMode] != billing_setting.BillingModeTieredExpr {
			d.Before = ""
			ok = false
		}
		same := ok && old.shape == next.shape && slices.EqualFunc(old.rates, next.rates, decimal.Decimal.Equal)
		d.Reason = "structure"
		if ok {
			d.Reason = priceReviewReason(old, next)
		}
		d.Verified = len(rows) > 0 || next.confirmedBy(feed.Reference[name])
		if !d.Verified {
			d.Reason = "reference"
		}
		if next.free || ok && old.free {
			d.Reason = "free"
			d.Verified = false
		}
		if same {
			if !d.Verified || src != nil && !src.Preset && (src.URL == d.URL || len(rows) > 0 && src.URL != feed.URL) {
				run.Unchanged++
				continue
			}
			// Add provenance without materializing built-ins or rewriting equivalent expressions.
			d.SourceOnly = true
			d.After = before
		}
		run.Changes = append(run.Changes, d)
	}
	return run
}

func PreviewBasePrices(feed PriceFeed) (PriceRun, error) {
	policy := common.CurrentLinePricing()
	if !policy.Enabled {
		return PriceRun{}, ErrInvalidLinePricing
	}
	names, err := BasePriceModels(DB, policy)
	if err != nil {
		return PriceRun{}, err
	}
	values, _, _, err := readModelPricingMaps(DB)
	if err != nil {
		return PriceRun{}, err
	}
	return planBasePrices(values, names, feed), nil
}

func lockPriceSync(tx *gorm.DB, s *BasePriceState) error {
	seed := Option{Key: BasePriceSyncOption, Value: "{}"}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
		return err
	}
	locked, err := ReadPriceSync(lockForUpdate(tx))
	if err != nil {
		return err
	}
	if locked.Version != s.Version {
		return ErrModelPricingConflict
	}
	*s = *locked
	s.Version++
	return nil
}

func savePriceSync(tx *gorm.DB, s *BasePriceState) error {
	raw, err := common.Marshal(s)
	if err != nil {
		return err
	}
	return tx.Model(&Option{}).Where(commonKeyCol+" = ?", BasePriceSyncOption).Update("value", string(raw)).Error
}

func (run PriceRun) hasWrites() bool {
	return slices.ContainsFunc(run.Changes, func(d PriceDiff) bool { return d.Reason == "" && !d.SourceOnly })
}

// A decision refers to a server-side proposal or a previous run. No prices,
// sources or versions of individual models are accepted from the client.
func (s *BasePriceState) decision(req PriceSyncRequest) (PriceRun, error) {
	run := PriceRun{}
	switch req.Action {
	case "approve":
		for i, d := range s.Pending {
			if d.Name != req.Model {
				continue
			}
			s.Pending = slices.Delete(s.Pending, i, i+1)
			d.Reason = ""
			run.Changes = []PriceDiff{d}
			return run, nil
		}
	case "rollback":
		for i := range s.History {
			past := &s.History[i]
			if past.ID != req.Run || past.RolledBack || past.Action == "rollback" {
				continue
			}
			for _, d := range past.Changes {
				if d.Reason != "" {
					continue
				}
				d.Before, d.After = d.After, d.Before
				run.Changes = append(run.Changes, d)
			}
			if len(run.Changes) > 0 {
				past.RolledBack = true
				return run, nil
			}
		}
	}
	return run, ErrModelPricingConflict
}

func (s *BasePriceState) applyRun(run *PriceRun, names map[string]bool, values map[string]map[string]any, url string) error {
	if s.Sources == nil {
		s.Sources = map[string]common.PriceSource{}
	}
	for i := range run.Changes {
		d := &run.Changes[i]
		if !names[d.Name] || d.Version != priceRevision(values, d.Name) {
			return ErrModelPricingConflict
		}
		if d.Reason != "" {
			s.Pending = append(s.Pending, *d)
			continue
		}
		if run.Action != "rollback" && d.Exchange != 0 && d.Exchange != operation_setting.USDExchangeRate {
			return ErrModelPricingConflict
		}
		old := modelPricingValues(values, d.Name)
		draft := maps.Clone(old)
		if run.Action == "rollback" {
			for _, key := range []string{baseExpr, baseMode} {
				delete(draft, key)
				if v, ok := d.Saved[key]; ok {
					draft[key] = v
				}
			}
			delete(s.Sources, d.Name)
			if d.PriorSource != nil {
				s.Sources[d.Name] = *d.PriorSource
			}
		} else {
			d.Saved = PricingValues{}
			for _, key := range []string{baseExpr, baseMode} {
				if v, ok := old[key]; ok {
					d.Saved[key] = v
				}
			}
			if prior, ok := s.Sources[d.Name]; ok {
				d.PriorSource = &prior
			}
			if !d.SourceOnly {
				draft[baseMode], draft[baseExpr] = billing_setting.BillingModeTieredExpr, d.After
			}
		}
		if err := validateModelPricing(d.Name, draft, old); err != nil {
			return err
		}
		replaceModelPricing(values, d.Name, draft)
		d.Version = priceRevision(values, d.Name)
		if run.Action != "rollback" {
			sourceURL := d.URL
			if sourceURL == "" {
				sourceURL = url
			}
			s.Sources[d.Name] = common.PriceSource{URL: sourceURL, Preset: !d.Verified, Date: time.Unix(run.At, 0).In(priceZone).Format(time.DateOnly), Fingerprint: ModelPricingVersion(effectiveModelPricing(values, d.Name))}
		}
	}
	return nil
}

func UpdatePriceSync(req PriceSyncRequest, feed PriceFeed) (*BasePriceState, error) {
	s := &BasePriceState{Version: req.Version}
	if req.Action == "schedule" {
		if err := req.Schedule.advance(time.Now()); err != nil {
			return nil, err
		}
		err := DB.Transaction(func(tx *gorm.DB) error {
			if err := lockPriceSync(tx, s); err != nil {
				return err
			}
			// Older clients omit the mode. Never silently turn automatic charging changes back on.
			mode := s.Schedule.ReferenceOnly
			if req.ReferenceOnly != nil {
				mode = *req.ReferenceOnly
			}
			s.Schedule = req.Schedule
			s.Schedule.ReferenceOnly = mode
			return savePriceSync(tx, s)
		})
		if err == nil {
			publishPriceSync(s)
			BumpSyncTopic(SyncTopicOptions)
		}
		return s, err
	}
	err := transactModelPricing([]string{baseExpr, baseMode}, s, func(tx *gorm.DB, values map[string]map[string]any) error {
		var row Option
		if err := lockForUpdate(tx).Where(commonKeyCol+" = ?", LinePricingOption).Take(&row).Error; err != nil {
			return err
		}
		var policy common.LinePricing
		if common.UnmarshalJsonStr(row.Value, &policy) != nil || !policy.Enabled {
			return ErrInvalidLinePricing
		}
		if s.Schedule.ReferenceOnly && (req.Action == "sync" || req.Action == "scheduled") {
			return ErrModelPricingConflict
		}
		names, err := BasePriceModels(tx, &policy)
		if err != nil {
			return err
		}
		now := time.Now()
		var run PriceRun
		switch req.Action {
		case "scheduled", "sync":
			if req.Action == "scheduled" {
				if !s.Schedule.Enabled || s.Schedule.Next == 0 || s.Schedule.Next > now.Unix() {
					return ErrModelPricingConflict
				}
				if err := s.Schedule.advance(now); err != nil {
					return err
				}
			}
			run = planBasePrices(values, names, feed)
			if run.Digest() != req.Digest && run.Failure == "" {
				return ErrModelPricingConflict
			}
			if run.Failure == "" {
				s.Pending = nil
			}
		case "approve", "rollback":
			run, err = s.decision(req)
			if err != nil {
				return err
			}
		default:
			return ErrInvalidLinePricing
		}
		run.ID, run.At, run.Action = s.Version, now.Unix(), req.Action
		if err := s.applyRun(&run, names, values, feed.URL); err != nil {
			return err
		}
		s.History = append([]PriceRun{run}, s.History[:min(9, len(s.History))]...)
		return nil
	})
	return s, err
}
