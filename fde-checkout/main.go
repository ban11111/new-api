package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/checkout/session"
	"golang.org/x/time/rate"
	"gorm.io/gorm"
)

const origin = "https://arcbridgefde.win"
const maxTotal = 99_999_999

var (
	testKey   = regexp.MustCompile(`^rk_test_[A-Za-z0-9_-]{40,}$`)
	requestID = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,100}$`)
	errOrder  = errors.New("invalid order")
)

type product struct {
	ID    string
	Price map[string]int64
	EN    struct{ Name string }
}

type order struct {
	Mode          string `json:"mode"`
	ExpectedMinor int64  `json:"expected_minor"`
	Currency      string `json:"currency"`
	Amount        *int64 `json:"amount_minor"`
	Items         []struct {
		ID       string `json:"id"`
		Quantity int64  `json:"quantity"`
	} `json:"items"`
}

type checkout struct {
	db      *gorm.DB
	live    bool
	catalog map[string]product
	create  func(*stripe.CheckoutSessionParams) (*stripe.CheckoutSession, error)
	limit   *rate.Limiter
}

func (s checkout) quote(o order) (*stripe.CheckoutSessionParams, int64, error) {
	currency := strings.ToLower(o.Currency)
	if currency != "sgd" && currency != "cny" {
		return nil, 0, errOrder
	}
	p := &stripe.CheckoutSessionParams{
		Mode: stripe.String("payment"), SuccessURL: stripe.String(origin + "/?checkout=return"), CancelURL: stripe.String(origin + "/?checkout=cancel"),
	}
	// A custom amount never represents a purchase of a catalog item.
	if o.Amount != nil {
		if s.live || o.Items != nil || currency != "sgd" || *o.Amount < 50 || *o.Amount > maxTotal {
			return nil, 0, errOrder
		}
		p.AddMetadata("kind", "custom_amount")
		p.LineItems = []*stripe.CheckoutSessionLineItemParams{s.line(currency, "FDE custom amount (sandbox)", "custom_amount", *o.Amount, 1)}
		return p, *o.Amount, nil
	}
	if len(o.Items) == 0 || len(o.Items) > len(s.catalog) {
		return nil, 0, errOrder
	}
	p.AddMetadata("kind", "catalog")
	seen := map[string]bool{}
	var total int64
	for _, item := range o.Items {
		prod, ok := s.catalog[item.ID]
		price := prod.Price[strings.ToUpper(currency)]
		if !ok || seen[item.ID] || price <= 0 || price > maxTotal/100 || item.Quantity < 1 || item.Quantity > 99 {
			return nil, 0, errOrder
		}
		seen[item.ID] = true
		// The published catalog stores whole currency units.
		unit := price * 100
		if item.Quantity > (maxTotal-total)/unit {
			return nil, 0, errOrder
		}
		total += unit * item.Quantity
		p.LineItems = append(p.LineItems, s.line(currency, prod.EN.Name, item.ID, unit, item.Quantity))
	}
	return p, total, nil
}

func (s checkout) line(currency, name, id string, amount, qty int64) *stripe.CheckoutSessionLineItemParams {
	price := &stripe.CheckoutSessionLineItemPriceDataParams{Currency: stripe.String(currency), UnitAmount: stripe.Int64(amount)}
	if !s.live && id == "workshop" {
		// Existing Arcbridge FDE sandbox product, also used by Payment Links.
		price.Product = stripe.String("prod_Vozozktt37kOlc")
	} else {
		price.ProductData = &stripe.CheckoutSessionLineItemPriceDataProductDataParams{Name: stripe.String(name), Metadata: map[string]string{"fde_id": id}}
	}
	return &stripe.CheckoutSessionLineItemParams{Quantity: stripe.Int64(qty), PriceData: price}
}

func (s checkout) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path != "/api/checkout" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "POST required", 405)
		return
	}
	if from := r.Header.Get("Origin"); from != "" && from != origin {
		http.Error(w, "origin denied", 403)
		return
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" {
		http.Error(w, "JSON required", 415)
		return
	}
	id := r.Header.Get("Idempotency-Key")
	if !requestID.MatchString(id) {
		http.Error(w, "invalid Idempotency-Key", 400)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
	if err != nil {
		http.Error(w, "invalid body", 413)
		return
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var o order
	if dec.Decode(&o) != nil || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid JSON", 400)
		return
	}
	p, total, err := s.quote(o)
	if err != nil {
		http.Error(w, "invalid order", 400)
		return
	}
	if !s.limit.Allow() {
		http.Error(w, "try again later", 429)
		return
	}
	var saved catalogOrder
	if s.live {
		if o.Mode != "live" || !cartKey.MatchString(id) || o.ExpectedMinor != total || r.Header.Get("Origin") != origin {
			http.Error(w, "refresh cart", 409)
			return
		}
		saved, err = s.reserve(r.Context(), id, o, total)
		if errors.Is(err, errCartConflict) {
			http.Error(w, "order conflict", 409)
			return
		}
		if err != nil {
			http.Error(w, "order unavailable", 503)
			return
		}
		p.AdaptivePricing = &stripe.CheckoutSessionAdaptivePricingParams{Enabled: stripe.Bool(false)}
		p.PaymentIntentData = &stripe.CheckoutSessionPaymentIntentDataParams{Metadata: map[string]string{"purpose": catalogPurpose, "order_id": saved.ID}}
		p.AddMetadata("purpose", catalogPurpose)
		p.AddMetadata("order_id", saved.ID)
		p.ClientReferenceID = stripe.String(saved.ID)
		p.SetIdempotencyKey("arcbridge-catalog-" + saved.ID)
	} else if o.Mode != "" && o.Mode != "sandbox" {
		http.Error(w, "refresh cart", 409)
		return
	}
	p.Context = r.Context()
	if !s.live {
		p.SetIdempotencyKey(fmt.Sprintf("fde-sandbox-%x", sha256.Sum256([]byte(id))))
	}
	cs, err := s.create(p)
	if err != nil {
		var e *stripe.Error
		if errors.As(err, &e) {
			log.Printf("Stripe status=%d code=%s param=%s request=%s", e.HTTPStatusCode, e.Code, e.Param, e.RequestID)
			if e.HTTPStatusCode == 409 || e.Type == stripe.ErrorTypeIdempotency {
				http.Error(w, "order conflict", 409)
				return
			}
		} else {
			log.Print("Stripe unavailable")
		}
		http.Error(w, "checkout unavailable", 502)
		return
	}
	prefix := "cs_test_"
	if s.live {
		prefix = "cs_live_"
	}
	if cs == nil || cs.Livemode != s.live || !strings.HasPrefix(cs.ID, prefix) || !strings.HasPrefix(cs.URL, "https://checkout.stripe.com/") || cs.AmountTotal != total || string(cs.Currency) != strings.ToLower(o.Currency) {
		http.Error(w, "unexpected checkout response", 502)
		return
	}
	result := map[string]any{"url": cs.URL, "amount_minor": total, "currency": cs.Currency, "sandbox": !s.live}
	if s.live {
		if err := saved.bind(r.Context(), s.db, cs); err != nil {
			if errors.Is(err, errCartConflict) {
				http.Error(w, "order conflict", 409)
				return
			}
			http.Error(w, "order unavailable", 503)
			return
		}
		result["order_id"] = saved.ID
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

func main() {
	db, err := openEvents(os.Getenv("FDE_DATABASE_DRIVER"), os.Getenv("FDE_DATABASE_DSN"))
	if err != nil {
		log.Fatal("invalid event database configuration")
	}
	if len(os.Args) == 2 && os.Args[1] == "--migrate" {
		if err := migrateEvents(db); err != nil {
			log.Fatal("event database migration failed")
		}
		return
	}
	live := os.Getenv("FDE_CATALOG_MODE") == "live"
	key, secret, err := checkoutCredentials()
	if err != nil {
		log.Fatal(err)
	}
	site, err := os.OpenRoot("/site")
	if err != nil {
		log.Fatal(err)
	}
	defer site.Close()
	raw, err := site.ReadFile("catalog.json")
	var catalog struct{ Services []product }
	if err != nil || json.Unmarshal(raw, &catalog) != nil || len(catalog.Services) == 0 {
		log.Fatal("missing or invalid catalog")
	}
	products := make(map[string]product)
	for _, p := range catalog.Services {
		if p.Price == nil {
			continue
		}
		if p.ID == "" || p.EN.Name == "" || products[p.ID].ID != "" {
			log.Fatal("invalid product")
		}
		products[p.ID] = p
	}
	if len(products) == 0 {
		log.Fatal("empty catalog")
	}
	client := session.Client{Key: key, B: stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{
		HTTPClient:        &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		MaxNetworkRetries: stripe.Int64(1), LeveledLogger: &stripe.LeveledLogger{Level: stripe.LevelNull},
	})}
	mux, err := siteHandler(site.FS(),
		checkout{catalog: products, create: client.New, limit: rate.NewLimiter(rate.Every(3*time.Second), 8), db: db, live: live},
		receiver{secret: secret, db: db, live: live},
		"http://gateway:3000",
	)
	if err != nil {
		log.Fatal(err)
	}
	server := http.Server{
		Addr: ":8080", Handler: mux, ReadTimeout: 5 * time.Second,
		WriteTimeout: 22 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		log.Fatal(err)
	}
	var jobs sync.WaitGroup
	if live && os.Getenv("FDE_CATALOG_RECONCILE") == "true" {
		jobs.Go(func() { runSettlementChecks(ctx, db, client) })
	}
	if err := serveUntilStopped(ctx, &server, listener); err != nil {
		log.Fatal(err)
	}
	jobs.Wait()
	log.Print("FDE shutdown complete")
}

// Keep the signal context separate from request contexts. A checkout or
// webhook already accepted must be able to commit and return its response.
func serveUntilStopped(ctx context.Context, server *http.Server, listener net.Listener) error {
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		log.Print("FDE draining HTTP requests")
		if err := server.Shutdown(context.Background()); err != nil {
			return err
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}

func checkoutCredentials() (string, string, error) {
	switch os.Getenv("FDE_CATALOG_MODE") {
	case "", "sandbox":
		key, secret := os.Getenv("STRIPE_SECRET_KEY"), os.Getenv("STRIPE_WEBHOOK_SECRET")
		if testKey.MatchString(key) && validWebhookSecret(secret) {
			return key, secret, nil
		}
	case "live":
		key, secret := os.Getenv("FDE_STRIPE_SECRET_KEY"), os.Getenv("FDE_STRIPE_WEBHOOK_SECRET")
		if liveKey.MatchString(key) && validWebhookSecret(secret) && secret != os.Getenv("STRIPE_WEBHOOK_SECRET") {
			return key, secret, nil
		}
	}
	return "", "", errors.New("invalid catalog checkout mode or credentials")
}
