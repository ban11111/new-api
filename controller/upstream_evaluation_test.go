package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/candidateprobe"
	"github.com/QuantumNous/new-api/service"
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
	require.NoError(t, tx.AutoMigrate(&model.UpstreamSnapshot{}, &model.UpstreamReview{}, &model.UpstreamCandidate{}, &model.CandidateModel{}, &model.CandidateBinding{}, &model.CandidateAttempt{}))
	// Transfer the legacy lease between 08:59 and 09:00 Beijing time.
	now := time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC)
	old := model.UpstreamSnapshot{Attempt: now.Add(-time.Hour).Unix(), QuotesAt: now.Add(-24 * time.Hour).Unix(), CatalogAt: now.Unix() + 10}
	require.NoError(t, tx.Create(&old).Error)
	require.Error(t, model.ClaimUpstreamSchedule(now.Unix()))
	require.NoError(t, tx.Model(&model.UpstreamSnapshot{}).Where("channel_id = 0").Update("catalog_at", 0).Error)
	for range 2 {
		require.NoError(t, model.ClaimUpstreamSchedule(now.Unix()))
	}
	previous := upstreamNotify
	defer func() { upstreamNotify = previous }()
	var notices []string
	upstreamNotify = func(message string) error { notices = append(notices, message); return nil }
	require.NoError(t, upstreamTick(now, 0))
	require.Empty(t, notices)
	deliver := upstreamNotify
	upstreamNotify = func(string) error { return context.DeadlineExceeded }
	require.ErrorIs(t, upstreamTick(now, model.UpstreamScheduleID), context.DeadlineExceeded)
	upstreamNotify = deliver
	for range 2 {
		require.NoError(t, upstreamTick(now, model.UpstreamScheduleID))
	}
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], "🔵 上游日报")
	require.NoError(t, upstreamTick(now.Add(24*time.Hour), 0))
	assert.Len(t, notices, 1)
	var lease model.UpstreamSnapshot
	require.NoError(t, tx.Where("channel_id = ?", model.UpstreamScheduleID).Take(&lease).Error)
	assert.Equal(t, old.Attempt, lease.Attempt)
	assert.Equal(t, now.Unix(), lease.QuotesAt)
	upstreamNotify = previous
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
	due := now.Add(6 * time.Hour)
	for _, want := range []bool{true, false} {
		started, err := beginUpstreamSync(due, false, model.UpstreamScheduleID)
		require.NoError(t, err)
		assert.Equal(t, want, started)
	}
	started, err := beginUpstreamSync(due, true, 0)
	require.NoError(t, err)
	assert.False(t, started)

	require.NoError(t, tx.AutoMigrate(&model.UpstreamSnapshot{}, &model.UpstreamReview{}, &model.UpstreamCandidate{}, &model.CandidateModel{}, &model.CandidateBinding{}, &model.CandidateAttempt{}))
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
	// Run through the stored snapshot, including a missed refresh and a failed enqueue.
	upstreamNotify = deliver
	notices = nil
	originalBook := `{"data":{"groups":[{"id":346,"name":"test","rate_multiplier":0.5,"peak_rate_enabled":false,"models":[{"name":"m","pricing":{"billing_mode":"token","input_price":0.00002,"output_price":0.00004}}]}]}}`
	renamed := strings.Replace(originalBook, `"id":346,"name":"test"`, `"id":"346","name":"test."`, 1)
	missing := strings.Replace(originalBook, `"id":346`, `"id":334`, 1)
	retryBody := renamed
	reads := 0
	previousTransport := yunquPricingTransport
	yunquPricingTransport = yunquTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != upstreamCatalogs[origin] {
			return previousTransport.RoundTrip(req)
		}
		assert.Empty(t, req.Header.Get("Authorization"))
		reads++
		rec := httptest.NewRecorder()
		rec.WriteString(retryBody)
		return rec.Result(), nil
	})
	syncBook := func(body string) error {
		return syncCatalogWithRechecks(t.Context(), map[string]publicBook{upstreamCatalogs[origin]: parsePublicBook([]byte(body))}, [2]time.Duration{})
	}
	require.NoError(t, syncBook(originalBook))
	notices = nil
	require.NoError(t, syncBook(renamed))
	require.Empty(t, notices)
	require.Zero(t, reads)
	require.NoError(t, syncBook(missing))
	require.Equal(t, 1, reads)
	require.Empty(t, notices)
	rows, _, err = upstreamEvaluation()
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.InDelta(t, 10.05, rows[0].Purchase["p"], 1e-10)
	assert.Equal(t, "test.", rows[0].ProcurementGroup)
	assert.Equal(t, "346", rows[0].ProcurementGroupID)
	retryBody = missing
	require.NoError(t, syncBook(missing))
	require.Equal(t, 3, reads)
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], "已复查 2 次")
	assert.Contains(t, notices[0], `配置分组 "test."`)
	assert.Contains(t, notices[0], "分组 ID 346")
	require.NoError(t, syncBook(missing))
	require.Len(t, notices, 1)
	upstreamNotify = func(string) error { return context.DeadlineExceeded }
	require.ErrorIs(t, syncBook(renamed), context.DeadlineExceeded)
	upstreamNotify = deliver
	notices = nil
	for range 2 {
		require.NoError(t, syncBook(renamed))
	}
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], "🟢 #1 sixoner.ai · 采购分组报价已恢复")
	// A listed model with only a similarly named public quote has no price baseline.
	near := strings.Replace(originalBook, `"name":"m"`, `"name":"m-high"`, 1)
	require.NoError(t, tx.Model(&model.UpstreamSnapshot{}).Where("channel_id = ?", ch.Id).Updates(map[string]any{"quotes": "", "quotes_at": 0, "changes": ""}).Error)
	notices, reads, retryBody = nil, 0, near
	require.NoError(t, syncBook(near))
	require.Equal(t, 2, reads)
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], "分组 ID 346")
	assert.Contains(t, notices[0], "已复查 2 次")
	assert.Contains(t, notices[0], "目录已收录")
	assert.Contains(t, notices[0], "1 个模型 · m")
	require.NoError(t, syncBook(near))
	require.Len(t, notices, 1)
	require.NoError(t, syncBook(originalBook))
	require.Len(t, notices, 2)
	assert.Contains(t, notices[1], "已恢复")

	// Upgrade from a previously unmonitored gap, then recover during a retry.
	rawNear, err := common.Marshal(parsePublicBook([]byte(near)))
	require.NoError(t, err)
	require.NoError(t, tx.Model(&model.UpstreamSnapshot{}).Where("channel_id = ?", ch.Id).Update("quotes", string(rawNear)).Error)
	notices, reads, retryBody = nil, 0, originalBook
	require.NoError(t, syncBook(near))
	require.Equal(t, 1, reads)
	require.Empty(t, notices)
	require.NoError(t, tx.Model(&model.UpstreamSnapshot{}).Where("channel_id = ?", ch.Id).Update("quotes", string(rawNear)).Error)
	reads, retryBody = 0, near
	require.NoError(t, syncBook(near))
	require.Equal(t, 2, reads)
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], "采购分组报价无法核实")
	require.NoError(t, syncBook(originalBook))
	upstreamNotify = previous
	yunquPricingTransport = previousTransport
	// Exercise the private bill through the actual snapshot and evaluation path.
	require.NoError(t, tx.Model(&ch).Update("base_url", panshiOrigin).Error)
	require.NoError(t, tx.Where("channel_id = ?", 1).Delete(&model.UpstreamSnapshot{}).Error)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "procurement.json"), []byte(`{"1":{"origin":"https://api.panshiapi.com","name":"Test","unit":1,"verified":{"m":{"p":2,"c":10,"cr":0.1}}}}`), 0600))
	yunquPricingTransport = yunquTestTransport(func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		if req.URL.Host == "panshiapi.com" {
			assert.Empty(t, req.Header.Get("Authorization"))
			rec.WriteHeader(404)
		} else if req.URL.Path == "/v1/models" {
			rec.WriteString(`{"data":[{"id":"m"}]}`)
		} else if req.URL.RawQuery == "" {
			rec.WriteString(`{"isValid":true,"remaining":10,"unit":"USD","daily_usage":[{"date":"2026-12-16","requests":2,"actual_cost":0.0032}]}`)
		} else {
			assert.Equal(t, "api.panshiapi.com", req.URL.Host)
			rec.WriteString(`{"isValid":true,"unit":"USD","model_stats":[{"model":"m","requests":2,"input_tokens":1000,"output_tokens":100,"cache_read_tokens":2000,"cache_creation_tokens":0,"total_tokens":3100,"actual_cost":0.0032}]}`)
		}
		return rec.Result(), nil
	})
	require.NoError(t, syncCatalogWithRechecks(t.Context(), map[string]publicBook{}, [2]time.Duration{}))
	rows, _, err = upstreamEvaluation()
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].Bill)
	assert.Equal(t, "matched", rows[0].Bill.State)
	assert.InDelta(t, .1, rows[0].Bill.Cache["cr"], 1e-10)
	assert.NotContains(t, rows[0].Purchase, "cc1h")
	assert.NoFileExists(t, filepath.Join(dir, "purchase.json"))
	// A direct test can precede the creation of a production channel.
	items := candidateCatalog([]byte(`{"data":{"list":[{"canonicalName":"sol","channelTags":["promo","cache"],"protocols":[{"path":"/v1/responses"}]}]}}`))
	require.Len(t, items, 2)
	var group int
	for range 2 {
		group, err = registerCandidates(t.Context(), "https://example.org", items, "catalog")
		require.NoError(t, err)
	}
	var targets []model.CandidateModel
	require.NoError(t, tx.Where("model = ?", "sol").Order("id").Find(&targets).Error)
	require.Len(t, targets, 2)
	require.NotEqual(t, targets[0].CandidateID, group)
	e := testEvidence{TargetID: targets[0].ID, Protocol: "responses", Stream: true, TestedAt: time.Now().UnixMilli() - 1000, RequestID: "r1", FormatOK: true, AnswerOK: true, Complete: true, Proof: "exclusive", Remark: "before integration"}
	state, id := storeEvidence(e, "direct", 1, 0)
	require.Equal(t, "created", state)
	state, replay := storeEvidence(e, "direct", 1, 0)
	assert.Equal(t, "duplicate", state)
	assert.Equal(t, id, replay)
	e.Complete = false
	state, _ = storeEvidence(e, "direct", 1, 0)
	assert.Equal(t, "conflict", state)
	e.RequestID = "r2"
	e.TestedAt++
	state, _ = storeEvidence(e, "direct", 1, 0)
	require.Equal(t, "created", state)
	e.RequestID = "r3"
	e.Complete = true
	e.Proof = ""
	e.Stream = false
	state, _ = storeEvidence(e, "direct", 1, 0)
	require.Equal(t, "created", state)
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest("GET", "/api/upstream/candidates", nil)
	Candidates(ctx)
	var report struct {
		Success bool
		Data    struct{ Attempts []model.CandidateAttempt }
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &report))
	require.True(t, report.Success)
	require.Len(t, report.Data.Attempts, 3)
	assert.Equal(t, "unverified", report.Data.Attempts[0].Verdict)
	assert.Equal(t, "interrupted", report.Data.Attempts[1].Reason)
	assert.Equal(t, "pass", report.Data.Attempts[2].Verdict)
	for _, linked := range []bool{false, true} {
		if linked {
			require.NoError(t, model.ResolveCandidatePair(group, targets[0].CandidateID, true))
		}
		rec = httptest.NewRecorder()
		ctx, _ = gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest("GET", fmt.Sprintf("/?target=%d", targets[1].ID), nil)
		CandidateHistory(ctx)
		var history struct {
			Success bool
			Data    []model.CandidateAttempt
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &history))
		require.True(t, history.Success)
		if linked {
			require.Len(t, history.Data, 3)
			assert.Equal(t, "before integration", history.Data[2].Remark)
		} else {
			assert.Empty(t, history.Data)
		}
	}

	savedTransport := yunquPricingTransport
	defer func() { yunquPricingTransport = savedTransport }()
	for _, tc := range []struct {
		id                   int
		origin, body, amount string
	}{
		{8, "https://kumoapi.com", `{"unit":"Credits","timezone":"Asia/Singapore","periods":{"today":{"from":"2026-12-21","to":"2026-12-21","requests":3,"cost":0.00212345}}}`, "0.00212345"},
		{37, "https://direct-vapi.chuangxiangai.asia", `{"unit":"USD","isValid":true,"daily_usage":[{"date":"2026-12-21","requests":3,"cost":9,"actual_cost":1.23}]}`, "1.23"},
	} {
		ch := model.Channel{Id: tc.id, Name: "fixture", Key: "fixture", BaseURL: &tc.origin, Status: common.ChannelStatusEnabled}
		require.NoError(t, tx.Create(&ch).Error)
		yunquPricingTransport = yunquTestTransport(func(req *http.Request) (*http.Response, error) {
			assert.Equal(t, tc.origin+"/v1/usage", req.URL.String())
			rec := httptest.NewRecorder()
			rec.WriteString(tc.body)
			return rec.Result(), nil
		})
		total, err := disconnectTotals(t.Context(), tc.id, now)
		require.NoError(t, err)
		assert.Equal(t, int64(3), total.Requests)
		assert.Equal(t, tc.amount, total.Amount)
		_, err = disconnectTotals(t.Context(), tc.id, now.AddDate(0, 0, 1))
		assert.Error(t, err)
	}

}

