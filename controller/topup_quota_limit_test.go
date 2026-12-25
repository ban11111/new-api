package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestUnifiedCNYTopUp(t *testing.T) {
	oldPolicy := common.CurrentLinePricing()
	oldRate, oldUnit := operation_setting.USDExchangeRate, common.QuotaPerUnit
	t.Cleanup(func() {
		common.PublishLinePricing(oldPolicy)
		operation_setting.USDExchangeRate, common.QuotaPerUnit = oldRate, oldUnit
	})
	operation_setting.USDExchangeRate, common.QuotaPerUnit = 7.3, 500000
	levels := make([]common.VIPLevel, 11)
	for i := range levels {
		levels[i] = common.VIPLevel{Threshold: decimal.NewFromInt(int64(i)*250000000).DivRound(decimal.NewFromInt(73), 0).IntPart(), BonusBPS: int64(i) * 250}
	}
	common.PublishLinePricing(&common.LinePricing{Enabled: true, BonusEnabled: true, Levels: levels})
	assert.Equal(t, "CNY", operation_setting.GetQuotaDisplayType())
	assert.Equal(t, 50.0, getPayMoney(50, "default"))
	principal, err := getTopUpQuota(50)
	require.NoError(t, err)
	assert.Equal(t, 3424658, principal)
	previous, err := getTopUpQuota(80)
	require.NoError(t, err)
	quote, err := model.CurrentVIPRules().Quote(int64(previous), principal)
	require.NoError(t, err)
	assert.Equal(t, 2, quote.Level)
	assert.Equal(t, 171233, quote.Bonus)
	assert.InDelta(t, 52.5, float64(quote.Total)*7.3/500000, 0.00002)
	one, err := getTopUpQuota(1)
	require.NoError(t, err)
	rest, err := getTopUpQuota(49)
	require.NoError(t, err)
	split, err := model.CurrentVIPRules().Quote(int64(one), rest)
	require.NoError(t, err)
	assert.Equal(t, 1, split.Level)
	assert.Equal(t, int64(10), stripeQuantity(73))
	assert.Zero(t, stripeQuantity(50))
	operation_setting.USDExchangeRate = 0
	_, err = getTopUpQuota(50)
	require.Error(t, err)
}

func TestTopUpQuotaValidation(t *testing.T) {
	oldQuotaPerUnit := common.QuotaPerUnit
	oldDisplayType := operation_setting.GetGeneralSetting().QuotaDisplayType
	common.QuotaPerUnit = 500000
	t.Cleanup(func() {
		common.QuotaPerUnit = oldQuotaPerUnit
		operation_setting.GetGeneralSetting().QuotaDisplayType = oldDisplayType
	})

	testCases := []struct {
		name        string
		displayType string
		amount      int64
		wantQuota   int
		wantErr     bool
	}{
		{
			name:        "currency amount below limit",
			displayType: operation_setting.QuotaDisplayTypeUSD,
			amount:      4294,
			wantQuota:   2_147_000_000,
		},
		{
			name:        "currency amount above limit",
			displayType: operation_setting.QuotaDisplayTypeUSD,
			amount:      4295,
			wantQuota:   2_147_500_000,
		},
		{
			name:        "token amount preserves settlement truncation",
			displayType: operation_setting.QuotaDisplayTypeTokens,
			amount:      2_147_500_000,
			wantQuota:   2_147_500_000,
		},
		{
			name:        "token amount above legacy int32 range",
			displayType: operation_setting.QuotaDisplayTypeTokens,
			amount:      4_294_500_000,
			wantQuota:   4_294_500_000,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			operation_setting.GetGeneralSetting().QuotaDisplayType = tc.displayType
			quota, err := getTopUpQuota(tc.amount)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantQuota, quota)
		})
	}
}

