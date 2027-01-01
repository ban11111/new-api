package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/tokenkit"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func billingTestNodes(t *testing.T, addr string) [2]*redis.Client {
	t.Helper()
	secret := common.CryptoSecret
	t.Cleanup(func() { common.CryptoSecret = secret })
	common.CryptoSecret = t.TempDir()
	t.Setenv("CRYPTO_SECRET", common.CryptoSecret)

	var clients [2]*redis.Client
	for i := range clients {
		client := redis.NewClient(&redis.Options{Addr: addr, MaxRetries: -1})
		t.Cleanup(func() { client.Close() })
		clients[i] = client
	}

	return clients
}

// Scope Redis to the meter. The wallet fixture uses transactional Postgres
// with its unrelated asynchronous wallet cache disabled.
func startBillingTestNode(c *gin.Context, client *redis.Client) *TextShadow {
	return startBillingTestFormat(c, client, types.RelayFormatOpenAIResponses)
}

func startBillingTestFormat(c *gin.Context, client *redis.Client, format types.RelayFormat) *TextShadow {
	prev, enabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = client, true
	defer func() { common.RDB, common.RedisEnabled = prev, enabled }()
	return StartTextShadow(c, format)
}

func TestShadowTextLedger(t *testing.T) {
	nodes := billingTestNodes(t, miniredis.RunT(t).Addr())
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	t.Setenv("TEXT_BILLING_SHADOW_DIR", dir)
	const expr = `tier("base", p * 2 + c * 10 + cr * 0.2 + cc * 3)`
	data, err := common.Marshal(map[string]string{"37/gpt-4o": expr})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "purchase.json"), data, 0600))
	const body = `{"model":"gpt-4o","input":"private sample prompt","reasoning":{"effort":"none"},"max_output_tokens":10}`
	const stream = `data: {"type":"response.output_text.delta","delta":"hel"}

data: {"type":"response.reasoning_text.delta","delta":"private thoughts"}

data: {"type":"response.output_text.delta","delta":"lo"}

data: {"type":"response.completed","response":{"output":[{"type":"message","content":[{"type":"output_text","text":"hello"}]}]}}

`
	for i, id := range []string{"first", "second", "third"} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		s := startBillingTestNode(c, nodes[i%2])
		require.NotNil(t, s)
		info := &relaycommon.RelayInfo{UserId: 1, TokenId: 2, RequestId: id, TieredBillingSnapshot: &billingexpr.BillingSnapshot{ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), QuotaPerUnit: 1e6, GroupRatio: 1}}
		if i == 2 {
			info.UserId = 2
		}
		s.Begin(info, 26)
		s.End(false)
		info.RetryIndex++
		s.Begin(info, 37)
		_, err = c.Writer.WriteString(stream[:10])
		require.NoError(t, err)
		_, err = c.Writer.Write([]byte(stream[10:]))
		require.NoError(t, err)
		u := &dto.Usage{PromptTokens: 100, CompletionTokens: 13}
		u.PromptTokensDetails.CachedTokens = 10
		u.PromptTokensDetails.CacheWriteTokens = 50
		u.CompletionTokenDetails.ReasoningTokens = 12
		s.observe(info, u, false, false, 362)
		s.End(true)
		s.Finish(c, info)
		common.CleanupBodyStorage(c)
		assert.Equal(t, stream, recorder.Body.String())
		require.ErrorIs(t, s.publish(), os.ErrExist)
		files, err := filepath.Glob(filepath.Join(dir, "*.json"))
		require.NoError(t, err)
		require.Len(t, files, i+2)
		for _, file := range files {
			raw, err := os.ReadFile(file)
			require.NoError(t, err)
			assert.NotContains(t, string(raw), "private")
		}
		require.Len(t, s.bundle.Attempts, 2)
		assert.Nil(t, s.bundle.Attempts[0].CostCNY)
		require.NotNil(t, s.bundle.Attempts[1].CostCNY)
		assert.InDelta(t, 0.000362, *s.bundle.Attempts[1].CostCNY, 1e-12)
		sale := s.bundle.Customer
		assert.Equal(t, "shadow", sale.Status)
		assert.Equal(t, tokenkit.Count("gpt-4o", "private sample prompt"), sale.Input)
		assert.Equal(t, 1, sale.Visible)
		assert.True(t, sale.ReasoningDisabled)
		assert.True(t, sale.OverLimit)
		assert.Equal(t, 12, sale.Reasoning)
		require.NotNil(t, sale.NewQuota)
		assert.Equal(t, 120, *sale.NewQuota-*sale.VisibleOnlyQuota)
		assert.False(t, sale.PriorSuccess)
		assert.Zero(t, sale.Read)
		assert.Equal(t, 100, u.PromptTokens)
		assert.Equal(t, 13, u.CompletionTokens)
	}
}

func TestShadowReasoningAndTier(t *testing.T) {
	const expr = `len > 100 ? tier("long", p * 20 + cr * 2 + c * 10) : tier("short", p * 2 + cr * 1 + c * 5)`
	snap := &billingexpr.BillingSnapshot{ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), QuotaPerUnit: 1e6, GroupRatio: 1}
	for _, n := range []int{0, 7} {
		u := dto.Usage{PromptTokens: 500, CompletionTokens: 20, OutputTokensDetails: &dto.OutputTokenDetails{ReasoningTokens: 7}}
		u.CompletionTokenDetails.ReasoningTokens = n
		u.PromptTokensDetails.CachedTokens = 80
		u.PromptTokensDetails.CacheWriteTokens = 100
		sale := shadowSale{Input: 100, Visible: 4, ReasoningDisabled: true}
		sale.measure(shadowUsageFrom(&u, false, false), true)
		sale.quote(snap, billingexpr.RequestInput{})
		require.NotNil(t, sale.NewQuota)
		assert.Equal(t, 16, sale.Read)
		assert.Equal(t, 239, *sale.NewQuota)
		assert.Equal(t, 35, *sale.ReasoningQuota)
	}
	sale := shadowSale{Input: 101, Visible: 4}
	sale.measure(&shadowUsage{Input: 101, Output: 300, Read: 100}, true)
	sale.quote(snap, billingexpr.RequestInput{})
	require.NotNil(t, sale.NewQuota)
	assert.Equal(t, 260, *sale.NewQuota)
	assert.Zero(t, sale.Reasoning)
}

func TestShadowMeterBoundaries(t *testing.T) {
	for _, tools := range []string{
		`null`, `[]`, `[{"type":"image_generation","name":"image"}]`,
		`[{"type":"namespace","name":"ns","tools":[{"type":"web_search","name":"search"}]}]`,
		`[{"type":"function","name":"starlace_generate_image"}]`,
	} {
		_, ok := textInputSize("gpt-4o", []byte(`{"input":[{"type":"additional_tools","tools":`+tools+`},{"role":"user","content":"hello"}]}`), true)
		assert.False(t, ok, tools)
	}
	for _, u := range []*shadowUsage{nil, {Input: -1}, {Input: 10, Read: 8, Write: 8}, {Output: 10, Reasoning: 11}, {Input: 1 << 32}, {Input: 1, Write12h: 1}} {
		sale := shadowSale{Input: 20, Visible: 1}
		sale.measure(u, true)
		assert.Equal(t, "usage_unavailable", sale.Status)
		assert.Nil(t, sale.NewQuota)
	}
	purchase := shadowPurchase{Usage: &shadowUsage{Claude: true, Input: 5, Read: 50, Write: 20, Write1h: 10, Output: 8, Reasoning: 7}}
	purchase.price(`tier("a", p * 2 + cr * 1 + cc * 3 + cc1h * 5 + c * 10)`)
	require.NotNil(t, purchase.CostCNY)
	assert.InDelta(t, 0.00022, *purchase.CostCNY, 1e-12)
	for _, body := range []string{
		`{"content":[{"type":"thinking","thinking":"hidden"},{"type":"tool_use","name":"call","input":{"a":1}}]}`,
		`{"choices":[{"message":{"reasoning_content":"hidden","tool_calls":[{"function":{"name":"call","arguments":"{\"a\":1}"}}]}}]}`,
		`data: {"type":"response.output_item.added","item":{"type":"custom_tool_call","name":"call"}}
data: {"type":"response.custom_tool_call_input.delta","delta":"{\"a\":1}"}
data: {"type":"response.completed","response":{"output":[{"type":"custom_tool_call","name":"call","input":"{\"a\":1}"}]}}
`,
		`data: {"type":"response.output_item.added","item":{"type":"function_call","name":"call"}}
data: {"type":"response.function_call_arguments.delta","delta":"{\"a\":"}
data: {"type":"response.function_call_arguments.delta","delta":"1}"}
`} {
		count, ok := shadowOutput("gpt-4o", []byte(body))
		require.True(t, ok)
		assert.Equal(t, tokenkit.Count("gpt-4o", "call")+tokenkit.Count("gpt-4o", `{"a":1}`), count)
	}
	_, ok := textInputSize("gpt-4o", []byte(`{"input":[{"content":[{"type":"input_image"}]}]}`), true)
	assert.False(t, ok)
}

// A private, sanitized replay corpus is supplied locally. Never check customer
// payloads, supplier rates or account identifiers into testdata.
func TestShadowReplay(t *testing.T) {
	dir := os.Getenv("TEXT_SHADOW_REPLAY")
	if dir == "" {
		t.Skip("no local replay corpus")
	}
	var rows []struct {
		Model, Case, Body, Reply, Sale, Buy   string
		Channel, ExpectedRead, ExpectedPrefix int
		OK, Repeat                            bool
		Usage                                 dto.Usage
		ExpectedCost                          *float64
		ExpectedOld                           float64
	}
	raw, err := os.ReadFile(filepath.Join(dir, "records.json"))
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(raw, &rows))
	require.Len(t, rows, 191)
	type record struct {
		Model, Case           string
		Channel               int
		Customer              shadowSale
		Purchase              shadowPurchase
		Old, VisibleOnly, New float64
	}
	var out []record
	matched := 0
	for _, x := range rows {
		item := record{Model: x.Model, Case: x.Case, Channel: x.Channel}
		item.Purchase.Channel = x.Channel
		item.Purchase.Failed = !x.OK
		if x.Usage.PromptTokens != 0 {
			item.Purchase.Usage = shadowUsageFrom(&x.Usage, false, false)
		}
		item.Purchase.price(x.Buy)
		if x.ExpectedCost != nil {
			require.NotNil(t, item.Purchase.CostCNY, x.Case)
			require.InDelta(t, *x.ExpectedCost, *item.Purchase.CostCNY, 1e-10)
		} else {
			require.Nil(t, item.Purchase.CostCNY)
		}
		s := &item.Customer
		s.Status = "excluded"
		var ok bool
		s.Input, ok = textInputSize(x.Model, []byte(x.Body), true)
		require.True(t, ok)
		if x.OK {
			matched++
			s.Visible, ok = shadowOutput(x.Model, []byte(x.Reply))
			require.True(t, ok)
			s.ReasoningDisabled = x.Case == "none" || strings.HasPrefix(x.Model, "deepseek")
			s.OutputLimit = 512
			s.VerifiedPrefix = x.ExpectedPrefix
			s.measure(item.Purchase.Usage, x.Repeat)
			require.Equal(t, x.ExpectedRead, s.Read)
			snap := &billingexpr.BillingSnapshot{ExprString: x.Sale, ExprHash: billingexpr.ExprHashString(x.Sale), GroupRatio: 1, QuotaPerUnit: 1e6}
			// Historical prices are in CNY per million. Preserve fractional amounts
			// here rather than treating the replay scale as actual wallet units.
			s.quote(snap, billingexpr.RequestInput{})
			require.Equal(t, "shadow", s.Status)
			amount := func(u *dto.Usage) float64 {
				params := BuildTieredTokenParams(u, false, billingexpr.UsedVarsByHash(x.Sale, snap.ExprHash))
				r, err := billingexpr.ComputeTieredQuota(snap, params)
				require.NoError(t, err)
				return r.ActualQuotaBeforeGroup
			}
			item.Old = amount(&x.Usage) / 1e6
			require.InDelta(t, x.ExpectedOld, item.Old, 1e-10)
			independent := dto.Usage{PromptTokens: s.Input, CompletionTokens: s.Visible}
			independent.PromptTokensDetails.CachedTokens = s.Read
			item.VisibleOnly = amount(&independent) / 1e6
			independent.CompletionTokens += s.Reasoning
			exact := amount(&independent)
			item.New = exact / 1e6
			require.Equal(t, common.QuotaRound(exact), *s.NewQuota)
			require.GreaterOrEqual(t, item.New, item.VisibleOnly)
		}
		out = append(out, item)
	}
	require.Equal(t, 186, matched)
	data, err := common.Marshal(out)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "results.json"), data, 0600))
}

func setupIndependentSettlement(t *testing.T) {
	t.Helper()
	if dsn := os.Getenv("TEST_POSTGRES_DSN"); dsn != "" {
		oldDB, oldLog := model.DB, model.LOG_DB
		mainKind, logKind := common.MainDatabaseType(), common.LogDatabaseType()
		t.Cleanup(func() { model.DB, model.LOG_DB = oldDB, oldLog; common.SetDatabaseTypes(mainKind, logKind) })
		isolated := func(tables ...any) *gorm.DB {
			db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
			require.NoError(t, err)
			conn, err := db.DB()
			require.NoError(t, err)
			t.Cleanup(func() { conn.Close() })
			tx := db.Begin()
			require.NoError(t, tx.Error)
			t.Cleanup(func() { tx.Rollback() })
			name := fmt.Sprintf("billing_%d", time.Now().UnixNano())
			require.NoError(t, tx.Exec("CREATE SCHEMA "+name).Error)
			require.NoError(t, tx.Exec("SET LOCAL search_path TO "+name).Error)
			require.NoError(t, tx.AutoMigrate(tables...))
			return tx
		}
		common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
		model.DB = isolated(&model.User{}, &model.Channel{}, &model.Token{}, &model.Ability{})
		// Initialize dialect-specific column names for quota rejection lookups.
		t.Setenv("LOG_SQL_DSN", "")
		require.NoError(t, model.InitLogDB())
		model.LOG_DB = isolated(&model.Log{})
		var version string
		require.NoError(t, model.DB.Raw("SELECT version()").Scan(&version).Error)
		t.Log(version)
	} else {
		truncate(t)
	}
}
func TestIndependentSettlement(t *testing.T) {
	nodes := billingTestNodes(t, miniredis.RunT(t).Addr())
	setupIndependentSettlement(t)
	seedUser(t, 901, 10000)
	seedToken(t, 902, 901, "fixture", 10000)
	seedChannel(t, 37)
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	t.Setenv("TEXT_BILLING_SHADOW_DIR", dir)
	t.Setenv("TEXT_BILLING_INDEPENDENT_MODELS", "gpt-4o")
	const expr = `tier("base", p * 2 + c * 10 + cr * 1 + cc * 3)`
	data, err := common.Marshal(map[string]string{"37/gpt-4o": expr, "26/gpt-4o": expr})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "purchase.json"), data, 0600))
	balance := 10000
	old := textCatalog
	t.Cleanup(func() { textCatalog = old })
	const desktopTools = `[{"type":"namespace","name":"local","tools":[{"type":"custom","name":"patch"},{"type":"function","name":"lookup"}]}]`
	for i, reserve := range []int{100, 2, 100, 100, 100, 100} {

		id := fmt.Sprintf("independent-%d", i)
		c := newBillingTestContext(t)
		c.Set(common.RequestIdKey, id)
		body := `{"model":"gpt-4o","input":"hello","reasoning":{"effort":"none"}}`
		wantInput := 1
		if i >= 4 {
			// Replayed ciphertext must not inflate the reservation or change the final invoice.
			body = `{"model":"gpt-4o","input":[{"type":"reasoning","summary":[],"content":null,"encrypted_content":"opaque-history"},{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}]}`
		}
		if i == 5 {
			body = strings.Replace(body, `"input":[`, `"input":[{"type":"additional_tools","role":"developer","tools":`+desktopTools+`},`, 1)
			wantInput += tokenkit.Count("gpt-4o", desktopTools)
		}
		c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		meter := startBillingTestNode(c, nodes[i%2])
		require.NotNil(t, meter)
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 37}, OriginModelName: "gpt-4o",
			RelayFormat: types.RelayFormatOpenAIResponses, StartTime: time.Now(),
			UserId: 901, TokenId: 902, TokenKey: "fixture", RequestId: id, ForcePreConsume: true,
			TieredBillingSnapshot: &billingexpr.BillingSnapshot{
				BillingMode: "tiered_expr", ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), QuotaPerUnit: 1e6, GroupRatio: 1,
			},
		}
		if i >= 2 {
			textCatalog = map[string]textCatalogGroup{"managed": {Models: map[string][]textRoute{"gpt-4o": {{Channel: 37}, {Channel: 26}}}}}
			info.UsingGroup = "managed"
		}
		if i == 5 {
			t.Setenv("TEXT_BILLING_INDEPENDENT_MODELS", "")
			path := filepath.Join(dir, "routes.json")
			require.NoError(t, os.WriteFile(path, []byte(`{"managed":{"IndependentResponses":["gpt-4o"],"Models":{"gpt-4o":[{"Channel":37,"Path":"/v1/responses"}]}},"other":{"Models":{"gpt-4o":[{"Channel":26,"Path":"/v1/responses"}]}}}`), 0600))
			require.NoError(t, LoadTextCatalog(path))
			info.RelayMode = relayconstant.RelayModeResponses
			info.UsingGroup = "other"
			require.Nil(t, meter.EnableSettlement(info.RelayFormat, info))
			require.NotNil(t, meter.CheckRouteBilling(info, 26))
			info.UsingGroup = "managed"
		}
		info.UserSetting.BillingPreference = "wallet_only"
		require.Nil(t, meter.EnableSettlement(info.RelayFormat, info))
		if i == 5 {
			require.Nil(t, meter.CheckRouteBilling(info, 37))
		}
		n, enabled := IndependentPromptTokens(c)
		require.True(t, enabled)
		require.Equal(t, wantInput, n)
		require.Nil(t, PreConsumeBilling(c, reserve, info))
		require.NotNil(t, meter.Begin(info, 999))
		if i < 3 {
			require.Nil(t, meter.Begin(info, 26))
			meter.End(false)
			info.RetryIndex++
		}
		require.Nil(t, meter.Begin(info, 37))
		_, err = c.Writer.WriteString(`{"output":[{"type":"message","content":[{"type":"output_text","text":"hello"}]}]}`)
		require.NoError(t, err)
		usage := &dto.Usage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120, OutputTokensDetails: &dto.OutputTokenDetails{ReasoningTokens: 3}}
		usage.PromptTokensDetails.CacheWriteTokens = 50
		usage.PromptTokensDetails.CachedTokens = 50
		PostTextConsumeQuota(c, info, usage, nil)
		meter.End(true)
		meter.Finish(c, info)
		common.CleanupBodyStorage(c)
		// Retry history and local prefix evidence cannot override an upstream cache invoice.
		want := 400
		balance -= want
		require.Equal(t, balance, getUserQuota(t, 901))
		require.Equal(t, balance, getTokenRemainQuota(t, 902))
		require.Equal(t, int64(10000-balance), getChannelUsedQuota(t, 37))
		var log model.Log
		require.NoError(t, model.LOG_DB.Where("request_id = ?", id).First(&log).Error)
		assert.Equal(t, want, log.Quota)
		assert.Equal(t, "tiered_expr", gjson.Get(log.Other, "billing_mode").Str)
		assert.False(t, gjson.Get(log.Other, "visible_output_tokens").Exists())
		if i >= 2 {
			localQuote := 41
			if i >= 4 {
				// Changed history cannot reuse the exact-request cache marker.
				localQuote = 40 + 2*wantInput
				assert.False(t, gjson.Get(log.Other, "admin_info.customer_ledger.PriorSuccess").Bool())
			}
			assert.EqualValues(t, localQuote, gjson.Get(log.Other, "admin_info.customer_ledger.LocalQuote").Int())
			assert.EqualValues(t, 400, gjson.Get(log.Other, "admin_info.customer_ledger.UpstreamQuote").Int())
			assert.False(t, gjson.Get(log.Other, "adjusted_quota").Exists())
		}
		assert.Equal(t, 100, log.PromptTokens)
		assert.Equal(t, 20, log.CompletionTokens)
		assert.EqualValues(t, 50, gjson.Get(log.Other, "cache_tokens").Int())
		assert.EqualValues(t, 50, gjson.Get(log.Other, "cache_write_tokens").Int())
		assert.Equal(t, int64(3), gjson.Get(log.Other, "reasoning_tokens").Int())
		assert.InDelta(t, 0.00040, gjson.Get(log.Other, "admin_info.purchase_attempts."+fmt.Sprint(info.RetryIndex)+".CostCNY").Float(), 1e-12)
		assert.Equal(t, int64(want), gjson.Get(log.Other, "admin_info.customer_ledger.SettledQuota").Int())
		logs, err := model.GetLogByTokenId(902)
		require.NoError(t, err)
		require.NotEmpty(t, logs)
		assert.NotContains(t, logs[0].Other, "purchase_attempts")
		assert.Equal(t, 100, usage.PromptTokens)
	}
}

