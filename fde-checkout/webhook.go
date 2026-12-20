package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"

	"github.com/stripe/stripe-go/v81/webhook"
	"gorm.io/gorm"
)

type receiver struct {
	live   bool
	secret string
	db     *gorm.DB
}

var intentID = regexp.MustCompile(`^pi_[a-zA-Z0-9_]{1,252}$`)
var eventID = regexp.MustCompile(`^evt_[a-zA-Z0-9_]{1,128}$`)

func validWebhookSecret(secret string) bool {
	return strings.HasPrefix(secret, "whsec_") && len(secret) > len("whsec_")
}

func (h receiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !validWebhookSecret(h.secret) {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	if webhook.ValidatePayload(body, r.Header.Get("Stripe-Signature"), h.secret) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// Decode only the stable snapshot fields we consume, independently of the SDK API version.
	var e struct {
		ID, Type, Object, Account string
		Created                   int64
		Livemode                  *bool
		Data                      struct {
			Object struct {
				ID, Object, Mode, Currency string
				Livemode                   *bool
				Metadata                   struct {
					Kind, Purpose string
					OrderID       string `json:"order_id"`
				}
				PaymentIntent     string `json:"payment_intent"`
				ClientReferenceID string `json:"client_reference_id"`
				Status            string
				CustomerDetails   struct{ Email string } `json:"customer_details"`
				PaymentLink       string                 `json:"payment_link"`
				PaymentStatus     string                 `json:"payment_status"`
				Amount            *int64                 `json:"amount_total"`
			}
		}
	}
	if json.Unmarshal(body, &e) != nil || e.Object != "event" || e.Livemode == nil || *e.Livemode != h.live || !eventID.MatchString(e.ID) || e.Created <= 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	switch e.Type {
	case "checkout.session.completed", "checkout.session.async_payment_succeeded", "checkout.session.async_payment_failed", "checkout.session.expired":
	default:
		w.WriteHeader(http.StatusOK)
		return
	}
	s := e.Data.Object
	if s.Object != "checkout.session" || s.Livemode == nil || *s.Livemode != h.live {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if h.live {
		if s.Metadata.Purpose != catalogPurpose {
			w.WriteHeader(http.StatusOK)
			return
		}
		id := s.Metadata.OrderID
		if (s.PaymentIntent != "" && !intentID.MatchString(s.PaymentIntent)) || !orderRef.MatchString(id) || s.ClientReferenceID != id || s.Metadata.Kind != "catalog" || s.Mode != "payment" || e.Account != "" || s.PaymentLink != "" || !strings.HasPrefix(s.ID, "cs_live_") || len(s.ID) <= 8 || len(s.ID) > 255 || s.Amount == nil || *s.Amount <= 0 || *s.Amount > maxTotal || (s.Currency != "cny" && s.Currency != "sgd") {
			w.WriteHeader(400)
			return
		}
		var status string
		switch {
		case (e.Type == "checkout.session.completed" || e.Type == "checkout.session.async_payment_succeeded") && s.Status == "complete" && s.PaymentStatus == "paid":
			status = "paid"
		case e.Type == "checkout.session.completed" && s.Status == "complete" && s.PaymentStatus == "unpaid":
			status = "processing"
		case e.Type == "checkout.session.async_payment_failed" && s.Status == "complete" && s.PaymentStatus == "unpaid":
			status = "failed"
		case e.Type == "checkout.session.expired" && s.Status == "expired" && s.PaymentStatus == "unpaid":
			status = "expired"
		default:
			w.WriteHeader(400)
			return
		}
		if h.db == nil {
			w.WriteHeader(503)
			return
		}
		rec := receipt{Environment: "live", Account: "arcbridge-live", EventID: e.ID, Type: e.Type, Created: e.Created, SessionID: s.ID, PaymentStatus: s.PaymentStatus, Amount: *s.Amount, Currency: s.Currency}
		err := rec.apply(r.Context(), h.db, id, status, s.CustomerDetails.Email, s.PaymentIntent)
		switch {
		case err == nil:
			w.WriteHeader(http.StatusOK)
		case errors.Is(err, errEventConflict), errors.Is(err, gorm.ErrRecordNotFound):
			w.WriteHeader(409)
		default:
			w.WriteHeader(503)
		}
		return
	}
	if !strings.HasPrefix(s.ID, "cs_test_") {
		w.WriteHeader(400)
		return
	}
	// Only receive sessions from this service or the approved workshop Payment Link.
	fromCheckout := s.Metadata.Kind == "catalog" || s.Metadata.Kind == "custom_amount"
	fromLink := s.PaymentLink == "plink_1UnLrb08Ws9rNpyuBi5CLUnA"
	if s.Mode != "payment" || s.Metadata.Purpose != "" || (!fromCheckout && !fromLink) {
		w.WriteHeader(http.StatusOK)
		return
	}
	if s.Amount == nil || *s.Amount < 0 || s.Currency == "" || s.PaymentStatus == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// A completed session may still be unpaid for delayed payment methods.
	account := e.Account
	if account == "" {
		account = "arcbridge-sandbox"
	}
	rec := receipt{Environment: "test", Account: account, EventID: e.ID, Type: e.Type, Created: e.Created, SessionID: s.ID, PaymentStatus: s.PaymentStatus, Amount: *s.Amount, Currency: s.Currency}
	if h.db == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if err := rec.persist(r.Context(), h.db); err != nil {
		if errors.Is(err, errEventConflict) {
			log.Print("Stripe event conflict, original retained")
		} else {
			log.Print("Stripe event storage unavailable")
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
}