func TestValidateTopUpQuotaReturnsMaximumAmount(t *testing.T) {
	oldQuotaPerUnit := common.QuotaPerUnit
	oldDisplayType := operation_setting.GetGeneralSetting().QuotaDisplayType
	common.QuotaPerUnit = 500000
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	t.Cleanup(func() {
		common.QuotaPerUnit = oldQuotaPerUnit
		operation_setting.GetGeneralSetting().QuotaDisplayType = oldDisplayType
	})

	maxAmount := decimal.NewFromInt(common.MaxWalletQuota).
		Div(decimal.NewFromFloat(common.QuotaPerUnit)).
		Floor().IntPart()

	_, err := validateTopUpQuota(maxAmount)
	require.NoError(t, err)
	_, err = validateTopUpQuota(maxAmount + 1)
	require.EqualError(t, err, fmt.Sprintf("Top-up amount cannot exceed %d", maxAmount))
}

func TestRequestAmountRejectsTopUpThatCannotBeSettled(t *testing.T) {
	oldQuotaPerUnit := common.QuotaPerUnit
	oldDisplayType := operation_setting.GetGeneralSetting().QuotaDisplayType
	common.QuotaPerUnit = 500000
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	t.Cleanup(func() {
		common.QuotaPerUnit = oldQuotaPerUnit
		operation_setting.GetGeneralSetting().QuotaDisplayType = oldDisplayType
	})

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	maxAmount := decimal.NewFromInt(common.MaxWalletQuota).
		Div(decimal.NewFromFloat(common.QuotaPerUnit)).
		Floor().IntPart()
	ctx.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/user/amount",
		strings.NewReader(fmt.Sprintf(`{"amount":%d}`, maxAmount+1)),
	)
	ctx.Request.Header.Set("Content-Type", "application/json")

	RequestAmount(ctx)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, fmt.Sprintf(`{"message":"error","data":"Top-up amount cannot exceed %d","message_key":"Top-up amount cannot exceed {{max}}","message_params":{"max":%d}}`, maxAmount, maxAmount), recorder.Body.String())
}