func TestIndependentReplay(t *testing.T) {
	dir := os.Getenv("TEXT_SHADOW_REPLAY")
	if dir == "" {
		t.Skip("no local replay corpus")
	}
	file := "records.json"
	resultFile := "settled.json"
	count := 174
	if os.Getenv("TEXT_GEMINI_REPLAY") == "1" {
		file = "gemini.json"
		resultFile = "gemini-out.json"
		count = 54
	}
	if os.Getenv("TEXT_SWITCH_REPLAY") == "1" {
		file = "switch.json"
		resultFile = "switched.json"
		count = 32
	}
	extra := os.Getenv("TEXT_INPUT_COST_REPLAY") == "1"
	short := os.Getenv("TEXT_SHORT_USAGE_REPLAY") == "1"
	margin := os.Getenv("TEXT_MARGIN_REPLAY") == "1"
	require.False(t, margin && !short)
	require.False(t, short && !extra)
	if extra {
		file, resultFile, count = "short.json", "short-out.json", 85
	}
	addr := os.Getenv("TEST_BILLING_REDIS_ADDR")
	if addr == "" {
		addr = miniredis.RunT(t).Addr()
	}
	nodes := billingTestNodes(t, addr)
	raw, err := os.ReadFile(filepath.Join(dir, file))
	require.NoError(t, err)
	var rows []struct {
		ExpectedExcess, OriginalQuota                                  int
		CNYPerUnit, QuotaPerUnit                                       float64
		Model, Case, Body, Reply, Sale, Buy                            string
		Official                                                       string
		ExpectedQuota, ExpectedOfficial, ExpectedInput, ExpectedOutput int
		ExpectedExtra                                                  float64
		Capped                                                         bool
		Channel, ExpectedRead                                          int
		Repeat                                                         bool
		OK                                                             bool
		Usage                                                          dto.Usage
		ExpectedCost                                                   *float64
	}
	require.NoError(t, common.Unmarshal(raw, &rows))
	setupIndependentSettlement(t)
	ledgers := [2]string{t.TempDir(), t.TempDir()}
	prices := map[string]string{}
	policies := map[string]inputCostPolicy{}
	channels := map[int]bool{}
	const initial = 100000000
	seedUser(t, 901, initial)
	for _, x := range rows {
		prices[fmt.Sprintf("%d/%s", x.Channel, x.Model)] = x.Buy
		if extra {
			policy := inputCostPolicy{Official: x.Official, CNYPerUnit: x.CNYPerUnit}
			if short {
				policy.ShortInputLimit = 512
				policy.ShortExcessMargin80 = margin
			}
			policies[fmt.Sprintf("%d/%s", x.Channel, x.Model)] = policy
		}
		if !channels[x.Channel] {
			seedChannel(t, x.Channel)
			seedToken(t, x.Channel, 901, fmt.Sprintf("fixture%d", x.Channel), initial)
			channels[x.Channel] = true
		}
	}
	data, err := common.Marshal(prices)
	require.NoError(t, err)
	for _, ledger := range ledgers {
		require.NoError(t, os.Chmod(ledger, 0700))
		if extra {
			cfg, err := common.Marshal(policies)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(ledger, "extra-input.json"), cfg, 0600))
		}
		require.NoError(t, os.WriteFile(filepath.Join(ledger, "purchase.json"), data, 0600))
	}
	var results []shadowBundle
	billed := map[int]int{}
	balance := initial
	for i, x := range rows {
		chat := extra && gjson.Get(x.Body, "messages").IsArray()
		if !x.OK || (!chat && !gjson.Get(x.Body, "input").Exists()) {
			continue
		}
		node := 0
		if x.Repeat || x.Case == "prefix" {
			node = 1
		}

		t.Setenv("TEXT_BILLING_SHADOW_DIR", ledgers[node])
		t.Setenv("TEXT_BILLING_INDEPENDENT_MODELS", x.Model)
		token := x.Channel
		if file == "switch.json" {
			token = rows[0].Channel
		}
		id := fmt.Sprintf("replay-%d", i)
		c := newBillingTestContext(t)
		c.Set(common.RequestIdKey, id)
		path, format := "/v1/responses", types.RelayFormat(types.RelayFormatOpenAIResponses)
		if chat {
			path, format = "/v1/chat/completions", types.RelayFormatOpenAI
			t.Setenv("TEXT_BILLING_INDEPENDENT_CHAT_MODELS", x.Model)
		}
		c.Request = httptest.NewRequest("POST", path, strings.NewReader(x.Body))
		c.Request.Header.Set("Content-Type", "application/json")
		meter := startBillingTestFormat(c, nodes[node], format)
		require.NotNil(t, meter)
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{ChannelId: x.Channel}, OriginModelName: x.Model,
			RelayFormat: format, StartTime: time.Now(), IsStream: !extra || gjson.Get(x.Body, "stream").Bool(),
			UserId: 901, TokenId: token, TokenKey: fmt.Sprintf("fixture%d", token), RequestId: id, ForcePreConsume: true,
			TieredBillingSnapshot: &billingexpr.BillingSnapshot{
				BillingMode: "tiered_expr", ExprString: x.Sale, ExprHash: billingexpr.ExprHashString(x.Sale), QuotaPerUnit: 1e6, GroupRatio: 1,
			},
		}
		if chat {
			info.RelayMode = relayconstant.RelayModeChatCompletions
		}
		info.UserSetting.BillingPreference = "wallet_only"
		require.Nil(t, meter.EnableSettlement(info.RelayFormat, info))
		n, enabled := IndependentPromptTokens(c)
		require.True(t, enabled)
		hold := n
		if extra {
			info.TieredBillingSnapshot.QuotaPerUnit = x.QuotaPerUnit
			require.Equal(t, x.ExpectedInput, n, id)
			estimate, err := billingexpr.ComputeTieredQuota(info.TieredBillingSnapshot, billingexpr.TokenParams{P: float64(n), Len: float64(n)})
			require.NoError(t, err)
			hold = estimate.ActualQuotaAfterGroup
		}
		require.Nil(t, PreConsumeBilling(c, hold, info))
		require.Nil(t, meter.Begin(info, x.Channel))
		// The corpus stores matched text and tool arguments in a Chat envelope.
		// Rebuild a Responses terminal event, preserving the exact argument string.
		msg := gjson.Get(x.Reply, "choices.0.message")
		item := map[string]any{"type": "message", "content": []any{map[string]string{"type": "output_text", "text": msg.Get("content").Str}}}
		if fn := msg.Get("tool_calls.0.function"); fn.Exists() {
			item = map[string]any{"type": "function_call", "name": fn.Get("name").Str, "arguments": fn.Get("arguments").Str}
		}
		wire, err := common.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"output": []any{item}}})
		require.NoError(t, err)
		payload := "data: " + string(wire) + "\n\n"
		if chat {
			payload = x.Reply
		} else if !info.IsStream {
			payload = gjson.GetBytes(wire, "response").Raw
		}
		_, err = c.Writer.WriteString(payload)
		require.NoError(t, err)
		usage := &dto.Usage{}
		ApplyResponsesUsage(usage, &dto.Usage{InputTokens: x.Usage.PromptTokens, OutputTokens: x.Usage.CompletionTokens, InputTokensDetails: &x.Usage.PromptTokensDetails, OutputTokensDetails: &x.Usage.CompletionTokenDetails})
		if chat {
			usage = &x.Usage
		}
		PostTextConsumeQuota(c, info, usage, nil)
		meter.End(true)
		meter.Finish(c, info)
		common.CleanupBodyStorage(c)
		sale := meter.bundle.Customer
		require.Equal(t, "settled", sale.Status)
		require.NotNil(t, sale.SettledQuota)
		require.Equal(t, x.Repeat, sale.PriorSuccess, id)
		require.False(t, sale.CacheWriteFailed)
		require.Equal(t, x.ExpectedRead, sale.Read, id)
		require.NotNil(t, meter.bundle.Attempts[0].CostCNY)
		require.NotNil(t, x.ExpectedCost)
		require.InDelta(t, *x.ExpectedCost, *meter.bundle.Attempts[0].CostCNY, 1e-10)
		balance -= *sale.SettledQuota
		require.Equal(t, balance, getUserQuota(t, 901))
		if file == "switch.json" {
			require.Equal(t, balance, getTokenRemainQuota(t, token))
		} else {
			require.Equal(t, int64(initial-getTokenRemainQuota(t, x.Channel)), getChannelUsedQuota(t, x.Channel))
		}
		var log model.Log
		require.NoError(t, model.LOG_DB.Where("request_id = ?", id).First(&log).Error)
		require.Equal(t, *sale.SettledQuota, log.Quota)
		if extra {
			billed[x.Channel] += log.Quota
			require.Equal(t, initial-billed[x.Channel], getTokenRemainQuota(t, x.Channel), id)
			require.Equal(t, int64(billed[x.Channel]), getChannelUsedQuota(t, x.Channel), id)
		}
		require.Nil(t, sale.ManagedMargin, id)
		if sale.UpstreamBilled != nil {
			require.NotNil(t, sale.UpstreamQuote, id)
			require.Equal(t, *sale.UpstreamQuote, log.Quota, id)
			require.Equal(t, x.Usage.PromptTokens, log.PromptTokens, id)
			require.Equal(t, x.Usage.CompletionTokens, log.CompletionTokens, id)
			require.Equal(t, x.Usage.PromptTokensDetails.CachedTokens, sale.UpstreamBilled.Read, id)
			require.Equal(t, usageBillingPathUpstream, gjson.Get(log.Other, "admin_info.usage_billing_path").Str)
			results = append(results, meter.bundle)
			continue
		}
		require.Equal(t, sale.Visible+sale.Reasoning, log.CompletionTokens)
		require.Equal(t, n, log.PromptTokens)
		results = append(results, meter.bundle)
	}
	require.Len(t, results, count)
	data, err = common.Marshal(results)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, resultFile), data, 0600))
}

func TestIndependentUsageBoundaries(t *testing.T) {
	const stream = `data: {"type":"response.output_text.delta","delta":"hello"}
data: {"type":"response.done","response":{"output":[{"type":"message","content":[{"type":"output_text","text":"hello"}]},{"type":"function_call","name":"test","arguments":"{}"}]}}
`
	n, ok := shadowOutput("gpt-4o", []byte(stream))
	require.True(t, ok)
	require.Equal(t, 3, n)
	for _, tc := range []struct {
		name   string
		usage  *shadowUsage
		want   int
		review string
	}{
		{"missing", nil, 1, "usage_unverified"},
		{"conflict", &shadowUsage{Input: 300, Output: 4, Reasoning: 9}, 1, "usage_unverified"},
		{"estimated", &shadowUsage{Input: 300, Output: 10, Reasoning: 8, Estimated: true}, 1, "usage_unverified"},
		{"limit", &shadowUsage{Input: 300, Output: 10, Reasoning: 8}, 5, "output_limit"},
		{"unexplained", &shadowUsage{Input: 300, Output: 5, Reasoning: 1}, 2, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &TextShadow{bundle: shadowBundle{Model: "gpt-4o", Attempts: []shadowPurchase{{Usage: tc.usage, CostCNY: common.GetPointer(0.01)}}, Customer: shadowSale{Input: 2, OutputLimit: 5}}}
			m.buf.WriteString(`data: {"type":"response.output_text.delta","delta":"hello"}`)
			got := m.customerUsage(false)
			assert.Equal(t, 2, got.PromptTokens)
			assert.Equal(t, tc.want, got.CompletionTokens)
			assert.Equal(t, tc.review, m.bundle.Customer.Review)
		})
	}
	info := &relaycommon.RelayInfo{OriginModelName: "gpt-4o", RequestId: "test", ChannelMeta: &relaycommon.ChannelMeta{}}
	t.Setenv("TEXT_BILLING_INDEPENDENT_MODELS", "gpt-4o")
	var missing *TextShadow
	require.NotNil(t, missing.EnableSettlement(types.RelayFormatOpenAIResponses, info))
	require.Nil(t, missing.EnableSettlement(types.RelayFormatOpenAI, info))
	info.SetEstimatePromptTokens(20)
	acc := NewResponsesUsageAccumulator(info)
	acc.Observe(&dto.ResponsesStreamResponse{Type: "response.output_text.delta", Delta: "hello"}, nil)
	u := acc.Finish()
	require.True(t, info.ResponsesUsageEstimated)
	m := &TextShadow{bundle: shadowBundle{Model: "gpt-4o", Attempts: []shadowPurchase{{Channel: 37}}}, prices: map[string]string{"37/gpt-4o": `tier("test",p+c)`}}
	m.observe(info, u, false, false, 0)
	assert.Nil(t, m.bundle.Attempts[0].CostCNY)
}

func TestBillingRepeatIsolation(t *testing.T) {
	server := miniredis.RunT(t)
	nodes := billingTestNodes(t, server.Addr())
	info := &relaycommon.RelayInfo{UserId: 11, TokenId: 22}
	// Use a fresh meter on each node. Only a completed, settled request may
	// publish evidence. Neither the original read nor a retry grants a discount.
	fresh := func(client *redis.Client) *TextShadow {
		return &TextShadow{active: true, cache: client, dir: t.TempDir(), fingerprint: [32]byte{9}, bundle: shadowBundle{
			RequestID: "test-repeat", Attempts: []shadowPurchase{{Channel: 37}}, Customer: shadowSale{Status: "settled"},
		}}
	}
	c := newBillingTestContext(t)
	failed := fresh(nodes[0])
	require.Nil(t, failed.lookupRepeat(info))
	failed.End(false)
	failed.Finish(c, info)
	assert.Empty(t, server.Keys())
	partial := fresh(nodes[0])
	require.Nil(t, partial.lookupRepeat(info))
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.MarkIncomplete("limit")
	partial.Finish(c, info)
	assert.Empty(t, server.Keys())
	info.StreamStatus = nil
	first := fresh(nodes[0])
	require.Nil(t, first.lookupRepeat(info))
	assert.False(t, first.repeat)
	first.Finish(c, info)
	require.Len(t, server.Keys(), 1)
	assert.Equal(t, 5*time.Minute, server.TTL(first.cacheKey))
	for _, tc := range []struct {
		user, token  int
		active, want bool
	}{
		{11, 22, true, true}, {12, 22, true, false}, {11, 23, true, false}, {11, 22, false, false},
	} {
		next := fresh(nodes[1])
		next.active = tc.active
		require.Nil(t, next.lookupRepeat(&relaycommon.RelayInfo{UserId: tc.user, TokenId: tc.token}))
		assert.Equal(t, tc.want, next.repeat)
	}
	pg := &relaycommon.RelayInfo{UserId: 11, IsPlayground: true}
	playground := fresh(nodes[0])
	require.Nil(t, playground.lookupRepeat(pg))
	assert.False(t, playground.repeat)
	playground.Finish(c, pg)
	for _, tc := range []struct {
		user   int
		repeat bool
	}{{11, true}, {12, false}} {
		next := fresh(nodes[1])
		require.Nil(t, next.lookupRepeat(&relaycommon.RelayInfo{UserId: tc.user, IsPlayground: true}))
		assert.Equal(t, tc.repeat, next.repeat)
	}
	require.NotNil(t, fresh(nodes[1]).lookupRepeat(&relaycommon.RelayInfo{UserId: 11}))
	require.NotNil(t, fresh(nodes[1]).lookupRepeat(&relaycommon.RelayInfo{IsPlayground: true}))
	changed := fresh(nodes[1])
	changed.fingerprint[0]++
	require.Nil(t, changed.lookupRepeat(info))
	assert.False(t, changed.repeat)
	server.FastForward(5 * time.Minute)
	expired := fresh(nodes[1])
	require.Nil(t, expired.lookupRepeat(info))
	assert.False(t, expired.repeat)
	require.NoError(t, nodes[1].Close())
	require.NotNil(t, fresh(nodes[1]).lookupRepeat(info))
	expired.Finish(c, info)
	assert.True(t, expired.bundle.Customer.CacheWriteFailed)
}

func TestBillingPrefixOwnership(t *testing.T) {
	server := miniredis.RunT(t)
	nodes := billingTestNodes(t, server.Addr())
	info := &relaycommon.RelayInfo{UserId: 11, TokenId: 22}
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	t.Setenv("TEXT_BILLING_SHADOW_DIR", dir)
	c := newBillingTestContext(t)
	start := func(node int, body string, identity *relaycommon.RelayInfo) *TextShadow {
		c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		s := startBillingTestNode(c, nodes[node])
		require.NotNil(t, s)
		common.CleanupBodyStorage(c)
		c.Writer = s.ResponseWriter
		s.active = true
		require.Nil(t, s.lookupRepeat(identity))
		return s
	}
	const shared = "0123456789abcdef0123456789abcdef"
	const body = `{"model":"gpt-4o","instructions":"private","input":[{"role":"user","content":[{"type":"input_text","text":"` + shared + `first"}]}]}`
	changed := strings.Replace(body, "first", "second", 1)
	seed := start(0, body, info)
	seed.bundle.RequestID = "seed"
	seed.bundle.Attempts = []shadowPurchase{{Channel: 26}}
	seed.bundle.Customer.Status = "settled"
	seed.Finish(c, info)
	for _, key := range server.Keys() {
		assert.NotContains(t, key, shared)
		assert.Equal(t, 5*time.Minute, server.TTL(key))
	}
	sale := start(1, changed, info).bundle.Customer
	sale.measure(&shadowUsage{Input: 200, Read: 200}, false)
	assert.False(t, sale.PriorSuccess)
	assert.True(t, sale.UnverifiedRead)
	assert.Equal(t, tokenkit.Count("gpt-4o", shared), sale.Read)
	sale.measure(&shadowUsage{Input: 200, Read: 0}, false)
	assert.Zero(t, sale.Read)
	appended := strings.TrimSuffix(body, "]}") + `,{"role":"user","content":"next"}]}`
	assert.Equal(t, tokenkit.Count("gpt-4o", shared+"first"), start(1, appended, info).bundle.Customer.VerifiedPrefix)
	for _, pair := range [][2]string{{"user", "assistant"}, {"private", "different"}, {"gpt-4o", "gpt-4o-mini"}, {shared, "changed"}} {
		assert.Zero(t, start(1, strings.Replace(changed, pair[0], pair[1], 1), info).bundle.Customer.VerifiedPrefix)
	}
	for _, id := range []*relaycommon.RelayInfo{{UserId: 12, TokenId: 22}, {UserId: 11, TokenId: 23}} {
		assert.Zero(t, start(1, changed, id).bundle.Customer.VerifiedPrefix)
	}
	server.FastForward(5 * time.Minute)
	assert.Zero(t, start(1, changed, info).bundle.Customer.VerifiedPrefix)
}

func TestBillingPrefixRatio(t *testing.T) {
	sale := shadowSale{Input: 101}
	sale.measure(&shadowUsage{Claude: true, Input: 30, Read: 50, Write: 20}, true)
	assert.Equal(t, 51, sale.Read)
	assert.False(t, sale.UnverifiedRead)
	sale.measure(&shadowUsage{Output: 1}, true)
	assert.Zero(t, sale.Read)
}

func TestShortUpstreamBilling(t *testing.T) {
	const expr = `tier("sale",p*2+cr+cc*3+cc12h*4+c*5)`
	const key = "18/gpt-test"
	for _, tc := range []struct {
		name  string
		input int
		want  bool
	}{
		{"boundary", 512, true},
		{"long", 513, false},
		{"opt out", 20, false},
		{"failed retry", 20, false},
		{"incomplete", 20, false},
		{"estimated", 20, false},
		{"missing cost", 20, false},
		{"over limit", 20, false},
		{"invalid read", 20, false},
		{"no read price", 20, false},
		{"unknown channel", 20, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := &shadowUsage{Input: 2000, Output: 10, Reasoning: 3, Read: 1000, Write: 50, Write12h: 10}
			p := shadowPurchase{Channel: 18, Usage: u}
			p.price(expr)
			require.NotNil(t, p.CostCNY)
			info := &relaycommon.RelayInfo{}
			limit, price := 512, expr
			switch tc.name {
			case "opt out":
				limit = 0
			case "failed retry":
				p.Failed = true
			case "incomplete":
				info.StreamStatus = relaycommon.NewStreamStatus()
				info.StreamStatus.MarkIncomplete("length")
			case "estimated":
				u.Estimated = true
			case "missing cost":
				p.CostCNY = nil
			case "over limit":
				u.Output = 11
			case "invalid read":
				u.Read = 2001
			case "no read price":
				price = `tier("sale",p+c+cc+cc12h)`
			case "unknown channel":
				p.Channel = 10
			}
			m := &TextShadow{
				snap:     &billingexpr.BillingSnapshot{ExprString: price, ExprHash: billingexpr.ExprHashString(price), QuotaPerUnit: 1e6, GroupRatio: 0.5},
				policies: map[string]inputCostPolicy{key: {ShortInputLimit: limit, Official: expr, CNYPerUnit: 1}},
				prices:   map[string]string{key: expr},
				bundle: shadowBundle{Model: "gpt-test", Attempts: []shadowPurchase{{Channel: 10, Failed: true}, p},
					Customer: shadowSale{Input: tc.input, OutputLimit: 10, Visible: 1}},
			}
			sale := &m.bundle.Customer
			sale.measure(u, false)
			m.selectShortUsage(info)
			got := sale.billableUsage()
			assert.Equal(t, tc.input, sale.Input)
			if !tc.want {
				assert.Nil(t, sale.UpstreamBilled)
				assert.Equal(t, tc.input, got.PromptTokens)
				return
			}
			require.NotNil(t, sale.UpstreamBilled)
			assert.Equal(t, 2000, got.PromptTokens)
			assert.Equal(t, 10, got.CompletionTokens)
			assert.Equal(t, u.Reasoning, got.CompletionTokenDetails.ReasoningTokens)
			assert.Equal(t, 1000, got.PromptTokensDetails.CachedTokens)
			result := sale.quote(m.snap, billingexpr.RequestInput{})
			require.NotNil(t, result)

			assert.Equal(t, (950*2+1000+40*3+10*4+10*5)/2, *sale.NewQuota)
		})
	}
}

func TestUpstreamTariffBoundaries(t *testing.T) {
	const expr = `tier("sale",p*2+cr+cc*3+cc12h*4+c*5)`
	snap := &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), QuotaPerUnit: 1e6, GroupRatio: 1}
	for _, tc := range []struct {
		name     string
		fallback bool
	}{
		{"complete", false}, {"unknown purchase", false}, {"estimated", true}, {"failed", false}, {"partial stream", false}, {"no output", false}, {"invalid cache", true}, {"over limit", false}, {"missing local output", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := &shadowUsage{Input: 2000, Output: 10, Reasoning: 3, Read: 1000, Write: 50, Write12h: 10}
			m := &TextShadow{snap: snap, bundle: shadowBundle{Model: "gpt-4o", Customer: shadowSale{Input: 20, OutputLimit: 10}, Attempts: []shadowPurchase{{Usage: u, CostCNY: common.GetPointer(.01)}}}}
			info := &relaycommon.RelayInfo{TieredBillingSnapshot: snap}
			if tc.name != "missing local output" {
				m.buf.WriteString(`data: {"type":"response.output_text.delta","delta":"hello"}`)
			}
			switch tc.name {
			case "unknown purchase":
				m.bundle.Attempts[0].CostCNY = nil
			case "estimated":
				u.Estimated = true
			case "failed":
				m.bundle.Attempts[0].Failed = true
			case "partial stream":
				info.StreamStatus = relaycommon.NewStreamStatus()
				info.StreamStatus.MarkIncomplete("length")
			case "no output":
				u.Output = 0
				u.Reasoning = 0
			case "invalid cache":
				u.Read = 2001
			case "over limit":
				u.Output = 22
			}
			local := m.customerUsage(info.IsStream && !textBillingCompleted(info))
			got := m.upstreamInvoice(info, local)
			if tc.fallback {
				assert.Same(t, local, got)
				assert.Nil(t, m.bundle.Customer.UpstreamBilled)
				assert.NotEmpty(t, m.bundle.Customer.Review)
				return
			}
			assert.Equal(t, 2000, got.PromptTokens)
			wantOutput := u.Output
			if tc.name == "over limit" {
				wantOutput = 22
				assert.Equal(t, "output_limit_actual", m.bundle.Customer.Review)
			}
			assert.Equal(t, wantOutput, got.CompletionTokens)
			assert.Equal(t, u.Reasoning, got.CompletionTokenDetails.ReasoningTokens)
			ok, q, _ := TryTieredSettle(info, BuildTieredTokenParams(got, false, billingexpr.UsedVarsByHash(expr, snap.ExprHash)))
			require.True(t, ok)
			assert.Equal(t, 950*2+1000+40*3+10*4+wantOutput*5, q)
		})
	}
}

func TestNativeLedger(t *testing.T) {
	type sample struct {
		Model, Channel, Buy, Sale string
		I, O, R, W, H, Want       int
		Ratio, ExpectedCost       float64
	}
	rows := []sample{
		{Model: "claude-test", I: 100, O: 10, R: 200, W: 50, Ratio: .7, Sale: `tier("base",p*4+c*20+cr*0.2+cc*5)`, Buy: `tier("base",p*2+c*10+cr*0.1+cc*2.5)`, Want: 312, ExpectedCost: .000445},
		{Model: "gemini-test", I: 100, O: 15, R: 50, H: 5, Ratio: .6, Sale: `tier("base",p*4+c*20+cr*0.2)`, Buy: `tier("base",p*2+c*10+cr*0.1)`, Want: 183, ExpectedCost: .000305},
	}
	if file := os.Getenv("TEXT_NATIVE_REPLAY"); file != "" {
		raw, err := os.ReadFile(file)
		require.NoError(t, err)
		require.NoError(t, common.Unmarshal(raw, &rows))
		require.Len(t, rows, 84)
	}
	setupIndependentSettlement(t)
	const start = 100000000
	seedUser(t, 901, start)
	seedToken(t, 902, 901, "fixture", start)
	seedChannel(t, 37)
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	t.Setenv("TEXT_BILLING_SHADOW_DIR", dir)
	balance := start
	for i, x := range rows {
		id := fmt.Sprintf("native-%d", i)
		t.Setenv("TEXT_BILLING_NATIVE_MODELS", x.Model)
		data, err := common.Marshal(map[string]string{"37/" + x.Model: x.Buy})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "purchase.json"), data, 0600))
		c := newBillingTestContext(t)
		c.Set(common.RequestIdKey, id)
		format := types.RelayFormat(types.RelayFormatGemini)
		path := "/v1beta/models/" + x.Model + ":generateContent"
		usage := &dto.Usage{BillingUsage: dto.NewGeminiChatBillingUsage(&dto.GeminiUsageMetadata{PromptTokenCount: x.I, CandidatesTokenCount: x.O, ThoughtsTokenCount: x.H, CachedContentTokenCount: x.R, TotalTokenCount: x.I + x.O + x.H})}
		if strings.HasPrefix(x.Model, "claude") {
			format = types.RelayFormatClaude
			path = "/v1/messages"
			usage.BillingUsage = dto.NewClaudeMessagesBillingUsage(&dto.ClaudeUsage{InputTokens: x.I, OutputTokens: x.O, CacheReadInputTokens: x.R, CacheCreationInputTokens: x.W})
		}
		c.Request = httptest.NewRequest("POST", path, strings.NewReader("{}"))
		meter := StartTextShadow(c, format)
		require.NotNil(t, meter)
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 37}, OriginModelName: x.Model, RelayFormat: format, StartTime: time.Now(),
			UserId: 901, TokenId: 902, TokenKey: "fixture", RequestId: id, ForcePreConsume: true,
			TieredBillingSnapshot: &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: x.Sale, ExprHash: billingexpr.ExprHashString(x.Sale), QuotaPerUnit: 500000, GroupRatio: x.Ratio},
		}
		info.UserSetting.BillingPreference = "wallet_only"
		require.Nil(t, meter.EnableSettlement(format, info))
		_, override := IndependentPromptTokens(c)
		require.False(t, override)
		require.Nil(t, PreConsumeBilling(c, 100, info))
		require.Nil(t, meter.Begin(info, 37))
		PostTextConsumeQuota(c, info, usage, nil)
		PostTextConsumeQuota(c, info, usage, nil)
		meter.End(true)
		meter.Finish(c, info)
		require.Empty(t, meter.bundle.Customer.Review, id)
		require.NotNil(t, meter.bundle.Customer.SettledQuota)
		require.Equal(t, x.Want, *meter.bundle.Customer.SettledQuota, id)
		require.NotNil(t, meter.bundle.Attempts[0].CostCNY)
		require.InDelta(t, x.ExpectedCost, *meter.bundle.Attempts[0].CostCNY, 1e-10, id)
		balance -= x.Want
		require.Equal(t, balance, getUserQuota(t, 901))
		require.Equal(t, balance, getTokenRemainQuota(t, 902))
		var log model.Log
		require.NoError(t, model.LOG_DB.Where("request_id = ?", id).First(&log).Error)
		assert.Equal(t, x.Want, log.Quota)
		assert.Equal(t, "native_upstream", gjson.Get(log.Other, "admin_info.usage_billing_path").Str)
	}
}

