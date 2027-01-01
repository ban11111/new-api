package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/shopspring/decimal"
	"github.com/tidwall/gjson"
)

const shadowKey = "billing.text.shadow"
const shadowMaxBytes = 4 << 20

// The two ledgers are published together, one immutable bundle per request.
// nil means unknown, never a free purchase or a zero-priced settlement.
type shadowBundle struct {
	UserID, TokenID int
	RequestID       string
	Model           string
	Started         time.Time
	Attempts        []shadowPurchase
	Customer        shadowSale
}

type shadowPurchase struct {
	CanceledBeforeHeaders bool   `json:",omitempty"`
	UpstreamTimeout       int    `json:",omitempty"`
	SixonerCheck          string `json:",omitempty"`
	SixonerBillID         int64  `json:",omitempty"`
	UpstreamRequestID     string `json:",omitempty"`
	RequestIDHeader       string `json:",omitempty"`
	Attempt, Channel      int
	Failed                bool
	Usage                 *shadowUsage
	PriceHash             string
	CostCNY               *float64
}

type shadowUsage struct {
	Input, Output, Read, Write, Write1h, Write12h, Reasoning int
	Claude, Estimated                                        bool
}

// extra-input.json uses the same exact channel/model keys as purchase.json.
// Both expressions are CNY per million tokens. CNYPerUnit is the CNY value
// of one billing currency unit, not the customer group multiplier.
type inputCostPolicy struct {
	Official   string
	CNYPerUnit float64
	// Inclusive local input threshold for upstream-quantity settlement.
	// Zero preserves the existing capped policy.
	ShortInputLimit int
	// Opt in per exact channel/model pair. Requires ShortInputLimit and CNYPerUnit.
	ShortExcessMargin80 bool
}

// Historical receipts only. New invoices never opt into cost-based reconciliation.
type managedMarginAdjustment struct {
	QuotaPerUnit                            float64 `json:",omitempty"`
	ToolQuota                               string  `json:",omitempty"`
	NormalCostCNY, NormalSaleCNY            float64 `json:",omitempty"`
	Reconcile                               bool    `json:",omitempty"`
	RoundingReserveCNY                      float64 `json:",omitempty"`
	ExcessTokens                            int64
	CostCNY, CNYPerUnit                     float64
	TargetMargin, CollectionRate            float64
	OriginalQuota, MinimumQuota, FinalQuota int
}

// The estimate defines the normal input baseline, never the metered usage.
type nativeInputComparison struct {
	Estimate         int
	Reported         int
	DeviationPercent float64
	ToolUseTokens    int `json:",omitempty"`
}

type shadowSale struct {
	FractionalQuota float64 `json:",omitempty"`
	// Customer token prices after the group multiplier, before shared tool fees.
	LocalQuote    *int                   `json:",omitempty"`
	UpstreamQuote *int                   `json:",omitempty"`
	NativeInput   *nativeInputComparison `json:",omitempty"`

	// Keep the independent measurements for audit even when the supplier's
	// complete token breakdown is used for the customer invoice.
	UpstreamBilled                                       *shadowUsage             `json:",omitempty"`
	ManagedMargin                                        *managedMarginAdjustment `json:",omitempty"`
	SettledQuota                                         *int
	Review                                               string
	Input, Visible, Read, Reasoning                      int
	VerifiedPrefix, ProportionalRead                     int
	PriorSuccess                                         bool
	CacheWriteFailed                                     bool
	ReasoningDisabled, OverLimit, UnverifiedRead         bool
	OutputLimit                                          int64
	Status, PriceHash                                    string
	GroupRatio                                           float64
	OldQuota, VisibleOnlyQuota, ReasoningQuota, NewQuota *int
}

type TextShadow struct {
	gin.ResponseWriter
	active         bool
	native         types.RelayFormat
	unsupported    bool
	dir            string
	bundle         shadowBundle
	buf            bytes.Buffer
	incomplete     bool
	captureLimited bool
	fingerprint    [32]byte
	cache          *redis.Client
	cacheKey       string
	prefixes       []billingPrefix
	repeat         bool
	prices         map[string]string
	policies       map[string]inputCostPolicy
	snap           *billingexpr.BillingSnapshot

	settledInput  *int // Before provider-specific cache splits in the consume log.
	settledOutput *int // Actual completion count in the consume log, for alert classification only.
}

func (s *TextShadow) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// A complete image can exceed the local audit buffer, especially when
// repeated in the final SSE snapshot. A short or failed write is different.
func (s *TextShadow) captureWrite(n, size int, err error) bool {
	if err != nil || n != size {
		s.incomplete = true
		s.captureLimited = false
	} else if !s.incomplete && n > shadowMaxBytes-s.buf.Len() {
		s.incomplete = true
		s.captureLimited = true
	}
	return !s.incomplete
}

func (s *TextShadow) Write(p []byte) (int, error) {
	n, err := s.ResponseWriter.Write(p)
	if s.captureWrite(n, len(p), err) {
		s.buf.Write(p[:n])
	}
	return n, err
}

func (s *TextShadow) WriteString(p string) (int, error) {
	n, err := s.ResponseWriter.WriteString(p)
	if s.captureWrite(n, len(p), err) {
		s.buf.WriteString(p[:n])
	}
	return n, err
}

// The shared marker proves a prior successful request only. Its value carries
// no token count: every attempt uses its own supplier's current cache read.
const billingRepeatTTL = 5 * time.Minute

