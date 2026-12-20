package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/checkout/session"
	"github.com/stripe/stripe-go/v81/webhook"
	"golang.org/x/time/rate"
	"sync/atomic"
)

func TestCheckout(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		total      int64
	}{
		{"minimum", `{"currency":"sgd","amount_minor":50}`, 200, 50},
		{"workshop", `{"currency":"SGD","items":[{"id":"workshop","quantity":1}]}`, 200, 12900},
		{"cart", `{"currency":"SGD","items":[{"id":"agent","quantity":2},{"id":"workshop","quantity":1}]}`, 200, 72700},
		{"cny", `{"currency":"CNY","items":[{"id":"workshop","quantity":1}]}`, 200, 69900},
		{"too small", `{"currency":"SGD","amount_minor":49}`, 400, 0},
		{"too large", `{"currency":"SGD","amount_minor":100000000}`, 400, 0},
		{"fraction", `{"currency":"SGD","amount_minor":100.5}`, 400, 0},
		{"unsupported", `{"currency":"USD","amount_minor":100}`, 400, 0},
		{"override", `{"currency":"SGD","amount_minor":50,"items":[{"id":"workshop","quantity":1}]}`, 400, 0},
		{"tamper", `{"currency":"SGD","items":[{"id":"workshop","quantity":1,"price":1}]}`, 400, 0},
		{"quote only", `{"currency":"SGD","items":[{"id":"custom","quantity":1}]}`, 400, 0},
		{"overflow", `{"currency":"SGD","items":[{"id":"agent","quantity":9223372036854775807}]}`, 400, 0},
		{"duplicates", `{"currency":"SGD","items":[{"id":"agent","quantity":1},{"id":"agent","quantity":1}]}`, 400, 0},
		{"live response", `{"currency":"sgd","amount_minor":129}`, 502, 129},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := checkout{catalog: map[string]product{
				"agent":    {ID: "agent", Price: map[string]int64{"SGD": 299}},
				"workshop": {ID: "workshop", Price: map[string]int64{"SGD": 129, "CNY": 699}},
			}, limit: rate.NewLimiter(rate.Inf, 1)}
			s.create = func(p *stripe.CheckoutSessionParams) (*stripe.CheckoutSession, error) {
				require.NotEqual(t, 400, tc.status)
				require.NotEmpty(t, p.LineItems)
				require.NotNil(t, p.IdempotencyKey)
				assert.Equal(t, "payment", *p.Mode)
				var sum int64
				for _, l := range p.LineItems {
					sum += *l.PriceData.UnitAmount * *l.Quantity
				}
				assert.Equal(t, tc.total, sum)
				return &stripe.CheckoutSession{ID: "cs_test_example", URL: "https://checkout.stripe.com/example", Currency: stripe.Currency(*p.LineItems[0].PriceData.Currency), AmountTotal: sum, Livemode: tc.name == "live response"}, nil
			}
			r := httptest.NewRequest("POST", "/api/checkout", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Idempotency-Key", "order-test-12345678")
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			require.Equal(t, tc.status, w.Code)
			if tc.status == 200 {
				var result struct {
					Amount  int64 `json:"amount_minor"`
					Sandbox bool
				}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
				assert.Equal(t, tc.total, result.Amount)
				assert.True(t, result.Sandbox)
			} else {
				assert.NotContains(t, w.Body.String(), "checkout.stripe.com")
			}
		})
	}
}

func TestSandboxOnly(t *testing.T) {
	for _, prefix := range []string{"rk_live_", "sk_live_", "sk_test_", "pk_test_", ""} {
		assert.False(t, testKey.MatchString(prefix+strings.Repeat("a", 50)))
	}
}

func deliver(h receiver, body, secret string, at time.Time) int {
	signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: []byte(body), Secret: secret, Timestamp: at})
	r := httptest.NewRequest("POST", "/api/webhook", strings.NewReader(body))
	r.Header.Set("Stripe-Signature", signed.Header)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

const snapshot = `{"object":"event","id":"evt_%s","type":"checkout.session.%s","created":1700000000,"livemode":false,"data":{"object":{"id":"cs_test_order","object":"checkout.session","mode":"payment","metadata":{"kind":"catalog"},"livemode":false,"amount_total":12900,"currency":"sgd","customer_email":"private@example.org","payment_status":"%s"}}}`

