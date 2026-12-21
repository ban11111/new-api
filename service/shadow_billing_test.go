package service

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
		`data: {"type":"response.output_item.added","item":{"type":"function_call","name":"call"}}
data: {"type":"response.function_call_arguments.delta","delta":"{\"a\":"}
data: {"type":"response.function_call_arguments.delta","delta":"1}"}
`} {
		count, ok := shadowOutput("gpt-4o", []byte(body))
		require.True(t, ok)
		assert.Equal(t, tokenkit.Count("gpt-4o", "call")+tokenkit.Count("gpt-4o", `{"a":1}`), count)
	}
	_, ok := shadowInput("gpt-4o", []byte(`{"input":[{"content":[{"type":"input_image"}]}]}`))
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
		s.Input, ok = shadowInput(x.Model, []byte(x.Body))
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
	for i := range 4 {

		id := fmt.Sprintf("independent-%d", i)
		c := newBillingTestContext(t)
		c.Set(common.RequestIdKey, id)
		c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"gpt-4o","input":"hello","reasoning":{"effort":"none"}}`))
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
		info.UserSetting.BillingPreference = "wallet_only"
		require.Nil(t, meter.EnableSettlement(info.RelayFormat, info))
		n, enabled := IndependentPromptTokens(c)
		require.True(t, enabled)
		require.Equal(t, 1, n)
		require.Nil(t, PreConsumeBilling(c, []int{100, 2, 100, 100}[i], info))
		require.NotNil(t, meter.Begin(info, 999))
		if i != 3 {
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
		// Only the last request is managed and has no unverified prior attempt.
		want := []int{42, 41, 41, 392}[i]
		balance -= want
		require.Equal(t, balance, getUserQuota(t, 901))
		require.Equal(t, balance, getTokenRemainQuota(t, 902))
		require.Equal(t, int64(10000-balance), getChannelUsedQuota(t, 37))
		var log model.Log
		require.NoError(t, model.LOG_DB.Where("request_id = ?", id).First(&log).Error)
		assert.Equal(t, want, log.Quota)
		if i >= 2 {
			assert.EqualValues(t, 41, gjson.Get(log.Other, "admin_info.customer_ledger.LocalQuote").Int())
			assert.EqualValues(t, 400, gjson.Get(log.Other, "admin_info.customer_ledger.UpstreamQuote").Int())
			assert.Equal(t, i == 3, gjson.Get(log.Other, "adjusted_quota").Exists())
		}
		assert.Equal(t, 1, log.PromptTokens)
		assert.Equal(t, 4, log.CompletionTokens)
		assert.Equal(t, int64(min(i, 1)), gjson.Get(log.Other, "cache_tokens").Int())
		assert.False(t, gjson.Get(log.Other, "cache_write_tokens").Exists())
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
		if sale.UpstreamQuote != nil {
			require.NotNil(t, sale.LocalQuote, id)
			require.Nil(t, sale.InputCost, id)
			require.Nil(t, sale.ShortMargin, id)
			require.Nil(t, sale.ManagedMargin, id)
			require.Equal(t, min(*sale.LocalQuote, *sale.UpstreamQuote), log.Quota, id)
			if extra {
				billed[x.Channel] += log.Quota
				require.Equal(t, initial-billed[x.Channel], getTokenRemainQuota(t, x.Channel), id)
				require.Equal(t, x.ExpectedOutput, sale.Visible+sale.Reasoning, id)
				if short {
					expected := x.ExpectedQuota
					if margin && x.ExpectedExcess > 0 {
						expected = x.OriginalQuota
					}
					require.Equal(t, expected, *sale.UpstreamQuote, id)
				}
			}
			if sale.UpstreamBilled != nil {
				require.Equal(t, *sale.UpstreamQuote, log.Quota, id)
				require.Equal(t, x.Usage.PromptTokens, log.PromptTokens, id)
				require.Equal(t, x.Usage.CompletionTokens, log.CompletionTokens, id)
				require.Equal(t, x.Usage.PromptTokensDetails.CachedTokens, sale.UpstreamBilled.Read, id)
				require.Equal(t, "lower_upstream", gjson.Get(log.Other, "admin_info.usage_billing_path").Str)
				results = append(results, meter.bundle)
				continue
			}
			require.Equal(t, *sale.LocalQuote, log.Quota, id)
		} else if extra {
			require.False(t, short, id)
			billed[x.Channel] += x.ExpectedQuota
			require.Equal(t, initial-billed[x.Channel], getTokenRemainQuota(t, x.Channel), id)
			require.Equal(t, int64(billed[x.Channel]), getChannelUsedQuota(t, x.Channel), id)
			require.NotNil(t, sale.InputCost, id)
			require.Equal(t, x.ExpectedOutput, sale.Visible+sale.Reasoning, id)
			require.Equal(t, x.ExpectedQuota, *sale.SettledQuota, id)
			require.Equal(t, x.ExpectedOfficial, sale.InputCost.OfficialQuota, id)
			require.Equal(t, x.Capped, sale.InputCost.Capped, id)
			require.InDelta(t, x.ExpectedExtra, sale.InputCost.ExtraCNY, 1e-12, id)
			require.Equal(t, int64(x.ExpectedQuota), gjson.Get(log.Other, "admin_info.customer_ledger.InputCost.FinalQuota").Int(), id)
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
			got := m.customerUsage()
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
			assert.Equal(t, 3, got.CompletionTokenDetails.ReasoningTokens)
			assert.Equal(t, 1000, got.PromptTokensDetails.CachedTokens)
			result := sale.quote(m.snap, billingexpr.RequestInput{})
			require.NotNil(t, result)
			m.applyInputCost(info, result, decimal.Zero)
			assert.Nil(t, sale.InputCost)
			assert.Equal(t, (950*2+1000+40*3+10*4+10*5)/2, *sale.NewQuota)
		})
	}
}

func TestShortMarginSettlement(t *testing.T) {
	const expr = `tier("sale",p*2+cr+c*5)`
	for _, tc := range []struct {
		name                      string
		localInput, input, output int
		enabled, adjusted         bool
	}{
		{"equal including cache and reasoning", 20, 20, 6, true, false},
		{"lower total", 20, 19, 6, true, false},
		{"disabled", 20, 53, 6, false, false},
		{"single token", 20, 21, 6, true, false},
		{"exactly 32 above ten percent", 20, 52, 6, true, false},
		{"33 below ten percent", 325, 358, 6, true, false},
		{"33 exactly ten percent", 324, 357, 6, true, false},
		{"33 just above ten percent", 323, 356, 6, true, true},
		{"extra output", 20, 20, 39, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := &shadowUsage{Input: tc.input, Output: tc.output, Read: 10, Reasoning: 4}
			m := &TextShadow{
				snap:     &billingexpr.BillingSnapshot{ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), QuotaPerUnit: 1e6, GroupRatio: 0.5},
				policies: map[string]inputCostPolicy{"18/gpt-test": {ShortInputLimit: 512, CNYPerUnit: 1, ShortExcessMargin80: tc.enabled}},
				bundle: shadowBundle{Model: "gpt-test", Customer: shadowSale{Input: tc.localInput, Visible: 2},
					Attempts: []shadowPurchase{{Failed: true, CostCNY: common.GetPointer(1.0)}, {Channel: 18, Usage: u, CostCNY: common.GetPointer(0.000001)}}},
			}
			info := &relaycommon.RelayInfo{}
			sale := &m.bundle.Customer
			sale.measure(u, false)
			m.selectShortUsage(info)
			result := sale.quote(m.snap, billingexpr.RequestInput{})
			require.NotNil(t, result)
			m.applyInputCost(info, result, decimal.Zero)
			if !tc.adjusted {
				require.Nil(t, sale.ShortMargin)
				assert.Equal(t, tc.input+10, *sale.NewQuota)
				return
			}
			require.NotNil(t, sale.ShortMargin)
			assert.Equal(t, int64(33), sale.ShortMargin.ExcessTokens)
			assert.Equal(t, 8, *sale.NewQuota)
			assert.Nil(t, sale.InputCost)
		})
	}
}

func TestManagedExcessMargin(t *testing.T) {
	old := textCatalog
	t.Cleanup(func() { textCatalog = old })
	textCatalog = map[string]textCatalogGroup{"managed": {}}
	info := &relaycommon.RelayInfo{UsingGroup: "managed"}
	const buy = `tier("purchase",p*0.5+c*3)`
	const official = `tier("official",p*2+c*4)`
	p := shadowPurchase{Channel: 10, Usage: &shadowUsage{Input: 200, Output: 2}}
	p.price(buy)
	meter := &TextShadow{snap: &billingexpr.BillingSnapshot{QuotaPerUnit: 1e6, GroupRatio: .5},
		bundle: shadowBundle{Model: "gpt-test", Customer: shadowSale{Input: 10, Visible: 2}, Attempts: []shadowPurchase{p}},
		prices: map[string]string{"10/gpt-test": buy}, policies: map[string]inputCostPolicy{"10/gpt-test": {Official: official, CNYPerUnit: 1}}}
	meter.applyInputCost(info, &billingexpr.TieredResult{ActualQuotaBeforeGroup: 28}, decimal.Zero)
	require.NotNil(t, meter.bundle.Customer.InputCost)
	assert.False(t, meter.bundle.Customer.InputCost.Capped)
	assert.Equal(t, 109, meter.bundle.Customer.InputCost.FinalQuota)
	assert.Equal(t, 28, meter.bundle.Customer.InputCost.OfficialQuota)
	for _, tc := range []struct {
		name                            string
		local, upstream, original, want int
	}{
		{"normal", 2710, 2710, 42, 42},
		{"exactly 32", 20, 52, 42, 42},
		{"exactly ten percent", 2700, 2971, 42, 42},
		{"long excess", 2700, 2972, 42, 2985},
		{"short excess", 20, 53, 42, 66},
		{"higher sale", 20, 53, 500, 66},
		{"estimated", 20, 53, 42, 42},
		{"failed", 20, 53, 42, 42},
		{"incomplete", 20, 53, 42, 42},
		{"output limit", 20, 53, 42, 42},
		{"native estimate", 20, 53, 42, 42},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &TextShadow{snap: &billingexpr.BillingSnapshot{QuotaPerUnit: 1e6, GroupRatio: .5}, incomplete: tc.name == "incomplete",
				bundle: shadowBundle{Model: "gpt-test", Customer: shadowSale{Input: tc.local, Visible: 7, Reasoning: 3, OverLimit: tc.name == "output limit"},
					Attempts: []shadowPurchase{{Failed: true, CostCNY: common.GetPointer(1.0)}, {Channel: 10, Failed: tc.name == "failed", Usage: &shadowUsage{Input: tc.upstream, Read: 10, Output: 10, Reasoning: 3, Estimated: tc.name == "estimated"}}}}}
			if tc.name == "native estimate" {
				m.native = types.RelayFormatGemini
			}
			const sell = `tier("sale",p*2+c*2+cr*2)`
			// A 60% normal after-fee margin. Three tool units are charged once.
			const buy = `tier("buy",p*2.4818175+c*2.4818175+cr*2.4818175)`
			m.prices = map[string]string{"10/gpt-test": buy}
			m.snap.ExprString, m.snap.ExprHash = sell, billingexpr.ExprHashString(sell)
			m.bundle.Attempts[1].price(buy)
			assert.Equal(t, tc.want, m.protectManagedMargin(info, tc.original, decimal.NewFromInt(3)))
		})
	}
}

func TestExtraInputCost(t *testing.T) {
	const buy = `tier("purchase",p*0.5+cr*0.1+c*3)`
	const official = `tier("official",p*2+cr*0.5+c*4)`
	for _, tc := range []struct {
		name                     string
		local, input, read, want int
		capped, failed           bool
	}{
		{"long protected request", 2710, 2810, 0, 2764, false, false},
		{"increment only", 10, 20, 10, 15, false, false},
		{"no extra input", 10, 10, 0, 14, false, false},
		{"supplier cache cheaper", 10, 15, 15, 14, false, false},
		{"whole request cap", 10, 200, 0, 28, true, false},
		{"failed attempt", 10, 200, 0, 14, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := shadowPurchase{Channel: 10, Failed: tc.failed, Usage: &shadowUsage{Input: tc.input, Read: tc.read, Output: 100}}
			p.price(buy)
			meter := &TextShadow{
				snap: &billingexpr.BillingSnapshot{QuotaPerUnit: 1e6, GroupRatio: 0.5},
				bundle: shadowBundle{
					Model:    "gpt-test",
					Attempts: []shadowPurchase{{Failed: true}, p},
					Customer: shadowSale{Input: tc.local, Visible: 1, Reasoning: 1, NewQuota: common.GetPointer(tc.local + 4)},
				},
				prices:   map[string]string{"10/gpt-test": buy},
				policies: map[string]inputCostPolicy{"10/gpt-test": {Official: official, CNYPerUnit: 1, ShortInputLimit: 512, ShortExcessMargin80: true}},
			}
			meter.applyInputCost(&relaycommon.RelayInfo{}, &billingexpr.TieredResult{ActualQuotaBeforeGroup: float64(2*tc.local + 8)}, decimal.Zero)
			sale := meter.bundle.Customer
			require.Equal(t, tc.want, *sale.NewQuota)
			if tc.failed {
				require.Nil(t, sale.InputCost)
				return
			}
			require.NotNil(t, sale.InputCost)
			assert.Equal(t, tc.capped, sale.InputCost.Capped)
			assert.Equal(t, 2*tc.local+8, sale.InputCost.OfficialQuota)
		})
	}
}

func TestExtraInputCostUnverified(t *testing.T) {
	const buy = `tier("purchase",p+cr*0.1+c*3)`
	const key = "10/gpt-test"
	for _, tc := range []string{"disabled", "different channel", "estimated", "missing cost", "bad cache", "unfinished", "limit", "missing official", "free group"} {
		t.Run(tc, func(t *testing.T) {
			p := shadowPurchase{Channel: 10, Usage: &shadowUsage{Input: 200, Read: 10, Output: 2}}
			p.price(buy)
			require.NotNil(t, p.CostCNY)
			meter := &TextShadow{
				snap:     &billingexpr.BillingSnapshot{QuotaPerUnit: 1e6, GroupRatio: 1},
				bundle:   shadowBundle{Model: "gpt-test", Customer: shadowSale{Input: 10, Visible: 2}},
				prices:   map[string]string{key: buy},
				policies: map[string]inputCostPolicy{key: {Official: buy, CNYPerUnit: 1}},
			}
			info := &relaycommon.RelayInfo{}
			switch tc {
			case "disabled":
				meter.policies = nil
			case "different channel":
				p.Channel = 18
			case "estimated":
				p.Usage.Estimated = true
			case "missing cost":
				p.CostCNY = nil
			case "bad cache":
				p.Usage.Read = 201
			case "unfinished":
				info.StreamStatus = relaycommon.NewStreamStatus()
				info.StreamStatus.MarkIncomplete("length")
			case "limit":
				meter.bundle.Customer.OverLimit = true
			case "missing official":
				meter.policies[key] = inputCostPolicy{CNYPerUnit: 1}
			case "free group":
				meter.snap.GroupRatio = 0
			}
			meter.bundle.Attempts = []shadowPurchase{p}
			meter.applyInputCost(info, &billingexpr.TieredResult{ActualQuotaBeforeGroup: 8}, decimal.Zero)
			assert.Nil(t, meter.bundle.Customer.InputCost)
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
		{"claude-haiku-5-5", 50, dto.NewClaudeMessagesBillingUsage(&dto.ClaudeUsage{InputTokens: 100, OutputTokens: 10, CacheReadInputTokens: 200, CacheCreationInputTokens: 50}), 436},
		{"gemini-4-hydrogen", 15, dto.NewGeminiChatBillingUsage(&dto.GeminiUsageMetadata{PromptTokenCount: 95, ToolUsePromptTokenCount: 5, CandidatesTokenCount: 15, ThoughtsTokenCount: 5, CachedContentTokenCount: 50, TotalTokenCount: 120}), 305},
	} {
		seedChannel(t, tc.id)
		c := newBillingTestContext(t)
		c.Set(common.RequestIdKey, tc.name)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "line")
		common.SetContextKey(c, constant.ContextKeyOriginalModel, tc.name)
		body := fmt.Sprintf(`{"model":"%s","messages":[{"role":"user","content":"你好"}],"max_tokens":256}`, tc.name)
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
		require.Equal(t, int64(256), meter.bundle.Customer.OutputLimit)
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
		if tc.id == 15 {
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
	for _, tc := range []struct {
		body string
		ids  []int
	}{
		{`{"messages":[{"role":"user","content":"hello"}]}`, []int{37, 19}},
		{`{"messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"hi"},{"role":"user","content":"next"}]}`, []int{19, 37}},
		{`{"messages":[{"role":"assistant","content":"hi"}],"thinking":{"type":"disabled"}}`, []int{37}},
	} {
		c := newBillingTestContext(t)
		c.Request = httptest.NewRequest("POST", "/v1/messages", strings.NewReader(tc.body))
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

type textAlertTransport struct{ t *testing.T }

func (m textAlertTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	assert.Equal(m.t, "api.telegram.org", r.URL.Host)
	assert.Equal(m.t, "https", r.URL.Scheme)
	assert.Equal(m.t, "[critical] model · channels 1 → 2", r.FormValue("text"))
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
}
func TestTextAlertDelivery(t *testing.T) {
	client := &http.Client{Transport: textAlertTransport{t}}
	require.True(t, sendTextAlert(t.Context(), client, "fixture", "123", "[critical] model · channels 1 → 2"))
}

func TestNativeUsageLimits(t *testing.T) {
	u := &shadowUsage{Input: 800, Read: 600, Output: 125, Reasoning: 100}
	m := &TextShadow{native: types.RelayFormatGemini, bundle: shadowBundle{Attempts: []shadowPurchase{{Usage: u, CostCNY: common.GetPointer(.01)}}, Customer: shadowSale{OutputLimit: 90}}}
	raw := &dto.Usage{UsageSemantic: "gemini", PromptTokens: 800, CompletionTokens: 125, TotalTokens: 925}
	raw.PromptTokensDetails.CachedTokens = 600
	billed := m.nativeUsage(raw)
	require.Equal(t, 90, billed.CompletionTokens)
	assert.Equal(t, 890, billed.TotalTokens)
	assert.Equal(t, 125, raw.CompletionTokens)
	assert.Equal(t, 125, u.Output)
	assert.Equal(t, 90, m.bundle.Customer.UpstreamBilled.Output)
	assert.Equal(t, "output_limit", m.bundle.Customer.Review)
	u.Read = 801
	assert.Zero(t, m.nativeUsage(raw).TotalTokens)
	assert.Equal(t, "native_usage_unverified", m.bundle.Customer.Review)
}

func TestPlaygroundTextRouting(t *testing.T) {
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
	assert.Equal(t, 2000, *s.bundle.Customer.SettledQuota)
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
	s.bundle.Customer.Status = "settlement_error"
	s.bundle.Customer.SettledQuota = nil
	assert.Contains(t, s.billingAlert(true).message, "结算失败")
}

func TestNativeInputAlertsAcrossGateways(t *testing.T) {
	srv := miniredis.RunT(t)
	nodes := billingTestNodes(t, srv.Addr())
	const model = "gemini-4-hydrogen"
	const window = 15 * time.Minute
	for _, tc := range []struct {
		estimate, reported int
		want               string
	}{
		{0, 500, ""}, {100, 132, ""}, {1000, 1100, ""}, {1000, 1101, "提示"},
		{200, 327, "提示"}, {400, 528, "风险"}, {1000, 1299, "提示"}, {1000, 1300, "风险"}, {9000, 10024, "风险"},
	} {
		c := nativeInputComparison{Estimate: tc.estimate, Reported: tc.reported}
		a := c.alert(model, 15)
		if tc.want == "" {
			assert.Empty(t, a.message)
			continue
		}
		assert.Equal(t, tc.want == "风险", a.large, tc)
	}
	now := time.Unix(1800000000, 0)
	for i, tc := range []struct{ minute, channel, reported, want int }{
		{0, 15, 1120, 1}, {1, 15, 1130, 0}, {2, 16, 1140, 1}, {3, 15, 1150, 1}, {4, 15, 1160, 0},
		{5, 16, 1300, 1}, {20, 15, 1180, 1}, {34, 15, 1190, 0}, {36, 15, 1200, 1}, {37, 15, 1210, 1},
	} {
		at := time.Unix(1800000000, 0).Add(time.Duration(tc.minute) * time.Minute)
		srv.FastForward(at.Sub(now))
		srv.SetTime(at)
		now = at
		c := nativeInputComparison{Estimate: 1000, Reported: tc.reported, DeviationPercent: float64(tc.reported-1000) / 10}
		n, err := c.alert(model, tc.channel).enqueue(t.Context(), nodes[i%2], window)
		require.NoError(t, err)
		assert.Equal(t, tc.want, n, tc)
	}
	messages, err := nodes[0].LRange(t.Context(), alertQueue, 0, -1).Result()
	require.NoError(t, err)
	require.Len(t, messages, 7)
	assert.Equal(t, "🟡 上游输入高于估算\ngemini-4-hydrogen · 渠道 #15\n本次估算 1000 · 上游 1120 tokens\n差额 +120 tokens（+12.0%）", messages[0])
	assert.Contains(t, messages[2], "🟠 15 分钟内至少 3 次输入偏高\ngemini-4-hydrogen · 渠道 #15")
	assert.Contains(t, messages[3], "输入大幅高于估算\ngemini-4-hydrogen · 渠道 #16")
	assert.Contains(t, messages[5], "🟡")
	assert.Contains(t, messages[6], "🟠")
}

func TestIndependentLowerQuoteSettlement(t *testing.T) {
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
		bundle: shadowBundle{Model: info.OriginModelName, Customer: shadowSale{Status: "pending", Input: 34956}}}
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
	assert.EqualValues(t, 70062, gjson.Get(log.Other, "admin_info.customer_ledger.LocalQuote").Int())
	assert.EqualValues(t, 66368, gjson.Get(log.Other, "admin_info.customer_ledger.UpstreamQuote").Int())
	assert.Equal(t, "lower_upstream", gjson.Get(log.Other, "admin_info.usage_billing_path").Str)
}