func TestProcurementQuotes(t *testing.T) {
	q := parsePublicBook([]byte(`{"data":{"groups":[{"name":"chosen","peak_rate_enabled":false,"rate_multiplier":3.5,"rate_multiplier_unit_scale":10,"models":[{"name":"gpt-x","effective_rate_multiplier":0.35,"pricing":{"billing_mode":"token","input_price":0.000008,"output_price":0.00004,"cache_write_price":0,"cache_write_12h_price":0.00002}}]}]}}`))["gpt-x"]
	require.Len(t, q, 1)
	rule := procurementRule{Name: "channel", Origin: "https://example.com", Group: "chosen", Unit: 1.005}
	row := evaluationRow{Channel: "channel", Model: "gpt-x", Quotes: q, Configured: true, Purchase: map[string]float64{"p": 2.814}}
	row.applyProcurement(rule, rule.Origin, row.Model)
	assert.InDelta(t, 7.035, row.Purchase["cc12h"], 1e-9)
	assert.Contains(t, row.Purchase, "cc")
	assert.NotContains(t, row.Purchase, "cr")
	for _, bad := range []procurementRule{{Name: rule.Name, Group: "other", Unit: 1, Origin: rule.Origin}, {Name: rule.Name, Group: rule.Group, Origin: "https://other", Unit: 1}} {
		row.Purchase = nil
		row.applyProcurement(bad, rule.Origin, row.Model)
		assert.Nil(t, row.Purchase)
	}
	row.Quotes = append(q, q...)
	row.applyProcurement(rule, rule.Origin, row.Model)
	assert.Nil(t, row.Purchase)
	row.Quotes = q
	row.Purchase = map[string]float64{"p": 123}
	row.applyProcurement(rule, rule.Origin, row.Model)
	assert.Equal(t, map[string]float64{"p": 123}, row.Purchase)
	assert.Equal(t, "price", row.Change)
}