func testReceiver(t *testing.T) receiver {
	t.Helper()
	db, err := openEvents("sqlite", filepath.Join(t.TempDir(), "events.db")+"?_busy_timeout=5000")
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { pool.Close() })
	require.NoError(t, migrateEvents(db))
	return receiver{secret: "whsec_fixture", db: db}
}

func TestSandboxReceipts(t *testing.T) {
	h := testReceiver(t)
	for _, tc := range []struct{ id, kind, status string }{
		{"one", "async_payment_succeeded", "paid"},
		{"two", "completed", "unpaid"},
		{"three", "async_payment_failed", "unpaid"},
		{"four", "expired", "unpaid"},
	} {
		body := fmt.Sprintf(snapshot, tc.id, tc.kind, tc.status)
		if tc.id == "three" {
			body = strings.Replace(body, `"metadata":{"kind":"catalog"}`, `"payment_link":"plink_1UnLrb08Ws9rNpyuBi5CLUnA"`, 1)
		} else if tc.id == "two" {
			body = strings.Replace(body, `"kind":"catalog"`, `"kind":"custom_amount"`, 1)
		}
		require.Equal(t, 200, deliver(h, body, h.secret, time.Now()))
		var rec receipt
		require.NoError(t, h.db.Where("event_id = ?", "evt_"+tc.id).Take(&rec).Error)
		require.Positive(t, rec.ReceivedAt)
		assert.Equal(t, receipt{Environment: "test", Account: "arcbridge-sandbox", EventID: "evt_" + tc.id, Type: "checkout.session." + tc.kind, Created: 1700000000, SessionID: "cs_test_order", PaymentStatus: tc.status, Amount: 12900, Currency: "sgd", ReceivedAt: rec.ReceivedAt}, rec)
	}
}

func TestWebhookRetries(t *testing.T) {
	driver, dsn := os.Getenv("FDE_TEST_DRIVER"), os.Getenv("FDE_TEST_DSN")
	if driver == "" {
		driver = "sqlite"
		dsn = filepath.Join(t.TempDir(), "retry.db") + "?_busy_timeout=5000"
	}
	db, err := openEvents(driver, dsn)
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	var version string
	versionQuery := "SELECT version()"
	if driver == "sqlite" {
		versionQuery = "SELECT sqlite_version()"
	}
	require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
	t.Log(driver, version)
	require.NoError(t, migrateEvents(db))
	require.NoError(t, migrateEvents(db))
	h := receiver{secret: "whsec_fixture", db: db}
	id := fmt.Sprintf("same%d", time.Now().UnixNano())
	body := fmt.Sprintf(snapshot, id, "completed", "paid")
	var wg sync.WaitGroup
	var codes [2]int
	for i := range codes {
		wg.Go(func() { codes[i] = deliver(h, body, h.secret, time.Now()) })
	}
	wg.Wait()
	require.Equal(t, [2]int{200, 200}, codes)
	var before, after receipt
	require.NoError(t, db.Where("event_id = ?", "evt_"+id).Take(&before).Error)
	require.NoError(t, migrateEvents(db))
	require.NoError(t, migrateEvents(db))
	for _, index := range []string{"idx_event_created", "idx_event_session", "idx_event_received"} {
		require.True(t, db.Migrator().HasIndex(&receipt{}, index))
	}
	cols, err := db.Migrator().ColumnTypes(&receipt{})
	require.NoError(t, err)
	require.Len(t, cols, 10)
	assert.Equal(t, 503, deliver(h, strings.Replace(body, "12900", "10", 1), h.secret, time.Now()))
	assert.Equal(t, 200, deliver(h, body, h.secret, time.Now()))
	require.NoError(t, db.Where("event_id = ?", "evt_"+id).Take(&after).Error)
	assert.Equal(t, before, after)
	assert.Equal(t, int64(12900), after.Amount)
	var count int64
	require.NoError(t, db.Model(&receipt{}).Where("event_id = ?", after.EventID).Count(&count).Error)
	assert.Equal(t, int64(1), count)
	other := strings.Replace(body, `"livemode":false`, `"account":"acct_second","livemode":false`, 1)
	assert.Equal(t, 200, deliver(h, other, h.secret, time.Now()))
	require.NoError(t, db.Model(&receipt{}).Where("event_id = ?", after.EventID).Count(&count).Error)
	assert.Equal(t, int64(2), count)
	require.NoError(t, pool.Close())
	assert.Equal(t, 503, deliver(h, body, h.secret, time.Now()))
}

