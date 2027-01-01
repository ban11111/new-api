package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

// The last channel is the terminal outcome. A successful fallback must not
// clear an incident on any earlier channel in the path.
func ReportTextRoute(c *gin.Context, name string, failure *types.NewAPIError) {
	if !c.GetBool("text.route.managed") || !textAlertsEnabled() {
		return
	}
	used := c.GetStringSlice("use_channel")
	if len(used) == 0 {
		used = []string{"未选定"}
	}
	status := 0
	if failure != nil {
		status = failure.StatusCode
		if status < 500 && status != 429 && status != 403 && status != 401 && status != 402 {
			return
		}
	}
	channels := slices.Clone(used)
	cache := common.RDB
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		n, err := recordRoute(ctx, cache, name, channels, status)
		if err != nil || n < 0 {
			common.SysError("route alert queue unavailable or full")
		}
	}()
}

// Redis serializes observations from all generations. Only open incidents
// allocate counters. Silence expires state but never generates a recovery.
var routeIncident = redis.NewScript(`
local key, cooldown = KEYS[2], KEYS[3]
for i=4,#KEYS do
 if redis.call('EXISTS',KEYS[i])==1 then redis.call('HSET',KEYS[i],'streak',0) end
end
local failed = ARGV[1] ~= '0'
if not failed and redis.call('EXISTS',key)==0 then return 0 end
local now = tonumber(redis.call('TIME')[1])
local total = redis.call('HINCRBY',key,'total',1)
local last = tonumber(redis.call('HGET',key,'sent') or '0')
if last>0 then redis.call('EXPIRE',key,86400) end
local message
if failed then
 redis.call('HSET',key,'streak',0)
 redis.call('HINCRBY',key,'errors',1)
 if last==0 then
  redis.call('EXPIRE',key,300)
  -- Two prior failures suffice for a rolling five-minute threshold.
  local older = tonumber(redis.call('HGET',key,'older'))
  local previous = redis.call('HGET',key,'previous') or '0'
  redis.call('HSET',key,'older',previous,'previous',now)
  if not older or older==0 or now-older>=300 then return 0 end
  if redis.call('EXISTS',cooldown)==1 then return 0 end
 elseif now-last<900 then
  return 0
 end
 message=ARGV[2]
else
 if last==0 or redis.call('HINCRBY',key,'streak',1)<3 then return 0 end
 message=ARGV[3]
end
if redis.call('LLEN',KEYS[1])>=200 then return -1 end
local errors=tonumber(redis.call('HGET',key,'errors'))
if total>1 then
 message=message..string.format('\n自首次失败起 %d / %d 次失败（%.1f%%）',errors,total,100*errors/total)
end
redis.call('RPUSH',KEYS[1],message)
redis.call('PERSIST',KEYS[1])
if failed then
 redis.call('HSET',key,'sent',now)
 redis.call('EXPIRE',key,86400)
 -- Recovery closes the incident but must not reset the notification limit.
 redis.call('SET',cooldown,1,'EX',900)
else
 redis.call('DEL',key)
end
return 1`)

func recordRoute(ctx context.Context, cache *redis.Client, name string, used []string, status int) (int, error) {
	last := used[len(used)-1]
	key := fmt.Sprintf("%s:route:%x", alertQueue, sha256.Sum256([]byte(name+"\x00"+last)))
	keys := []string{alertQueue, key, key + ":cooldown"}
	for _, channel := range used[:len(used)-1] {
		keys = append(keys, fmt.Sprintf("%s:route:%x", alertQueue, sha256.Sum256([]byte(name+"\x00"+channel))))
	}
	action := "检查渠道健康和备用路由"
	switch status {
	case 429:
		action = "检查请求限流与可用配额"
	case 401, 403:
		action = "核查渠道授权和访问权限"
	case 402:
		action = "核查渠道余额及付款状态"
	}
	problem := fmt.Sprintf("🔴 请求多次失败 · 最近 HTTP %d\n%s · 渠道 %s\n%s", status, name, strings.Join(used, " → "), action)
	recovery := fmt.Sprintf("🟢 请求已恢复 · 渠道 %s\n%s · 连续 3 次请求成功", last, name)
	return routeIncident.Run(ctx, cache, keys, status, problem, recovery).Int()
}

