package controller

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/checkout/session"
)

func fdeLimits() model.FDELimits {
	return model.FDELimits{
		Single:  int64(common.GetEnvOrDefault("FDE_MAX_TOPUP_CNY", 500)),
		Daily:   int64(common.GetEnvOrDefault("FDE_MAX_24H_CNY", 0)),
		Warn:    int64(common.GetEnvOrDefault("FDE_ALERT_24H_CNY", 1000)),
		Pending: int64(common.GetEnvOrDefault("FDE_MAX_PENDING", 5)),
	}
}

// Owned by the master reconciliation loop. Rotate only after a complete
// scan, so pagination and timeouts do not reset an order's failure streak.
type fdeReconciliationFailures struct {
	queryFailed       bool
	previous, current map[int]bool
}

func (f *fdeReconciliationFailures) record(mode string, id int, stage string, err error) {
	repeated := f.queryFailed
	reason := "reconciliation_query_failed"
	if id == 0 {
		f.queryFailed = true
	} else {
		reason = "reconciliation_deferred"
		repeated = f.previous[id]
		if f.current == nil {
			f.current = make(map[int]bool)
		}
		f.current[id] = true
	}
	common.SysError(common.LogText("Stripe reconciliation mode=%s order=%d stage=%s cause=%s repeated=%t", mode, id, stage, fdeFailureCause(err), repeated))
	if repeated {
		fdeAlert(mode, reason, id)
	}
}

// SDK errors and request URLs may contain session IDs or payment details.
func fdeFailureCause(err error) string {
	var remote *stripe.Error
	var network net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, model.ErrPaymentMethodMismatch):
		return "mismatch"
	case errors.As(err, &remote):
		return "stripe_http_" + strconv.Itoa(remote.HTTPStatusCode)
	case errors.As(err, &network):
		if network.Timeout() {
			return "timeout"
		}
		return "network"
	default:
		return "other"
	}
}

// Use a local collector only. Payloads contain no Stripe objects, secrets,
// user contact details or session identifiers. Never follow redirects.
var fdeAlertClient = &http.Client{
	Timeout:       time.Second,
	Transport:     &http.Transport{MaxConnsPerHost: 4, IdleConnTimeout: time.Minute},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func fdeAlert(mode, reason string, orderID int) {
	common.SysError(common.LogText("Stripe wallet alert mode=%s reason=%s order=%d", mode, reason, orderID))
	if mode == "live" {
		switch reason {
		case "reconciliation_query_failed":
			service.NotifyUpstream("支付告警 · Stripe 待补查订单连续查询失败，请检查数据库")
		case "reconciliation_deferred":
			service.NotifyUpstream("支付告警 · 同一笔 Stripe 订单连续补查失败，请查看补查日志")
		case "settlement_failed", "payment_mismatch", "adjustment_deferred", "negative_wallet", "referral_review":
			service.NotifyUpstream("支付告警 · 充值或奖励结算需要人工核查")
		}
	}
	port := os.Getenv("FDE_ALERT_LOCAL_PORT")
	if port == "" {
		return
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		common.SysError(common.LogText("Stripe wallet alert delivery failed"))
		return
	}
	raw, err := common.Marshal(map[string]any{"mode": mode, "reason": reason, "order_id": orderID, "time": common.GetTimestamp()})
	if err != nil {
		return
	}
	resp, err := fdeAlertClient.Post("http://127.0.0.1:"+port+"/stripe-wallet", "application/json", bytes.NewReader(raw))
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return
		}
	}
	common.SysError(common.LogText("Stripe wallet alert delivery failed"))
}

// Refunds and disputes reference a PaymentIntent, not a Checkout Session.
// Verify the association with Stripe before touching any local wallet.
func fdeAdjustmentWebhook(c *gin.Context, mode string, event stripe.Event) {
	var obj struct {
		ID, Object, Currency, Status string
		Amount                       int64
		Intent                       *stripe.PaymentIntent `json:"payment_intent"`
		Live                         *bool                 `json:"livemode"`
	}
	if common.Unmarshal(event.Data.Raw, &obj) != nil || event.Created <= 0 || obj.Amount <= 0 || obj.Currency == "" || (obj.Live != nil && *obj.Live != event.Livemode) {
		fdeAlert(mode, "malformed_adjustment", 0)
		c.Status(http.StatusBadRequest)
		return
	}
	refund := strings.HasPrefix(string(event.Type), "refund.")
	if (refund && (obj.Object != "refund" || !strings.HasPrefix(obj.ID, "re_"))) || (!refund && (obj.Object != "dispute" || !model.IsFDEDisputeID(obj.ID))) {
		fdeAlert(mode, "adjustment_type_mismatch", 0)
		c.Status(http.StatusBadRequest)
		return
	}
	if obj.Currency != "cny" {
		c.Status(http.StatusOK)
		return
	}
	if obj.Intent == nil || !strings.HasPrefix(obj.Intent.ID, "pi_") {
		fdeAlert(mode, "missing_payment_intent", 0)
		c.Status(http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
	defer cancel()
	params := &stripe.CheckoutSessionListParams{PaymentIntent: stripe.String(obj.Intent.ID)}
	params.Context = ctx
	params.Limit = stripe.Int64(2)
	client := session.Client{B: stripe.GetBackend(stripe.APIBackend), Key: os.Getenv("FDE_STRIPE_SECRET_KEY")}
	it := client.List(params)
	if !it.Next() {
		if it.Err() != nil {
			fdeAlert(mode, "adjustment_lookup_failed", 0)
			c.Status(http.StatusServiceUnavailable)
			return
		}
		// A payment made outside Checkout has no wallet order.
		fdeAlert(mode, "unmatched_payment_intent", 0)
		c.Status(http.StatusOK)
		return
	}
	cs := it.CheckoutSession()
	if cs.Metadata["purpose"] != "xingzhi_wallet_v1" {
		c.Status(http.StatusOK)
		return
	}
	if it.Next() || it.Err() != nil || cs.ID == "" || cs.PaymentIntent == nil || cs.PaymentIntent.ID != obj.Intent.ID || !validFDEPayment(cs, event.Livemode) || cs.Status != "complete" || cs.PaymentStatus != "paid" || cs.AmountTotal < obj.Amount {
		fdeAlert(mode, "adjustment_session_mismatch", 0)
		c.Status(http.StatusServiceUnavailable)
		return
	}
	trade := "fde_" + mode + "_" + stripeTradeNo(cs.ID)
	result, err := model.ApplyFDEChange(trade, cs.ID, obj.ID, model.FDEChange{Fen: obj.Amount, Status: obj.Status, Created: event.Created}, cs.AmountTotal, !event.Livemode)
	if err != nil {
		// A reversal can be delivered before the original payment. Retry after settlement.
		fdeAlert(mode, "adjustment_deferred", result.OrderID)
		c.Status(http.StatusServiceUnavailable)
		return
	}
	if event.Livemode && result.OrderID > 0 {
		// Invoice failures must not roll back a settled payment. Downloads also reconcile.
		if syncErr := model.SyncWalletInvoice(c.Request.Context(), result.OrderID); syncErr != nil {
			fdeAlert(mode, "invoice_sync", result.OrderID)
		}
	}
	if result.Changed {
		kind := "dispute_"
		if refund {
			kind = "refund_"
		}
		fdeAlert(mode, kind+obj.Status, result.OrderID)
		if result.NegativeBalance {
			fdeAlert(mode, "negative_wallet", result.OrderID)
		}
		if result.ReferralExcess > 0 {
			fdeAlert(mode, "referral_review", result.OrderID)
		}
	}
	c.Status(http.StatusOK)
}