func TestWebhookRejectsInvalidDelivery(t *testing.T) {
	h := testReceiver(t)
	body := fmt.Sprintf(snapshot, "test", "completed", "paid")
	now := time.Now()
	for _, tc := range []struct {
		name, body, secret string
		at                 time.Time
		want               int
	}{
		{"bad signature", body, "whsec_other", now, 400},
		{"expired signature", body, h.secret, now.Add(-6 * time.Minute), 400},
		{"live event", strings.Replace(body, "false", "true", 1), h.secret, now, 400},
		{"live session", strings.Replace(body, "cs_test_", "cs_live_", 1), h.secret, now, 400},
		{"missing mode flag", strings.ReplaceAll(body, `"livemode":false,`, ""), h.secret, now, 400},
		{"bad id", strings.Replace(body, "evt_test", "evt_../x", 1), h.secret, now, 400},
		{"different purpose", strings.Replace(body, `"kind":"catalog"`, `"kind":"catalog","purpose":"other"`, 1), h.secret, now, 200},
		{"unknown source", strings.Replace(body, `"kind":"catalog"`, `"kind":"other"`, 1), h.secret, now, 200},
		{"unrelated", strings.Replace(body, "checkout.session.completed", "customer.created", 1), h.secret, now, 200},
		{"too large", strings.Repeat("x", 1<<20+1), h.secret, now, 413},
	} {
		t.Run(tc.name, func(t *testing.T) { assert.Equal(t, tc.want, deliver(h, tc.body, tc.secret, tc.at)) })
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/api/webhook", strings.NewReader(body)))
	assert.Equal(t, 400, w.Code)
	assert.Equal(t, 503, deliver(receiver{db: h.db}, body, "", now))
	var count int64
	require.NoError(t, h.db.Model(&receipt{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestSiteRoutes(t *testing.T) {
	const payload = "{ \"event\": 1 }\n"
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "POST", r.Method)
		assert.Equal(t, "/api/stripe/fde-webhook", r.RequestURI)
		assert.Equal(t, "starlace-ai.com", r.Host)
		assert.Equal(t, "signed", r.Header.Get("Stripe-Signature"))
		assert.Empty(t, r.Header.Get("Cookie"))
		assert.Empty(t, r.Header.Get("Authorization"))
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, payload, string(raw))
		w.WriteHeader(503)
	}))
	defer gateway.Close()
	handler, err := siteHandler(os.DirFS("../fde"), checkout{}, receiver{}, gateway.URL)
	require.NoError(t, err)
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{"GET", "/", 200}, {"GET", "/index.html", 200}, {"GET", "/app.js?v=1", 200}, {"HEAD", "/xingzhi-topup.html", 302},
		{"GET", "/xingzhi-topup.html?amount=10&next=unsafe", 302}, {"GET", "/xingzhi-topup.html?embed=1", 200},
		{"GET", "/README.md", 404}, {"GET", "/vendor/", 404}, {"GET", "/.env", 404}, {"GET", "/api/checkout", 405},
		{"POST", "/api/checkout", 415}, {"POST", "/api/webhook", 503}, {"GET", "/api/stripe/webhook", 405},
		{"POST", "/api/stripe/webhook?ignore=1", 503}, {"POST", "/api/stripe/other", 404},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(payload))
			req.Header.Set("Stripe-Signature", "signed")
			req.Header.Set("Authorization", "private")
			req.Header.Set("Cookie", "private")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			assert.Equal(t, tc.code, w.Code)
			if tc.code == 302 {
				assert.Equal(t, "https://starlace-ai.com/wallet", w.Header().Get("Location"))
				assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			}
			if tc.path == "/xingzhi-topup.html?embed=1" {
				assert.Equal(t, "frame-ancestors https://starlace-ai.com", w.Header().Get("Content-Security-Policy"))
			}
		})
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("POST", "/api/stripe/webhook", strings.NewReader(strings.Repeat("x", 1<<20+1))))
	assert.Equal(t, 413, w.Code)
}