func TestProcurementCurrencies(t *testing.T) {
	book := parsePublicBook([]byte(`{"data":{"list":[{"canonicalName":"claude-m","priceCurrency":"usd","priceMultiplier":0.55,"charges":{"prompt":{"price":"4","unit":"per_M_tokens"},"completion":{"price":"20","unit":"per_M_tokens"},"cache_write_1h":{"price":"8","unit":"per_M_tokens"}}}]}}`))
	row := evaluationRow{Channel: "K", Model: "claude-m", Configured: true, Quotes: book["claude-m"]}
	row.applyProcurement(procurementRule{Name: "K", Origin: "https://kumoapi.com", Unit: 1}, "https://kumoapi.com", row.Model)
	assert.Equal(t, map[string]float64{"p": 2.2, "c": 11, "cc1h": 4.4}, row.Purchase)
	book = parsePublicBook([]byte(`{"success":true,"group_ratio":{"normal":0.12},"data":[{"model_name":"gpt-a","enable_groups":["normal"],"billing_mode":"tiered_expr","billing_expr":"len <= 272000 ? tier(\"base\", p * 8 + c * 40 + cc12h * 20) : tier(\"long\", p * 16 + c * 60)"}]}`))
	row = evaluationRow{Channel: "Y", Model: "gpt-a", Configured: true, Quotes: book["gpt-a"]}
	row.applyProcurement(procurementRule{Name: "Y", Origin: yunquOrigin, Group: "normal", Unit: 1}, yunquOrigin, row.Model)
	assert.Equal(t, map[string]float64{"p": .96, "c": 4.8, "cc12h": 2.4}, row.Purchase)
	assert.Nil(t, supplierFirstTier(`tier("base", p * 8 + c * 40) * 2`))
	assert.Nil(t, supplierFirstTier(`tier("base", p * 8 + p * 5)`))
}

