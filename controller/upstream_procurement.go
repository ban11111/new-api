package controller

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// Kumo publishes routing tags, not the scheduling group on the invoice.
// Configure this association only after reconciling the key and its receipts.
type kumoCatalogBinding struct {
	Group  string
	Tag    string
	Models []string
}

// procurement.json binds a reviewed account to an exact origin and supplier
// group. Unit includes the cost of funding one balance unit in CNY. The
// monitor and evaluation share this binding. Short-request fees use purchase.json.
type procurementRule struct {
	Name, Origin, Group string
	GroupID             string              `json:"group_id,omitempty"`
	KumoCatalog         *kumoCatalogBinding `json:"kumo_catalog,omitempty"`
	// Optional account invoice rates per million tokens when no catalog exists.
	Verified map[string]map[string]float64
	// An invoice for a local alias is valid only for its reviewed upstream ID.
	VerifiedUpstream map[string]string `json:"verified_upstream"`
	Unit             float64
}

func (rule procurementRule) matchesInvoiceModel(local, upstream string) bool {
	expected, pinned := rule.VerifiedUpstream[local]
	if !pinned {
		return local == upstream
	}
	return expected != "" && expected == upstream
}

func (rule procurementRule) invoiceCovers(local, upstream string, quotes []publicQuote) bool {
	rates := rule.Verified[local]
	return len(quotes) == 0 && rule.matchesInvoiceModel(local, upstream) && rates["p"] > 0 && rates["c"] > 0
}

func loadProcurementRules(dir string) (map[int]procurementRule, error) {
	if dir == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, "procurement.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rules map[int]procurementRule
	if common.Unmarshal(raw, &rules) != nil {
		return nil, fmt.Errorf("invalid procurement rules")
	}
	return rules, nil
}

func (rule procurementRule) matchesChannel(name, origin string) bool {
	return rule.Name == name && origin != "" && rule.Origin == origin && rule.Unit > 0
}

func (r *evaluationRow) applyProcurement(rule procurementRule, origin, upstream string) {
	if !r.Configured || !rule.matchesChannel(r.Channel, origin) {
		return
	}
	match := rule.quoteCheck(upstream).quote(r.Quotes)
	if len(r.Quotes) == 0 && len(rule.Verified[r.Model]) > 0 {
		match = &publicQuote{Multiplier: 1, Rates: rule.Verified[r.Model]}
	}
	if match == nil || match.Multiplier <= 0 {
		return
	}
	if len(match.ImageRates) > 0 {
		// An image tier is CNY per image, never a price per million tokens.
		costs := make(map[string]float64, len(match.ImageRates))
		for tier, rate := range match.ImageRates {
			v := rate * match.Multiplier * rule.Unit
			if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
				return
			}
			costs[tier] = v
		}
		r.ImagePurchase = costs
		return
	}
	if match.Rates["p"] <= 0 || match.Rates["c"] <= 0 {
		return
	}
	next := make(map[string]float64)
	for k, v := range match.Rates {
		// Some catalogs include placeholders for the other protocol's TTL.
		if (k == "cc1h" && strings.HasPrefix(r.Model, "gpt-")) || (k == "cc12h" && strings.HasPrefix(r.Model, "claude-")) {
			continue
		}
		cost := v * match.Multiplier * rule.Unit
		if cost < 0 || math.IsNaN(cost) || math.IsInf(cost, 0) {
			return
		}
		if current, ok := r.Purchase[k]; ok && math.Abs(cost-current) > 1e-10*max(cost, current) {
			r.Change = "price"
			return
		}
		next[k] = cost
	}
	for k, v := range r.Purchase {
		next[k] = v
	}
	r.Purchase = next
}

func (q *publicQuote) tokenPrices(fields map[string]any) {
	if fields["billing_mode"] != "token" {
		return
	}
	tiers, ok := fields["intervals"].([]any)
	if !ok && fields["intervals"] != nil {
		return
	}
	if len(tiers) > 0 {
		first, ok := tiers[0].(map[string]any)
		if !ok || first["min_tokens"] != float64(0) {
			return
		}
		for _, field := range []string{"input_multiplier", "output_multiplier", "cache_read_multiplier", "cache_write_multiplier"} {
			if first[field] != nil {
				return
			}
		}
		fields = first
	}
	rates := map[string]float64{}
	for k, field := range map[string]string{"p": "input_price", "c": "output_price", "cr": "cache_read_price", "cc": "cache_write_price", "cc1h": "cache_write_1h_price", "cc12h": "cache_write_12h_price"} {
		if v, ok := fields[field].(float64); ok {
			if v < 0 || math.IsInf(v*1e6, 0) {
				return
			}
			rates[k] = v * 1e6
		}
	}
	q.Rates = rates
}

