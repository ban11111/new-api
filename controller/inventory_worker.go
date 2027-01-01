package controller

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"gorm.io/gorm"
)

// The private manifest binds a reviewed account to an exact origin. Never
// infer an account balance from the most recently refreshed channel.
type inventorySource = model.InventorySource
type inventoryTarget struct {
	platform model.InventoryPlatform
	ids      []int
	source   inventorySource
	cost     *float64
}

func inventoryOrigin(ch *model.Channel) string {
	if ch.Type == constant.ChannelTypeAIand && ch.BaseURL != nil && strings.TrimSuffix(*ch.BaseURL, "/") == "https://api.aiand.com" && !ch.ChannelInfo.IsMultiKey {
		return "https://api.aiand.com"
	}
	return ch.PlatformOrigin()
}

func inventoryTargets(db *gorm.DB, live bool) ([]inventoryTarget, error) {
	sources := map[string]inventorySource{}
	if v := model.ActiveRuntime.Load(); v != nil {
		sources = v.Config.Sources
	} else if path := service.InventoryFile("INVENTORY_SOURCES_FILE", "inventory-sources.json"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil || common.Unmarshal(raw, &sources) != nil {
			return nil, errors.New("inventory source manifest unavailable")
		}
	}
	rules, err := loadProcurementRules(os.Getenv("TEXT_BILLING_SHADOW_DIR"))
	if err != nil {
		common.SysError("inventory procurement rules unavailable")
		rules = nil
	}
	var channels []model.Channel
	if err = db.Select("id", "type", "base_url", "channel_info", "name", "status", "balance_wallet_id").Find(&channels).Error; err != nil {
		return nil, err
	}
	origins := map[string][]model.Channel{}
	for i := range channels {
		origin := inventoryOrigin(&channels[i])
		if origin != "" {
			origins[origin] = append(origins[origin], channels[i])
		}
	}
	var platforms []model.InventoryPlatform
	if err = db.Find(&platforms).Error; err != nil {
		return nil, err
	}
	known := map[string]model.InventoryPlatform{}
	for _, p := range platforms {
		known[p.Origin] = p
		if _, ok := origins[p.Origin]; !ok {
			origins[p.Origin] = nil
		}
	}
	accounts := map[string]string{}
	for origin, src := range sources {
		if src.Account == "" {
			continue
		}
		if previous, ok := accounts[src.Account]; ok && previous != origin {
			return nil, errors.New("duplicate inventory account binding")
		}
		accounts[src.Account] = origin
	}
	var targets []inventoryTarget
	blocked := errors.New("resolve inventory deliveries before handover")
	for origin, members := range origins {
		src := sources[origin]
		previous := known[origin]
		p := model.InventoryPlatform{ID: previous.ID, Origin: origin, Name: strings.TrimPrefix(origin, "https://"), Mode: "unbound"}
		if src.Name != "" {
			p.Name = src.Name
		}
		t := inventoryTarget{source: src}
		conflict := false
		for i := range members {
			c := &members[i]
			t.ids = append(t.ids, c.Id)
			if rule := rules[c.Id]; rule.matchesChannel(c.Name, origin) {
				if t.cost != nil && *t.cost != rule.Unit {
					conflict = true
				}
				t.cost = &rule.Unit
			}
			if c.Id == src.Channel && c.Status == common.ChannelStatusEnabled && src.Account != "" && src.Unit != "" && src.MinSeconds >= 0 && src.MinSeconds <= 86400 {
				p.Source = c.Id
				p.Epoch = src.Account + "/" + src.Unit
				if src.Mode == "shadow" || src.Mode == "live" && live {
					p.Mode = src.Mode
				}
			}
		}
		if conflict {
			t.cost = nil
		}
		if p != previous {
			if err = db.Transaction(func(tx *gorm.DB) error {
				if previous.ID != 0 {
					// Serialize handover with the last in-flight sample and its outbox events.
					if err := model.LockInventoryHandover(tx, previous.ID); err != nil {
						return err
					}
				}
				if err := tx.Save(&p).Error; err != nil {
					return err
				}
				if previous.ID == 0 {
					return nil
				}
				if previous.Mode == "live" && (previous.Mode != p.Mode || previous.Epoch != p.Epoch) {
					var outstanding int64
					if err := tx.Model(&model.InventoryEvent{}).Where("platform = ? AND status IN ?", p.ID, []string{"pending", "sending", "unknown", "failed"}).Count(&outstanding).Error; err != nil {
						return err
					}
					if outstanding > 0 {
						return blocked
					}
				}
				if previous.Epoch != p.Epoch {
					return tx.Model(&model.InventoryState{}).Where("platform = ?", p.ID).Updates(map[string]any{"epoch": "", "raw": nil, "balance": nil, "cost": nil, "success": 0, "hour": nil, "daily": nil, "miss": 0, "level": "", "speed": 0, "clocks": "", "next_due": 0}).Error
				}
				if previous.Mode != p.Mode {
					return tx.Model(&model.InventoryState{}).Where("platform = ?", p.ID).Updates(map[string]any{"clocks": "", "next_due": 0}).Error
				}
				return nil
			}); err != nil {
				if errors.Is(err, blocked) {
					common.SysError(err.Error())
					continue
				}
				return nil, err
			}
		}
		if p.Mode != "unbound" {
			t.platform = p
			targets = append(targets, t)
		}
	}
	return targets, nil
}