func TestKumoReviewedQuote(t *testing.T) {
	const raw = `{"data":{"list":[{"canonicalName":"m","channelTags":["public"],"priceCurrency":"usd","priceMultiplier":1.6,"charges":{"prompt":{"price":"4","unit":"per_M_tokens"},"completion":{"price":"20","unit":"per_M_tokens"}}}]}}`
	var rule procurementRule
	require.NoError(t, common.UnmarshalJsonStr(`{"name":"K","origin":"https://kumoapi.com","group":"private","unit":1,"kumo_catalog":{"group":"private","tag":"public","models":["m"]}}`, &rule))
	book := parsePublicBook([]byte(raw))
	require.Len(t, book["m"], 1)
	check := rule.quoteCheck("m")
	require.False(t, check.missing(book))
	row := evaluationRow{Configured: true, Channel: "K", Model: "alias", Quotes: book["m"]}
	row.applyProcurement(rule, rule.Origin, "m")
	assert.Equal(t, map[string]float64{"p": 6.4, "c": 32}, row.Purchase)
	for _, pair := range [][2]string{{`["public"]`, `["another"]`}, {`["public"]`, `["public","another"]`}, {`["public"]`, `[]`}, {"usd", "eur"}, {"1.6", "0"}} {
		assert.True(t, check.missing(parsePublicBook([]byte(strings.Replace(raw, pair[0], pair[1], 1)))))
	}
	assert.True(t, check.missing(publicBook{"m": append(book["m"], book["m"]...)}))
	assert.True(t, rule.quoteCheck("other").missing(publicBook{"other": book["m"]}))
	for _, bad := range []procurementRule{{Origin: rule.Origin, Group: rule.Group}, {Origin: rule.Origin, Group: "other", KumoCatalog: rule.KumoCatalog}, {Origin: yunquOrigin, Group: rule.Group, KumoCatalog: rule.KumoCatalog}, {Origin: rule.Origin, Group: rule.Group, GroupID: "99", KumoCatalog: rule.KumoCatalog}} {
		assert.True(t, bad.quoteCheck("m").missing(book))
	}
	ch := &model.Channel{Id: 1, Models: "m", BaseURL: &rule.Origin}
	ids := []string{"m"}
	old := model.UpstreamSnapshot{Changes: `{"QuoteOrigin":"https://kumoapi.com","PendingQuotes":{"m":""}}`}
	saved, delta := updateCatalog(old, 1, ids, book, rule.Origin, rule)
	messages := catalogAlerts(ch, rule, ids, book, &delta)
	require.Len(t, messages, 1)
	assert.Contains(t, messages[0], "已恢复")
	assert.Empty(t, catalogAlerts(ch, rule, ids, book, &delta))
	encoded, err := common.Marshal(delta)
	require.NoError(t, err)
	saved.Changes = string(encoded)
	changed := parsePublicBook([]byte(strings.Replace(raw, "1.6", "1.8", 1)))
	_, delta = updateCatalog(saved, 2, ids, changed, rule.Origin, rule)
	assert.Equal(t, "price", delta.Risk["m"])
	_, delta = updateCatalog(saved, 2, ids, parsePublicBook([]byte(strings.Replace(raw, "public", "other", 1))), rule.Origin, rule)
	assert.Equal(t, "unavailable", delta.Risk["m"])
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
	row.applyProcurement(rule, rule.Origin, row.Model)
	assert.Equal(t, map[string]float64{"1K": .028, "4K": .04}, row.ImagePurchase)
	assert.Nil(t, row.Purchase)
	rule.Verified = map[string]map[string]float64{"text": {"p": 1, "c": 2}}
	row = evaluationRow{Configured: true, Channel: "images", Model: "text"}
	row.applyProcurement(rule, rule.Origin, row.Model)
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

func TestProcurementDailyBills(t *testing.T) {
	saved := yunquPricingTransport
	defer func() { yunquPricingTransport = saved }()
	yunquPricingTransport = yunquTestTransport(func(req *http.Request) (*http.Response, error) {
		assert.Equal(t, panshiOrigin+"/v1/usage?start_date=2026-12-16&end_date=2026-12-16", req.URL.String())
		assert.Equal(t, "Bearer fixture", req.Header.Get("Authorization"))
		rec := httptest.NewRecorder()
		rec.WriteString(`{"isValid":true,"unit":"USD","model_stats":[{"model":"m","requests":2,"input_tokens":1000,"output_tokens":100,"cache_read_tokens":2000,"cache_creation_tokens":0,"total_tokens":3100,"actual_cost":0.0032}]}`)
		return rec.Result(), nil
	})
	raw := []byte(`{"isValid":true,"unit":"USD","daily_usage":[{"date":"2026-12-16","requests":2,"actual_cost":0.0032}]}`)
	h := readPanshiDays(t.Context(), GetAuthHeader("fixture"), raw)
	require.False(t, h.Failed)
	row := evaluationRow{Purchase: map[string]float64{"p": 2, "c": 10, "cr": .1}}
	row.reconcilePanshi(h, "m", 1)
	require.Equal(t, "matched", row.Bill.State)
	assert.InDelta(t, .1, row.Bill.Cache["cr"], 1e-10)
	row.reconcilePanshi(h, "m", 2)
	assert.Equal(t, "difference", row.Bill.State)
	assert.Empty(t, row.Bill.Cache)
	assert.Equal(t, .1, row.Purchase["cr"])
	delete(row.Purchase, "cr")
	row.reconcilePanshi(h, "m", 1)
	assert.Equal(t, "partial", row.Bill.State)
	assert.NotContains(t, row.Purchase, "cr")
	s := h.Models["m"]
	*s.Input = 0
	*s.Output = 0
	*s.Read = s.Total
	row.reconcilePanshi(h, "m", 1)
	assert.InDelta(t, 3200./3100, row.Purchase["cr"], 1e-10)
	*s.Read = 0
	*s.Write = s.Total
	row.reconcilePanshi(h, "m", 1)
	assert.Equal(t, "partial", row.Bill.State)
	assert.NotContains(t, row.Purchase, "cc")
	assert.NotContains(t, row.Purchase, "cc1h")
	row.reconcilePanshi(h, "other", 1)
	assert.Equal(t, "idle", row.Bill.State)
	bad := readPanshiDays(t.Context(), nil, nil)
	row.reconcilePanshi(bad, "m", 1)
	assert.Equal(t, "unavailable", row.Bill.State)
}

func TestKumoUpstreamBalance(t *testing.T) {
	saved := yunquPricingTransport
	t.Cleanup(func() { yunquPricingTransport = saved })
	const origin = "https://kumoapi.com"
	ch := &model.Channel{Key: "fixture", Balance: 99, BalanceUpdatedTime: time.Now().Unix()}
	for _, tc := range []struct {
		body, state string
		value       float64
	}{
		{`{"remaining":44.9221924419,"unit":"Credits"}`, "ok", 44.9221924419},
		{`{"remaining":0,"unit":"Credits"}`, "empty", 0},
		{`{"remaining":1,"unit":"Credits"}`, "low", 1},
		{`{"unit":"Credits"}`, "unknown", 0},
		{`{"remaining":8,"unit":"USD"}`, "unknown", 0},
		{`{"remaining":8,"unit":"Credits","is_valid":false}`, "unknown", 0},
		{`{"remaining":8,"unit":"Credits","isValid":false}`, "unknown", 0},
		{`{"remaining":8,"unit":"Credits","subscription":{}}`, "unknown", 0},
	} {
		yunquPricingTransport = yunquTestTransport(func(req *http.Request) (*http.Response, error) {
			assert.Equal(t, origin+"/v1/usage", req.URL.String())
			assert.Equal(t, "Bearer fixture", req.Header.Get("Authorization"))
			rec := httptest.NewRecorder()
			rec.WriteString(tc.body)
			return rec.Result(), nil
		})
		n, unit := readUpstreamBalance(t.Context(), ch, origin, nil)
		assert.Equal(t, tc.state, upstreamBalanceState(n), tc.body)
		if tc.state == "unknown" {
			assert.Nil(t, n)
			assert.Empty(t, unit)
			continue
		}
		require.NotNil(t, n)
		assert.Equal(t, tc.value, *n)
		assert.Equal(t, "Credits", unit)
	}
}

func TestProcurementPriceAlerts(t *testing.T) {
	const origin = "https://sixoner.ai"
	rule := procurementRule{Name: "Test", Origin: origin, Group: "MaX", Unit: 1}
	selected := publicQuote{Group: "MaX", Multiplier: 0.85, Input: 8}
	other := publicQuote{Group: "Max", Multiplier: 0.9}
	old, _ := updateCatalog(model.UpstreamSnapshot{}, 1, []string{"m"}, publicBook{"m": {selected, other}}, origin, rule)
	other.Multiplier = 2
	for _, tc := range []struct {
		name   string
		quotes []publicQuote
		rule   procurementRule
		risk   string
	}{
		{"other group changes", []publicQuote{other, selected}, rule, ""},
		{"other group removed", []publicQuote{selected}, rule, ""},
		{"missing rule", []publicQuote{other}, procurementRule{}, ""},
		{"missing quote", []publicQuote{other}, rule, "unavailable"},
		{"duplicate quote", []publicQuote{selected, selected}, rule, "unavailable"},
		{"multiplier", []publicQuote{{Group: "MaX", Multiplier: 0.9, Input: 8}}, rule, "price"},
		{"base rate", []publicQuote{{Group: "MaX", Multiplier: 0.85, Input: 9}}, rule, "price"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			book := publicBook{"m": tc.quotes}
			next, delta := updateCatalog(old, 2, []string{"m"}, book, origin, tc.rule)
			assert.Equal(t, tc.risk, delta.Risk["m"])
			assert.Equal(t, tc.risk == "price", delta.PriceChanged["m"] == 2)
			_, again := updateCatalog(next, 3, []string{"m"}, book, origin, tc.rule)
			assert.Empty(t, again.Risk)
		})
	}
	_, delta := updateCatalog(old, 2, []string{"other"}, publicBook{"m": {other}}, origin, rule)
	assert.Equal(t, "removed", delta.Risk["m"])
}

