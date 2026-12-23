package controller

import (
	"context"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const tntOrigin = "https://tntapi.com"

// Report the provider's remaining units. These are not a conversion into
// customer currency and never update a live channel's balance or status.
func readUpstreamBalance(ctx context.Context, ch *model.Channel, origin string, delta *upstreamChanges) (*float64, string) {
	return readBalanceScope(ctx, ch, origin, delta, false)
}

// Account inventory must not treat a limited API key as the owner's balance.
func readBalanceScope(ctx context.Context, ch *model.Channel, origin string, delta *upstreamChanges, accountOnly bool) (*float64, string) {
	headers := GetAuthHeader(ch.Key)
	switch origin {
	case "https://kumoapi.com":
		var usage struct {
			Remaining    *float64
			Unit         string
			IsValid      *bool
			Valid        *bool `json:"is_valid"`
			Subscription any
		}
		if common.Unmarshal(catalogRead(ctx, origin+"/v1/usage", headers), &usage) != nil ||
			usage.Unit != "Credits" || usage.Remaining == nil || usage.Subscription != nil ||
			(usage.IsValid != nil && !*usage.IsValid) || (usage.Valid != nil && !*usage.Valid) {
			return nil, ""
		}
		return usage.Remaining, usage.Unit
	case yunquOrigin:
		var usage struct {
			Code bool `json:"code"`
			Data struct {
				TotalAvailable *float64 `json:"total_available"`
				Unlimited      bool     `json:"unlimited_quota"`
				Owner          *struct {
					TotalAvailable *float64 `json:"total_available"`
				} `json:"user_quota"`
			} `json:"data"`
		}
		if common.Unmarshal(catalogRead(ctx, origin+"/api/usage/token/", headers), &usage) != nil || !usage.Code || usage.Data.Owner == nil || usage.Data.Owner.TotalAvailable == nil {
			return nil, ""
		}
		units := *usage.Data.Owner.TotalAvailable
		if !accountOnly && !usage.Data.Unlimited {
			if usage.Data.TotalAvailable == nil {
				return nil, ""
			}
			units = min(units, *usage.Data.TotalAvailable)
		}
		var status struct {
			Data struct {
				PerUnit  float64 `json:"quota_per_unit"`
				Currency string  `json:"quota_display_type"`
				Rate     float64 `json:"usd_exchange_rate"`
			} `json:"data"`
		}
		if common.Unmarshal(catalogRead(ctx, origin+"/api/status", nil), &status) != nil || status.Data.PerUnit <= 0 {
			return nil, ""
		}
		units /= status.Data.PerUnit
		if status.Data.Currency == "CNY" && status.Data.Rate > 0 {
			units *= status.Data.Rate
		} else if status.Data.Currency != "USD" {
			return nil, ""
		}
		if math.IsInf(units, 0) {
			return nil, ""
		}
		return &units, status.Data.Currency
	case "https://sixoner.ai", panshiOrigin, tntOrigin, "https://direct-vapi.chuangxiangai.asia", "https://vapi.chuangxiangai.asia":
		var usage struct {
			Balance      *float64
			Remaining    *float64
			IsValid      *bool
			Valid        *bool `json:"is_valid"`
			Subscription any
		}
		raw := catalogRead(ctx, origin+"/v1/usage", headers)
		if delta != nil && origin == panshiOrigin {
			delta.Panshi = readPanshiDays(ctx, headers, raw)
		}
		if common.Unmarshal(raw, &usage) != nil || usage.Subscription != nil || usage.IsValid != nil && !*usage.IsValid || usage.Valid != nil && !*usage.Valid {
			return nil, ""
		}
		// TNT returns only the key quota in remaining for capped keys.
		if accountOnly && (origin == tntOrigin || usage.Balance != nil) {
			return usage.Balance, "units"
		}
		if usage.Remaining != nil {
			return usage.Remaining, "units"
		}
		return usage.Balance, "units"
	default:
		if d := ch.GetBalanceDetail(); d != nil && d.Error != "" {
			return nil, ""
		}
		if ch.BalanceUpdatedTime < time.Now().Unix()-86400 {
			return nil, ""
		}
		return &ch.Balance, "USD"
	}
}

func upstreamBalanceState(remaining *float64) string {
	switch {
	case remaining == nil:
		return "unknown"
	case *remaining <= 0:
		return "empty"
	case *remaining <= 1:
		return "low"
	default:
		return "ok"
	}
}
