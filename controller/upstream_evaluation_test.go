package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestUpstreamEvaluationLimits(t *testing.T) {
	row := evaluationRow{Purchase: firstTierRates(`tier("base", p * 6 + c * 30 + cr * 0.6)`, 1), Sale: firstTierRates(`tier("base", p * 10 + c * 50 + cr * 1)`, 1), Listed: true, InputShare: .8, Review: model.UpstreamReview{Grade: "B", Capability: true, Performance: true}}
	row.assess()
	require.Equal(t, "pass", row.Limit)
	assert.True(t, row.Ready)
	row.Sale["cc"] = 1
	row.assess()
	assert.Equal(t, "unknown", row.Limit)
	assert.False(t, row.Ready)
	row.Purchase["cr"] = .61
	row.assess()
	assert.Equal(t, "over", row.Limit)
}

func TestUpstreamEvaluationPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set TEST_POSTGRES_DSN")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	var version string
	require.NoError(t, tx.Raw("SHOW server_version").Scan(&version).Error)
	t.Log("PostgreSQL", version)
	require.NoError(t, tx.Exec("CREATE SCHEMA upstream_evaluation_test").Error)
	require.NoError(t, tx.Exec("SET LOCAL search_path TO upstream_evaluation_test").Error)
	original, logs := model.DB, model.LOG_DB
	defer func() { model.DB, model.LOG_DB = original, logs }()
	model.DB, model.LOG_DB = tx, tx
	dir := t.TempDir()
	t.Setenv("TEXT_BILLING_SHADOW_DIR", dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "procurement.json"), []byte(`{"1":{"origin":"https://sixoner.ai","name":"Test","group":"test","unit":1.005}}`), 0600))
	require.NoError(t, tx.AutoMigrate(&model.Channel{}, &model.Log{}))
	origin := "https://sixoner.ai"
	ch := model.Channel{Id: 1, Name: "Test", Models: "m", Status: 1, Key: "fixture", BaseURL: &origin, Group: "default"}
	require.NoError(t, tx.Create(&ch).Error)
	require.NoError(t, tx.AutoMigrate(&model.UpstreamSnapshot{}, &model.UpstreamReview{}))
	saved := yunquPricingTransport
	defer func() { yunquPricingTransport = saved }()
	price := "0.00001"
	yunquPricingTransport = yunquTestTransport(func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		if req.URL.Path == "/v1/usage" {
			rec.WriteString(`{"balance":7,"remaining":0.5}`)
		} else if req.URL.Path == "/v1/models" {
			assert.Equal(t, "Bearer fixture", req.Header.Get("Authorization"))
			rec.WriteString(`{"data":[{"id":"m"}]}`)
		} else {
			assert.Empty(t, req.Header.Get("Authorization"))
			rec.WriteString(`{"data":{"groups":[{"name":"test","rate_multiplier":0.5,"peak_rate_enabled":false,"models":[{"name":"m","pricing":{"billing_mode":"token","output_price":0.00004,"input_price":` + price + `}}]}]}}`)
		}
		return rec.Result(), nil
	})
	require.NoError(t, syncCatalogs(context.Background()))
	require.NoError(t, tx.AutoMigrate(&model.UpstreamSnapshot{}, &model.UpstreamReview{}))
	price = "0.00002"
	require.NoError(t, syncCatalogs(context.Background()))
	first, _, err := upstreamEvaluation()
	require.NoError(t, err)
	require.Len(t, first, 1)
	assert.Equal(t, "price", first[0].Change)
	for _, grade := range []string{"C", "B"} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Set("id", 11)
		c.Request = httptest.NewRequest("POST", "/", strings.NewReader(`{"channel_id":1,"model":"m","grade":"`+grade+`","evidence":"verified"}`))
		SaveUpstreamReview(c)
		require.Contains(t, rec.Body.String(), `"success":true`)
	}
	rows, busy, err := upstreamEvaluation()
	require.NoError(t, err)
	assert.False(t, busy)
	require.Len(t, rows, 1)
	assert.True(t, rows[0].Listed)
	assert.Equal(t, "low", rows[0].BalanceState)
	assert.Empty(t, rows[0].Change)
	assert.Equal(t, "B", rows[0].Review.Grade)
	assert.Equal(t, 11, rows[0].Review.Reviewer)
	require.Len(t, rows[0].Quotes, 1)
	assert.Equal(t, .00002, rows[0].Quotes[0].Input)
	assert.InDelta(t, 10.05, rows[0].Purchase["p"], 1e-10)
	assert.NoFileExists(t, filepath.Join(dir, "purchase.json"))
	require.NoError(t, syncCatalogs(context.Background()))
	rows, _, err = upstreamEvaluation()
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Empty(t, rows[0].Change)
	assert.InDelta(t, 20.1, rows[0].Purchase["c"], 1e-10)
}

