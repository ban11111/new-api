package service

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

const sixonerGPTChannel = "starlace:sixoner:disconnect:26"
const sixonerGPTKeyID = 19985 // Non-secret supplier account binding for channel 26.

var sixonerGPTAmount = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})([.][0-9]{1,12})?([eE]-[0-9]{1,2})?$`)

type sixonerQuery struct {
	Nonce, Ref string
	Started    time.Time
}

func canonicalSixonerID(ref string) bool {
	id, err := uuid.Parse(ref)
	return err == nil && id != uuid.Nil && id.String() == ref
}

// Only the designated reader holds the supplier credential. A query has no
// destination URL, wallet information, prompt, or authority to debit anything.
func serveSixonerGPT(ctx context.Context, sub *redis.PubSub, cache *redis.Client, client *http.Client, file string) {
	var active sync.WaitGroup
	defer active.Wait()
	stop := context.AfterFunc(ctx, func() { sub.Close() })
	defer stop()
	defer sub.Close()
	slots := make(chan struct{}, 4)
	for msg := range sub.Channel() {
		var q sixonerQuery
		if len(msg.Payload) > 512 || common.UnmarshalJsonStr(msg.Payload, &q) != nil || !canonicalSixonerID(q.Nonce) || !canonicalSixonerID(q.Ref) || time.Since(q.Started) > 24*time.Hour || time.Until(q.Started) > time.Minute {
			continue
		}
		select {
		case slots <- struct{}{}:
			active.Go(func() {
				defer func() { <-slots }()
				token, err := sixonerReadToken(file)
				if err != nil {
					return
				}
				reader := sixonerReader{client, sixonerGPTKeyID, token}
				reader.replyGPT(cache, q)
			})
		default: // Bound work during cancellation storms. Gateways fail closed on timeout.
		}
	}
}

func (s sixonerReader) replyGPT(cache *redis.Client, q sixonerQuery) {
	ctx, cancel := context.WithTimeout(context.Background(), 16*time.Second)
	defer cancel()
	for _, delay := range []time.Duration{0, time.Second, 2 * time.Second, 4 * time.Second, 6 * time.Second} {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		row, err := s.fetch(ctx, q.Ref, q.Started.UTC(), time.Now().UTC().Add(time.Minute))
		if err != nil || row.Inflight {
			continue
		}
		data, err := common.Marshal(row)
		if err == nil {
			cache.SetNX(ctx, sixonerGPTChannel+":"+q.Nonce, data, 30*time.Second)
		}
		return
	}
}

func (s *TextShadow) checkSixonerDisconnect(info *relaycommon.RelayInfo) {
	p := &s.bundle.Attempts[len(s.bundle.Attempts)-1]
	if p.Channel != 26 || p.Attempt != info.RetryIndex || !info.IsStream || p.Failed || p.Usage.valid() && !p.Usage.Estimated {
		return
	}
	switch info.StreamStatus.OutcomeSnapshot().EndReason {
	case relaycommon.StreamEndReasonClientGone, relaycommon.StreamEndReasonTimeout, relaycommon.StreamEndReasonScannerErr, relaycommon.StreamEndReasonPingFail, relaycommon.StreamEndReasonEOF, relaycommon.StreamEndReasonPanic:
	case relaycommon.StreamEndReasonHandlerStop:
		if textBillingCompleted(info) {
			return
		}
	default:
		return
	}
	p.SixonerCheck = "identity"
	if info.ChannelMeta == nil || info.ChannelId != 26 || strings.TrimSuffix(info.ChannelBaseUrl, "/") != "https://sixoner.ai" || p.RequestIDHeader != "X-Request-Id" || !canonicalSixonerID(p.UpstreamRequestID) || !statementProcurementValid(26) {
		return
	}
	q := sixonerQuery{uuid.NewString(), p.UpstreamRequestID, s.bundle.Started}
	data, err := common.Marshal(q)
	p.SixonerCheck = "reader_unavailable"
	if err != nil || s.cache == nil {
		return
	}
	// Settlement must outlive the disconnected HTTP client, but never wait indefinitely.
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	for {
		// The controller fences the legacy subscriber before its first handoff.
		// The original 18-second settlement deadline still bounds the whole query.
		var n int64
		if os.Getenv(common.DeploymentPin) == "" {
			n, err = s.cache.Publish(ctx, sixonerGPTChannel, data).Result()
		} else {
			n, err = s.cache.Eval(ctx, "if redis.call('exists', KEYS[1]) == 1 then return -1 end return redis.call('publish',ARGV[1],ARGV[2])", []string{sixonerGPTChannel + ":draining"}, sixonerGPTChannel, data).Int64()
		}
		if err != nil || n > 1 {
			return
		}
		if n == 1 {
			break
		}
		if os.Getenv(common.DeploymentPin) == "" {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
	p.SixonerCheck = "timeout"
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		raw, err := s.cache.Get(ctx, sixonerGPTChannel+":"+q.Nonce).Bytes()
		if err == redis.Nil {
			continue
		}
		p.SixonerCheck = "invalid_statement"
		var row sixonerUsage
		if err != nil || common.Unmarshal(raw, &row) != nil {
			return
		}
		model := info.UpstreamModelName
		if model == "" {
			model = s.bundle.Model
		}
		p.applySixonerGPT(row, model, q.Started, s.prices[fmt.Sprintf("26/%s", s.bundle.Model)])
		return
	}
}

func (p *shadowPurchase) applySixonerGPT(r sixonerUsage, model string, start time.Time, expr string) {
	if r.ID <= 0 || r.KeyID != sixonerGPTKeyID || r.ResponseID != p.UpstreamRequestID || r.Model != model || r.Inflight ||
		r.BillingMode != "token" || r.BillingType == nil || *r.BillingType != 0 || r.Created.Before(start.Add(-time.Minute)) || r.Created.After(time.Now().Add(time.Minute)) ||
		r.Input == nil || r.Output == nil || *r.Input < 0 || *r.Output < 0 || r.Read == nil || *r.Read < 0 || r.Write == nil || *r.Write != 0 || *r.Input > math.MaxInt32-*r.Output || *r.Read > math.MaxInt32-*r.Output-*r.Input ||
		!sixonerGPTAmount.Match(r.Actual) {
		return
	}
	cost, err := decimal.NewFromString(string(r.Actual))
	if err != nil || !cost.IsPositive() {
		return
	}
	actual := cost.InexactFloat64()
	// Resolve cache inclusion only when the supplier charge uniquely agrees
	// with the configured procurement tariff. Retail uses its own frozen tariff.
	var matched *shadowPurchase
	for _, input := range []int{*r.Input, *r.Input + *r.Read} {
		candidate := *p
		candidate.Usage = &shadowUsage{Input: input, Output: *r.Output, Read: *r.Read}
		candidate.price(expr)
		if input > 0 && candidate.CostCNY != nil && *candidate.CostCNY > 0 && math.Abs(*candidate.CostCNY-actual) <= 5.001e-9 {
			if matched != nil {
				return
			}
			matched = &candidate
		}
		if *r.Read == 0 {
			break
		}
	}
	if matched == nil {
		return
	}
	*p = *matched
	p.CostCNY = &actual
	p.SixonerCheck = "verified"
	p.SixonerBillID = r.ID
}
