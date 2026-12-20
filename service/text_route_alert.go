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
if not redis.call('SET', KEYS[2], 1, 'NX', 'EX', ARGV[1]) then return 0 end
redis.call('RPUSH', KEYS[1], ARGV[2])
redis.call('EXPIRE', KEYS[1], 3600)
return 1`)

// NotifyUpstream accepts only internally formatted summaries.
func NotifyUpstream(message string) {
	queueTextAlert(message, time.Hour)
}

func queueTextAlert(message string, ttl time.Duration) {
	if !common.RedisEnabled || common.RDB == nil || (os.Getenv("TEXT_ALERT_ENABLED") != "true" && os.Getenv("TEXT_ALERT_BOT_TOKEN") == "") {
		return
	}
	cache := common.RDB
	key := fmt.Sprintf("%s:%x", alertQueue, sha256.Sum256([]byte(message)))
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		n, err := enqueueAlert.Run(ctx, cache, []string{alertQueue, key}, int(ttl.Seconds()), message).Int()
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

func (s *TextShadow) billingRisk(estimate int) string {
	sale := s.bundle.Customer
	last := s.bundle.Attempts[len(s.bundle.Attempts)-1]
	if !s.active || last.Failed {
		return ""
	}
	var risk string
	switch {
	case sale.Status != "settled" || sale.Review != "" || sale.OverLimit || sale.SettledQuota == nil || last.CostCNY == nil || sale.CacheWriteFailed:
		risk = "计量或结算待核查"
	case s.snap != nil && s.snap.QuotaPerUnit > 0:
		cost := 0.0
		for _, a := range s.bundle.Attempts {
			if a.CostCNY != nil {
				cost += *a.CostCNY
			}
		}
		if cost > 0.60*float64(*sale.SettledQuota)*7.30/s.snap.QuotaPerUnit {
			risk = "含费采购成本超过实收的 60%"
		}
	}
	if risk == "" && s.native != "" && estimate > 0 && sale.Input-estimate > 32 && float64(sale.Input) > 1.1*float64(estimate) {
		risk = "原生输入用量偏高，请复核"
	}
	return risk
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
