package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/checkout/session"
	"gorm.io/gorm"
)

// Reconcile Stripe balance credits only. This never fulfills an order, changes
// the payment status, or reaches the wallet. Do not infer fees from list rates.
func runSettlementChecks(parent context.Context, db *gorm.DB, client session.Client) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		ctx, cancel := context.WithTimeout(parent, 4*time.Minute)
		err := checkSettlements(ctx, db, client)
		cancel()
		if err != nil && parent.Err() == nil {
			log.Print("FDE settlement reconciliation incomplete; will retry")
		}
		select {
		case <-parent.Done():
			return
		case <-ticker.C:
		}
	}
}

func checkSettlements(ctx context.Context, db *gorm.DB, client session.Client) error {
	var orders []catalogOrder
	db = db.WithContext(ctx)
	// A delayed balance transaction must not starve the next page.
	if err := db.Select("id", "currency", "amount_minor", "session_id", "payment_intent", "settlement_checked_at").
		Where("status = ? AND session_id IS NOT NULL AND fee_minor IS NULL AND net_minor IS NULL", "paid").
		Order("settlement_checked_at ASC, id ASC").Limit(20).Find(&orders).Error; err != nil {
		return err
	}
	var lastErr error
	for _, order := range orders {
		checked := time.Now().UnixMilli()
		claim := db.Model(&catalogOrder{}).Where("id = ? AND status = ? AND settlement_checked_at = ? AND fee_minor IS NULL AND net_minor IS NULL", order.ID, "paid", order.SettlementCheckedAt).
			UpdateColumn("settlement_checked_at", checked)
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected != 1 {
			continue
		}
		params := &stripe.CheckoutSessionParams{}
		params.Context = ctx
		params.AddExpand("payment_intent.latest_charge.balance_transaction")
		cs, err := client.Get(*order.SessionID, params)
		if err != nil {
			var se *stripe.Error
			if errors.As(err, &se) && (se.HTTPStatusCode == 401 || se.HTTPStatusCode == 403 || se.HTTPStatusCode == 429) {
				return err
			}
			lastErr = err
			continue
		}
		if !order.matchesSettlement(cs) {
			continue
		}
		pi := cs.PaymentIntent
		txn := pi.LatestCharge.BalanceTransaction
		err = db.Model(&catalogOrder{}).
			Where("id = ? AND status = ? AND session_id = ? AND settlement_checked_at = ? AND (payment_intent IS NULL OR payment_intent = ?) AND fee_minor IS NULL AND net_minor IS NULL", order.ID, "paid", cs.ID, checked, pi.ID).
			Updates(map[string]any{"payment_intent": pi.ID, "fee_minor": txn.Fee, "net_minor": txn.Net, "settlement_currency": string(txn.Currency)}).Error
		if err != nil {
			lastErr = err
		}
	}
	return lastErr
}

func (o catalogOrder) matchesSettlement(cs *stripe.CheckoutSession) bool {
	if cs == nil || cs.LastResponse == nil ||
		!cs.Livemode || o.SessionID == nil ||
		cs.ID != *o.SessionID || cs.Mode != "payment" ||
		cs.Status != "complete" || cs.PaymentStatus != "paid" ||
		cs.ClientReferenceID != o.ID || cs.Metadata["purpose"] != catalogPurpose ||
		cs.Metadata["order_id"] != o.ID || cs.Metadata["kind"] != "catalog" ||
		cs.AmountTotal != o.Amount || string(cs.Currency) != o.Currency {
		return false
	}
	pi := cs.PaymentIntent
	if pi == nil || !pi.Livemode ||
		!intentID.MatchString(pi.ID) || o.PaymentIntent != nil && *o.PaymentIntent != pi.ID ||
		pi.Status != "succeeded" || pi.AmountReceived != o.Amount ||
		pi.Currency != cs.Currency {
		return false
	}
	ch := pi.LatestCharge
	if ch == nil || !ch.Livemode ||
		!strings.HasPrefix(ch.ID, "ch_") || ch.PaymentIntent == nil ||
		ch.PaymentIntent.ID != pi.ID || !ch.Paid ||
		!ch.Captured || ch.AmountCaptured != o.Amount ||
		ch.Currency != pi.Currency {
		return false
	}
	txn := ch.BalanceTransaction
	if txn == nil || !strings.HasPrefix(txn.ID, "txn_") ||
		txn.Source == nil || txn.Source.ID != ch.ID ||
		txn.Status != "available" || txn.Amount <= 0 ||
		txn.Fee < 0 || txn.Amount-txn.Fee != txn.Net {
		return false
	}
	if txn.Currency != "sgd" && txn.Currency != "cny" && txn.Currency != "usd" {
		return false
	}
	if txn.Currency == pi.Currency && txn.Amount != o.Amount {
		return false
	}
	// SDK scalar fields default to zero if unavailable. Require explicit zeroes.
	var raw struct {
		PI struct {
			Charge struct {
				Balance struct{ Fee, Net *int64 } `json:"balance_transaction"`
			} `json:"latest_charge"`
		} `json:"payment_intent"`
	}
	if json.Unmarshal(cs.LastResponse.RawJSON, &raw) != nil {
		return false
	}
	balance := raw.PI.Charge.Balance
	return balance.Fee != nil && balance.Net != nil
}
