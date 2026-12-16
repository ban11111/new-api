package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/stripe/stripe-go/v81/webhook"
)

type receiver struct {
	secret string
	dir    string
}

// Keep only signed payment facts. Arrival order is not a payment state machine.
type receipt struct {
	EventID       string `json:"event_id"`
	Type          string `json:"type"`
	Created       int64  `json:"created"`
	SessionID     string `json:"session_id"`
	PaymentStatus string `json:"payment_status"`
	Amount        int64  `json:"amount_minor"`
	Currency      string `json:"currency"`
}

var eventID = regexp.MustCompile(`^evt_[a-zA-Z0-9_]{1,128}$`)

func (h receiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !strings.HasPrefix(h.secret, "whsec_") || len(h.secret) <= len("whsec_") {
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
		ID, Type, Object string
		Created          int64
		Livemode         *bool
		Data             struct {
			Object struct {
				ID, Object, Mode, Currency string
				Livemode                   *bool
				Metadata                   struct{ Kind, Purpose string }
				PaymentLink                string `json:"payment_link"`
				PaymentStatus              string `json:"payment_status"`
				Amount                     *int64 `json:"amount_total"`
			}
		}
	}
	if json.Unmarshal(body, &e) != nil || e.Object != "event" || e.Livemode == nil || *e.Livemode || !eventID.MatchString(e.ID) || e.Created <= 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	switch e.Type {
	case "checkout.session.completed", "checkout.session.async_payment_succeeded", "checkout.session.async_payment_failed", "checkout.session.expired":
	default:
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s := e.Data.Object
	if s.Object != "checkout.session" || s.Livemode == nil || *s.Livemode || !strings.HasPrefix(s.ID, "cs_test_") {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// Only receive sessions from this service or the approved workshop Payment Link.
	fromCheckout := s.Metadata.Kind == "catalog" || s.Metadata.Kind == "custom_amount"
	fromLink := s.PaymentLink == "plink_1UnLrb08Ws9rNpyuBi5CLUnA"
	if s.Mode != "payment" || s.Metadata.Purpose != "" || (!fromCheckout && !fromLink) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if s.Amount == nil || *s.Amount < 0 || s.Currency == "" || s.PaymentStatus == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// A completed session may still be unpaid for delayed payment methods.
	rec := receipt{EventID: e.ID, Type: e.Type, Created: e.Created, SessionID: s.ID, PaymentStatus: s.PaymentStatus, Amount: *s.Amount, Currency: s.Currency}
	if err := rec.persist(h.dir); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Publish a complete receipt without overwriting one from a concurrent retry.
func (rec receipt) persist(dir string) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	path := filepath.Join(dir, rec.EventID+".json")
	if err = os.Link(file.Name(), path); errors.Is(err, os.ErrExist) {
		existing, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if !bytes.Equal(existing, data) {
			return errors.New("conflicting event receipt")
		}
	} else if err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