func TestPlaygroundWalletError(t *testing.T) {
	setupIndependentSettlement(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}))
	seedUser(t, 901, 0)
	for _, tc := range []struct {
		pg         bool
		pref, code string
	}{
		{true, "wallet_only", "insufficient_wallet_balance"},
		{true, "subscription_first", "insufficient_wallet_balance"},
		{true, "wallet_first", "insufficient_wallet_balance"},
		{true, "subscription_only", "insufficient_user_quota"},
		{false, "wallet_only", "insufficient_user_quota"},
	} {
		c := newBillingTestContext(t)
		info := &relaycommon.RelayInfo{UserId: 901, IsPlayground: tc.pg, RequestId: tc.pref}
		info.UserSetting.BillingPreference = tc.pref
		apiErr := PreConsumeBilling(c, 1, info)
		require.NotNil(t, apiErr)
		assert.Equal(t, 403, apiErr.StatusCode)
		assert.Equal(t, tc.code, fmt.Sprint(apiErr.ToOpenAIError().Code))
	}
}

func TestNativePlaygroundSettlement(t *testing.T) {
	old := textCatalog
	t.Cleanup(func() { textCatalog = old })
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	t.Setenv("TEXT_BILLING_SHADOW_DIR", dir)
	t.Setenv("TEXT_BILLING_NATIVE_MODELS", "claude-haiku-5-5,gemini-4-hydrogen")
	const expr = `tier("base",p*4+c*20+cr*0.2+cc*5)`
	prices, err := common.Marshal(map[string]string{"50/claude-haiku-5-5": expr, "15/gemini-4-hydrogen": expr})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "purchase.json"), prices, 0600))
	path := filepath.Join(dir, "routes.json")
	const plan = `{"line":{"Models":{
 "claude-haiku-5-5":[{"Channel":19,"Path":"/v1/messages"},{"Channel":50,"Path":"/v1/chat/completions","ChatAdapter":"claude"}],
 "gemini-4-hydrogen":[{"Channel":15,"Path":"/v1/chat/completions","ChatAdapter":"gemini","NoTools":true}]
 }}}`
	require.NoError(t, os.WriteFile(path, []byte(plan), 0600))
	require.NoError(t, LoadTextCatalog(path))
	setupIndependentSettlement(t)
	seedUser(t, 901, 10000)
	balance := 10000
	for _, tc := range []struct {
		name  string
		id    int
		usage *dto.BillingUsage
		quota int
	}{
		{"claude-haiku-5-5", 50, dto.NewClaudeMessagesBillingUsage(&dto.ClaudeUsage{InputTokens: 100, OutputTokens: 10, CacheReadInputTokens: 200, CacheCreationInputTokens: 50}), 445},
		{"gemini-4-hydrogen", 15, dto.NewGeminiChatBillingUsage(&dto.GeminiUsageMetadata{PromptTokenCount: 95, ToolUsePromptTokenCount: 5, CandidatesTokenCount: 15, ThoughtsTokenCount: 5, CachedContentTokenCount: 50, TotalTokenCount: 120}), 305},
	} {
		seedChannel(t, tc.id)
		c := newBillingTestContext(t)
		c.Set(common.RequestIdKey, tc.name)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "line")
		common.SetContextKey(c, constant.ContextKeyOriginalModel, tc.name)
		body := fmt.Sprintf(`{"model":"%s","messages":[{"role":"user","content":"你好"}],"max_tokens":8}`, tc.name)
		c.Request = httptest.NewRequest("POST", "/pg/chat/completions", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		require.True(t, playgroundModelListed("line", tc.name))
		require.Equal(t, []int{tc.id}, textRouteIDs(c, "line", tc.name))
		meter := StartTextShadow(c, types.RelayFormatOpenAI)
		require.NotNil(t, meter)
		req := &dto.GeneralOpenAIRequest{}
		require.NoError(t, common.UnmarshalJsonStr(body, req))
		info, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, req, nil)
		require.NoError(t, err)
		require.True(t, info.IsPlayground)
		info.ChannelMeta = &relaycommon.ChannelMeta{ChannelId: tc.id}
		info.SetEstimatePromptTokens(80)
		info.UserId = 901
		info.ForcePreConsume = true
		info.UserSetting.BillingPreference = "wallet_only"
		info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), QuotaPerUnit: 500000, GroupRatio: 1}
		require.Nil(t, meter.EnableSettlement(types.RelayFormatOpenAI, info))
		require.Equal(t, int64(8), meter.bundle.Customer.OutputLimit)
		require.Nil(t, PreConsumeBilling(c, 100, info))
		require.NotNil(t, meter.CheckRouteBilling(info, 19))
		require.Nil(t, meter.CheckRouteBilling(info, tc.id))
		require.Nil(t, meter.Begin(info, tc.id))
		PostTextConsumeQuota(c, info, &dto.Usage{BillingUsage: tc.usage}, nil)
		meter.End(true)
		meter.Finish(c, info)
		common.CleanupBodyStorage(c)
		balance -= tc.quota
		require.Equal(t, balance, getUserQuota(t, 901))
		var log model.Log
		require.NoError(t, model.LOG_DB.Where("request_id = ?", info.RequestId).First(&log).Error)
		assert.Equal(t, tc.quota, log.Quota)
		assert.Equal(t, "output_limit_actual", gjson.Get(log.Other, "admin_info.customer_ledger.Review").Str)
		if tc.id == 15 {
			assert.Equal(t, 20, log.CompletionTokens)
			assert.Empty(t, meter.billingAlert(true).message)
			comparison := gjson.Get(log.Other, "admin_info.customer_ledger.NativeInput")
			assert.EqualValues(t, 80, comparison.Get("Estimate").Int())
			assert.EqualValues(t, 100, comparison.Get("Reported").Int())
			assert.Equal(t, 25.0, comparison.Get("DeviationPercent").Float())
			assert.EqualValues(t, 5, comparison.Get("ToolUseTokens").Int())
		}
		assert.Equal(t, "native_upstream", gjson.Get(log.Other, "admin_info.usage_billing_path").Str)
	}
	mixed := strings.Replace(plan, `"Path":"/v1/messages"`, `"Path":"/v1/chat/completions"`, 1)
	require.NoError(t, os.WriteFile(path, []byte(mixed), 0600))
	require.Error(t, LoadTextCatalog(path))
}

func TestGeminiChatToolRoutes(t *testing.T) {
	old := textCatalog
	t.Cleanup(func() { textCatalog = old })
	path := filepath.Join(t.TempDir(), "routes.json")
	const plan = `{"line":{"Models":{"gemini-4-neon":[
		{"Channel":5,"Path":"gemini","TextOnly":true},
		{"Channel":48,"Path":"gemini","TextOnly":true},
		{"Channel":5,"Path":"/v1/chat/completions","ChatAdapter":"gemini","TextOnly":true,"ToolsOnly":true},
		{"Channel":48,"Path":"/v1/chat/completions","ChatAdapter":"gemini","TextOnly":true}
	]}}}`
	require.NoError(t, os.WriteFile(path, []byte(plan), 0600))
	require.NoError(t, LoadTextCatalog(path))
	require.Equal(t, types.RelayFormat(types.RelayFormatGemini), NativeChatFormat("line", "gemini-4-neon"))
	assert.Empty(t, NativeChatFormat("other", "gemini-4-neon"))
	for _, tc := range []struct {
		body string
		want []int
	}{
		{`{"messages":[{"role":"user","content":"title"}]}`, []int{48}},
		{`{"messages":[{"role":"user","content":"title"}],"tools":[]}`, []int{48}},
		{`{"messages":[{"role":"user","content":"read"}],"tools":[{"type":"function","function":{"name":"Read"}}]}`, []int{5, 48}},
		{`{"messages":[{"role":"assistant","tool_calls":[{"id":"x","type":"function","function":{"name":"Read","arguments":"{}"}}]},{"role":"tool","tool_call_id":"x","content":"ok"}],"tools":[{"type":"function","function":{"name":"Read"}}]}`, []int{5, 48}},
		{`{"messages":[{"role":"user","content":[{"type":"image_url"}]}],"tools":[{"type":"function","function":{"name":"Read"}}]}`, nil},
	} {
		c := newBillingTestContext(t)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(tc.body))
		assert.Equal(t, tc.want, textRouteIDs(c, "line", "gemini-4-neon"))
		common.CleanupBodyStorage(c)
	}
	bad := strings.Replace(plan, `"ToolsOnly":true`, `"ToolsOnly":true,"NoTools":true`, 1)
	require.NoError(t, os.WriteFile(path, []byte(bad), 0600))
	require.Error(t, LoadTextCatalog(path))
}

func TestTextRouteCatalog(t *testing.T) {
	setupIndependentSettlement(t)
	prev, cache := textCatalog, common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { textCatalog = prev; common.MemoryCacheEnabled = cache })
	if !common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		require.NoError(t, model.DB.AutoMigrate(&model.Ability{}))
		t.Cleanup(func() { model.DB.Where("model = ?", "claude-fixture").Delete(&model.Ability{}) })
	}
	for _, id := range []int{19, 37, 99} {
		require.NoError(t, model.DB.Create(&model.Channel{Id: id, Name: "fixture", Group: "test", Models: "claude-fixture", Status: common.ChannelStatusEnabled}).Error)
		require.NoError(t, model.DB.Create(&model.Ability{Group: "test", Model: "claude-fixture", ChannelId: id, Enabled: true}).Error)
	}
	model.InitChannelCache()
	path := filepath.Join(t.TempDir(), "plan.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"test":{"Default":"claude-fixture","Models":{"claude-fixture":[{"Path":"/v1/messages","Channel":19,"MultiTurn":true,"NeedsThinking":true},{"Path":"/v1/messages","Channel":37},{"Path":"/v1/messages","Channel":19,"NeedsThinking":true}]}}}`), 0600))
	require.NoError(t, LoadTextCatalog(path))
	assert.True(t, TextModelListed("test", "claude-fixture"))
	assert.False(t, playgroundModelListed("test", "claude-fixture"))
	require.Equal(t, "claude-fixture", TextDefaultModel("test", "retired"))
	assert.False(t, TextModelListed("test", "retired"))
	assert.True(t, TextModelListed("private", "retired"))
	textCatalog["default"] = textCatalog["test"]
	assert.True(t, TextModelListed("default", "codex-auto-review"))
	assert.False(t, TextModelListed("default", "retired"))
	assert.False(t, TextModelListed("test", "codex-auto-review"))
	var disabled *TextShadow
	require.Nil(t, disabled.CheckRouteBilling(&relaycommon.RelayInfo{UsingGroup: "default", OriginModelName: "codex-auto-review"}, 43))

	// A text-only standby may handle both APIs, but must not receive tool calls.
	for _, path := range []string{"/v1/responses", "/v1/chat/completions"} {
		models := textCatalog["test"].Models
		models["claude-fixture"] = append(models["claude-fixture"],
			textRoute{Channel: 19, Path: path, TextOnly: true},
			textRoute{Channel: 99, Path: path, TextOnly: true, NoTools: true},
			textRoute{Channel: 37, Path: path, TextOnly: true})
	}
	for _, tc := range []struct {
		path, body string
		ids        []int
	}{
		{"/v1/messages", `{"messages":[{"role":"user","content":"hello"}]}`, []int{37, 19}},
		{"/v1/messages", `{"messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"hi"},{"role":"user","content":"next"}]}`, []int{19, 37}},
		{"/v1/messages", `{"messages":[{"role":"assistant","content":"hi"}],"thinking":{"type":"disabled"}}`, []int{37}},
		{"/v1/responses", `{"input":"hello","stream":true}`, []int{19, 99, 37}},
		{"/v1/responses", `{"input":"hello","tools":[{"type":"function","name":"lookup"}]}`, []int{19, 37}},
		{"/v1/chat/completions", `{"messages":[{"role":"user","content":"hello"}]}`, []int{19, 99, 37}},
		{"/v1/chat/completions", `{"messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{"name":"lookup"}}]}`, []int{19, 37}},
	} {
		c := newBillingTestContext(t)
		c.Request = httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		p := &RetryParam{Ctx: c, TokenGroup: "test", ModelName: "claude-fixture"}
		for _, id := range tc.ids {
			ch, _, err := CacheGetRandomSatisfiedChannel(p)
			require.NoError(t, err)
			require.NotNil(t, ch)
			require.Equal(t, id, ch.Id)
			AppendUsedChannel(c, ch.Id)
			p.IncreaseRetry()
		}
		ch, _, err := CacheGetRandomSatisfiedChannel(p)
		require.NoError(t, err)
		assert.Nil(t, ch)
		body, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		assert.Equal(t, tc.body, string(body))
		common.CleanupBodyStorage(c)
	}
}

type textAlertTransport struct {
	t            *testing.T
	chat, thread string
}

