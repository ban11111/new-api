package controller

import (
	"context"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSharedBalanceWallet(t *testing.T) {
	setupSub2APIBalanceTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.BalanceWallet{}, &model.SystemTask{}, &model.Ability{}))
	base := "https://api.panshiapi.com"
	a := &model.Channel{Type: constant.ChannelTypeOpenAI, BaseURL: &base, Key: "test-a", Name: "A", Status: common.ChannelStatusEnabled}
	b := &model.Channel{Type: constant.ChannelTypeAnthropic, BaseURL: &base, Key: "test-b", Name: "B", Status: common.ChannelStatusEnabled}
	require.NoError(t, model.DB.Create(a).Error)
	require.NoError(t, model.DB.Create(b).Error)
	var calls atomic.Int32
	body := `{"remaining":2.96685404,"balance":10,"isValid":true}`
	old := walletTransport
	t.Cleanup(func() { walletTransport = old })
	walletTransport = func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		assert.Equal(t, base+"/v1/usage", r.URL.String())
		assert.Equal(t, "Bearer test-a", r.Header.Get("Authorization"))
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	request := `{"mode":"usage","currency":"CNY","name":"wallet","interval":10}`
	response, raw := callChannelAPI(t, SaveBalanceWallet, "PUT", "/", request, idParam(a.Id))
	require.True(t, response.Success, raw)
	a = storedGapsChannel(t, a.Id)
	require.Positive(t, a.BalanceWalletID)
	link, err := common.Marshal(map[string]any{"mode": "shared", "wallet_id": a.BalanceWalletID})
	require.NoError(t, err)
	response, raw = callChannelAPI(t, SaveBalanceWallet, "PUT", "/", string(link), idParam(b.Id))
	require.True(t, response.Success, raw)
	assert.EqualValues(t, 1, calls.Load())
	_, err = updateAllChannelsBalance(context.Background(), func(int, int) {}, false)
	require.NoError(t, err)
	assert.EqualValues(t, 2, calls.Load())
	for _, id := range []int{a.Id, b.Id} {
		c := storedGapsChannel(t, id)
		d := c.GetBalanceDetail()
		require.NotNil(t, d)
		require.NotNil(t, d.Amount)
		assert.Equal(t, "CNY", d.Currency)
		assert.Equal(t, 2.96685404, *d.Amount)
		assert.Positive(t, c.BalanceUpdatedTime)
	}
	before := storedGapsChannel(t, b.Id)
	body = `{"isValid":false,"remaining":0}`
	response, raw = callChannelAPI(t, UpdateChannelBalance, "GET", "/", "", idParam(b.Id))
	assert.False(t, response.Success, raw)
	after := storedGapsChannel(t, b.Id)
	assert.Equal(t, before.BalanceUpdatedTime, after.BalanceUpdatedTime)
	assert.Equal(t, 2.96685404, *after.GetBalanceDetail().Amount)
	assert.NotEmpty(t, after.GetBalanceDetail().Error)
	assert.Equal(t, common.ChannelStatusEnabled, after.Status)

	response, raw = callChannelAPI(t, GetBalanceWallet, "GET", "/", "", idParam(b.Id))
	require.True(t, response.Success, raw)
	assert.Contains(t, raw, `"mode":"shared"`)
	assert.NotContains(t, raw, "test-a")
	require.ErrorIs(t, a.Delete(), model.ErrWalletLinked)
	require.NoError(t, model.DB.Model(&model.BalanceWallet{}).Where("id = ?", a.BalanceWalletID).Update("next_at", 1).Error)
	body = `{"remaining":0}`
	beforeCalls := calls.Load()
	for _, want := range []int{1, 0} {
		summary, err := refreshDueWallets(t.Context())
		require.NoError(t, err)
		assert.EqualValues(t, want, summary.Queried)
	}
	_, err = updateAllChannelsBalance(t.Context(), func(int, int) {}, true)
	require.NoError(t, err)
	assert.Equal(t, beforeCalls+1, calls.Load())
	w, err := model.GetBalanceWallet(a.BalanceWalletID)
	require.NoError(t, err)
	assert.EqualValues(t, 600, w.NextAt-w.CheckedAt)
	for _, id := range []int{a.Id, b.Id} {
		c := storedGapsChannel(t, id)
		assert.Equal(t, common.ChannelStatusEnabled, c.Status)
		require.NotNil(t, c.GetBalanceDetail())
		require.NotNil(t, c.GetBalanceDetail().Amount)
		assert.Zero(t, *c.GetBalanceDetail().Amount)
		assert.Empty(t, c.GetBalanceDetail().Error)
		assert.Equal(t, w.CheckedAt, c.BalanceUpdatedTime)
	}
	require.ErrorIs(t, model.SaveBalanceWallet(after, "stale", nil), model.ErrWalletConflict)
	require.NoError(t, model.SaveBalanceWallet(after, w.Revision, nil))
	require.NoError(t, a.Delete())
	var left int64
	require.NoError(t, model.DB.Model(&model.BalanceWallet{}).Count(&left).Error)
	assert.Zero(t, left)
}

