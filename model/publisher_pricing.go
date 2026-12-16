package model

import (
	"strings"
	"time"

	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
)

// The provider excludes Chinese holidays even during weekday peak hours.
// Do not extend the published 2027 calendar into a different year.
const deepSeekPeak = `weekday("Asia/Shanghai") >= 1 && weekday("Asia/Shanghai") <= 5 && ` +
	`((hour("Asia/Shanghai") >= 9 && hour("Asia/Shanghai") < 12) || (hour("Asia/Shanghai") >= 14 && hour("Asia/Shanghai") < 18)) && ` +
	`!((month("Asia/Shanghai") == 1 && day("Asia/Shanghai") <= 3) || ` +
	`(month("Asia/Shanghai") == 2 && day("Asia/Shanghai") >= 5 && day("Asia/Shanghai") <= 13) || ` +
	`(month("Asia/Shanghai") == 4 && day("Asia/Shanghai") >= 3 && day("Asia/Shanghai") <= 5) || ` +
	`(month("Asia/Shanghai") == 5 && day("Asia/Shanghai") <= 5) || ` +
	`(month("Asia/Shanghai") == 6 && day("Asia/Shanghai") == 9) || ` +
	`(month("Asia/Shanghai") == 9 && day("Asia/Shanghai") == 15) || ` +
	`(month("Asia/Shanghai") == 10 && day("Asia/Shanghai") <= 7))`

// Only fresh quotes from one table can be combined. All conditions and
// variable names come from local code, never from publisher markup.
func publisherExpression(rows []OfficialRate, exchange float64) string {
	if len(rows) == 0 || len(rows) > 2 {
		return ""
	}
	tiers := map[string]string{}
	for _, row := range rows {
		if row.Stale || row.URL == "" || row.URL != rows[0].URL || row.Currency != rows[0].Currency || tiers[row.Tier] != "" || row.Rates["p"] <= 0 || row.Rates["c"] <= 0 {
			return ""
		}
		var terms []string
		for _, key := range []string{"p", "cr", "cc", "cc1h", "cc12h", "ai", "c"} {
			rate, ok := row.Rates[key]
			if !ok {
				continue
			}
			if !(rate > 0 && rate <= 1e6) {
				return ""
			}
			value := decimal.NewFromFloat(rate)
			switch row.Currency {
			case "CNY":
				if !operation_setting.ValidCNYRate(exchange) {
					return ""
				}
				value = value.DivRound(decimal.NewFromFloat(exchange), 14)
			case "USD":
			default:
				return ""
			}
			if !value.IsPositive() {
				return ""
			}
			terms = append(terms, key+" * "+value.String())
		}
		if len(terms) != len(row.Rates) {
			return ""
		}
		tiers[row.Tier] = strings.Join(terms, " + ")
	}
	if len(tiers) == 1 && tiers[""] != "" {
		return `tier("standard", ` + tiers[""] + ")"
	}
	if len(tiers) != 2 {
		return ""
	}
	switch {
	case tiers["short"] != "" && tiers["long"] != "":
		return `len <= 272000 ? tier("short", ` + tiers["short"] + `) : tier("long", ` + tiers["long"] + ")"
	case tiers["≤100K"] != "" && tiers[">100K"] != "":
		return `len <= 100000 ? tier("0_100k", ` + tiers["≤100K"] + `) : tier("100k_plus", ` + tiers[">100K"] + ")"
	case tiers["<200K"] != "" && tiers["≥200K"] != "":
		return `len < 200000 ? tier("short", ` + tiers["<200K"] + `) : tier("long", ` + tiers["≥200K"] + ")"
	case tiers["peak"] != "" && tiers["off_peak"] != "":
		now := time.Now().In(priceZone)
		if now.Year() != 2027 && !(now.Year() == 2026 && now.Month() == time.December) {
			return ""
		}
		return deepSeekPeak + ` ? tier("peak", ` + tiers["peak"] + `) : tier("off_peak", ` + tiers["off_peak"] + ")"
	}
	return ""
}