func (m textAlertTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	assert.Equal(m.t, "api.telegram.org", r.URL.Host)
	assert.Equal(m.t, "https", r.URL.Scheme)
	assert.Equal(m.t, "[critical] model · channels 1 → 2", r.FormValue("text"))
	assert.Equal(m.t, m.chat, r.FormValue("chat_id"))
	assert.Equal(m.t, m.thread, r.FormValue("message_thread_id"))
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{"chat":{"id":-456},"message_thread_id":3}}`))}, nil
}
func TestTextAlertDelivery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alert.topic")
	const msg = "[critical] model · channels 1 → 2"
	client := &http.Client{Transport: textAlertTransport{t, "123", ""}}
	topic, err := readAlertTopic(path)
	require.NoError(t, err)
	require.True(t, sendTextAlert(t.Context(), client, "fixture", "123", topic, msg))
	require.NoError(t, os.WriteFile(path, []byte(`{"chat_id":-456,"message_thread_id":3}`), 0600))
	topic, err = readAlertTopic(path)
	require.NoError(t, err)
	client.Transport = textAlertTransport{t, "-456", "3"}
	require.True(t, sendTextAlert(t.Context(), client, "fixture", "123", topic, msg))
	topic.ThreadID = 2
	client.Transport = textAlertTransport{t, "-456", "2"}
	assert.False(t, sendTextAlert(t.Context(), client, "fixture", "123", topic, msg))
	require.NoError(t, os.WriteFile(path, []byte(`{"chat_id":-456}`), 0600))
	_, err = readAlertTopic(path)
	require.Error(t, err)
}

func TestNativeUsageLimits(t *testing.T) {
	u := &shadowUsage{Input: 800, Read: 600, Output: 125, Reasoning: 100}
	m := &TextShadow{native: types.RelayFormatGemini, bundle: shadowBundle{Attempts: []shadowPurchase{{Usage: u, CostCNY: common.GetPointer(.01)}}, Customer: shadowSale{OutputLimit: 90}}}
	raw := &dto.Usage{UsageSemantic: "gemini", PromptTokens: 800, CompletionTokens: 125, TotalTokens: 925}
	raw.PromptTokensDetails.CachedTokens = 600
	billed := m.nativeUsage(raw)
	assert.Equal(t, 125, billed.CompletionTokens)
	assert.Equal(t, 925, billed.TotalTokens)
	assert.Equal(t, 125, m.bundle.Customer.UpstreamBilled.Output)
	assert.Equal(t, 100, m.bundle.Customer.UpstreamBilled.Reasoning)
	assert.Equal(t, "output_limit_actual", m.bundle.Customer.Review)
	m.bundle.Customer = shadowSale{}
	u.Estimated = true
	assert.Equal(t, 925, m.nativeUsage(raw).TotalTokens)
	assert.Nil(t, m.bundle.Customer.UpstreamBilled)
	assert.Equal(t, "usage_estimated", m.bundle.Customer.Review)
	u.Estimated = false
	u.Read = 801
	assert.Zero(t, m.nativeUsage(raw).TotalTokens)
	assert.Equal(t, "native_usage_unverified", m.bundle.Customer.Review)
}

func TestResponsesAdditionalToolsRouting(t *testing.T) {
	const name = "gpt-6.2-sol"
	const path = "/v1/responses"
	const body = `{"model":"gpt-6.2-sol","stream":true,"input":[{"type":"additional_tools","tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}]},{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}]}`
	db := setupChannelSelectAutoGroupsTest(t)
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("4"))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"GPT","claude":"Claude","gemini":"Gemini","other":"Other"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"claude":1,"gemini":1,"other":1}`))
	createChannelSelectAutoGroupsChannel(t, db, 10, "default", name)
	createChannelSelectAutoGroupsChannel(t, db, 37, "default", name)
	createChannelSelectAutoGroupsChannel(t, db, 50, "claude", "claude-sonnet-5-5")
	createChannelSelectAutoGroupsChannel(t, db, 15, "gemini", "gemini-4-neon")
	model.InitChannelCache()
	old := textCatalog
	t.Cleanup(func() { textCatalog = old })
	textCatalog = map[string]textCatalogGroup{"default": {Models: map[string][]textRoute{
		name: {
			{Channel: 10, Path: "/v1/messages"},
			{Channel: 10, Path: path, TextOnly: true, NoTools: true},
			{Channel: 37, Path: path, TextOnly: true, ToolsOnly: true},
		},
	}}}

	textCatalog["claude"] = textCatalogGroup{Models: map[string][]textRoute{"claude-sonnet-5-5": {
		{Channel: 10, Path: "/v1/chat/completions", ChatAdapter: types.RelayFormatClaude},
		{Channel: 50, Path: "/v1/messages", MultiTurn: true},
	}}}
	textCatalog["gemini"] = textCatalogGroup{Models: map[string][]textRoute{"gemini-4-neon": {
		{Channel: 15, Path: "gemini", ToolsOnly: true, TextOnly: true},
	}}}
	for _, group := range []string{"default", "auto"} {
		t.Run(group, func(t *testing.T) {
			c := newBillingTestContext(t)
			defer common.CleanupBodyStorage(c)
			c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
			if group == "auto" {
				common.SetContextKey(c, constant.ContextKeyTokenAutoGroups, []string{"default", "claude", "gemini", "other"})
			}
			channel, selected, err := CacheGetRandomSatisfiedChannel(&RetryParam{Ctx: c, TokenGroup: group, ModelName: name, RequestPath: path})
			require.NoError(t, err)
			require.NotNil(t, channel)
			assert.Equal(t, "default", selected)
			assert.Equal(t, 37, channel.Id)
			raw, err := io.ReadAll(c.Request.Body)
			require.NoError(t, err)
			assert.Equal(t, body, string(raw))
		})
	}

	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	t.Setenv("TEXT_BILLING_SHADOW_DIR", dir)
	t.Setenv("TEXT_BILLING_NATIVE_MODELS", "claude-sonnet-5-5,gemini-4-neon")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "purchase.json"), []byte(`{"50/claude-sonnet-5-5":"p+c","15/gemini-4-neon":"p+c"}`), 0600))
	for _, tc := range []struct {
		model, group string
		channel      int
		format       types.RelayFormat
	}{
		{"claude-sonnet-5-5", "claude", 50, types.RelayFormatClaude},
		{"gemini-4-neon", "gemini", 15, types.RelayFormatGemini},
	} {
		t.Run(tc.model, func(t *testing.T) {
			c := newBillingTestContext(t)
			defer common.CleanupBodyStorage(c)
			raw := strings.Replace(body, name, tc.model, 1)
			raw = strings.Replace(raw, `"input":[`, `"max_output_tokens":128,"input":[{"role":"user","content":"hi"},{"role":"assistant","content":"hello"},`, 1)
			c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(raw))
			common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
			common.SetContextKey(c, constant.ContextKeyTokenAutoGroups, []string{"default", "claude", "gemini", "other"})
			channel, selected, err := CacheGetRandomSatisfiedChannel(&RetryParam{Ctx: c, TokenGroup: "auto", ModelName: tc.model, RequestPath: path})
			require.NoError(t, err)
			require.NotNil(t, channel)
			assert.Equal(t, tc.group, selected)
			assert.Equal(t, tc.channel, channel.Id)
			common.SetContextKey(c, constant.ContextKeyUsingGroup, selected)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, tc.model)
			c.Set(common.RequestIdKey, tc.model)
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr(raw, &req))
			info := relaycommon.GenRelayInfoResponses(c, &req)
			info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{GroupRatio: 1}
			meter := StartTextShadow(c, types.RelayFormatOpenAIResponses)
			require.NotNil(t, meter)
			require.Nil(t, meter.EnableSettlement(types.RelayFormatOpenAIResponses, info))
			assert.Equal(t, tc.format, meter.native)
			assert.EqualValues(t, 128, meter.bundle.Customer.OutputLimit)
			require.Nil(t, meter.CheckRouteBilling(info, tc.channel))
			require.NotNil(t, meter.CheckRouteBilling(info, 10))
		})
	}
}

func TestPlaygroundTextRouting(t *testing.T) {
	const followup = `{"input":[{"type":"reasoning","summary":[{"type":"summary_text","text":"plan"}],"content":null,"encrypted_content":"opaque"},{"type":"message","role":"user","content":[{"type":"input_text","text":"continue"}]}],"stream":true}`
	size, ok := textInputSize("gpt-6.3-astra", []byte(followup), true)
	require.True(t, ok)
	assert.Equal(t, 2, size)
	_, ok = textInputSize("gpt-6.3-astra", []byte(followup), false)
	assert.False(t, ok)

	old := textCatalog
	t.Cleanup(func() { textCatalog = old })
	dir := t.TempDir()
	path := filepath.Join(dir, "routes.json")
	const plan = `{"default":{"Models":{"gpt-6.3-astra":[
		{"Channel":26,"Path":"/v1/responses","MinInput":16384,"Low":true,"TextOnly":true},
		{"Channel":26,"Path":"/v1/chat/completions","TextOnly":true,"ShortMargin":true,"MaxInput":512,"UnsupportedEfforts":["none","minimal"]},
		{"Channel":37,"Path":"/v1/chat/completions","MaxInput":1500,"Low":true,"TextOnly":true,"UnsupportedEfforts":["minimal"]}
	]}}}`
	require.NoError(t, os.WriteFile(path, []byte(plan), 0600))
	require.NoError(t, LoadTextCatalog(path))
	for _, tc := range []struct {
		path, body string
		want       []int
	}{
		{"/v1/chat/completions", `{"messages":[{"role":"user","content":"` + strings.Repeat(" hi", 800) + `"}]}`, []int{37, 26}},
		{"/v1/chat/completions", `{"messages":[{"role":"user","content":"` + strings.Repeat(" hi", 2710) + `"}],"tools":[{"type":"function"}],"stream":true}`, []int{26, 37}},
		{"/pg/chat/completions", `{"messages":[{"role":"user","content":"hi"}],"stream":true}`, []int{26, 37}},
		{"/v1/chat/completions", `{"messages":[{"role":"user","content":"hi"}],"reasoning_effort":"xhigh"}`, []int{26, 37}},
		{"/v1/responses", `{"input":"hi","reasoning":{"effort":"medium"}}`, []int{26}},
		{"/v1/responses", followup, []int{26}},
		{"/v1/responses", strings.Replace(followup, `"opaque"`, `{"type":"input_image"}`, 1), nil},
		{"/v1/responses", strings.Replace(followup, "input_text", "input_image", 1), nil},
		{"/v1/responses", strings.Replace(followup, "summary_text", "input_image", 1), nil},
		{"/v1/responses", strings.Replace(followup, "reasoning", "unknown", 1), nil},
		{"/v1/chat/completions", `{"messages":[{"role":"user","content":"hi"}],"reasoning_effort":"none"}`, []int{37}},
		{"/v1/chat/completions", `{"messages":[{"role":"user","content":"hi"}],"reasoning_effort":"minimal"}`, []int{26, 37}},
		{"/v1/messages", `{"messages":[]}`, nil},
		{"/pg/chat/completions", `{"messages":[{"role":"user","content":[{"type":"image_url"}]}]}`, nil},
	} {
		c := newBillingTestContext(t)
		c.Request = httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		assert.Equal(t, tc.want, textRouteIDs(c, "default", "gpt-6.3-astra"))
		body, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		assert.Equal(t, tc.body, string(body))
		common.CleanupBodyStorage(c)
	}

	// Exercise settlement with a playground identity and no permanent API key.
	nodes := billingTestNodes(t, miniredis.RunT(t).Addr())
	require.NoError(t, os.Chmod(dir, 0700))
	t.Setenv("TEXT_BILLING_SHADOW_DIR", dir)
	t.Setenv("TEXT_BILLING_INDEPENDENT_CHAT_MODELS", "gpt-6.3-astra")
	const expr = `tier("base", p * 2 + c * 10)`
	prices, err := common.Marshal(map[string]string{"37/gpt-6.3-astra": expr})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "purchase.json"), prices, 0600))
	c := newBillingTestContext(t)
	c.Request = httptest.NewRequest("POST", "/pg/chat/completions", strings.NewReader(`{"model":"gpt-6.3-astra","group":"default","messages":[{"role":"user","content":"hi"}],"stream":true}`))
	defer common.CleanupBodyStorage(c)
	c.Request.Header.Set("Content-Type", "application/json")
	meter := startBillingTestFormat(c, nodes[0], types.RelayFormatOpenAI)
	require.NotNil(t, meter)
	info := &relaycommon.RelayInfo{UserId: 11, IsPlayground: true, RequestId: "playground", UsingGroup: "default", OriginModelName: "gpt-6.3-astra",
		RelayMode: relayconstant.RelayModeChatCompletions, TieredBillingSnapshot: &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), QuotaPerUnit: 500000, GroupRatio: .5}}
	require.Nil(t, meter.EnableSettlement(types.RelayFormatOpenAI, info))
	require.Nil(t, meter.CheckRouteBilling(info, 37))
	require.Nil(t, meter.Begin(info, 37))
	require.NotNil(t, meter.CheckRouteBilling(info, 99))
}

func TestTextScenarioConstraints(t *testing.T) {
	const path = "/v1/responses"
	rule := textRoute{Path: path, MaxInput: 512, Streaming: true, TextOnly: true, NoTools: true}
	for _, tc := range []struct {
		body  string
		match bool
	}{
		{`{"input":"hi","stream":true,"reasoning":{"effort":"low"}}`, true},
		{`{"input":"hi","stream":false,"reasoning":{"effort":"low"}}`, false},
		{`{"input":"hi","stream":true,"reasoning":{"effort":"high"}}`, true},
		{`{"input":"hi","stream":true,"tools":[{"type":"function"}],"reasoning":{"effort":"low"}}`, false},
	} {
		assert.Equal(t, tc.match, classifyText("gpt-6.2-astra", path, []byte(tc.body)).matches(rule))
	}
	gem := textRoute{Path: "gemini", TextOnly: true}
	assert.False(t, classifyText("gemini-4-neon", "/v1beta/models/gemini-4-neon:generateContent", []byte(`{"contents":[{"parts":[{"inlineData":{"data":"AA=="}}]}]}`)).matches(gem))
}

func TestTextReleaseReplay(t *testing.T) {
	prefix := os.Getenv("TEXT_RELEASE_FIXTURE")
	if prefix == "" {
		t.Skip("local release plan not provided")
	}
	old := textCatalog
	t.Cleanup(func() { textCatalog = old })
	require.NoError(t, LoadTextCatalog(prefix+"routes.json"))
	var prices map[string]string
	var policies map[string]inputCostPolicy
	data, err := os.ReadFile(prefix + "purchase.json")
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(data, &prices))
	data, err = os.ReadFile(prefix + "extra-input.json")
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(data, &policies))
	require.Len(t, policies, 5)
	info := &relaycommon.RelayInfo{OriginModelName: "gpt-6.2-astra", UsingGroup: "default", TieredBillingSnapshot: &billingexpr.BillingSnapshot{GroupRatio: .5, QuotaPerUnit: 500000}}
	meter := &TextShadow{active: true}
	require.NotNil(t, meter.CheckRouteBilling(info, 10))
	meter.policies = policies
	require.Nil(t, meter.CheckRouteBilling(info, 10))
	info.TieredBillingSnapshot.GroupRatio = .8
	require.NotNil(t, meter.CheckRouteBilling(info, 10))
	info.UsingGroup = "unmanaged"
	require.NotNil(t, meter.CheckRouteBilling(info, 10))
	for _, g := range textCatalog {
		for name, rules := range g.Models {
			for _, r := range rules {
				key := fmt.Sprintf("%d/%s", r.Channel, name)
				expr := prices[key]
				require.NotEmpty(t, expr, key)
				_, err := billingexpr.CompileFromCache(expr)
				require.NoError(t, err, key)
			}
		}
	}
	for _, tc := range []struct {
		name, path, body string
		want             []int
	}{
		{"gpt-6.2-astra", "/v1/responses", `{"input":"hi","stream":true,"reasoning":{"effort":"low"}}`, []int{10, 90002, 37}},
		{"gpt-6.2-astra", "/v1/responses", `{"input":"hi","stream":true,"reasoning":{"effort":"low"},"tools":[{"type":"function"}]}`, []int{90002, 10}},
		{"gpt-6.2-astra", "/v1/chat/completions", `{"messages":[{"role":"user","content":"hi"}],"reasoning_effort":"low"}`, []int{90002, 10, 37}},
		{"gpt-6-sol", "/v1/responses", `{"input":"hi","reasoning":{"effort":"low"}}`, nil},
	} {
		c := newBillingTestContext(t)
		c.Request = httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		assert.Equal(t, tc.want, textRouteIDs(c, "default", tc.name))
		common.CleanupBodyStorage(c)
	}
}

func TestAlertDedupAcrossGateways(t *testing.T) {
	srv := miniredis.RunT(t)
	nodes := billingTestNodes(t, srv.Addr())
	keys := []string{alertQueue, alertQueue + ":sample"}
	for i, node := range nodes {
		n, err := enqueueAlert.Run(t.Context(), node, keys, 60, "risk").Int()
		require.NoError(t, err)
		assert.Equal(t, 1-i, n)
	}
	srv.FastForward(time.Minute)
	n, err := enqueueAlert.Run(t.Context(), nodes[1], keys, 60, "risk").Int()
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, []string{"risk", "risk"}, nodes[0].LRange(t.Context(), alertQueue, 0, -1).Val())
}

func TestAlertClaimSurvivesConsumerLoss(t *testing.T) {
	nodes := billingTestNodes(t, miniredis.RunT(t).Addr())
	ctx := t.Context()
	keys := []string{alertQueue, AlertClaims}
	require.NoError(t, nodes[0].RPush(ctx, alertQueue, "a", "b").Err())
	for i, id := range []string{"first", "first", "next"} {
		msg, err := claimAlert.Run(ctx, nodes[i%2], keys, id).Text()
		require.NoError(t, err)
		assert.Equal(t, []string{"a", "a", "b"}[i], msg)
	}
	require.NoError(t, nodes[1].HDel(ctx, AlertClaims, "next").Err())
	assert.ErrorIs(t, claimAlert.Run(ctx, nodes[1], keys, "restart").Err(), redis.Nil)
	assert.Equal(t, map[string]string{"first": "a"}, nodes[0].HGetAll(ctx, AlertClaims).Val())
}

func TestAlertsDoNotChangeCustomerCharge(t *testing.T) {
	s := TextShadow{native: types.RelayFormatClaude, active: true, snap: &billingexpr.BillingSnapshot{QuotaPerUnit: 500000}, bundle: shadowBundle{Attempts: []shadowPurchase{{CostCNY: common.GetPointer(.01)}}, Customer: shadowSale{Input: 1100, SettledQuota: common.GetPointer(2000), Status: "settled"}}}
	assert.Empty(t, s.billingAlert(true).message)
	s.bundle.Attempts = append([]shadowPurchase{{Failed: true, CostCNY: common.GetPointer(.008)}}, s.bundle.Attempts...)
	assert.Contains(t, s.billingAlert(true).message, "60%")
	s.bundle.Attempts[0].CostCNY = common.GetPointer(.018)
	assert.Contains(t, s.billingAlert(true).message, "🔴")
	assert.Contains(t, s.billingAlert(true).message, "亏损")
	assert.Equal(t, 2000, *s.bundle.Customer.SettledQuota)
}

func TestCanceledChatPurchaseReview(t *testing.T) {
	c := newBillingTestContext(t)
	s := &TextShadow{active: true, bundle: shadowBundle{Customer: shadowSale{Status: "failed"}, Attempts: []shadowPurchase{{Channel: 8, Failed: true}}}}
	c.Set(shadowKey, s)
	assert.Empty(t, s.billingAlert(false).message)
	RecordUnconfirmedPurchase(c, 0)
	assert.Contains(t, s.billingAlert(false).message, "响应头返回前断开")
	s.bundle.Attempts = append(s.bundle.Attempts, shadowPurchase{Channel: 8, Failed: true})
	RecordUnconfirmedPurchase(c, 524)
	assert.Contains(t, s.billingAlert(false).message, "HTTP 524")
	s.bundle.Customer.Status = "settlement_error"
	assert.Contains(t, s.billingAlert(false).message, "结算失败")
	assert.Nil(t, s.bundle.Customer.SettledQuota)
	assert.Nil(t, s.bundle.Attempts[0].CostCNY)
}

func TestRetrySettlementBoundary(t *testing.T) {
	c := newBillingTestContext(t)
	failure := &types.NewAPIError{StatusCode: 503}
	require.Equal(t, "retry", DecideRelayRetry(c, failure, 1).Action)
	c.Writer.WriteHeaderNow()
	assert.Equal(t, "response_started", DecideRelayRetry(c, failure, 1).Reason)
	c = newBillingTestContext(t)
	common.SetContextKey(c, constant.ContextKeyConsumeLog, &model.RecordConsumeLogParams{})
	assert.Equal(t, "already_settled", DecideRelayRetry(c, failure, 1).Reason)
	c = newBillingTestContext(t)
	ctx, cancel := context.WithCancel(c.Request.Context())
	cancel()
	c.Request = c.Request.WithContext(ctx)
	assert.Equal(t, "client_disconnected", DecideRelayRetry(c, failure, 1).Reason)
}

func TestOutputLimitAlertSeverity(t *testing.T) {
	s := TextShadow{active: true, settledOutput: common.GetPointer(1), snap: &billingexpr.BillingSnapshot{QuotaPerUnit: 500000}, bundle: shadowBundle{
		Model: "gpt-6.2-sol", Attempts: []shadowPurchase{{Channel: 37, Usage: &shadowUsage{Input: 10, Output: 5, Write: 7}, CostCNY: common.GetPointer(.000019698)}},
		Customer: shadowSale{Status: "settled", SettledQuota: common.GetPointer(5), Review: "output_limit", OverLimit: true, OutputLimit: 1, Visible: 1},
	}}
	assert.Equal(t, "🟡 上游报告输出超限，已结算，计费输出未超限\ngpt-6.2-sol · 渠道 #37", s.billingAlert(true).message)
	assert.Contains(t, s.billingAlert(false).message, "🟠")
	s.bundle.Attempts[0].CostCNY = common.GetPointer(.001)
	assert.Contains(t, s.billingAlert(true).message, "成本占比 1369.9%")
	assert.Contains(t, s.billingAlert(true).message, "计费输出未超限")
	s.bundle.Attempts[0].CostCNY = nil
	assert.Contains(t, s.billingAlert(true).message, "采购成本未知")
	s.settledOutput = common.GetPointer(3)
	assert.Contains(t, s.billingAlert(true).message, "计费输出超过请求上限")
	s.bundle.Customer.Review = "output_limit_actual"
	s.settledOutput = common.GetPointer(5)
	assert.Contains(t, s.billingAlert(true).message, "采购成本未知")
	s.bundle.Attempts[0].CostCNY = common.GetPointer(.00001)
	assert.Empty(t, s.billingAlert(true).message)
	assert.NotEmpty(t, s.billingAlert(false).message)
	s.bundle.Attempts[0].CostCNY = common.GetPointer(.001)
	assert.Contains(t, s.billingAlert(true).message, "亏损")
	s.bundle.Attempts[0].CostCNY = common.GetPointer(.00001)
	s.bundle.Attempts = append([]shadowPurchase{{Failed: true}}, s.bundle.Attempts...)
	assert.Contains(t, s.billingAlert(true).message, "重试前的采购成本未知")
	s.settledOutput = common.GetPointer(6)
	assert.Contains(t, s.billingAlert(true).message, "核对扣费记录")
	s.bundle.Customer.Status = "settlement_error"
	s.bundle.Customer.SettledQuota = nil
	assert.Contains(t, s.billingAlert(true).message, "结算失败")
}

func TestReportedUsageAlertsAcrossGateways(t *testing.T) {
	nodes := billingTestNodes(t, miniredis.RunT(t).Addr())
	u := &shadowUsage{Input: 240, Output: 3}
	s := TextShadow{active: true, settledInput: common.GetPointer(240), settledOutput: common.GetPointer(3),
		snap: &billingexpr.BillingSnapshot{QuotaPerUnit: 500000}, bundle: shadowBundle{
			Model: "gpt-5.6-luna", Attempts: []shadowPurchase{{Channel: 56, Usage: u, CostCNY: common.GetPointer(.00001548)}},
			Customer: shadowSale{Status: "settled", SettledQuota: common.GetPointer(13), UpstreamBilled: u, NativeInput: &nativeInputComparison{Estimate: 10, Reported: 240}},
		}}
	assert.Empty(t, s.billingAlert(true).message)
	assert.Equal(t, int64(230), s.bundle.Customer.NativeInput.excessTokens())
	s.settledInput = common.GetPointer(10)
	alert := s.billingAlert(true)
	assert.Contains(t, alert.message, "🔴 结算用量与上游实报不符")
	assert.Contains(t, alert.message, "上游 240 / 3 · 结算 10 / 3")
	for i, node := range nodes {
		n, err := alert.enqueue(t.Context(), node, 15*time.Minute)
		require.NoError(t, err)
		assert.Equal(t, 1-i, n)
	}
	s.settledInput = common.GetPointer(240)
	s.settledOutput = common.GetPointer(2)
	s.bundle.Attempts[0].CostCNY = common.GetPointer(.01)
	alert = s.billingAlert(true)
	assert.Contains(t, alert.message, "🔴 结算用量与上游实报不符")
	assert.Contains(t, alert.message, "预计亏损")
	n, err := alert.enqueue(t.Context(), nodes[1], 15*time.Minute)
	require.NoError(t, err)
	assert.Equal(t, 1, n, "new loss must not be suppressed by the previous discrepancy")
	s.bundle.Customer.UpstreamBilled = nil
	s.bundle.Attempts[0].Usage = &shadowUsage{Input: 10, Output: 2, Estimated: true}
	s.bundle.Attempts[0].CostCNY = nil
	alert = s.billingAlert(true)
	assert.NotContains(t, alert.message, "实报不符")
	assert.Contains(t, alert.message, "估算值，采购成本未知")
}

func TestUpstreamTariffSettlement(t *testing.T) {
	setupIndependentSettlement(t)
	seedUser(t, 901, 100000)
	seedToken(t, 902, 901, "fixture", 100000)
	seedChannel(t, 26)
	const expr = `tier("base", p * 8 + c * 40)`
	snap := &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), QuotaPerUnit: 500000, GroupRatio: 0.5}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 26}, OriginModelName: "gpt-6.3-astra",
		RelayFormat: types.RelayFormatOpenAIResponses, StartTime: time.Now(),
		UserId: 901, TokenId: 902, TokenKey: "fixture", RequestId: "lower-price", ForcePreConsume: true,
		TieredBillingSnapshot: snap,
	}
	info.UserSetting.BillingPreference = "wallet_only"
	c := newBillingTestContext(t)
	c.Set(common.RequestIdKey, info.RequestId)
	meter := &TextShadow{active: true, prices: map[string]string{"26/gpt-6.3-astra": expr},
		bundle: shadowBundle{Model: info.OriginModelName, Customer: shadowSale{Status: "pending", Input: 34956, OutputLimit: 1}}}
	c.Set(shadowKey, meter)
	require.Nil(t, PreConsumeBilling(c, 69912, info))
	require.Nil(t, meter.Begin(info, 26))
	meter.buf.WriteString(`data: {"type":"response.output_text.delta","delta":"` + strings.Repeat(" hello", 15) + `"}`)
	usage := &dto.Usage{PromptTokens: 33089, CompletionTokens: 19, TotalTokens: 33108}
	PostTextConsumeQuota(c, info, usage, nil)
	PostTextConsumeQuota(c, info, usage, nil)
	assert.Equal(t, 33632, getUserQuota(t, 901))
	assert.Equal(t, 33632, getTokenRemainQuota(t, 902))
	assert.EqualValues(t, 66368, getChannelUsedQuota(t, 26))
	var log model.Log
	require.NoError(t, model.LOG_DB.Where("request_id = ?", info.RequestId).First(&log).Error)
	assert.Equal(t, 66368, log.Quota)
	assert.Equal(t, 33089, log.PromptTokens)
	assert.Equal(t, 19, log.CompletionTokens)
	assert.Equal(t, "output_limit_actual", gjson.Get(log.Other, "admin_info.customer_ledger.Review").Str)
	assert.EqualValues(t, 70062, gjson.Get(log.Other, "admin_info.customer_ledger.LocalQuote").Int())
	assert.EqualValues(t, 66368, gjson.Get(log.Other, "admin_info.customer_ledger.UpstreamQuote").Int())
	assert.Equal(t, usageBillingPathUpstream, gjson.Get(log.Other, "admin_info.usage_billing_path").Str)
}

func TestInterruptedTextSettlement(t *testing.T) {
	setupIndependentSettlement(t)
	seedUser(t, 901, 10000)
	seedToken(t, 902, 901, "fixture", 10000)
	seedChannel(t, 26)
	const expr = `tier("base", p * 8 + c * 40)`
	const role = `data: {"choices":[{"delta":{"role":"assistant"}}]}` + "\n"
	balance := 10000
	for _, tc := range []struct {
		id, body                         string
		estimated                        bool
		wantInput, wantOutput, wantQuota int
	}{
		{"metadata-only", role, true, 0, 0, 0},
		{"visible-text", role + `data: {"choices":[{"delta":{"content":"hello"}}]}`, true, 235, 1, 480},
		{"verified-input", role, false, 235, 0, 470},
	} {
		c := newBillingTestContext(t)
		c.Set(common.RequestIdKey, tc.id)
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 26}, OriginModelName: "gpt-6.3-astra",
			RelayFormat: types.RelayFormatOpenAI, IsStream: true, StreamStatus: relaycommon.NewStreamStatus(),
			UserId: 901, TokenId: 902, TokenKey: "fixture", RequestId: tc.id, ForcePreConsume: true, StartTime: time.Now(),
			TieredBillingSnapshot: &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), QuotaPerUnit: 500000, GroupRatio: 0.5},
		}
		info.UserSetting.BillingPreference = "wallet_only"
		info.StreamStatus.RequireTerminal()
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
		meter := &TextShadow{active: true, prices: map[string]string{"26/gpt-6.3-astra": expr},
			bundle: shadowBundle{Model: info.OriginModelName, Customer: shadowSale{Status: "pending", Input: 235}}}
		c.Set(shadowKey, meter)
		require.Nil(t, PreConsumeBilling(c, 470, info))
		require.Nil(t, meter.Begin(info, 26))
		meter.buf.WriteString(tc.body)
		common.SetContextKey(c, constant.ContextKeyLocalCountTokens, tc.estimated)
		PostTextConsumeQuota(c, info, &dto.Usage{PromptTokens: 235, TotalTokens: 235}, nil)
		balance -= tc.wantQuota
		assert.Equal(t, balance, getUserQuota(t, 901), tc.id)
		assert.Equal(t, balance, getTokenRemainQuota(t, 902), tc.id)
		var log model.Log
		require.NoError(t, model.LOG_DB.Where("request_id = ?", tc.id).First(&log).Error)
		assert.Equal(t, tc.wantInput, log.PromptTokens, tc.id)
		assert.Equal(t, tc.wantOutput, log.CompletionTokens, tc.id)
		assert.Equal(t, tc.wantQuota, log.Quota, tc.id)
	}
}

func TestUpstreamTariffByInvoice(t *testing.T) {
	const expr = `len > 512 ? tier("long",p*4+cr+c*10) : tier("short",p*2+cr+c*10)`
	snap := &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), QuotaPerUnit: 1e6, GroupRatio: 1}
	for _, tc := range []struct {
		name string
		u    shadowUsage
		want int
		tier string
	}{
		{"more output outweighs fewer inputs", shadowUsage{Input: 490, Output: 8}, 1060, "short"},
		{"cached longer prompt costs less", shadowUsage{Input: 600, Read: 590, Output: 6}, 690, "long"},
		{"estimated", shadowUsage{Input: 1, Output: 1, Estimated: true}, 0, ""},
		{"invalid cache", shadowUsage{Input: 10, Read: 11, Output: 1}, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{TieredBillingSnapshot: snap}
			m := &TextShadow{snap: snap, bundle: shadowBundle{Customer: shadowSale{Input: 500, Visible: 5}, Attempts: []shadowPurchase{{Usage: &tc.u, CostCNY: common.GetPointer(0.01)}}}}
			local := m.bundle.Customer.billableUsage()
			got := m.upstreamInvoice(info, local)
			if tc.tier == "" {
				assert.Same(t, local, got)
				return
			}
			ok, _, res := TryTieredSettle(info, BuildTieredTokenParams(got, false, billingexpr.UsedVarsByHash(expr, snap.ExprHash)))
			require.True(t, ok)
			assert.Equal(t, tc.want, res.ActualQuotaAfterGroup)
			assert.Equal(t, tc.tier, res.MatchedTier)
			if tc.tier == "long" {
				assert.Equal(t, 590, got.PromptTokensDetails.CachedTokens)
				assert.Equal(t, 6, got.CompletionTokens)
			} else {
				assert.Equal(t, 490, got.PromptTokens)
				assert.Equal(t, 8, got.CompletionTokens)
			}
		})
	}
}

func TestNeonManagedNativeSettlement(t *testing.T) {
	setupIndependentSettlement(t)
	old := textCatalog
	t.Cleanup(func() { textCatalog = old })
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	t.Setenv("TEXT_BILLING_SHADOW_DIR", dir)
	const name = "gemini-4-neon"
	t.Setenv("TEXT_BILLING_NATIVE_MODELS", name)
	const buy = `tier("base",p*1.35+c*6.75+cr*0.0675)`
	const sale = `tier("base",p*3+c*15+cr*0.15)`
	data, err := common.Marshal(map[string]string{"5/" + name: buy, "48/" + name: buy})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "purchase.json"), data, 0600))
	path := filepath.Join(dir, "routes.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"line":{"Models":{"gemini-4-neon":[{"Channel":5,"Path":"gemini","TextOnly":true},{"Channel":48,"Path":"gemini","TextOnly":true}]}}}`), 0600))
	require.NoError(t, LoadTextCatalog(path))
	balance := 1000000
	seedUser(t, 901, balance)
	seedToken(t, 902, 901, "fixture", balance)
	seedChannel(t, 5)
	seedChannel(t, 48)
	for _, tc := range []struct {
		id                                           string
		channel, estimate, input, output, read, want int
	}{
		{"workbuddy", 5, 29824, 52750, 78, 0, 47826},
		{"cache", 5, 29924, 52930, 37, 37050, 16126},
		{"normal", 5, 52750, 52750, 78, 0, 47826},
		{"exact32", 5, 100, 132, 10, 0, 164},
		{"exact10pct", 5, 1000, 1100, 10, 0, 1035},
		{"missing", 5, 0, 52750, 78, 0, 47826},
		{"other-channel", 48, 29824, 52750, 78, 0, 47826},
		{"title", 48, 524, 712, 38, 0, 812},
		{"retry", 5, 29824, 52750, 78, 0, 47826},
		{"incomplete", 5, 29824, 52750, 78, 0, 47826},
	} {
		c := newBillingTestContext(t)
		c.Set(common.RequestIdKey, tc.id)
		c.Request = httptest.NewRequest("POST", "/v1beta/models/"+name+":generateContent", strings.NewReader("{}"))
		meter := StartTextShadow(c, types.RelayFormatGemini)
		require.NotNil(t, meter)
		if tc.id == "title" {
			meter.prices["48/"+name] = `tier("base",p*2+c*10+cr*0.1)`
		}
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{ChannelId: tc.channel}, OriginModelName: name, UsingGroup: "line",
			RelayFormat: types.RelayFormatGemini, StartTime: time.Now(), UserId: 901, TokenId: 902,
			TokenKey: "fixture", RequestId: tc.id, ForcePreConsume: true,
			TieredBillingSnapshot: &billingexpr.BillingSnapshot{
				BillingMode: "tiered_expr", ExprString: sale, ExprHash: billingexpr.ExprHashString(sale),
				QuotaPerUnit: 500000, GroupRatio: .6,
			},
		}
		if tc.id == "workbuddy" || tc.id == "incomplete" {
			info.IsStream = true
			info.StreamStatus = relaycommon.NewStreamStatus()
			info.StreamStatus.RequireTerminal()
			if tc.id == "incomplete" {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonTimeout, nil)
			} else {
				info.StreamStatus.MarkCompleted()
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
			}
		}
		info.SetEstimatePromptTokens(tc.estimate)
		info.UserSetting.BillingPreference = "wallet_only"
		require.Nil(t, meter.EnableSettlement(types.RelayFormatGemini, info))
		require.Nil(t, PreConsumeBilling(c, 50000, info))
		if tc.id == "retry" {
			require.Nil(t, meter.Begin(info, 48))
			CaptureUpstreamRequestID(c, http.Header{"X-Request-Id": {"first-provider-id"}})
			meter.End(false)
			info.RetryIndex++
		}
		require.Nil(t, meter.Begin(info, tc.channel))
		CaptureUpstreamRequestID(c, http.Header{"Request-Id": {"second-" + tc.id}})
		usage := &dto.Usage{BillingUsage: dto.NewGeminiChatBillingUsage(&dto.GeminiUsageMetadata{PromptTokenCount: tc.input, CandidatesTokenCount: tc.output, CachedContentTokenCount: tc.read, TotalTokenCount: tc.input + tc.output})}
		PostTextConsumeQuota(c, info, usage, nil)
		PostTextConsumeQuota(c, info, usage, nil)
		meter.End(true)
		meter.Finish(c, info)
		balance -= tc.want
		require.Equal(t, balance, getUserQuota(t, 901), tc.id)
		require.Equal(t, balance, getTokenRemainQuota(t, 902), tc.id)
		var log model.Log
		require.NoError(t, model.LOG_DB.Where("request_id = ?", tc.id).First(&log).Error)
		assert.Equal(t, tc.want, log.Quota, tc.id)
		assert.Equal(t, "second-"+tc.id, log.UpstreamRequestId)
		if tc.id == "retry" {
			require.Len(t, meter.bundle.Attempts, 2)
			assert.Equal(t, "first-provider-id", meter.bundle.Attempts[0].UpstreamRequestID)
			assert.Equal(t, "X-Request-Id", meter.bundle.Attempts[0].RequestIDHeader)
			assert.Equal(t, "second-retry", meter.bundle.Attempts[1].UpstreamRequestID)
			assert.Equal(t, "Request-Id", meter.bundle.Attempts[1].RequestIDHeader)
		}
		assert.Equal(t, tc.input, log.PromptTokens, tc.id)
		assert.Equal(t, "tiered_expr", gjson.Get(log.Other, "billing_mode").Str)
		assert.Nil(t, meter.bundle.Customer.ManagedMargin)
		assert.Equal(t, tc.want, *meter.bundle.Customer.UpstreamQuote)
	}
}