func TestProcurementQuotes(t *testing.T) {
	q := parsePublicBook([]byte(`{"data":{"groups":[{"name":"chosen","peak_rate_enabled":false,"rate_multiplier":3.5,"rate_multiplier_unit_scale":10,"models":[{"name":"gpt-x","effective_rate_multiplier":0.35,"pricing":{"billing_mode":"token","input_price":0.000008,"output_price":0.00004,"cache_write_price":0,"cache_write_12h_price":0.00002}}]}]}}`))["gpt-x"]
	require.Len(t, q, 1)
	rule := procurementRule{Name: "channel", Origin: "https://example.com", Group: "chosen", Unit: 1.005}
	row := evaluationRow{Channel: "channel", Model: "gpt-x", Quotes: q, Configured: true, Purchase: map[string]float64{"p": 2.814}}
	row.applyProcurement(rule, rule.Origin)
	assert.InDelta(t, 7.035, row.Purchase["cc12h"], 1e-9)
	assert.Contains(t, row.Purchase, "cc")
	assert.NotContains(t, row.Purchase, "cr")
	for _, bad := range []procurementRule{{Name: rule.Name, Group: "other", Unit: 1, Origin: rule.Origin}, {Name: rule.Name, Group: rule.Group, Origin: "https://other", Unit: 1}} {
		row.Purchase = nil
		row.applyProcurement(bad, rule.Origin)
		assert.Nil(t, row.Purchase)
	}
	row.Quotes = append(q, q...)
	row.applyProcurement(rule, rule.Origin)
	assert.Nil(t, row.Purchase)
	row.Quotes = q
	row.Purchase = map[string]float64{"p": 123}
	row.applyProcurement(rule, rule.Origin)
	assert.Equal(t, map[string]float64{"p": 123}, row.Purchase)
	assert.Equal(t, "price", row.Change)
}

func TestProcurementCurrencies(t *testing.T) {
	book := parsePublicBook([]byte(`{"data":{"list":[{"canonicalName":"claude-m","priceCurrency":"usd","priceMultiplier":0.55,"charges":{"prompt":{"price":"4","unit":"per_M_tokens"},"completion":{"price":"20","unit":"per_M_tokens"},"cache_write_1h":{"price":"8","unit":"per_M_tokens"}}}]}}`))
	row := evaluationRow{Channel: "K", Model: "claude-m", Configured: true, Quotes: book["claude-m"]}
	row.applyProcurement(procurementRule{Name: "K", Origin: "https://kumoapi.com", Unit: 1}, "https://kumoapi.com")
	assert.Equal(t, map[string]float64{"p": 2.2, "c": 11, "cc1h": 4.4}, row.Purchase)
	book = parsePublicBook([]byte(`{"success":true,"group_ratio":{"normal":0.12},"data":[{"model_name":"gpt-a","enable_groups":["normal"],"billing_mode":"tiered_expr","billing_expr":"len <= 272000 ? tier(\"base\", p * 8 + c * 40 + cc12h * 20) : tier(\"long\", p * 16 + c * 60)"}]}`))
	row = evaluationRow{Channel: "Y", Model: "gpt-a", Configured: true, Quotes: book["gpt-a"]}
	row.applyProcurement(procurementRule{Name: "Y", Origin: yunquOrigin, Group: "normal", Unit: 1}, yunquOrigin)
	assert.Equal(t, map[string]float64{"p": .96, "c": 4.8, "cc12h": 2.4}, row.Purchase)
	assert.Nil(t, supplierFirstTier(`tier("base", p * 8 + c * 40) * 2`))
	assert.Nil(t, supplierFirstTier(`tier("base", p * 8 + p * 5)`))
}

