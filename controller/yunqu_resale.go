package controller

import (
	"errors"
	"math"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting/billing_setting"
)

const (
	yunquResaleMultiplier = 2.5
	yunquCatalogError     = "The authenticated Yunqu pricing catalog is invalid."
	yunquCostError        = "Yunqu pricing requires a valid group ratio and recharge unit prices."
	yunquModelsError      = "Yunqu must provide one price for each channel model in the configured group."
	yunquExpressionError  = "A Yunqu channel model has a missing or unsupported billing expression."
)

// yunquResalePrices reads the authenticated account's base prices and its
// effective group ratio. Both unit prices are CNY paid per balance unit.
// Only publish a quote if the catalog covers the entire requested model set.
func yunquResalePrices(body []byte, models []string, group string, upstreamUnitPrice, localUnitPrice float64) (map[string]any, float64, error) {
	var catalog struct {
		Success    bool               `json:"success"`
		GroupRatio map[string]float64 `json:"group_ratio"`
		Data       []struct {
			Name       string   `json:"model_name"`
			Groups     []string `json:"enable_groups"`
			Mode       string   `json:"billing_mode"`
			Expression string   `json:"billing_expr"`
		} `json:"data"`
	}
	if err := common.Unmarshal(body, &catalog); err != nil || !catalog.Success {
		return nil, 0, errors.New(yunquCatalogError)
	}
	groupRatio := catalog.GroupRatio[group]
	for _, value := range []float64{groupRatio, upstreamUnitPrice, localUnitPrice} {
		if !(value > 0) || math.IsInf(value, 0) {
			return nil, 0, errors.New(yunquCostError)
		}
	}
	factor := groupRatio * upstreamUnitPrice * yunquResaleMultiplier / localUnitPrice
	if !(factor > 0) || math.IsInf(factor, 0) {
		return nil, 0, errors.New(yunquCostError)
	}

	wanted := make(map[string]bool, len(models))
	for _, name := range models {
		wanted[name] = true
	}
	if len(wanted) == 0 {
		return nil, 0, errors.New(yunquModelsError)
	}
	modes := make(map[string]string, len(wanted))
	expressions := make(map[string]string, len(wanted))
	for _, row := range catalog.Data {
		if !wanted[row.Name] {
			continue
		}
		if _, exists := expressions[row.Name]; exists {
			return nil, 0, errors.New(yunquModelsError)
		}
		if !slices.Contains(row.Groups, group) && !slices.Contains(row.Groups, "all") {
			return nil, 0, errors.New(yunquModelsError)
		}
		if row.Mode != billing_setting.BillingModeTieredExpr || strings.TrimSpace(row.Expression) == "" {
			return nil, 0, errors.New(yunquExpressionError)
		}
		if _, err := billingexpr.CompileFromCache(row.Expression); err != nil {
			return nil, 0, errors.New(yunquExpressionError)
		}
		modes[row.Name] = row.Mode
		expressions[row.Name] = row.Expression
	}
	for _, name := range models {
		if _, exists := expressions[name]; !exists {
			return nil, 0, errors.New(yunquModelsError)
		}
	}
	return map[string]any{billing_setting.BillingModeField: modes, billing_setting.BillingExprField: expressions}, factor, nil
}
