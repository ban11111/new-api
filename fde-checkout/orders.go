package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/stripe/stripe-go/v81"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const catalogPurpose = "arcbridge_catalog_v1"

var (
	liveKey         = regexp.MustCompile(`^rk_live_[A-Za-z0-9_-]{40,}$`)
	cartKey         = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)
	orderRef        = regexp.MustCompile(`^[a-f0-9]{32}$`)
	errCartConflict = errors.New("cart conflict")
)

// Only live catalog orders live here. The lookup key is never stored in plain text.
// Keep unit prices even when the published catalog changes.
type catalogOrder struct {
	ID                  string  `gorm:"primaryKey;size:32"`
	RequestHash         string  `gorm:"uniqueIndex;size:64;not null"`
	Items               string  `gorm:"type:text;not null"`
	Amount              int64   `gorm:"column:amount_minor;not null"`
	Currency            string  `gorm:"size:3;not null"`
	SessionID           *string `gorm:"uniqueIndex;size:255"`
	PaymentIntent       *string `gorm:"uniqueIndex;size:255"`
	FeeMinor            *int64
	NetMinor            *int64
	SettlementCurrency  string `gorm:"size:3"`
	SettlementCheckedAt int64  `gorm:"not null;default:0;index"`
	Status              string `gorm:"size:16;not null;index"`
	ContactEmail        string `gorm:"size:320"`
	PaidAt              int64
	CreatedAt           int64
	UpdatedAt           int64
}

type catalogItem struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Quantity int64  `json:"quantity"`
	Unit     int64  `json:"unit_minor"`
}

func requestHash(key string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("fde-catalog-live/"+key)))
}

func (s checkout) reserve(ctx context.Context, key string, o order, total int64) (catalogOrder, error) {
	items := make([]catalogItem, 0, len(o.Items))
	currency := strings.ToUpper(o.Currency)
	for _, it := range o.Items {
		prod := s.catalog[it.ID]
		items = append(items, catalogItem{it.ID, prod.EN.Name, it.Quantity, prod.Price[currency] * 100})
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return catalogOrder{}, err
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	candidate := catalogOrder{ID: hex.EncodeToString(nonce[:]), RequestHash: requestHash(key), Items: string(raw), Currency: strings.ToLower(currency), Amount: total, Status: "pending"}
	db := s.db.WithContext(ctx)
	if err := db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "request_hash"}}, DoNothing: true}).Create(&candidate).Error; err != nil {
		return catalogOrder{}, err
	}
	var saved catalogOrder
	if err := db.Where("request_hash = ?", candidate.RequestHash).Take(&saved).Error; err != nil {
		return saved, err
	}
	// Stripe can prune idempotency keys after 24h. Never create a new session
	// for an old order, even if an earlier API response was lost.
	if saved.Status != "pending" || saved.CreatedAt <= time.Now().Add(-23*time.Hour).Unix() || saved.Items != candidate.Items || saved.Currency != candidate.Currency || saved.Amount != total {
		return saved, errCartConflict
	}
	return saved, nil
}

func (s checkout) config(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	mode := "sandbox"
	if s.live {
		// Keep the wallet webhook forwarder running during a catalog outage.
		// A live order must also be reserved in this table before calling Stripe.
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := s.db.WithContext(ctx).Model(&catalogOrder{}).Select("settlement_checked_at").Limit(0).Find(&[]catalogOrder{}).Error; err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		mode = "live"
	}
	json.NewEncoder(w).Encode(map[string]string{"mode": mode})
}

func (s checkout) orderStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, key := r.PathValue("id"), r.Header.Get("Idempotency-Key")
	if !s.live || !orderRef.MatchString(id) || !cartKey.MatchString(key) {
		http.NotFound(w, r)
		return
	}
	var row catalogOrder
	err := s.db.WithContext(r.Context()).Select("status", "currency", "amount_minor").Where("id = ? AND request_hash = ? AND created_at > ?", id, requestHash(key), time.Now().Add(-7*24*time.Hour).Unix()).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "order unavailable", 503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"status": row.Status, "currency": row.Currency, "amount_minor": row.Amount})
}

func (o catalogOrder) bind(ctx context.Context, db *gorm.DB, cs *stripe.CheckoutSession) error {
	if cs.Metadata["kind"] != "catalog" || cs.Metadata["purpose"] != catalogPurpose || cs.Metadata["order_id"] != o.ID || cs.ClientReferenceID != o.ID || cs.Mode != "payment" || cs.Status != "open" || cs.PaymentStatus != "unpaid" || cs.ID == "cs_live_" {
		return errCartConflict
	}
	res := db.WithContext(ctx).Model(&catalogOrder{}).Where("id = ? AND status = ? AND (session_id IS NULL OR session_id = ?)", o.ID, "pending", cs.ID).Update("session_id", cs.ID)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return errCartConflict
	}
	return nil
}

// A signed live event is the only source of payment state. A callback can
// race the Checkout response, so it may be the first to bind the session.
func (rec receipt) apply(ctx context.Context, db *gorm.DB, id, status, email, intent string) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row catalogOrder
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&row).Error; err != nil {
			return err
		}
		if row.Amount != rec.Amount || row.Currency != rec.Currency || row.SessionID != nil && *row.SessionID != rec.SessionID {
			return errEventConflict
		}
		if intent != "" && row.PaymentIntent != nil && *row.PaymentIntent != intent {
			return errEventConflict
		}
		if err := rec.persist(ctx, tx); err != nil {
			return err
		}
		if row.Status == "paid" || status != "paid" && (row.Status == "failed" || row.Status == "expired" || row.Status == status) {
			return nil
		}
		updates := map[string]any{"session_id": rec.SessionID, "status": status}
		if intent != "" {
			updates["payment_intent"] = intent
		}
		if status == "paid" {
			updates["paid_at"] = rec.Created
			if len(email) <= 320 {
				updates["contact_email"] = email
			}
		}
		return tx.Model(&row).Updates(updates).Error
	})
}
