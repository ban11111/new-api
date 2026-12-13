package controller

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay/channel/providerplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
)

// balanceQueryTimeout bounds the balance query of one key in an update of all
// balances, and of one plugin key line anywhere.
const balanceQueryTimeout = 30 * time.Second

// balanceUpdateConcurrency is how many channels an update of all balances
// queries at once.
const balanceUpdateConcurrency = 4

// maxBalanceErrorRunes bounds the failure message a balance detail keeps.
const maxBalanceErrorRunes = 512

// updateAIandBalance stores settled organization credit in its billing
// currency. Only a USD wallet also supplies the legacy USD balance column.
func updateAIandBalance(channel *model.Channel) (channelBalanceResult, error) {
	baseURL := strings.TrimRight(channel.GetBaseURL(), "/")
	ctx, cancel := context.WithTimeout(context.Background(), balanceQueryTimeout)
	defer cancel()
	key := strings.TrimSpace(channel.Key)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/billing/balance", nil)
	if err != nil {
		return channelBalanceResult{}, sanitizeFetchModelsError(err, key)
	}
	request.Header, err = buildFetchModelsHeaders(channel, key)
	if err != nil {
		return channelBalanceResult{}, sanitizeFetchModelsError(err, key)
	}
	request.Host = request.Header.Get("Host")
	response, err := sendChannelRequest(channel, request)
	if err != nil {
		return channelBalanceResult{}, sanitizeFetchModelsError(err, key)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusForbidden {
		return channelBalanceResult{}, common.NewMessage("AIand returned HTTP 403. The API key must have permission to view the organization balance.")
	}
	if response.StatusCode != http.StatusOK {
		return channelBalanceResult{}, common.NewMessage("The source returned HTTP {{status}}", map[string]any{"status": response.StatusCode})
	}

	var wallet struct {
		Balance  *float64 `json:"balance,string"`
		Currency string   `json:"currency"`
	}
	body := http.MaxBytesReader(nil, response.Body, maxBalanceResponseBytes)
	if err := common.DecodeJsonBody(body, &wallet); err != nil || wallet.Balance == nil || math.IsInf(*wallet.Balance, 0) || math.IsNaN(*wallet.Balance) {
		return channelBalanceResult{}, common.NewMessage("Balance response not recognized")
	}
	if wallet.Currency != "usd" && wallet.Currency != "jpy" {
		return channelBalanceResult{}, common.NewMessage("Balance response not recognized")
	}
	detail := &model.ChannelBalanceDetail{BalanceResult: jsplugin.BalanceResult{
		Amount: wallet.Balance, Currency: strings.ToUpper(wallet.Currency),
	}}
	var usd *float64
	balance := channel.Balance
	if wallet.Currency == "usd" {
		usd = wallet.Balance
		balance = *usd
	}
	stored, err := model.UpdateChannelBalanceDetail(channel.Id, func(*model.ChannelBalanceDetail) (*model.ChannelBalanceDetail, *float64) {
		return detail, usd
	})
	if err != nil {
		return channelBalanceResult{}, err
	}
	return channelBalanceResult{Balance: balance, Detail: stored}, nil
}

func usdBalance(result jsplugin.BalanceResult) (float64, bool) {
	return service.PluginBalanceUSD(result)
}

// emptyBalance reports a definite balance that is used up: a finite amount of
// 0 or less, not unlimited.
func emptyBalance(result jsplugin.BalanceResult) bool {
	return result.Amount != nil && !result.Unlimited && !math.IsNaN(*result.Amount) && !math.IsInf(*result.Amount, 0) && *result.Amount <= 0
}

// recordBuiltinBalance records a built-in USD balance or its last failure.
// AIand stores successful queries in the billing currency and can report a
// permission failure even before the organization balance has been read.
func recordBuiltinBalance(channel *model.Channel, result channelBalanceResult, err error) *model.ChannelBalanceDetail {
	if err == nil && result.RawResponse != "" {
		return nil
	}
	detail, updateErr := model.UpdateChannelBalanceDetail(channel.Id, func(stored *model.ChannelBalanceDetail) (*model.ChannelBalanceDetail, *float64) {
		if err == nil {
			balance := result.Balance
			return &model.ChannelBalanceDetail{BalanceResult: jsplugin.BalanceResult{Amount: &balance, Currency: "USD"}}, nil
		}
		if stored == nil {
			if channel.Type != constant.ChannelTypeAIand {
				return nil, nil
			}
			stored = &model.ChannelBalanceDetail{}
		}
		stored.Error = balanceErrorText(err, channel.Key)
		return stored, nil
	})
	if updateErr != nil {
		common.SysError(common.LogText("failed to store balance detail: channel_id=%d, error=%v", channel.Id, updateErr))
	}
	return detail
}

// pluginKeyBalance is the balance query of one key line of a task plugin
// channel.
type pluginKeyBalance struct {
	index  int
	key    string
	result jsplugin.BalanceResult
	err    error
}

// pluginReportsBalance reports whether a plugin exports the balance hooks.
func pluginReportsBalance(plugin *jsplugin.LoadedPlugin) bool {
	return plugin.HasProviderHook("buildBalanceRequest") && plugin.HasProviderHook("parseBalance")
}

// updatePluginChannelBalance queries the balance of a task plugin channel with
// its plugin's balance hooks, each key line of a multi-key channel on its own,
// and stores the result: the detail, and the USD balance when the result has
// one. enabledOnly skips the disabled keys of a multi-key channel. err is the
// failure when every queried key failed.
func updatePluginChannelBalance(channel *model.Channel, plugin *jsplugin.LoadedPlugin, enabledOnly bool) ([]pluginKeyBalance, *model.ChannelBalanceDetail, error) {
	keys := []string{strings.TrimSpace(channel.Key)}
	if channel.ChannelInfo.IsMultiKey {
		keys = channel.GetKeys()
	}
	balances := make([]pluginKeyBalance, 0, len(keys))
	for index, key := range keys {
		if enabledOnly && channel.ChannelInfo.IsMultiKey {
			if status, ok := channel.ChannelInfo.MultiKeyStatusList[index]; ok && status != common.ChannelStatusEnabled {
				continue
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), balanceQueryTimeout)
		result, err := queryPluginKeyBalance(ctx, channel, plugin, index, key)
		cancel()
		if err != nil {
			err = fmt.Errorf("%s", balanceErrorText(err, key))
		}
		balances = append(balances, pluginKeyBalance{index: index, key: key, result: result, err: err})
	}
	var failure error
	succeeded := false
	for _, balance := range balances {
		if balance.err == nil {
			succeeded = true
		} else if failure == nil {
			failure = balance.err
		}
	}
	if len(balances) == 0 {
		return nil, nil, nil
	}
	records := make(map[int]model.ChannelBalanceDetail, len(balances))
	for _, balance := range balances {
		record := model.ChannelBalanceDetail{BalanceResult: balance.result}
		if balance.err != nil {
			record.Error = balance.err.Error()
		}
		records[balance.index] = record
	}
	detail, err := service.UpdatePluginKeyBalances(channel, records)
	if err != nil {
		common.SysError(common.LogText("failed to store balance detail: channel_id=%d, error=%v", channel.Id, err))
	}
	if !succeeded {
		return balances, detail, failure
	}
	return balances, detail, nil
}

// queryPluginKeyBalance queries the balance of one key line of a task plugin
// channel through the channel's proxy, TLS setting and header overrides.
func queryPluginKeyBalance(ctx context.Context, channel *model.Channel, plugin *jsplugin.LoadedPlugin, index int, key string) (jsplugin.BalanceResult, error) {
	info := &relaycommon.RelayInfo{
		RelayFormat:    types.RelayFormatOpenAI,
		RelayMode:      relayconstant.RelayModeUnknown,
		RequestURLPath: dto.AdvancedCustomBalancePath,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:          channel.Type,
			ChannelId:            channel.Id,
			ChannelIsMultiKey:    channel.ChannelInfo.IsMultiKey,
			ChannelMultiKeyIndex: index,
			ChannelBaseUrl:       channel.GetBaseURL(),
			ApiKey:               key,
			ChannelSetting:       channel.GetSetting(),
			ChannelOtherSettings: channel.GetOtherSettings(),
		},
	}
	return providerplugin.QueryBalance(ctx, plugin, info, providerplugin.ManagementClient{
		Override: func(headers http.Header, apiKey string) error {
			return applyFetchModelsHeaderOverrides(channel, apiKey, headers)
		},
		Send: func(request *http.Request) (*http.Response, error) {
			return sendChannelRequest(channel, request)
		},
	})
}