func (q *publicQuote) creditPrices(item map[string]any) {
	if item["priceCurrency"] != "usd" {
		return
	}
	charges, _ := item["charges"].(map[string]any)
	rates := map[string]float64{}
	for k, field := range map[string]string{"p": "prompt", "c": "completion", "cr": "cache_read", "cc": "cache_write_5m", "cc1h": "cache_write_1h", "cc12h": "cache_write_12h"} {
		if charges[field] == nil {
			continue
		}
		entry, _ := charges[field].(map[string]any)
		raw, _ := entry["price"].(string)
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v < 0 || math.IsInf(v, 0) || math.IsNaN(v) || entry["unit"] != "per_M_tokens" {
			return
		}
		rates[k] = v
	}
	q.Rates = rates
	q.Input, q.Output, q.Read, q.Write = rates["p"]/1e6, rates["c"]/1e6, rates["cr"]/1e6, rates["cc"]/1e6
}

// Only accept flat numeric terms or a single context-length split. Never
// execute an arbitrary formula from the catalog to calculate procurement.
const supplierTerm = `(?:p|c|cr|cc|cc1h|cc12h)\s*\*\s*[0-9]+(?:\.[0-9]+)?`
const supplierTier = `tier\("[a-zA-Z0-9_]+",\s*(` + supplierTerm + `(?:\s*\+\s*` + supplierTerm + `)*)\)`

var flatQuote = regexp.MustCompile("^" + supplierTier + "$")
var splitQuote = regexp.MustCompile(`^len (<=|>) [1-9][0-9]* \? ` + supplierTier + " : " + supplierTier + "$")

func supplierFirstTier(expr string) map[string]float64 {
	if len(expr) > 4096 {
		return nil
	}
	var body string
	if parts := flatQuote.FindStringSubmatch(expr); parts != nil {
		body = parts[1]
	} else if parts := splitQuote.FindStringSubmatch(expr); parts != nil {
		body = parts[2]
		if parts[1] == ">" {
			body = parts[3]
		}
	} else {
		return nil
	}
	rates := map[string]float64{}
	for term := range strings.SplitSeq(body, "+") {
		name, value, _ := strings.Cut(term, "*")
		name = strings.TrimSpace(name)
		v, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if _, dup := rates[name]; dup || err != nil {
			return nil
		}
		rates[name] = v
	}
	return rates
}

func yunquPurchaseBook(ctx context.Context) publicBook {
	token := strings.TrimSpace(os.Getenv("YUNQU_PRICING_TOKEN"))
	if token == "" {
		return parsePublicBook(catalogRead(ctx, yunquOrigin+defaultEndpoint, nil))
	}
	if strings.ContainsAny(token, " \t\r\n") {
		return nil
	}
	client := &http.Client{Transport: yunquPricingTransport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	status, err := yunquCatalogGET(ctx, client, "/api/status", "")
	var s struct {
		Success bool
		Data    struct {
			Price    float64
			Currency string `json:"quota_display_type"`
		}
	}
	if err != nil || common.Unmarshal(status, &s) != nil || !s.Success || s.Data.Currency != "CNY" || s.Data.Price != 1 {
		return nil
	}
	data, err := yunquCatalogGET(ctx, client, defaultEndpoint, token)
	if err != nil {
		return nil
	}
	var result struct{ Success bool }
	if common.Unmarshal(data, &result) != nil || !result.Success {
		return nil
	}
	return parsePublicBook(data)
}

func (q *publicQuote) imagePrices(group, fields map[string]any) {
	if group["image_rate_independent"] == true {
		q.Multiplier, _ = group["image_rate_multiplier"].(float64)
	}
	intervals, _ := fields["intervals"].([]any)
	rates := map[string]float64{}
	for _, raw := range intervals {
		tier, _ := raw.(map[string]any)
		label, _ := tier["tier_label"].(string)
		v, _ := tier["per_request_price"].(float64)
		if (label != "1K" && label != "2K" && label != "4K") || v <= 0 || rates[label] != 0 {
			return
		}
		rates[label] = v
	}
	if len(rates) > 0 {
		q.ImageRates = rates
	}
}