func TestConvertedBalanceWallet(t *testing.T) {
	setupSub2APIBalanceTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.BalanceWallet{}, &model.SystemTask{}))
	owner := &model.Channel{Type: constant.ChannelTypeOpenAI, BaseURL: common.GetPointer("https://balance.example.org"), Key: "test", Name: "owner"}
	linked := &model.Channel{Type: constant.ChannelTypeAnthropic, Name: "linked"}
	require.NoError(t, model.DB.Create(owner).Error)
	require.NoError(t, model.DB.Create(linked).Error)
	old := walletTransport
	t.Cleanup(func() { walletTransport = old })
	body := `{"balance":"198.65071836"}`
	walletTransport = func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	const request = `{"mode":"usage","name":"wallet","currency":"credits_to_cny","credits_per_cny":10,"interval":10}`
	for _, bad := range []string{
		`{"mode":"usage","currency":"credits_to_cny"}`,
		`{"mode":"usage","currency":"credits_to_cny","credits_per_cny":0}`,
		`{"mode":"usage","currency":"credits_to_cny","credits_per_cny":-1}`,
		`{"mode":"usage","currency":"USD","credits_per_cny":10}`,
		`{"mode":"usage","currency":"credits_to_cny","credits_per_cny":1e-308}`,
	} {
		r, raw := callChannelAPI(t, SaveBalanceWallet, "PUT", "/", bad, idParam(owner.Id))
		require.False(t, r.Success, raw)
	}
	response, raw := callChannelAPI(t, TestBalanceWallet, "POST", "/", request, idParam(owner.Id))
	require.True(t, response.Success, raw)
	var preview model.BalanceWallet
	require.NoError(t, common.Unmarshal(response.Data, &preview))
	assert.InDelta(t, 19.865071836, preview.Amount, 1e-12)
	assert.Equal(t, "CNY", preview.Currency)
	response, raw = callChannelAPI(t, SaveBalanceWallet, "PUT", "/", request, idParam(owner.Id))
	require.True(t, response.Success, raw)
	response, raw = callChannelAPI(t, GetBalanceWallet, "GET", "/", "", idParam(owner.Id))
	require.True(t, response.Success, raw)
	var settings struct {
		Config walletInput `json:"config"`
	}
	require.NoError(t, common.Unmarshal(response.Data, &settings))
	assert.Equal(t, "credits_to_cny", settings.Config.Currency)
	require.NotNil(t, settings.Config.CreditsPerCNY)
	assert.Equal(t, 10.0, *settings.Config.CreditsPerCNY)

	id := storedGapsChannel(t, owner.Id).BalanceWalletID
	w, err := model.GetBalanceWallet(id)
	require.NoError(t, err)
	require.NoError(t, model.SaveBalanceWallet(linked, "", w))
	require.NoError(t, model.DB.Model(w).Update("next_at", 1).Error)
	body = `{"remaining":187.5}`
	summary, err := refreshDueWallets(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, summary.Queried)
	body = `{"success":false,"remaining":0}`
	_, err = refreshWallet(t.Context(), id)
	require.Error(t, err)
	for _, ch := range []*model.Channel{owner, linked} {
		detail := storedGapsChannel(t, ch.Id).GetBalanceDetail()
		require.NotNil(t, detail)
		require.NotNil(t, detail.Amount)
		assert.Equal(t, 18.75, *detail.Amount)
		assert.Equal(t, "CNY", detail.Currency)
		assert.NotEmpty(t, detail.Error)
	}
}