func TestYunquProcurementCatalog(t *testing.T) {
	saved := yunquPricingTransport
	defer func() { yunquPricingTransport = saved }()
	t.Setenv("YUNQU_PRICING_TOKEN", "quote-fixture")
	yunquPricingTransport = yunquTestTransport(func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		switch req.URL.String() {
		case yunquOrigin + "/api/status":
			assert.Empty(t, req.Header.Get("Authorization"))
			rec.WriteString(`{"success":true,"data":{"price":1,"quota_display_type":"CNY"}}`)
		case yunquOrigin + "/api/pricing":
			assert.Equal(t, "Bearer quote-fixture", req.Header.Get("Authorization"))
			rec.WriteString(`{"success":true,"group_ratio":{"A":0.9},"data":[{"model_name":"m","quota_type":0,"enable_groups":["A"],"model_ratio":2,"completion_ratio":5,"create_cache_ratio":1.25}]}`)
		default:
			t.Fatal("unexpected catalog request")
		}
		return rec.Result(), nil
	})
	quotes := yunquPurchaseBook(t.Context())["m"]
	require.Len(t, quotes, 1)
	assert.Equal(t, 5., quotes[0].Rates["cc"])
	assert.NotContains(t, quotes[0].Rates, "cc1h")
	assert.NotContains(t, quotes[0].Rates, "cr")
}

func TestProcurementImageAndInvoiceUnits(t *testing.T) {
	book := parsePublicBook([]byte(`{"data":{"groups":[{"name":"images","rate_multiplier":0.4,"peak_rate_enabled":false,"image_rate_independent":true,"image_rate_multiplier":1,"models":[{"name":"image","pricing":{"billing_mode":"image","intervals":[{"tier_label":"1K","per_request_price":0.028},{"tier_label":"4K","per_request_price":0.04}]}}]}]}}`))
	rule := procurementRule{Name: "images", Group: "images", Origin: "https://api.aigo0.com", Unit: 1}
	row := evaluationRow{Configured: true, Channel: "images", Model: "image", Quotes: book["image"]}
	row.applyProcurement(rule, rule.Origin)
	assert.Equal(t, map[string]float64{"1K": .028, "4K": .04}, row.ImagePurchase)
	assert.Nil(t, row.Purchase)
	rule.Verified = map[string]map[string]float64{"text": {"p": 1, "c": 2}}
	row = evaluationRow{Configured: true, Channel: "images", Model: "text"}
	row.applyProcurement(rule, rule.Origin)
	assert.Equal(t, map[string]float64{"p": 1, "c": 2}, row.Purchase)
	assert.NotContains(t, row.Purchase, "cr")
	assert.True(t, rule.matchesInvoiceModel("text", "text"))
	assert.False(t, rule.matchesInvoiceModel("text", "other"))
	rule.VerifiedUpstream = map[string]string{"text": "vendor-name"}
	assert.True(t, rule.matchesInvoiceModel("text", "vendor-name"))
	assert.False(t, rule.matchesInvoiceModel("text", "text"))
	assert.False(t, rule.matchesInvoiceModel("text", "reassigned"))
	assert.False(t, rule.matchesInvoiceModel("another", "vendor-name"))
}
