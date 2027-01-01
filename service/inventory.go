package service

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type inventoryTimer struct {
	Level     string
	Rank      float64
	Pending   int64
	Sent      int64
	Triggered bool `json:"-"`
}
type inventoryClocks struct {
	Balance, Speed inventoryTimer
	PendingRise    int64 `json:",omitempty"`
}

func (c *inventoryTimer) due(level string, rank float64, repeat int, at int64) bool {
	if level == "" {
		*c = inventoryTimer{}
		return false
	}
	if c.Level != level {
		escalate := c.Level == "" || rank > c.Rank
		*c = inventoryTimer{Level: level, Rank: rank}
		if !escalate {
			c.Sent = at
			return false
		}
	}
	c.Triggered = c.Pending == 0 && (c.Sent == 0 || repeat > 0 && at-c.Sent >= int64(repeat)*60)
	return c.Triggered
}
func (c inventoryClocks) save(st *model.InventoryState) error {
	body, err := common.Marshal(c)
	st.Clocks = string(body)
	return err
}
func inventoryAlerts(st *model.InventoryState, r model.InventoryRules, clocks *inventoryClocks, at int64) []string {
	var reasons []string
	level := ""
	threshold := 101.0
	repeat := 60
	for _, t := range r.Tiers {
		if t.Percent >= threshold {
			continue
		}
		if st.Balance != nil && decimal.NewFromFloat(*st.Balance).Mul(decimal.NewFromInt(100)).LessThanOrEqual(decimal.NewFromFloat(r.Cap).Mul(decimal.NewFromFloat(t.Percent))) {
			threshold = t.Percent
			repeat = t.Repeat
			level = strconv.FormatFloat(threshold, 'f', -1, 64) + "%"
		}
	}
	if *st.Raw <= 0 {
		level = "0%"
		threshold = 0
		repeat = 60
		for _, tier := range r.Tiers {
			if tier.Percent == 0 {
				repeat = tier.Repeat
			}
		}
	}
	st.Level = level
	if clocks.Balance.due(level, 101-threshold, repeat, at) {
		label := "余额 ≤ " + level
		if threshold == 0 {
			label = "库存耗尽"
		}
		reasons = append(reasons, label)
	}
	st.Speed = 0
	if r.Burn && st.Balance != nil && *st.Balance > 0 {
		for i, line := range [][2]float64{{r.Hours, r.LongDays}, {r.UrgentHours, r.UrgentDays}} {
			if st.Hour != nil && *st.Balance <= *st.Hour*line[0] || st.Daily != nil && *st.Balance <= *st.Daily*line[1] {
				st.Speed = i + 1
			}
		}
	}
	speed := [3]string{"", "消耗偏快", "消耗紧急"}[st.Speed]
	repeat = r.WarnRepeat
	if st.Speed == 2 {
		repeat = r.UrgentRepeat
	}
	if clocks.Speed.due(speed, float64(st.Speed), repeat, at) {
		reasons = append(reasons, speed)
	}
	return reasons
}
func inventoryMoney(v *float64) string {
	if v == nil {
		return "—"
	}
	return fmt.Sprintf("¥%.2f", *v)
}
func inventoryMessage(name string, st model.InventoryState, r model.InventoryRules, reasons []string) string {
	icon := "🟡"
	for _, tier := range r.Tiers {
		if st.Level != "" && tier.Percent > 0 && st.Balance != nil && *st.Balance <= r.Cap*tier.Percent/100 && st.Level != strconv.FormatFloat(tier.Percent, 'f', -1, 64)+"%" {
			icon = "🟠"
		}
	}
	if st.Speed == 2 {
		icon = "🟠"
	}
	if *st.Raw <= 0 {
		icon = "🔴"
	}
	balance := fmt.Sprintf("%g %s（采购成本未配置）", *st.Raw, st.Unit)
	eta := "无法估算"
	if st.Balance != nil {
		balance = fmt.Sprintf("¥%.2f / ¥%.2f（%.2f%%）", *st.Balance, r.Cap, *st.Balance/r.Cap*100)
		switch {
		case *st.Balance <= 0:
			eta = "已耗尽"
		case st.Hour != nil && *st.Hour > 0:
			eta = fmt.Sprintf("%.2f 小时（近一小时）", *st.Balance / *st.Hour)
		case st.Daily != nil && *st.Daily > 0:
			eta = fmt.Sprintf("%.2f 天（日耗估算）", *st.Balance / *st.Daily)
		}
	}
	return fmt.Sprintf("%s %s · %s\n剩余 %s\n近 1 小时 %s · 预估日耗 %s\n预计可用 %s", icon, name, strings.Join(reasons, " · "), balance, inventoryMoney(st.Hour), inventoryMoney(st.Daily), eta)
}
func inventoryProduct(a, b float64) *float64 {
	d := decimal.NewFromFloat(a).Mul(decimal.NewFromFloat(b)).Round(12)
	if d.Abs().GreaterThanOrEqual(decimal.NewFromInt(1e18)) {
		return nil
	}
	f, _ := d.Float64()
	return &f
}
func updateInventoryRates(tx *gorm.DB, st *model.InventoryState, at int64) error {
	st.Hour = nil
	st.Daily = nil
	if st.Balance == nil {
		return nil
	}
	var stats struct {
		First           int64
		Hour, Day, Week float64
		Recent, Gap     int
	}
	err := tx.Model(&model.InventorySample{}).Where("platform = ? AND epoch = ? AND at >= ? AND cost IS NOT NULL AND raw IS NOT NULL", st.Platform, st.Epoch, at-604800).
		Select(`MIN(at) AS first, SUM(CASE WHEN at > ? THEN spent ELSE 0 END) AS hour,
 SUM(CASE WHEN at > ? THEN spent ELSE 0 END) AS day, SUM(spent) AS week,
 SUM(CASE WHEN at > ? AND gap THEN 1 ELSE 0 END) AS gap,
 COUNT(spent) AS recent`, at-3600, at-86400, at-3600).Scan(&stats).Error
	if err != nil {
		return err
	}
	if stats.Recent > 0 {
		if at-stats.First >= 3600 && stats.Gap == 0 {
			st.Hour = &stats.Hour
		}
		st.Daily = model.InventoryAmount(max(stats.Day, stats.Week/max(1, float64(at-stats.First)/86400)))
	}
	return nil
}