func textBillingFormat(format types.RelayFormat, mode int, group, name string) types.RelayFormat {
	if format == types.RelayFormatOpenAI && mode == relayconstant.RelayModeChatCompletions {
		if adapter := NativeChatFormat(group, name); adapter != "" {
			return adapter
		}
	}
	if format == types.RelayFormatOpenAIResponses && mode == relayconstant.RelayModeResponses {
		if _, adapter := ResponsesRoute(group, name); adapter != "" {
			return adapter
		}
	}
	return format
}

// StartTextShadow is opt-in. The private directory may contain purchase.json,
// mapping "channelID/model" to fee-inclusive CNY per million token expressions.
func StartTextShadow(c *gin.Context, format types.RelayFormat) *TextShadow {
	group, name := common.GetContextKeyString(c, constant.ContextKeyUsingGroup), common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
	format = textBillingFormat(format, relayconstant.Path2RelayMode(common.NormalizeRelayPath(c.Request.URL.Path)), group, name)
	nativeEnabled := os.Getenv("TEXT_BILLING_NATIVE_MODELS") != "" || (format == types.RelayFormatGemini && slices.Contains(textCatalog[group].IndependentGemini, name))
	native := format == types.RelayFormatClaude || format == types.RelayFormatGemini
	if format == types.RelayFormatGemini && !nativeEnabled {
		return nil
	}
	dir := os.Getenv("TEXT_BILLING_SHADOW_DIR")
	if dir == "" || (format != types.RelayFormatOpenAI && format != types.RelayFormatOpenAIResponses && !native) {
		return nil
	}
	stat, err := os.Stat(dir)
	if err != nil || !stat.IsDir() || stat.Mode().Perm()&0077 != 0 {
		return nil
	}
	if native && nativeEnabled {
		// Native inputs can be multimodal and Gemini carries the model in its URL.
		// Keep the existing request estimator and never copy response bodies.
		s := &TextShadow{ResponseWriter: c.Writer, dir: dir, native: format, bundle: shadowBundle{Started: time.Now().UTC()}}
		if data, err := os.ReadFile(filepath.Join(dir, "purchase.json")); err == nil {
			if common.Unmarshal(data, &s.prices) != nil {
				s.prices = nil
			}
		}
		c.Set(shadowKey, s)
		return s
	}
	bs, err := common.GetBodyStorage(c)
	if err != nil {
		return nil
	}
	c.Request.Body = io.NopCloser(bs)
	if bs.Size() > shadowMaxBytes {
		return nil
	}
	raw, err := bs.Bytes()
	if err != nil {
		return nil
	}
	root := gjson.ParseBytes(raw)
	model := root.Get("model").Str
	if model == "" || len(model) > 256 {
		return nil
	}
	s := &TextShadow{ResponseWriter: c.Writer, dir: dir, bundle: shadowBundle{Started: time.Now().UTC(), Model: model}}
	sale := &s.bundle.Customer
	s.unsupported = !root.Get("input").Exists() || root.Get("messages").Exists() || root.Get("prompt").Exists() || root.Get("background").Bool()
	if format == types.RelayFormatOpenAI {
		s.unsupported = !root.Get("messages").IsArray() || root.Get("input").Exists() || root.Get("prompt").Exists() ||
			root.Get("functions").Exists() || root.Get("audio").Exists() || root.Get("n").Int() > 1 || root.Get("web_search_options").Exists()
	}
	for _, tool := range root.Get("tools").Array() {
		// Responses settles completed images separately from text tokens.
		kind := tool.Get("type").Str
		if kind != "function" && !(format == types.RelayFormatOpenAIResponses && kind == dto.BuildInToolImageGeneration) {
			s.unsupported = true
			break
		}
	}
	sale.Status = "input_unavailable"
	if input, ok := textInputSize(model, raw, format == types.RelayFormatOpenAIResponses); ok {
		sale.Input = input
		sale.Status = "pending"
	}
	sale.ReasoningDisabled = root.Get("reasoning.effort").Str == "none" || root.Get("reasoning_effort").Str == "none" || root.Get("thinking.type").Str == "disabled"
	for _, k := range []string{"max_output_tokens", "max_completion_tokens", "max_tokens"} {
		if limit := root.Get(k).Int(); limit > 0 {
			sale.OutputLimit = limit
			break
		}
	}
	s.cache = common.RDB
	if !common.RedisEnabled {
		s.cache = nil
	}
	mac := hmac.New(sha256.New, []byte(common.CryptoSecret))
	fmt.Fprintf(mac, "text-billing:v1/%s/", format)
	mac.Write(raw)
	copy(s.fingerprint[:], mac.Sum(nil))
	if s.cache != nil && sale.Status == "pending" {
		s.prefixes = billingPrefixes(string(format), model, string(raw))
	}
	if data, err := os.ReadFile(filepath.Join(dir, "purchase.json")); err == nil {
		if common.Unmarshal(data, &s.prices) != nil {
			s.prices = nil
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, "extra-input.json")); err == nil {
		if common.Unmarshal(data, &s.policies) != nil {
			s.policies = nil
		}
	}
	c.Set(shadowKey, s)
	c.Writer = s
	return s
}

