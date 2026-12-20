package main

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"time"
)

func siteHandler(files fs.FS, shop checkout, receipts receiver, gateway string) (http.Handler, error) {
	mux := http.NewServeMux()
	mux.Handle("POST /api/checkout", shop)
	mux.HandleFunc("GET /api/checkout/config", shop.config)
	mux.HandleFunc("GET /api/checkout/orders/{id}", shop.orderStatus)
	if !receipts.live {
		mux.Handle("POST /api/webhook", receipts)
	}
	client := &http.Client{
		Timeout:       18 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	mux.HandleFunc("POST /api/stripe/webhook", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		// This untrusted hint only selects the handler. Each handler verifies the
		// original bytes before accepting an event. Wallet traffic never needs the catalog DB.
		var hint struct {
			Type string
			Data struct {
				Object struct{ Metadata struct{ Purpose string } }
			}
		}
		if json.Unmarshal(body, &hint) == nil && strings.HasPrefix(hint.Type, "checkout.session.") && hint.Data.Object.Metadata.Purpose == catalogPurpose {
			if !receipts.live {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			receipts.ServeHTTP(w, r)
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, gateway+"/api/stripe/fde-webhook", bytes.NewReader(body))
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		req.Host = "starlace-ai.com"
		req.Header.Set("Content-Type", r.Header.Get("Content-Type"))
		req.Header.Set("Stripe-Signature", r.Header.Get("Stripe-Signature"))
		res, err := client.Do(req)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		w.WriteHeader(res.StatusCode)
	})

	// Publish only named assets, even if the mounted directory contains other files.
	for _, name := range []string{
		"index.html", "style.css", "art.js", "app.js", "translations.js", "editor.js",
		"catalog.json", "vendor/i18next.min.js", "xingzhi-topup.html", "topup.css", "topup.js", "starlace.svg",
	} {
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return nil, err
		}
		serve := func(w http.ResponseWriter, r *http.Request) {
			if name == "xingzhi-topup.html" {
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("Referrer-Policy", "no-referrer")
				if r.URL.Query().Get("embed") != "1" {
					http.Redirect(w, r, "https://starlace-ai.com/wallet", http.StatusFound)
					return
				}
				w.Header().Set("Content-Security-Policy", "frame-ancestors https://starlace-ai.com")
			}
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
		}
		mux.HandleFunc("GET /"+name, serve)
		if name == "index.html" {
			mux.HandleFunc("GET /{$}", serve)
		}
	}
	return mux, nil
}
