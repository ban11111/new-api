package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
)

const basePresetURL = officialRatioPresetBaseURL + model.BasePricePresetPath

// Only the built-in public presets are allowed. Do not forward gateway or
// channel credentials, follow redirects or pass the site's model IDs upstream.
func readPricePreset(ctx context.Context, url string, limit int64) ([]byte, error) {
	client := http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "New-API/1.0 (pricing sync)")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("price preset unavailable")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(data)) > limit {
		return nil, errors.New("price preset too large")
	}
	return data, err
}

func fetchBasePrices(ctx context.Context) model.PriceFeed {
	names, err := model.BasePriceModels(model.DB.WithContext(ctx), common.CurrentLinePricing())
	if err != nil {
		return model.PriceFeed{Failure: "catalog"}
	}
	var active []string
	for name, enabled := range names {
		if enabled {
			active = append(active, name)
		}
	}
	var wg sync.WaitGroup
	var raw, refs []byte
	wg.Go(func() { raw, _ = readPricePreset(ctx, basePresetURL, maxRatioConfigBytes) })
	wg.Go(func() { refs, _ = readPricePreset(ctx, modelsDevPresetBaseURL+modelsDevPath, 32<<20) })
	pages, failed := readCatalogPages(ctx, active, false)
	wg.Wait()
	feed := billingFeed(active, pages, raw, refs)
	feed.Failed = append(feed.Failed, failed...)
	return feed
}

// Price pages are ordered by market. Never silently switch from a domestic
// rate to an export tariff when the preferred page is missing or incomplete.
func billingFeed(names []string, pages map[string]string, raw, refs []byte) model.PriceFeed {
	feed := model.PriceFeed{URL: basePresetURL, Publishers: map[string][]model.OfficialRate{}, Expressions: map[string]string{}}
	var preset struct {
		Success bool `json:"success"`
		Data    struct {
			Expr map[string]string `json:"billing_expr"`
			Mode map[string]string `json:"billing_mode"`
		} `json:"data"`
	}
	hasPreset := common.Unmarshal(raw, &preset) == nil && preset.Success && len(preset.Data.Expr) > 0
	if !hasPreset {
		feed.Failed = append(feed.Failed, "BaseLLM")
	}
	var providers map[string]struct {
		Models map[string]struct {
			Cost json.RawMessage `json:"cost"`
		} `json:"models"`
	}
	if common.Unmarshal(refs, &providers) != nil || len(providers) == 0 {
		providers = nil
		feed.Failed = append(feed.Failed, "models.dev")
	}
	feed.Reference = map[string]map[string]float64{}
	for _, name := range names {
		id := catalogName(name)
		if urls := pricePages(id); len(urls) > 0 {
			url := urls[0]
			rows := officialRates(url, id, pages[url])
			if url == dsCN && !strings.Contains(pages[url], "北京时间周一至周五（不含中国法定节假日）9:00 - 12:00、14:00 - 18:00 为高峰时段") {
				rows = nil
			}
			if len(rows) > 0 {
				// These Gemini tariffs quote a single input price for all modalities.
				// Keep the gateway's explicit audio dimension at that same rate.
				if url == geminiPrices && len(rows) == 1 {
					rows[0].Rates["ai"] = rows[0].Rates["p"]
				}
				feed.Publishers[name] = rows
				continue
			}
			// Keep an existing first-party price on a failed request.
			if pages[url] == "" {
				continue
			}
		}
		if !hasPreset || preset.Data.Mode[id] != billing_setting.BillingModeTieredExpr || preset.Data.Expr[id] == "" {
			continue
		}
		feed.Expressions[name] = preset.Data.Expr[id]
		// Do not use the ratio importer's cheapest reseller. Require complete,
		// consistent evidence for the exact ID across the available quotes.
		for _, provider := range providers {
			entry, found := provider.Models[id]
			if !found {
				continue
			}
			var cost map[string]*float64
			if common.Unmarshal(entry.Cost, &cost) != nil || cost["input"] == nil || cost["output"] == nil {
				delete(feed.Reference, name)
				break
			}
			rates := map[string]float64{"p": *cost["input"], "c": *cost["output"]}
			if cache := cost["cache_read"]; cache != nil {
				rates["cr"] = *cache
			}
			if prev := feed.Reference[name]; len(cost) != len(rates) || prev != nil && !maps.Equal(prev, rates) {
				delete(feed.Reference, name)
				break
			}
			feed.Reference[name] = rates
		}
	}
	if len(feed.Publishers) == 0 && len(feed.Expressions) == 0 && len(feed.Failed) > 0 {
		feed.Failure = strings.Join(feed.Failed, ", ")
	}
	return feed
}