func TestIndependentBalanceWalletCredential(t *testing.T) {
	setupSub2APIBalanceTest(t)
	t.Setenv("CRYPTO_SECRET", "test-only")
	require.NoError(t, model.DB.AutoMigrate(&model.BalanceWallet{}, &model.SystemTask{}))
	base := "https://relay.example.com"
	channel := &model.Channel{Type: constant.ChannelTypeOpenAI, BaseURL: &base, Key: "relay-fixture", Name: "private", Status: common.ChannelStatusEnabled}
	require.NoError(t, model.DB.Create(channel).Error)
	old := walletTransport
	t.Cleanup(func() { walletTransport = old })
	calls := 0
	body := `{"data":{"balance":"42.30"}}`
	walletTransport = func(r *http.Request) (*http.Response, error) {
		calls++
		assert.Equal(t, "https://billing.example.com/credits", r.URL.String())
		assert.Equal(t, "query-fixture", r.Header.Get("X-API-Key"))
		assert.Empty(t, r.Header.Get("Authorization"))
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	in := walletInput{Mode: "custom", Currency: "USD", Auth: "x-api-key", Endpoint: "https://billing.example.com/credits", Field: "data.balance", Dedicated: true, Token: "query-fixture"}
	buf, err := common.Marshal(in)
	require.NoError(t, err)
	response, raw := callChannelAPI(t, SaveBalanceWallet, "PUT", "/", string(buf), idParam(channel.Id))
	require.True(t, response.Success, raw)
	assert.NotContains(t, raw, in.Token)
	channel = storedGapsChannel(t, channel.Id)
	w, err := model.GetBalanceWallet(channel.BalanceWalletID)
	require.NoError(t, err)
	assert.Equal(t, 42.30, w.Amount)
	assert.NotEmpty(t, w.Secret)
	assert.NotContains(t, w.Secret, in.Token)
	response, raw = callChannelAPI(t, GetBalanceWallet, "GET", "/", "", idParam(channel.Id))
	require.True(t, response.Success, raw)
	for _, secret := range []string{in.Token, w.Secret, "relay-fixture"} {
		assert.NotContains(t, raw, secret)
	}
	in.Revision = w.Revision
	in.Token = ""
	buf, err = common.Marshal(in)
	require.NoError(t, err)
	response, raw = callChannelAPI(t, TestBalanceWallet, "POST", "/", string(buf), idParam(channel.Id))
	require.True(t, response.Success, raw)
	for _, update := range []func(*walletInput){
		func(v *walletInput) { v.Dedicated = false },
		func(v *walletInput) { v.Endpoint += "/other" },
		func(v *walletInput) { v.Auth = "bearer" },
		func(v *walletInput) { v.Revision = "stale" },
		func(v *walletInput) { v.Endpoint += "?key=forbidden"; v.Token = "new" },
	} {
		bad := in
		update(&bad)
		data, err := common.Marshal(bad)
		require.NoError(t, err)
		response, raw = callChannelAPI(t, SaveBalanceWallet, "PUT", "/", string(data), idParam(channel.Id))
		assert.False(t, response.Success, raw)
	}
	assert.Equal(t, 2, calls)
	body = `{"success":false,"data":{"balance":0},"message":"query-fixture"}`
	response, raw = callChannelAPI(t, SaveBalanceWallet, "PUT", "/", string(buf), idParam(channel.Id))
	assert.False(t, response.Success, raw)
	assert.NotContains(t, raw, "query-fixture")
	stored, err := model.GetBalanceWallet(w.ID)
	require.NoError(t, err)
	assert.Equal(t, w, stored)
}

func TestGetDeepSeekBalanceUSD(t *testing.T) {
	tests := []struct {
		name            string
		responseJSON    string
		usdExchangeRate float64
		want            float64
		wantErrContains string
	}{
		{
			name:            "prefers USD when USD precedes CNY",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"12.50"},{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: 7.3,
			want:            12.5,
		},
		{
			name:            "prefers USD when CNY precedes USD",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"},{"currency":"USD","total_balance":"12.50"}]}`,
			usdExchangeRate: 7.3,
			want:            12.5,
		},
		{
			name:            "converts CNY when USD is absent",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: 7.3,
			want:            10,
		},
		{
			name:            "converts CNY when USD balance is zero",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"0.00"},{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: 7.3,
			want:            10,
		},
		{
			name:            "converts CNY when zero USD follows CNY",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"},{"currency":"USD","total_balance":"0.00"}]}`,
			usdExchangeRate: 7.3,
			want:            10,
		},
		{
			name:            "returns zero when USD balance is zero and CNY is absent",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"0.00"}]}`,
			usdExchangeRate: 7.3,
			want:            0,
		},
		{
			name:            "returns error when USD and CNY are absent",
			responseJSON:    `{"balance_infos":[{"currency":"EUR","total_balance":"10.00"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "currency USD or CNY not found",
		},
		{
			name:            "returns USD parse error instead of falling back to CNY",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"invalid"},{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "invalid syntax",
		},
		{
			name:            "rejects NaN USD balance",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"NaN"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "USD balance must be finite",
		},
		{
			name:            "rejects negative USD balance",
			responseJSON:    `{"balance_infos":[{"currency":"USD","total_balance":"-1.00"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "USD balance must be non-negative",
		},
		{
			name:            "rejects positive infinity CNY balance",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"+Inf"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "CNY balance must be finite",
		},
		{
			name:            "rejects negative CNY balance",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"-7.30"}]}`,
			usdExchangeRate: 7.3,
			wantErrContains: "CNY balance must be non-negative",
		},
		{
			name:            "returns error for non-positive CNY exchange rate",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: 0,
			wantErrContains: "USD exchange rate must be greater than zero",
		},
		{
			name:            "rejects NaN CNY exchange rate",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: math.NaN(),
			wantErrContains: "USD exchange rate must be finite",
		},
		{
			name:            "rejects positive infinity CNY exchange rate",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"73.00"}]}`,
			usdExchangeRate: math.Inf(1),
			wantErrContains: "USD exchange rate must be finite",
		},
		{
			name:            "rejects CNY conversion overflow",
			responseJSON:    `{"balance_infos":[{"currency":"CNY","total_balance":"1.7976931348623157e+308"}]}`,
			usdExchangeRate: math.SmallestNonzeroFloat64,
			wantErrContains: "converted USD balance must be finite",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var response DeepSeekUsageResponse
			require.NoError(t, common.Unmarshal([]byte(test.responseJSON), &response))

			balance, err := getDeepSeekBalanceUSD(response, test.usdExchangeRate)
			if test.wantErrContains != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), test.wantErrContains)
				return
			}

			require.NoError(t, err)
			assert.InDelta(t, test.want, balance, 1e-12)
		})
	}
}

func TestUpdateChannelNewAPIBalanceUsesTheSmallerRemainingQuota(t *testing.T) {
	db, dialect := openTaskDialectDatabase(t, &model.Channel{}, &model.Option{})
	oldDB, oldDialect, oldRate := model.DB, common.MainDatabaseType(), operation_setting.USDExchangeRate
	model.DB, operation_setting.USDExchangeRate = db, 7.3
	common.SetMainDatabaseType(dialect)
	t.Cleanup(func() {
		model.DB, operation_setting.USDExchangeRate = oldDB, oldRate
		common.SetMainDatabaseType(oldDialect)
	})
	const unlimited = `{"code":true,"data":{"unlimited_quota":true,"total_available":-1,"user_quota":{"total_available":12456789}}}`
	t.Run("only Yunqu Anthropic uses the New API wallet", func(t *testing.T) {
		channel := &model.Channel{Type: constant.ChannelTypeAnthropic, Key: "sk-test", BaseURL: common.GetPointer(yunquOrigin + "/")}
		require.NoError(t, db.Create(channel).Error)
		client, err := service.GetHttpClientWithProxySettings("", channel.GetSetting())
		require.NoError(t, err)
		old := client.Transport
		t.Cleanup(func() { client.Transport = old })
		var paths []string
		client.Transport = yunquTestTransport(func(req *http.Request) (*http.Response, error) {
			paths = append(paths, req.URL.String())
			body := unlimited
			if req.URL.Path == "/api/status" {
				assert.Empty(t, req.Header.Get("Authorization"))
				body = `{"data":{"quota_per_unit":500000,"quota_display_type":"CNY","usd_exchange_rate":1}}`
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		result, err := updateChannelBalance(channel)
		require.NoError(t, err)
		require.NotNil(t, result.Detail)
		require.NotNil(t, result.Detail.Amount)
		assert.Equal(t, "CNY", result.Detail.Currency)
		assert.InDelta(t, 24.913578, *result.Detail.Amount, 1e-9)
		channel.BaseURL = common.GetPointer(yunquOrigin + ".example.org")
		_, err = updateChannelBalance(channel)
		require.ErrorContains(t, err, "Not implemented yet")
		assert.Equal(t, []string{yunquOrigin + "/api/usage/token/", yunquOrigin + "/api/status"}, paths)
	})
	for _, tc := range []struct {
		name    string
		usage   string
		status  string
		want    float64
		cny     *float64
		wantErr string
	}{
		{name: "user quota below the key quota", usage: `{"code":true,"data":{"total_available":2000000,"unlimited_quota":false,"user_quota":{"total_available":500000}}}`, want: 0.5},
		{name: "key quota below the user quota", usage: `{"code":true,"data":{"total_available":500000,"unlimited_quota":false,"user_quota":{"total_available":2000000}}}`, want: 0.5},
		{name: "unlimited key uses the user quota", usage: `{"code":true,"data":{"total_available":0,"unlimited_quota":true,"user_quota":{"total_available":3000000}}}`, want: 3},
		{name: "key quota alone without user quota", usage: `{"code":true,"data":{"total_available":1500000,"unlimited_quota":false}}`, want: 1.5},
		{name: "unlimited key without user quota", usage: `{"code":true,"data":{"total_available":0,"unlimited_quota":true}}`, wantErr: "Allow querying user quota"},
		{name: "upstream rejects the key", usage: `{"success":false,"message":"invalid token"}`, wantErr: "invalid token"},
		{
			name: "CNY wallet at par does not get the local exchange rate twice", usage: unlimited,
			status: `{"data":{"quota_per_unit":500000,"quota_display_type":"CNY","usd_exchange_rate":1}}`,
			want:   24.913578 / 7.3, cny: common.GetPointer(24.913578),
		},
		{
			name:   "CNY wallet uses upstream rate on the smaller quota",
			usage:  `{"code":true,"data":{"total_available":500000,"user_quota":{"total_available":700000}}}`,
			status: `{"data":{"quota_per_unit":500000,"quota_display_type":"CNY","usd_exchange_rate":6.8}}`,
			want:   6.8 / 7.3, cny: common.GetPointer(6.8),
		},
		{
			name: "zero CNY is a valid balance", usage: `{"code":true,"data":{"total_available":0}}`,
			status: `{"data":{"quota_per_unit":500000,"quota_display_type":"CNY","usd_exchange_rate":1}}`,
			cny:    common.GetPointer(0.0),
		},
		{name: "USD ignores display rate", usage: unlimited, status: `{"data":{"quota_per_unit":500000,"quota_display_type":"USD","usd_exchange_rate":6.8}}`, want: 24.913578},
		{name: "invalid CNY rate", usage: unlimited, status: `{"data":{"quota_per_unit":500000,"quota_display_type":"CNY","usd_exchange_rate":0}}`, wantErr: "Balance response not recognized"},
		{name: "missing key amount", usage: `{"code":true,"data":{"unlimited_quota":false}}`, wantErr: "Balance response not recognized"},
		{name: "missing account amount", usage: `{"code":true,"data":{"unlimited_quota":true,"user_quota":{}}}`, wantErr: "Balance response not recognized"},
		{name: "conversion overflow", usage: unlimited, status: `{"data":{"quota_per_unit":500000,"quota_display_type":"CNY","usd_exchange_rate":1e308}}`, wantErr: "Balance response not recognized"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.status == "" {
				tc.status = `{"success":true,"data":{"quota_per_unit":1000000}}`
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/usage/token/":
					assert.Equal(t, "Bearer sk-upstream", r.Header.Get("Authorization"))
					_, _ = w.Write([]byte(tc.usage))
				case "/api/status":
					assert.Empty(t, r.Header.Get("Authorization"), "the key is not sent to the public status endpoint")
					_, _ = w.Write([]byte(tc.status))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			baseURL := server.URL + "/"
			channel := &model.Channel{Type: constant.ChannelTypeNewAPI, BaseURL: &baseURL, Key: "sk-upstream", Name: "new-api-upstream"}
			channel.Balance, channel.BalanceUpdatedTime = 9, 123
			channel.SetOtherInfo(map[string]any{"balance_detail": map[string]any{"amount": 9, "currency": "USD"}})
			require.NoError(t, model.DB.Create(channel).Error)

			response, raw := callChannelAPI(t, UpdateChannelBalance, http.MethodGet, "/api/channel/update_balance", "", idParam(channel.Id))
			stored := storedGapsChannel(t, channel.Id)
			detail := stored.GetBalanceDetail()
			require.NotNil(t, detail)
			require.NotNil(t, detail.Amount)
			if tc.wantErr != "" {
				require.False(t, response.Success, raw)
				assert.Contains(t, response.Message, tc.wantErr)
				assert.Equal(t, 9.0, *detail.Amount)
				assert.Equal(t, 9.0, stored.Balance)
				assert.EqualValues(t, 123, stored.BalanceUpdatedTime)
				return
			}
			require.True(t, response.Success, raw)
			var result struct {
				Balance float64                     `json:"balance"`
				Detail  *model.ChannelBalanceDetail `json:"balance_detail"`
			}
			require.NoError(t, common.UnmarshalJsonStr(raw, &result))
			assert.InDelta(t, tc.want, result.Balance, 1e-9)
			assert.InDelta(t, tc.want, stored.Balance, 1e-9)
			assert.Equal(t, detail, result.Detail)
			assert.Greater(t, stored.BalanceUpdatedTime, int64(123))
			if tc.cny != nil {
				assert.Equal(t, "CNY", detail.Currency)
				assert.InDelta(t, *tc.cny, *detail.Amount, 1e-9)
			} else {
				assert.Equal(t, "USD", detail.Currency)
				assert.InDelta(t, tc.want, *detail.Amount, 1e-9)
			}
		})
	}
}

func TestAIandChannelBalance(t *testing.T) {
	db, dialect := openTaskDialectDatabase(t, &model.Channel{}, &model.Ability{}, &model.User{})
	oldDB, oldDialect, oldCache := model.DB, common.MainDatabaseType(), common.MemoryCacheEnabled
	model.DB, common.MemoryCacheEnabled = db, false
	common.SetMainDatabaseType(dialect)
	t.Cleanup(func() {
		model.DB, common.MemoryCacheEnabled = oldDB, oldCache
		common.SetMainDatabaseType(oldDialect)
	})

	const testKey = "sk-test-organization"
	t.Run("AIand base URL for stored channels", func(t *testing.T) {
		channel := &model.Channel{Type: constant.ChannelTypeAIand, Key: testKey}
		require.NoError(t, db.Create(channel).Error)
		for _, tc := range []struct {
			value *string
			want  string
		}{
			{nil, "https://api.aiand.com"},
			{common.GetPointer(""), "https://api.aiand.com"},
			{common.GetPointer("https://gateway.example.com"), "https://gateway.example.com"},
		} {
			require.NoError(t, db.Model(channel).UpdateColumn("base_url", tc.value).Error)
			stored, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			assert.Equal(t, tc.want, stored.GetBaseURL())
		}
	})

	for _, tc := range []struct {
		name, body, currency string
		status               int
		amount, previousUSD  float64
	}{
		{name: "USD", body: `{"balance":"42.75123456","currency":"usd"}`, currency: "USD", amount: 42.75123456},
		{name: "JPY with funds", body: `{"balance":"1250.25","currency":"jpy"}`, currency: "JPY", amount: 1250.25},
		{name: "JPY exhausted", body: `{"balance":"0.00000000","currency":"jpy"}`, currency: "JPY", previousUSD: 9},
		{name: "overdrawn USD", body: `{"balance":"-0.125","currency":"usd"}`, currency: "USD", amount: -0.125},
		{name: "restricted key", status: http.StatusForbidden, body: `{"error":{"code":"api_not_allowed_by_api_key"}}`, previousUSD: 9},
		{name: "missing balance", body: `{"currency":"usd"}`, previousUSD: 9},
		{name: "nonfinite balance", body: `{"balance":"NaN","currency":"usd"}`, previousUSD: 9},
		{name: "unexpected currency", body: `{"balance":"1","currency":"eur"}`, previousUSD: 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "/billing/balance", r.URL.RequestURI())
				assert.Equal(t, "Bearer "+testKey, r.Header.Get("Authorization"))
				w.Header().Set("Content-Type", "application/json")
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(upstream.Close)

			baseURL := upstream.URL + "/"
			autoBan := 1
			channel := &model.Channel{Type: constant.ChannelTypeAIand, Name: "aiand-test", Key: testKey, BaseURL: &baseURL,
				Status: common.ChannelStatusEnabled, AutoBan: &autoBan, Balance: tc.previousUSD, BalanceUpdatedTime: 123}
			channel.SetOtherInfo(map[string]any{"balance_detail": map[string]any{"amount": tc.previousUSD, "currency": "USD"}})
			require.NoError(t, db.Create(channel).Error)
			response, raw := callChannelAPI(t, UpdateChannelBalance, http.MethodGet, "/api/channel/update_balance", "", idParam(channel.Id))
			stored, err := model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			detail := stored.GetBalanceDetail()
			require.NotNil(t, detail)
			require.NotNil(t, detail.Amount)

			if tc.currency == "" {
				require.False(t, response.Success, raw)
				if tc.status == http.StatusForbidden {
					assert.Contains(t, response.Message, "403")
					fresh := &model.Channel{Type: constant.ChannelTypeAIand, Key: testKey, BaseURL: &baseURL, Status: common.ChannelStatusEnabled, AutoBan: &autoBan}
					require.NoError(t, db.Create(fresh).Error)
					updateBalanceInRun(fresh)
					fresh, err = model.GetChannelById(fresh.Id, true)
					require.NoError(t, err)
					firstFailure := fresh.GetBalanceDetail()
					require.NotNil(t, firstFailure)
					assert.Contains(t, firstFailure.Error, "403")
					assert.Nil(t, firstFailure.Amount)
					assert.Zero(t, fresh.BalanceUpdatedTime)
					assert.Equal(t, common.ChannelStatusEnabled, fresh.Status)
				}
				assert.NotEmpty(t, detail.Error)
				assert.Equal(t, "USD", detail.Currency)
				assert.Equal(t, tc.previousUSD, *detail.Amount)
				assert.Equal(t, tc.previousUSD, stored.Balance)
				assert.EqualValues(t, 123, stored.BalanceUpdatedTime)
				return
			}

			require.True(t, response.Success, raw)
			var result struct {
				Detail *model.ChannelBalanceDetail `json:"balance_detail"`
			}
			require.NoError(t, common.UnmarshalJsonStr(raw, &result))
			assert.Equal(t, detail, result.Detail)
			assert.Equal(t, tc.currency, detail.Currency)
			assert.Equal(t, tc.amount, *detail.Amount)
			assert.Greater(t, stored.BalanceUpdatedTime, int64(123))
			if tc.currency == "USD" {
				assert.Equal(t, tc.amount, stored.Balance)
				return
			}
			assert.Equal(t, tc.previousUSD, stored.Balance)
			updateBalanceInRun(stored)
			stored, err = model.GetChannelById(channel.Id, true)
			require.NoError(t, err)
			wantStatus := common.ChannelStatusEnabled
			if tc.amount == 0 {
				wantStatus = common.ChannelStatusAutoDisabled
			}
			assert.Equal(t, wantStatus, stored.Status, "automatic disabling uses the JPY balance")
		})
	}

	t.Run("another OpenAI compatible upstream keeps its billing endpoints", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/dashboard/billing/subscription":
				_, _ = w.Write([]byte(`{"hard_limit_usd":10}`))
			case "/v1/dashboard/billing/usage":
				_, _ = w.Write([]byte(`{"total_usage":125}`))
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(upstream.Close)
		channel := &model.Channel{Type: constant.ChannelTypeOpenAI, Key: testKey, BaseURL: &upstream.URL}
		require.NoError(t, db.Create(channel).Error)
		result, err := updateChannelBalance(channel)
		require.NoError(t, err)
		assert.Equal(t, 8.75, result.Balance)
	})
}

func TestChannelPlatformBalance(t *testing.T) {
	db, dialect := openTaskDialectDatabase(t, &model.Channel{}, &model.Option{})
	oldDB, oldDialect, oldTransport, oldRate := model.DB, common.MainDatabaseType(), walletTransport, operation_setting.USDExchangeRate
	model.DB, operation_setting.USDExchangeRate = db, 7.3
	common.SetMainDatabaseType(dialect)
	t.Cleanup(func() {
		model.DB, walletTransport, operation_setting.USDExchangeRate = oldDB, oldTransport, oldRate
		common.SetMainDatabaseType(oldDialect)
	})
	const base = "https://tntapi.com"
	a := &model.Channel{Type: constant.ChannelTypeOpenAI, BaseURL: common.GetPointer(base + "/"), Key: "test-a"}
	b := &model.Channel{Type: constant.ChannelTypeGemini, BaseURL: common.GetPointer(base), Key: "test-b"}
	k := &model.Channel{Type: constant.ChannelTypeAnthropic, BaseURL: common.GetPointer("https://kumoapi.com"), Key: "test-k"}
	override := &model.Channel{Type: constant.ChannelTypeAnthropic, BaseURL: common.GetPointer(base)}
	for _, ch := range []*model.Channel{a, b, k, override} {
		require.NoError(t, db.Create(ch).Error)
	}
	require.NoError(t, db.Table(db.NamingStrategy.TableName("Channel")).Where("id = ?", override.Id).Update("balance_wallet_id", 42).Error)
	body := `{"remaining":"12.5","balance":88}`
	var requests []string
	walletTransport = func(r *http.Request) (*http.Response, error) {
		requests = append(requests, r.URL.String()+" "+r.Header.Get("Authorization"))
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	for _, ch := range []*model.Channel{a, b, k} {
		res, err := updateChannelBalance(ch)
		require.NoError(t, err)
		require.NotNil(t, res.Detail)
		require.NotNil(t, res.Detail.Amount)
		assert.Equal(t, 12.5, *res.Detail.Amount)
		assert.Equal(t, "CNY", res.Detail.Currency)
		assert.InDelta(t, 12.5/7.3, res.Balance, 1e-9)
	}
	assert.Equal(t, []string{base + "/v1/usage Bearer test-a", base + "/v1/usage Bearer test-b", "https://kumoapi.com/v1/usage Bearer test-k"}, requests)
	requests = nil
	response, raw := callChannelAPI(t, GetPlatformBalance, "GET", "/", "", idParam(a.Id))
	require.True(t, response.Success, raw)
	assert.NotContains(t, raw, "test-a")
	var group struct {
		Members []int       `json:"members"`
		Config  walletInput `json:"config"`
	}
	require.NoError(t, common.Unmarshal(response.Data, &group))
	assert.ElementsMatch(t, []int{a.Id, b.Id}, group.Members)
	assert.Equal(t, "usage", group.Config.Mode)
	const custom = `{"origin":"https://tntapi.com","mode":"custom","currency":"credits_to_cny","credits_per_cny":10,"auth":"bearer","url":"https://tntapi.com/funds","field":"data.left"}`
	for _, bad := range []string{strings.Replace(custom, ".com/funds", ".com.invalid/funds", 1), strings.Replace(custom, "/funds", "/funds?secret=x", 1), strings.Replace(custom, "tntapi", "other", 1)} {
		response, raw = callChannelAPI(t, SavePlatformBalance, "PUT", "/", bad, idParam(a.Id))
		assert.False(t, response.Success, raw)
	}
	assert.Empty(t, requests)
	body = `{"data":{"left":730}}`
	response, raw = callChannelAPI(t, SavePlatformBalance, "PUT", "/", custom, idParam(a.Id))
	require.True(t, response.Success, raw)
	options, err := model.AllOption()
	require.NoError(t, err)
	assert.Empty(t, options)
	var saved model.Option
	require.NoError(t, db.First(&saved).Error)
	require.Error(t, model.UpdateOption(saved.Key, "{}"))
	require.Error(t, model.UpdateOptionsBulk(map[string]string{saved.Key: "{}"}))
	response, raw = callChannelAPI(t, SavePlatformBalance, "PUT", "/", custom, idParam(b.Id))
	assert.False(t, response.Success, raw)
	newChannel := &model.Channel{Type: constant.ChannelTypeAnthropic, BaseURL: common.GetPointer(base), Key: "test-new"}
	require.NoError(t, db.Create(newChannel).Error)
	res, err := updateChannelBalance(newChannel)
	require.NoError(t, err)
	require.NotNil(t, res.Detail)
	require.NotNil(t, res.Detail.Amount)
	assert.Equal(t, 73., *res.Detail.Amount)
	assert.Equal(t, "CNY", res.Detail.Currency)
	assert.Equal(t, 10., res.Balance)
	assert.Equal(t, []string{base + "/funds Bearer test-a", base + "/funds Bearer test-new"}, requests)
	body = `{"success":false,"data":{"left":0}}`
	_, err = updateChannelBalance(newChannel)
	require.Error(t, err)
	assert.Equal(t, 10., storedGapsChannel(t, newChannel.Id).Balance)
	response, raw = callChannelAPI(t, GetPlatformBalance, "GET", "/", "", idParam(b.Id))
	require.True(t, response.Success, raw)
	require.NoError(t, common.Unmarshal(response.Data, &group))
	require.NotEmpty(t, group.Config.Revision)
	require.NotNil(t, group.Config.CreditsPerCNY)
	assert.Equal(t, 10.0, *group.Config.CreditsPerCNY)
	reset := `{"origin":"https://tntapi.com","mode":"default","revision":"` + group.Config.Revision + `"}`
	response, raw = callChannelAPI(t, SavePlatformBalance, "PUT", "/", reset, idParam(b.Id))
	require.True(t, response.Success, raw)
	body = `{"remaining":9}`
	res, err = updateChannelBalance(b)
	require.NoError(t, err)
	assert.InDelta(t, 9./7.3, res.Balance, 1e-9)
	usdChannel := &model.Channel{Type: constant.ChannelTypeGemini, BaseURL: common.GetPointer("https://dollars.example.org"), Key: "test-usd"}
	require.NoError(t, db.Create(usdChannel).Error)
	const usd = `{"origin":"https://dollars.example.org","mode":"usage","currency":"USD"}`
	response, raw = callChannelAPI(t, SavePlatformBalance, "PUT", "/", usd, idParam(usdChannel.Id))
	require.True(t, response.Success, raw)
	res, err = updateChannelBalance(usdChannel)
	require.NoError(t, err)
	require.NotNil(t, res.Detail)
	assert.Equal(t, "USD", res.Detail.Currency)
	assert.Equal(t, 9., res.Balance)
	for _, rawURL := range []string{base + ".example.org", base + "/tenant", "http://tntapi.com", "https://user@tntapi.com"} {
		k.BaseURL = &rawURL
		_, err = updateChannelBalance(k)
		require.ErrorContains(t, err, "Not implemented yet")
	}
}

func TestChannelPlatformPages(t *testing.T) {
	db, dialect := openTaskDialectDatabase(t, &model.Channel{})
	oldDB, oldDialect := model.DB, common.MainDatabaseType()
	model.DB = db
	common.SetMainDatabaseType(dialect)
	t.Cleanup(func() { model.DB = oldDB; common.SetMainDatabaseType(oldDialect) })
	for i, base := range []string{"https://alpha.example.org/", "https://alpha.example.org/tenant", "https://beta.example.org", "https://ALPHA.example.org:443", ""} {
		status := common.ChannelStatusEnabled
		if i == 0 {
			status = common.ChannelStatusManuallyDisabled
		}
		ch := &model.Channel{Type: constant.ChannelTypeOpenAI, Name: "Example", BaseURL: &base, Models: "model-a", Key: "must-not-leak", Status: status}
		require.NoError(t, db.Create(ch).Error)
	}
	for _, tc := range []struct {
		args   string
		total  int
		ids    []int
		origin string
	}{
		{"p=1", 3, []int{1, 4}, "https://alpha.example.org"},
		{"p=2", 3, []int{3}, "https://beta.example.org"},
		{"p=3", 3, []int{2, 5}, ""},
		{"p=4", 3, []int{}, ""},
		{"p=1&status=enabled", 3, []int{3}, "https://beta.example.org"},
		{"p=3&status=enabled", 3, []int{2, 5}, ""},
		{"p=1&status=disabled", 1, []int{1}, "https://alpha.example.org"},
	} {
		res, raw := callChannelAPI(t, GetAllChannels, "GET", "/?platform_mode=true&sort_by=id&sort_order=asc&page_size=1&"+tc.args, "")
		require.True(t, res.Success, raw)
		assert.NotContains(t, raw, "must-not-leak")
		var page struct {
			Total int
			Items []struct {
				ID     int
				Origin string `json:"platform_origin"`
			}
		}
		require.NoError(t, common.Unmarshal(res.Data, &page))
		assert.Equal(t, tc.total, page.Total, tc.args)
		ids := []int{}
		for _, ch := range page.Items {
			ids = append(ids, ch.ID)
			assert.Equal(t, tc.origin, ch.Origin)
		}
		assert.Equal(t, tc.ids, ids, tc.args)
	}
}