// balanceErrorText is the failure message a balance detail keeps: without
// the request URL, the key line, and a credential line's header and query
// values, and bounded in length.
func balanceErrorText(err error, key string) string {
	message := sanitizeFetchModelsError(err, key).Error()
	if credential, ok := jsplugin.ParseCredential(key); ok {
		secrets := make([]string, 0, len(credential.Headers)+len(credential.Query))
		for _, value := range credential.Headers {
			secrets = append(secrets, value)
		}
		for _, value := range credential.Query {
			secrets = append(secrets, value)
		}
		for _, secret := range secrets {
			if strings.TrimSpace(secret) == "" {
				continue
			}
			message = strings.ReplaceAll(message, secret, "[REDACTED]")
			message = strings.ReplaceAll(message, url.QueryEscape(secret), "[REDACTED]")
		}
	}
	if runes := []rune(message); len(runes) > maxBalanceErrorRunes {
		message = string(runes[:maxBalanceErrorRunes]) + "..."
	}
	return message
}

// updateBalanceInRun queries one enabled channel in an update of all
// balances and disables what has none left, when the channel's automatic
// disabling is on: the channel, or a multi-key plugin channel's empty keys.
func updateBalanceInRun(channel *model.Channel) {
	if channel.Type == constant.ChannelTypeTaskPlugin {
		plugin, ok := service.PluginOfChannel(channel)
		if !ok || !pluginReportsBalance(plugin) {
			return
		}
		balances, _, _ := updatePluginChannelBalance(channel, plugin, true)
		for _, balance := range balances {
			if balance.err != nil || !emptyBalance(balance.result) {
				continue
			}
			usingKey := ""
			if channel.ChannelInfo.IsMultiKey {
				usingKey = balance.key
			}
			service.DisableChannel(*types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, usingKey, channel.GetAutoBan()), "Insufficient balance")
		}
		return
	}
	if channel.ChannelInfo.IsMultiKey {
		return // built-in multi-key channels have no balance query
	}
	result, err := withBalanceTimeout(func() (channelBalanceResult, error) {
		return updateChannelBalance(channel)
	})
	if err != nil || result.RawResponse != "" {
		return
	}
	balance := jsplugin.BalanceResult{Amount: &result.Balance}
	if result.Detail != nil {
		balance = result.Detail.BalanceResult
	}
	if emptyBalance(balance) {
		service.DisableChannel(*types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, "", channel.GetAutoBan()), "Insufficient balance")
	}
}

// withBalanceTimeout waits for a built-in balance query at most
// balanceQueryTimeout. A built-in query takes no context; one that ends later
// still writes its balance, as it always did.
func withBalanceTimeout(query func() (channelBalanceResult, error)) (channelBalanceResult, error) {
	type outcome struct {
		result channelBalanceResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := query()
		done <- outcome{result: result, err: err}
	}()
	timer := time.NewTimer(balanceQueryTimeout)
	defer timer.Stop()
	select {
	case finished := <-done:
		return finished.result, finished.err
	case <-timer.C:
		return channelBalanceResult{}, fmt.Errorf("balance query timed out after %s", balanceQueryTimeout)
	}
}