func TestLowerQuoteByInvoice(t *testing.T) {
	const expr = `len > 512 ? tier("long",p*4+cr+c*10) : tier("short",p*2+cr+c*10)`
	snap := &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), QuotaPerUnit: 1e6, GroupRatio: 1}
	for _, tc := range []struct {
		name string
		u    shadowUsage
		want int
		tier string
	}{
		{"more output outweighs fewer inputs", shadowUsage{Input: 490, Output: 8}, 1050, "short"},
		{"cached longer prompt costs less", shadowUsage{Input: 600, Read: 590, Output: 6}, 690, "long"},
		{"estimated", shadowUsage{Input: 1, Output: 1, Estimated: true}, 0, ""},
		{"invalid cache", shadowUsage{Input: 10, Read: 11, Output: 1}, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{TieredBillingSnapshot: snap}
			m := &TextShadow{snap: snap, bundle: shadowBundle{Customer: shadowSale{Input: 500, Visible: 5}, Attempts: []shadowPurchase{{Usage: &tc.u, CostCNY: common.GetPointer(0.01)}}}}
			local := m.bundle.Customer.billableUsage()
			got, res := m.lowerQuote(info, local)
			if tc.tier == "" {
				require.Nil(t, res)
				assert.Same(t, local, got)
				return
			}
			require.NotNil(t, res)
			assert.Equal(t, tc.want, res.ActualQuotaAfterGroup)
			assert.Equal(t, tc.tier, res.MatchedTier)
			if tc.tier == "long" {
				assert.Equal(t, 590, got.PromptTokensDetails.CachedTokens)
				assert.Equal(t, 6, got.CompletionTokens)
			} else {
				assert.Same(t, local, got)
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
		adjusted                                     bool
	}{
		{"workbuddy", 5, 29824, 52750, 78, 0, 35105, true},
		{"cache", 5, 29924, 52930, 37, 37050, 11837, true},
		{"normal", 5, 52750, 52750, 78, 0, 47826, false},
		{"exact32", 5, 100, 132, 10, 0, 164, false},
		{"exact10pct", 5, 1000, 1100, 10, 0, 1035, false},
		{"missing", 5, 0, 52750, 78, 0, 47826, false},
		{"other-channel", 48, 29824, 52750, 78, 0, 35104, true},
		{"title", 48, 524, 712, 38, 0, 812, false},
		{"retry", 5, 29824, 52750, 78, 0, 47826, false},
		{"incomplete", 5, 29824, 52750, 78, 0, 47826, false},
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
		assert.Equal(t, tc.adjusted, gjson.Get(log.Other, "billing_mode").Str == "adjusted_token", tc.id)
		if tc.id == "title" {
			require.NotNil(t, meter.bundle.Customer.ManagedMargin)
			assert.InDelta(t, 1-collectionRate-2/(3*.6*7.3), meter.bundle.Customer.ManagedMargin.TargetMargin, 1e-12)
			assert.Equal(t, tc.want, meter.bundle.Customer.ManagedMargin.OriginalQuota)
			assert.True(t, meter.marginCovered())
		} else if tc.adjusted {
			assert.True(t, meter.marginCovered())
			adj := meter.bundle.Customer.ManagedMargin
			require.NotNil(t, adj)
			assert.Equal(t, tc.want, adj.FinalQuota)
			assert.Equal(t, int64(tc.input-tc.estimate), adj.ExcessTokens)
			assert.GreaterOrEqual(t, 1-collectionRate-(adj.CostCNY+adj.RoundingReserveCNY)/(float64(tc.want)*7.30/500000), .8)
		} else {
			assert.Nil(t, meter.bundle.Customer.ManagedMargin)
		}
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

func TestManagedMarginTierAndLegacyStatement(t *testing.T) {
	const sell = `len <= 100 ? tier("base", p*2+c*4) : tier("long",p*4+c*8)`
	const buy = `len <= 100 ? tier("base",p*3+c*6) : tier("long",p*9+c*18)`
	p := shadowPurchase{Channel: 48, Usage: &shadowUsage{Input: 150, Output: 10}}
	p.price(buy)
	m := TextShadow{native: types.RelayFormatGemini,
		snap:   &billingexpr.BillingSnapshot{QuotaPerUnit: 500000, GroupRatio: 1, ExprString: sell, ExprHash: billingexpr.ExprHashString(sell)},
		prices: map[string]string{"48/gemini-4-neon": buy},
		bundle: shadowBundle{Model: "gemini-4-neon", Customer: shadowSale{Input: 150, NativeInput: &nativeInputComparison{Estimate: 100, Reported: 150}, UpstreamBilled: p.Usage}, Attempts: []shadowPurchase{p}}}
	// Normal tier buys 360 per million and sells 120 quota. Actual cost is 1530 per million.
	got := m.protectManagedMargin(&relaycommon.RelayInfo{}, 340, decimal.NewFromInt(4))
	require.Equal(t, 514, got)
	a := m.bundle.Customer.ManagedMargin
	require.NotNil(t, a)
	assert.InDelta(t, 0.00036, a.NormalCostCNY, 1e-12)
	assert.InDelta(t, 0.001752, a.NormalSaleCNY, 1e-12)
	legacy := managedMarginAdjustment{QuotaPerUnit: 500000, CNYPerUnit: 7.3, TargetMargin: .8}
	target, ok := legacy.target()
	require.True(t, ok)
	assert.Equal(t, .8, target)
	assert.Equal(t, "979", legacy.tokenQuota(decimal.NewFromFloat(.002)).String())
	legacy.NormalCostCNY = .001
	_, ok = legacy.target()
	assert.False(t, ok)
}

func TestManagedMarginEligibility(t *testing.T) {
	info := &relaycommon.RelayInfo{}
	const sell = `tier("base",p*2+c*2+cr*2)`
	for _, tc := range []struct {
		name, buy string
		rate      float64
		want      int
	}{
		{"sixty", `tier("base",(p+c+cr)*4.963635)`, .60, 750},
		{"ninety", `tier("base",(p+c+cr)*0.583635)`, .80, 215},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage := &shadowUsage{Input: 600, Read: 112, Output: 38, Claude: true}
			m := TextShadow{native: types.RelayFormatClaude, active: true, snap: &billingexpr.BillingSnapshot{QuotaPerUnit: 500000, GroupRatio: 1, ExprString: sell, ExprHash: billingexpr.ExprHashString(sell)},
				prices: map[string]string{"50/claude-test": tc.buy}, bundle: shadowBundle{Model: "claude-test", Customer: shadowSale{Status: "settled", Input: 712, NativeInput: &nativeInputComparison{Reported: 712, Estimate: 524}, UpstreamBilled: usage}, Attempts: []shadowPurchase{{Channel: 50, Usage: usage}}}}
			m.bundle.Attempts[0].price(tc.buy)
			got := m.protectManagedMargin(info, 812, decimal.Zero)
			require.NotNil(t, m.bundle.Customer.ManagedMargin)
			assert.InDelta(t, tc.rate, m.bundle.Customer.ManagedMargin.TargetMargin, 1e-12)
			assert.Equal(t, tc.want, got)
			m.bundle.Customer.SettledQuota = &got
			assert.True(t, m.marginCovered())
			m.prices = nil
			assert.Equal(t, 812, m.protectManagedMargin(info, 812, decimal.Zero))
			m.bundle.Attempts[0].CostCNY = nil
			assert.False(t, m.marginCovered())
			assert.Equal(t, 812, m.protectManagedMargin(info, 812, decimal.Zero))
		})
	}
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
	assert.Equal(s.t, "42", r.URL.Query().Get("api_key_id"))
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
	seedUser(t, 901, 10000)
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
	require.True(t, meter.bundle.Customer.ManagedMargin.Reconcile)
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
	path := filepath.Join(dir, "statement.csv")
	for _, invalid := range []string{row + strings.Replace(row, "0.002", "0.003", 1), strings.Replace(row, "712", "713", 1), strings.Replace(row, "0.002", "-0.002", 1), strings.Replace(row, ref, "other", 1)} {
		require.NoError(t, os.WriteFile(path, []byte(header+invalid), 0600))
		require.Error(t, processSixonerStatement(path))
	}
	require.NoError(t, os.WriteFile(path, []byte(header+row+row), 0600))
	require.NoError(t, db.Exec("ALTER TABLE logs ADD CONSTRAINT test_abort CHECK (quota <> 88)").Error)
	require.Error(t, processSixonerStatement(path))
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
				errs[i] = processSixonerStatement(path)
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
	require.NoError(t, processSixonerStatement(path))
	require.NoError(t, os.WriteFile(path, []byte(header+strings.Replace(row, "0.002", "0.003", 1)), 0600))
	require.Error(t, processSixonerStatement(path))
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
	require.NoError(t, processSixonerStatement(path))
	require.NoError(t, processSixonerStatement(path))
	assert.Equal(t, 9100, getUserQuota(t, 901))
	assert.Equal(t, 9100, getTokenRemainQuota(t, 902))
	var noDebit model.TextAdjustment
	require.NoError(t, db.Where("provider_ref = ?", ref2).First(&noDebit).Error)
	assert.Zero(t, noDebit.Delta)
	var total int64
	require.NoError(t, db.Model(&model.Log{}).Count(&total).Error)
	assert.EqualValues(t, 3, total)
}

func TestRouteIncidentsAcrossGateways(t *testing.T) {
	srv := miniredis.RunT(t)
	nodes := billingTestNodes(t, srv.Addr())
	start := time.Unix(1800000000, 0)
	for i, tc := range []struct {
		minute       int
		path         []string
		status, want int
	}{
		{0, []string{"48"}, 429, 1}, {1, []string{"48"}, 500, 0},
		{2, []string{"48"}, 0, 0}, {3, []string{"48"}, 0, 0},
		{4, []string{"48", "5"}, 0, 0}, {5, []string{"48"}, 0, 0},
		{15, []string{"48"}, 503, 1}, {16, []string{"48"}, 0, 0},
		{17, []string{"48"}, 0, 0}, {18, []string{"48"}, 0, 1}, {19, []string{"48"}, 0, 0},
	} {
		srv.SetTime(start.Add(time.Duration(tc.minute) * time.Minute))
		n, err := recordRoute(t.Context(), nodes[i%2], "model", tc.path, tc.status)
		require.NoError(t, err)
		assert.Equal(t, tc.want, n)
	}
	messages, err := nodes[0].LRange(t.Context(), alertQueue, 0, -1).Result()
	require.NoError(t, err)
	require.Len(t, messages, 3)
	assert.Contains(t, messages[0], "HTTP 429")
	assert.Contains(t, messages[1], "3 / 6 次失败（50.0%）")
	assert.Contains(t, messages[2], "连续 3 次请求成功")
}