// Capture provider throttling for read-only inventory requests only.
type inventoryRetryKey struct{}

func noteInventoryLimit(ctx context.Context, response *http.Response) {
	until, ok := ctx.Value(inventoryRetryKey{}).(*int64)
	if !ok || response.StatusCode != http.StatusTooManyRequests && response.StatusCode != http.StatusServiceUnavailable {
		return
	}
	now := time.Now().Unix()
	value := response.Header.Get("Retry-After")
	seconds := int64(60)
	if d, err := http.ParseTime(value); err == nil {
		seconds = d.Unix() - now
	} else if n, err := strconv.ParseInt(value, 10, 32); err == nil {
		seconds = n
	}
	*until = now + max(1, seconds)
}

func readInventory(ctx context.Context, t inventoryTarget) *float64 {
	ch, err := model.GetChannelById(t.platform.Source, true)
	if err != nil || inventoryOrigin(ch) != t.platform.Origin || ch.Status != common.ChannelStatusEnabled {
		return nil
	}
	origin := t.platform.Origin
	if ch.BalanceWalletID != 0 {
		wallet, err := model.GetBalanceWallet(ch.BalanceWalletID)
		if err != nil || wallet.OwnerID != ch.Id || (origin == tntOrigin && wallet.Field != "balance") {
			return nil
		}
		return readInventoryWallet(ctx, ch, wallet, t.source.Unit, t.platform.Mode == "live")
	}
	switch origin {
	case "https://api.aiand.com":
		var response struct {
			Currency string
			Balance  *float64 `json:"balance,string"`
		}
		if common.Unmarshal(catalogRead(ctx, origin+"/billing/balance", GetAuthHeader(ch.Key)), &response) != nil || !strings.EqualFold(response.Currency, "USD") || t.source.Unit != "USD" {
			return nil
		}
		return response.Balance
	case yunquOrigin, "https://kumoapi.com", "https://sixoner.ai", panshiOrigin, tntOrigin, "https://direct-vapi.chuangxiangai.asia", "https://vapi.chuangxiangai.asia":
		amount, unit := readBalanceScope(ctx, ch, origin, nil, true)
		if unit != t.source.Unit {
			return nil
		}
		return amount
	default:
		cfg, _, err := model.GetPlatformBalance(origin)
		if err != nil || cfg.Mode == "default" {
			return nil
		}
		wallet, err := configuredWallet(ch, nil, platformWalletInput(cfg))
		if err != nil {
			return nil
		}
		return readInventoryWallet(ctx, ch, wallet, t.source.Unit, false)
	}
}
func readInventoryWallet(ctx context.Context, ch *model.Channel, w *model.BalanceWallet, unit string, live bool) *float64 {
	// Match the reviewed procurement unit. Some wallets display ten credits as one CNY.
	source := *w
	if source.CreditsPerCNY != nil && strings.EqualFold(unit, "credits") {
		source.CreditsPerCNY = nil
		source.Currency = "credits"
	}
	if !strings.EqualFold(source.Currency, unit) {
		return nil
	}
	now := common.GetTimestamp()
	publish := false
	if live && !w.AutoDisable && w.NextAt > 0 && w.NextAt <= now {
		var err error
		publish, err = model.ClaimBalanceWallet(w, now)
		if err != nil {
			common.SysError("inventory wallet claim failed")
		}
	}
	value, err := queryWallet(ctx, &source, ch)
	if publish {
		amount := value
		if err == nil && source.CreditsPerCNY == nil && w.CreditsPerCNY != nil {
			amount, err = walletDisplayAmount(w, value)
		}
		failure := ""
		if err != nil {
			failure = err.Error()
		}
		if _, storeErr := model.RecordWalletResult(w, amount, failure); storeErr != nil {
			common.SysError("inventory wallet publication failed")
			return nil
		}
	}
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}

