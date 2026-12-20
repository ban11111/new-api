package controller

import (
	"context"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const panshiOrigin = "https://api.panshiapi.com"

// Daily totals avoid mixing a previous promotion with the current group rate.
// Keep only the latest model sample, never credentials or request contents.
type panshiDay struct {
	Date     string
	Requests int64
	Actual   *float64 `json:"actual_cost"`
}
type panshiStat struct {
	Model    string
	Requests int64
	Input    *int64   `json:"input_tokens"`
	Output   *int64   `json:"output_tokens"`
	Read     *int64   `json:"cache_read_tokens"`
	Write    *int64   `json:"cache_creation_tokens"`
	Total    int64    `json:"total_tokens"`
	Actual   *float64 `json:"actual_cost"`
	Date     string
}
type panshiUsage struct {
	Valid bool `json:"isValid"`
	Unit  string
	Days  []panshiDay  `json:"daily_usage"`
	Stats []panshiStat `json:"model_stats"`
}
type panshiHistory struct {
	Failed bool
	Models map[string]panshiStat
}
type billCheck struct {
	State            string
	Date             string
	Requests         int64
	Actual, Expected *float64
	Cache            map[string]float64 `json:",omitempty"`
}

func readPanshiDays(ctx context.Context, headers http.Header, raw []byte) *panshiHistory {
	history := &panshiHistory{Failed: true, Models: map[string]panshiStat{}}
	var overview panshiUsage
	if common.Unmarshal(raw, &overview) != nil || !overview.Valid || overview.Unit != "USD" || overview.Days == nil {
		return history
	}
	slices.SortFunc(overview.Days, func(a, b panshiDay) int { return strings.Compare(b.Date, a.Date) })
	count := 0
	for _, day := range overview.Days {
		if day.Requests == 0 {
			continue
		}
		if _, err := time.Parse(time.DateOnly, day.Date); err != nil || day.Actual == nil || *day.Actual < 0 || day.Requests < 0 {
			return history
		}
		// Bound both request rate and work within the shared sync lease.
		select {
		case <-ctx.Done():
			return history
		case <-time.After(time.Second):
		}
		var result panshiUsage
		endpoint := panshiOrigin + "/v1/usage?start_date=" + day.Date + "&end_date=" + day.Date
		if common.Unmarshal(catalogRead(ctx, endpoint, headers), &result) != nil || !result.Valid || result.Unit != "USD" {
			return history
		}
		var requests int64
		var cost float64
		seen := map[string]bool{}
		for _, s := range result.Stats {
			if !upstreamID.MatchString(s.Model) || seen[s.Model] || s.Requests <= 0 || s.Requests > day.Requests-requests || s.Actual == nil || *s.Actual < 0 {
				return history
			}
			seen[s.Model] = true
			cost += *s.Actual
			requests += s.Requests
		}
		if requests != day.Requests || math.Abs(cost-*day.Actual) > 1e-8 {
			return history
		}
		for _, s := range result.Stats {
			if _, ok := history.Models[s.Model]; !ok {
				s.Date = day.Date
				history.Models[s.Model] = s
			}
		}
		count++
		if count == 3 {
			break
		}
	}
	history.Failed = false
	return history
}

// The upstream combines all cache creation durations. Never infer a TTL rate
// or replace a reviewed price from an aggregate residual.
func (r *evaluationRow) reconcilePanshi(h *panshiHistory, id string, unit float64) {
	b := &billCheck{State: "unavailable"}
	r.Bill = b
	if h == nil || h.Failed || unit <= 0 {
		return
	}
	s, ok := h.Models[id]
	if !ok {
		b.State = "idle"
		return
	}
	b.State = "partial"
	b.Date = s.Date
	b.Requests = s.Requests
	if s.Actual == nil || *s.Actual <= 0 || s.Input == nil || s.Output == nil || s.Read == nil || s.Write == nil || s.Total <= 0 {
		return
	}
	actual := *s.Actual * unit
	if math.IsInf(actual, 0) {
		return
	}
	b.Actual = &actual
	// A pure cache-read debit is directly attributable. Cache creation is
	// never auto-filled because multiple TTLs share its counter.
	if *s.Input == 0 && *s.Output == 0 && *s.Write == 0 && *s.Read == s.Total && r.Purchase["p"] > 0 && r.Purchase["c"] > 0 {
		if _, known := r.Purchase["cr"]; !known {
			rate := actual * 1e6 / float64(s.Total)
			if !(rate > 0) || math.IsInf(rate, 0) {
				return
			}
			r.Purchase["cr"] = rate
		}
	}
	remaining := s.Total
	expected := 0.
	for k, n := range map[string]int64{"p": *s.Input, "c": *s.Output, "cr": *s.Read, "cc": *s.Write} {
		if n < 0 || n > remaining {
			return
		}
		remaining -= n
		if n == 0 {
			continue
		}
		rate, found := r.Purchase[k]
		if !found {
			return
		}
		expected += float64(n) * rate / 1e6
	}
	if remaining != 0 || math.IsInf(expected, 0) {
		return
	}
	b.Expected = &expected
	if math.Abs(expected-actual) > 1e-8*unit+1e-10*actual {
		b.State = "difference"
		return
	}
	b.State = "matched"
	// Attribute cache charges only when exactly one cache category was used
	// and the independent reviewed rate reproduces the actual debit.
	if (*s.Read > 0) == (*s.Write > 0) {
		return
	}
	key, n := "cr", *s.Read
	if *s.Write > 0 {
		key, n = "cc", *s.Write
	}
	residual := actual*1e6 - float64(*s.Input)*r.Purchase["p"] - float64(*s.Output)*r.Purchase["c"]
	if residual > 0 && math.Abs(residual/float64(n)-r.Purchase[key]) <= 1e-7 {
		b.Cache = map[string]float64{key: residual / float64(n)}
	}
}