func TestPublishedServicePrices(t *testing.T) {
	raw, err := os.ReadFile("../fde/catalog.json")
	require.NoError(t, err)
	var catalog struct{ Services []product }
	require.NoError(t, json.Unmarshal(raw, &catalog))
	store := checkout{catalog: map[string]product{}}
	for _, p := range catalog.Services {
		require.NotContains(t, store.catalog, p.ID)
		store.catalog[p.ID] = p
	}
	require.Nil(t, store.catalog["custom"].Price)
	for _, tc := range []struct {
		id       string
		cny, sgd int64
	}{
		{"intro", 30, 6}, {"workshop", 100, 19}, {"rag", 200, 39}, {"agent", 500, 97},
		{"review", 1000, 194}, {"cloud", 2000, 388}, {"onsite", 5000, 971},
	} {
		for currency, price := range map[string]int64{"CNY": tc.cny, "SGD": tc.sgd} {
			var o order
			require.NoError(t, json.Unmarshal([]byte(fmt.Sprintf(`{"currency":"%s","items":[{"id":"%s","quantity":1}]}`, currency, tc.id)), &o))
			params, total, err := store.quote(o)
			require.NoError(t, err)
			require.Len(t, params.LineItems, 1)
			assert.Equal(t, price*100, total)
			assert.Equal(t, total, *params.LineItems[0].PriceData.UnitAmount)
			assert.Equal(t, strings.ToLower(currency), *params.LineItems[0].PriceData.Currency)
		}
	}
}

func TestCatalogCredentials(t *testing.T) {
	t.Setenv("FDE_CATALOG_MODE", "live")
	t.Setenv("FDE_STRIPE_SECRET_KEY", "rk_live_"+strings.Repeat("x", 44))

	t.Setenv("STRIPE_WEBHOOK_SECRET", "whsec_sandbox")
	for _, bad := range []string{"", "invalid", "whsec_sandbox"} {
		t.Setenv("FDE_STRIPE_WEBHOOK_SECRET", bad)
		_, _, err := checkoutCredentials()
		require.Error(t, err)
	}
	t.Setenv("FDE_STRIPE_WEBHOOK_SECRET", "whsec_shop")
	_, _, err := checkoutCredentials()
	require.NoError(t, err)
	t.Setenv("FDE_STRIPE_SECRET_KEY", "rk_test_"+strings.Repeat("x", 44))
	_, _, err = checkoutCredentials()
	require.Error(t, err)
}

