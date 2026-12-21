package service

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// A receipt is opt-in at the time of the original sale. Switching a worker
// from preview to apply must never turn an old preview into a debit.
type disconnectReceipt struct {
	Mode         string
	Estimate     int
	Purchase     string
	QuotaPerUnit float64
}

// The private, short-lived allowlist binds accrual and statement settlement
// to the same test credential. Neither request headers nor a global apply
// switch can authorize a charge.
func textProbeEnabled(uid, tid int) bool {
	dir := os.Getenv("TEXT_BILLING_SHADOW_DIR")
	if uid <= 0 || tid <= 0 || !filepath.IsAbs(dir) {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(dir, "settlement-probe.json"))
	var scope struct {
		UserID, TokenID int
		Until           int64
	}
	now := time.Now().Unix()
	return err == nil && common.Unmarshal(raw, &scope) == nil && scope.UserID == uid && scope.TokenID == tid && scope.Until > now && scope.Until <= now+3600
}

func disconnectMode(uid, tid int) string {
	if textProbeEnabled(uid, tid) {
		return "apply"
	}
	if os.Getenv("DISCONNECT_BILLING_MODE") == "preview" {
		return "preview"
	}
	return ""
}

func (s *TextShadow) recordDisconnect(other *model.LogOther, info *relaycommon.RelayInfo, summary textQuotaSummary) {
	if !info.IsStream || info.StreamStatus == nil || info.StreamStatus.EndReason != relaycommon.StreamEndReasonClientGone {
		return
	}
	mode := disconnectMode(info.UserId, info.TokenId)
	if mode == "" {
		return
	}
	sale := s.bundle.Customer
	snap := info.TieredBillingSnapshot
	if s.native != types.RelayFormatGemini || info.IsPlayground || info.BillingSource != BillingSourceWallet || info.Billing == nil || info.QuotaClamp != nil ||
		sale.Status != "settled" || len(s.bundle.Attempts) != 1 || !summary.ToolCallSurchargeQuota.IsZero() || len(summary.ToolSurchargeItems) > 0 || summary.AudioTokens != 0 || summary.ImageTokens != 0 ||
		info.StreamStatus.ResponseOutcome() != "" || info.StreamStatus.HasErrors() || snap == nil || snap.TaskUsageBilling || snap.QuotaPerUnit != 500000 ||
		(info.ChannelId != 48 || s.bundle.Model != "gemini-4-neon") && (info.ChannelId != 15 || s.bundle.Model != "gemini-4-hydrogen") {
		return
	}
	p := s.bundle.Attempts[0]
	id, err := uuid.Parse(p.UpstreamRequestID)
	if err != nil || id == uuid.Nil || id.String() != p.UpstreamRequestID || p.RequestIDHeader != "X-Request-Id" {
		queueTextAlert(fmt.Sprintf("🟠 断流账单缺少可核对的上游编号 · 渠道 #%d\n请人工复核，未补扣", info.ChannelId), 15*time.Minute)
		return
	}
	other.SetAdmin("disconnect_receipt", disconnectReceipt{Mode: mode, Estimate: info.GetEstimatePromptTokens(), QuotaPerUnit: snap.QuotaPerUnit, Purchase: s.prices[fmt.Sprintf("%d/%s", info.ChannelId, s.bundle.Model)]})
}

type disconnectInvoice struct {
	Source     string `json:"billing_source"`
	Mode       string `json:"billing_mode"`
	Expression string `json:"expr_b64"`
	Stream     struct {
		End    string `json:"end_reason"`
		Status string `json:"status"`
	} `json:"stream_status"`
	Admin struct {
		Receipt  *disconnectReceipt `json:"disconnect_receipt"`
		Sale     shadowSale         `json:"customer_ledger"`
		Attempts []shadowPurchase   `json:"purchase_attempts"`
	} `json:"admin_info"`
}

// These providers use a single additive text tier. Reject request-dependent,
// time-dependent, fixed and multimodal rules instead of replaying partial facts.
const statementTerm = `(?:p|c|cr|ai)\s*\*\s*[0-9]+(?:\.[0-9]+)?`

