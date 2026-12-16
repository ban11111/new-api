package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBasePriceReview(t *testing.T) {
	old := `len <= 200 ? tier("a", p * 1 + c * 10) : tier("b", p * 2 + cc12h * 4 + c * 20)`
	for _, tc := range []struct{ next, reason string }{
		{`len <= 200 ? tier("a", p * 0.7 + c * 13) : tier("b", p * 2 + cc12h * 5.2 + c * 20)`, ""},
		{`len <= 200 ? tier("a", p * 1 + c * 10) : tier("b", p * 2 + cc12h * 5.201 + c * 20)`, "limit"},
		{`len <= 100 ? tier("a", p * 1 + c * 10) : tier("b", p * 2 + cc12h * 4 + c * 20)`, "structure"},
		{`tier("a", p * 1 + ai * 8 + c * 10)`, "structure"},
		{`tier("a", p * 0 + c * 10)`, "free"},
		{`tier("a", p * 1 + p * 2)`, "skip"},
		{`header("X") == "free" ? 0 : p * 2`, "skip"},
	} {
		if tc.reason == "" || tc.reason == "structure" || tc.reason == "limit" {
			before, valid := parsePriceCard(old)
			require.True(t, valid)
			next, valid := parsePriceCard(tc.next)
			require.True(t, valid)
			assert.Equal(t, tc.reason, priceReviewReason(before, next))
			continue
		}
		values := defaultPricingMaps()
		values[baseMode]["test"] = "tiered_expr"
		values[baseExpr]["test"] = old
		run := planBasePrices(values, map[string]bool{"test": true}, PriceFeed{Expressions: map[string]string{"test": tc.next}})
		if tc.reason == "skip" {
			assert.Equal(t, []string{"test"}, run.Missing)
			continue
		}
		require.Len(t, run.Changes, 1)
		assert.Equal(t, tc.reason, run.Changes[0].Reason)
	}
	s := PriceSchedule{Enabled: true, Hour: 4, Interval: 24}
	now := time.Date(2026, 12, 13, 20, 0, 0, 0, time.UTC)
	require.NoError(t, s.advance(now))
	assert.Equal(t, now.Add(24*time.Hour).Unix(), s.Next)
}

func TestBasePriceSyncDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := useSystemTaskMatrixDB(t, dialect)
			oldType, oldPolicy, oldState := common.MainDatabaseType(), common.CurrentLinePricing(), syncState.Load()
			oldOptions := common.OptionMap
			common.OptionMap = map[string]string{}
			common.SetMainDatabaseType(common.DatabaseType(dialect))
			initCol()
			syncState.Store(nil)
			tables := []any{&Option{}, &Ability{}}
			t.Cleanup(func() {
				common.SetMainDatabaseType(oldType)
				initCol()
				common.PublishLinePricing(oldPolicy)
				syncState.Store(oldState)
				for _, k := range []string{baseMode, baseExpr} {
					v := oldOptions[k]
					if v == "" {
						v = "{}"
					}
					require.NoError(t, updateOptionMap(k, v))
				}
				common.OptionMap = oldOptions
				InvalidatePricingCache()
				require.NoError(t, db.Migrator().DropTable(tables...))
			})
			require.NoError(t, db.AutoMigrate(tables...))
			policy := &common.LinePricing{Enabled: true, Custom: map[string]map[string]string{"opaque": {"only": "p * 8", "shared": "p * 5"}}}
			common.PublishLinePricing(policy)
			raw, err := common.Marshal(policy)
			require.NoError(t, err)
			rows := []Option{{Key: LinePricingOption, Value: string(raw)}, {Key: "GroupRatio", Value: `{"default":0.5,"opaque":0.2}`}, {Key: baseMode, Value: `{"shared":"tiered_expr","jump":"tiered_expr","only":"tiered_expr","ref":"tiered_expr"}`}, {Key: baseExpr, Value: `{"shared":"p * 10 + c * 2","jump":"p * 8 + c * 2","only":"p * 99 + c * 2","ref":"p * 5 + c * 2"}`}}
			require.NoError(t, db.Create(&rows).Error)
			require.NoError(t, db.Create(&[]Ability{
				{Group: "opaque", Model: "only", Enabled: true}, {Group: "opaque", Model: "shared", Enabled: true},
				{Group: "default", Model: "shared", Enabled: true}, {Group: "default", Model: "shared", ChannelId: 2, Enabled: true},
				{Group: "default", Model: "jump", Enabled: true}, {Group: "default", Model: "ref", Enabled: true}, {Group: "default", Model: "missing", Enabled: true},
			}).Error)
			feed := PriceFeed{URL: "https://example.org/prices", Expressions: map[string]string{"only": "p * 100 + c * 2", "shared": "p * 11 + c * 2", "jump": "p * 4 + c * 2", "ref": "p * 6 + c * 2"}, Reference: map[string]map[string]float64{"ref": {"p": 7, "c": 2}, "shared": {"p": 11, "c": 2}, "jump": {"p": 4, "c": 2}}}
			run, err := PreviewBasePrices(feed)
			require.NoError(t, err)
			assert.Equal(t, []string{"missing"}, run.Missing)
			require.Len(t, run.Changes, 3)
			assert.Equal(t, "reference", run.Changes[1].Reason)
			req := PriceSyncRequest{Action: "sync", Digest: run.Digest()}
			feed.Expressions["shared"] = "p * 12 + c * 2"
			_, err = UpdatePriceSync(req, feed)
			require.ErrorIs(t, err, ErrModelPricingConflict)
			feed.Expressions["shared"] = "p * 11 + c * 2"
			state, err := UpdatePriceSync(req, feed)
			require.NoError(t, err)
			require.Len(t, state.Pending, 2)
			snapshot, err := GetModelPricingSnapshot([]string{"shared"})
			require.NoError(t, err)
			require.Len(t, snapshot.Entries, 1)
			require.NotNil(t, snapshot.Entries[0].Source)
			assert.False(t, snapshot.Entries[0].Source.Preset)
			assert.Equal(t, feed.URL, snapshot.Entries[0].Source.URL)
			_, err = UpdatePriceSync(req, feed)
			require.ErrorIs(t, err, ErrModelPricingConflict)
			state, err = UpdatePriceSync(PriceSyncRequest{Action: "approve", Version: state.Version, Model: "jump"}, feed)
			require.NoError(t, err)
			values, _, _, err := readModelPricingMaps(db)
			require.NoError(t, err)
			assert.Equal(t, map[string]any{"only": "p * 99 + c * 2", "shared": "p * 11 + c * 2", "jump": "p * 4 + c * 2", "ref": "p * 5 + c * 2"}, values[baseExpr])
			state, err = UpdatePriceSync(PriceSyncRequest{Action: "rollback", Version: state.Version, Run: 1}, feed)
			require.NoError(t, err)
			values, _, _, err = readModelPricingMaps(db)
			require.NoError(t, err)
			assert.Equal(t, "p * 10 + c * 2", values[baseExpr]["shared"])
			assert.NotContains(t, state.Sources, "shared")
			require.NoError(t, db.Model(&Option{}).Where(commonKeyCol+" = ?", baseExpr).Update("value", `{"jump":"p * 45"}`).Error)
			_, err = UpdatePriceSync(PriceSyncRequest{Action: "rollback", Version: state.Version, Run: 2}, feed)
			require.ErrorIs(t, err, ErrModelPricingConflict)
			state, err = UpdatePriceSync(PriceSyncRequest{Action: "sync", Version: state.Version}, PriceFeed{Failure: "BaseLLM"})
			require.NoError(t, err)
			assert.Equal(t, "BaseLLM", state.History[0].Failure)
			require.Len(t, state.Pending, 1)
			state, err = UpdatePriceSync(PriceSyncRequest{Version: state.Version, Action: "schedule", Schedule: PriceSchedule{Enabled: true, Hour: 4, Interval: 24}}, PriceFeed{})
			require.NoError(t, err)
			assert.Greater(t, state.Schedule.Next, time.Now().Unix())
			_, err = UpdatePriceSync(PriceSyncRequest{Version: state.Version, Action: "scheduled"}, feed)
			require.ErrorIs(t, err, ErrModelPricingConflict)
			require.Error(t, UpdateOption(BasePriceSyncOption, "{}"))
			// A scheduled provider change outranks a conflicting fallback, even
			// when the independent source is unavailable.
			state.Schedule.Next = time.Now().Unix() - 1
			raw, err = common.Marshal(state)
			require.NoError(t, err)
			require.NoError(t, db.Model(&Option{}).Where(commonKeyCol+" = ?", BasePriceSyncOption).Update("value", string(raw)).Error)
			feed = PriceFeed{Expressions: map[string]string{"shared": "p * 200"}, Publishers: map[string][]OfficialRate{"shared": {{URL: "https://vendor.test/pricing", Currency: "USD", Rates: map[string]float64{"p": 1, "c": 2}}}}}
			require.NoError(t, db.Model(&Option{}).Where(commonKeyCol+" = ?", baseExpr).Update("value", `{"shared":"p * 1 + c * 1.8"}`).Error)
			run, err = PreviewBasePrices(feed)
			require.NoError(t, err)
			state, err = UpdatePriceSync(PriceSyncRequest{Version: state.Version, Action: "scheduled", Digest: run.Digest()}, feed)
			require.NoError(t, err)
			require.Empty(t, state.Pending)
			assert.Greater(t, state.Schedule.Next, time.Now().Unix())
			billed, ok := billing_setting.GetBillingExpr("shared")
			require.True(t, ok)
			cost, _, err := billingexpr.RunExpr(billed, billingexpr.TokenParams{P: 2, C: 3})
			require.NoError(t, err)
			assert.Equal(t, 8.0, cost)
			snapshot, err = GetModelPricingSnapshot([]string{"shared"})
			require.NoError(t, err)
			require.NotNil(t, snapshot.Entries[0].Source)
			assert.Equal(t, "https://vendor.test/pricing", snapshot.Entries[0].Source.URL)
			assert.False(t, snapshot.Entries[0].Source.Preset)
			// An outage cannot replace a verified publisher price with a reseller quote.
			backup := PriceFeed{URL: "https://preset.test", Expressions: map[string]string{"shared": "p * 1.1 + c * 2"}, Reference: map[string]map[string]float64{"shared": {"p": 1.1, "c": 2}}}
			run, err = PreviewBasePrices(backup)
			require.NoError(t, err)
			assert.Empty(t, run.Changes)
			assert.Contains(t, run.Missing, "shared")
			for _, expected := range rows[:2] {
				var got Option
				require.NoError(t, db.Where(commonKeyCol+" = ?", expected.Key).First(&got).Error)
				assert.Equal(t, expected, got)
			}
		})
	}
}

func TestCatalogReferenceOnlyDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := useSystemTaskMatrixDB(t, dialect)
			oldType, oldState := common.MainDatabaseType(), syncState.Load()
			common.SetMainDatabaseType(common.DatabaseType(dialect))
			initCol()
			syncState.Store(nil)
			tables := []any{&Option{}, &Model{}, &Vendor{}, &Channel{}, &Ability{}}
			t.Cleanup(func() {
				common.SetMainDatabaseType(oldType)
				initCol()
				syncState.Store(oldState)
				InvalidatePricingCache()
				require.NoError(t, db.Migrator().DropTable(tables...))
			})
			require.NoError(t, db.AutoMigrate(tables...))
			names := []string{"disabled", "manual", "new", "private-1", "unknown"}
			require.NoError(t, db.Create(&Channel{Name: "fixture", Models: "disabled,manual,new,private-1,unknown"}).Error)
			require.NoError(t, db.Create(&[]Model{
				{ModelName: "manual", Description: "local", Endpoints: `["openai"]`},
				{ModelName: "private-", NameRule: NameRulePrefix},
				{ModelName: "disabled"},
			}).Error)
			require.NoError(t, db.Model(&Model{}).Where("model_name = ?", "disabled").Update("sync_official", 0).Error)
			require.NoError(t, db.Model(&Model{}).Where("model_name = ?", "private-").Update("status", 0).Error)
			frozen := []Option{
				{Key: LinePricingOption, Value: `{"enabled":true,"custom":{"custom":{"new":"p * 8"}}}`},
				{Key: "GroupRatio", Value: `{"default":0.5,"custom":1}`},
				{Key: baseMode, Value: `{"new":"tiered_expr"}`},
				{Key: baseExpr, Value: `{"new":"p * 2"}`},
			}
			require.NoError(t, db.Create(&frozen).Error)
			require.NoError(t, db.Create(&Option{Key: BasePriceSyncOption, Value: `{"schedule":{"enabled":true,"hour":4,"interval":24,"next":1,"reference_only":true},"pending":[{"name":"keep"}]}`}).Error)
			up := MetadataValues{Description: "publisher", Vendor: "Lab", Icon: "Test", Endpoints: `["other"]`}
			feed := CatalogFeed{Metadata: map[string]MetadataValues{"manual": up, "new": up, "disabled": up, "private-1": up}, Vendors: map[string]Vendor{"Lab": {Name: "Lab"}}, References: []OfficialRate{{Model: "new", URL: "https://example.org/price", Currency: "CNY", Rates: map[string]float64{"p": 9}}}}
			plan, err := PlanCatalog(db, names, feed, nil)
			require.NoError(t, err)
			assert.Equal(t, []string{"manual", "new"}, plan.Metadata)
			assert.Equal(t, []string{"unknown"}, plan.Missing)
			assert.Contains(t, plan.Unpriced, "disabled")
			assert.NotContains(t, plan.Unpriced, "private-1")
			require.NoError(t, db.Model(&Model{}).Where("model_name = ?", "manual").Update("tags", "edited").Error)
			_, err = SyncCatalog(0, plan.Digest(), false, feed)
			require.ErrorIs(t, err, ErrModelPricingConflict)
			var count int64
			require.NoError(t, db.Model(&Vendor{}).Count(&count).Error)
			assert.Zero(t, count)
			state, err := SyncCatalog(0, "", true, feed)
			require.NoError(t, err)
			assert.Greater(t, state.Schedule.Next, time.Now().Unix())
			require.Len(t, state.Catalog.References, 1)
			assert.NotZero(t, state.Catalog.References[0].Checked)
			assert.Equal(t, 9.0, state.Catalog.References[0].Rates["p"])
			require.Len(t, state.Pending, 1)
			assert.Equal(t, "keep", state.Pending[0].Name)
			rows, vendors, err := GetMetadataSyncState(db)
			require.NoError(t, err)
			require.Len(t, rows, 4)
			require.Len(t, vendors, 1)
			assert.Equal(t, "local", rows["manual"].Description)
			assert.Equal(t, "edited", rows["manual"].Tags)
			assert.Equal(t, `["openai"]`, rows["manual"].Endpoints)
			assert.Equal(t, "Test", rows["manual"].Icon)
			assert.Equal(t, "publisher", rows["new"].Description)
			assert.Empty(t, rows["new"].Endpoints)
			assert.Equal(t, 1, rows["new"].Status)
			assert.Empty(t, rows["disabled"].Description)
			assert.NotContains(t, rows, "private-1")
			_, err = SyncCatalog(state.Version, "", true, feed)
			require.ErrorIs(t, err, ErrModelPricingConflict)
			feed.References[0].Rates = map[string]float64{"p": 10}
			changed, err := PlanCatalog(db, names, feed, state.Catalog)
			require.NoError(t, err)
			require.Len(t, changed.References, 1)
			assert.True(t, changed.References[0].Changed)
			feed.References = nil
			plan, err = PlanCatalog(db, names, feed, state.Catalog)
			require.NoError(t, err)
			assert.Empty(t, plan.Metadata)
			next, err := SyncCatalog(state.Version, plan.Digest(), false, feed)
			require.NoError(t, err)
			require.Len(t, next.Catalog.References, 1)
			assert.True(t, next.Catalog.References[0].Stale)
			assert.Equal(t, state.Catalog.References[0].Checked, next.Catalog.References[0].Checked)
			// An older schedule editor must not silently re-enable billing writes.
			saved, err := UpdatePriceSync(PriceSyncRequest{Action: "schedule", Version: next.Version, Schedule: PriceSchedule{Hour: 4, Interval: 24, Enabled: true}}, PriceFeed{})
			require.NoError(t, err)
			assert.True(t, saved.Schedule.ReferenceOnly)
			_, err = UpdatePriceSync(PriceSyncRequest{Action: "sync", Version: saved.Version}, PriceFeed{Expressions: map[string]string{"new": "p * 3"}})
			require.ErrorIs(t, err, ErrModelPricingConflict)
			for _, expected := range frozen {
				var got Option
				require.NoError(t, db.Where(commonKeyCol+" = ?", expected.Key).First(&got).Error)
				assert.Equal(t, expected, got)
			}
		})
	}
}

