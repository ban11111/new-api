package controller

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type yunquTestTransport func(*http.Request) (*http.Response, error)

func (f yunquTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestYunquSyncReturnsResaleFactorWithConfiguredChannelModels(t *testing.T) {
	setupChannelCreateTest(t)
	origin := yunquOrigin
	channel := &model.Channel{Name: "Yunqu", Models: "deepseek-flash", ModelMapping: common.GetPointer(`{"deepseek-flash":"deepseek/deepseek-flash"}`), Status: common.ChannelStatusEnabled, BaseURL: &origin}
	require.NoError(t, model.DB.Create(channel).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Delete(channel).Error) })
	t.Setenv("YUNQU_PRICING_CHANNEL_ID", strconv.Itoa(channel.Id))
	t.Setenv("YUNQU_PRICING_GROUP", "g")
	t.Setenv("YUNQU_PRICING_TOKEN", "test-price-read")
	previous := yunquPricingTransport
	t.Cleanup(func() { yunquPricingTransport = previous })
	yunquPricingTransport = yunquTestTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"success":true,"data":{"price":1,"quota_display_type":"CNY"}}`
		if r.URL.Path == defaultEndpoint {
			body = `{"success":true,"group_ratio":{"g":0.042},"data":[{"model_name":"deepseek/deepseek-flash","enable_groups":["g"],"billing_mode":"tiered_expr","billing_expr":"tier(\"base\", p * 5)"}]}`
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	var response struct {
		Success bool
		Data    struct {
			Prices      map[string]struct{ Upstreams map[string]map[string]any }
			TestResults []pricingSyncResult `json:"test_results"`
		}
	}
	body := map[string]any{"channel_ids": []int{channel.Id}}
	recorder := modelManagementRequest(t, FetchUpstreamRatios, http.MethodPost, "/api/ratio_sync/fetch", body, &response)
	require.True(t, response.Success, recorder.Body.String())
	require.Len(t, response.Data.TestResults, 1)
	result := response.Data.TestResults[0]
	require.Equal(t, "success", result.Status, result.Error)
	require.Equal(t, 2.5, result.ResaleMultiplier)
	require.Positive(t, result.ResaleFactor)
	require.Equal(t, `tier("base", p * 5)`, response.Data.Prices["deepseek-flash"].Upstreams[result.Name]["billing_expr"])
}

func TestYunquPriceSourceCredentialBoundary(t *testing.T) {
	t.Setenv("YUNQU_PRICING_GROUP", "g")
	t.Setenv("YUNQU_PRICING_TOKEN", "test-price-read")
	t.Run("never quote a different Flash revision", func(t *testing.T) {
		channel := &model.Channel{
			Id: 17, Status: common.ChannelStatusEnabled, BaseURL: common.GetPointer(yunquOrigin),
			Models: "deepseek-v4.1-flash-1214", ModelMapping: common.GetPointer(`{"deepseek-v4.1-flash-1214":"deepseek-ai/deepseek-v4.1-flash-1017"}`),
		}
		source := dto.UpstreamDTO{ID: channel.Id, BaseURL: yunquOrigin}
		_, _, err := fetchYunquPricing(t.Context(), source, channel, yunquTestTransport(func(*http.Request) (*http.Response, error) {
			t.Fatal("unexpected catalog request")
			return nil, nil
		}))
		require.EqualError(t, err, yunquChannelError)
	})
	for _, tc := range []struct {
		name, stored, endpoint string
		sourceID, response     int
		wantPaths              []string
		wantError              string
	}{
		{"matching catalog", yunquOrigin, defaultEndpoint, 17, 200, []string{"/api/status", defaultEndpoint}, ""},
		{"other database origin", "https://other.invalid", defaultEndpoint, 17, 200, nil, yunquChannelError},
		{"different channel", yunquOrigin, defaultEndpoint, 18, 200, nil, yunquChannelError},
		{"custom destination", yunquOrigin, "https://other.invalid/api/pricing", 17, 200, nil, yunquChannelError},
		{"redirection refused", yunquOrigin, defaultEndpoint, 17, 307, []string{"/api/status", defaultEndpoint}, yunquResponseError},
		{"expired credential", yunquOrigin, defaultEndpoint, 17, 401, []string{"/api/status", defaultEndpoint}, yunquTokenError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var paths []string
			client := yunquTestTransport(func(r *http.Request) (*http.Response, error) {
				paths = append(paths, r.URL.Path)
				require.Equal(t, "https", r.URL.Scheme)
				require.Equal(t, "yunquapi.com", r.URL.Host)
				resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header)}
				if r.URL.Path == "/api/status" {
					assert.Empty(t, r.Header.Get("Authorization"))
					resp.Body = io.NopCloser(strings.NewReader(`{"success":true,"data":{"price":1,"quota_display_type":"CNY"}}`))
					return resp, nil
				}
				require.Equal(t, defaultEndpoint, r.URL.Path)
				assert.Equal(t, "Bearer test-price-read", r.Header.Get("Authorization"))
				resp.StatusCode = tc.response
				if tc.response != http.StatusOK {
					resp.Header.Set("Location", "https://other.invalid/error")
					resp.Body = io.NopCloser(strings.NewReader("secret in provider error: test-price-read"))
				} else {
					resp.Body = io.NopCloser(strings.NewReader(`{"success":true,"group_ratio":{"g":0.042},"data":[{"model_name":"m","enable_groups":["g"],"billing_mode":"tiered_expr","billing_expr":"tier(\"base\", p * 5)"}]}`))
				}
				return resp, nil
			})
			channel := &model.Channel{Id: 17, Status: common.ChannelStatusEnabled, BaseURL: &tc.stored, Models: "m"}
			source := dto.UpstreamDTO{ID: tc.sourceID, BaseURL: yunquOrigin, Endpoint: tc.endpoint}
			data, factor, err := fetchYunquPricing(context.Background(), source, channel, client)
			require.Equal(t, tc.wantPaths, paths)
			if tc.wantError != "" {
				require.EqualError(t, err, tc.wantError)
				assert.Nil(t, data)
				assert.Zero(t, factor)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, `tier("base", p * 5)`, valueMap(data["billing_expr"])["m"])
			assert.Positive(t, factor)
		})
	}
}

func TestPricingSyncExpressionPriority(t *testing.T) {
	expression := `tier("base", p * 2 + c * 8 + cr * 0)`
	cases := []struct {
		name       string
		local      map[string]any
		source     map[string]any
		wantFields []string
	}{
		{"equal expressions suppress stale ratios", map[string]any{"billing_mode": map[string]string{"m": "tiered_expr"}, "billing_expr": map[string]string{"m": expression}}, map[string]any{"billing_mode": map[string]string{"m": "tiered_expr"}, "billing_expr": map[string]string{"m": expression}, "model_ratio": map[string]float64{"m": 3}, "model_price": map[string]float64{"m": 2}}, nil},
		{"local expression excludes legacy-only source", map[string]any{"billing_mode": map[string]string{"m": "tiered_expr"}, "billing_expr": map[string]string{"m": expression}}, map[string]any{"model_ratio": map[string]float64{"m": 3}, "completion_ratio": map[string]float64{"m": 2}}, nil},
		{"expression imports without legacy conflicts", map[string]any{"model_ratio": map[string]float64{"m": 1}}, map[string]any{"billing_mode": map[string]string{"m": "tiered_expr"}, "billing_expr": map[string]string{"m": expression}, "model_ratio": map[string]float64{"m": 3}, "model_price": map[string]float64{"m": 2}}, []string{"billing_mode", "billing_expr"}},
		{"inactive expression follows explicit ratio mode", map[string]any{"model_ratio": map[string]float64{"m": 1}}, map[string]any{"billing_mode": map[string]string{"m": "ratio"}, "billing_expr": map[string]string{"m": expression}, "model_ratio": map[string]float64{"m": 3}}, []string{"model_ratio"}},
		{"empty active expression never imports a false free price", map[string]any{}, map[string]any{"billing_mode": map[string]string{"m": "tiered_expr"}, "billing_expr": map[string]string{"m": " "}, "model_ratio": map[string]float64{"m": 0}}, nil},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			diff := buildDifferences(tt.local, []struct {
				name string
				data map[string]any
			}{{"source", tt.source}})
			fields := make([]string, 0, len(diff["m"]))
			for field := range diff["m"] {
				fields = append(fields, field)
			}
			assert.ElementsMatch(t, tt.wantFields, fields)
		})
	}
}

func TestRatioConfigExportsEffectiveExpressions(t *testing.T) {
	before := config.GlobalConfig.ExportAllConfigs()
	expose := ratio_setting.IsExposeRatioEnabled()
	t.Cleanup(func() {
		config.UpdateConfigFromMap(config.GlobalConfig.Get("billing_setting"), map[string]string{"billing_mode": before["billing_setting.billing_mode"], "billing_expr": before["billing_setting.billing_expr"]})
		ratio_setting.SetExposeRatioEnabled(expose)
	})
	config.UpdateConfigFromMap(config.GlobalConfig.Get("billing_setting"), map[string]string{"billing_mode": `{"sync-export":"tiered_expr"}`, "billing_expr": `{"sync-export":"tier(\"base\", p * 2)"}`})
	ratio_setting.SetExposeRatioEnabled(true)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/ratio_config", nil)
	GetRatioConfig(c)
	var response struct {
		Success bool
		Data    map[string]any
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	assert.Equal(t, billing_setting.BillingModeTieredExpr, valueMap(response.Data["billing_mode"])["sync-export"])
	assert.Equal(t, `tier("base", p * 2)`, valueMap(response.Data["billing_expr"])["sync-export"])
}

func TestPricingSyncCompleteSourcesAndArrayFormats(t *testing.T) {
	before := config.GlobalConfig.ExportAllConfigs()
	oldRatios, oldCompletion := ratio_setting.ModelRatio2JSONString(), ratio_setting.CompletionRatio2JSONString()
	t.Cleanup(func() {
		config.UpdateConfigFromMap(config.GlobalConfig.Get("billing_setting"), map[string]string{"billing_mode": before["billing_setting.billing_mode"], "billing_expr": before["billing_setting.billing_expr"]})
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldRatios))
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(oldCompletion))
	})
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"sync-token":1}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"sync-token":2}`))
	expression := `len <= 200000 ? tier("short", p * 2 + c * 8 + cr * 0) : tier("long", p * 4 + c * 12)`
	expressions, err := common.Marshal(map[string]string{"sync-already": expression})
	require.NoError(t, err)
	config.UpdateConfigFromMap(config.GlobalConfig.Get("billing_setting"), map[string]string{"billing_mode": `{"sync-already":"tiered_expr"}`, "billing_expr": string(expressions)})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data any
		if r.URL.Path == "/ratio_config" {
			data = map[string]any{
				"billing_mode":     map[string]string{"sync-already": "tiered_expr", "sync-expression": "tiered_expr"},
				"billing_expr":     map[string]string{"sync-already": expression, "sync-expression": expression},
				"model_ratio":      map[string]float64{"sync-already": 9, "sync-expression": 9, "sync-token": 1},
				"model_price":      map[string]float64{"sync-expression": 4},
				"completion_ratio": map[string]float64{"sync-token": 4},
				"cache_ratio":      map[string]float64{"sync-token": 0},
			}
		} else {
			data = []map[string]any{
				{"model_name": "sync-already", "model_ratio": 5, "completion_ratio": 3},
				{"model_name": "sync-expression", "model_ratio": 2, "model_price": 1},
				{"model_name": "sync-array-expression", "billing_mode": "tiered_expr", "billing_expr": expression, "quota_type": 1, "model_price": 0},
				{"model_name": "sync-unpriced"},
				{"model_name": "sync-invalid-expression", "billing_mode": "tiered_expr", "billing_expr": "", "model_ratio": 0},
				{"model_name": "sync-free", "model_ratio": 0, "completion_ratio": 0},
			}
		}
		encoded, err := common.Marshal(map[string]any{"success": true, "data": data})
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(encoded)
	}))
	defer server.Close()
	var response struct {
		Success bool
		Data    struct {
			Differences map[string]map[string]dto.DifferenceItem
			Prices      map[string]struct {
				Current   map[string]any
				Upstreams map[string]map[string]any
			}
			TestResults []dto.TestResult `json:"test_results"`
		}
	}
	body := map[string]any{"upstreams": []map[string]any{
		{"id": 1, "name": "Expressions", "base_url": server.URL, "endpoint": "/ratio_config"},
		{"id": 2, "name": "Legacy", "base_url": server.URL, "endpoint": "/pricing"},
	}}
	recorder := modelManagementRequest(t, FetchUpstreamRatios, http.MethodPost, "/api/channel/fetch_upstream_ratios", body, &response)
	require.True(t, response.Success, recorder.Body.String())
	require.Len(t, response.Data.TestResults, 2)
	for _, result := range response.Data.TestResults {
		require.Equal(t, "success", result.Status, result.Error)
	}
	assert.NotContains(t, response.Data.Differences, "sync-already")
	assert.NotContains(t, response.Data.Differences, "sync-unpriced")
	assert.NotContains(t, response.Data.Differences, "sync-invalid-expression")
	assert.Equal(t, map[string]any{"billing_mode": "tiered_expr", "billing_expr": expression}, response.Data.Prices["sync-expression"].Upstreams["Expressions(1)"])
	assert.NotContains(t, response.Data.Prices["sync-expression"].Upstreams, "Legacy(2)")
	assert.Equal(t, map[string]any{"billing_mode": "tiered_expr", "billing_expr": expression}, response.Data.Prices["sync-array-expression"].Upstreams["Legacy(2)"])
	assert.Equal(t, float64(1), response.Data.Prices["sync-token"].Upstreams["Expressions(1)"]["model_ratio"], "unchanged base prices are included for a complete price preview")
	assert.Equal(t, float64(4), response.Data.Prices["sync-token"].Upstreams["Expressions(1)"]["completion_ratio"])
	assert.Equal(t, float64(0), response.Data.Prices["sync-token"].Upstreams["Expressions(1)"]["cache_ratio"])
	assert.Equal(t, float64(0), response.Data.Prices["sync-free"].Upstreams["Legacy(2)"]["model_ratio"])
	assert.NotContains(t, response.Data.Prices, "sync-already")
	body["include_unchanged"] = true
	recorder = modelManagementRequest(t, FetchUpstreamRatios, http.MethodPost, "/api/ratio_sync/fetch", body, &response)
	require.True(t, response.Success, recorder.Body.String())
	assert.Equal(t, map[string]any{"billing_mode": "tiered_expr", "billing_expr": expression}, response.Data.Prices["sync-already"].Upstreams["Expressions(1)"])
	assert.NotContains(t, response.Data.Prices["sync-already"].Upstreams, "Legacy(2)")
	assert.NotContains(t, response.Data.Prices, "sync-unpriced")
	assert.NotContains(t, response.Data.Prices, "sync-invalid-expression")
	assert.NotContains(t, response.Data.Differences, "sync-already")
}

