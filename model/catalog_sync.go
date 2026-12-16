package model

import (
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
)

// OfficialRate is a display-only quote per million tokens, in the publisher's
// currency. It never becomes an expression, a PriceSource or a group override.
type OfficialRate struct {
	Model    string             `json:"model"`
	URL      string             `json:"url"`
	Currency string             `json:"currency"`
	Tier     string             `json:"tier,omitempty"`
	Rates    map[string]float64 `json:"rates"`
	Checked  int64              `json:"checked,omitempty"`
	Changed  bool               `json:"changed,omitempty"`
	Stale    bool               `json:"stale,omitempty"`
}

type CatalogReport struct {
	At         int64          `json:"at"`
	Metadata   []string       `json:"metadata"`
	Missing    []string       `json:"missing"`
	Unpriced   []string       `json:"unpriced"`
	Failed     []string       `json:"failed"`
	References []OfficialRate `json:"references"`
}

type CatalogFeed struct {
	Metadata   map[string]MetadataValues
	Vendors    map[string]Vendor
	References []OfficialRate
	Failed     []string
}

type CatalogPlan struct {
	CatalogReport
	Updates []MetadataSyncUpdate
	Vendors map[string]Vendor
}

func (p CatalogPlan) Digest() string {
	return ModelPricingVersion(PricingValues{"catalog": p})
}

// Only fill blank, descriptive fields on exact names. In particular, never
// shadow a visibility/endpoint rule, change routing or enable a disabled model.
func PlanCatalog(db *gorm.DB, names []string, feed CatalogFeed, previous *CatalogReport) (CatalogPlan, error) {
	plan := CatalogPlan{Vendors: map[string]Vendor{}}
	local, vendors, err := GetMetadataSyncState(db)
	if err != nil {
		return plan, err
	}
	byID := map[int]*Vendor{}
	for _, v := range vendors {
		byID[v.Id] = v
	}
	var rules []Model
	for _, m := range local {
		if m.NameRule != NameRuleExact {
			rules = append(rules, *m)
		}
	}
	plan.Failed = feed.Failed
	present := map[string]bool{}
	for _, name := range names {
		m := local[name]
		if m != nil && m.NameRule != NameRuleExact {
			continue
		}
		if m == nil && slices.ContainsFunc(rules, func(r Model) bool { return r.MatchesName(name) }) {
			continue
		}
		present[name] = true
		// The metadata opt-out protects the model record. Quotes are stored
		// separately, including for models with manually maintained cards.
		if m != nil && m.SyncOfficial == 0 {
			continue
		}
		up, ok := feed.Metadata[name]
		if !ok || up.NameRule != NameRuleExact || utf8.RuneCountInString(name) > 128 ||
			utf8.RuneCountInString(up.Tags) > 255 || utf8.RuneCountInString(up.Icon) > 128 ||
			utf8.RuneCountInString(up.Vendor) > 128 || len(up.Description) > 8192 {
			if m == nil {
				plan.Missing = append(plan.Missing, name)
			}
			continue
		}
		up.Status, up.Endpoints = 1, ""
		vendor := FindMetadataVendor(vendors, up.Vendor)
		if vendor == nil && up.Vendor != "" {
			if v, exists := feed.Vendors[up.Vendor]; exists {
				plan.Vendors[up.Vendor] = v
			} else {
				up.Vendor = ""
			}
		}
		var current *Vendor
		fields := []string{}
		if m != nil {
			current = byID[m.VendorID]
			if m.Description == "" && up.Description != "" {
				fields = append(fields, "description")
			}
			if m.Icon == "" && up.Icon != "" {
				fields = append(fields, "icon")
			}
			if m.Tags == "" && up.Tags != "" {
				fields = append(fields, "tags")
			}
			if m.VendorID == 0 && up.Vendor != "" {
				fields = append(fields, "vendor")
			}
			if len(fields) == 0 {
				continue
			}
		} else if strings.TrimSpace(up.Description) == "" && up.Icon == "" && up.Vendor == "" {
			plan.Missing = append(plan.Missing, name)
			continue
		}
		plan.Metadata = append(plan.Metadata, name)
		plan.Updates = append(plan.Updates, MetadataSyncUpdate{
			MetadataSyncSelection: MetadataSyncSelection{
				ModelName: name, Create: m == nil, Fields: fields,
				RecordVersion: MetadataRecordVersion(m, current, vendor),
			},
			Values: up,
		})
	}
	type key struct{ model, url string }
	fresh := map[key]bool{}
	type tierKey struct{ model, url, tier, currency string }
	oldRates := map[tierKey]map[string]float64{}
	if previous != nil {
		for _, r := range previous.References {
			oldRates[tierKey{r.Model, r.URL, r.Tier, r.Currency}] = r.Rates
		}
	}
	priced := map[string]bool{}
	for _, r := range feed.References {
		if !present[r.Model] {
			continue
		}
		if old, ok := oldRates[tierKey{r.Model, r.URL, r.Tier, r.Currency}]; ok {
			r.Changed = !maps.Equal(old, r.Rates)
		}
		fresh[key{r.Model, r.URL}] = true
		priced[r.Model] = true
		plan.References = append(plan.References, r)
	}
	if previous != nil {
		for _, r := range previous.References {
			if present[r.Model] && !fresh[key{r.Model, r.URL}] {
				r.Stale = true
				r.Changed = false
				plan.References = append(plan.References, r)
			}
		}
	}
	for _, name := range names {
		if present[name] && !priced[name] {
			plan.Unpriced = append(plan.Unpriced, name)
		}
	}
	return plan, nil
}

// Save the report and metadata in one versioned transaction. This path never
// calls transactModelPricing, even when the configured line also has a base.
func SyncCatalog(version int64, digest string, scheduled bool, feed CatalogFeed) (*BasePriceState, error) {
	s := &BasePriceState{Version: version}
	err := metadataTransaction(func(tx *gorm.DB) error {
		if err := lockPriceSync(tx, s); err != nil {
			return err
		}
		now := time.Now()
		if !s.Schedule.ReferenceOnly {
			return ErrModelPricingConflict
		}
		if scheduled {
			if !s.Schedule.Enabled || s.Schedule.Next <= 0 || s.Schedule.Next > now.Unix() {
				return ErrModelPricingConflict
			}
			if err := s.Schedule.advance(now); err != nil {
				return err
			}
		}
		names, err := configuredModelChannels(tx)
		if err != nil {
			return err
		}
		plan, err := PlanCatalog(lockForUpdate(tx), slices.Sorted(maps.Keys(names)), feed, s.Catalog)
		if err != nil {
			return err
		}
		if !scheduled && (digest == "" || digest != plan.Digest()) {
			return ErrModelPricingConflict
		}
		if len(plan.Updates) > 0 {
			if err := applyMetadataUpdates(tx, plan.Updates, plan.Vendors, &MetadataSyncResult{}); err != nil {
				return err
			}
		}
		plan.At = now.Unix()
		for i, r := range plan.References {
			if !r.Stale {
				plan.References[i].Checked = plan.At
			}
		}
		s.Catalog = &plan.CatalogReport
		return savePriceSync(tx, s)
	})
	if err == nil {
		publishPriceSync(s)
		BumpSyncTopic(SyncTopicOptions)
		if len(s.Catalog.Metadata) > 0 {
			InvalidatePricingCache()
		}
	}
	return s, err
}