func TestVerifiedPricePriority(t *testing.T) {
	old := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 7.3
	t.Cleanup(func() { operation_setting.USDExchangeRate = old })
	values := defaultPricingMaps()
	names := map[string]bool{}
	for _, name := range []string{"domestic", "partial", "same", "conflict", "fallback", "free", "stale", "unknown"} {
		names[name] = true
		values[baseMode][name] = "tiered_expr"
		values[baseExpr][name] = `tier("base", p * 1 + c * 2)`
	}
	quote := OfficialRate{Currency: "CNY", URL: "https://vendor.test", Rates: map[string]float64{"p": 7.3, "c": 16.06}}
	stale := quote
	stale.Stale = true
	feed := PriceFeed{URL: "https://preset.test", Publishers: map[string][]OfficialRate{"domestic": {quote}, "stale": {stale}}, Expressions: map[string]string{}, Reference: map[string]map[string]float64{}}
	for name := range names {
		feed.Expressions[name] = "p * 1.1 + c * 2"
		feed.Reference[name] = map[string]float64{"p": 1.1, "c": 2}
	}
	feed.Expressions["free"] = "p * 0 + c * 0"
	feed.Expressions["same"] = "c * 2 + p * 1"
	feed.Reference["same"]["p"] = 1
	delete(feed.Reference["partial"], "c")
	delete(feed.Reference, "unknown")
	feed.Reference["conflict"]["c"] = 3
	run := planBasePrices(values, names, feed)
	assert.Equal(t, []string{"stale"}, run.Missing)
	require.Len(t, run.Changes, 7)
	for _, d := range run.Changes {
		switch d.Name {
		case "domestic":
			assert.Empty(t, d.Reason)
			assert.Equal(t, quote.URL, d.URL)
			assert.Equal(t, `tier("standard", p * 1 + c * 2.2)`, d.After)
		case "same":
			assert.True(t, d.SourceOnly)
			assert.Equal(t, d.Before, d.After)
			state := BasePriceState{}
			one := PriceRun{ID: 1, Action: "sync", Changes: []PriceDiff{d}}
			require.NoError(t, state.applyRun(&one, names, values, feed.URL))
			assert.False(t, state.Sources["same"].Preset)
			assert.Equal(t, d.Before, values[baseExpr]["same"])
			state.History = []PriceRun{one}
			undo, err := state.decision(PriceSyncRequest{Action: "rollback", Run: 1})
			require.NoError(t, err)
			undo.Action = "rollback"
			require.NoError(t, state.applyRun(&undo, names, values, feed.URL))
			assert.NotContains(t, state.Sources, "same")
			assert.Equal(t, d.Before, values[baseExpr]["same"])
		case "fallback":
			assert.True(t, d.Verified)
			assert.Empty(t, d.Reason)
		case "free":
			assert.Equal(t, "free", d.Reason)
		default:
			assert.Equal(t, "reference", d.Reason)
		}
	}
}
