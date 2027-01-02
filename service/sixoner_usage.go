package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// The console labels response_request_id as REQ and client_request_id as CLI.
// Never match CLI, the generic request_id, or an aggregate usage balance.
type sixonerUsage struct {
	ID          int64             `json:"id"`
	KeyID       int64             `json:"api_key_id"`
	ResponseID  string            `json:"response_request_id"`
	Model       string            `json:"model"`
	Input       *int              `json:"input_tokens"`
	Output      *int              `json:"output_tokens"`
	Read        *int              `json:"cache_read_tokens"`
	Write       *int              `json:"cache_creation_tokens"`
	Actual      common.RawMessage `json:"actual_cost"`
	BillingMode string            `json:"billing_mode"`
	BillingType *int              `json:"billing_type"`
	Inflight    bool              `json:"inflight"`
	Created     time.Time         `json:"created_at"`
}

type sixonerReader struct {
	client *http.Client
	keyID  int64
	token  string
}

var errSixonerUnavailable = errors.New("Sixoner usage unavailable")

func (s sixonerReader) lookup(log model.Log) (statementCharge, error) {
	ref := log.UpstreamRequestId
	id, err := uuid.Parse(ref)
	if err != nil || id == uuid.Nil || id.String() != ref || log.ChannelId != 48 || log.ModelName != "gemini-4-neon" || log.CreatedAt <= 0 || s.keyID <= 0 {
		return statementCharge{}, model.ErrStatementReview
	}
	at := time.Unix(log.CreatedAt, 0).UTC()
	r, err := s.fetch(context.Background(), ref, at, at.Add(time.Hour))
	if err != nil {
		return statementCharge{}, err
	}
	// Cached and mixed billing need separate confirmation of inclusive token semantics.
	if r.ID <= 0 || r.KeyID != s.keyID || r.ResponseID != ref || r.Model != log.ModelName || r.Inflight ||
		r.BillingMode != "token" || r.BillingType == nil || *r.BillingType != 0 ||
		r.Input == nil || r.Output == nil || *r.Input <= 0 || *r.Output <= 0 || *r.Input > common.MaxQuota-*r.Output ||
		r.Read == nil || *r.Read != 0 || r.Write == nil || *r.Write != 0 || r.Created.Before(at.Add(-time.Hour)) || r.Created.After(at.Add(time.Minute)) ||
		!statementAmount.Match(r.Actual) {
		return statementCharge{}, model.ErrStatementReview
	}
	amount, err := decimal.NewFromString(string(r.Actual))
	if err != nil || !amount.IsPositive() {
		return statementCharge{}, model.ErrStatementReview
	}
	return statementCharge{ref, *r.Input, *r.Output, amount}, nil
}

