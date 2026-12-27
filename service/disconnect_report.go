package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/go-redis/redis/v8"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const digestPrefix = alertQueue + ":disconnect:v1"
const digestInterval = 15 * time.Minute

// Count distinct sales across Web generations. A missing heartbeat restores
// individual notifications, even when a deployment rolls back the scheduler.
var disconnectBurst = redis.NewScript(`
if redis.call("EXISTS",KEYS[1])==0 then return 0 end
local now=tonumber(redis.call("TIME")[1])
redis.call("ZREMRANGEBYSCORE",KEYS[2],"-inf",now-900)
redis.call("ZADD",KEYS[2],now,ARGV[1])
redis.call("EXPIRE",KEYS[2],901)
if redis.call("ZCARD",KEYS[2])>=10 then return 2 end
return 1`)

func (a textAlert) disconnectNotice(ctx context.Context, cache *redis.Client) textAlert {
	key := fmt.Sprintf("%s:%d", digestPrefix, a.disconnect)
	n, err := disconnectBurst.Run(ctx, cache, []string{digestPrefix + ":alive", key}, a.sale).Int()
	if err != nil || n == 0 {
		return a
	}
	if n == 2 {
		return textAlert{message: fmt.Sprintf("🟠 渠道 #%d 近 15 分钟至少 10 笔断流成本待核对，请检查客户端超时和上游延迟", a.disconnect)}
	}
	return textAlert{}
}

// SupplierTotals are a cross-check only. Neither a difference nor an equal
// request count identifies the bill for an individual stream.
type SupplierTotals struct {
	Requests int64
	Amount   string
	Unit     string
}

type disconnectSummary struct {
	Count, Zero, Missing int
}

func (p shadowPurchase) unmetered() bool {
	return !p.Failed && p.CostCNY == nil && (p.Usage == nil || p.Usage.Estimated || *p.Usage == (shadowUsage{}))
}

func disconnected(log model.Log) bool {
	var d disconnectInvoice
	if common.UnmarshalJsonStr(log.Other, &d) != nil || d.Stream.End != "client_gone" || d.Admin.Sale.Status != "settled" || len(d.Admin.Attempts) == 0 {
		return false
	}
	p := d.Admin.Attempts[len(d.Admin.Attempts)-1]
	return p.Channel == log.ChannelId && p.unmetered()
}

func disconnectWindow(ctx context.Context, channel int, start, end int64) (disconnectSummary, error) {
	var out disconnectSummary
	var rows []model.Log
	err := model.LOG_DB.WithContext(ctx).Model(&model.Log{}).Select("id", "channel_id", "other", "quota", "upstream_request_id").
		Where("channel_id = ? AND type = ? AND is_stream = ? AND created_at >= ? AND created_at < ?", channel, model.LogTypeConsume, true, start, end).
		FindInBatches(&rows, 200, func(_ *gorm.DB, _ int) error {
			for _, r := range rows {
				if !disconnected(r) {
					continue
				}
				out.Count++
				if r.Quota == 0 {
					out.Zero++
				}
				if r.UpstreamRequestId == "" {
					out.Missing++
				}
			}
			return nil
		}).Error
	return out, err
}

// Only the single private scheduler runs this. A failed delivery leaves the
// closed window eligible for retry. No customer invoice or balance is changed.
func ReportDisconnects(ctx context.Context, now time.Time, totals func(context.Context, int, time.Time) (SupplierTotals, error)) error {
	if !textAlertsEnabled() || os.Getenv("TEXT_BILLING_SHADOW_DIR") == "" {
		return nil
	}
	cache := common.RDB
	end := now.Add(-2 * time.Minute).Truncate(digestInterval)
	cursor, err := cache.Get(ctx, digestPrefix+":through").Int64()
	if err != nil && err != redis.Nil {
		return err
	}
	if err == redis.Nil {
		cursor = end.Add(-digestInterval).Unix()
	}
	if cursor > end.Unix() || cursor%900 != 0 {
		return errors.New("invalid disconnect cursor")
	}
	// No stream was suppressed beyond the heartbeat TTL during a long outage.
	// Catch up in bounded steps before allowing suppression again.
	for range 4 {
		if cursor >= end.Unix() {
			break
		}
		until := cursor + 900
		stamp := time.Unix(cursor, 0).In(time.FixedZone("CST", 8*3600))
		for _, channel := range []int{8, 37} {
			s, err := disconnectWindow(ctx, channel, cursor, until)
			if err != nil {
				return err
			}
			if s.Count == 0 {
				continue
			}
			day := time.Date(stamp.Year(), stamp.Month(), stamp.Day(), 0, 0, 0, 0, stamp.Location())
			bill, lookupErr := totals(ctx, channel, day)
			detail := "上游日汇总暂不可用"
			if lookupErr == nil {
				var local int64
				err = model.LOG_DB.WithContext(ctx).Model(&model.Log{}).Where("channel_id = ? AND type = ? AND created_at >= ? AND created_at < ?", channel, model.LogTypeConsume, day.Unix(), day.AddDate(0, 0, 1).Unix()).Count(&local).Error
				if err != nil {
					return err
				}
				detail = fmt.Sprintf("当日累计 · 网关消费 %d 笔，上游请求 %d 笔，差额 %+d 笔（可能含失败请求）\n上游当日合计 %s %s（含正常请求）", local, bill.Requests, bill.Requests-local, bill.Amount, bill.Unit)
			}
			msg := fmt.Sprintf("🟠 渠道 #%d · %s–%s 断流待核账 %d 笔\n其中零扣费 %d 笔，缺上游编号 %d 笔\n%s\n未分摊成本或补扣，需逐笔账单核对", channel, stamp.Format("01-02 15:04"), stamp.Add(digestInterval).Format("15:04"), s.Count, s.Zero, s.Missing, detail)
			a := textAlert{identity: fmt.Sprintf("%s:summary:%d:%d", digestPrefix, channel, cursor), message: msg}
			if n, err := a.enqueue(ctx, cache, 48*time.Hour); err != nil || n < 0 {
				return errors.New("disconnect digest unavailable")
			}
		}
		cursor = until
		if err := cache.Set(ctx, digestPrefix+":through", cursor, 0).Err(); err != nil {
			return err
		}
	}
	if cursor < end.Unix() {
		return errors.New("disconnect scheduler catching up")
	}
	if err := cache.Set(ctx, digestPrefix+":alive", 1, 12*time.Minute).Err(); err != nil {
		return err
	}
	return reconcileDisconnectBills(ctx, os.Getenv("TEXT_BILLING_SHADOW_DIR"), cache)
}

