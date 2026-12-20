package main

import (
	"encoding/json"
	"fmt"
	"io"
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
	"github.com/stripe/stripe-go/v81/webhook"
	"golang.org/x/time/rate"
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
		require.Equal(t, 204, deliver(h, body, h.secret, time.Now()))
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
	require.Equal(t, [2]int{204, 204}, codes)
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
	assert.Equal(t, 204, deliver(h, body, h.secret, time.Now()))
	require.NoError(t, db.Where("event_id = ?", "evt_"+id).Take(&after).Error)
	assert.Equal(t, before, after)
	assert.Equal(t, int64(12900), after.Amount)
	var count int64
	require.NoError(t, db.Model(&receipt{}).Where("event_id = ?", after.EventID).Count(&count).Error)
	assert.Equal(t, int64(1), count)
	other := strings.Replace(body, `"livemode":false`, `"account":"acct_second","livemode":false`, 1)
	assert.Equal(t, 204, deliver(h, other, h.secret, time.Now()))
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
		{"different purpose", strings.Replace(body, `"kind":"catalog"`, `"kind":"catalog","purpose":"other"`, 1), h.secret, now, 204},
		{"unknown source", strings.Replace(body, `"kind":"catalog"`, `"kind":"other"`, 1), h.secret, now, 204},
		{"unrelated", strings.Replace(body, "checkout.session.completed", "customer.created", 1), h.secret, now, 204},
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