func TestLiveCatalog(t *testing.T) {
	driver, dsn := os.Getenv("FDE_TEST_DRIVER"), os.Getenv("FDE_TEST_DSN")
	if driver == "" {
		driver = "sqlite"
		dsn = filepath.Join(t.TempDir(), "orders.db") + "?_busy_timeout=5000"
	}
	db, err := openEvents(driver, dsn)
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	require.NoError(t, migrateEvents(db))
	raw, err := os.ReadFile("../fde/catalog.json")
	require.NoError(t, err)
	var catalog struct{ Services []product }
	require.NoError(t, json.Unmarshal(raw, &catalog))
	var calls atomic.Int32
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/checkout/sessions", r.URL.Path)
		id := r.FormValue("metadata[order_id]")
		assert.Regexp(t, orderRef, id)
		assert.Equal(t, id, r.FormValue("client_reference_id"))
		assert.Equal(t, "arcbridge-catalog-"+id, r.Header.Get("Idempotency-Key"))
		assert.Equal(t, catalogPurpose, r.FormValue("metadata[purpose]"))
		assert.Equal(t, "catalog", r.FormValue("metadata[kind]"))
		assert.Equal(t, "false", r.FormValue("adaptive_pricing[enabled]"))
		assert.Equal(t, "workshop", r.FormValue("line_items[0][price_data][product_data][metadata][fde_id]"))
		assert.Empty(t, r.FormValue("line_items[0][price_data][product]"))
		assert.Equal(t, "2", r.FormValue("line_items[0][quantity]"))
		currency := r.FormValue("line_items[0][price_data][currency]")
		unit := map[string]int{"cny": 10000, "sgd": 1900}[currency]
		assert.Equal(t, fmt.Sprint(unit), r.FormValue("line_items[0][price_data][unit_amount]"))
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		fmt.Fprintf(w, `{"id":"cs_live_%[1]s","metadata":{"kind":"catalog","purpose":"arcbridge_catalog_v1","order_id":"%[1]s"},"client_reference_id":"%[1]s","mode":"payment","status":"open","payment_status":"unpaid","livemode":true,"currency":"%[2]s","amount_total":%[3]d,"url":"https://checkout.stripe.com/mock"}`, id, currency, unit*2)
	}))
	defer fake.Close()
	client := session.Client{Key: "fixture", B: stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{URL: stripe.String(fake.URL), HTTPClient: fake.Client(), MaxNetworkRetries: stripe.Int64(0), LeveledLogger: &stripe.LeveledLogger{Level: stripe.LevelNull}})}
	shop := checkout{live: true, db: db, limit: rate.NewLimiter(rate.Inf, 1), create: client.New, catalog: map[string]product{}}
	for _, p := range catalog.Services {
		if p.Price != nil {
			shop.catalog[p.ID] = p
		}
	}
	h := receiver{live: true, secret: "whsec_shop", db: db}
	var forwarded atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, "/api/stripe/fde-webhook", r.URL.Path)
		assert.NoError(t, webhook.ValidatePayload(raw, r.Header.Get("Stripe-Signature"), h.secret))
		assert.True(t, strings.Contains(string(raw), "xingzhi_wallet_v1") || strings.Contains(string(raw), "refund.created"))
		forwarded.Add(1)
		w.WriteHeader(202)
	}))
	defer gateway.Close()
	mux, err := siteHandler(os.DirFS("../fde"), shop, h, gateway.URL)
	require.NoError(t, err)
	request := func(path, key, body string, want int) string {
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		require.Equal(t, want, w.Code, w.Body.String())
		return w.Body.String()
	}
	assert.JSONEq(t, `{"mode":"live"}`, request("/api/checkout/config", "", "", 200))
	const post = "/api/checkout"
	const body = `{"mode":"live","currency":"CNY","items":[{"id":"workshop","quantity":2}],"expected_minor":20000}`
	var nonce [10]byte
	rand.Read(nonce[:])
	key := fmt.Sprintf("%x-1111-4111-8111-%x", nonce[:4], nonce[4:])
	request(post, key, strings.Replace(body, "20000", "1", 1), 409)
	request(post, key, strings.Replace(body, "live", "sandbox", 1), 409)
	request(post, key, `{"mode":"live","currency":"SGD","amount_minor":100}`, 400)
	assert.Zero(t, calls.Load())
	request(post, key, body, 502)
	var row catalogOrder
	require.NoError(t, db.Where("request_hash = ?", requestHash(key)).Take(&row).Error)
	require.Nil(t, row.SessionID)
	assert.Contains(t, row.Items, `"unit_minor":10000`)
	id := row.ID
	reply := request(post, key, body, 200)
	assert.Contains(t, reply, id)
	assert.JSONEq(t, reply, request(post, key, body, 200))
	request(post, key, strings.Replace(body, `"workshop","quantity":2`, `"rag","quantity":1`, 1), 409)
	path := "/api/checkout/orders/" + id
	other := strings.Replace(key, "-1111-", "-2222-", 1)
	request(path, other, "", 404)
	check := func(status string) {
		assert.JSONEq(t, fmt.Sprintf(`{"status":"%s","amount_minor":20000,"currency":"cny"}`, status), request(path, key, "", 200))
	}
	event := func(kind, state, pay string) string {
		return fmt.Sprintf(`{"object":"event","id":"evt_%[1]s_%[2]s","type":"checkout.session.%[2]s","created":1700000000,"livemode":true,"data":{"object":{"object":"checkout.session","id":"cs_live_%[1]s","client_reference_id":"%[1]s","metadata":{"purpose":"arcbridge_catalog_v1","kind":"catalog","order_id":"%[1]s"},"mode":"payment","livemode":true,"currency":"cny","amount_total":20000,"status":"%[3]s","payment_status":"%[4]s","customer_details":{"email":"buyer@example.org"}}}}`, id, kind, state, pay)
	}
	sendSigned := func(raw, secret string) int {
		signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: []byte(raw), Secret: secret, Timestamp: time.Now()})
		r := httptest.NewRequest("POST", "/api/stripe/webhook", strings.NewReader(raw))
		r.Header.Set("Stripe-Signature", signed.Header)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code
	}
	send := func(raw string) int { return sendSigned(raw, h.secret) }
	paid := strings.Replace(event("async_payment_succeeded", "complete", "paid"), `"payment_status"`, `"payment_intent":"pi_`+id+`","payment_status"`, 1)
	assert.Equal(t, 400, sendSigned(paid, "whsec_wrong"))
	assert.Equal(t, 202, send(strings.Replace(paid, catalogPurpose, "xingzhi_wallet_v1", 1)))
	assert.Equal(t, 202, send(strings.Replace(paid, "checkout.session.async_payment_succeeded", "refund.created", 1)))
	assert.Equal(t, int32(2), forwarded.Load())
	request("/api/webhook", key, paid, 404)
	for from, to := range map[string]string{"20000": "100", "cny": "sgd", "cs_live_": "cs_live_other"} {
		assert.Equal(t, 409, send(strings.Replace(paid, from, to, 1)))
	}
	assert.Equal(t, 400, send(strings.Replace(paid, "true", "false", 1)))
	assert.Equal(t, 400, send(event("async_payment_succeeded", "complete", "unpaid")))
	check("pending")
	unpaid := event("completed", "complete", "unpaid")
	require.Equal(t, 200, send(unpaid))
	check("processing")
	require.Equal(t, 200, send(event("async_payment_failed", "complete", "unpaid")))
	check("failed")
	for range 2 {
		require.Equal(t, 200, send(paid))
	}
	require.Equal(t, 200, send(unpaid))
	check("paid")
	assert.Equal(t, 409, send(strings.Replace(paid, "pi_"+id, "pi_other", 1)))
	request(post, key, body, 409)
	var saved catalogOrder
	require.NoError(t, db.Where("id = ?", id).Take(&saved).Error)
	assert.Equal(t, "buyer@example.org", saved.ContactEmail)
	require.NotNil(t, saved.PaymentIntent)
	assert.Equal(t, "pi_"+id, *saved.PaymentIntent)
	assert.Nil(t, saved.FeeMinor)
	assert.Nil(t, saved.NetMinor)
	assert.Equal(t, int64(1700000000), saved.PaidAt)
	var count int64
	require.NoError(t, db.Model(&receipt{}).Where("session_id = ?", "cs_live_"+id).Count(&count).Error)
	assert.Equal(t, int64(3), count)
	require.NoError(t, db.Model(&saved).Update("created_at", time.Now().Add(-8*24*time.Hour).Unix()).Error)
	request(path, key, "", 404)
	sgd := strings.NewReplacer("CNY", "SGD", "20000", "3800").Replace(body)
	request(post, other, sgd, 200)
	var second catalogOrder
	require.NoError(t, db.Where("request_hash = ?", requestHash(other)).Take(&second).Error)
	expired := strings.NewReplacer(id, second.ID, "cny", "sgd", "20000", "3800").Replace(event("expired", "expired", "unpaid"))
	require.Equal(t, 200, send(expired))
	assert.JSONEq(t, `{"status":"expired","amount_minor":3800,"currency":"sgd"}`, request("/api/checkout/orders/"+second.ID, other, "", 200))

	// A synchronous card payment may be delivered concurrently by Stripe.
	directKey := strings.Replace(key, "-1111-", "-3333-", 1)
	request(post, directKey, body, 200)
	var direct catalogOrder
	require.NoError(t, db.Where("request_hash = ?", requestHash(directKey)).Take(&direct).Error)
	complete := strings.ReplaceAll(event("completed", "complete", "paid"), id, direct.ID)
	if driver == "postgres" {
		var wg sync.WaitGroup
		codes := make([]int, 4)
		for i := range codes {
			wg.Go(func() { codes[i] = send(complete) })
		}
		wg.Wait()
		assert.Equal(t, []int{200, 200, 200, 200}, codes)
	} else {
		require.Equal(t, 200, send(complete))
	}
	assert.JSONEq(t, `{"status":"paid","amount_minor":20000,"currency":"cny"}`, request("/api/checkout/orders/"+direct.ID, directKey, "", 200))
	require.NoError(t, db.Model(&receipt{}).Where("session_id = ?", "cs_live_"+direct.ID).Count(&count).Error)
	assert.Equal(t, int64(1), count)
	require.NoError(t, pool.Close())
	request("/api/checkout/config", "", "", 503)
	attempts := calls.Load()
	request(post, key, body, 503)
	assert.Equal(t, attempts, calls.Load())
	assert.Equal(t, 503, send(complete))
	assert.Equal(t, 202, send(strings.Replace(complete, catalogPurpose, "xingzhi_wallet_v1", 1)))
}