func pollInventory(db *gorm.DB, t inventoryTarget, r model.InventoryRules, now int64, burst bool) error {
	p := t.platform
	st, trigger, err := model.ClaimInventory(db, p, now, max(r.Seconds, t.source.MinSeconds), burst, t.source.MinSeconds)
	if err != nil || trigger == "" {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var retryAt int64
	raw := readInventory(context.WithValue(ctx, inventoryRetryKey{}, &retryAt), t)
	if retryAt > 0 {
		if err := db.Model(&model.InventoryState{}).Where("platform = ? AND seq = ?", p.ID, st.Seq).Update("retry_at", retryAt).Error; err != nil {
			return err
		}
	}
	s := model.InventorySample{Seq: st.Seq, At: model.GetDBTimestamp(), Trigger: trigger, Raw: raw, Unit: t.source.Unit, Cost: t.cost}
	var reconcile []int
	if p.Origin == yunquOrigin && s.Unit == "CNY" {
		reconcile = t.ids
	}
	if err = service.RecordInventory(db, p, r, s, reconcile...); err != nil {
		return err
	}
	for _, span := range []string{"hour", "day"} {
		if err = service.RebuildInventoryBucket(db, p.ID, service.InventoryBucket(s.At, span), span); err != nil {
			return err
		}
	}
	return nil
}
func inventoryTick(db *gorm.DB, targets []inventoryTarget, slots chan struct{}) error {
	if len(targets) == 0 {
		return nil
	}
	now := model.GetDBTimestamp()
	configs, err := model.InventoryPolicies(db)
	if err != nil {
		return err
	}
	var states []model.InventoryState
	if err = db.Find(&states).Error; err != nil {
		return err
	}
	byID := map[int]model.InventoryState{}
	for _, st := range states {
		byID[st.Platform] = st
	}
	ctx, cancel := context.WithTimeout(context.Background(), 750*time.Millisecond)
	defer cancel()
	for _, t := range targets {
		st := byID[t.platform.ID]
		if st.RetryAt > now || st.Lease > now || now-st.Attempt < int64(t.source.MinSeconds) {
			continue
		}
		rules := model.EffectiveInventoryPolicy(configs, t.platform.ID).Rules
		burst := false
		if st.NextDue > now {
			if now-st.Extra < 60 || st.NextDue-now < int64(t.source.MinSeconds) {
				continue
			}
			burst = service.InventoryBurst(ctx, t.ids, st, rules, now)
			if !burst {
				continue
			}
		}
		select {
		case slots <- struct{}{}:
		default:
			return nil
		}
		if !common.BackgroundJobs.Begin() {
			<-slots
			return nil
		}
		go func() {
			defer common.BackgroundJobs.Done()
			defer func() { <-slots }()
			if err := pollInventory(db, t, rules, now, burst); err != nil {
				common.SysError(fmt.Sprintf("inventory sample failed for platform %d", t.platform.ID))
			}
		}()
	}
	return nil
}
func StartInventory() {
	if !service.InventoryActive() && model.ActiveRuntime.Load() == nil {
		return
	}
	if os.Getenv("NODE_TYPE") != "worker" {
		service.StartInventorySignals()
		return
	}
	sender, err := service.NewInventorySender()
	if model.ActiveRuntime.Load() != nil && (err != nil || sender == nil) {
		common.FatalLog("inventory credentials unavailable")
		return
	}
	if err != nil {
		common.SysError(err.Error())
		return
	}
	db := model.DB
	if sender != nil {
		go func() {
			for common.BackgroundJobs.Begin() {
				if !service.InventoryActive() {
					common.BackgroundJobs.Done()
					time.Sleep(time.Second)
					continue
				}
				now := time.Now().Unix()
				if err := db.Model(&model.InventoryEvent{}).Where("status = ? AND updated_at < ?", "sending", time.Now().Add(-time.Minute)).Update("status", "unknown").Error; err != nil {
					common.SysError("inventory receipt recovery failed")
				}
				if err := sender.Deliver(db, now); err != nil {
					common.SysError("inventory delivery failed")
				}
				common.BackgroundJobs.Done()
				time.Sleep(time.Second)
			}
		}()
	}
	go func() {
		var targets []inventoryTarget
		var applied *model.RuntimeSnapshot
		var reload, cleanup time.Time
		slots := make(chan struct{}, 8)
		for common.BackgroundJobs.Begin() {
			if !service.InventoryActive() {
				common.BackgroundJobs.Done()
				time.Sleep(time.Second)
				continue
			}
			current := model.ActiveRuntime.Load()
			if time.Now().After(reload) || current != applied {
				applied = current
				next, err := inventoryTargets(db, sender != nil)
				if err != nil {
					common.SysError("inventory source discovery failed")
					reload = time.Now().Add(5 * time.Second)
				} else {
					targets = next
					reload = time.Now().Add(time.Minute)
				}
			}
			if err := inventoryTick(db, targets, slots); err != nil {
				common.SysError("inventory polling failed")
			}
			if time.Now().After(cleanup) {
				cleanup = time.Now().Add(time.Hour)
				if common.BackgroundJobs.Begin() {
					go func() {
						defer common.BackgroundJobs.Done()
						if err := service.PruneInventory(db, time.Now().Unix()); err != nil {
							common.SysError("inventory retention failed")
						}
					}()
				}
			}
			common.BackgroundJobs.Done()
			time.Sleep(time.Second)
		}
	}()
}

func inventoryManaged(origin string) bool {
	if !service.InventoryActive() {
		return false
	}
	var p model.InventoryPlatform
	return model.DB.Where("origin = ? AND mode = ?", origin, "live").Limit(1).Find(&p).Error == nil && p.ID != 0
}
