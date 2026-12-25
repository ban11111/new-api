package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/checkout/session"
	stripeevent "github.com/stripe/stripe-go/v81/event"
	"github.com/stripe/stripe-go/v81/webhook"
)

// Use a separate Stripe account and endpoint secret. A sandbox session never
// enters the normal pending state, including for manual order completion.
func fdeStripeMode() string {
	key := os.Getenv("FDE_STRIPE_SECRET_KEY")
	if !strings.HasPrefix(os.Getenv("FDE_STRIPE_WEBHOOK_SECRET"), "whsec_") {
		return ""
	}
	if strings.HasPrefix(key, "sk_test_") || strings.HasPrefix(key, "rk_test_") {
		return "sandbox"
	}
	if os.Getenv("FDE_STRIPE_LIVE") == "true" && (strings.HasPrefix(key, "sk_live_") || strings.HasPrefix(key, "rk_live_")) {
		return "live"
	}
	return ""
}
func fdeWalletMode() string {
	if !model.CommerceEnabled() && !common.CurrentLinePricing().Enabled {
		return ""
	}
	return fdeStripeMode()
}

func requestFDECheckout(c *gin.Context, amount int64) {
	mode := fdeWalletMode()
	id := c.GetInt("id")
	if mode == "" || id <= 0 {
		paymentError(c, common.NewMessage("Failed to start payment"))
		return
	}
	switch amount {
	case 10, 20, 50:
		if model.CommerceEnabled() {
			paymentError(c, common.NewMessage("Invalid top-up amount"))
			return
		}
	case 30, 1000, 2000, 5000:
		if !model.CommerceEnabled() {
			paymentError(c, common.NewMessage("Invalid top-up amount"))
			return
		}
	case 100, 200, 500:
	default:
		paymentError(c, common.NewMessage("Invalid top-up amount"))
		return
	}
	if rejectInvalidTopUpQuota(c, id, amount) {
		return
	}
	rules := c.MustGet("vip_rules").(model.VIPRules)
	rules.PaymentCNY = strconv.FormatInt(amount, 10) + ".00"
	order := model.TopUp{UserId: id, Amount: amount, PrincipalQuota: c.GetInt("quoted_principal"), Money: float64(amount), PaymentMethod: model.PaymentMethodStripe, PaymentProvider: model.PaymentProviderStripe, CreateTime: time.Now().Unix(), Status: common.TopUpStatusPending}
	if mode == "sandbox" {
		order.Status = model.FDESandboxPending
	}
	limits := fdeLimits()
	if err := order.CheckFDELimits(limits); err != nil {
		if errors.Is(err, model.ErrTopUpQuotaLimitExceeded) {
			fdeAlert(mode, "limit_rejected", 0)
			paymentError(c, err)
		} else {
			fdeAlert(mode, "limit_query_failed", 0)
			paymentError(c, common.NewMessage("Failed to start payment"))
		}
		return
	}
	if mode == "live" && model.CommerceEnabled() && amount > 30 {
		_, bonus, err := model.FirstBonusOffer(model.DB, id)
		if err != nil || bonus > common.MaxWalletQuota-order.PrincipalQuota || bonus > 0 && model.ValidateTopUpQuotaCapacity(id, order.PrincipalQuota+bonus) != nil {
			paymentError(c, model.ErrTopUpQuotaLimitExceeded)
			return
		}
	}
	// Match the browser return without putting a Stripe session ID in the URL.
	checkoutRef := common.GetRandomString(20)
	params := &stripe.CheckoutSessionParams{
		Mode:       stripe.String("payment"),
		SuccessURL: stripe.String(paymentReturnPath("/wallet?show_history=true&checkout=" + checkoutRef)),
		CancelURL:  stripe.String(paymentReturnPath("/wallet")),
		Metadata:   map[string]string{"purpose": "xingzhi_wallet_v1"},
		LineItems: []*stripe.CheckoutSessionLineItemParams{{
			Quantity: stripe.Int64(1),
			PriceData: &stripe.CheckoutSessionLineItemPriceDataParams{
				Currency: stripe.String("cny"), UnitAmount: stripe.Int64(amount * 100),
				ProductData: &stripe.CheckoutSessionLineItemPriceDataProductDataParams{Name: stripe.String("星织 AI · Wallet top-up")},
			},
		}},
	}
	params.Context = c.Request.Context()
	client := session.Client{B: stripe.GetBackend(stripe.APIBackend), Key: os.Getenv("FDE_STRIPE_SECRET_KEY")}
	checkout, err := client.New(params)
	if err != nil || checkout == nil || checkout.ID == "" || !strings.HasPrefix(checkout.URL, "https://checkout.stripe.com/") || checkout.Livemode != (mode == "live") || checkout.Currency != "cny" || checkout.AmountTotal != amount*100 {
		fdeAlert(mode, "checkout_failed", 0)
		paymentError(c, common.NewMessage("Failed to start payment"))
		return
	}
	order.TradeNo = "fde_" + mode + "_" + stripeTradeNo(checkout.ID)
	warn, err := order.ReserveFDEOrder(rules, checkout.ID, limits)
	if err != nil {
		// Another request can reserve the last slot while Stripe is creating this session.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 5*time.Second)
		defer cancel()
		expire := &stripe.CheckoutSessionExpireParams{}
		expire.Context = ctx
		if _, expireErr := client.Expire(checkout.ID, expire); expireErr != nil {
			fdeAlert(mode, "orphan_session", 0)
		}
		if errors.Is(err, model.ErrTopUpQuotaLimitExceeded) {
			fdeAlert(mode, "limit_rejected", 0)
			paymentError(c, err)
			return
		}
		fdeAlert(mode, "reservation_failed", 0)
		paymentError(c, common.NewMessage("Failed to create order"))
		return
	}
	if warn {
		fdeAlert(mode, "rolling_volume", order.Id)
	}
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": gin.H{
		"pay_link":        checkout.URL,
		"checkout_ref":    checkoutRef,
		"trade_no":        order.TradeNo,
		"amount_fen":      amount * 100,
		"first_bonus_fen": order.FirstBonusFen,
	}})
}