func TestUpstreamRequestIDCorrelation(t *testing.T) {
	c := newBillingTestContext(t)
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	c.Request.Header.Set("X-Request-Id", "client-id")
	c.Set(common.RequestIdKey, "local")
	for _, tc := range []struct {
		headers http.Header
		want    string
	}{
		{http.Header{"X-Request-Id": {"64024d23-0000-4000-8000-0000000c8e13"}}, "64024d23-0000-4000-8000-0000000c8e13"},
		{http.Header{common.RequestIdKey: {"provider-id"}, "X-Request-Id": {"proxy-id"}}, "provider-id"},
		{http.Header{"X-Request-Id": {"client-id"}}, ""},
		{http.Header{"Request-Id": {"client-id"}}, ""},
		{http.Header{"Request-Id": {"local"}}, ""},
		{http.Header{"Request-Id": {"one", "two"}}, ""},
		{http.Header{"Request-Id": {strings.Repeat("a", 129)}}, ""},
		{http.Header{"Request-Id": {"bad\nvalue"}}, ""},
		{http.Header{"X-Ms-Request-Id": {"azure-id"}}, "azure-id"},
		{nil, ""},
	} {
		CaptureUpstreamRequestID(c, tc.headers)
		assert.Equal(t, tc.want, c.GetString(common.UpstreamRequestIdKey))
		assert.Equal(t, "local", c.GetString(common.RequestIdKey))
	}
}

func TestLegacyStatementMargin(t *testing.T) {
	legacy := managedMarginAdjustment{QuotaPerUnit: 500000, CNYPerUnit: 7.3, TargetMargin: .8}
	target, ok := legacy.target()
	require.True(t, ok)
	assert.Equal(t, .8, target)
	assert.Equal(t, "979", legacy.tokenQuota(decimal.NewFromFloat(.002)).String())
	legacy.NormalCostCNY = .001
	_, ok = legacy.target()
	assert.False(t, ok)
}

type sixonerTransport struct {
	t      *testing.T
	ref    string
	status int
	body   string
}

func (s sixonerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	assert.Equal(s.t, "https://sixoner.ai/api/v1/usage", r.URL.Scheme+"://"+r.URL.Host+r.URL.Path)
	assert.Equal(s.t, "="+s.ref, r.URL.Query().Get("request_id"))
	assert.Equal(s.t, "false", r.URL.Query().Get("include_inflight"))
	key := "42"
	if strings.Contains(s.body, `"api_key_id":19985`) {
		key = "19985"
	}
	assert.Equal(s.t, key, r.URL.Query().Get("api_key_id"))
	assert.Equal(s.t, "Bearer uak_fixture", r.Header.Get("Authorization"))
	return &http.Response{StatusCode: s.status, Body: io.NopCloser(strings.NewReader(s.body))}, nil
}

func TestSixonerStatementPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires isolated TEST_POSTGRES_DSN")
	}
	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	admin := stdlib.OpenDB(*cfg)
	defer admin.Close()
	schema := fmt.Sprintf("sixoner_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE SCHEMA " + schema)
	require.NoError(t, err)
	defer admin.Exec("DROP SCHEMA " + schema + " CASCADE")
	cfg.RuntimeParams["search_path"] = schema
	conn := stdlib.OpenDB(*cfg)
	defer conn.Close()
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}), &gorm.Config{})
	require.NoError(t, err)
	oldDB, oldLogs := model.DB, model.LOG_DB
	mainKind, logKind := common.MainDatabaseType(), common.LogDatabaseType()
	redis, batch := common.RedisEnabled, common.BatchUpdateEnabled
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogs
		common.SetDatabaseTypes(mainKind, logKind)
		common.RedisEnabled, common.BatchUpdateEnabled = redis, batch
	})
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	common.RedisEnabled, common.BatchUpdateEnabled = false, false
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Channel{}, &model.Token{}, &model.Log{}))
	const ref = "3dc36489-7f0e-4be0-8f57-bb3c8a0a0e7a"
	const name = "gemini-4-neon"
	const expr = `tier("base",p*3+c*15+cr*0.15)`
	require.NoError(t, db.Create(&model.User{Id: 901, Username: "starlace-probe", DisplayName: "Production probe", Status: common.UserStatusEnabled, Quota: 10000}).Error)
	seedToken(t, 902, 901, "fixture", 10000)
	seedChannel(t, 48)
	old := textCatalog
	t.Cleanup(func() { textCatalog = old })
	textCatalog = map[string]textCatalogGroup{"line": {Models: map[string][]textRoute{name: {{Channel: 48}}}}}
	c := newBillingTestContext(t)
	c.Set(common.RequestIdKey, "original")
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 48}, OriginModelName: name, UsingGroup: "line", RelayFormat: types.RelayFormatGemini, StartTime: time.Now(),
		UserId: 901, TokenId: 902, TokenKey: "fixture", RequestId: "original", ForcePreConsume: true,
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), QuotaPerUnit: 500000, GroupRatio: .6}}
	info.SetEstimatePromptTokens(524)
	info.UserSetting.BillingPreference = "wallet_only"
	meter := &TextShadow{active: true, native: types.RelayFormatGemini, bundle: shadowBundle{Model: name, Customer: shadowSale{Status: "pending"}}, prices: map[string]string{"48/" + name: `tier("base",p*2+c*10+cr*0.1)`}}
	c.Set(shadowKey, meter)
	require.Nil(t, PreConsumeBilling(c, 100, info))
	require.Nil(t, meter.Begin(info, 48))
	CaptureUpstreamRequestID(c, http.Header{"X-Request-Id": {ref}})
	_, err = c.Writer.WriteString("completed")
	require.NoError(t, err)
	usage := &dto.Usage{BillingUsage: dto.NewGeminiChatBillingUsage(&dto.GeminiUsageMetadata{PromptTokenCount: 712, CandidatesTokenCount: 38, TotalTokenCount: 750})}
	PostTextConsumeQuota(c, info, usage, nil)
	require.Equal(t, 9188, getUserQuota(t, 901))
	require.Nil(t, meter.bundle.Customer.ManagedMargin)
	var invoice model.Log
	require.NoError(t, db.Where("request_id = ?", info.RequestId).First(&invoice).Error)
	charge := statementCharge{ref: ref, input: 712, output: 38, cost: decimal.NewFromFloat(.002)}
	_, err = charge.adjustment(invoice)
	require.ErrorIs(t, err, model.ErrStatementReview)
	// Only pre-migration receipts opted in to cost-based corrections.
	var other map[string]any
	require.NoError(t, common.UnmarshalJsonStr(invoice.Other, &other))
	a := managedMarginAdjustment{Reconcile: true, QuotaPerUnit: 500000, ToolQuota: "0", NormalCostCNY: .001428, NormalSaleCNY: .00938196, CNYPerUnit: managedCNYPerUnit, CollectionRate: collectionRate, FinalQuota: 812}
	a.TargetMargin, _ = a.target()
	other["admin_info"].(map[string]any)["customer_ledger"].(map[string]any)["ManagedMargin"] = a
	encoded, err := common.Marshal(other)
	require.NoError(t, err)
	require.NoError(t, db.Model(&invoice).Update("other", string(encoded)).Error)
	beforeMigration, err := model.PendingSixonerLogs(1, time.Now().Unix()+60, 0)
	require.NoError(t, err)
	require.Len(t, beforeMigration, 1)
	assert.False(t, db.Migrator().HasTable(&model.TextAdjustment{}))
	require.NoError(t, db.AutoMigrate(&model.TextAdjustment{}))
	require.NoError(t, db.AutoMigrate(&model.TextAdjustment{}))
	const header = "request_id,model,input_tokens,output_tokens,actual_cost\n"
	const row = ref + ",gemini-4-neon,712,38,0.00200000\n"
	dir := t.TempDir()
	t.Setenv("TEXT_BILLING_SHADOW_DIR", dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "procurement.json"), []byte(`{"48":{"origin":"https://sixoner.ai","unit":1}}`), 0600))
	scope := filepath.Join(dir, "settlement-probe.json")
	enable := func() {
		require.NoError(t, os.WriteFile(scope, fmt.Appendf(nil, `{"UserID":901,"TokenID":902,"Until":%d}`, time.Now().Unix()+1800), 0600))
	}
	enable()
	assert.False(t, textProbeEnabled(900, 902))
	assert.False(t, textProbeEnabled(901, 903))
	path := filepath.Join(dir, "statement.csv")
	for _, invalid := range []string{row + strings.Replace(row, "0.002", "0.003", 1), strings.Replace(row, "712", "713", 1), strings.Replace(row, "0.002", "-0.002", 1), strings.Replace(row, ref, "other", 1)} {
		require.NoError(t, os.WriteFile(path, []byte(header+invalid), 0600))
		require.Error(t, processTextStatement(path))
	}
	require.NoError(t, os.WriteFile(path, []byte(header+row+row), 0600))
	require.NoError(t, os.Remove(scope))
	require.Error(t, processTextStatement(path))
	require.Equal(t, 9188, getUserQuota(t, 901))
	enable()
	require.NoError(t, db.Exec("ALTER TABLE logs ADD CONSTRAINT test_abort CHECK (quota <> 88)").Error)
	require.Error(t, processTextStatement(path))
	require.Equal(t, 9188, getUserQuota(t, 901))
	require.Equal(t, 9188, getTokenRemainQuota(t, 902))
	require.NoError(t, db.Exec("ALTER TABLE logs DROP CONSTRAINT test_abort").Error)
	now := time.Now().UTC().Add(-time.Hour)
	require.NoError(t, db.Model(&model.Log{}).Where("upstream_request_id = ?", ref).Update("created_at", now.Unix()).Error)
	rows, err := model.PendingSixonerLogs(now.Unix(), now.Unix(), 0)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	body := fmt.Sprintf(`{"code":0,"data":{"total":1,"items":[{"id":7,"billing_mode":"token","billing_type":0,"api_key_id":42,"response_request_id":"%s","model":"gemini-4-neon","input_tokens":712,"output_tokens":38,"cache_read_tokens":0,"cache_creation_tokens":0,"created_at":"%s","actual_cost":0.00200000}]}}`, ref, now.Format(time.RFC3339))
	client := &http.Client{Transport: sixonerTransport{t, ref, 200, body}}
	reader := sixonerReader{client, 42, "uak_fixture"}
	delta, err := reader.reconcile(rows[0], false)
	require.NoError(t, err)
	assert.Equal(t, 88, delta)
	for _, bad := range []string{
		strings.Replace(body, `"billing_type":0`, `"billing_type":1`, 1),
		strings.Replace(body, `"billing_mode":"token"`, `"billing_mode":"image"`, 1),
		strings.Replace(body, "response_request_id", "client_request_id", 1),
		strings.Replace(body, "actual_cost", "total_cost", 1),
		strings.Replace(body, "0.00200000", "-1", 1),
		strings.Replace(body, `"input_tokens":712`, `"input_tokens":713`, 1),
		strings.Replace(body, `"total":1`, `"total":2`, 1),
		strings.Replace(body, `"id":7`, `"id":7,"inflight":true`, 1),
		strings.Replace(body, `"cache_read_tokens":0`, `"cache_read_tokens":1`, 1),
		strings.Replace(body, `"api_key_id":42`, `"api_key_id":43`, 1),
	} {
		client.Transport = sixonerTransport{t, ref, 200, bad}
		_, err := reader.reconcile(rows[0], true)
		require.ErrorIs(t, err, model.ErrStatementReview)
	}
	keyFile := filepath.Join(dir, "credential")
	require.NoError(t, os.WriteFile(keyFile, []byte("uak_fixture"), 0600))
	client.Transport = sixonerTransport{t, ref, 401, body}
	_, err = scanSixonerUsage(client, keyFile, 42, now.Unix(), 0, true)
	require.ErrorIs(t, err, errSixonerUnavailable)
	client.Transport = sixonerTransport{t, ref, 200, body}
	cursor, err := scanSixonerUsage(client, keyFile, 42, now.Unix(), 0, false)
	require.NoError(t, err)
	assert.Equal(t, rows[0].Id, cursor)
	assert.Equal(t, 9188, getUserQuota(t, 901))
	var wg sync.WaitGroup
	var errs [3]error
	start := make(chan struct{})
	for i := range errs {
		wg.Go(func() {
			<-start
			if i == 0 {
				errs[i] = processTextStatement(path)
				return
			}
			if i == 1 {
				_, errs[i] = scanSixonerUsage(client, keyFile, 42, now.Unix(), 0, true)
				return
			}
			_, errs[i] = reader.reconcile(rows[0], true)
		})
	}
	close(start)
	wg.Wait()
	for _, e := range errs {
		require.NoError(t, e)
	}
	require.NoError(t, db.AutoMigrate(&model.TextAdjustment{}))
	require.NoError(t, processTextStatement(path))
	require.NoError(t, os.WriteFile(path, []byte(header+strings.Replace(row, "0.002", "0.003", 1)), 0600))
	require.Error(t, processTextStatement(path))
	assert.Equal(t, 9100, getUserQuota(t, 901))
	assert.Equal(t, 9100, getTokenRemainQuota(t, 902))
	assert.EqualValues(t, 900, getChannelUsedQuota(t, 48))
	var logs []model.Log
	require.NoError(t, db.Order("id").Find(&logs).Error)
	require.Len(t, logs, 2)
	assert.Equal(t, 812, logs[0].Quota)
	assert.Equal(t, 88, logs[1].Quota)
	var receipts []model.TextAdjustment
	require.NoError(t, db.Find(&receipts).Error)
	require.Len(t, receipts, 1)
	assert.Equal(t, 88, receipts[0].Delta)
	_, err = reader.reconcile(rows[0], true)
	require.NoError(t, err)
	client.Transport = sixonerTransport{t, ref, 200, strings.Replace(body, "0.00200000", "0.00300000", 1)}
	_, err = reader.reconcile(rows[0], true)
	require.ErrorIs(t, err, model.ErrStatementReview)
	assert.Equal(t, 9100, getUserQuota(t, 901))
	pending, err := model.PendingSixonerLogs(now.Unix(), now.Unix(), 0)
	require.NoError(t, err)
	assert.Empty(t, pending)

	// Replaying a file whose cost agrees with the real-time settlement
	// must not add another consumption or debit.
	const ref2 = "0fbb8ab9-8a14-4a9b-b85a-8ae68bddf9db"
	same := logs[0]
	same.Id = 0
	same.UpstreamRequestId = ref2
	same.RequestId = "already-covered"
	same.Other = strings.ReplaceAll(same.Other, ref, ref2)
	require.NoError(t, db.Create(&same).Error)
	covered := strings.ReplaceAll(strings.Replace(row, "0.00200000", "0.00180400", 1), ref, ref2)
	require.NoError(t, os.WriteFile(path, []byte(header+covered), 0600))
	require.NoError(t, processTextStatement(path))
	require.NoError(t, processTextStatement(path))
	assert.Equal(t, 9100, getUserQuota(t, 901))
	assert.Equal(t, 9100, getTokenRemainQuota(t, 902))
	var noDebit model.TextAdjustment
	require.NoError(t, db.Where("provider_ref = ?", ref2).First(&noDebit).Error)
	assert.Zero(t, noDebit.Delta)
	var total int64
	require.NoError(t, db.Model(&model.Log{}).Count(&total).Error)
	assert.EqualValues(t, 3, total)
	t.Run("disconnected request", func(t *testing.T) {
		t.Setenv("DISCONNECT_BILLING_MODE", "apply")
		const dropped = "2c4143c9-3a17-41f0-b781-e5739f078f43"
		makeSale := func(ref string, channel int, modelName, tariff, purchase string, usage *dto.Usage) model.Log {
			t.Helper()
			ctx := newBillingTestContext(t)
			requestID := common.NewRequestId()
			ctx.Set(common.RequestIdKey, requestID)
			ri := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: channel}, OriginModelName: modelName, UsingGroup: "line", RelayFormat: types.RelayFormatGemini, StartTime: now, IsStream: true, StreamStatus: relaycommon.NewStreamStatus(), UserId: 901, TokenId: 902, TokenKey: "fixture", RequestId: requestID, ForcePreConsume: true,
				TieredBillingSnapshot: &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: tariff, ExprHash: billingexpr.ExprHashString(tariff), QuotaPerUnit: 500000, GroupRatio: .6}}
			ri.SetEstimatePromptTokens(700)
			ri.UserSetting.BillingPreference = "wallet_only"
			meter := &TextShadow{active: true, native: types.RelayFormatGemini, bundle: shadowBundle{Model: modelName, Customer: shadowSale{Status: "pending", OutputLimit: 30}}, prices: map[string]string{fmt.Sprintf("%d/%s", channel, modelName): purchase}}
			ctx.Set(shadowKey, meter)
			require.Nil(t, PreConsumeBilling(ctx, 100, ri))
			require.Nil(t, meter.Begin(ri, channel))
			CaptureUpstreamRequestID(ctx, http.Header{"X-Request-Id": {ref}})
			ri.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, nil)
			PostTextConsumeQuota(ctx, ri, usage, nil)
			var row model.Log
			require.NoError(t, db.Where("request_id = ?", requestID).First(&row).Error)
			require.NoError(t, db.Model(&row).Update("created_at", now.Unix()).Error)
			row.CreatedAt = now.Unix()
			return row
		}
		const purchase = `tier("base",p*2+c*10+cr*0.1)`
		sale := makeSale(dropped, 48, name, expr, purchase, nil)
		require.Zero(t, sale.Quota)
		require.Equal(t, 9100, getUserQuota(t, 901))
		require.Equal(t, 9100, getTokenRemainQuota(t, 902))
		require.True(t, gjson.Get(sale.Other, "admin_info.disconnect_receipt").Exists())
		matched := strings.ReplaceAll(strings.Replace(body, "0.00200000", "0.00180400", 1), ref, dropped)
		client.Transport = sixonerTransport{t, dropped, 200, matched}
		// 712 input and 38 output, capped at the original 30. Round once.
		want, err := reader.reconcile(sale, false)
		require.NoError(t, err)
		require.Equal(t, 776, want)
		require.Equal(t, 9100, getUserQuota(t, 901))
		for _, bad := range []string{
			strings.Replace(matched, "0.00180400", "0.01804000", 1),
			strings.Replace(matched, `"cache_read_tokens":0`, `"cache_read_tokens":1`, 1),
			strings.Replace(matched, `"total":1`, `"total":2`, 1),
			strings.Replace(matched, dropped, ref2, 1),
			strings.Replace(matched, `"api_key_id":42`, `"api_key_id":9`, 1),
			strings.Replace(matched, `"id":7`, `"id":7,"inflight":true`, 1),
			strings.NewReplacer("712", "912", "0.00180400", "0.00220400").Replace(matched),
		} {
			client.Transport = sixonerTransport{t, dropped, 200, bad}
			_, err = reader.reconcile(sale, true)
			require.ErrorIs(t, err, model.ErrStatementReview)
		}
		client.Transport = sixonerTransport{t, dropped, 200, matched}
		require.NoError(t, db.Model(&model.Token{}).Where("id = ?", 902).Update("remain_quota", 775).Error)
		_, err = reader.reconcile(sale, true)
		require.ErrorIs(t, err, model.ErrStatementReview)
		require.Equal(t, 9100, getUserQuota(t, 901))
		require.NoError(t, db.Model(&model.Token{}).Where("id = ?", 902).Update("remain_quota", 9100).Error)
		require.NoError(t, db.Model(&model.User{}).Where("id = ?", 901).Update("quota", 775).Error)
		_, err = reader.reconcile(sale, true)
		require.ErrorIs(t, err, model.ErrStatementReview)
		require.Equal(t, 9100, getTokenRemainQuota(t, 902))
		require.NoError(t, db.Model(&model.User{}).Where("id = ?", 901).Update("quota", 9100).Error)
		var concurrent sync.WaitGroup
		var failures [6]error
		var debits [6]int
		for i := range failures {
			concurrent.Go(func() { debits[i], failures[i] = reader.reconcile(sale, true) })
		}
		concurrent.Wait()
		assert.ElementsMatch(t, []int{776, 0, 0, 0, 0, 0}, debits[:])
		for _, e := range failures {
			require.NoError(t, e)
		}
		_, err = scanSixonerUsage(client, keyFile, 42, now.Unix(), 0, true)
		require.NoError(t, err)
		require.Equal(t, 8324, getUserQuota(t, 901))
		require.Equal(t, 8324, getTokenRemainQuota(t, 902))
		require.NoError(t, db.Model(&model.TextAdjustment{}).Where("original_log_id = ?", sale.Id).Count(&total).Error)
		assert.EqualValues(t, 1, total)
		require.NoError(t, db.Model(&model.Log{}).Where("quota = ?", 776).Count(&total).Error)
		assert.EqualValues(t, 1, total)
		// A partial initial settlement only leaves the difference, even when replayed.
		const partRef = "39e7d404-1d00-4a6e-b922-b47613149596"
		partial := makeSale(partRef, 48, name, expr, purchase, &dto.Usage{BillingUsage: dto.NewGeminiChatBillingUsage(&dto.GeminiUsageMetadata{PromptTokenCount: 712, CandidatesTokenCount: 10, TotalTokenCount: 722})})
		require.Equal(t, 686, partial.Quota)
		client.Transport = sixonerTransport{t, partRef, 200, strings.ReplaceAll(matched, dropped, partRef)}
		preview, err := reader.reconcile(partial, false)
		require.NoError(t, err)
		require.Equal(t, 90, preview)
		_, err = scanSixonerUsage(client, keyFile, 42, now.Unix(), 0, true)
		require.NoError(t, err)
		require.Equal(t, 7548, getUserQuota(t, 901))
		require.Equal(t, 7548, getTokenRemainQuota(t, 902))
		var paid model.TextAdjustment
		require.NoError(t, db.Where("original_log_id = ?", partial.Id).First(&paid).Error)
		assert.Equal(t, 90, paid.Delta)
		// Neither a refund nor a preview can be converted into a new debit.
		const refundRef = "13b33e05-93ef-4a16-b726-6c45b8b6a298"
		refunded := makeSale(refundRef, 48, name, expr, purchase, nil)
		require.NoError(t, db.Create(&model.Log{RequestId: refunded.RequestId, Type: model.LogTypeRefund, UserId: 901}).Error)
		client.Transport = sixonerTransport{t, refundRef, 200, strings.ReplaceAll(matched, dropped, refundRef)}
		_, err = reader.reconcile(refunded, true)
		require.ErrorIs(t, err, model.ErrStatementReview)
		require.NoError(t, os.Remove(scope))
		t.Setenv("DISCONNECT_BILLING_MODE", "preview")
		const previewRef = "0cc90489-b34c-4efe-98e0-5c4a15382fa7"
		previewRow := makeSale(previewRef, 48, name, expr, purchase, nil)
		client.Transport = sixonerTransport{t, previewRef, 200, strings.ReplaceAll(matched, dropped, previewRef)}
		delta, err := reader.reconcile(previewRow, false)
		require.NoError(t, err)
		assert.Equal(t, 776, delta)
		t.Setenv("DISCONNECT_BILLING_MODE", "apply")
		enable()
		_, err = reader.reconcile(previewRow, true)
		require.ErrorIs(t, err, model.ErrStatementReview)
		assert.Equal(t, 7548, getUserQuota(t, 901))
		assert.Equal(t, 7548, getTokenRemainQuota(t, 902))
		// Missing references, pre-feature sales and ambiguous references never qualify.
		missing := makeSale("", 48, name, expr, purchase, nil)
		assert.False(t, gjson.Get(missing.Other, "admin_info.disconnect_receipt").Exists())
		require.NoError(t, os.Remove(scope))
		t.Setenv("DISCONNECT_BILLING_MODE", "")
		const oldRef = "31a4145e-4eb4-4757-84fe-d1f4043ad122"
		oldSale := makeSale(oldRef, 48, name, expr, purchase, nil)
		t.Setenv("DISCONNECT_BILLING_MODE", "apply")
		enable()
		client.Transport = sixonerTransport{t, oldRef, 200, strings.ReplaceAll(matched, dropped, oldRef)}
		_, err = reader.reconcile(oldSale, true)
		require.ErrorIs(t, err, model.ErrStatementReview)
		const duplicateRef = "46a4145e-4eb4-4757-84fe-d1f4043ad122"
		duplicate := makeSale(duplicateRef, 48, name, expr, purchase, nil)
		makeSale(duplicateRef, 48, name, expr, purchase, nil)
		client.Transport = sixonerTransport{t, duplicateRef, 200, strings.ReplaceAll(matched, dropped, duplicateRef)}
		_, err = reader.reconcile(duplicate, true)
		require.ErrorIs(t, err, model.ErrStatementReview)
		assert.Equal(t, 7548, getUserQuota(t, 901))
		// Kumo's operator-normalized statement must be final and uncached.
		seedChannel(t, 15)
		const hydrogen = "gemini-4-hydrogen"
		textCatalog["line"].Models[hydrogen] = []textRoute{{Channel: 15}}
		const kumoRef = "a9506574-f0c7-4803-bc10-ad8bda8ebc97"
		kumo := makeSale(kumoRef, 15, hydrogen, `tier("standard",p*1.5+cr*0.075+ai*1.5+c*7.5)`, `tier("base",p*1.0125+c*5.0625+cr*0.050625)`, nil)
		require.Zero(t, kumo.Quota)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "procurement.json"), []byte(`{"15":{"origin":"https://kumoapi.com","unit":1}}`), 0600))
		csvPath := filepath.Join(dir, "kumo-15-final.csv")
		const kumoHeader = "request_id,model,input_tokens,output_tokens,actual_cost,cache_read_tokens,cache_write_tokens,finalized\n"
		const kumoRow = kumoRef + ",gemini-4-hydrogen,700,20,0.00081,0,0,true\n"
		for _, bad := range []string{strings.Replace(kumoRow, "true", "false", 1), strings.Replace(kumoRow, ",0,0,", ",2,0,", 1), strings.Replace(kumoRow, "0.00081", "0.001", 1), kumoRow + strings.Replace(kumoRow, "700", "701", 1)} {
			require.NoError(t, os.WriteFile(csvPath, []byte(kumoHeader+bad), 0600))
			require.Error(t, processTextStatement(csvPath))
		}
		assert.Equal(t, 7548, getUserQuota(t, 901))
		require.NoError(t, os.WriteFile(csvPath, []byte(kumoHeader+kumoRow+kumoRow), 0600))
		require.NoError(t, processTextStatement(csvPath))
		require.NoError(t, processTextStatement(csvPath))
		assert.Equal(t, 7188, getUserQuota(t, 901))
		assert.Equal(t, 7188, getTokenRemainQuota(t, 902))

	})
	t.Run("wallet fractions across keys", func(t *testing.T) {
		require.NoError(t, db.Create(&model.User{Id: 911, Username: "wallet-user", AffCode: "f911", Quota: 10000, Status: common.UserStatusEnabled}).Error)
		seedToken(t, 912, 911, "first-key", 10000)
		seedToken(t, 913, 911, "second-key", 10000)
		require.NoError(t, db.AutoMigrate(&model.TextFraction{}))
		seedChannel(t, 50)
		const tariff = `tier("base",p*0.1+c*0.5)`
		const modelName = "claude-haiku-5-5"
		textCatalog["line"].Models[modelName] = []textRoute{{Channel: 50}}
		start := getUserQuota(t, 911)
		for i, token := range []int{912, 912, 913} {
			ctx := newBillingTestContext(t)
			id := fmt.Sprintf("micro-%d", i)
			ctx.Set(common.RequestIdKey, id)
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 50}, OriginModelName: modelName, UsingGroup: "line", RelayFormat: types.RelayFormatClaude, StartTime: time.Now(), UserId: 911, TokenId: token, TokenKey: map[int]string{912: "first-key", 913: "second-key"}[token], RequestId: id, ForcePreConsume: true,
				TieredBillingSnapshot: &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: tariff, ExprHash: billingexpr.ExprHashString(tariff), QuotaPerUnit: 500000, GroupRatio: .7}}
			info.UserSetting.BillingPreference = "wallet_only"
			meter := &TextShadow{active: true, native: types.RelayFormatClaude, bundle: shadowBundle{Model: modelName, Customer: shadowSale{Status: "pending"}}, prices: map[string]string{"50/" + modelName: `tier("standard",p*0.05+c*0.25)`}}
			ctx.Set(shadowKey, meter)
			require.Nil(t, PreConsumeBilling(ctx, 100, info))
			require.Nil(t, meter.Begin(info, 50))
			usage := &dto.Usage{UsageSemantic: "anthropic", PromptTokens: 9, CompletionTokens: 1, TotalTokens: 10}
			PostTextConsumeQuota(ctx, info, usage, nil)
			PostTextConsumeQuota(ctx, info, usage, nil)
			var row model.Log
			require.NoError(t, db.Where("request_id = ?", id).First(&row).Error)
			require.Equal(t, "0.49", gjson.Get(row.Other, "fractional_quota").Str, row.Other)
			assert.Equal(t, 9, row.PromptTokens)
			assert.Equal(t, 1, row.CompletionTokens)
			assert.Equal(t, (i+1)/3, row.Quota)
			assert.Empty(t, meter.billingAlert(true).message)
			assert.EqualValues(t, row.Quota, gjson.Get(row.Other, "admin_info.customer_ledger.SettledQuota").Int())
		}
		require.NoError(t, db.AutoMigrate(&model.TextFraction{}))
		var wg sync.WaitGroup
		for range 4 {
			c := newBillingTestContext(t)
			c.Set(common.RequestIdKey, "micro-replay")
			wg.Go(func() {
				model.RecordConsumeLog(c, 911, model.RecordConsumeLogParams{TokenId: 912, ChannelId: 50, Other: model.NewLogOther(), FractionalQuota: "0.49", FractionalSettled: new(int)})
			})
		}
		wg.Wait()
		var entries []model.TextFraction
		require.NoError(t, db.Order("id").Find(&entries).Error)
		require.Len(t, entries, 4)
		assert.Equal(t, "0.47", entries[2].Remainder)
		assert.Equal(t, "0.96", entries[3].Remainder)
		assert.Equal(t, start-1, getUserQuota(t, 911))
		assert.Equal(t, start, getTokenRemainQuota(t, 912))
		assert.Equal(t, start-1, getTokenRemainQuota(t, 913))
		assert.EqualValues(t, 1, getChannelUsedQuota(t, 50))
		require.NoError(t, db.Model(&model.Log{}).Where("request_id LIKE ?", "micro-%").Count(&total).Error)
		assert.EqualValues(t, 4, total)

		for i, token := range []int{912, 913, 902} {
			c := newBillingTestContext(t)
			c.Set(common.RequestIdKey, fmt.Sprintf("parallel-%d", i))
			uid := 911
			if token == 902 {
				uid = 901
			}
			wg.Go(func() {
				model.RecordConsumeLog(c, uid, model.RecordConsumeLogParams{TokenId: token, ChannelId: 50, Other: model.NewLogOther(), FractionalQuota: "0.1", FractionalSettled: new(int)})
			})
		}
		wg.Wait()
		for uid, want := range map[int]string{901: "0.1", 911: "0.16"} {
			var last model.TextFraction
			require.NoError(t, db.Where("user_id = ?", uid).Last(&last).Error)
			assert.Equal(t, want, last.Remainder)
		}
		assert.Equal(t, start-2, getUserQuota(t, 911))
		assert.Equal(t, 2*start-2, getTokenRemainQuota(t, 912)+getTokenRemainQuota(t, 913))
		assert.EqualValues(t, 2, getChannelUsedQuota(t, 50))
	})

}