var statementTariff = regexp.MustCompile(`^tier\("[^"]+",\s*` + statementTerm + `(?:\s*\+\s*` + statementTerm + `)*\)$`)

// Only replay the original, self-contained token tariff. A statement is
// procurement evidence, never the price charged to the customer.
func (d disconnectInvoice) quota(log model.Log, b statementCharge, apply bool) (int, error) {
	r, s := d.Admin.Receipt, d.Admin.Sale
	if r == nil || r.Mode != "apply" && (apply || r.Mode != "preview") || r.QuotaPerUnit != 500000 || r.Estimate <= 0 {
		return 0, model.ErrStatementReview
	}
	if !log.IsStream || log.Quota < 0 || log.UpstreamRequestId != b.ref || log.RequestId == b.ref || d.Source != "wallet" || d.Mode != "tiered_expr" ||
		d.Stream.End != "client_gone" || d.Stream.Status != "error" || len(d.Admin.Attempts) != 1 {
		return 0, model.ErrStatementReview
	}
	if s.Status != "settled" || s.ManagedMargin != nil || s.SettledQuota == nil || *s.SettledQuota != log.Quota || s.NewQuota == nil || *s.NewQuota != log.Quota ||
		s.GroupRatio <= 0 || s.OverLimit || s.OutputLimit < 0 || s.Review != "" && s.Review != "native_usage_unverified" {
		return 0, model.ErrStatementReview
	}
	if b.input <= 0 || b.output <= 0 || b.input > common.MaxQuota-b.output || !b.cost.IsPositive() ||
		(nativeInputComparison{Estimate: r.Estimate, Reported: b.input}).excessTokens() > 0 {
		return 0, model.ErrStatementReview
	}
	p := d.Admin.Attempts[0]
	if p.Attempt != 0 || p.Failed || p.Channel != log.ChannelId || p.RequestIDHeader != "X-Request-Id" || p.UpstreamRequestID != b.ref ||
		log.PromptTokens < 0 || log.CompletionTokens < 0 || log.PromptTokens > b.input || log.CompletionTokens > b.output ||
		(log.ChannelId != 48 || log.ModelName != "gemini-4-neon") && (log.ChannelId != 15 || log.ModelName != "gemini-4-hydrogen") {
		return 0, model.ErrStatementReview
	}
	if u := p.Usage; u != nil && (u.Read != 0 || u.Write != 0 || u.Claude || u.Write1h != 0 || u.Write12h != 0 || u.Input < 0 || u.Output < 0 ||
		(!u.Estimated && (u.Input > b.input || u.Output > b.output))) {
		return 0, model.ErrStatementReview
	}
	expr, err := base64.StdEncoding.DecodeString(d.Expression)
	if err != nil || len(expr) == 0 || billingexpr.ExprHashString(string(expr)) != s.PriceHash || !statementTariff.Match(expr) || !statementTariff.MatchString(r.Purchase) {
		return 0, model.ErrStatementReview
	}
	params := billingexpr.TokenParams{P: float64(b.input), Len: float64(b.input), C: float64(b.output)}
	raw, _, err := billingexpr.RunExpr(r.Purchase, params)
	// The normalized supplier CSV rounds to millionths of a credit.
	if err != nil || !(raw > 0) || raw > 1e12 || decimal.NewFromFloat(raw).Shift(-6).Sub(b.cost).Abs().GreaterThan(decimal.New(1, -6)) {
		return 0, model.ErrStatementReview
	}
	if s.OutputLimit > 0 {
		params.C = min(params.C, float64(s.OutputLimit))
	}
	snap := billingexpr.BillingSnapshot{ExprString: string(expr), ExprHash: s.PriceHash, GroupRatio: s.GroupRatio, QuotaPerUnit: r.QuotaPerUnit, BillingMode: d.Mode}
	result, err := billingexpr.ComputeTieredQuota(&snap, params)
	if err != nil || result.Clamp != nil || result.BillingUnit != billingexpr.BillingUnitToken || result.ActualQuotaAfterGroup <= 0 {
		return 0, model.ErrStatementReview
	}
	return result.ActualQuotaAfterGroup, nil
}