func BasePriceSync(c *gin.Context) {
	db := model.DB.WithContext(c.Request.Context())
	state, err := model.ReadPriceSync(db)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	switch c.Request.Method {
	case http.MethodGet:
		common.ApiSuccess(c, state)
		return
	case http.MethodPost:
		if state.Schedule.ReferenceOnly {
			names, feed, err := fetchCatalog(c.Request.Context())
			if err != nil {
				common.ApiError(c, err)
				return
			}
			plan, err := model.PlanCatalog(db, names, feed, state.Catalog)
			if err != nil {
				common.ApiError(c, err)
				return
			}
			common.ApiSuccess(c, gin.H{"catalog": plan.CatalogReport, "digest": plan.Digest(), "version": state.Version})
			return
		}
		run, err := model.PreviewBasePrices(fetchBasePrices(c.Request.Context()))
		if err != nil {
			common.ApiError(c, err)
			return
		}
		common.ApiSuccess(c, gin.H{"run": run, "digest": run.Digest(), "version": state.Version})
		return
	}
	var req model.PriceSyncRequest
	if common.DecodeJson(c.Request.Body, &req) != nil || req.Action == "scheduled" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	if req.Action == "catalog" && state.Schedule.ReferenceOnly {
		_, catalog, fetchErr := fetchCatalog(c.Request.Context())
		if fetchErr != nil {
			common.ApiError(c, fetchErr)
			return
		}
		state, err = model.SyncCatalog(req.Version, req.Digest, false, catalog)
	} else {
		feed := model.PriceFeed{URL: basePresetURL}
		if req.Action == "sync" {
			feed = fetchBasePrices(c.Request.Context())
		}
		state, err = model.UpdatePriceSync(req, feed)
	}
	if errors.Is(err, model.ErrModelPricingConflict) {
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("Please refresh and try again"))
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "option.update", map[string]any{"key": model.BasePriceSyncOption, "action": req.Action, "version": state.Version})
	common.ApiSuccess(c, state)
}

type basePriceSyncHandler struct{}

func (basePriceSyncHandler) Type() string            { return "base_price_sync" }
func (basePriceSyncHandler) Enabled() bool           { return model.PriceSyncDue() }
func (basePriceSyncHandler) Interval() time.Duration { return time.Minute }
func (basePriceSyncHandler) NewPayload() any         { return nil }
func (basePriceSyncHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	state, err := model.ReadPriceSync(model.DB.WithContext(ctx))
	var summary map[string]any
	if err == nil && state.Schedule.Enabled && state.Schedule.Next <= time.Now().Unix() {
		if state.Schedule.ReferenceOnly {
			_, catalog, fetchErr := fetchCatalog(ctx)
			err = fetchErr
			if err == nil {
				state, err = model.SyncCatalog(state.Version, "", true, catalog)
				if err == nil {
					summary = map[string]any{"metadata": len(state.Catalog.Metadata), "references": len(state.Catalog.References), "missing": len(state.Catalog.Missing), "failed": len(catalog.Failed)}
					if len(catalog.Failed) > 0 {
						err = errors.New("catalog source unavailable")
					}
				}
			}
		} else {
			feed := fetchBasePrices(ctx)
			var preview model.PriceRun
			preview, err = model.PreviewBasePrices(feed)
			if err == nil {
				err = ctx.Err()
			}
			if err == nil {
				state, err = model.UpdatePriceSync(model.PriceSyncRequest{Action: "scheduled", Version: state.Version, Digest: preview.Digest()}, feed)
			}
			if err == nil {
				summary = map[string]any{"applied": max(0, len(preview.Changes)-len(state.Pending)), "pending": len(state.Pending), "skipped": len(preview.Missing), "failed": len(feed.Failed)}
				if feed.Failure != "" {
					err = errors.New(feed.Failure + " price preset unavailable")
				}
			}
		}
	}
	status := model.SystemTaskStatusSucceeded
	if err != nil {
		status = model.SystemTaskStatusFailed
	}
	finishSystemTaskHandler(task, runnerID, status, summary, err)
}