func (s sixonerReader) fetch(ctx context.Context, ref string, at, end time.Time) (sixonerUsage, error) {
	q := url.Values{
		"request_id": {"=" + ref},
		"api_key_id": {strconv.FormatInt(s.keyID, 10)},
		"page":       {"1"}, "page_size": {"10"},
		"include_inflight": {"false"}, "timezone": {"UTC"},
		"start_date": {at.Add(-time.Hour).Format(time.DateOnly)},
		"end_date":   {end.Format(time.DateOnly)},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://sixoner.ai/api/v1/usage?"+q.Encode(), nil)
	if err != nil {
		return sixonerUsage{}, errSixonerUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Accept", "application/json")
	res, err := s.client.Do(req)
	if err != nil {
		return sixonerUsage{}, errSixonerUnavailable
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return sixonerUsage{}, fmt.Errorf("%w (HTTP %d)", errSixonerUnavailable, res.StatusCode)
	}
	var payload struct {
		Code *int `json:"code"`
		Data struct {
			Total int            `json:"total"`
			Items []sixonerUsage `json:"items"`
		} `json:"data"`
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 || common.Unmarshal(raw, &payload) != nil || payload.Code == nil || *payload.Code != 0 {
		return sixonerUsage{}, errSixonerUnavailable
	}
	if payload.Data.Total != 1 || len(payload.Data.Items) != 1 {
		return sixonerUsage{}, model.ErrStatementReview
	}
	return payload.Data.Items[0], nil
}

// Recheck eligibility inside the original invoice lock. The scan is never the
// authority for either the wallet or the amount to collect.
func (s sixonerReader) reconcile(log model.Log, apply bool) (int, error) {
	b, err := s.lookup(log)
	if err != nil {
		return 0, err
	}
	var invoice disconnectInvoice
	if common.UnmarshalJsonStr(log.Other, &invoice) != nil {
		return 0, model.ErrStatementReview
	}
	quote := b.quota
	if apply && !textProbeEnabled(log.UserId, log.TokenId) {
		return 0, model.ErrStatementReview
	}
	if invoice.Admin.Receipt != nil {
		quote = func(row model.Log) (int, error) { return invoice.quota(row, b, apply) }
	}
	target, err := quote(log)
	if err != nil {
		return 0, err
	}
	delta := max(0, target-log.Quota)
	if !apply {
		return delta, nil
	}
	return model.ReconcileTextStatement(48, b.ref, b.cost.String(), b.input, b.output, func(locked model.Log) (int, error) {
		if !textProbeEnabled(locked.UserId, locked.TokenId) || locked.Id != log.Id || locked.RequestId != log.RequestId || locked.UserId != log.UserId || locked.TokenId != log.TokenId || locked.CreatedAt != log.CreatedAt || locked.PromptTokens != log.PromptTokens || locked.CompletionTokens != log.CompletionTokens || locked.Quota != log.Quota || locked.Other != log.Other || !statementProcurementValid(48) {
			return 0, model.ErrStatementReview
		}
		return quote(locked)
	})
}

func startSixonerUsage() {
	if err := StartUsageReader(context.Background(), new(sync.WaitGroup)); err != nil {
		common.SysError("Invalid Sixoner usage reader configuration")
	}
}

// StartUsageReader returns after the Redis subscription is acknowledged. Cancellation
// stops intake, then the caller waits for accepted lookups and the active scan.
func StartUsageReader(ctx context.Context, jobs *sync.WaitGroup) error {
	file := os.Getenv("SIXONER_READ_KEY_FILE")
	if file == "" && !common.ManagedSixoner() {
		return nil
	}
	mode := os.Getenv("SIXONER_USAGE_MODE")
	keyID, parseErr := strconv.ParseInt(os.Getenv("SIXONER_API_KEY_ID"), 10, 64)
	since, err := time.Parse(time.RFC3339, os.Getenv("SIXONER_USAGE_FROM"))
	if parseErr != nil || err != nil || since.Unix() <= 0 || keyID <= 0 || !filepath.IsAbs(file) || (mode != "preview" && mode != "apply") {
		return errSixonerUnavailable
	}
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if mode == "apply" && common.RedisEnabled && common.RDB != nil {
		if common.ManagedSixoner() {
			if _, err := sixonerReadToken(file); err != nil || model.DB != model.LOG_DB || common.BatchUpdateEnabled || !common.LogConsumeEnabled || !common.UsingMainDatabase(common.DatabaseTypePostgreSQL) || !statementProcurementValid(26) || !statementProcurementValid(48) || !model.DB.Migrator().HasTable(&model.TextAdjustment{}) {
				return errSixonerUnavailable
			}
		}
		sub := common.RDB.Subscribe(ctx, sixonerGPTChannel)
		ack, cancel := context.WithTimeout(ctx, 5*time.Second)
		received, err := sub.Receive(ack)
		cancel()
		subscription, ok := received.(*redis.Subscription)
		if err != nil || !ok || subscription.Kind != "subscribe" || subscription.Channel != sixonerGPTChannel {
			sub.Close()
			return errSixonerUnavailable
		}
		jobs.Go(func() { serveSixonerGPT(ctx, sub, common.RDB, client, file) })
	} else if common.ManagedSixoner() {
		return errSixonerUnavailable
	}
	common.SysLog("Sixoner usage reader started in " + mode + " mode")
	jobs.Go(func() {
		cursor := 0
		var delay time.Duration
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			delay = time.Minute
			// Old and new workers can briefly overlap. Throttle scans in Redis;
			// the PostgreSQL invoice lock and unique receipts enforce exactly-once debits.
			if common.RedisEnabled && common.RDB != nil {
				ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
				acquired, lockErr := common.RDB.SetNX(ctx, "starlace:sixoner:scan:48", common.NodeName, time.Minute).Result()
				cancel()
				if lockErr != nil {
					common.SysError("Sixoner scan lease unavailable")
				}
				if !acquired || lockErr != nil {
					continue
				}
			}
			next, err := scanSixonerUsage(client, file, keyID, since.Unix(), cursor, mode == "apply")
			cursor = next
			if err != nil {
				common.SysError("Sixoner usage scan paused")
				reason := "请核对本地对账记录与服务日志"
				if errors.Is(err, errSixonerUnavailable) {
					reason = "用量读取失败，请检查只读配置和接口"
					for _, code := range []int{401, 403, 429, 500, 502, 503, 504} {
						if strings.HasSuffix(err.Error(), fmt.Sprintf("(HTTP %d)", code)) {
							reason = fmt.Sprintf("用量接口返回 HTTP %d，请检查授权、限流和接口状态", code)
							break
						}
					}
				} else if errors.Is(err, model.ErrStatementReview) {
					reason = "请核查渠道采购配置"
				}
				queueTextAlert("🟠 逐笔对账暂停 · Sixoner #48\n"+reason+"\n本实例 15 分钟后重试", 15*time.Minute)
				delay = 15 * time.Minute
				continue
			}
		}
	})
	return nil
}

func scanSixonerUsage(client *http.Client, file string, keyID, since int64, cursor int, apply bool) (int, error) {
	if !statementProcurementValid(48) {
		return cursor, model.ErrStatementReview
	}
	token, err := sixonerReadToken(file)
	if err != nil {
		return cursor, err
	}
	reader := sixonerReader{client, keyID, token}
	rows, err := model.PendingSixonerLogs(since, time.Now().Add(-15*time.Minute).Unix(), cursor)
	if err != nil {
		return cursor, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	for _, row := range rows {
		// Reject unverified or pre-feature sales before even sending a lookup.
		probe := statementCharge{row.UpstreamRequestId, row.PromptTokens, row.CompletionTokens, decimal.Zero}
		var d disconnectInvoice
		if common.UnmarshalJsonStr(row.Other, &d) != nil {
			cursor = row.Id
			continue
		}
		mode := ""
		if d.Admin.Receipt != nil {
			mode = disconnectMode(row.UserId, row.TokenId)
		}
		disconnect := d.Admin.Receipt != nil && d.Admin.Receipt.Mode == mode && (mode == "preview" || mode == "apply")
		if _, err := probe.adjustment(row); disconnect || d.Admin.Receipt == nil && err == nil && textProbeEnabled(row.UserId, row.TokenId) {
			debit := apply && (!disconnect || mode == "apply")
			delta, err := reader.reconcile(row, debit)
			if err != nil && !errors.Is(err, model.ErrStatementReview) {
				return cursor, err
			}
			if err != nil {
				queueTextAlert("🟠 逐笔用量待复核 · Sixoner #48\n请比对请求记录和上游用量", 15*time.Minute)
			} else {
				common.SysLog(fmt.Sprintf("Sixoner reconciliation log=%d target_delta_quota=%d apply=%t", row.Id, delta, debit))
			}
		}
		cursor = row.Id
	}
	return cursor, nil
}

func sixonerReadToken(file string) (string, error) {
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 4096 {
		return "", errSixonerUnavailable
	}
	f, err := os.Open(file)
	if err != nil {
		return "", errSixonerUnavailable
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(st, current) {
		return "", errSixonerUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	token := strings.TrimSpace(string(raw))
	if err != nil || len(raw) > 4096 || !strings.HasPrefix(token, "uak_") || len(token) <= 4 || strings.ContainsAny(token, " \r\n\t") {
		return "", errSixonerUnavailable
	}
	return token, nil
}