type disconnectBill struct {
	Channel             int
	Model, Ref, CostCNY string
	Final               bool
	At                  int64
}

// Final, operator-verified receipts are imported separately from day totals.
// Ref must be the supplier's echoed response header, never a client ID.
func (b disconnectBill) match(ctx context.Context) (model.Log, decimal.Decimal, error) {
	if (b.Channel != 8 && b.Channel != 37) || !b.Final || b.Ref == "" || len(b.Ref) > 128 || b.Model == "" || b.At <= 0 || !statementAmount.MatchString(b.CostCNY) {
		return model.Log{}, decimal.Zero, model.ErrStatementReview
	}
	amount, err := decimal.NewFromString(b.CostCNY)
	if err != nil || amount.IsNegative() {
		return model.Log{}, decimal.Zero, model.ErrStatementReview
	}
	var rows []model.Log
	err = model.LOG_DB.WithContext(ctx).Select("id", "channel_id", "is_stream", "request_id", "model_name", "created_at", "quota", "upstream_request_id", "other").
		Where("channel_id = ? AND type = ? AND upstream_request_id = ?", b.Channel, model.LogTypeConsume, b.Ref).Limit(2).Find(&rows).Error
	if err != nil {
		return model.Log{}, decimal.Zero, err
	}
	if len(rows) != 1 {
		return model.Log{}, decimal.Zero, model.ErrStatementReview
	}
	r := rows[0]
	var d disconnectInvoice
	if !r.IsStream || r.RequestId == "" || r.ModelName != b.Model || b.At < r.CreatedAt-3600 || b.At > r.CreatedAt+3600 ||
		!disconnected(r) || common.UnmarshalJsonStr(r.Other, &d) != nil || len(d.Admin.Attempts) != 1 ||
		d.Admin.Attempts[0].UpstreamRequestID != b.Ref || d.Admin.Attempts[0].RequestIDHeader != "X-Request-Id" ||
		d.Admin.Sale.SettledQuota == nil || *d.Admin.Sale.SettledQuota != r.Quota || r.Quota < 0 {
		return model.Log{}, decimal.Zero, model.ErrStatementReview
	}
	return r, amount, nil
}

func reconcileDisconnectBills(ctx context.Context, root string, cache *redis.Client) error {
	dir := filepath.Join(root, "disconnect-bills")
	st, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return model.ErrStatementReview
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".json" {
			continue
		}
		path := filepath.Join(dir, e.Name())
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 4096 {
			return model.ErrStatementReview
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var b disconnectBill
		if common.Unmarshal(raw, &b) != nil || e.Name() != fmt.Sprintf("%x.json", sha256.Sum256([]byte(fmt.Sprintf("%d/%s", b.Channel, b.Ref)))) {
			return model.ErrStatementReview
		}
		row, cost, err := b.match(ctx)
		if errors.Is(err, model.ErrStatementReview) {
			if err := EnqueueUpstream(fmt.Sprintf("🟠 渠道 #%d 断流账单未能唯一匹配，请核查，未补扣", b.Channel)); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		out := filepath.Join(dir, e.Name()+".matched")
		receipt, err := common.Marshal(struct {
			Bill      disconnectBill
			RequestID string
			LogID     int
		}{b, row.RequestId, row.Id})
		if err != nil {
			return err
		}
		prior, err := os.ReadFile(out)
		if err == nil {
			if string(prior) != string(receipt) {
				return model.ErrStatementReview
			}
			if err := os.Remove(path); err != nil {
				return err
			}
			continue
		}
		if !os.IsNotExist(err) {
			return err
		}
		var d disconnectInvoice
		if err := common.UnmarshalJsonStr(row.Other, &d); err != nil {
			return err
		}
		quota := float64(row.Quota)
		if d.Admin.Sale.FractionalQuota > 0 {
			quota = d.Admin.Sale.FractionalQuota
		}
		if common.QuotaPerUnit > 0 && cost.GreaterThan(decimal.NewFromFloat(quota*managedCNYPerUnit*(1-collectionRate)/common.QuotaPerUnit)) {
			a := textAlert{identity: "disconnect-loss:" + e.Name(), message: fmt.Sprintf("🔴 渠道 #%d 断流账单确认成本 ¥%s，超过扣除手续费后的折算收入 · 消费记录 #%d，未补扣", b.Channel, cost.String(), row.Id)}
			if n, err := a.enqueue(ctx, cache, 24*time.Hour); err != nil || n < 0 {
				return errors.New("disconnect loss alert unavailable")
			}
		}
		tmp, err := os.CreateTemp(dir, ".receipt-*")
		if err != nil {
			return err
		}
		_, err = tmp.Write(receipt)
		if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
			os.Remove(tmp.Name())
			return err
		}
		if err := os.Rename(tmp.Name(), out); err != nil {
			return err
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return nil
}