func TestRouteIncidentsAcrossGateways(t *testing.T) {
	srv := miniredis.RunT(t)
	nodes := billingTestNodes(t, srv.Addr())
	start := time.Unix(1800000000, 0)
	previous := 0
	for i, tc := range []struct {
		minute       int
		path         []string
		status, want int
	}{
		{0, []string{"48"}, 500, 0}, {4, []string{"48"}, 500, 0},
		{4, []string{"48"}, 0, 0}, {4, []string{"48"}, 0, 0}, {4, []string{"48"}, 0, 0},
		{5, []string{"48"}, 500, 0}, // First failure is outside the rolling window.
		{6, []string{"5", "48"}, 429, 1}, {7, []string{"48"}, 500, 0},
		{8, []string{"48"}, 0, 0}, {9, []string{"48"}, 0, 0},
		{10, []string{"48", "5"}, 0, 0}, {11, []string{"48"}, 0, 0},
		{20, []string{"48"}, 503, 0}, {21, []string{"48"}, 503, 1},
		{22, []string{"48"}, 0, 0}, {23, []string{"48"}, 0, 0}, {24, []string{"48"}, 0, 1},
		// A relapse during cooldown must not generate another alert or recovery.
		{25, []string{"48"}, 500, 0}, {25, []string{"48"}, 500, 0}, {25, []string{"48"}, 500, 0},
		{26, []string{"48"}, 0, 0}, {26, []string{"48"}, 0, 0}, {26, []string{"48"}, 0, 0},
		{36, []string{"48"}, 500, 0}, {36, []string{"48"}, 500, 0}, {36, []string{"48"}, 500, 1},
	} {
		srv.FastForward(time.Duration(tc.minute-previous) * time.Minute)
		previous = tc.minute
		srv.SetTime(start.Add(time.Duration(tc.minute) * time.Minute))
		n, err := recordRoute(t.Context(), nodes[i%2], "model", tc.path, tc.status)
		require.NoError(t, err)
		assert.Equal(t, tc.want, n)
	}
	messages, err := nodes[0].LRange(t.Context(), alertQueue, 0, -1).Result()
	require.NoError(t, err)
	require.Len(t, messages, 4)
	assert.Contains(t, messages[0], "HTTP 429")
	assert.Contains(t, messages[1], "7 / 13 次失败（53.8%）")
	assert.Contains(t, messages[2], "连续 3 次请求成功")
}

func TestIndependentImageGeneration(t *testing.T) {
	cacheServer := miniredis.RunT(t)
	nodes := billingTestNodes(t, cacheServer.Addr())
	setupIndependentSettlement(t)
	seedUser(t, 901, 500000)
	seedToken(t, 902, 901, "fixture", 500000)
	seedChannel(t, 37)
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	t.Setenv("TEXT_BILLING_SHADOW_DIR", dir)
	t.Setenv("TEXT_BILLING_INDEPENDENT_MODELS", "gpt-4o")
	t.Setenv("TEXT_BILLING_INDEPENDENT_CHAT_MODELS", "gpt-4o")
	const expr = `tier("base", p * 2 + c * 10)`
	data, err := common.Marshal(map[string]string{"37/gpt-4o": expr})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "purchase.json"), data, 0600))
	old := common.QuotaPerUnit
	t.Cleanup(func() { common.QuotaPerUnit = old })
	common.QuotaPerUnit = 500000
	settings := config.GlobalConfig.Get("billing_setting").(*billing_setting.BillingSetting)
	previous := *settings
	t.Cleanup(func() { *settings = previous })
	settings.BillingMode = map[string]string{"gpt-image-2.6-sunburst": billing_setting.BillingModeTieredExpr}
	const official = `p * 5 + cr * 1.25 + img * 8 + img_cr * 2 + c * 30`
	const floor = `(param("size") == "1024x1024" ? 28000 : param("size") == "2048x2048" ? 30000 : 40000)`
	const fixed = `(param("size") == "1024x1024" ? tier("1K",fixed(0.028)) : param("size") == "2048x2048" ? tier("2K",fixed(0.03)) : tier("other",fixed(0.04))) * image_count`
	const pricing = official + ` > ` + floor + ` * image_count ? tier("official", ` + official + `) : ` + fixed
	settings.BillingExpr = map[string]string{"gpt-image-2.6-sunburst": pricing}
	for _, tc := range []struct {
		size                string
		count, output, want int
	}{
		{"1024x1024", 1, 824, 7000}, {"1024x1024", 1, 1756, 13170}, {"2048x2048", 2, 0, 15000}, {"4096x4096", 2, 4000, 30000},
	} {
		snap := &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: pricing, ExprHash: billingexpr.ExprHashString(pricing), QuotaPerUnit: 500000, GroupRatio: 0.5}
		info := &relaycommon.RelayInfo{TieredBillingSnapshot: snap, BillingImageCount: &tc.count, BillingRequestInput: &billingexpr.RequestInput{Body: []byte(`{"size":"` + tc.size + `"}`)}}
		ok, charge, result := TryTieredSettle(info, billingexpr.TokenParams{C: float64(tc.output)})
		require.True(t, ok)
		require.NotNil(t, result)
		assert.Equal(t, tc.want, charge, tc.size)
	}
	var calls, primaryCalls, reported atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryCalls.Add(1)
		assert.Equal(t, "Bearer test-primary", r.Header.Get("Authorization"))
		_, err := io.Copy(io.Discard, r.Body)
		assert.NoError(t, err)
		if r.URL.Path == "/v1/images/edits" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer primary.Close()
	const pngData = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "POST", r.Method)
		if r.URL.Path == "/v1/images/edits" {
			assert.NoError(t, r.ParseMultipartForm(1<<20))
			assert.Equal(t, "1", r.FormValue("n"))
			assert.Equal(t, "4096x4096", r.FormValue("size"))
			for _, name := range []string{"image", "mask"} {
				f, h, err := r.FormFile(name)
				if !assert.NoError(t, err) {
					return
				}
				data, err := io.ReadAll(f)
				f.Close()
				assert.NoError(t, err)
				assert.Equal(t, "image/png", h.Header.Get("Content-Type"))
				assert.Equal(t, pngData, base64.StdEncoding.EncodeToString(data))
			}
			fmt.Fprintf(w, `{"data":[{"b64_json":"%s"}],"usage":{"input_tokens":1000,"output_tokens":1500,"input_tokens_details":{"image_tokens":800,"cached_tokens":100,"cached_tokens_details":{"image_tokens":100}}}}`, pngData)
			return
		}
		assert.Equal(t, "/v1/images/generations", r.URL.Path)
		assert.Equal(t, "Bearer test-supplier", r.Header.Get("Authorization"))
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, "gpt-image-2.6-sunburst", gjson.GetBytes(raw, "model").Str)
		assert.Equal(t, int64(1), gjson.GetBytes(raw, "n").Int())
		if n := reported.Load(); n > 0 {
			fmt.Fprintf(w, `{"data":[{"b64_json":"%s"}],"usage":{"input_tokens":100,"output_tokens":%d}}`, pngData, n)
			return
		}
		if gjson.GetBytes(raw, "prompt").Str == "empty" {
			fmt.Fprint(w, `{"data":[]}`)
			return
		}
		fmt.Fprintf(w, `{"data":[{"b64_json":"%s"}],"usage":{"usage_semantic":"estimated","input_tokens":74,"output_tokens":2720}}`, pngData)
	}))
	defer server.Close()
	catalog, cache := textCatalog, common.MemoryCacheEnabled
	t.Cleanup(func() { textCatalog, common.MemoryCacheEnabled = catalog, cache })
	common.MemoryCacheEnabled = true
	textCatalog = map[string]textCatalogGroup{"default": {Models: map[string][]textRoute{"gpt-4o": {{Channel: 37, Path: "/v1/responses"}}}, ImageGeneration: &imageToolRoute{Channel: 47, Group: "images", Model: "gpt-image-2.6-sunburst", Origin: server.URL}}}
	require.NoError(t, model.DB.Create(&model.Channel{Id: 47, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Key: "test-supplier", BaseURL: &server.URL, Name: "test-images", Group: "images", Models: "gpt-image-2.6-sunburst"}).Error)
	require.NoError(t, model.DB.AutoMigrate(&model.Ability{}))
	require.NoError(t, model.DB.Create(&model.Ability{ChannelId: 47, Group: "images", Model: "gpt-image-2.6-sunburst", Enabled: true}).Error)
	textCatalog["default"].ImageGeneration.Alternate = &imageToolRoute{Channel: 66, Group: "images", Model: "gpt-image-2.6-sunburst", Origin: primary.URL}
	priority := int64(20)
	require.NoError(t, model.DB.Create(&model.Channel{Id: 66, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Key: "test-primary", BaseURL: &primary.URL, Name: "primary-images", Group: "images", Models: "gpt-image-2.6-sunburst", Priority: &priority}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{ChannelId: 66, Group: "images", Model: "gpt-image-2.6-sunburst", Enabled: true}).Error)
	model.InitChannelCache()
	t.Cleanup(func() {
		model.DB.Where("channel_id IN ?", []int{47, 66}).Delete(&model.Ability{})
		model.DB.Delete(&model.Channel{}, []int{47, 66})
		model.InitChannelCache()
	})
	t.Run("image tool on group generation endpoint", func(t *testing.T) {
		const name = "gpt-image-2.6-sunburst"
		require.Equal(t, name, ImageGenerationModel("default"))
		assert.Empty(t, ImageGenerationModel("other"))
		for _, path := range []string{"/v1/images/generations", "/v1/images/edits", "/v1/chat/completions", "/v1/responses"} {
			c := newBillingTestContext(t)
			ch, group, err := SelectChannelForRequest(c, name, &RetryParam{Ctx: c, ModelName: name, TokenGroup: "default", RequestPath: path})
			if path != "/v1/images/generations" {
				require.NotNil(t, err)
				assert.Equal(t, 404, err.StatusCode)
				continue
			}
			require.Nil(t, err)
			require.NotNil(t, ch)
			assert.Equal(t, 66, ch.Id)
			g := textCatalog[group]
			g.Ratio = .5
			textCatalog[group] = g
			info := &relaycommon.RelayInfo{UsingGroup: group, OriginModelName: name, RelayMode: relayconstant.RelayModeImagesGenerations}
			var shadow *TextShadow
			require.NotNil(t, shadow.CheckRouteBilling(info, ch.Id))
			info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{ModelName: name, QuotaPerUnit: 500000, GroupRatio: .5, EstimatedBillingUnit: billingexpr.BillingUnitRequest}
			require.Nil(t, shadow.CheckRouteBilling(info, ch.Id))
			require.NotNil(t, shadow.CheckRouteBilling(info, 37))
			info.TieredBillingSnapshot.GroupRatio = 1
			require.NotNil(t, shadow.CheckRouteBilling(info, ch.Id))
			g.Ratio = 0
			textCatalog[group] = g
			assert.Equal(t, "default", group)
		}
	})
	t.Run("direct image retry", func(t *testing.T) {
		c := newBillingTestContext(t)
		rp := &RetryParam{Ctx: c, ModelName: "gpt-image-2.6-sunburst", TokenGroup: "images"}
		for i, id := range []int{66, 47} {
			ch, err := selectTextChannel(rp, "images", i)
			require.NoError(t, err)
			require.NotNil(t, ch)
			require.Equal(t, id, ch.Id)
			AppendUsedChannel(c, id)
			for _, code := range []int{422, 429, 503} {
				e := types.NewOpenAIError(fmt.Errorf("upstream"), types.ErrorCodeBadResponseStatusCode, code)
				assert.Equal(t, i == 0 && code != 422, ShouldRetryRelayError(c, e, 3), code)
			}
		}
		ch, err := selectTextChannel(rp, "images", 2)
		require.NoError(t, err)
		assert.Nil(t, ch)
	})
	const generateBody = `{"model":"gpt-4o","input":"fox","tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}},{"type":"image_generation","size":"1024x1024","quality":"low"}],"stream":true}`
	for _, tc := range []struct {
		name, body string
		format     types.RelayFormat
		allowed    bool
	}{
		{"other", `{"model":"gpt-4o","input":"fox","tools":[{"type":"image_generation"},{"type":"web_search"}]}`, types.RelayFormatOpenAIResponses, false},
		{"chat", `{"model":"gpt-4o","messages":[{"role":"user","content":"fox"}],"tools":[{"type":"image_generation"}]}`, types.RelayFormatOpenAI, false},
		{"edit", `{"model":"gpt-4o","input":[{"role":"user","content":[{"type":"input_text","text":"fox"},{"type":"input_image","image_url":"data:image/png;base64,` + pngData + `"}]}],"tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}},{"type":"image_generation","action":"edit","size":"4096x4096","input_image_mask":{"image_url":"data:image/png;base64,` + pngData + `"}}],"stream":true,"store":true}`, types.RelayFormatOpenAIResponses, true},
		{"image", generateBody, types.RelayFormatOpenAIResponses, true},
		{"topup", generateBody, types.RelayFormatOpenAIResponses, true},
		{"shortfall", generateBody, types.RelayFormatOpenAIResponses, true},
		{"short-write", generateBody, types.RelayFormatOpenAIResponses, true},
		{"incomplete", generateBody, types.RelayFormatOpenAIResponses, true},
		{"unverified", generateBody, types.RelayFormatOpenAIResponses, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newBillingTestContext(t)
			defer common.CleanupBodyStorage(c)
			path := "/v1/responses"
			mode := relayconstant.RelayModeResponses
			if tc.format == types.RelayFormatOpenAI {
				path = "/v1/chat/completions"
				mode = relayconstant.RelayModeChatCompletions
			}
			c.Set(common.RequestIdKey, tc.name)
			c.Request = httptest.NewRequest("POST", path, strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			calls.Store(0)
			primaryCalls.Store(0)
			reported.Store(0)
			switch tc.name {
			case "topup":
				reported.Store(2000)
			case "shortfall":
				reported.Store(80000)
			}
			initial := getUserQuota(t, 901)
			common.SetContextKey(c, constant.ContextKeyUserId, 901)
			common.SetContextKey(c, constant.ContextKeyTokenId, 902)
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
			split, err := SplitImageEdit(c, "gpt-4o")
			require.NoError(t, err)
			require.Equal(t, tc.name == "edit", split)
			if split {
				storage, err := common.GetBodyStorage(c)
				require.NoError(t, err)
				raw, err := storage.Bytes()
				require.NoError(t, err)
				tc.body = string(raw)
				assert.NotContains(t, tc.body, pngData)
				prev := common.RDB
				common.RDB = nodes[0]
				t.Cleanup(func() { common.RDB = prev })
			}
			meter := startBillingTestFormat(c, nodes[0], tc.format)
			require.NotNil(t, meter)
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 37}, OriginModelName: "gpt-4o", RelayFormat: tc.format, RelayMode: mode, StartTime: time.Now(),
				UsingGroup: "default", UserId: 901, TokenId: 902, TokenKey: "fixture", RequestId: tc.name, ForcePreConsume: true,
				TieredBillingSnapshot: &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), QuotaPerUnit: 500000, GroupRatio: 0.5},
			}
			info.PriceData.GroupRatioInfo.GroupRatio = 0.5
			info.UserSetting.BillingPreference = "wallet_only"
			rejection := meter.EnableSettlement(tc.format, info)
			if !tc.allowed {
				require.NotNil(t, rejection)
				assert.Equal(t, 400, rejection.StatusCode)
				return
			}
			require.Nil(t, rejection)
			require.Nil(t, PreConsumeBilling(c, 100, info))
			require.Nil(t, meter.Begin(info, 37))

			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr(tc.body, &req))
			require.NoError(t, PrepareImageTool(c, info, &req))
			assert.Equal(t, imageFunction, gjson.GetBytes(req.Tools, "1.name").Str)
			bridge := ResponsesImageBridge(c)
			const call = `{"type":"function_call","name":"starlace_generate_image","arguments":"{\"prompt\":\"fox\"}"}`
			stream := NewResponsesUsageAccumulator(info)
			for _, source := range []string{
				`{"type":"response.output_item.added","output_index":0,"item":` + call + `}`,
				`{"type":"response.function_call_arguments.delta","output_index":0,"delta":"fox"}`,
				`{"type":"response.output_item.done","output_index":0,"item":` + call + `}`,
				`{"type":"response.completed","response":{"status":"completed","output":[` + call + `],"usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120}}}`,
			} {
				raw := string(bridge.Rewrite(c, info, []byte(source), true))
				if strings.Contains(source, "arguments.delta") {
					assert.Empty(t, raw)
					assert.Zero(t, calls.Load())
					continue
				}
				assert.NotContains(t, raw, imageFunction)
				assert.Contains(t, raw, "image_generation_call")
				if !strings.Contains(source, "item.added") {
					require.Contains(t, raw, pngData)
				}
				var event dto.ResponsesStreamResponse
				require.NoError(t, common.UnmarshalJsonStr(raw, &event))
				stream.Observe(&event, []byte(raw))
				_, err := c.Writer.WriteString("data: " + raw + "\n\n")
				require.NoError(t, err)
			}
			if split || tc.name == "short-write" {
				// A large SSE result may exceed the diagnostic capture cap.
				_, err := c.Writer.WriteString(":" + strings.Repeat(" ", shadowMaxBytes) + "\n\n")
				require.NoError(t, err)
				require.True(t, meter.incomplete)
			}
			usage := stream.Finish()
			switch tc.name {
			case "short-write":
				meter.captureWrite(0, 1, io.ErrShortWrite)
			case "incomplete":
				info.StreamStatus = relaycommon.NewStreamStatus()
				info.StreamStatus.MarkIncomplete("length")
			case "unverified":
				info.ResponsesUsageEstimated = true
			}
			PostTextConsumeQuota(c, info, usage, nil)
			meter.End(true)
			meter.Finish(c, info)
			if tc.name == "image" || split || reported.Load() > 0 {
				assert.Empty(t, meter.bundle.Customer.Review)
				assert.Empty(t, meter.billingAlert(true).message)
			} else {
				assert.NotEmpty(t, meter.bundle.Customer.Review)
				assert.NotEmpty(t, meter.billingAlert(false).message)
				return
			}
			assert.Equal(t, int32(1), calls.Load())
			assert.Equal(t, int32(1), primaryCalls.Load())
			assert.Equal(t, []int{66, 47}, bridge.attempts)
			want := 100 + 7000
			price := 28.0
			if reported.Load() > 0 {
				invoice := 100 + 125 + int(reported.Load())*30/4
				want = invoice
				if tc.name == "shortfall" {
					want = 7100
					assert.Equal(t, invoice-want, bridge.shortfall)
				}
				price = 0.5 + float64(reported.Load())*0.03
			}
			if split {
				// 200 text, 700 uncached and 100 cached image inputs, 1500 outputs.
				want = 100 + 12950
				price = 51.8
				retry := func(token int) error {
					ctx := newBillingTestContext(t)
					defer common.CleanupBodyStorage(ctx)
					common.SetContextKey(ctx, constant.ContextKeyUserId, 901)
					common.SetContextKey(ctx, constant.ContextKeyTokenId, token)
					common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "default")
					ctx.Request = httptest.NewRequest("POST", path, strings.NewReader(`{"tools":[{"type":"image_generation","action":"edit"}],"input":[{"type":"image_generation_call","id":"`+bridge.itemID+`"}]}`))
					_, err := SplitImageEdit(ctx, "gpt-4o")
					return err
				}
				assert.NoError(t, retry(902))
				assert.Error(t, retry(903))
				cacheServer.FastForward(11 * time.Minute)
				assert.Error(t, retry(902))
			}
			assert.Equal(t, initial-want, getUserQuota(t, 901))
			assert.Equal(t, initial-want, getTokenRemainQuota(t, 902))
			var log model.Log
			require.NoError(t, model.LOG_DB.Where("request_id = ?", tc.name).First(&log).Error)
			assert.Equal(t, want, log.Quota)
			assert.Equal(t, int64(want-100+bridge.shortfall), gjson.Get(log.Other, "admin_info.image_generation.quota").Int())
			assert.JSONEq(t, fmt.Sprintf(`[{"name":"image_generation","count":1,"price":%g}]`, price), gjson.Get(log.Other, "tool_surcharges").Raw)
		})
	}
	for _, tc := range []struct {
		name          string
		balance       int
		expectedCalls int32
	}{
		{"empty", 100000, 1}, {"insufficient", 1000, 0}, {"wallet4k", 117965, 0}, {"token4k", 200000, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls.Store(0)
			id := tc.balance + 10
			require.NoError(t, model.DB.Create(&model.User{Id: id, AffCode: tc.name, Username: tc.name, Quota: tc.balance, Status: common.UserStatusEnabled}).Error)
			limit := tc.balance
			if tc.name == "token4k" {
				limit = 117965
			}
			seedToken(t, id, id, tc.name, limit)
			primaryCalls.Store(0)
			c := newBillingTestContext(t)
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 37}, OriginModelName: "gpt-4o", UsingGroup: "default", UserId: id, TokenId: id, TokenKey: tc.name, ForcePreConsume: true, RequestId: tc.name}
			info.PriceData.GroupRatioInfo.GroupRatio = 0.5
			info.UserSetting.BillingPreference = "wallet_only"
			require.Nil(t, PreConsumeBilling(c, 100, info))
			req := dto.OpenAIResponsesRequest{Tools: []byte(`[{"type":"image_generation"}]`), ToolChoice: []byte(`{"type":"image_generation"}`)}
			if strings.HasSuffix(tc.name, "4k") {
				req.Tools = []byte(`[{"type":"image_generation","size":"4096x4096","action":"edit"}]`)
				c.Set(editInputKey, &editInput{images: []string{"data:image/png;base64," + pngData}})
			}
			require.NoError(t, PrepareImageTool(c, info, &req))
			assert.Equal(t, imageFunction, gjson.GetBytes(req.ToolChoice, "name").Str)
			raw := fmt.Sprintf(`{"status":"completed","output":[{"type":"function_call","name":"starlace_generate_image","arguments":"{\"prompt\":\"%s\"}"}]}`, tc.name)
			out := ResponsesImageBridge(c).Rewrite(c, info, []byte(raw), false)
			assert.Equal(t, "failed", gjson.GetBytes(out, "status").Str)
			assert.Equal(t, tc.expectedCalls, calls.Load())
			assert.Equal(t, tc.expectedCalls, primaryCalls.Load())
			require.NoError(t, info.Billing.Settle(100))
			assert.Equal(t, tc.balance-100, getUserQuota(t, id))
			assert.Equal(t, limit-100, getTokenRemainQuota(t, id))
		})
	}
}

