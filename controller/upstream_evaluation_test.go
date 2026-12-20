package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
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
	t.Setenv("TEXT_BILLING_SHADOW_DIR", t.TempDir())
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
			rec.WriteString(`{"data":{"groups":[{"name":"test","models":[{"name":"m","pricing":{"input_price":` + price + `}}]}]}}`)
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
}
