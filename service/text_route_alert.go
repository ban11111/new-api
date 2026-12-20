package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

// Report a final outcome once, without sending user input, IDs, credentials
// or upstream error bodies. No retries, probes or waiting on the relay path.
func ReportTextRoute(c *gin.Context, name string, failure *types.NewAPIError) {
	if !c.GetBool("text.route.managed") {
		return
	}
	used := c.GetStringSlice("use_channel")
	level, ttl := "warning", 15*time.Minute
	if failure != nil {
		if failure.StatusCode < 500 && failure.StatusCode != 429 && failure.StatusCode != 403 && failure.StatusCode != 401 && failure.StatusCode != 402 {
			return
		}
		level, ttl = "critical", time.Minute
	} else if len(used) < 2 {
		return
	}
	queueTextAlert(fmt.Sprintf("[%s] %s · 渠道 %s", level, name, strings.Join(used, " → ")), ttl)
}

const alertQueue = "starlace:alerts"

var enqueueAlert = redis.NewScript(`
if redis.call('LLEN', KEYS[1]) >= 200 then return -1 end
local key, message = KEYS[2], ARGV[2]
if KEYS[3] then
  -- Keep only the two preceding observation times, including suppressed notices.
  local now = tonumber(redis.call('TIME')[1])
  local older = redis.call('LINDEX', KEYS[3], 1)
  redis.call('LPUSH', KEYS[3], now)
  redis.call('LTRIM', KEYS[3], 0, 1)
  redis.call('EXPIRE', KEYS[3], ARGV[1])
  if redis.call('EXISTS', KEYS[4]) == 1 then return 0 end
  if ARGV[3] == 'large' or (older and now - tonumber(older) < tonumber(ARGV[1])) then
    key, message = KEYS[4], ARGV[4]
  end
end
if not redis.call('SET', key, 1, 'NX', 'EX', ARGV[1]) then return 0 end
redis.call('RPUSH', KEYS[1], message)
redis.call('EXPIRE', KEYS[1], 3600)
return 1`)

// NotifyUpstream accepts only internally formatted summaries.
func NotifyUpstream(message string) {
	queueTextAlert(message, time.Hour)
}

type textAlert struct {
	message    string
	inputGroup string
	escalation string
	large      bool
}

func (c nativeInputComparison) excessTokens() int64 {
	if c.Estimate <= 0 || c.Reported <= c.Estimate {
		return 0
	}
	delta := int64(c.Reported - c.Estimate)
	if delta <= 32 || delta <= int64(c.Estimate)/10 {
		return 0
	}
	return delta
}

func (c nativeInputComparison) alert(model string, channel int) textAlert {
	delta := c.excessTokens()
	if delta == 0 {
		return textAlert{}
	}
	large := delta >= 1024 || delta >= 128 && int64(delta)*10 >= 3*int64(c.Estimate)
	reason := "15 分钟内至少 3 次输入偏高"
	if large {
		reason = "输入大幅高于估算"
	}
	group := fmt.Sprintf("%s · 渠道 #%d", model, channel)
	stats := fmt.Sprintf("本地估算 %d，上游报告 %d（+%.1f%%）", c.Estimate, c.Reported, c.DeviationPercent)
	return textAlert{
		message:    "[提示] " + group + " · 输入高于估算 · " + stats,
		inputGroup: group,
		escalation: "[风险] " + group + " · " + reason + " · " + stats,
		large:      large,
	}
}

func (a textAlert) enqueue(ctx context.Context, cache *redis.Client, ttl time.Duration) (int, error) {
	identity := a.message
	if a.inputGroup != "" {
		identity = "native-input:" + a.inputGroup
	}
	key := fmt.Sprintf("%s:%x", alertQueue, sha256.Sum256([]byte(identity)))
	keys := []string{alertQueue, key}
	args := []any{int(ttl.Seconds()), a.message}
	if a.inputGroup != "" {
		keys = append(keys, key+":times", key+":risk")
		kind := "notice"
		if a.large {
			kind = "large"
		}
		args = append(args, kind, a.escalation)
	}
	return enqueueAlert.Run(ctx, cache, keys, args...).Int()
}

func queueTextAlert(message string, ttl time.Duration) {
	textAlert{message: message}.queue(ttl)
}