// FDE forwards the original signed bytes. Never trust a browser checkout
// redirect, a forwarded user ID, or client_reference_id for attribution.
func FDEStripeWebhook(c *gin.Context) {
	mode := fdeStripeMode()
	if mode == "" {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	payload, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}
	event, err := webhook.ConstructEventWithOptions(payload, c.GetHeader("Stripe-Signature"), os.Getenv("FDE_STRIPE_WEBHOOK_SECRET"), webhook.ConstructEventOptions{IgnoreAPIVersionMismatch: true})
	if err != nil || event.Data == nil || event.Livemode != (mode == "live") {
		fdeAlert(mode, "signature_or_mode_rejected", 0)
		c.Status(http.StatusBadRequest)
		return
	}
	switch event.Type {
	case "refund.created", "refund.updated", "refund.failed", "charge.dispute.created", "charge.dispute.updated", "charge.dispute.closed", "charge.dispute.funds_withdrawn", "charge.dispute.funds_reinstated":
		fdeAdjustmentWebhook(c, mode, event)
		return
	case stripe.EventTypeCheckoutSessionCompleted, stripe.EventTypeCheckoutSessionAsyncPaymentSucceeded, stripe.EventTypeCheckoutSessionExpired, stripe.EventTypeCheckoutSessionAsyncPaymentFailed:
	default:
		c.Status(http.StatusOK)
		return
	}
	var checkout stripe.CheckoutSession
	if err := common.Unmarshal(event.Data.Raw, &checkout); err != nil || checkout.ID == "" {
		c.Status(http.StatusBadRequest)
		return
	}
	if checkout.Metadata["purpose"] != "xingzhi_wallet_v1" {
		c.Status(http.StatusOK)
		return
	}
	if !validFDEPayment(&checkout, event.Livemode) {
		fdeAlert(mode, "payment_mismatch", 0)
		c.Status(http.StatusBadRequest)
		return
	}
	status := common.TopUpStatusSuccess
	switch event.Type {
	case stripe.EventTypeCheckoutSessionExpired:
		status = common.TopUpStatusExpired
	case stripe.EventTypeCheckoutSessionAsyncPaymentFailed:
		status = common.TopUpStatusFailed
	default:
		if checkout.PaymentStatus != "paid" || checkout.Status != "complete" {
			c.Status(http.StatusOK)
			return
		}
	}
	tradeNo := "fde_" + mode + "_" + stripeTradeNo(checkout.ID)
	if err := settleFDEPayment(tradeNo, &checkout, status, c.ClientIP(), event.Created); err != nil {
		fdeAlert(mode, "settlement_failed", 0)
		c.Status(http.StatusInternalServerError)
		return
	}
	c.Status(http.StatusOK)
}

func validFDEPayment(cs *stripe.CheckoutSession, live bool) bool {
	return cs.Livemode == live && cs.Mode == "payment" && cs.Currency == "cny" && cs.AmountTotal > 0 && cs.AmountTotal%100 == 0
}

// Both notification paths serialize locally, then claim the pending row in
// the same transaction as the balance update across all application nodes.
func settleFDEPayment(tradeNo string, cs *stripe.CheckoutSession, status, ip string, paidAt ...int64) error {
	LockOrder(tradeNo)
	defer UnlockOrder(tradeNo)
	return model.SettleFDETopUp(tradeNo, cs.AmountTotal/100, status, ip, !cs.Livemode, paidAt...)
}