func TestYunquResalePrices(t *testing.T) {
	const group = "GPT-特惠"
	const expression = `(len <= 272000 ? tier("standard", p * 10 + c * 50 + cr * 1 + cc * 12.5) : tier("long_context", p * 20 + c * 75 + cr * 2 + cc12h * 50)) * (param("service_tier") == "priority" ? 2 : 1)`
	model := map[string]any{"model_name": "gpt-6-astra", "billing_mode": "tiered_expr", "enable_groups": []string{group}, "billing_expr": expression}
	catalog := map[string]any{"success": true, "group_ratio": map[string]float64{group: 0.042}, "data": []any{model, map[string]any{"model_name": "unpublished-locally"}}}
	raw, err := common.Marshal(catalog)
	require.NoError(t, err)
	data, factor, err := yunquResalePrices(raw, map[string]string{"gpt-6-astra": "gpt-6-astra"}, group, 1, 7.3)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"billing_expr": expression, "billing_mode": "tiered_expr"}, modelPricingSyncValues(data, "gpt-6-astra"))
	assert.Empty(t, modelPricingSyncValues(data, "unpublished-locally"))
	assert.InDelta(t, 0.042*2.5/7.3, factor, 1e-15)

	// A missing model, group or invalid unit must not leave a partial quote.
	for _, args := range []struct {
		models          []string
		group           string
		upstream, local float64
	}{
		{[]string{"gpt-6-astra", "missing"}, group, 1, 7.3},
		{[]string{"gpt-6-astra"}, "unknown", 1, 7.3},
		{[]string{"gpt-6-astra"}, group, 0, 7.3},
		{[]string{"gpt-6-astra"}, group, 1, 0},
	} {
		names := make(map[string]string)
		for _, name := range args.models {
			names[name] = name
		}
		data, _, err := yunquResalePrices(raw, names, args.group, args.upstream, args.local)
		require.Error(t, err)
		assert.Nil(t, data)
	}
	for _, mutation := range []struct {
		target map[string]any
		key    string
		value  any
	}{
		{catalog, "data", []any{model, model}},
		{catalog, "success", false},
		{model, "billing_expr", "broken("},
		{model, "billing_expr", ""},
		{model, "billing_mode", "ratio"},
		{model, "enable_groups", []string{"a different group"}},
	} {
		previous := mutation.target[mutation.key]
		mutation.target[mutation.key] = mutation.value
		body, err := common.Marshal(catalog)
		require.NoError(t, err)
		data, _, err := yunquResalePrices(body, map[string]string{"gpt-6-astra": "gpt-6-astra"}, group, 1, 7.3)
		require.Error(t, err)
		assert.Nil(t, data)
		mutation.target[mutation.key] = previous
	}
}