// Independent settlement is opt-in by exact client model. Never silently
// fall back to supplier totals when an enabled meter cannot start.
func (s *TextShadow) EnableSettlement(format types.RelayFormat, info *relaycommon.RelayInfo) *types.NewAPIError {
	if len(textCatalog) > 0 {
		if _, managed := managedTextGroup(info.UsingGroup, info.OriginModelName); !managed {
			return nil
		}
	}
	format = textBillingFormat(format, info.RelayMode, info.UsingGroup, info.OriginModelName)
	if format == types.RelayFormatClaude || format == types.RelayFormatGemini {
		enabled := format == types.RelayFormatGemini && slices.Contains(textCatalog[info.UsingGroup].IndependentGemini, info.OriginModelName)
		for m := range strings.SplitSeq(os.Getenv("TEXT_BILLING_NATIVE_MODELS"), ",") {
			if info.OriginModelName != "" && strings.TrimSpace(m) == info.OriginModelName {
				enabled = true
				break
			}
		}
		if !enabled {
			return nil
		}
		if s == nil || s.native != format || len(s.prices) == 0 || info.RequestId == "" {
			return types.NewErrorWithStatusCode(fmt.Errorf("native billing unavailable"), types.ErrorCodeModelPriceError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
		}
		s.bundle.Model = info.OriginModelName
		switch r := info.Request.(type) {
		case *dto.GeneralOpenAIRequest:
			s.bundle.Customer.OutputLimit = int64(r.GetMaxTokens())
		case *dto.OpenAIResponsesRequest:
			if r.MaxOutputTokens != nil {
				s.bundle.Customer.OutputLimit = int64(*r.MaxOutputTokens)
			}
		case *dto.ClaudeRequest:
			if r.MaxTokens != nil {
				s.bundle.Customer.OutputLimit = int64(*r.MaxTokens)
			}
		case *dto.GeminiChatRequest:
			if r.GenerationConfig.MaxOutputTokens != nil {
				s.bundle.Customer.OutputLimit = int64(*r.GenerationConfig.MaxOutputTokens)
			}
		}
		s.bundle.Customer.Status = "pending"
		s.active = true
		return nil
	}
	models := os.Getenv("TEXT_BILLING_INDEPENDENT_MODELS")
	if format == types.RelayFormatOpenAI && info.RelayMode == relayconstant.RelayModeChatCompletions {
		models = os.Getenv("TEXT_BILLING_INDEPENDENT_CHAT_MODELS")
	} else if format != types.RelayFormatOpenAIResponses {
		return nil
	}
	// The catalog opt-in is scoped to the client group and direct Responses.
	enabled := info.RelayMode == relayconstant.RelayModeResponses && format == types.RelayFormatOpenAIResponses &&
		slices.Contains(textCatalog[info.UsingGroup].IndependentResponses, info.OriginModelName)
	for model := range strings.SplitSeq(models, ",") {
		if info.OriginModelName != "" && strings.TrimSpace(model) == info.OriginModelName {
			enabled = true
			break
		}
	}
	if !enabled {
		return nil
	}
	if s == nil || s.cache == nil || (os.Getenv("CRYPTO_SECRET") == "" && os.Getenv("SESSION_SECRET") == "") || s.bundle.Model != info.OriginModelName || info.RequestId == "" || len(s.prices) == 0 {
		return types.NewErrorWithStatusCode(fmt.Errorf("independent billing unavailable"), types.ErrorCodeModelPriceError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	if s.unsupported || s.bundle.Customer.Status != "pending" || s.bundle.Customer.Input <= 0 || strings.HasPrefix(info.OriginModelName, "gpt-4o-audio") {
		return types.NewErrorWithStatusCode(fmt.Errorf("unsupported input for independent text billing"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	s.active = true
	return s.lookupRepeat(info)
}

// Freeze eligibility once, before reserving funds. A retry on another channel
// cannot use its own earlier attempt as evidence of a successful request.
func (s *TextShadow) lookupRepeat(info *relaycommon.RelayInfo) *types.NewAPIError {
	// Playground requests use a temporary token. Reserve ID zero for that
	// user's playground and keep rejecting missing API token identities.
	playground := info.IsPlayground && info.TokenId == 0
	if s.cache != nil && info.UserId > 0 && (info.TokenId > 0 || playground) {
		// Exclude node directory and channel. Isolate tenants, API keys, and
		// shadow-only traffic from independent settlements.
		s.cacheKey = "billing:repeat:v1:" + common.GenerateHMAC(fmt.Sprintf("billing:repeat:v1/%t/%d/%d/%x", s.active, info.UserId, info.TokenId, s.fingerprint))
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		if !s.lookupPrefixes(ctx, fmt.Sprintf("%t/%d/%d/", s.active, info.UserId, info.TokenId)) {
			s.cacheKey = ""
			if s.active {
				return types.NewErrorWithStatusCode(fmt.Errorf("billing cache unavailable"), types.ErrorCodeModelPriceError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
			}
			common.SysError("text billing shadow cache unavailable")
		}
	} else if s.active {
		return types.NewErrorWithStatusCode(fmt.Errorf("billing cache identity unavailable"), types.ErrorCodeModelPriceError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	s.bundle.Customer.PriorSuccess = s.repeat
	return nil
}

func IndependentPromptTokens(c *gin.Context) (int, bool) {
	v, _ := c.Get(shadowKey)
	s, _ := v.(*TextShadow)
	if s == nil || !s.active || s.native != "" {
		return 0, false
	}
	return s.bundle.Customer.Input, true
}

// Check the selected group again on each attempt. An auto-group retry must
// not change the billing contract underneath an already reserved request.
func (s *TextShadow) CheckRouteBilling(info *relaycommon.RelayInfo, channel int) *types.NewAPIError {
	if len(textCatalog) == 0 {
		return nil
	}
	if r := reviewPool(info.UsingGroup, info.OriginModelName); r != nil && channel == r.Primary {
		if s != nil && info.RelayMode == relayconstant.RelayModeResponses && info.TieredBillingSnapshot != nil && info.TieredBillingSnapshot.BillingMode == "tiered_expr" && s.bundle.Model == info.OriginModelName {
			price := s.prices[fmt.Sprintf("%d/%s", channel, info.OriginModelName)]
			if _, err := billingexpr.CompileFromCache(price); err == nil && price != "" {
				return nil
			}
		}
		return types.NewErrorWithStatusCode(fmt.Errorf("review route billing unavailable"), types.ErrorCodeModelPriceError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	g, managed := managedTextGroup(info.UsingGroup, info.OriginModelName)
	if !managed && (s == nil || !s.active) {
		return nil
	}
	// A direct generation uses the image request snapshot, never the text ledger.
	if managed && info.RelayMode == relayconstant.RelayModeImagesGenerations && (s == nil || !s.active) {
		r, snap := g.ImageGeneration, info.TieredBillingSnapshot
		if r != nil && r.Model == info.OriginModelName && snap != nil && snap.ModelName == r.Model &&
			snap.EstimatedBillingUnit == billingexpr.BillingUnitRequest && snap.QuotaPerUnit > 0 &&
			(g.Ratio == 0 || snap.GroupRatio == g.Ratio*common.CurrentLinePricing().ModelMultiplier(info.UsingGroup, r.Model)) {
			for _, ch := range r.channels(nil, nil) {
				if ch.Id == channel {
					return nil
				}
			}
		}
	}
	if managed && s != nil && s.active && info.TieredBillingSnapshot != nil &&
		(g.Ratio == 0 || info.TieredBillingSnapshot.GroupRatio == g.Ratio) {
		policy := s.policies[fmt.Sprintf("%d/%s", channel, info.OriginModelName)]
		var responsePath string
		if info.RelayMode == relayconstant.RelayModeResponses {
			path, native := ResponsesRoute(info.UsingGroup, info.OriginModelName)
			if native != s.native {
				return types.NewErrorWithStatusCode(fmt.Errorf("incompatible responses billing format"), types.ErrorCodeModelPriceError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
			}
			responsePath = path
		}
		for _, r := range g.Models[info.OriginModelName] {
			if responsePath != "" && r.Path != responsePath {
				continue
			}
			if info.RelayMode == relayconstant.RelayModeChatCompletions && (r.Path != "/v1/chat/completions" || r.ChatAdapter != s.native) {
				continue
			}
			if r.Channel != channel {
				continue
			}
			if r.ShortMargin && (!policy.ShortExcessMargin80 || policy.ShortInputLimit != 512 || policy.CNYPerUnit != 7.3 || info.TieredBillingSnapshot.QuotaPerUnit != 500000) {
				break
			}
			return nil
		}
	}
	return types.NewErrorWithStatusCode(fmt.Errorf("text route billing unavailable"), types.ErrorCodeModelPriceError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
}

func (s *TextShadow) Begin(info *relaycommon.RelayInfo, channel int) *types.NewAPIError {
	if s == nil || (s.native != "" && !s.active) {
		return nil
	}
	if s.active {
		if s.bundle.Customer.Status != "pending" {
			return types.NewErrorWithStatusCode(fmt.Errorf("text billing already finalized"), types.ErrorCodeModelPriceError, http.StatusInternalServerError, types.ErrOptionWithSkipRetry())
		}
		key := fmt.Sprintf("%d/%s", channel, s.bundle.Model)
		expr, policy := s.prices[key], s.policies[key]
		if policy.ShortExcessMargin80 && (policy.ShortInputLimit <= 0 || policy.ShortInputLimit > 512 ||
			!(policy.CNYPerUnit > 0) || math.IsInf(policy.CNYPerUnit, 0)) {
			return types.NewErrorWithStatusCode(fmt.Errorf("invalid short margin policy"), types.ErrorCodeModelPriceError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
		}
		snap := info.TieredBillingSnapshot
		if _, err := billingexpr.CompileFromCache(expr); err != nil || expr == "" || snap == nil || snap.BillingMode != "tiered_expr" || snap.TaskUsageBilling || billingexpr.UsesFixedPricingByHash(snap.ExprString, snap.ExprHash) {
			return types.NewErrorWithStatusCode(fmt.Errorf("independent text prices unavailable"), types.ErrorCodeModelPriceError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
		}
	}
	if len(s.bundle.Attempts) == 0 {
		s.bundle.UserID, s.bundle.TokenID = info.UserId, info.TokenId
		s.bundle.RequestID = info.RequestId
		if !s.active {
			s.lookupRepeat(info)
		}
	}
	info.ResponsesUsageEstimated = false
	s.snap = nil
	if info.TieredBillingSnapshot != nil {
		snap := *info.TieredBillingSnapshot
		s.snap = &snap
	}
	if (s.buf.Len() > 0 || s.captureLimited) && len(s.bundle.Attempts) > 0 {
		s.incomplete = true
		s.captureLimited = false
	}
	s.bundle.Customer.OldQuota = nil
	s.bundle.Attempts = append(s.bundle.Attempts, shadowPurchase{Attempt: info.RetryIndex, Channel: channel, Failed: true})
	return nil
}

// RecordUnconfirmedPurchase preserves evidence when the gateway loses the
// response after sending a request. Neither event proves a supplier charge.
func RecordUnconfirmedPurchase(c *gin.Context, status int) {
	value, _ := c.Get(shadowKey)
	s, _ := value.(*TextShadow)
	if s == nil || len(s.bundle.Attempts) == 0 {
		return
	}
	p := &s.bundle.Attempts[len(s.bundle.Attempts)-1]
	switch status {
	case 0:
		p.CanceledBeforeHeaders = true
	case http.StatusGatewayTimeout, 524:
		p.UpstreamTimeout = status
	}
}

func (s *TextShadow) End(success bool) {
	if s == nil {
		return
	}
	if len(s.bundle.Attempts) > 0 {
		p := &s.bundle.Attempts[len(s.bundle.Attempts)-1]
		p.Failed = !success || (p.Failed && p.Usage != nil)
	}
}

func shadowUsageFrom(u *dto.Usage, claude, estimated bool) *shadowUsage {
	if u == nil {
		return nil
	}
	d := u.PromptTokensDetails
	reasoning := u.CompletionTokenDetails.ReasoningTokens
	if u.OutputTokensDetails != nil && u.OutputTokensDetails.ReasoningTokens != 0 {
		if reasoning != 0 && reasoning != u.OutputTokensDetails.ReasoningTokens {
			return nil
		}
		reasoning = u.OutputTokensDetails.ReasoningTokens
	}
	if d.ImageTokens != 0 || d.AudioTokens != 0 || u.CompletionTokenDetails.AudioTokens != 0 || u.CompletionTokenDetails.ImageTokens != 0 {
		return nil
	}
	if d.CacheWriteTokens < 0 || d.CacheCreationInputTokens < 0 || d.CachedCreationTokens < 0 {
		return nil
	}
	w := d.CacheCreationTokensTotal()
	if d.CacheWriteTokensDetails != nil && (d.CacheWriteTokensDetails.TTL12hTokens < 0 || d.CacheWriteTokensDetails.TTL12hTokens > w) {
		return nil
	}
	if claude {
		if u.ClaudeCacheCreation5mTokens < 0 || u.ClaudeCacheCreation1hTokens < 0 || u.ClaudeCacheCreation5mTokens > math.MaxInt32-u.ClaudeCacheCreation1hTokens {
			return nil
		}
		w = max(w, u.ClaudeCacheCreation5mTokens+u.ClaudeCacheCreation1hTokens)
	}
	return &shadowUsage{Input: u.PromptTokens, Output: u.CompletionTokens, Read: d.CachedTokens, Write: w, Write1h: u.ClaudeCacheCreation1hTokens, Write12h: d.CacheWrite12hTokens(), Reasoning: reasoning, Claude: claude, Estimated: estimated}
}

func (u *shadowUsage) valid() bool {
	if u == nil {
		return false
	}
	for _, n := range []int{u.Input, u.Output, u.Read, u.Write, u.Write1h, u.Write12h, u.Reasoning} {
		if n < 0 || n > math.MaxInt32 {
			return false
		}
	}
	return u.Reasoning <= u.Output && u.Write1h <= u.Write-u.Write12h &&
		(u.Claude && u.Write12h == 0 || !u.Claude && u.Write1h == 0 && u.Read <= u.Input-u.Write) &&
		(u.Input > 0 || u.Output > 0 || u.Read > 0 || u.Write > 0)
}

func (p *shadowPurchase) price(expr string) {
	p.CostCNY = nil
	u := p.Usage
	if !u.valid() || u.Estimated || expr == "" {
		return
	}
	p.PriceHash = billingexpr.ExprHashString(expr)
	vars := billingexpr.UsedVarsByHash(expr, p.PriceHash)
	// Require explicit prices for observed cache buckets, including zero.
	short := u.Write - u.Write1h - u.Write12h
	if u.Read > 0 && !vars["cr"] || short > 0 && !vars["cc"] || u.Write1h > 0 && !vars["cc1h"] || u.Write12h > 0 && !vars["cc12h"] {
		return
	}
	length := float64(u.Input)
	if u.Claude {
		length += float64(u.Read) + float64(u.Write)
	}
	params := billingexpr.TokenParams{Len: length, P: length - float64(u.Read) - float64(u.Write), C: float64(u.Output), CR: float64(u.Read), CC: float64(short), CC1h: float64(u.Write1h), CC12h: float64(u.Write12h)}
	raw, _, err := billingexpr.RunExprByHash(expr, p.PriceHash, params)
	if err == nil && raw >= 0 && !math.IsInf(raw, 0) {
		cost := raw / 1e6
		p.CostCNY = &cost
	}
}

func (s *TextShadow) observe(info *relaycommon.RelayInfo, usage *dto.Usage, claude, local bool, old int) {
	if len(s.bundle.Attempts) == 0 {
		return
	}
	p := &s.bundle.Attempts[len(s.bundle.Attempts)-1]
	if p.Attempt != info.RetryIndex {
		return
	}

	p.Failed = info.StreamStatus.ResponseFailed()
	p.Usage = shadowUsageFrom(effectiveBillingUsage(usage), claude, local || info.ResponsesUsageEstimated || usage != nil && usage.BillingUsage != nil && usage.BillingUsage.Estimated)
	p.price(s.prices[fmt.Sprintf("%d/%s", p.Channel, s.bundle.Model)])
	if !s.active {
		s.bundle.Customer.OldQuota = &old
	}
}

func (s *shadowSale) measure(u *shadowUsage, repeat bool) {
	if !u.valid() || s.Input < 0 || s.Input > math.MaxInt32 {
		s.Status = "usage_unavailable"
		return
	}
	if u.Estimated {
		s.Status = "usage_estimated"
		return
	}
	// OpenAI includes cache traffic in input. Claude reports it separately.
	total := int64(u.Input)
	if u.Claude {
		total += int64(u.Read) + int64(u.Write)
	}
	s.ProportionalRead = 0
	if total > 0 {
		s.ProportionalRead = int((int64(s.Input)*int64(u.Read) + total/2) / total)
	}
	if repeat {
		s.VerifiedPrefix = s.Input
	}
	s.Read = min(s.ProportionalRead, s.VerifiedPrefix)
	s.UnverifiedRead = s.Read < s.ProportionalRead
	// Reasoning is a subset of supplier output. Charge it exactly once on top
	// of independently counted visible output, even if effort was set to none.
	s.Reasoning = u.Reasoning
	s.OverLimit = s.OutputLimit > 0 && max(int64(u.Output), int64(s.Visible)+int64(s.Reasoning)) > s.OutputLimit
	s.Status = "measured"
}

func (s *TextShadow) selectShortUsage(info *relaycommon.RelayInfo) {
	sale := &s.bundle.Customer
	p := &s.bundle.Attempts[len(s.bundle.Attempts)-1]
	limit := s.policies[fmt.Sprintf("%d/%s", p.Channel, s.bundle.Model)].ShortInputLimit
	if sale.Input <= limit {
		sale.UpstreamBilled = s.trustedUsage(info)
	}
}

func (s *TextShadow) trustedUsage(info *relaycommon.RelayInfo) *shadowUsage {
	sale := &s.bundle.Customer
	p := &s.bundle.Attempts[len(s.bundle.Attempts)-1]
	if sale.Input <= 0 || s.unsupported || s.incomplete ||
		sale.Review != "" || sale.OverLimit || p.Failed || p.CostCNY == nil || !textBillingCompleted(info) {
		return nil
	}
	u := p.Usage
	if !u.valid() || u.Claude || u.Estimated || u.Input == 0 || u.Output == 0 ||
		u.Input > math.MaxInt32-u.Output || s.snap == nil || s.snap.TaskUsageBilling {
		return nil
	}
	// A cache hit is already part of the supplier's input. Do not scale it
	// again by local prefix length, or charge it as uncached input.
	vars := billingexpr.UsedVarsByHash(s.snap.ExprString, s.snap.ExprHash)
	if !vars["p"] || !vars["c"] || u.Read > 0 && !vars["cr"] ||
		u.Write > u.Write12h && !vars["cc"] || u.Write12h > 0 && !vars["cc12h"] {
		sale.Review = "usage_price_unavailable"
		return nil
	}
	return u
}

// The local quote is diagnostic only. Purchase prices and prefix history
// must never change the retail tariff for a complete supplier invoice.
func (s *TextShadow) upstreamInvoice(info *relaycommon.RelayInfo, local *dto.Usage) *dto.Usage {
	sale := &s.bundle.Customer
	p := s.bundle.Attempts[len(s.bundle.Attempts)-1]
	u := p.Usage
	// Stream termination and local buffer limits do not invalidate reported usage.
	if !u.valid() || u.Estimated || u.Claude ||
		u.Input > math.MaxInt32-u.Output {
		if sale.Review == "" {
			sale.Review = "usage_unverified"
		}
		return local
	}
	snap := info.TieredBillingSnapshot
	vars := billingexpr.UsedVarsByHash(snap.ExprString, snap.ExprHash)
	if sale.Review != "output_unavailable" {
		if quote, err := evaluateTieredUsage(info, BuildTieredTokenParams(local, false, vars)); err == nil && quote.Clamp == nil {
			sale.LocalQuote = common.GetPointer(quote.ActualQuotaAfterGroup)
		}
	}
	// A verified statement replaces missing or truncated local output.
	if p.SixonerBillID > 0 && (sale.Review == "output_unavailable" || sale.Review == "output_limit") {
		sale.Review = ""
		sale.OverLimit = false
	}
	invoice := *u
	if sale.OutputLimit > 0 && int64(invoice.Output) > sale.OutputLimit {
		sale.OverLimit = true
		sale.Review = "output_limit_actual"
	}
	sale.UpstreamBilled = &invoice
	sale.Reasoning = invoice.Reasoning
	sale.NativeInput = &nativeInputComparison{Estimate: sale.Input, Reported: u.Input}
	if sale.Input > 0 {
		sale.NativeInput.DeviationPercent = 100 * float64(u.Input-sale.Input) / float64(sale.Input)
	}
	return sale.billableUsage()
}

func (s *shadowSale) billableUsage() *dto.Usage {
	input, output, read := s.Input, s.Visible+s.Reasoning, s.Read
	customer := &dto.Usage{UsageSemantic: "openai"}
	if u := s.UpstreamBilled; u != nil {
		input, output, read = u.Input, u.Output, u.Read
		customer.PromptTokensDetails.CacheWriteTokens = u.Write
		if u.Write12h > 0 {
			customer.PromptTokensDetails.CacheWriteTokensDetails = &dto.CacheWriteTokenDetails{TTL12hTokens: u.Write12h}
		}
	}
	customer.PromptTokens, customer.CompletionTokens = input, output
	customer.TotalTokens = input + output
	customer.PromptTokensDetails.CachedTokens = read
	customer.CompletionTokenDetails.ReasoningTokens = s.Reasoning
	return customer
}

func (s *shadowSale) quote(snap *billingexpr.BillingSnapshot, request billingexpr.RequestInput) *billingexpr.TieredResult {
	if s.Status != "measured" {
		return nil
	}
	if snap == nil || snap.TaskUsageBilling {
		s.Status = "price_unavailable"
		return nil
	}
	s.PriceHash = snap.ExprHash
	s.GroupRatio = snap.GroupRatio
	customer := s.billableUsage()
	customer.CompletionTokens -= s.Reasoning
	params := BuildTieredTokenParams(customer, false, billingexpr.UsedVarsByHash(snap.ExprString, snap.ExprHash))
	base, err := billingexpr.ComputeTieredQuotaWithRequest(snap, params, request)
	if err != nil || base.Clamp != nil {
		s.Status = "price_error"
		return nil
	}
	params.C += float64(s.Reasoning)
	result, err := billingexpr.ComputeTieredQuotaWithRequest(snap, params, request)
	if err != nil || result.Clamp != nil {
		s.Status = "price_error"
		return nil
	}
	s.VisibleOnlyQuota = &base.ActualQuotaAfterGroup
	s.ReasoningQuota = common.GetPointer(result.ActualQuotaAfterGroup - base.ActualQuotaAfterGroup)
	s.NewQuota = &result.ActualQuotaAfterGroup
	s.Status = "shadow"
	return &result
}

// Native usage is already normalized by the protocol adapter. Preserve
// disjoint Claude buckets and inclusive Gemini inputs for tier evaluation.
// Never estimate missing procurement or apply the GPT short-request policy.
func (s *TextShadow) nativeUsage(billed *dto.Usage) *dto.Usage {
	sale := &s.bundle.Customer
	p := &s.bundle.Attempts[len(s.bundle.Attempts)-1]
	u := p.Usage
	sale.Status = "native"
	if billed == nil || !u.valid() || (s.native == types.RelayFormatClaude) != u.Claude ||
		s.native == types.RelayFormatGemini && billed.UsageSemantic != dto.BillingUsageSemanticGemini ||
		u.Input > math.MaxInt32-u.Output || u.Claude && u.Input+u.Output > math.MaxInt32-u.Read-u.Write {
		sale.Review = "native_usage_unverified"
		return &dto.Usage{}
	}
	if u.Estimated {
		sale.Review = "usage_estimated"
		return billed
	}
	if p.CostCNY == nil {
		sale.Review = "cost_unknown"
	}
	invoice := *u
	sale.UpstreamBilled = &invoice
	sale.Input = u.Input
	if u.Claude {
		sale.Input += u.Read + u.Write
	}
	sale.Read = u.Read
	sale.Reasoning = u.Reasoning
	if sale.OutputLimit > 0 && int64(u.Output) > sale.OutputLimit {
		sale.OverLimit = true
		sale.Review = "output_limit_actual"
	}
	return billed
}

func (s *TextShadow) customerUsage(interrupted bool) *dto.Usage {
	sale := &s.bundle.Customer
	purchase := &s.bundle.Attempts[len(s.bundle.Attempts)-1]
	u := purchase.Usage
	sale.Status = "independent"
	visible, ok := shadowOutput(s.bundle.Model, s.buf.Bytes())
	if purchase.Failed && !ok {
		sale.Review = "failed"
		return &dto.Usage{UsageSemantic: "openai"}
	}
	if !ok || s.incomplete {
		sale.Review = "output_unavailable"
		// Role and lifecycle events alone do not establish delivery. A verified
		// supplier invoice still supersedes this local fallback.
		if s.buf.Len() == 0 || (interrupted && !ok && !s.captureLimited) {
			return &dto.Usage{UsageSemantic: "openai"}
		}
		if s.incomplete {
			return &dto.Usage{PromptTokens: sale.Input, TotalTokens: sale.Input, UsageSemantic: "openai"}
		}
	} else {
		sale.Visible = visible
	}
	if !u.valid() || u.Estimated {
		sale.Review = "usage_unverified"
	} else {
		sale.measure(u, s.repeat)
		sale.Status = "independent"
		if sale.OverLimit {
			sale.Review = "output_limit"
			sale.Reasoning = min(sale.Reasoning, int(max(int64(0), sale.OutputLimit-int64(sale.Visible))))
		}
	}
	if purchase.CostCNY == nil && sale.Review == "" {
		sale.Review = "cost_unknown"
	}
	return sale.billableUsage()
}

func (s *TextShadow) Finish(c *gin.Context, info *relaycommon.RelayInfo) {
	if s == nil {
		return
	}
	if s.native == "" {
		c.Writer = s.ResponseWriter
	}
	if info == nil || len(s.bundle.Attempts) == 0 || s.bundle.RequestID == "" {
		return
	}
	for _, attempt := range s.bundle.Attempts {
		if attempt.CostCNY != nil && *attempt.CostCNY > 0 {
			InventorySignal(attempt.Channel, *attempt.CostCNY)
		}
	}
	sale := &s.bundle.Customer
	last := s.bundle.Attempts[len(s.bundle.Attempts)-1]
	switch {
	case s.active:
		if sale.Status == "pending" {
			sale.Status = "unsettled"
			if last.Failed {
				sale.Status = "failed"
			}
		}
	case last.Failed:
		sale.Status = "failed"
	case s.incomplete:
		sale.Status = "incomplete"
	case sale.Status == "pending":
		visible, ok := shadowOutput(s.bundle.Model, s.buf.Bytes())
		if !ok {
			sale.Status = "output_unavailable"
			break
		}
		sale.Visible = visible
		sale.measure(last.Usage, s.repeat)
		s.selectShortUsage(info)
		var request billingexpr.RequestInput
		if info.BillingRequestInput != nil {
			request = *info.BillingRequestInput
		}
		sale.quote(s.snap, request)
	}
	successful := !last.Failed && !s.incomplete && textBillingCompleted(info)
	if s.cacheKey != "" && successful && sale.Review == "" && !sale.OverLimit && (sale.Status == "shadow" || sale.Status == "settled") {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		_, err := s.cache.Pipelined(ctx, func(p redis.Pipeliner) error {
			p.Set(ctx, s.cacheKey, "1", billingRepeatTTL)
			for _, marker := range s.prefixes {
				p.Set(ctx, marker.key, "1", billingRepeatTTL)
			}
			return nil
		})
		if err != nil {
			sale.CacheWriteFailed = true
			common.SysError(fmt.Sprintf("cannot store billing repeat marker for request %s", s.bundle.RequestID))
		}
	}
	// Estimate deviation is audit evidence for reconciliation, not a billing failure.
	alert := s.billingAlert(successful)
	if alert.unmetered && info.IsStream && info.ChannelMeta != nil && info.StreamStatus.OutcomeSnapshot().EndReason == relaycommon.StreamEndReasonClientGone &&
		((last.Channel == 8 && strings.TrimSuffix(info.ChannelBaseUrl, "/") == "https://kumoapi.com") ||
			(last.Channel == 37 && strings.TrimSuffix(info.ChannelBaseUrl, "/") == "https://direct-vapi.chuangxiangai.asia")) {
		alert.disconnect = last.Channel
		alert.sale = s.bundle.RequestID
	}
	alert.queue(15 * time.Minute)
	if err := s.publish(); err != nil {
		common.SysError(fmt.Sprintf("cannot publish text billing ledger for request %s: %v", s.bundle.RequestID, err))
	}
}

func (s *TextShadow) publish() error {
	data, err := common.Marshal(s.bundle)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(s.dir, ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	path := filepath.Join(s.dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(s.bundle.RequestID))))
	return os.Link(file.Name(), path)
}

func textBillingCompleted(info *relaycommon.RelayInfo) bool {
	outcome := info.StreamStatus.OutcomeSnapshot()
	completed := outcome.Response == relaycommon.ResponseOutcomeCompleted || (!outcome.ExpectsTerminal && outcome.Response == relaycommon.ResponseOutcomeUnknown)
	return !outcome.HasErrors && completed && info.StreamStatus.IsNormalEnd()
}

// Collection benchmark for alerts and historical statement verification.
const (
	targetMargin      = 0.80
	collectionRate    = 0.060025
	managedCNYPerUnit = 7.30
)

func marginQuota(cost decimal.Decimal, quotaPerUnit, cnyPerUnit float64) decimal.Decimal {
	numerator := cost.Mul(decimal.NewFromFloat(quotaPerUnit))
	denominator := decimal.NewFromFloat(1 - targetMargin - collectionRate).Mul(decimal.NewFromFloat(cnyPerUnit))
	quota, remainder := numerator.QuoRem(denominator, 0)
	if remainder.IsPositive() {
		quota = quota.Add(decimal.NewFromInt(1))
	}
	return quota
}

// Keep the normal cost/sale ratio, capped at an 80% after-fee margin.
// Pre-policy receipts have no normal quote and retain their fixed target.
func (a managedMarginAdjustment) target() (float64, bool) {
	if a.NormalCostCNY == 0 && a.NormalSaleCNY == 0 {
		return targetMargin, true
	}
	if !(a.NormalCostCNY > 0 && a.NormalSaleCNY > 0) || math.IsInf(a.NormalSaleCNY, 0) {
		return 0, false
	}
	rate := 1 - collectionRate - a.NormalCostCNY/a.NormalSaleCNY
	return min(rate, targetMargin), rate > 0
}

func (a managedMarginAdjustment) tokenQuota(cost decimal.Decimal) decimal.Decimal {
	if a.TargetMargin == targetMargin {
		return marginQuota(cost, a.QuotaPerUnit, a.CNYPerUnit)
	}
	// Use the frozen ratio directly instead of subtracting a rounded margin.
	numerator := cost.Mul(decimal.NewFromFloat(a.NormalSaleCNY)).Mul(decimal.NewFromFloat(a.QuotaPerUnit))
	denominator := decimal.NewFromFloat(a.NormalCostCNY).Mul(decimal.NewFromFloat(a.CNYPerUnit))
	// Remove sub-billionth quota noise from floating point expression results.
	return numerator.DivRound(denominator, 9).Ceil()
}
