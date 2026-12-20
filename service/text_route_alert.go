package service

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// Report a final outcome once, without sending user input, IDs, credentials
// or upstream error bodies. No retries, probes or waiting on the relay path.
func ReportTextRoute(c *gin.Context, name string, failure *types.NewAPIError) {
	if !c.GetBool("text.route.managed") {
		return
	}
	token, chat := os.Getenv("TEXT_ALERT_BOT_TOKEN"), os.Getenv("TEXT_ALERT_CHAT_ID")
	if token == "" || chat == "" || strings.ContainsAny(token, "/?#") {
		return
	}
	used := c.GetStringSlice("use_channel")
	level, ttl := "warning", 15*time.Minute
	if failure != nil {
		if failure.StatusCode < 500 && failure.StatusCode != 429 && failure.StatusCode != 403 && failure.StatusCode != 401 {
			return
		}
		level, ttl = "critical", time.Minute
	} else if len(used) < 2 {
		return
	}
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	key := "text.alert/" + level + "/" + name + "/" + strings.Join(used, ",")
	message := fmt.Sprintf("[%s] %s · channels %s", level, name, strings.Join(used, " → "))
	cache := common.RDB
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		first, err := cache.SetNX(ctx, key, "1", ttl).Result()
		if err != nil {
			common.SysError("text alert deduplication unavailable")
			return
		}
		if !first {
			return
		}
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		if !sendTextAlert(ctx, client, token, chat, message) {
			common.SysError("text alert delivery failed")
		}
	}()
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