func TestImageOutputEstimates(t *testing.T) {
	for _, tc := range []struct {
		semantic, size, quality string
		count                   int
		want                    float64
	}{
		{"estimated", "1024x1024", "low", 1, 824},
		{"estimated", "1024x1024", "medium", 1, 1449},
		{"estimated", "1024x1024", "high", 2, 3512},
		{"estimated", "1024x1024", "auto", 1, 2720},
		{"estimated", "4096x4096", "high", 1, 2720},
		{"", "1024x1024", "low", 1, 2720},
	} {
		tokens := billingexpr.TokenParams{C: 2720, ImgO: 2720}
		estimateImageOutput(&tokens, "gpt-image-2.6-sunburst", tc.semantic, tc.size, tc.quality, tc.count)
		assert.Equal(t, tc.want, tokens.C, tc)
		assert.Equal(t, tc.want, tokens.ImgO, tc)
	}
}

func TestPlaygroundImageRequest(t *testing.T) {
	old := textCatalog
	t.Cleanup(func() { textCatalog = old })
	textCatalog = map[string]textCatalogGroup{"line": {ImageGeneration: &imageToolRoute{Channel: 47}, Models: map[string][]textRoute{"gpt-test": {{Channel: 26, Path: "/v1/responses", TextOnly: true, Streaming: true}}, "gpt-other": {{Path: "/v1/chat/completions"}}}}}
	const png = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	for _, size := range []string{"", "1024x1024", "1536x1024", "1024x1536", "4096x4096", "0x0"} {
		t.Run("canvas "+size, func(t *testing.T) {
			c := newBillingTestContext(t)
			defer common.CleanupBodyStorage(c)
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "line")
			data, err := common.Marshal(gin.H{"prompt": "fox", "size": size, "enhance": false})
			require.NoError(t, err)
			c.Request = httptest.NewRequest("POST", "/pg/responses", strings.NewReader(string(data)))
			c.Request.Header.Set("Content-Type", "application/json")
			err = PreparePlaygroundImage(c, "gpt-test")
			if size == "4096x4096" || size == "0x0" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			raw, err := io.ReadAll(c.Request.Body)
			require.NoError(t, err)
			want := size
			if want == "" {
				want = "1024x1024"
			}
			assert.Equal(t, want, gjson.GetBytes(raw, "tools.0.size").Str)
			assert.Equal(t, "high", gjson.GetBytes(raw, "tools.0.quality").Str)
			assert.Contains(t, gjson.GetBytes(raw, "instructions").Str, "verbatim")
		})
	}
	for _, tc := range []struct{ name, group, model, src, quality, action string }{
		{"generate", "line", "gpt-test", "", "low", "generate"},
		{"conversation", "line", "gpt-test", png, "medium", "auto"},
		{"edit", "line", "gpt-test", png, "high", "edit"},
		{"wrong line", "other", "gpt-test", "", "low", ""},
		{"chat only", "line", "gpt-other", "", "low", ""},
		{"remote URL", "line", "gpt-test", "https://example.com/image", "low", ""},
		{"malformed", "line", "gpt-test", "data:image/png;base64,YQ==", "low", ""},
		{"unknown quality", "line", "gpt-test", "", "bad", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newBillingTestContext(t)
			defer common.CleanupBodyStorage(c)
			common.SetContextKey(c, constant.ContextKeyUsingGroup, tc.group)
			data, err := common.Marshal(gin.H{"chat": tc.name == "conversation", "maxOutputTokens": 200, "temperature": 0, "search": true, "history": []gin.H{{"role": "user", "content": "previous"}}, "model": tc.model, "prompt": "fox", "image": tc.src, "quality": tc.quality, "store": true, "n": 50, "tools": []string{"other"}})
			require.NoError(t, err)
			c.Request = httptest.NewRequest("POST", "/pg/responses", strings.NewReader(string(data)))
			c.Request.Header.Set("Content-Type", "application/json")
			err = PreparePlaygroundImage(c, tc.model)
			if tc.action == "" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, []int{26}, textRouteIDs(c, tc.group, tc.model))
			raw, err := io.ReadAll(c.Request.Body)
			require.NoError(t, err)
			assert.NotContains(t, string(raw), "base64")
			assert.Equal(t, tc.action, gjson.GetBytes(raw, "tools.0.action").Str)
			assert.Equal(t, tc.quality, gjson.GetBytes(raw, "tools.0.quality").Str)
			assert.Contains(t, gjson.GetBytes(raw, "instructions").Str, "expand brief prompts")
			assert.Contains(t, gjson.GetBytes(raw, "instructions").Str, "only the requested changes")
			assert.False(t, gjson.GetBytes(raw, "store").Bool())
			assert.False(t, gjson.GetBytes(raw, "tools.0.n").Exists())
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.Unmarshal(raw, &req))
			info := &relaycommon.RelayInfo{UsingGroup: tc.group, OriginModelName: tc.model}
			require.NoError(t, PrepareImageTool(c, info, &req))
			bridge := ResponsesImageBridge(c)
			require.NotNil(t, bridge)
			assert.Equal(t, tc.action != "generate", bridge.edit != nil)
			if tc.name == "conversation" {
				assert.Equal(t, "auto", gjson.ParseBytes(req.ToolChoice).Str)
				assert.Equal(t, "previous", gjson.GetBytes(raw, "input.0.content").Str)
				assert.JSONEq(t, `["generate","edit"]`, gjson.GetBytes(req.Tools, "0.parameters.properties.action.enum").Raw)
				assert.Equal(t, "web_search", gjson.GetBytes(req.Tools, "1.type").Str)
				require.NotNil(t, req.MaxOutputTokens)
				assert.EqualValues(t, 200, *req.MaxOutputTokens)
				require.NotNil(t, req.Temperature)
				assert.Zero(t, *req.Temperature)
				bridge.output(c, info, gjson.Parse(`{"arguments":{"prompt":"test","action":"invalid"}}`), 0, true)
				assert.Equal(t, "invalid image action", bridge.failure)
			} else {
				assert.Equal(t, imageFunction, gjson.GetBytes(req.ToolChoice, "name").Str)
				assert.NotContains(t, string(raw), "previous")
			}
		})
	}
}