const alertQueue = "starlace:alerts"

var enqueueAlert = redis.NewScript(`
if redis.call('LLEN', KEYS[1]) >= 200 then return -1 end
local key, message = KEYS[2], ARGV[2]
if not redis.call('SET', key, 1, 'NX', 'EX', ARGV[1]) then return 0 end
redis.call('RPUSH', KEYS[1], message)
redis.call('PERSIST', KEYS[1])
return 1`)

// NotifyUpstream accepts only internally formatted summaries.
func NotifyUpstream(message string) {
	queueTextAlert(message, time.Hour)
}

// EnqueueUpstream waits for Redis before the active generation can retire.
// A duplicate already present in the deduplication window counts as accepted.
func EnqueueUpstream(message string) error {
	if !textAlertsEnabled() {
		if os.Getenv("GENERATION_CONTROL_DIR") != "" {
			return fmt.Errorf("upstream alerts disabled on generation")
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	n, err := (textAlert{message: message}).enqueue(ctx, common.RDB, time.Hour)
	if err != nil {
		return err
	}
	if n < 0 {
		return fmt.Errorf("upstream alert queue full")
	}
	return nil
}

type textAlert struct {
	disconnect int
	sale       string
	unmetered  bool
	message    string
	identity   string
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

func (a textAlert) enqueue(ctx context.Context, cache *redis.Client, ttl time.Duration) (int, error) {
	identity := a.identity
	if identity == "" {
		identity = a.message
	}
	key := fmt.Sprintf("%s:%x", alertQueue, sha256.Sum256([]byte(identity)))
	return enqueueAlert.Run(ctx, cache, []string{alertQueue, key}, int(ttl.Seconds()), a.message).Int()
}

func queueTextAlert(message string, ttl time.Duration) {
	textAlert{message: message}.queue(ttl)
}

func textAlertsEnabled() bool {
	if os.Getenv(common.DeploymentPin) != "" && os.Getenv("TEXT_ALERT_ENABLED") == "false" {
		return false
	}
	return common.RedisEnabled && common.RDB != nil && (model.ActiveRuntime.Load() != nil || os.Getenv("TEXT_ALERT_ENABLED") == "true" || os.Getenv("TEXT_ALERT_BOT_TOKEN") != "")
}
func (a textAlert) queue(ttl time.Duration) {
	if a.message == "" || !textAlertsEnabled() {
		return
	}
	cache := common.RDB

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if a.disconnect != 0 {
			a = a.disconnectNotice(ctx, cache)
			if a.message == "" {
				return
			}
		}
		n, err := a.enqueue(ctx, cache, ttl)
		if err != nil || n < 0 {
			common.SysError("text alert queue unavailable or full")
		}
	}()
}

const AlertClaims = "starlace:alerts:unconfirmed"

// Atomically retain the payload before crossing the Telegram boundary. An
// ambiguous response stays available for review, never blindly replayed.
var claimAlert = redis.NewScript(`
local prior=redis.call("HGET",KEYS[2],ARGV[1])
if prior then return prior end
local msg=redis.call("LINDEX",KEYS[1],0)
if not msg then return nil end
redis.call("HSET",KEYS[2],ARGV[1],msg)
redis.call("LPOP",KEYS[1])
return msg`)

type alertTopic = model.AlertDestination

func readAlertTopic(path string) (alertTopic, error) {
	var topic alertTopic
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return topic, nil
	}
	if err != nil {
		return topic, err
	}
	if common.Unmarshal(raw, &topic) != nil || topic.ChatID >= 0 || topic.ThreadID <= 0 {
		return alertTopic{}, fmt.Errorf("invalid Telegram alert topic")
	}
	return topic, nil
}

func StartTextAlerts() bool {
	if !common.IsMasterNode || !common.RedisEnabled || common.RDB == nil {
		return false
	}
	token, chat := os.Getenv("TEXT_ALERT_BOT_TOKEN"), os.Getenv("TEXT_ALERT_CHAT_ID")
	var topic alertTopic
	if path := os.Getenv("TEXT_ALERT_FILE"); path != "" {
		var pair []string
		raw, err := os.ReadFile(path)
		if err != nil || common.Unmarshal(raw, &pair) != nil || len(pair) != 2 {
			common.SysError("cannot load text alert destination")
			return false
		}
		token, chat = pair[0], pair[1]
		if v := model.ActiveRuntime.Load(); v != nil {
			topic = v.Config.TextTopic
			chat = strconv.FormatInt(topic.ChatID, 10)
		} else {
			topic, err = readAlertTopic(path + ".topic")
		}
		if err != nil {
			common.SysError("cannot load text alert topic")
			return false
		}
	}
	if token == "" || chat == "" || strings.ContainsAny(token, "/?#") {
		return false
	}
	client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	cache := common.RDB
	if cache.Persist(context.Background(), alertQueue).Err() != nil {
		return false
	}
	go func() {
		for common.BackgroundJobs.Begin() {
			id := common.GetUUID()
			ctx := context.Background()
			message, err := claimAlert.Run(ctx, cache, []string{alertQueue, AlertClaims}, id).Text()
			delay := time.Second
			if err == nil {
				delay = 4 * time.Second
				if v := model.ActiveRuntime.Load(); v != nil {
					topic = v.Config.TextTopic
				}
				if sendTextAlert(ctx, client, token, chat, topic, message) {
					err = cache.HDel(ctx, AlertClaims, id).Err()
				} else {
					common.SysError("text alert delivery unconfirmed; review pending claim")
				}
			}
			if err != nil && err != redis.Nil {
				common.SysError("text alert queue unavailable")
				delay = 10 * time.Second
			}
			common.BackgroundJobs.Done()
			time.Sleep(delay)
		}
	}()
	return true
}

func (s *TextShadow) billingAlert(completed bool) textAlert {
	sale := s.bundle.Customer
	last := s.bundle.Attempts[len(s.bundle.Attempts)-1]
	if s.active && last.Failed && sale.Status == "failed" && last.CostCNY == nil {
		switch {
		case last.UpstreamTimeout != 0:
			return textAlert{message: fmt.Sprintf("🟠 上游返回 HTTP %d，仍可能收费，请核对上游账单\n%s · 渠道 #%d", last.UpstreamTimeout, s.bundle.Model, last.Channel)}
		case last.CanceledBeforeHeaders:
			return textAlert{message: fmt.Sprintf("🟠 请求已发出，客户端在响应头返回前断开，请核对上游扣费\n%s · 渠道 #%d", s.bundle.Model, last.Channel)}
		}
	}
	if !s.active || last.Failed && last.SixonerCheck == "" && sale.Status != "settlement_error" {
		return textAlert{}
	}
	// Only for metering review: a final statement is as conclusive as a
	// completed stream. Do not mark the response itself successful.
	completed = completed || last.SixonerBillID > 0
	invoice := last.Usage
	level, detail := "🟠", ""
	stats := ""
	unmetered := false
	switch {
	case sale.Status == "settlement_error":
		level, detail = "🔴", "结算失败，请核对扣费记录"
	case sale.Status != "settled" || sale.SettledQuota == nil:
		detail = "结算结果未确认，请核对扣费记录"
	case sale.UpstreamBilled != nil && invoice.valid() && !invoice.Estimated && s.settledInput != nil && s.settledOutput != nil &&
		(*s.settledInput != invoice.Input || *s.settledOutput != invoice.Output):
		level, detail = "🔴", "结算用量与上游实报不符"
		stats = fmt.Sprintf("\n输入 / 输出 tokens · 上游 %d / %d · 结算 %d / %d\n请核对扣费记录", invoice.Input, invoice.Output, *s.settledInput, *s.settledOutput)
	case s.settledOutput != nil && sale.OutputLimit > 0 && int64(*s.settledOutput) > sale.OutputLimit &&
		(!completed || !sale.OverLimit || sale.Review != "output_limit_actual" || !last.Usage.valid() || last.Usage.Estimated || *s.settledOutput != last.Usage.Output):
		detail = "计费输出超过请求上限，请核对扣费记录"
	case last.SixonerCheck != "" && last.SixonerBillID == 0:
		detail = "断流账单自动核对失败，请核对上游账单"
	case last.CostCNY == nil:
		detail = "采购成本未知，请核对上游用量"
		if invoice != nil && invoice.Estimated {
			detail = "用量为估算值，采购成本未知，请核对上游账单"
		}
		unmetered = last.unmetered()
	case sale.CacheWriteFailed:
		detail = "计量缓存写入失败，请检查 Redis"
	case sale.Review == "output_limit_actual":
		if !completed || !sale.OverLimit || s.settledOutput == nil || sale.OutputLimit <= 0 || int64(*s.settledOutput) <= sale.OutputLimit {
			detail = "已结算，计量待核查"
		}
	case sale.OverLimit || sale.Review != "":
		// A supplier overage alone does not establish that customer billing
		// was capped. Check the completion count recorded at settlement.
		if sale.OverLimit && sale.Review == "output_limit" && sale.OutputLimit > 0 &&
			completed && s.settledOutput != nil && last.Usage.valid() && !last.Usage.Estimated &&
			int64(last.Usage.Output) > sale.OutputLimit {
			level, detail = "🟡", "上游报告输出超限，已结算，计费输出未超限"
		} else {
			detail = "已结算，计量待核查"
		}
	}
	// A new cost tier must not be hidden by an earlier metering alert.
	identity := ""
	if sale.Status == "settled" && sale.SettledQuota != nil && s.snap != nil && s.snap.QuotaPerUnit > 0 {
		cost := 0.0
		for _, a := range s.bundle.Attempts {
			if a.CostCNY != nil {
				cost += *a.CostCNY
			} else if a.Failed && detail == "" {
				detail = "重试前的采购成本未知，请核对上游账单"
			}
		}
		quota := float64(*sale.SettledQuota)
		label := "实收折算"
		if sale.FractionalQuota > 0 {
			quota = sale.FractionalQuota
			label = "累计应收折算"
		}
		income := quota * managedCNYPerUnit / s.snap.QuotaPerUnit
		if cost > 0.60*income {
			stats += fmt.Sprintf("\n%s ¥%.6f · 已知成本 ¥%.6f", label, income, cost)
			if income > 0 {
				stats += fmt.Sprintf("\n成本占比 %.1f%% · 警戒线 60%%", 100*cost/income)
			}
			stats += "\n请核查采购价与销售倍率"
			costLevel, costDetail := "🟠", "采购成本占比过高"
			if loss := cost - income*(1-collectionRate); loss > 0 {
				costLevel, costDetail = "🔴", "扣除收款费用后预计亏损"
				stats += fmt.Sprintf("\n按已知采购成本预计亏损 ¥%.6f", loss)
			}
			if detail != "" {
				identity = detail + ":" + costDetail
			}
			if level == "🔴" {
				stats += "\n" + costDetail
			} else {
				if detail != "" {
					stats += "\n" + detail
				}
				level, detail = costLevel, costDetail
			}
		}
	}
	if detail == "" {
		return textAlert{}
	}
	if identity == "" {
		identity = detail
	}
	group := fmt.Sprintf("%s · 渠道 #%d", s.bundle.Model, last.Channel)
	return textAlert{unmetered: unmetered && stats == "", identity: "billing:" + group + ":" + identity, message: level + " " + strings.TrimSpace(detail) + "\n" + group + stats}
}

func sendTextAlert(ctx context.Context, client *http.Client, token, chat string, topic alertTopic, message string) bool {
	body := url.Values{"chat_id": {chat}, "text": {message}}
	if topic.ThreadID != 0 {
		body.Set("chat_id", strconv.FormatInt(topic.ChatID, 10))
		body.Set("message_thread_id", strconv.FormatInt(topic.ThreadID, 10))
	}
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
		OK     bool `json:"ok"`
		Result struct {
			Chat struct {
				ID int64 `json:"id"`
			} `json:"chat"`
			ThreadID int64 `json:"message_thread_id"`
		} `json:"result"`
	}
	return resp.StatusCode == http.StatusOK && common.DecodeJson(resp.Body, &result) == nil && result.OK &&
		(topic.ThreadID == 0 || (result.Result.Chat.ID == topic.ChatID && result.Result.ThreadID == topic.ThreadID))
}