func RunFDEReconciliation() {
	mode := fdeStripeMode()
	if mode == "" || (mode == "live" && os.Getenv("FDE_STRIPE_RECONCILE_LIVE") != "true") {
		return
	}
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	var failures fdeReconciliationFailures
	after := 0
	for common.BackgroundJobs.Begin() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		after = failures.reconcileFDEOrders(ctx, mode, time.Now(), after)
		cancel()
		common.BackgroundJobs.Done()
		<-ticker.C
	}
}

// Carry the cursor into the next tick on timeout so slow sessions cannot
// starve later orders. Failed lookups remain pending for the next pass.
func (f *fdeReconciliationFailures) reconcileFDEOrders(ctx context.Context, mode string, now time.Time, after int) int {
	client := session.Client{B: stripe.GetBackend(stripe.APIBackend), Key: os.Getenv("FDE_STRIPE_SECRET_KEY")}
	cutoff := now.Add(-2 * time.Minute).Unix()
	for ctx.Err() == nil {
		orders, err := model.PendingFDEOrders(ctx, mode == "sandbox", cutoff, after)
		if err != nil {
			f.record(mode, 0, "pending_orders", err)
			return after
		}
		f.queryFailed = false
		if len(orders) == 0 {
			f.previous, f.current = f.current, nil
			return 0
		}
		for _, order := range orders {
			if ctx.Err() != nil {
				return after
			}
			after = order.Id
			if stage, err := reconcileFDEOrder(ctx, client, mode, order); err != nil {
				f.record(mode, order.Id, stage, err)
			}
		}
	}
	return after
}

func reconcileFDEOrder(ctx context.Context, client session.Client, mode string, order model.TopUp) (string, error) {
	var snapshot model.FDEOrderSnapshot
	if err := common.UnmarshalJsonStr(order.VIPSnapshot, &snapshot); err != nil {
		return "snapshot", err
	}
	id := snapshot.SessionID
	if !strings.HasPrefix(id, "cs_") || order.TradeNo != "fde_"+mode+"_"+stripeTradeNo(id) {
		return "session_binding", model.ErrPaymentMethodMismatch
	}
	// Never hold an order lock while waiting on Stripe.
	req, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	params := &stripe.CheckoutSessionParams{}
	params.Context = req
	cs, err := client.Get(id, params)
	if err != nil {
		return "session_read", err
	}
	if cs == nil || cs.ID != id || cs.Metadata["purpose"] != "xingzhi_wallet_v1" || !validFDEPayment(cs, mode == "live") || cs.AmountTotal/100 != order.Amount {
		return "session_validation", model.ErrPaymentMethodMismatch
	}
	switch {
	case cs.Status == "complete" && cs.PaymentStatus == "paid":
		if order.FixedAmounts && cs.Livemode {
			// CheckoutSession.Created is the order creation time. Only the paid
			// event matches webhook timing across delayed payment and replay.
			events := stripeevent.Client{B: client.B, Key: client.Key}
			query := &stripe.EventListParams{
				Types:        []*string{stripe.String("checkout.session.completed"), stripe.String("checkout.session.async_payment_succeeded")},
				CreatedRange: &stripe.RangeQueryParams{GreaterThanOrEqual: cs.Created},
			}
			query.Context = req
			query.Limit = stripe.Int64(100)
			it := events.List(query)
			for it.Next() {
				ev := it.Event()
				if ev == nil || !ev.Livemode || ev.Data == nil || ev.Created < cs.Created ||
					(ev.Type != stripe.EventTypeCheckoutSessionCompleted && ev.Type != stripe.EventTypeCheckoutSessionAsyncPaymentSucceeded) {
					continue
				}
				var paid stripe.CheckoutSession
				if common.Unmarshal(ev.Data.Raw, &paid) == nil && paid.ID == cs.ID && paid.PaymentStatus == "paid" && paid.Status == "complete" && paid.AmountTotal == cs.AmountTotal && validFDEPayment(&paid, true) && paid.Metadata["purpose"] == "xingzhi_wallet_v1" {
					return "settlement", settleFDEPayment(order.TradeNo, cs, common.TopUpStatusSuccess, "", ev.Created)
				}
			}
			if it.Err() != nil {
				return "events_read", it.Err()
			}
			return "paid_event_missing", model.ErrPaymentMethodMismatch
		}
		return "settlement", settleFDEPayment(order.TradeNo, cs, common.TopUpStatusSuccess, "")
	case cs.Status == "expired" && cs.PaymentStatus == "unpaid":
		return "settlement", settleFDEPayment(order.TradeNo, cs, common.TopUpStatusExpired, "")
	default:
		// A completed checkout can still be waiting for an asynchronous payment.
		return "", nil
	}
}