func TestSixonerGPTDisconnect(t *testing.T) {
	nodes := billingTestNodes(t, miniredis.RunT(t).Addr())
	setupIndependentSettlement(t)
	seedUser(t, 901, 10000)
	seedToken(t, 902, 901, "fixture", 10000)
	seedChannel(t, 26)
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	t.Setenv("TEXT_BILLING_SHADOW_DIR", dir)
	t.Setenv("TEXT_BILLING_INDEPENDENT_MODELS", "gpt-4o")
	const expr = `tier("base", p * 2 + c * 10 + cr * 1)`
	data, err := common.Marshal(map[string]string{"26/gpt-4o": `tier("base",p * 0.18 + c * 0.9 + cr * 0.009)`})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "purchase.json"), data, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "procurement.json"), []byte(`{"26":{"origin":"https://sixoner.ai","unit":1}}`), 0600))
	const ref = "11111111-2222-4333-8444-555555555526"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sub := nodes[1].Subscribe(ctx, sixonerGPTChannel)
	defer sub.Close()
	_, err = sub.Receive(ctx)
	require.NoError(t, err)
	c := newBillingTestContext(t)
	c.Set(common.RequestIdKey, "disconnect-26")
	c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"gpt-4o","input":"hello","stream":true}`))
	c.Request.Header.Set("Content-Type", "application/json")
	meter := startBillingTestNode(c, nodes[0])
	require.NotNil(t, meter)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 26, ChannelBaseUrl: "https://sixoner.ai"}, OriginModelName: "gpt-4o", IsStream: true,
		RelayFormat: types.RelayFormatOpenAIResponses, StartTime: time.Now(), StreamStatus: relaycommon.NewStreamStatus(),
		UserId: 901, TokenId: 902, TokenKey: "fixture", RequestId: "disconnect-26", ForcePreConsume: true,
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), QuotaPerUnit: 1e6, GroupRatio: 1}}
	info.UserSetting.BillingPreference = "wallet_only"
	require.Nil(t, meter.EnableSettlement(info.RelayFormat, info))
	require.Nil(t, PreConsumeBilling(c, 100, info))
	require.Nil(t, meter.Begin(info, 26))
	p := &meter.bundle.Attempts[0]
	p.UpstreamRequestID, p.RequestIDHeader = ref, "X-Request-Id"
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, context.Canceled)
	info.ResponsesUsageEstimated = true
	gone, stop := context.WithCancel(c.Request.Context())
	stop()
	c.Request = c.Request.WithContext(gone)
	raw := fmt.Sprintf(`{"code":0,"data":{"total":1,"items":[{"id":19,"api_key_id":19985,"model":"gpt-4o","response_request_id":"%s","created_at":"%s","input_tokens":72,"output_tokens":664,"cache_read_tokens":0,"cache_creation_tokens":0,"billing_mode":"token","billing_type":0,"actual_cost":0.00061056}]}}`, ref, time.Now().Format(time.RFC3339))
	done := make(chan struct{})
	go func() {
		defer close(done)
		msg, err := sub.ReceiveMessage(ctx)
		var q sixonerQuery
		if !assert.NoError(t, err) || !assert.NoError(t, common.UnmarshalJsonStr(msg.Payload, &q)) {
			return
		}
		reader := sixonerReader{&http.Client{Transport: sixonerTransport{t, ref, 200, raw}}, sixonerGPTKeyID, "uak_fixture"}
		reader.replyGPT(nodes[1], q)
	}()
	for range 2 {
		PostTextConsumeQuota(c, info, &dto.Usage{PromptTokens: 54, CompletionTokens: 676, TotalTokens: 730}, nil)
	}
	<-done
	meter.End(true)
	meter.Finish(c, info)
	common.CleanupBodyStorage(c)
	require.Equal(t, "verified", p.SixonerCheck)
	assert.Empty(t, meter.billingAlert(false).message)
	assert.Equal(t, 10000-6784, getUserQuota(t, 901))
	assert.Equal(t, 10000-6784, getTokenRemainQuota(t, 902))
	assert.EqualValues(t, 6784, getChannelUsedQuota(t, 26))
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("request_id = ?", info.RequestId).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Equal(t, 72, logs[0].PromptTokens)
	assert.Equal(t, 664, logs[0].CompletionTokens)
	assert.Equal(t, 6784, logs[0].Quota)
	assert.Equal(t, 0.00061056, gjson.Get(logs[0].Other, "admin_info.purchase_attempts.0.CostCNY").Float())
}

func TestSixonerGPTValidation(t *testing.T) {
	start := time.Now()
	const price = `tier("base", p * 2 + c * 10 + cr * 1)`
	base := sixonerUsage{ID: 42, KeyID: 19985, ResponseID: "ref", Model: "gpt", Input: common.GetPointer(10), Output: common.GetPointer(2), Read: common.GetPointer(5), Write: common.GetPointer(0), Actual: common.RawMessage("0.000045"), BillingMode: "token", BillingType: common.GetPointer(0), Created: start}
	for _, tc := range []struct {
		name   string
		change func(*sixonerUsage)
		want   int
	}{
		{"exclusive", func(r *sixonerUsage) {}, 15},
		{"inclusive", func(r *sixonerUsage) { r.Actual = common.RawMessage("0.000035") }, 10},
		{"mismatch", func(r *sixonerUsage) { r.Actual = common.RawMessage("0.000055") }, 0},
		{"wrong key", func(r *sixonerUsage) { r.KeyID++ }, 0},
		{"wrong ref", func(r *sixonerUsage) { r.ResponseID = "other" }, 0},
		{"stale", func(r *sixonerUsage) { r.Created = start.Add(-time.Hour) }, 0},
		{"inflight", func(r *sixonerUsage) { r.Inflight = true }, 0},
		{"missing", func(r *sixonerUsage) { r.Output = nil }, 0},
		{"wrong model", func(r *sixonerUsage) { r.Model = "other" }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := base
			tc.change(&row)
			p := shadowPurchase{Channel: 26, UpstreamRequestID: "ref", Usage: &shadowUsage{Estimated: true, Input: 1}, SixonerCheck: "invalid_statement"}
			p.applySixonerGPT(row, "gpt", start, price)
			if tc.want > 0 {
				require.Equal(t, tc.want, p.Usage.Input)
				assert.Equal(t, 5, p.Usage.Read)
				assert.False(t, p.Usage.Estimated)
				return
			}
			assert.True(t, p.Usage.Estimated)
			assert.Nil(t, p.CostCNY)
			meter := TextShadow{active: true, bundle: shadowBundle{Model: "gpt", Attempts: []shadowPurchase{p}, Customer: shadowSale{Status: "settled", SettledQuota: common.GetPointer(100)}}}
			assert.Contains(t, meter.billingAlert(false).message, "断流账单自动核对失败")
		})
	}
}

func TestDirectImageReservation(t *testing.T) {
	setupIndependentSettlement(t)
	const name = "gpt-image-2.6-sunburst"
	const expr = `c * 30 + img * 8 > 40000 * image_count ? tier("actual",c * 30 + img * 8) : tier("floor",fixed(0.04))*image_count`
	old := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = old })
	seedChannel(t, 47)
	for i, tc := range []struct {
		name                                            string
		wallet, limit, count, held, output, want, short int
		edit, stream, blocked                           bool
	}{
		{"stream batch partial refund", 100000, 100000, 2, 63360, 4224, 31680, 0, false, true, false},
		{"edit wallet blocked", 117965, 200000, 1, 0, 0, 0, 0, true, false, true},
		{"edit token blocked", 200000, 117965, 1, 0, 0, 0, 0, true, true, true},
		{"batch blocked", 50000, 50000, 2, 0, 0, 0, 0, false, false, true},
		{"edit refund", 200000, 200000, 1, 134912, 16896, 126720, 0, true, false, false},
		{"stream shortfall", 32000, 32000, 1, 31680, 5000, 31680, 5820, false, true, false},
		{"token shortfall", 60000, 32000, 1, 31680, 5000, 31680, 5820, false, false, false},
		{"funded topup", 60000, 60000, 1, 31680, 5000, 37500, 0, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := 8500 + i
			key := fmt.Sprintf("direct%d", id)
			require.NoError(t, model.DB.Create(&model.User{Id: id, Username: key, AffCode: key, Quota: tc.wallet, Status: common.UserStatusEnabled}).Error)
			seedToken(t, id, id, key, tc.limit)
			c := newBillingTestContext(t)
			c.Set(common.RequestIdKey, key)
			req := &dto.ImageRequest{Model: name, Size: "2048x2048", N: common.GetPointer(uint(tc.count))}
			path := "/v1/images/generations"
			mode := relayconstant.RelayModeImagesGenerations
			if tc.edit {
				path = "/v1/images/edits"
				mode = relayconstant.RelayModeImagesEdits
				req.Size = "4096x4096"
				req.Images = []byte(`[{"image_url":"fixture"}]`)
			}
			c.Request = httptest.NewRequest("POST", path, nil)
			info := &relaycommon.RelayInfo{Request: req, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 47}, OriginModelName: name, RelayFormat: types.RelayFormatOpenAIImage, RelayMode: mode, StartTime: time.Now(), IsStream: tc.stream, UserId: id, TokenId: id, TokenKey: key, UsingGroup: "default", RequestId: key, TieredBillingSnapshot: &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), QuotaPerUnit: 500000, GroupRatio: 0.5, EstimatedImageCount: &tc.count}}
			info.PriceData.GroupRatioInfo.GroupRatio = 0.5
			info.UserSetting.BillingPreference = "wallet_only"
			require.Nil(t, PreConsumeBilling(c, 10000, info))
			if tc.count > 1 {
				// The first channel failed after reserving one image. A
				// second attempt raises the target, never adds a second bill.
				require.Nil(t, PrepareImageBillingForRequest(c, info, 1, req))
				require.Equal(t, 31680, info.Billing.GetPreConsumedQuota())
			}
			err := PrepareImageBillingForRequest(c, info, tc.count, req)
			if tc.blocked {
				require.NotNil(t, err)
				assert.Equal(t, 403, err.StatusCode)
				require.NoError(t, info.Billing.Settle(0))
			} else {
				require.Nil(t, err)
				require.Nil(t, PrepareImageBillingForRequest(c, info, tc.count, req))
				assert.Equal(t, tc.held, info.Billing.GetPreConsumedQuota())
				assert.Equal(t, tc.wallet-tc.held, getUserQuota(t, id))
				assert.Equal(t, tc.limit-tc.held, getTokenRemainQuota(t, id))
				info.UpdateImageCount(1)
				PostTextConsumeQuota(c, info, &dto.Usage{PromptTokens: 1, CompletionTokens: tc.output, TotalTokens: 1 + tc.output}, nil)
				var log model.Log
				require.NoError(t, model.LOG_DB.Where("request_id = ?", key).First(&log).Error)
				assert.Equal(t, tc.want, log.Quota)
				assert.Equal(t, int64(tc.short), gjson.Get(log.Other, "admin_info.image_reservation.invoice_shortfall").Int())
			}
			assert.Equal(t, tc.wallet-tc.want, getUserQuota(t, id))
			assert.Equal(t, tc.limit-tc.want, getTokenRemainQuota(t, id))
		})
	}
}

func TestImageRequestDigest(t *testing.T) {
	const body = `{"tools":[{"type":"image_generation","n":1}],"input":["photo","draw"],"seed":9007199254740992}`
	digest := imageRequestDigest([]byte(body))
	assert.Equal(t, digest, imageRequestDigest([]byte(`{"seed":9007199254740992, "input":["photo","draw"], "tools":[{"n":1, "type":"image_generation"}]}`)))
	for _, change := range [][2]string{{"9007199254740992", "9007199254740993"}, {"photo", "other"}, {"draw", "edit"}, {`"photo","draw"`, `"draw","photo"`}, {`"n":1`, `"n":2`}} {
		assert.NotEqual(t, digest, imageRequestDigest([]byte(strings.Replace(body, change[0], change[1], 1))))
	}
	assert.NotEqual(t, imageRequestDigest([]byte(`{"a":1,"a":2}`)), imageRequestDigest([]byte(`{"a":2,"a":1}`)))
}

func TestImageRecovery(t *testing.T) {
	const pngData = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	png, err := base64.StdEncoding.DecodeString(pngData)
	require.NoError(t, err)
	mr := miniredis.RunT(t)
	nodes := billingTestNodes(t, mr.Addr())
	prior := recovery
	t.Cleanup(func() { recovery = prior })
	var objects sync.Map
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		assert.NotEmpty(t, req.Header.Get("Authorization"))
		switch req.Method {
		case "PUT":
			raw, e := io.ReadAll(req.Body)
			assert.NoError(t, e)
			assert.NotContains(t, string(raw), string(png))
			objects.Store(req.URL.Path, raw)
		case "GET":
			data, ok := objects.Load(req.URL.Path)
			if !ok {
				w.WriteHeader(404)
				return
			}
			w.Write(data.([]byte))
		case "DELETE":
			objects.Delete(req.URL.Path)
		}
	}))
	defer server.Close()
	recovery = &recoveryStore{base: server.URL + "/", cache: nodes[0], client: server.Client()}
	request := func() (*gin.Context, *httptest.ResponseRecorder) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"store":false,"input":"draw"}`))
		c.Request.Header.Set("X-Client-Request-Id", "same")
		return c, w
	}
	info := &relaycommon.RelayInfo{UserId: 2, TokenId: 3, OriginModelName: "gpt-test", RequestId: "original", IsStream: true, Request: &dto.OpenAIResponsesRequest{Tools: []byte(`[{"type":"image_generation"}]`)}}
	c, _ := request()
	finish, handled := BeginImageRecovery(c, info, nil)
	require.False(t, handled)
	require.NotNil(t, finish)
	r := currentRecovery(c)
	CaptureImages(c, []byte(fmt.Sprintf(`{"data":[{"b64_json":"%s"}]}`, pngData)))
	require.Empty(t, r.images)
	require.Error(t, r.save())
	finish()
	assert.False(t, mr.Exists(r.index))
	blocked, response := request()
	_, handled = BeginImageRecovery(blocked, info, nil)
	require.True(t, handled)
	assert.Equal(t, http.StatusConflict, response.Code)
	assert.False(t, mr.Exists(recoveryQueue))
	mr.FastForward(recoveryTTL)
	recovery.saveOutputs = true
	c, _ = request()
	finish, handled = BeginImageRecovery(c, info, nil)
	require.False(t, handled)
	r = currentRecovery(c)
	r.record.ItemID = "ig_test"
	r.generated = true
	r.images = []string{pngData}
	require.NoError(t, r.save())
	require.Equal(t, int64(600), r.record.Expires-r.record.Created)
	finish()
	recovery.cache = nodes[1]
	info.RequestId = "retry"
	retry, w := request()
	retry.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{ "input":"draw", "store":false }`))
	retry.Request.Header.Set("X-Client-Request-Id", "same")
	_, handled = BeginImageRecovery(retry, info, nil)
	require.True(t, handled)
	assert.Equal(t, 200, w.Code)
	assert.Contains(t, w.Body.String(), pngData)
	assert.Contains(t, w.Body.String(), "response.completed")
	assert.Contains(t, w.Body.String(), fmt.Sprintf(`"created_at":%d`, r.record.Created))
	info.TokenId++
	other, _ := request()
	stop, handled := BeginImageRecovery(other, info, nil)
	require.False(t, handled)
	require.NotNil(t, stop)
	stop()
	download := func(uid int) *httptest.ResponseRecorder {
		c, w := request()
		c.Request = httptest.NewRequest("GET", "/api/log/self/images/original?index=0", nil)
		c.Params = gin.Params{{Key: "request", Value: "original"}}
		c.Set("id", uid)
		DownloadRecoveredImage(c)
		c.Writer.WriteHeaderNow()
		return w
	}
	assert.Equal(t, 404, download(99).Code)
	assert.Equal(t, png, download(2).Body.Bytes())
	info.Request = &dto.ImageRequest{}
	info.IsStream = false
	info.OriginModelName = "gpt-image-2"
	info.RequestId = "direct"
	direct, _ := request()
	finish, handled = BeginImageRecovery(direct, info, nil)
	require.False(t, handled)
	CaptureImages(direct, []byte(fmt.Sprintf(`{"data":[{"b64_json":"%s"},{"revised_prompt":"skip"},{"b64_json":"%s"}]}`, pngData, pngData)))
	directRecord := currentRecovery(direct)
	require.NoError(t, directRecord.save())
	finish()
	again, result := request()
	_, handled = BeginImageRecovery(again, info, nil)
	require.True(t, handled)
	assert.Equal(t, "true", result.Header().Get("X-Image-Replayed"))
	assert.Len(t, gjson.Get(result.Body.String(), "data").Array(), 2)
	assert.NotContains(t, result.Body.String(), "revised_prompt")
	assert.Equal(t, directRecord.record.Created, gjson.Get(result.Body.String(), "created").Int())
	mr.FastForward(9*time.Minute + 59*time.Second)
	assert.Equal(t, png, download(2).Body.Bytes())
	mr.FastForward(time.Second)
	assert.False(t, mr.Exists(r.claim))
	assert.False(t, mr.Exists(directRecord.claim))
	assert.Equal(t, 404, download(2).Code)
	for _, k := range append(r.record.Objects, directRecord.record.Objects...) {
		require.NoError(t, nodes[0].ZAdd(context.Background(), recoveryQueue, &redis.Z{Score: 1, Member: k}).Err())
	}
	recovery.cleanup()
	assert.Equal(t, "0", nodes[0].Get(context.Background(), "image:bytes").Val())
	objects.Range(func(k, v any) bool { t.Error("expired image still stored"); return false })
}

func TestDisconnectBurstAcrossGenerations(t *testing.T) {
	server := miniredis.RunT(t)
	nodes := billingTestNodes(t, server.Addr())
	ctx := t.Context()
	a := textAlert{disconnect: 37, message: "individual", sale: "sale"}
	assert.Equal(t, a, a.disconnectNotice(ctx, nodes[0]))
	require.NoError(t, nodes[0].Set(ctx, digestPrefix+":alive", 1, 12*time.Minute).Err())
	for i := range 9 {
		a.sale = fmt.Sprintf("sale-%d", i)
		assert.Empty(t, a.disconnectNotice(ctx, nodes[i%2]).message)
	}
	assert.Empty(t, a.disconnectNotice(ctx, nodes[1]).message)
	a.sale = "tenth"
	assert.Contains(t, a.disconnectNotice(ctx, nodes[0]).message, "至少 10 笔")
	a.disconnect = 8
	assert.Empty(t, a.disconnectNotice(ctx, nodes[1]).message)
	server.FastForward(13 * time.Minute)
	assert.Equal(t, a, a.disconnectNotice(ctx, nodes[0]))
}

func TestDisconnectDigestPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires isolated TEST_POSTGRES_DSN")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	defer conn.Close()
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Exec("CREATE SCHEMA disconnect_digest").Error)
	require.NoError(t, tx.Exec("SET LOCAL search_path TO disconnect_digest").Error)
	require.NoError(t, tx.AutoMigrate(&model.Log{}))
	logs, cache, enabled := model.LOG_DB, common.RDB, common.RedisEnabled
	t.Cleanup(func() { model.LOG_DB, common.RDB, common.RedisEnabled = logs, cache, enabled })
	model.LOG_DB, common.RDB, common.RedisEnabled = tx, billingTestNodes(t, miniredis.RunT(t).Addr())[0], true
	dir := t.TempDir()
	t.Setenv("TEXT_BILLING_SHADOW_DIR", dir)
	t.Setenv("TEXT_ALERT_ENABLED", "true")
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 7, 3, 0, 0, time.UTC)
	row := model.Log{Type: model.LogTypeConsume, ChannelId: 8, IsStream: true, CreatedAt: now.Unix() - 600, RequestId: "sale", ModelName: "gemini-4-carbon", UpstreamRequestId: "upstream", Other: `{"stream_status":{"end_reason":"client_gone"},"admin_info":{"customer_ledger":{"SettledQuota":0,"Status":"settled"},"purchase_attempts":[{"Channel":8,"RequestIDHeader":"X-Request-Id","UpstreamRequestID":"upstream","Usage":{"Estimated":true}}]}}`}
	require.NoError(t, tx.Create(&row).Error)
	other := row
	other.Id = 0
	other.RequestId = "normal"
	other.Other = strings.Replace(row.Other, "client_gone", "done", 1)
	other.UpstreamRequestId = "normal"
	require.NoError(t, tx.Create(&other).Error)
	for i, usage := range []string{`{"Input":0,"Output":0,"Estimated":false}`, "null", `{"Input":42,"Output":7}`} {
		other.Id = 0
		other.RequestId = fmt.Sprintf("case-%d", i)
		other.UpstreamRequestId = ""
		other.Other = strings.Replace(row.Other, `{"Estimated":true}`, usage, 1)
		require.NoError(t, tx.Create(&other).Error)
	}
	totals := func(ctx context.Context, ch int, day time.Time) (SupplierTotals, error) {
		assert.Equal(t, 8, ch)
		assert.Equal(t, "2026-12-27", day.Format(time.DateOnly))
		return SupplierTotals{3, "0.4", "Credits"}, nil
	}
	for range 2 {
		require.NoError(t, ReportDisconnects(ctx, now, totals))
	}
	msgs, err := common.RDB.LRange(ctx, alertQueue, 0, -1).Result()
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	assert.Contains(t, msgs[0], "待核账 3 笔")
	assert.Contains(t, msgs[0], "网关消费 5 笔，上游请求 3 笔")
	assert.Contains(t, msgs[0], "零扣费 3 笔，缺上游编号 2 笔")
	inbox := filepath.Join(dir, "disconnect-bills")
	require.NoError(t, os.Mkdir(inbox, 0700))
	bill := disconnectBill{Channel: 8, Model: row.ModelName, Ref: "upstream", CostCNY: "0.012", At: row.CreatedAt, Final: true}
	for _, invalid := range []disconnectBill{
		{Channel: 8, Model: row.ModelName, CostCNY: "0.012", At: row.CreatedAt, Final: true},
		{Channel: 8, Model: "alias", Ref: "upstream", CostCNY: "0.012", At: row.CreatedAt, Final: true},
		{Channel: 8, Model: row.ModelName, Ref: "upstream", CostCNY: "0.012", At: row.CreatedAt},
		{Channel: 8, Model: row.ModelName, Ref: "upstream", CostCNY: "-1", At: row.CreatedAt, Final: true},
	} {
		_, _, err = invalid.match(ctx)
		require.ErrorIs(t, err, model.ErrStatementReview)
	}
	raw, err := common.Marshal(bill)
	require.NoError(t, err)
	path := filepath.Join(inbox, fmt.Sprintf("%x.json", sha256.Sum256([]byte("8/upstream"))))
	for range 2 {
		require.NoError(t, os.WriteFile(path, raw, 0600))
		require.NoError(t, ReportDisconnects(ctx, now, totals))
		require.FileExists(t, path+".matched")
	}
	msgs, err = common.RDB.LRange(ctx, alertQueue, 0, -1).Result()
	require.NoError(t, err)
	require.Len(t, msgs, 2)
	assert.Contains(t, msgs[1], "确认成本 ¥0.012")
	var unchanged model.Log
	require.NoError(t, tx.First(&unchanged, row.Id).Error)
	assert.Equal(t, row.Other, unchanged.Other)
	assert.Zero(t, unchanged.Quota)
	row.Id = 0
	row.RequestId = "other-sale"
	require.NoError(t, tx.Create(&row).Error)
	_, _, err = bill.match(ctx)
	require.ErrorIs(t, err, model.ErrStatementReview)
}

func TestWebPoolWarnings(t *testing.T) {
	var monitor poolMonitor
	pool := []model.PoolSample{{Name: "SQL_DSN", Busy: 4, Limit: 4}}
	require.Empty(t, monitor.sample(7, pool))
	require.Empty(t, monitor.sample(4, pool))
	pool[0].Busy = 1
	require.Empty(t, monitor.sample(0, pool))
	pool[0].Busy = 4
	require.Empty(t, monitor.sample(4, pool))
	require.Empty(t, monitor.sample(4, pool))
	alarms := monitor.sample(5, pool)
	require.Len(t, alarms, 2)
	assert.Contains(t, alarms[0].message, "当前 5 条")
	assert.Contains(t, alarms[1].message, "4/4")
	pool[0].Busy = 0
	pool[0].Timeouts = 1
	alarms = monitor.sample(0, pool)
	require.Len(t, alarms, 1)
	assert.Contains(t, alarms[0].message, "取连接超时 1 次")
	require.Empty(t, monitor.sample(0, pool))
	pool[0].QueryTimeouts = 1
	alarms = monitor.sample(0, pool)
	require.Len(t, alarms, 1)
	assert.Contains(t, alarms[0].message, "核查写入结果")
}

func TestManagedGeminiTextLaunch(t *testing.T) {
	setupIndependentSettlement(t)
	old, cache := textCatalog, common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { textCatalog = old; common.MemoryCacheEnabled = cache })
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	t.Setenv("TEXT_BILLING_SHADOW_DIR", dir)
	t.Setenv("TEXT_BILLING_NATIVE_MODELS", "")
	const name = "gemini-4-argon"
	const plan = `{"line":{"IndependentGemini":["gemini-4-argon"],"Ratio":0.6,"Models":{"gemini-4-argon":[{"Channel":14,"Path":"gemini","TextOnly":true},{"Channel":14,"Path":"/v1/chat/completions","ChatAdapter":"gemini","TextOnly":true}]}}}`
	path := filepath.Join(dir, "routes.json")
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(plan, `"Path":"gemini"`, `"Path":"wrong"`, 1)), 0600))
	require.Error(t, LoadTextCatalog(path))
	require.NoError(t, os.WriteFile(path, []byte(plan), 0600))
	require.NoError(t, LoadTextCatalog(path))
	const sale = `tier("standard",p*4+c*20+cr*0.2)`
	const buy = `tier("standard",p*0.8+c*4+cr*0.04)`
	data, err := common.Marshal(map[string]string{"14/" + name: buy})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "purchase.json"), data, 0600))
	seedUser(t, 901, 10000)
	require.NoError(t, model.DB.Create(&model.User{Id: 902, Username: "probe", AffCode: "argt", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, IsProbe: true, Quota: 10000}).Error)
	seedToken(t, 903, 902, "fixture", 10000)
	seedChannel(t, 14)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 14).Update("tag", "gemini-probe-only").Error)
	const native = "/v1beta/models/gemini-4-argon:generateContent"
	const chat = "/v1/chat/completions"
	const prompt = `{"contents":[{"parts":[{"text":"hello"}]}]}`
	const messages = `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hello"}]}`
	for _, tc := range []struct {
		path, body string
		user       int
	}{
		{native, `{"user_id":902,"contents":[{"parts":[{"text":"hello"}]}]}`, 901},
		{chat, messages, 901}, {"/v1/responses", `{"input":"hello"}`, 902},
		{native, `{"contents":[{"parts":[{"text":"hello"}]}],"tools":[{"googleSearch":{}}]}`, 902},
		{native, `{"contents":[{"parts":[{"text":"hello"}]}],"cachedContent":"cache"}`, 902},
		{chat, `{"messages":[{"role":"user","content":"hello"}],"tool_choice":"required"}`, 902},
	} {
		c := newBillingTestContext(t)
		c.Set("id", tc.user)
		c.Request = httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		assert.Empty(t, textRouteIDs(c, "line", name))
		common.CleanupBodyStorage(c)
	}
	for _, tc := range []struct {
		id, path, body string
		format         types.RelayFormat
		mode           int
	}{
		{"native", native, prompt, types.RelayFormatGemini, relayconstant.RelayModeGemini},
		{"chat", chat, messages, types.RelayFormatOpenAI, relayconstant.RelayModeChatCompletions},
	} {
		c := newBillingTestContext(t)
		c.Set("id", 902)
		c.Set(common.RequestIdKey, tc.id)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "line")
		common.SetContextKey(c, constant.ContextKeyOriginalModel, name)
		c.Request = httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		require.Equal(t, []int{14}, textRouteIDs(c, "line", name))
		meter := StartTextShadow(c, tc.format)
		require.NotNil(t, meter)
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 14}, OriginModelName: name, UsingGroup: "line", RelayFormat: tc.format, RelayMode: tc.mode, StartTime: time.Now(), UserId: 902, TokenId: 903, TokenKey: "fixture", RequestId: tc.id, ForcePreConsume: true, TieredBillingSnapshot: &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: sale, ExprHash: billingexpr.ExprHashString(sale), QuotaPerUnit: 500000, GroupRatio: .6}}
		info.UserSetting.BillingPreference = "wallet_only"
		info.SetEstimatePromptTokens(61)
		require.Nil(t, meter.EnableSettlement(tc.format, info))
		require.Nil(t, meter.CheckRouteBilling(info, 14))
		require.Nil(t, PreConsumeBilling(c, 300, info))
		require.Nil(t, meter.Begin(info, 14))
		PostTextConsumeQuota(c, info, &dto.Usage{BillingUsage: dto.NewGeminiChatBillingUsage(&dto.GeminiUsageMetadata{PromptTokenCount: 61, CandidatesTokenCount: 21, ThoughtsTokenCount: 6, TotalTokenCount: 88})}, nil)
		meter.End(true)
		meter.Finish(c, info)
		common.CleanupBodyStorage(c)
		var log model.Log
		require.NoError(t, model.LOG_DB.Where("request_id = ?", tc.id).First(&log).Error)
		assert.Equal(t, 235, log.Quota)
		assert.Equal(t, 27, log.CompletionTokens)
		assert.InDelta(t, .0001568, gjson.Get(log.Other, "admin_info.purchase_attempts.0.CostCNY").Float(), 1e-12)
	}
	assert.Equal(t, 9530, getUserQuota(t, 902))
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 14).Update("tag", "public").Error)
	c := newBillingTestContext(t)
	c.Set("id", 901)
	c.Request = httptest.NewRequest("POST", native, strings.NewReader(prompt))
	assert.Equal(t, []int{14}, textRouteIDs(c, "line", name))
	common.CleanupBodyStorage(c)
}

func TestReviewRoute(t *testing.T) {
	setupIndependentSettlement(t)
	prev, cache := textCatalog, common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { textCatalog = prev; common.MemoryCacheEnabled = cache })
	const name = "codex-auto-review"
	const path = "/v1/responses"
	const body = `{"model":"codex-auto-review","input":"review this"}`
	if !common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		require.NoError(t, model.DB.AutoMigrate(&model.Ability{}))
		t.Cleanup(func() { model.DB.Where("model = ?", name).Delete(&model.Ability{}) })
	}
	f := filepath.Join(t.TempDir(), "routes.json")
	require.NoError(t, os.WriteFile(f, []byte(`{"default":{"Models":{},"Review":{"Primary":10,"Fallback":2}}}`), 0600))
	require.NoError(t, LoadTextCatalog(f))
	seedUser(t, 901, 10000)
	require.NoError(t, model.DB.Create(&model.User{Id: 902, Username: "probe", AffCode: "rvwt", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, IsProbe: true}).Error)
	for _, id := range []int{2, 10} {
		require.NoError(t, model.DB.Create(&model.Channel{Id: id, Name: "fixture", Group: "default", Models: name, Status: common.ChannelStatusEnabled}).Error)
		require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: name, ChannelId: id, Enabled: true}).Error)
	}
	for _, tag := range []string{"review-probe-only", ""} {
		require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 10).Update("tag", tag).Error)
		model.InitChannelCache()
		for _, tc := range []struct {
			user      int
			path, raw string
			primary   bool
		}{
			{902, path, body, true}, {901, path, body, tag == ""},
			{902, path, `{"input":"ok","previous_response_id":"abc"}`, false},
			{902, path, `{"input":"hi","tools":[{"type":"web_search"}]}`, false},
			{902, path, `{"input":"` + strings.Repeat("a", 256*1024) + `"}`, false},
			{902, "/v1/chat/completions", body, false},
		} {
			c := newBillingTestContext(t)
			c.Set("id", tc.user)
			c.Request = httptest.NewRequest("POST", tc.path, strings.NewReader(tc.raw))
			assert.Equal(t, tc.primary, eligibleTextChannel(c, "default", name, 10))
			p := &RetryParam{Ctx: c, TokenGroup: "default", ModelName: name}
			if tc.primary {
				ch, _, err := CacheGetRandomSatisfiedChannel(p)
				require.NoError(t, err)
				require.NotNil(t, ch)
				require.Equal(t, 10, ch.Id)
				AppendUsedChannel(c, ch.Id)
				p.IncreaseRetry()
			}
			ch, _, err := CacheGetRandomSatisfiedChannel(p)
			require.NoError(t, err)
			require.NotNil(t, ch)
			assert.Equal(t, 2, ch.Id)
			common.CleanupBodyStorage(c)
		}
	}
	const expr = `tier("base", p * 0.009 + c * 0.054 + cr * 0.0009)`
	info := &relaycommon.RelayInfo{UsingGroup: "default", OriginModelName: name, RelayMode: relayconstant.RelayModeResponses, TieredBillingSnapshot: &billingexpr.BillingSnapshot{BillingMode: "tiered_expr"}}
	s := &TextShadow{bundle: shadowBundle{Model: name}}
	require.NotNil(t, s.CheckRouteBilling(info, 10))
	require.Nil(t, s.CheckRouteBilling(info, 2))
	s.prices = map[string]string{"10/" + name: expr}
	require.Nil(t, s.CheckRouteBilling(info, 10))
	require.Nil(t, s.EnableSettlement(types.RelayFormatOpenAIResponses, info))
	assert.False(t, s.active)
	for _, tc := range []struct {
		p, c, cr int
		cost     float64
	}{{1467, 51, 0, .000015957}, {32, 8, 0, .00000072}, {3960, 100, 3957, .0000089883}} {
		attempt := shadowPurchase{Usage: &shadowUsage{Input: tc.p, Output: tc.c, Read: tc.cr}}
		attempt.price(expr)
		require.NotNil(t, attempt.CostCNY)
		assert.InDelta(t, tc.cost, *attempt.CostCNY, 1e-12)
	}
}