func TestCandidateResponse(t *testing.T) {
	stream := "data: {\"choices\":[{\"delta\":{\"content\":\"OK\"},\"finish_reason\":\"stop\"}]}\n\n"
	for _, tc := range []struct {
		protocol    string
		stream      bool
		raw, reason string
	}{
		{"chat", true, stream, "interrupted"},
		{"chat", true, stream + "data: [DONE]\n", ""},
		{"chat", false, `{"choices":[{"message":{"content":"not OK"},"finish_reason":"stop"}]}`, "answer"},
		{"responses", false, `{"status":"completed","output":[{"content":[{"type":"output_text","text":"OK"}]}]}`, ""},
		{"messages", false, `{"type":"message","stop_reason":"end_turn","content":[]}`, "empty"},
		{"messages", true, "data: {\"type\":\"error\"}", "invalid"},
	} {
		assert.Equal(t, tc.reason, candidateprobe.Validate([]byte(tc.raw), tc.protocol, tc.stream, "OK").Reason)
	}
}

func TestInventoryWorkerPostgres(t *testing.T) {
	dsn := os.Getenv("INVENTORY_TEST_DSN")
	if dsn == "" {
		t.Skip("set INVENTORY_TEST_DSN to isolated PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn))
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Exec("CREATE SCHEMA inventory_worker_test").Error)
	require.NoError(t, tx.Exec("SET LOCAL search_path TO inventory_worker_test").Error)
	saved, transport, engine := model.DB, yunquPricingTransport, common.MainDatabaseType()
	defer func() { model.DB = saved; yunquPricingTransport = transport; common.SetMainDatabaseType(engine) }()
	model.DB = tx
	common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
	require.NoError(t, tx.AutoMigrate(&model.Channel{}))
	require.NoError(t, tx.AutoMigrate(model.InventoryModels()...))
	origin := "https://sixoner.ai"
	for _, id := range []int{1, 2} {
		require.NoError(t, tx.Create(&model.Channel{Id: id, Type: 1, Name: "Example", Status: 1, BaseURL: &origin, Key: "fixture", Balance: 88}).Error)
	}
	dir := t.TempDir()
	t.Setenv("TEXT_BILLING_SHADOW_DIR", dir)
	path := filepath.Join(dir, "sources.json")
	t.Setenv("INVENTORY_SOURCES_FILE", path)
	require.NoError(t, os.WriteFile(path, []byte(`{"https://sixoner.ai":{"Channel":1,"Unit":"units","Account":"private-alias","Mode":"shadow"}}`), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "procurement.json"), []byte(`{"1":{"origin":"https://sixoner.ai","name":"Example","unit":0.5}}`), 0600))
	targets, err := inventoryTargets(tx, false)
	require.NoError(t, err)
	require.Len(t, targets, 1)
	target := targets[0]
	require.ElementsMatch(t, []int{1, 2}, target.ids)
	calls := 0
	yunquPricingTransport = yunquTestTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		assert.Equal(t, origin+"/v1/usage", req.URL.String())
		rec := httptest.NewRecorder()
		if calls == 1 {
			rec.WriteString(`{"balance":60,"remaining":2}`)
		} else {
			rec.Header().Set("Retry-After", "180")
			rec.WriteHeader(http.StatusTooManyRequests)
		}
		return rec.Result(), nil
	})
	now := time.Now().Unix()
	for _, offset := range []int64{0, 60, 120} {
		require.NoError(t, pollInventory(tx, target, model.DefaultInventoryPolicy().Rules, now+offset, false))
	}
	require.Equal(t, 2, calls)
	var event model.InventoryEvent
	require.NoError(t, tx.First(&event).Error)
	assert.Equal(t, "shadow", event.Status)
	assert.Contains(t, event.Message, "30%")
	var ch model.Channel
	require.NoError(t, tx.First(&ch, 1).Error)
	assert.Equal(t, 88., ch.Balance)
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/upstream/inventory/platforms", nil)
	InventoryOverview(ctx)
	assert.Contains(t, rec.Body.String(), `"Balance":30`)
	assert.NotContains(t, rec.Body.String(), "private-alias")
	assert.NotContains(t, rec.Body.String(), "fixture")

	// A one-time account reports decimal USD as a JSON string, without a purchase rate.
	aiand := "https://api.aiand.com"
	require.NoError(t, tx.Create(&model.Channel{Id: 3, Type: constant.ChannelTypeAIand, Name: "AiAnd", Status: 1, BaseURL: &aiand, Key: "fixture"}).Error)
	yunquPricingTransport = yunquTestTransport(func(req *http.Request) (*http.Response, error) {
		assert.Equal(t, aiand+"/billing/balance", req.URL.String())
		rec := httptest.NewRecorder()
		rec.WriteString(`{"balance":"993.42593028","currency":"usd"}`)
		return rec.Result(), nil
	})
	amount := readInventory(t.Context(), inventoryTarget{platform: model.InventoryPlatform{Source: 3, Origin: aiand}, source: inventorySource{Unit: "USD"}})
	require.NotNil(t, amount)
	assert.Equal(t, 993.42593028, *amount)

	// Transition from a capped key without manufacturing a refill.
	tnt := tntOrigin
	require.NoError(t, tx.Create(&model.Channel{Id: 4, Type: 1, Name: "TNT", Status: 1, BaseURL: &tnt, Key: "relay-only"}).Error)
	old := model.InventoryPlatform{Origin: tnt, Source: 4, Epoch: "main/units", Mode: "live"}
	require.NoError(t, tx.Create(&old).Error)
	require.NoError(t, tx.Create(&model.InventoryState{Platform: old.ID, Epoch: old.Epoch, Success: now - 60, Raw: model.InventoryAmount(49.87)}).Error)
	require.NoError(t, os.WriteFile(path, []byte(`{"https://tntapi.com":{"Channel":4,"Unit":"units","Account":"main-account-balance","Mode":"live"}}`), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "procurement.json"), []byte(`{"4":{"origin":"https://tntapi.com","name":"TNT","unit":1}}`), 0600))
	targets, err = inventoryTargets(tx, true)
	require.NoError(t, err)
	require.Len(t, targets, 1)
	yunquPricingTransport = yunquTestTransport(func(req *http.Request) (*http.Response, error) {
		assert.Equal(t, tnt+"/v1/usage", req.URL.String())
		assert.Equal(t, "Bearer relay-only", req.Header.Get("Authorization"))
		rec := httptest.NewRecorder()
		rec.WriteString(`{"balance":99.788,"remaining":49.87}`)
		return rec.Result(), nil
	})
	require.NoError(t, pollInventory(tx, targets[0], model.DefaultInventoryPolicy().Rules, now, false))
	var state model.InventoryState
	require.NoError(t, tx.First(&state, old.ID).Error)
	require.NotNil(t, state.Balance)
	assert.Equal(t, 99.788, *state.Balance)
	var count int64
	require.NoError(t, tx.Model(&model.InventoryRefill{}).Where("platform = ?", old.ID).Count(&count).Error)
	assert.Zero(t, count)
	// Repeated channels using the same key share a check, without substituting
	// the account total or sharing the result with another key.
	require.NoError(t, tx.AutoMigrate(&model.UpstreamSnapshot{}))
	require.NoError(t, tx.Model(&model.Channel{}).Where("id < ?", 4).Update("status", 2).Error)
	for id, key := range map[int]string{5: "relay-only", 6: "other"} {
		require.NoError(t, tx.Create(&model.Channel{Id: id, Type: 1, Status: 1, Name: "TNT", BaseURL: &tnt, Key: key}).Error)
	}
	calls = 0
	yunquPricingTransport = yunquTestTransport(func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		if req.URL.Path == "/v1/usage" {
			calls++
			if req.Header.Get("Authorization") == "Bearer other" {
				rec.WriteString(`{"remaining":0}`)
			} else {
				rec.WriteString(`{"remaining":12}`)
			}
		} else {
			rec.WriteString(`{"data":[{"id":"m"}]}`)
		}
		return rec.Result(), nil
	})
	require.NoError(t, syncCatalogWithRechecks(t.Context(), map[string]publicBook{}, [2]time.Duration{}))
	assert.Equal(t, 2, calls)
	var snapshots []model.UpstreamSnapshot
	require.NoError(t, tx.Order("channel_id").Find(&snapshots).Error)
	require.Len(t, snapshots, 3)
	for i, want := range []float64{12, 12, 0} {
		require.NotNil(t, snapshots[i].Balance)
		assert.Equal(t, want, *snapshots[i].Balance)
	}
	require.NoError(t, tx.Model(&model.Channel{}).Where("id = ?", 1).Update("status", 1).Error)
	// A due shared wallet and the collector should make one request.
	require.NoError(t, tx.AutoMigrate(&model.BalanceWallet{}))
	rate := 10.
	wallet := &model.BalanceWallet{OwnerID: 1, Name: "Shared", Revision: "first", Mode: "custom", Endpoint: origin + "/balance", Auth: "bearer", Field: "balance", Currency: "CNY", CreditsPerCNY: &rate, RefreshMinutes: 10, NextAt: common.GetTimestamp() - 1}
	require.NoError(t, model.SaveBalanceWallet(&ch, "", wallet))
	savedEnabled, savedWallet := service.InventoryEnabled, walletTransport
	defer func() { service.InventoryEnabled, walletTransport = savedEnabled, savedWallet }()
	service.InventoryEnabled = true
	calls = 0
	walletTransport = func(req *http.Request) (*http.Response, error) {
		calls++
		rec := httptest.NewRecorder()
		rec.WriteString(`{"balance":120}`)
		return rec.Result(), nil
	}
	require.NoError(t, tx.Model(&model.InventoryPlatform{}).Where("id = ?", target.platform.ID).Updates(map[string]any{"mode": "live", "source": 1}).Error)
	require.NoError(t, tx.Model(&model.InventoryState{}).Where("platform = ?", target.platform.ID).Updates(map[string]any{"attempt": now, "next_due": now + 10, "retry_at": 0}).Error)
	summary, err := refreshDueWallets(t.Context())
	require.NoError(t, err)
	assert.Zero(t, summary.Queried)
	target.platform.Mode = "live"
	target.source.Unit = "credits"
	amount = readInventory(t.Context(), target)
	require.NotNil(t, amount)
	assert.Equal(t, 120., *amount)
	stored, err := model.GetBalanceWallet(wallet.ID)
	require.NoError(t, err)
	assert.Equal(t, 12., stored.Amount)
	assert.Equal(t, 1, calls)

	// A stalled worker cannot indefinitely block standalone wallet refresh.
	require.NoError(t, tx.Model(wallet).Update("next_at", 1).Error)
	summary, err = refreshDueWallets(t.Context())
	require.NoError(t, err)
	assert.EqualValues(t, 1, summary.Queried)
	assert.Equal(t, 2, calls)

}