func TestCatalogSettlement(t *testing.T) {
	driver, dsn := os.Getenv("FDE_TEST_DRIVER"), os.Getenv("FDE_TEST_DSN")
	if driver == "" {
		driver = "sqlite"
		dsn = filepath.Join(t.TempDir(), "ledger.db")
	}
	db, err := openEvents(driver, dsn)
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	require.NoError(t, migrateEvents(db))
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	if driver == "postgres" {
		require.NoError(t, tx.Exec("CREATE TEMP TABLE catalog_orders (LIKE public.catalog_orders INCLUDING ALL) ON COMMIT DROP").Error)
	}
	const id = "abc123"
	sessionID := "cs_live_catalog"
	row := catalogOrder{ID: id, Status: "paid", SessionID: &sessionID, Amount: 10000, Currency: "cny", PaidAt: 1700000000}
	require.NoError(t, tx.Create(&row).Error)
	const success = `{"id":"cs_live_catalog","livemode":true,"mode":"payment","payment_status":"paid","status":"complete","amount_total":10000,"currency":"cny","client_reference_id":"abc123","metadata":{"kind":"catalog","order_id":"abc123","purpose":"arcbridge_catalog_v1"},
 "payment_intent":{"id":"pi_catalog","livemode":true,"status":"succeeded","amount_received":10000,"currency":"cny",
 "latest_charge":{"id":"ch_catalog","livemode":true,"currency":"cny","paid":true,"captured":true,"amount_captured":10000,"payment_intent":"pi_catalog",
 "balance_transaction":{"id":"txn_catalog","object":"balance_transaction","source":"ch_catalog","status":"available","currency":"sgd","amount":1900,"fee":83,"net":1817}}}}`
	var requests atomic.Int32
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "GET", r.Method)
		assert.Equal(t, "/v1/checkout/sessions/cs_live_catalog", r.URL.Path)
		assert.Equal(t, "payment_intent.latest_charge.balance_transaction", r.URL.Query().Get("expand[0]"))
		w.Header().Set("Content-Type", "application/json")
		switch requests.Add(1) {
		case 1:
			w.WriteHeader(403)
			fmt.Fprint(w, `{"error":{"type":"invalid_request_error","message":"denied"}}`)
		case 2:
			fmt.Fprint(w, strings.Replace(success, "available", "pending", 1))
		case 3:
			fmt.Fprint(w, strings.Replace(success, "ch_catalog", "ch_wrong", 1))
		case 4:
			fmt.Fprint(w, strings.Replace(success, `"fee":83,"net":1817`, `"net":1900`, 1))
		case 5:
			fmt.Fprint(w, success)
		default:
			t.Error("settled order fetched again")
		}
	}))
	defer fake.Close()
	client := session.Client{Key: "fixture", B: stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{URL: stripe.String(fake.URL), HTTPClient: fake.Client(), MaxNetworkRetries: stripe.Int64(0), LeveledLogger: &stripe.LeveledLogger{Level: stripe.LevelNull}})}
	for n := range 6 {
		err := checkSettlements(t.Context(), tx, client)
		if n == 0 {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
		var got catalogOrder
		require.NoError(t, tx.Where("id = ?", id).Take(&got).Error)
		assert.Equal(t, int64(10000), got.Amount)
		assert.Equal(t, "cny", got.Currency)
		assert.Equal(t, "paid", got.Status)
		if n < 4 {
			assert.Nil(t, got.FeeMinor)
			assert.Nil(t, got.NetMinor)
			continue
		}
		require.NotNil(t, got.PaymentIntent)
		assert.Equal(t, "pi_catalog", *got.PaymentIntent)
		assert.Equal(t, "sgd", got.SettlementCurrency)
		require.NotNil(t, got.FeeMinor)
		require.NotNil(t, got.NetMinor)
		assert.Equal(t, int64(83), *got.FeeMinor)
		assert.Equal(t, int64(1817), *got.NetMinor)
	}
	assert.Equal(t, int32(5), requests.Load())

	// Waiting for a full batch of balance transactions must not block newer orders.
	for i := range 21 {
		sid := fmt.Sprintf("cs_live_waiting%02d", i)
		pending := catalogOrder{ID: fmt.Sprintf("%032d", i), RequestHash: requestHash(sid), SessionID: &sid, Status: "paid", Amount: 10000, Currency: "cny"}
		require.NoError(t, tx.Create(&pending).Error)
	}
	var visitedLast atomic.Bool
	waiting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "cs_live_waiting20") {
			visitedLast.Store(true)
		}
		fmt.Fprint(w, `{"id":"cs_live_pending","payment_intent":null}`)
	}))
	defer waiting.Close()
	client.B = stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{URL: stripe.String(waiting.URL), HTTPClient: waiting.Client(), MaxNetworkRetries: stripe.Int64(0)})
	require.NoError(t, checkSettlements(t.Context(), tx, client))
	assert.False(t, visitedLast.Load())
	require.NoError(t, checkSettlements(t.Context(), tx, client))
	assert.True(t, visitedLast.Load())
}

