package controller

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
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
	feed := model.PriceFeed{URL: basePresetURL, Failure: "BaseLLM"}
	raw, err := readPricePreset(ctx, basePresetURL, maxRatioConfigBytes)
	var preset struct {
		Success bool `json:"success"`
		Data    struct {
			Expr map[string]string `json:"billing_expr"`
			Mode map[string]string `json:"billing_mode"`
		} `json:"data"`
	}
	if err != nil || common.Unmarshal(raw, &preset) != nil || !preset.Success {
		return feed
	}
	feed.Expressions = make(map[string]string)
	for name, expr := range preset.Data.Expr {
		if preset.Data.Mode[name] == billing_setting.BillingModeTieredExpr && expr != "" {
			feed.Expressions[name] = expr
		}
	}
	if len(feed.Expressions) == 0 {
		return feed
	}
	feed.Failure = "models.dev"
	raw, err = readPricePreset(ctx, modelsDevPresetBaseURL+modelsDevPath, 32<<20)
	if err != nil {
		return feed
	}
	refs, err := convertModelsDevToRatioData(bytes.NewReader(raw))
	if err != nil || len(valueMap(refs["model_ratio"])) == 0 {
		return feed
	}
	feed.Reference = make(map[string]map[string]float64)
	for name := range feed.Expressions {
		ratio, ok := asFloat64(valueMap(refs["model_ratio"])[name])
		if !ok {
			continue
		}
		prices := map[string]float64{"p": ratio * 2}
		for key, field := range map[string]string{"c": "completion_ratio", "cr": "cache_ratio"} {
			if factor, ok := asFloat64(valueMap(refs[field])[name]); ok {
				prices[key] = prices["p"] * factor
			}
		}
		feed.Reference[name] = prices
	}
	feed.Failure = ""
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
				summary = map[string]any{"applied": max(0, len(preview.Changes)-len(state.Pending)), "pending": len(state.Pending), "skipped": len(preview.Missing)}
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