func TestTNTAccountBalance(t *testing.T) {
	const origin = "https://tntapi.com"
	transport := yunquPricingTransport
	defer func() { yunquPricingTransport = transport }()
	ch := &model.Channel{Key: "limited"}
	raw := `{"mode":"quota_limited","remaining":49.87,"quota":{"limit":50}}`
	yunquPricingTransport = yunquTestTransport(func(req *http.Request) (*http.Response, error) {
		assert.Equal(t, origin+"/v1/usage", req.URL.String())
		rec := httptest.NewRecorder()
		rec.WriteString(raw)
		return rec.Result(), nil
	})
	got, _ := readBalanceScope(t.Context(), ch, origin, nil, true)
	assert.Nil(t, got)
	key, _ := readUpstreamBalance(t.Context(), ch, origin, nil)
	require.NotNil(t, key)
	assert.Equal(t, 49.87, *key)
	raw = `{"balance":0,"remaining":49.87}`
	got, _ = readBalanceScope(t.Context(), ch, origin, nil, true)
	require.NotNil(t, got)
	assert.Zero(t, *got)
}

func TestCatalogQuoteNotices(t *testing.T) {
	origin := "https://sixoner.ai"
	mapping := `{"alias":"a"}`
	ch := &model.Channel{Id: 23, Models: "alias,b,c", ModelMapping: &mapping, BaseURL: &origin}
	rule := procurementRule{Origin: origin, Group: "MaX"}
	ids := []string{"a", "b", "c"}
	prior := publicQuote{Group: "MaX", GroupID: "346", Multiplier: 0.85}
	next := publicQuote{Group: "Max.", GroupID: "346", Multiplier: 0.85}
	other := publicQuote{Group: "Max", GroupID: "334", Multiplier: 0.9}
	old, _ := updateCatalog(model.UpstreamSnapshot{}, 1, ids, publicBook{"a": {prior}, "b": {prior}, "c": {prior}}, origin, rule)
	book := publicBook{"a": {other, next}, "b": {next}, "c": {next}}
	renamed, delta := updateCatalog(old, 2, ids, book, origin, rule)
	require.Empty(t, catalogAlerts(ch, rule, ids, book, &delta))
	bound := rule.boundTo(delta)
	assert.Equal(t, "Max.", bound.Group)
	assert.Equal(t, "346", bound.GroupID)
	assert.Nil(t, bound.quoteCheck("a").quote([]publicQuote{{Group: "Max.", GroupID: "334"}}))
	assert.Equal(t, &next, bound.quoteCheck("a").quote([]publicQuote{{Group: "Max.", GroupID: "334"}, next}))
	changed := next
	changed.Multiplier = 1.2
	_, priceDelta := updateCatalog(old, 3, ids, publicBook{"a": {changed}, "b": {next}, "c": {next}}, origin, rule)
	assert.Equal(t, "price", priceDelta.Risk["a"])
	absent := publicBook{"a": {other}, "b": {other}, "c": {other}}
	_, delta = updateCatalog(renamed, 4, ids, absent, origin, rule)
	rule = rule.boundTo(delta)
	messages := catalogAlerts(ch, rule, ids, absent, &delta)
	require.Len(t, messages, 1)
	for _, part := range []string{"#23 sixoner.ai", "无法核实", "分组 ID 346", "目录已收录", "3 个模型", "alias、b、c"} {
		assert.Contains(t, messages[0], part)
	}
	delta.Risk = nil
	assert.Empty(t, catalogAlerts(ch, rule, nil, book, &delta))
	assert.Empty(t, catalogAlerts(ch, rule, ids[:2], book, &delta))
	for _, bad := range [][]publicQuote{nil, {next, next}, {next, prior}, {{Group: "Max.", GroupID: "334", Multiplier: 0.85}}, {{Group: "Max.", GroupID: "346"}}} {
		book["a"] = bad
		assert.Empty(t, catalogAlerts(ch, rule, ids, book, &delta))
	}
	book["a"] = []publicQuote{next}
	messages = catalogAlerts(ch, rule, ids, book, &delta)
	require.Len(t, messages, 1)
	assert.Contains(t, messages[0], "🟢")
	assert.Empty(t, catalogAlerts(ch, rule, ids, book, &delta))
	for _, ambiguous := range [][]publicQuote{{other}, {next, next}, {{Group: "Max.", Multiplier: 0.85}}} {
		book["a"] = ambiguous
		d := upstreamChanges{Risk: map[string]string{"a": "unavailable"}, PendingQuotes: map[string]string{"a": "346"}}
		messages = catalogAlerts(ch, rule, nil, book, &d)
		require.Len(t, messages, 1)
		assert.Contains(t, messages[0], "目录待核实")
		assert.Contains(t, messages[0], "无法核实")
		assert.NotContains(t, messages[0], "已改名")
	}
}