func TestShutdownDrainsCheckoutAndWebhook(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	defer gateway.Close()
	defer unblock()
	shop := checkout{limit: rate.NewLimiter(rate.Inf, 1), create: func(p *stripe.CheckoutSessionParams) (*stripe.CheckoutSession, error) {
		started <- struct{}{}
		<-release
		return &stripe.CheckoutSession{ID: "cs_test_drain", URL: "https://checkout.stripe.com/example", Currency: "sgd", AmountTotal: 100}, nil
	}}
	handler, err := siteHandler(os.DirFS("../fde"), shop, receiver{}, gateway.URL)
	require.NoError(t, err)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &http.Server{Handler: handler, IdleTimeout: 30 * time.Second}
	draining := make(chan struct{})
	server.RegisterOnShutdown(func() { close(draining) })
	done := make(chan error, 1)
	go func() { done <- serveUntilStopped(ctx, server, l) }()
	base := "http://" + l.Addr().String()
	client := &http.Client{Timeout: 5 * time.Second}
	results := make(chan int, 2)
	for path, body := range map[string]string{"/api/checkout": `{"currency":"sgd","amount_minor":100}`, "/api/stripe/webhook": `{}`} {
		req, err := http.NewRequest(http.MethodPost, base+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "order-test-shutdown")
		go func() {
			res, err := client.Do(req)
			if err != nil {
				results <- 0
				return
			}
			defer res.Body.Close()
			_, err = io.Copy(io.Discard, res.Body)
			assert.NoError(t, err)
			results <- res.StatusCode
		}()
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("handler not started")
		}
	}
	// Leave an idle keep-alive connection to the public readiness resource.
	res, err := client.Get(base + "/catalog.json")
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, res.Body)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())
	cancel()
	select {
	case <-draining:
	case <-time.After(3 * time.Second):
		t.Fatal("listener did not stop")
	}
	conn, err := net.DialTimeout("tcp", l.Addr().String(), time.Second)
	if conn != nil {
		conn.Close()
	}
	require.Error(t, err)
	select {
	case <-done:
		t.Fatal("returned before handlers finished")
	default:
	}
	unblock()
	for range 2 {
		require.Equal(t, http.StatusOK, <-results)
	}
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("idle probe blocked shutdown")
	}
}
