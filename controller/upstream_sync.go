package controller

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/shopspring/decimal"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm/clause"
)

// Credentials never follow the link to a public price site. A custom relay
// URL is not sufficient authorization to forward a key to a different path.
var upstreamCatalogs = map[string]string{
	"https://api.aigo0.com":                  "https://api.aigo0.com/api/v1/model-plaza",
	"https://api.panshiapi.com":              "https://panshiapi.com/api/v1/model-plaza",
	"https://sixoner.ai":                     "https://sixoner.ai/api/v1/model-plaza",
	"https://yunquapi.com":                   "https://yunquapi.com/api/pricing",
	"https://tntapi.com":                     "https://tntapi.com/api/v1/model-plaza",
	"https://kumoapi.com":                    "https://kumoapi.com/api/public/models",
	"https://direct-vapi.chuangxiangai.asia": "https://vapi.chuangxiangai.asia/api/v1/model-plaza",
	"https://vapi.chuangxiangai.asia":        "https://vapi.chuangxiangai.asia/api/v1/model-plaza",
}

var upstreamID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_./:@+-]{0,190}$`)

type publicQuote struct {
	KumoTag     string             `json:"kumo_tag,omitempty"`
	GroupID     string             `json:"group_id,omitempty"`
	ImageRates  map[string]float64 `json:"image_rates,omitempty"`
	GroupRate   float64            `json:"group_rate,omitempty"`
	Group       string             `json:"group"`
	Multiplier  float64            `json:"multiplier,omitempty"`
	Input       float64            `json:"input,omitempty"`
	Output      float64            `json:"output,omitempty"`
	Read        float64            `json:"read,omitempty"`
	Write       float64            `json:"write,omitempty"`
	Rates       map[string]float64 `json:"rates,omitempty"`
	Fingerprint string             `json:"fingerprint"`
}

type publicBook map[string][]publicQuote

func catalogRead(ctx context.Context, endpoint string, headers http.Header) []byte {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	if headers != nil {
		req.Header = headers
	}
	client := http.Client{Timeout: 12 * time.Second, Transport: yunquPricingTransport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		noteInventoryLimit(ctx, res)
		return nil
	}
	const maxBytes = 16 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return nil
	}
	return data
}

func parsePublicBook(data []byte) publicBook {
	var body struct {
		Data       any `json:"data"`
		Success    bool
		GroupRatio map[string]float64 `json:"group_ratio"`
	}
	if common.Unmarshal(data, &body) != nil {
		return nil
	}
	prices := publicBook{}
	root, _ := body.Data.(map[string]any)
	groups, _ := root["groups"].([]any)
	for _, g := range groups {
		group, _ := g.(map[string]any)
		name, _ := group["name"].(string)
		multiplier, _ := group["rate_multiplier"].(float64)
		models, _ := group["models"].([]any)
		for _, entry := range models {
			item, _ := entry.(map[string]any)
			id, _ := item["name"].(string)
			fields, _ := item["pricing"].(map[string]any)
			if !upstreamID.MatchString(id) || len(fields) == 0 || len(name) > 128 {
				continue
			}
			price := publicQuote{GroupID: catalogGroupID(group["id"]), Group: name, Multiplier: multiplier, GroupRate: multiplier}
			price.Input, _ = fields["input_price"].(float64)
			price.Output, _ = fields["output_price"].(float64)
			price.Read, _ = fields["cache_read_price"].(float64)
			price.Write, _ = fields["cache_write_price"].(float64)
			if effective, ok := item["effective_rate_multiplier"].(float64); ok {
				price.Multiplier = effective
			} else if scale, ok := group["rate_multiplier_unit_scale"].(float64); ok && scale != 1 {
				price.Multiplier = 0
			}
			if group["peak_rate_enabled"] == false {
				if fields["billing_mode"] == "image" {
					price.imagePrices(group, fields)
				} else {
					price.tokenPrices(fields)
				}
			}
			raw, _ := common.Marshal([]any{fields, group["peak_rate_enabled"], group["peak_rate_multiplier"]})
			price.Fingerprint = fmt.Sprintf("%x", common.Sha256Raw(raw))
			prices[id] = append(prices[id], price)
		}
	}
	entries, _ := body.Data.([]any)
	if len(entries) == 0 {
		entries, _ = root["list"].([]any)
	}
	for _, entry := range entries {
		item, _ := entry.(map[string]any)
		id, _ := item["model_name"].(string)
		if id == "" {
			id, _ = item["canonicalName"].(string)
		}
		if !upstreamID.MatchString(id) {
			continue
		}
		ratio, _ := item["model_ratio"].(float64)
		completion, _ := item["completion_ratio"].(float64)
		cache, _ := item["cache_ratio"].(float64)
		multiplier, _ := item["priceMultiplier"].(float64)
		// Keep the legacy final slot without fingerprinting unrelated groups.
		// Each selected group's multiplier is compared separately.
		raw, _ := common.Marshal([]any{item["charges"], item["billing_expr"], item["model_price"], item["cache_creation_ratio"], nil})
		q := publicQuote{Multiplier: multiplier, Input: ratio * 2e-6, Output: ratio * completion * 2e-6, Read: ratio * cache * 2e-6, Fingerprint: fmt.Sprintf("%x", common.Sha256Raw(raw))}
		if item["canonicalName"] != nil {
			if tags, ok := item["channelTags"].([]any); ok && len(tags) == 1 {
				q.KumoTag, _ = tags[0].(string)
			}
			q.creditPrices(item)
			prices[id] = append(prices[id], q)
			continue
		}
		if len(body.GroupRatio) > 0 && body.Success {
			groups, _ := item["enable_groups"].([]any)
			if item["billing_mode"] == "tiered_expr" {
				expr, _ := item["billing_expr"].(string)
				q.Rates = supplierFirstTier(expr)
				q.Input, q.Output, q.Read, q.Write = q.Rates["p"]/1e6, q.Rates["c"]/1e6, q.Rates["cr"]/1e6, q.Rates["cc"]/1e6
			} else if item["quota_type"] == float64(0) && item["billing_expr"] == nil && ratio > 0 && completion > 0 {
				q.Rates = map[string]float64{"p": ratio * 2, "c": ratio * 2 * completion}
				if v, ok := item["cache_ratio"].(float64); ok {
					q.Rates["cr"] = ratio * 2 * v
				}
				if v, ok := item["create_cache_ratio"].(float64); ok {
					q.Rates["cc"] = ratio * 2 * v
					q.Write = q.Rates["cc"] / 1e6
				}
			}
			for _, g := range groups {
				name, ok := g.(string)
				if !ok || body.GroupRatio[name] <= 0 {
					continue
				}
				q.Group, q.Multiplier = name, body.GroupRatio[name]
				prices[id] = append(prices[id], q)
			}
			continue
		}
		prices[id] = append(prices[id], q)
	}
	for _, quotes := range prices {
		slices.SortFunc(quotes, func(a, b publicQuote) int { return strings.Compare(a.Group, b.Group) })
	}
	return prices
}

// Older snapshots only fingerprinted the supplier fields. Do not announce
// a price change just because a previously opaque field is now decoded.
func sameSupplierPrice(a, b publicQuote) bool {
	if (a.Group != b.Group && (a.GroupID == "" || a.GroupID != b.GroupID)) || a.Fingerprint != b.Fingerprint || !maps.Equal(a.ImageRates, b.ImageRates) {
		return false
	}
	if a.Rates == nil && b.Rates != nil {
		if a.Group == "" {
			return a.Multiplier == b.Multiplier
		}
		return a.Multiplier == b.Multiplier || a.Multiplier == b.GroupRate
	}
	return a.Multiplier == b.Multiplier && a.Input == b.Input && a.Output == b.Output && a.Read == b.Read && a.Write == b.Write && maps.Equal(a.Rates, b.Rates)
}

type upstreamChanges struct {
	Binding       *procurementBinding `json:",omitempty"`
	PendingQuotes map[string]string   `json:",omitempty"` // Upstream model to last verified supplier group ID.
	Panshi        *panshiHistory      `json:",omitempty"`
	QuoteOrigin   string              `json:",omitempty"`
	Added         map[string]int64
	PriceChanged  map[string]int64
	Risk          map[string]string
}

func (d *upstreamChanges) missingQuote(id, groupID string) {
	if _, pending := d.PendingQuotes[id]; pending || d.Risk[id] != "" {
		return
	}
	if d.PendingQuotes == nil {
		d.PendingQuotes = make(map[string]string)
	}
	d.PendingQuotes[id] = groupID
	d.Risk[id] = "unavailable"
}

func updateCatalog(old model.UpstreamSnapshot, now int64, ids []string, prices publicBook, origin string, rule procurementRule) (model.UpstreamSnapshot, upstreamChanges) {
	var before []string
	var previous publicBook
	_ = common.UnmarshalJsonStr(old.Catalog, &before)
	_ = common.UnmarshalJsonStr(old.Quotes, &previous)
	var last upstreamChanges
	_ = common.UnmarshalJsonStr(old.Changes, &last)
	changes := upstreamChanges{Risk: map[string]string{}, Added: map[string]int64{}, PriceChanged: map[string]int64{}}
	for id, at := range last.Added {
		if now-at < 86400 {
			changes.Added[id] = at
		}
	}
	for id, at := range last.PriceChanged {
		changes.PriceChanged[id] = at
	}
	changes.QuoteOrigin = last.QuoteOrigin
	if last.QuoteOrigin != origin {
		previous = nil
	}
	changes.Binding = rule.binding(last, previous, prices)
	if changes.Binding != nil {
		rule.GroupID = changes.Binding.ID
	}
	sameBinding := last.Binding == nil || (changes.Binding != nil && last.Binding.ID == changes.Binding.ID && last.Binding.Channel == rule.Name)
	if last.QuoteOrigin == origin && rule.Origin == origin && sameBinding {
		changes.PendingQuotes = last.PendingQuotes
	}
	old.Attempt = now
	if len(ids) > 0 {
		slices.Sort(ids)
		ids = slices.Compact(ids)
		if len(before) > 0 {
			for _, id := range before {
				if _, ok := slices.BinarySearch(ids, id); !ok {
					changes.Risk[id] = "removed"
				}
			}
			for _, id := range ids {
				if _, ok := slices.BinarySearch(before, id); !ok {
					changes.Added[id] = now
				}
			}
		}
		raw, _ := common.Marshal(ids)
		old.Catalog = string(raw)
		old.CatalogAt = now
	}
	if len(prices) > 0 {
		raw, err := common.Marshal(prices)
		if err != nil {
			return old, changes
		}
		for id, quotes := range previous {
			if _, ok := changes.Risk[id]; ok {
				continue
			}
			if rule.Origin != origin || last.QuoteOrigin != origin {
				continue
			}
			check := rule.quoteCheck(id)
			prior := check.quote(quotes)
			if prior == nil || prior.Multiplier <= 0 {
				continue
			}
			current := check.quote(prices[id])
			if current == nil || current.Multiplier <= 0 || (prior.GroupID != "" && prior.GroupID != current.GroupID) {
				changes.missingQuote(id, prior.GroupID)
			} else if !sameSupplierPrice(*prior, *current) {
				changes.Risk[id] = "price"
				changes.PriceChanged[id] = now
			}
		}
		changes.QuoteOrigin = origin
		old.Quotes = string(raw)
		old.QuotesAt = now
	}
	raw, _ := common.Marshal(changes)
	old.Changes = string(raw)
	return old, changes
}

var upstreamNotify func(string) error

func syncCatalogs(ctx context.Context) error {
	return syncCatalogBooks(ctx, map[string]publicBook{})
}

func syncCatalogBooks(ctx context.Context, books map[string]publicBook) error {
	return syncCatalogWithRechecks(ctx, books, [2]time.Duration{5 * time.Second, 15 * time.Second})
}

func syncCatalogWithRechecks(ctx context.Context, books map[string]publicBook, delays [2]time.Duration) error {
	rules, err := loadProcurementRules(os.Getenv("TEXT_BILLING_SHADOW_DIR"))
	if err != nil {
		return err
	}
	var channels []model.Channel
	if err := model.DB.WithContext(ctx).Where("status = ?", common.ChannelStatusEnabled).Find(&channels).Error; err != nil {
		return err
	}

	var alerts []string
	nextRead := map[string]time.Time{}
	// Channel readiness depends on each key's quota, not the account total.
	// Share a result only within this run and for the same provider and key.
	type balanceKey struct{ origin, key string }
	type keyBalance struct {
		amount *float64
		unit   string
		panshi *panshiHistory
	}
	balances := make(map[balanceKey]keyBalance)
	type channelCatalog struct {
		channel     *model.Channel
		origin, url string
		old         model.UpstreamSnapshot
		rule        procurementRule
		ids         []string
		targets     []quoteCheck
	}
	var catalogs []channelCatalog
	checks := map[string]*quoteBatch{}
	for i := range channels {
		ch := &channels[i]
		origin := strings.TrimRight(ch.GetBaseURL(), "/")
		url, ok := upstreamCatalogs[origin]
		if !ok || ch.ChannelInfo.IsMultiKey || ch.Key == "" {
			continue
		}
		if _, ok := books[url]; !ok {
			books[url] = readQuoteBook(ctx, url)
		}
		var old model.UpstreamSnapshot
		if err := model.DB.WithContext(ctx).Where("channel_id = ?", ch.Id).Limit(1).Find(&old).Error; err != nil {
			return err
		}
		old.ChannelID = ch.Id
		var ids []string
		var list struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
			HasMore bool `json:"has_more"`
		}
		headers, err := buildFetchModelsHeaders(ch, ch.Key)
		if err == nil && common.Unmarshal(catalogRead(ctx, origin+"/v1/models", headers), &list) == nil && !list.HasMore {
			for _, item := range list.Data {
				if upstreamID.MatchString(item.ID) {
					ids = append(ids, item.ID)
				}
			}
		}
		rule := rules[ch.Id]
		if !rule.matchesChannel(ch.Name, origin) {
			rule = procurementRule{}
		}
		catalogs = append(catalogs, channelCatalog{channel: ch, origin: origin, url: url, old: old, rule: rule, ids: ids})
		if rule.Origin == "" && old.QuotesAt == 0 && old.Quotes == "" {
			continue
		}
		if checks[url] == nil {
			checks[url] = &quoteBatch{targets: map[quoteCheck]int{}}
		}
		if rule.Origin == "" {
			continue
		}
		var last upstreamChanges
		var previous publicBook
		if common.UnmarshalJsonStr(old.Changes, &last) == nil && last.QuoteOrigin == origin {
			_ = common.UnmarshalJsonStr(old.Quotes, &previous)
		}
		if b := rule.binding(last, previous, books[url]); b != nil {
			rule.GroupID = b.ID
		}
		var mapping map[string]string
		_ = common.UnmarshalJsonStr(ch.GetModelMapping(), &mapping)
		catalog := &catalogs[len(catalogs)-1]
		for _, name := range ch.GetModels() {
			id := cmp.Or(mapping[name], name)
			if !upstreamID.MatchString(name) || !upstreamID.MatchString(id) || rule.invoiceCovers(name, id, books[url][id]) {
				continue
			}
			target := rule.quoteCheck(id)
			checks[url].targets[target] = 0
			catalog.targets = append(catalog.targets, target)
		}
	}
	if err := recheckQuotes(ctx, books, checks, delays); err != nil {
		return err
	}
	for _, catalog := range catalogs {
		ch, origin, url := catalog.channel, catalog.origin, catalog.url
		old, rule, ids := catalog.old, catalog.rule, catalog.ids
		prices := books[url]
		batch := checks[url]
		uncertain := batch != nil && batch.inconclusive(prices, catalog.targets)
		if uncertain {
			prices = nil
		}
		snapshot, delta := updateCatalog(old, time.Now().Unix(), ids, prices, origin, rule)
		rule = rule.boundTo(delta)
		// A configured model may never have had a quote in the previous snapshot.
		for _, target := range catalog.targets {
			if len(prices) > 0 && batch.targets[target] == 3 && target.missing(prices) {
				delta.missingQuote(target.model, rule.GroupID)
			}
		}
		key := balanceKey{origin, ch.Key}
		cached, found := balances[key]
		if found {
			snapshot.Balance, snapshot.BalanceUnit, delta.Panshi = cached.amount, cached.unit, cached.panshi
		} else {
			// Serialize wallet checks across keys sharing the same upstream.
			if wait := time.Until(nextRead[url]); wait > 0 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(wait):
				}
			}
			snapshot.Balance, snapshot.BalanceUnit = readUpstreamBalance(ctx, ch, origin, &delta)
			nextRead[url] = time.Now().Add(time.Second)
			// Other providers can fall back to channel-local cached values.
			switch origin {
			case yunquOrigin, "https://kumoapi.com", "https://sixoner.ai", panshiOrigin, tntOrigin, "https://direct-vapi.chuangxiangai.asia", "https://vapi.chuangxiangai.asia":
				balances[key] = keyBalance{snapshot.Balance, snapshot.BalanceUnit, delta.Panshi}
			}
		}
		messages := catalogAlerts(ch, rule, ids, prices, &delta)
		raw, err := common.Marshal(delta)
		if err != nil {
			return err
		}
		snapshot.Changes = string(raw)
		// Queue before advancing the snapshot so an enqueue failure can be retried.
		if upstreamNotify != nil {
			for _, message := range messages {
				if err := upstreamNotify(message); err != nil {
					return err
				}
			}
		}
		snapshot.BalanceState = upstreamBalanceState(snapshot.Balance)
		if old.BalanceState != snapshot.BalanceState && snapshot.BalanceState != "ok" && !inventoryManaged(origin) {
			label := map[string]string{"empty": "余额已用尽", "low": "余额偏低", "unknown": "余额无法核实"}[snapshot.BalanceState]
			if snapshot.Balance != nil {
				label += fmt.Sprintf(" %.4f %s", *snapshot.Balance, snapshot.BalanceUnit)
			}
			alerts = append(alerts, fmt.Sprintf("#%d %s", ch.Id, label))
		}
		if err := model.DB.WithContext(ctx).Clauses(clause.OnConflict{UpdateAll: true}).Create(&snapshot).Error; err != nil {
			return err
		}
		if old.CatalogAt == old.Attempt && len(ids) == 0 {
			alerts = append(alerts, fmt.Sprintf("#%d 模型目录读取失败", ch.Id))
		}
		if !uncertain && old.QuotesAt > 0 && old.QuotesAt == old.Attempt && len(prices) == 0 {
			alerts = append(alerts, fmt.Sprintf("#%d 报价读取失败", ch.Id))
		}
	}
	if upstreamNotify != nil {
		rows, _, err := upstreamEvaluation()
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.Bill != nil && r.Bill.State == "difference" && upstreamID.MatchString(r.Model) {
				alerts = append(alerts, fmt.Sprintf("#%d %s %s 实扣与采购价不符，请核对分组、阶梯与缓存期限", r.ChannelID, r.Model, r.Bill.Date))
			}
			if r.Configured && r.Limit == "over" && upstreamID.MatchString(r.Model) {
				alerts = append(alerts, fmt.Sprintf("#%d %s 分项成本占比 %.2f%%", r.ChannelID, r.Model, 100*r.Worst))
			}
		}
	}
	if len(alerts) > 0 && upstreamNotify != nil {
		for chunk := range slices.Chunk(alerts, 10) {
			if err := upstreamNotify("🟠 上游风险 · 请核查\n" + strings.Join(chunk, "\n")); err != nil {
				return err
			}
		}
	}
	return nil
}

// Manual and scheduled calls share one lease, including during handoff.
func beginUpstreamSync(now time.Time, manual bool, id int) (bool, error) {
	db := model.DB
	if manual {
		var lease model.UpstreamSnapshot
		result := db.Select("channel_id").Where("channel_id = ?", model.UpstreamScheduleID).Limit(1).Find(&lease)
		if result.Error != nil {
			return false, result.Error
		}
		id = lease.ChannelID
	}
	if id == 0 {
		if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.UpstreamSnapshot{}).Error; err != nil {
			return false, err
		}
	}
	age := 6 * time.Hour
	if manual {
		age = time.Minute
	}
	result := db.Model(&model.UpstreamSnapshot{}).Where("channel_id = ? AND attempt < ? AND catalog_at < ?", id, now.Add(-age).Unix(), now.Unix()).Updates(map[string]any{"attempt": now.Unix(), "catalog_at": now.Add(5 * time.Minute).Unix()})
	if result.Error != nil || result.RowsAffected != 1 {
		return false, result.Error
	}
	run := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		books := map[string]publicBook{}
		rawByURL := map[string][]byte{}
		var discoveryErr error
		for origin, endpoint := range upstreamCatalogs {
			raw, exists := rawByURL[endpoint]
			if !exists {
				raw = catalogRead(ctx, endpoint, nil)
				rawByURL[endpoint] = raw
				if origin != yunquOrigin {
					books[endpoint] = parsePublicBook(raw)
				}
			}
			if items := candidateCatalog(raw); len(items) > 0 {
				if _, e := registerCandidates(ctx, origin, items, "catalog"); e != nil {
					discoveryErr = e
				}
			}
		}
		err := syncCatalogBooks(ctx, books)
		if err == nil {
			err = discoveryErr
		}
		if err != nil && upstreamNotify != nil {
			_ = upstreamNotify("🟠 上游目录同步未完成\n请检查渠道连接和上游评估记录")
		}
		released := db.Model(&model.UpstreamSnapshot{}).Where("channel_id = ? AND attempt = ?", id, now.Unix()).Update("catalog_at", 0)
		if err != nil {
			return err
		}
		return released.Error
	}
	if manual {
		go run()
		return true, nil
	}
	return true, run()
}

// The private handler stays in flight through synchronization so retirement
// cannot interrupt a scheduled catalog read.
func RunUpstreamSchedule() error {
	now := time.Now()
	if err := model.ClaimUpstreamSchedule(now.Unix()); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	reportErr := service.ReportDisconnects(ctx, now, disconnectTotals)
	return errors.Join(reportErr, upstreamTick(now, model.UpstreamScheduleID))
}

func upstreamTick(now time.Time, id int) error {
	_, syncErr := beginUpstreamSync(now, false, id)
	local := now.UTC().Add(8 * time.Hour)
	if local.Hour() == 9 && upstreamNotify != nil {
		start := now.Unix() - int64(local.Minute()*60+local.Second())
		sent := model.DB.Model(&model.UpstreamSnapshot{}).Where("channel_id = ? AND quotes_at < ?", id, start).Update("quotes_at", now.Unix())
		if sent.Error != nil {
			return sent.Error
		}
		if sent.RowsAffected == 1 {
			if err := sendUpstreamSummary(upstreamNotify); err != nil {
				model.DB.Model(&model.UpstreamSnapshot{}).Where("channel_id = ? AND quotes_at = ?", id, now.Unix()).Update("quotes_at", start-1)
				return err
			}
		}
	}
	return syncErr
}

func StartUpstreamSync(notify func(string) error) {
	upstreamNotify = notify
	if !common.IsMasterNode {
		return
	}
	go func() {
		for {
			if err := upstreamTick(time.Now(), 0); err != nil {
				common.SysError("upstream schedule failed")
			}
			time.Sleep(5 * time.Minute)
		}
	}()
}

func RefreshUpstream(c *gin.Context) {
	started, err := beginUpstreamSync(time.Now(), true, 0)
	if err != nil {
		common.ApiErrorT(c, "Operation failed")
		return
	}
	common.ApiSuccess(c, started)
}

// These key-scoped endpoints expose totals, not request-level receipts.
func disconnectTotals(ctx context.Context, channel int, day time.Time) (service.SupplierTotals, error) {
	var out service.SupplierTotals
	origin := map[int]string{8: "https://kumoapi.com", 37: "https://direct-vapi.chuangxiangai.asia"}[channel]
	unavailable := errors.New("supplier totals unavailable")
	if origin == "" {
		return out, unavailable
	}
	var ch model.Channel
	err := model.DB.WithContext(ctx).Where("id = ? AND status = ?", channel, common.ChannelStatusEnabled).First(&ch).Error
	if err != nil || strings.TrimSuffix(ch.GetBaseURL(), "/") != origin || ch.ChannelInfo.IsMultiKey || ch.Key == "" {
		return out, unavailable
	}
	date := day.Format(time.DateOnly)
	raw := catalogRead(ctx, origin+"/v1/usage", GetAuthHeader(ch.Key))
	var bill struct {
		Unit, Timezone string
		Valid          bool `json:"isValid"`
		Periods        struct {
			Today struct {
				From, To string
				Requests *int64
				Cost     *decimal.Decimal
			}
		}
		Days []panshiDay `json:"daily_usage"`
	}
	if common.Unmarshal(raw, &bill) != nil {
		return out, unavailable
	}
	if channel == 8 {
		v := bill.Periods.Today
		if bill.Unit != "Credits" || bill.Timezone != "Asia/Singapore" || v.From != date || v.To != date ||
			v.Requests == nil || *v.Requests < 0 || v.Cost == nil || v.Cost.Exponent() < -16 || v.Cost.Exponent() > 12 ||
			v.Cost.IsNegative() || v.Cost.GreaterThan(decimal.NewFromInt(1e12)) {
			return out, unavailable
		}
		return service.SupplierTotals{Requests: *v.Requests, Amount: v.Cost.String(), Unit: "Credits"}, nil
	}
	if !bill.Valid || bill.Unit != "USD" {
		return out, unavailable
	}
	for _, d := range bill.Days {
		if d.Date != date {
			continue
		}
		if out.Unit != "" || d.Requests < 0 || d.Actual == nil || *d.Actual < 0 || *d.Actual > 1e12 {
			return service.SupplierTotals{}, unavailable
		}
		out = service.SupplierTotals{Requests: d.Requests, Amount: decimal.NewFromFloat(*d.Actual).String(), Unit: "上游额度"}
	}
	if out.Unit == "" {
		return out, unavailable
	}
	return out, nil
}