func TestRequestAmountRejectsTopUpThatWouldOverflowWallet(t *testing.T) {
	oldQuotaPerUnit := common.QuotaPerUnit
	oldDisplayType := operation_setting.GetGeneralSetting().QuotaDisplayType
	oldDB := model.DB
	common.QuotaPerUnit = 500000
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	model.DB = db
	t.Cleanup(func() {
		common.QuotaPerUnit = oldQuotaPerUnit
		operation_setting.GetGeneralSetting().QuotaDisplayType = oldDisplayType
		model.DB = oldDB
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			require.NoError(t, sqlDB.Close())
		}
	})

	require.NoError(t, model.DB.Create(&model.User{
		Id:       42,
		Username: "topup_capacity_user",
		Quota:    common.MaxWalletQuota - 100_000,
		Status:   common.UserStatusEnabled,
	}).Error)

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Set("id", 42)
	ctx.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/user/amount",
		strings.NewReader(`{"amount":1}`),
	)
	ctx.Request.Header.Set("Content-Type", "application/json")

	RequestAmount(ctx)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"message":"error","data":"Top-up quota limit exceeded","message_key":"Top-up quota limit exceeded"}`, recorder.Body.String())
}

func TestValidateCreditedQuotaRejectsOverflow(t *testing.T) {
	_, err := validateCreditedQuota(decimal.NewFromInt(int64(common.MaxWalletQuota / 2)))
	require.NoError(t, err)
	_, err = validateCreditedQuota(decimal.Zero)
	require.EqualError(t, err, "Top-up quota must be greater than 0")
	_, err = validateCreditedQuota(decimal.NewFromInt(common.MaxWalletQuota + 1))
	require.EqualError(
		t,
		err,
		"Top-up quota exceeds the range the system can represent",
	)
}

func TestStripeCreditedQuotaIncludesGroupRatio(t *testing.T) {
	oldQuotaPerUnit := common.QuotaPerUnit
	oldTopupGroupRatio := common.TopupGroupRatio2JSONString()
	common.QuotaPerUnit = 500000
	require.NoError(t, common.UpdateTopupGroupRatioByJSONString(`{"vip":2}`))
	t.Cleanup(func() {
		common.QuotaPerUnit = oldQuotaPerUnit
		require.NoError(t, common.UpdateTopupGroupRatioByJSONString(oldTopupGroupRatio))
	})

	_, err := validateCreditedQuota(getStripeCreditedQuota(2147, "vip"))
	require.NoError(t, err)
	_, err = validateCreditedQuota(getStripeCreditedQuota(2148, "vip"))
	require.NoError(t, err)
	_, err = validateCreditedQuota(getStripeCreditedQuota(int64(common.MaxWalletQuota), "vip"))
	require.Error(t, err)

	require.NoError(t, common.UpdateTopupGroupRatioByJSONString(`{"free":0}`))
	assert.True(t, decimal.NewFromInt(500000).Equal(getStripeCreditedQuota(1, "free")))
}

func TestTopUpHistoryOwners(t *testing.T) {
	forEachPaymentDatabase(t, []any{&model.User{}, &model.TopUp{}, &model.WalletInvoice{}, &model.InvoiceNameRequest{}, &model.InvoiceVerificationRequest{}}, func(t *testing.T, db *gorm.DB) {
		users := []model.User{{Username: "alice", AffCode: "a"}, {Username: "bob_999", AffCode: "b"}}
		require.NoError(t, db.Create(&users).Error)
		now := common.GetTimestamp()
		orders := []model.TopUp{
			{TradeNo: "order-a", UserId: users[0].Id, CreateTime: now},
			{TradeNo: "order-b", UserId: users[1].Id, CreateTime: now},
			{TradeNo: "order-old", UserId: 999, CreateTime: now},
		}
		require.NoError(t, db.Create(&orders).Error)
		for _, tc := range []struct {
			query         string
			handler       gin.HandlerFunc
			trades, names []string
		}{
			{"", GetAllTopUps, []string{"order-old", "order-b", "order-a"}, []string{"", "bob_999", "alice"}},
			{"?keyword=order-b", GetAllTopUps, []string{"order-b"}, []string{"bob_999"}},
			{"?keyword=+LIc+", GetAllTopUps, []string{"order-a"}, []string{"alice"}},
			{fmt.Sprintf("?keyword=%d", users[1].Id), GetAllTopUps, []string{"order-b"}, []string{"bob_999"}},
			{"?keyword=999", GetAllTopUps, []string{"order-old"}, []string{""}},
			{"?keyword=b_9", GetAllTopUps, []string{"order-b"}, []string{"bob_999"}},
			{"?keyword=a_i", GetAllTopUps, nil, nil},
			{"?keyword=order-%25", GetAllTopUps, []string{"order-old", "order-b", "order-a"}, []string{"", "bob_999", "alice"}},
			{"?keyword=alice", GetUserTopUps, nil, nil},
			{"?page_size=5", GetUserTopUps, []string{"order-a"}, []string{""}},
		} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Set("id", users[0].Id)
			c.Request = httptest.NewRequest(http.MethodGet, "/"+tc.query, nil)
			tc.handler(c)
			var response struct {
				Success bool
				Data    struct {
					Total int
					Items []struct {
						TradeNo  string `json:"trade_no"`
						Username string
					}
				}
			}
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
			require.True(t, response.Success)
			assert.Equal(t, len(tc.trades), response.Data.Total)
			require.Len(t, response.Data.Items, len(tc.trades))
			for i, item := range response.Data.Items {
				assert.Equal(t, tc.trades[i], item.TradeNo)
				assert.Equal(t, tc.names[i], item.Username)
			}
		}
	})
}

func TestSelfTopUpSearchUsesMaskedOrderNumber(t *testing.T) {
	forEachPaymentDatabase(t, []any{&model.TopUp{}}, func(t *testing.T, db *gorm.DB) {
		order := model.TopUp{UserId: 837291, TradeNo: "USR837291NOabc", CreateTime: common.GetTimestamp()}
		require.NoError(t, db.Create(&order).Error)
		for _, tc := range []struct {
			keyword string
			count   int
		}{{"", 1}, {"USR***NOabc", 1}, {"%837291%", 0}} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Set("id", order.UserId)
			c.Request = httptest.NewRequest(http.MethodGet, "/?keyword="+url.QueryEscape(tc.keyword), nil)
			GetUserTopUps(c)
			var result struct {
				Success bool
				Data    struct {
					Items []model.TopUp
					Total int
				}
			}
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
			require.True(t, result.Success)
			require.Len(t, result.Data.Items, tc.count)
			assert.Equal(t, tc.count, result.Data.Total)
			for _, item := range result.Data.Items {
				assert.Zero(t, item.UserId)
				assert.Equal(t, "USR***NOabc", item.TradeNo)
			}
		}
	})
}

func TestAdminTopUpFilters(t *testing.T) {
	old := common.CurrentLinePricing()
	t.Cleanup(func() { common.PublishLinePricing(old) })
	common.PublishLinePricing(&common.LinePricing{Enabled: true})
	forEachPaymentDatabase(t, []any{&model.User{}, &model.TopUp{}, &model.WalletInvoice{}, &model.InvoiceNameRequest{}, &model.InvoiceVerificationRequest{}}, func(t *testing.T, db *gorm.DB) {
		user := model.User{Username: "alice", AffCode: "a"}
		require.NoError(t, db.Create(&user).Error)
		orders := []model.TopUp{
			{TradeNo: "a", UserId: user.Id, Status: "success", CreateTime: 100, CompleteTime: 300, Money: 2, VIPSnapshot: `{"payment_cny":"14.20"}`},
			{TradeNo: "b", UserId: user.Id, Status: "success", CreateTime: 200, Money: 10.01, BonusQuota: 500},
			{TradeNo: "c", UserId: user.Id, Status: "pending", CreateTime: 150, Money: 90},
			{TradeNo: "d", UserId: user.Id, Status: "sandbox_success", CreateTime: 160, Money: 80},
			{TradeNo: "e", UserId: user.Id, Status: "success", CreateTime: 201, Money: 1},
			{TradeNo: "f", UserId: 999, Status: "failed", CreateTime: 150, Money: 20},
		}
		require.NoError(t, db.Create(&orders).Error)
		for _, tc := range []struct {
			query         string
			count         int
			amount, first string
		}{
			{"page_size=1&p=2", 6, "25.21", "e"},
			{"keyword=ali&start_timestamp=100&end_timestamp=200&page_size=1", 4, "24.21", "d"},
			{fmt.Sprintf("keyword=%d&status=success&end_timestamp=200", user.Id), 2, "24.21", "b"},
			{"start_timestamp=200&status=success", 2, "11.01", "e"},
			{"status=pending", 1, "0.00", "c"},
			{"status=sandbox_success", 1, "0.00", "d"},
			{"keyword=f&status=success", 0, "0.00", ""},
			{"status=expired", 0, "0.00", ""},
			{"start_timestamp=201&end_timestamp=200", 0, "", ""},
			{"end_timestamp=x", 0, "", ""},
			{"status=unknown", 0, "", ""},
		} {
			t.Run(tc.query, func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodGet, "/?"+tc.query, nil)
				GetAllTopUps(c)
				var response struct {
					Success bool
					Data    struct {
						Total            int
						SuccessfulAmount string `json:"successful_amount"`
						Items            []model.TopUp
					}
				}
				require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
				require.Equal(t, tc.amount != "", response.Success, rec.Body.String())
				assert.Equal(t, tc.count, response.Data.Total)
				assert.Equal(t, tc.amount, response.Data.SuccessfulAmount)
				if tc.first != "" {
					require.NotEmpty(t, response.Data.Items)
					assert.Equal(t, tc.first, response.Data.Items[0].TradeNo)
				} else {
					assert.Empty(t, response.Data.Items)
				}
			})
		}
	})
}
