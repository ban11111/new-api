package controller

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

const (
	yunquOrigin        = "https://yunquapi.com"
	yunquChannelError  = "The configured Yunqu pricing channel or endpoint is invalid."
	yunquTokenError    = "The Yunqu pricing credential is missing or was denied."
	yunquResponseError = "The Yunqu pricing service returned an invalid response."
	yunquStatusError   = "The Yunqu CNY recharge price is unavailable."
)

// Isolate this credential-bound client from proxy, TLS-skip and redirect
// settings used by ordinary channel requests. Only the price path receives the PAT.
var yunquPricingTransport http.RoundTripper = &http.Transport{
	ForceAttemptHTTP2:     true,
	TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	TLSHandshakeTimeout:   10 * time.Second,
	ResponseHeaderTimeout: 10 * time.Second,
	IdleConnTimeout:       90 * time.Second,
}

func fetchYunquPricing(ctx context.Context, source dto.UpstreamDTO, channel *model.Channel, transport http.RoundTripper) (map[string]any, float64, error) {
	if source.ID <= 0 || source.ID != channel.Id || channel.Status != common.ChannelStatusEnabled ||
		strings.TrimRight(channel.GetBaseURL(), "/") != yunquOrigin || source.BaseURL != yunquOrigin ||
		(source.Endpoint != "" && source.Endpoint != defaultEndpoint && source.Endpoint != yunquOrigin+defaultEndpoint) {
		return nil, 0, errors.New(yunquChannelError)
	}
	models := channel.GetModels()
	var mapping map[string]string
	if raw := channel.GetModelMapping(); raw != "" {
		if err := common.UnmarshalJsonStr(raw, &mapping); err != nil {
			return nil, 0, errors.New(yunquChannelError)
		}
	}
	// Only a publisher prefix can change. Never import a different version's
	// price or follow a custom redirect when constructing a resale quote.
	publicByUpstream := make(map[string]string, len(models))
	for _, name := range models {
		target := name
		if mapped, ok := mapping[name]; ok && mapped != name {
			if publicModelID(mapped) != name || mapping[mapped] != "" {
				return nil, 0, errors.New(yunquChannelError)
			}
			target = mapped
		}
		if _, duplicate := publicByUpstream[target]; duplicate {
			return nil, 0, errors.New(yunquChannelError)
		}
		publicByUpstream[target] = name
	}
	group := strings.TrimSpace(os.Getenv("YUNQU_PRICING_GROUP"))
	if group == "" {
		return nil, 0, errors.New("The Yunqu pricing group is not configured.")
	}
	token := strings.TrimSpace(os.Getenv("YUNQU_PRICING_TOKEN"))
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return nil, 0, errors.New(yunquTokenError)
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   15 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	statusBytes, err := yunquCatalogGET(ctx, client, "/api/status", "")
	if err != nil {
		return nil, 0, errors.New(yunquStatusError)
	}
	var status struct {
		Success bool `json:"success"`
		Data    struct {
			Price    float64 `json:"price"`
			Currency string  `json:"quota_display_type"`
		} `json:"data"`
	}
	if err := common.Unmarshal(statusBytes, &status); err != nil || !status.Success || status.Data.Price <= 0 || status.Data.Currency != "CNY" {
		return nil, 0, errors.New(yunquStatusError)
	}
	body, err := yunquCatalogGET(ctx, client, defaultEndpoint, token)
	if err != nil {
		return nil, 0, err
	}
	return yunquResalePrices(body, publicByUpstream, group, status.Data.Price, operation_setting.Price)
}

func yunquCatalogGET(ctx context.Context, client *http.Client, path, token string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, yunquOrigin+path, nil)
	if err != nil {
		return nil, errors.New(yunquResponseError)
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New(yunquResponseError)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, errors.New(yunquTokenError)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(yunquResponseError)
	}
	// Never propagate upstream response/error text to clients or logs; some
	// providers include request details in error pages.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRatioConfigBytes+1))
	if err != nil || len(body) > maxRatioConfigBytes {
		return nil, errors.New(yunquResponseError)
	}
	return body, nil
}