func TestQuoteInvoiceAliasExemption(t *testing.T) {
	origin := "https://sixoner.ai"
	mapping := `{"covered":"m","stale":"m"}`
	ch := &model.Channel{Id: 1, BaseURL: &origin, Models: "covered,stale,m", ModelMapping: &mapping}
	rates := map[string]float64{"p": 1, "c": 2}
	rule := procurementRule{Origin: origin, Verified: map[string]map[string]float64{"covered": rates, "stale": rates, "m": {"p": 1}}, VerifiedUpstream: map[string]string{"covered": "m", "stale": "old"}}
	delta := upstreamChanges{Risk: map[string]string{"m": "unavailable"}, PendingQuotes: map[string]string{"m": "65"}}
	messages := catalogAlerts(ch, rule, []string{"m"}, nil, &delta)
	require.Len(t, messages, 1)
	assert.Contains(t, messages[0], "2 个模型 · m、stale")
	assert.NotContains(t, messages[0], "covered")
}

func TestQuoteRecheckSharedEndpoint(t *testing.T) {
	const url = "https://sixoner.ai/api/v1/model-plaza"
	a := quoteCheck{groupID: "317", model: "opus"}
	b := quoteCheck{groupID: "317", model: "sonnet"}
	g := quoteCheck{groupID: "284", model: "gemini"}
	batch := &quoteBatch{targets: map[quoteCheck]int{a: 0, b: 0, g: 0}}
	initial := publicBook{"gemini": {{GroupID: "284", Group: "Ultra", Multiplier: 0.5}}}
	books := map[string]publicBook{url: initial}
	transport := yunquPricingTransport
	defer func() { yunquPricingTransport = transport }()
	calls := 0
	yunquPricingTransport = yunquTestTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		assert.Equal(t, url, req.URL.String())
		assert.Empty(t, req.Header.Get("Authorization"))
		rec := httptest.NewRecorder()
		rec.WriteString(`{"data":{"groups":[{"id":999,"name":"other","rate_multiplier":1,"models":[{"name":"other","pricing":{"input_price":1}}]}]}}`)
		return rec.Result(), nil
	})
	require.NoError(t, recheckQuotes(t.Context(), books, map[string]*quoteBatch{url: batch}, [2]time.Duration{}))
	assert.Equal(t, 2, calls)
	assert.False(t, batch.inconclusive(books[url], []quoteCheck{a, b}))
	assert.True(t, batch.inconclusive(books[url], []quoteCheck{g}))
	interrupted := &quoteBatch{targets: map[quoteCheck]int{a: 0}}
	interrupted.observe(initial)
	interrupted.observe(nil)
	interrupted.observe(initial)
	assert.True(t, interrupted.inconclusive(initial, []quoteCheck{a}))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, recheckQuotes(ctx, books, map[string]*quoteBatch{url: batch}, [2]time.Duration{time.Minute, time.Minute}), context.Canceled)
	assert.Equal(t, 2, calls)
}