func RecordInventory(db *gorm.DB, p model.InventoryPlatform, r model.InventoryRules, s model.InventorySample, reconcileChannels ...int) error {
	return db.Transaction(func(tx *gorm.DB) error {
		st, err := model.LockInventory(tx, p.ID, s.Seq)
		if err != nil {
			return err
		}
		if st.Lease < s.At {
			return model.ErrStaleInventory
		}
		var current model.InventoryPlatform
		if err = tx.First(&current, p.ID).Error; err != nil {
			return err
		}
		if current.Epoch != p.Epoch || current.Mode != p.Mode || current.Source != p.Source {
			return model.ErrStaleInventory
		}
		st.Lease = 0
		s.Platform = p.ID
		s.Epoch = p.Epoch
		var clocks inventoryClocks
		if st.Clocks != "" {
			if err = common.UnmarshalJsonStr(st.Clocks, &clocks); err != nil {
				return err
			}
		}
		status := "shadow"
		if p.Mode == "live" {
			status = "pending"
		}
		event := model.InventoryEvent{Platform: p.ID, Seq: s.Seq, At: s.At, Due: s.At, Status: status}
		if s.Raw == nil || math.IsNaN(*s.Raw) || math.Abs(*s.Raw) >= 1e18 {
			s.Raw = nil
			s.Cost = nil
			st.Miss++
			if st.Miss == 3 {
				event.Kind = "failure"
				event.Message = "🟠 " + p.Name + " · 连续 3 次余额查询失败"
				if err = tx.Create(&event).Error; err != nil {
					return err
				}
			}
			if err = tx.Create(&s).Error; err != nil {
				return err
			}
			return tx.Save(&st).Error
		}
		s.Raw = model.InventoryAmount(*s.Raw)
		if s.Cost != nil && (*s.Cost <= 0 || *s.Cost >= 1e18 || math.IsNaN(*s.Cost)) {
			s.Cost = nil
		}
		if s.Cost != nil {
			s.Cost = model.InventoryAmount(*s.Cost)
			if *s.Cost == 0 {
				s.Cost = nil
			}
		}
		if s.Cost != nil {
			s.Balance = inventoryProduct(*s.Raw, *s.Cost)
			if s.Balance == nil {
				s.Cost = nil
			}
		}
		var net float64
		if st.Raw != nil && st.Epoch == s.Epoch && st.Unit == s.Unit {
			net, _ = decimal.NewFromFloat(*s.Raw).Sub(decimal.NewFromFloat(*st.Raw)).Float64()
			s.Gap = s.At-st.Success > 1800 || st.Miss > 0 || st.Cost == nil
			if s.Cost != nil {
				s.Spent = inventoryProduct(max(0, -net), *s.Cost)
				s.Added = inventoryProduct(max(0, net), *s.Cost)
			}
		} else {
			clocks = inventoryClocks{}
		}
		if err = tx.Create(&s).Error; err != nil {
			return err
		}
		// A read during a reservation can show a temporary debit. Give
		// settlement logs one more successful poll to arrive, even across misses.
		if clocks.PendingRise != 0 {
			if err = resolveInventoryRise(tx, p, clocks.PendingRise, event, reconcileChannels); err != nil {
				return err
			}
			clocks.PendingRise = 0
		}
		if net > 0 {
			if len(reconcileChannels) > 0 && s.Added != nil && s.Cost != nil && *s.Cost == 1 {
				clocks.PendingRise = s.ID
			} else if err = recordInventoryRefill(tx, p, s, net, event); err != nil {
				return err
			}
		}
		st.Raw = s.Raw
		st.Unit = s.Unit
		st.Success = s.At
		st.Cost = s.Cost
		st.Balance = s.Balance
		st.Miss = 0
		st.Epoch = s.Epoch
		if err = updateInventoryRates(tx, &st, s.At); err != nil {
			return err
		}
		if reasons := inventoryAlerts(&st, r, &clocks, s.At); len(reasons) > 0 {
			event.Kind = "risk"
			event.Message = inventoryMessage(p.Name, st, r, reasons)
			if err = tx.Create(&event).Error; err != nil {
				return err
			}
			for _, clock := range []*inventoryTimer{&clocks.Balance, &clocks.Speed} {
				if !clock.Triggered {
					continue
				}
				if status == "shadow" {
					clock.Sent = s.At
				} else {
					clock.Pending = event.ID
				}
			}
		}
		if err = clocks.save(&st); err != nil {
			return err
		}
		if err = tx.Save(&st).Error; err != nil {
			return err
		}
		return nil
	})
}

