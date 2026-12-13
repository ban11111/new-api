package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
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
		{`tier("a", p * 0 + c * 10)`, "skip"},
		{`tier("a", p * 1 + p * 2)`, "skip"},
		{`header("X") == "free" ? 0 : p * 2`, "skip"},
	} {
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
			rows := []Option{{Key: LinePricingOption, Value: string(raw)}, {Key: "GroupRatio", Value: `{"default":0.5,"opaque":0.2}`}, {Key: baseMode, Value: `{"shared":"tiered_expr","jump":"tiered_expr","only":"tiered_expr","ref":"tiered_expr"}`}, {Key: baseExpr, Value: `{"shared":"p * 10","jump":"p * 8","only":"p * 99","ref":"p * 5"}`}}
			require.NoError(t, db.Create(&rows).Error)
			require.NoError(t, db.Create(&[]Ability{
				{Group: "opaque", Model: "only", Enabled: true}, {Group: "opaque", Model: "shared", Enabled: true},
				{Group: "default", Model: "shared", Enabled: true}, {Group: "default", Model: "shared", ChannelId: 2, Enabled: true},
				{Group: "default", Model: "jump", Enabled: true}, {Group: "default", Model: "ref", Enabled: true}, {Group: "default", Model: "missing", Enabled: true},
			}).Error)
			feed := PriceFeed{URL: "https://example.org/prices", Expressions: map[string]string{"only": "p * 100", "shared": "p * 11", "jump": "p * 4", "ref": "p * 6"}, Reference: map[string]map[string]float64{"ref": {"p": 7}}}
			run, err := PreviewBasePrices(feed)
			require.NoError(t, err)
			assert.Equal(t, []string{"missing"}, run.Missing)
			require.Len(t, run.Changes, 3)
			assert.Equal(t, "reference", run.Changes[1].Reason)
			req := PriceSyncRequest{Action: "sync", Digest: run.Digest()}
			feed.Expressions["shared"] = "p * 12"
			_, err = UpdatePriceSync(req, feed)
			require.ErrorIs(t, err, ErrModelPricingConflict)
			feed.Expressions["shared"] = "p * 11"
			state, err := UpdatePriceSync(req, feed)
			require.NoError(t, err)
			require.Len(t, state.Pending, 2)
			snapshot, err := GetModelPricingSnapshot([]string{"shared"})
			require.NoError(t, err)
			require.Len(t, snapshot.Entries, 1)
			require.NotNil(t, snapshot.Entries[0].Source)
			assert.True(t, snapshot.Entries[0].Source.Preset)
			_, err = UpdatePriceSync(req, feed)
			require.ErrorIs(t, err, ErrModelPricingConflict)
			state, err = UpdatePriceSync(PriceSyncRequest{Action: "approve", Version: state.Version, Model: "jump"}, feed)
			require.NoError(t, err)
			values, _, _, err := readModelPricingMaps(db)
			require.NoError(t, err)
			assert.Equal(t, map[string]any{"only": "p * 99", "shared": "p * 11", "jump": "p * 4", "ref": "p * 5"}, values[baseExpr])
			state, err = UpdatePriceSync(PriceSyncRequest{Action: "rollback", Version: state.Version, Run: 1}, feed)
			require.NoError(t, err)
			values, _, _, err = readModelPricingMaps(db)
			require.NoError(t, err)
			assert.Equal(t, "p * 10", values[baseExpr]["shared"])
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
			for _, expected := range rows[:2] {
				var got Option
				require.NoError(t, db.Where(commonKeyCol+" = ?", expected.Key).First(&got).Error)
				assert.Equal(t, expected, got)
			}
		})
	}
}