func (a textAlert) queue(ttl time.Duration) {
	if a.message == "" || !common.RedisEnabled || common.RDB == nil || (os.Getenv("TEXT_ALERT_ENABLED") != "true" && os.Getenv("TEXT_ALERT_BOT_TOKEN") == "") {
		return
	}
	cache := common.RDB

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		n, err := a.enqueue(ctx, cache, ttl)
		if err != nil || n < 0 {
			common.SysError("text alert queue unavailable or full")
		}
	}()
}

func StartTextAlerts() {
	if !common.IsMasterNode || !common.RedisEnabled || common.RDB == nil {
		return
	}
	token, chat := os.Getenv("TEXT_ALERT_BOT_TOKEN"), os.Getenv("TEXT_ALERT_CHAT_ID")
	if path := os.Getenv("TEXT_ALERT_FILE"); path != "" {
		var pair []string
		raw, err := os.ReadFile(path)
		if err != nil || common.Unmarshal(raw, &pair) != nil || len(pair) != 2 {
			common.SysError("cannot load text alert destination")
			return
		}
		token, chat = pair[0], pair[1]
	}
	if token == "" || chat == "" || strings.ContainsAny(token, "/?#") {
		return
	}
	client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	cache := common.RDB
	go func() {
		ctx := context.Background()
		for {
			result, err := cache.BLPop(ctx, 10*time.Second, alertQueue).Result()
			if err == redis.Nil {
				continue
			}
			if err != nil {
				time.Sleep(10 * time.Second)
				continue
			}
			for range 3 {
				if sendTextAlert(ctx, client, token, chat, result[1]) {
					break
				}
				common.SysError("text alert delivery failed")
				time.Sleep(15 * time.Second)
			}
			time.Sleep(4 * time.Second)
		}
	}()
}

func (s *TextShadow) billingAlert(completed bool) string {
	sale := s.bundle.Customer
	last := s.bundle.Attempts[len(s.bundle.Attempts)-1]
	if !s.active || last.Failed && sale.Status != "settlement_error" {
		return ""
	}
	level, detail := "风险", ""
	switch {
	case sale.Status == "settlement_error":
		detail = "结算失败，请核对扣费记录"
	case sale.Status != "settled" || sale.SettledQuota == nil:
		detail = "结算结果未确认，请核对扣费记录"
	case s.settledOutput != nil && sale.OutputLimit > 0 && int64(*s.settledOutput) > sale.OutputLimit:
		detail = "计费输出超过请求上限，请核对扣费记录"
	case last.CostCNY == nil:
		detail = "采购成本未知，请核对上游用量"
	case sale.CacheWriteFailed:
		detail = "计量缓存写入失败"
	case sale.OverLimit || sale.Review != "":
		// A supplier overage alone does not establish that customer billing
		// was capped. Check the completion count recorded at settlement.
		if sale.OverLimit && sale.Review == "output_limit" && sale.OutputLimit > 0 &&
			completed && s.settledOutput != nil && last.Usage.valid() && !last.Usage.Estimated &&
			int64(last.Usage.Output) > sale.OutputLimit {
			level, detail = "提示", "上游报告输出超限，已结算，计费输出未超限"
		} else {
			detail = "已结算，计量待核查"
		}
	}
	if (detail == "" || level == "提示") && s.snap != nil && s.snap.QuotaPerUnit > 0 {
		cost := 0.0
		for _, a := range s.bundle.Attempts {
			if a.CostCNY != nil {
				cost += *a.CostCNY
			}
		}
		if cost > 0.60*float64(*sale.SettledQuota)*7.30/s.snap.QuotaPerUnit {
			if detail != "" {
				detail += " · "
			}
			level, detail = "风险", detail+"含费采购成本超过实收的 60%"
		}
	}
	if detail == "" {
		return ""
	}
	return fmt.Sprintf("[%s] %s · 渠道 #%d · %s", level, s.bundle.Model, last.Channel, detail)
}

func sendTextAlert(ctx context.Context, client *http.Client, token, chat, message string) bool {
	body := url.Values{"chat_id": {chat}, "text": {message}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.telegram.org/bot"+token+"/sendMessage", strings.NewReader(body.Encode()))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var result struct {
		OK bool `json:"ok"`
	}
	return resp.StatusCode == http.StatusOK && common.DecodeJson(resp.Body, &result) == nil && result.OK
}