// InventoryBucket uses the end of each observed delta, with local days at UTC+8.
func InventoryBucket(at int64, span string) int64 {
	if span == "day" {
		return (at+28800)/86400*86400 - 28800
	}
	return at / 3600 * 3600
}
func RebuildInventoryBucket(db *gorm.DB, id int, start int64, span string) error {
	width := int64(3600)
	if span == "day" {
		width = 86400
	}
	var samples []model.InventorySample
	if err := db.Where("platform = ? AND at >= ? AND at < ?", id, start, start+width).Order("at, seq").Find(&samples).Error; err != nil {
		return err
	}
	if len(samples) == 0 {
		return nil
	}
	row := model.InventoryRollup{Platform: id, Start: start, Span: span}
	for _, s := range samples {
		if s.Balance == nil {
			row.Partial = true
			continue
		}
		if s.Gap {
			row.Partial = true
		}
		if row.Low == nil || *s.Balance < *row.Low {
			row.Low = s.Balance
		}
		if row.High == nil || *s.Balance > *row.High {
			row.High = s.Balance
		}
		row.Close = s.Balance
		row.Count++
		if s.Spent != nil {
			row.Spent += *s.Spent
		}
		if s.Added != nil {
			row.Added += *s.Added
		}
	}
	return db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "platform"}, {Name: "span"}, {Name: "start"}}, UpdateAll: true}).Create(&row).Error
}

// Prune full Beijing days only. Repair each affected bucket from raw samples
// before removing its source data. Keep unresolved deliveries for review.
func PruneInventory(db *gorm.DB, now int64) error {
	cutoff := InventoryBucket(now-30*86400, "day")
	for range 100 {
		var first model.InventorySample
		if err := db.Where("at < ?", cutoff).Order("at").Limit(1).Find(&first).Error; err != nil {
			return err
		}
		if first.ID == 0 {
			break
		}
		start := InventoryBucket(first.At, "day")
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := RebuildInventoryBucket(tx, first.Platform, start, "day"); err != nil {
				return err
			}
			var total int64
			if err := tx.Model(&model.InventorySample{}).Where("platform = ? AND at >= ? AND at < ? AND balance IS NOT NULL", first.Platform, start, start+86400).Count(&total).Error; err != nil {
				return err
			}
			var row model.InventoryRollup
			if err := tx.Where("platform = ? AND span = ? AND start = ?", first.Platform, "day", start).Take(&row).Error; err != nil {
				return err
			}
			if int64(row.Count) != total {
				return fmt.Errorf("inventory rollup count mismatch")
			}
			for hour := range 24 {
				if err := RebuildInventoryBucket(tx, first.Platform, start+int64(hour*3600), "hour"); err != nil {
					return err
				}
			}
			return tx.Where("platform = ? AND at >= ? AND at < ?", first.Platform, start, start+86400).Delete(&model.InventorySample{}).Error
		}); err != nil {
			return err
		}
	}
	year := now - 365*86400
	if err := db.Where("span = ? AND start < ?", "hour", year).Delete(&model.InventoryRollup{}).Error; err != nil {
		return err
	}
	if err := db.Where("started < ? AND event_id IN (?)", year, db.Model(&model.InventoryEvent{}).Select("id").Where("status IN ?", []string{"sent", "shadow", "cancelled"})).Delete(&model.InventoryDelivery{}).Error; err != nil {
		return err
	}
	return db.Where("at < ? AND status IN ?", year, []string{"sent", "shadow", "cancelled"}).Delete(&model.InventoryEvent{}).Error
}