func TestQuoteBindingScope(t *testing.T) {
	rule := procurementRule{Origin: "https://sixoner.ai", Name: "test", Group: "old"}
	old := publicBook{"m": {{Group: "old", GroupID: "284", Multiplier: 0.5}}}
	current := publicBook{"m": {{Group: "old", GroupID: "999", Multiplier: 2}, {Group: "Ultra", GroupID: "284", Multiplier: 0.5}}}
	last := upstreamChanges{QuoteOrigin: rule.Origin}
	last.Binding = rule.binding(last, old, current)
	require.NotNil(t, last.Binding)
	assert.Equal(t, "Ultra", rule.boundTo(last).Group)
	assert.Equal(t, "284", rule.boundTo(last).GroupID)
	pinned := rule
	pinned.GroupID = "999"
	assert.Equal(t, "999", pinned.boundTo(last).GroupID)
	for _, change := range []procurementRule{{Origin: "https://other", Name: "test", Group: "old"}, {Origin: rule.Origin, Name: "different", Group: "old"}, {Origin: rule.Origin, Name: "test", Group: "different"}} {
		assert.Empty(t, change.boundTo(last).GroupID)
	}
}

func TestRuntimeConfigPostgres(t *testing.T) {
	dsn := os.Getenv("INVENTORY_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn))
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Exec("CREATE SCHEMA runtime_test").Error)
	require.NoError(t, tx.Exec("SET LOCAL search_path TO runtime_test").Error)
	original, old := model.DB, model.ActiveRuntime.Swap(nil)
	defer func() { model.DB = original; model.ActiveRuntime.Store(old) }()
	model.DB = tx
	t.Setenv("NODE_TYPE", "slave")
	t.Setenv("GENERATION_CONTROL_DIR", t.TempDir())
	t.Setenv("INVENTORY_SOURCES_FILE", filepath.Join(t.TempDir(), "missing"))
	require.NoError(t, tx.AutoMigrate(&model.Channel{}, &model.SystemTask{}))
	require.NoError(t, tx.AutoMigrate(model.InventoryModels()...))
	origin := "https://example.org"
	require.NoError(t, tx.Create(&model.Channel{Id: 1, Type: 1, BaseURL: &origin, Key: "fixture", Status: 1}).Error)
	require.NoError(t, tx.Create(&model.InventoryPlatform{Origin: origin, Source: 1, Epoch: "acct/USD", Mode: "live"}).Error)
	require.NoError(t, tx.AutoMigrate(&model.RuntimeRevision{}))
	require.Error(t, LoadRuntime(t.Context()))
	initial := model.RuntimeRevision{Revision: 1, Body: `{"Commerce":true,"Inventory":true,"Sources":{"https://example.org":{"Channel":1,"Account":"acct","Mode":"live","Unit":"USD"}},"TextTopic":{"chat_id":-1,"message_thread_id":1},"InventoryTopic":{"chat_id":-1,"message_thread_id":2}}`}
	require.NoError(t, tx.Create(&initial).Error)
	for range 2 {
		require.NoError(t, tx.AutoMigrate(&model.RuntimeRevision{}))
		require.NoError(t, LoadRuntime(t.Context()))
		assert.True(t, model.CommerceEnabled())
		assert.True(t, service.InventoryActive())
	}
	targets, err := inventoryTargets(tx, true)
	require.NoError(t, err)
	require.Len(t, targets, 1)
	cfg, err := initial.Decode()
	require.NoError(t, err)
	cfg.InventoryTopic = cfg.TextTopic
	require.Error(t, validateRuntime(tx, cfg))
	cfg, err = initial.Decode()
	require.NoError(t, err)
	cfg.Sources[origin] = model.InventorySource{Channel: 1, Mode: "live", Account: "other", Unit: "USD"}
	require.Error(t, validateRuntime(tx, cfg))
	cfg, err = initial.Decode()
	require.NoError(t, err)
	*cfg.Commerce = false
	*cfg.Inventory = false
	require.NoError(t, model.SaveRuntimeConfig(tx, 1, 42, cfg))
	require.Error(t, model.SaveRuntimeConfig(tx, 1, 42, cfg))
	require.NoError(t, LoadRuntime(t.Context()))
	assert.False(t, model.CommerceEnabled())
	assert.False(t, service.InventoryActive())
	var task model.SystemTask
	require.NoError(t, tx.Last(&task).Error)
	assert.Equal(t, model.SyncTaskType(model.SyncTopicRuntime), task.Type)
	require.NoError(t, tx.Create(&model.RuntimeRevision{Revision: 3, Body: "{}"}).Error)
	require.Error(t, LoadRuntime(t.Context()))
	assert.Equal(t, int64(2), model.ActiveRuntime.Load().Revision)
	var preserved model.RuntimeRevision
	require.NoError(t, tx.First(&preserved).Error)
	assert.Equal(t, initial.Body, preserved.Body)
}