func recordInventoryRefill(tx *gorm.DB, p model.InventoryPlatform, s model.InventorySample, net float64, event model.InventoryEvent) error {
	refill := model.InventoryRefill{Platform: p.ID, At: s.At, Sample: s.ID, Net: net, Unit: s.Unit, Amount: s.Added, Balance: s.Balance}
	if err := tx.Create(&refill).Error; err != nil {
		return err
	}
	event.Kind = "refill"
	event.Seq, event.At = s.Seq, s.At
	event.Message = fmt.Sprintf("🟢 %s · 估算充值 %s（+%g %s）\n剩余 %s（%g %s）", p.Name, inventoryMoney(s.Added), net, s.Unit, inventoryMoney(s.Balance), *s.Raw, s.Unit)
	return tx.Create(&event).Error
}

func resolveInventoryRise(tx *gorm.DB, p model.InventoryPlatform, id int64, event model.InventoryEvent, channels []int) error {
	var samples []model.InventorySample
	if err := tx.Where("platform = ? AND id <= ? AND raw IS NOT NULL", p.ID, id).Order("id DESC").Limit(3).Find(&samples).Error; err != nil {
		return err
	}
	if len(samples) == 0 || samples[0].ID != id {
		return nil
	} // Outside raw retention.
	rise := samples[0]
	net := *rise.Added // Only 1:1 CNY samples enter the pending state.
	if len(samples) < 3 || !inventoryRefundMatches(model.LOG_DB, channels, samples[2], samples[1], rise) {
		return recordInventoryRefill(tx, p, rise, net, event)
	}
	// Preserve the observed balances. Remove the transient debit and credit
	// from spend rates and both historical buckets, including midnight crossings.
	dip := samples[1]
	if err := tx.Model(&dip).Update("spent", model.InventoryAmount(*samples[2].Raw-*rise.Raw)).Error; err != nil {
		return err
	}
	if err := tx.Model(&rise).Update("added", 0).Error; err != nil {
		return err
	}
	for _, span := range []string{"hour", "day"} {
		start := InventoryBucket(dip.At, span)
		if err := RebuildInventoryBucket(tx, p.ID, start, span); err != nil {
			return err
		}
		if end := InventoryBucket(rise.At, span); end != start {
			if err := RebuildInventoryBucket(tx, p.ID, end, span); err != nil {
				return err
			}
		}
	}
	return nil
}

func inventoryRefundMatches(logs *gorm.DB, channels []int, base, dip, rise model.InventorySample) bool {
	if logs == nil || len(channels) == 0 || rise.At-base.At > 1800 || base.At >= dip.At || dip.At >= rise.At ||
		base.Epoch != rise.Epoch || dip.Epoch != rise.Epoch || base.Unit != rise.Unit || dip.Unit != rise.Unit ||
		base.Cost == nil || *base.Cost != 1 || dip.Cost == nil || *dip.Cost != 1 || dip.Spent == nil ||
		*base.Raw <= *rise.Raw || *dip.Spent <= *rise.Added {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var rows []model.Log
	const limit = 500
	if err := logs.WithContext(ctx).Select("channel_id", "other").Where("type = ? AND channel_id IN ? AND created_at > ? AND created_at <= ?", model.LogTypeConsume, channels, base.At, rise.At).Limit(limit + 1).Find(&rows).Error; err != nil || len(rows) == 0 || len(rows) > limit {
		return false
	}
	var cost float64
	for _, row := range rows {
		var data struct {
			Admin struct {
				Attempts []shadowPurchase `json:"purchase_attempts"`
			} `json:"admin_info"`
		}
		if common.UnmarshalJsonStr(row.Other, &data) != nil || len(data.Admin.Attempts) != 1 {
			return false
		}
		a := data.Admin.Attempts[0]
		if a.Channel != row.ChannelId || a.Failed || !a.Usage.valid() || a.Usage.Estimated || a.CostCNY == nil || *a.CostCNY <= 0 {
			return false
		}
		cost += *a.CostCNY
	}
	// Yunqu rounds to 1/500000 CNY. Never classify a rise within
	// the rounding uncertainty itself as a refund.
	tolerance := float64(len(rows)) * 0.000001
	return *rise.Added > tolerance && math.Abs(*base.Raw-*rise.Raw-cost) <= tolerance
}
