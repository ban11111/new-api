package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func insertUserForPaymentGuardTest(t *testing.T, id int, quota int) *User {
	t.Helper()
	user := &User{
		Id:       id,
		Username: "payment_guard_user",
		Status:   common.UserStatusEnabled,
		Quota:    quota,
	}
	require.NoError(t, DB.Create(user).Error)
	return user
}

func insertSubscriptionPlanForPaymentGuardTest(t *testing.T, id int) *SubscriptionPlan {
	t.Helper()
	plan := &SubscriptionPlan{
		Id:            id,
		Title:         "Guard Plan",
		PriceAmount:   9.99,
		Currency:      "USD",
		DurationUnit:  SubscriptionDurationMonth,
		DurationValue: 1,
		Enabled:       true,
		TotalAmount:   1000,
	}
	require.NoError(t, DB.Create(plan).Error)
	return plan
}

func insertSubscriptionOrderForPaymentGuardTest(t *testing.T, tradeNo string, userID int, planID int, paymentProvider string) {
	t.Helper()
	order := &SubscriptionOrder{
		UserId:          userID,
		PlanId:          planID,
		Money:           9.99,
		TradeNo:         tradeNo,
		PaymentMethod:   paymentProvider,
		PaymentProvider: paymentProvider,
		Status:          common.TopUpStatusPending,
		CreateTime:      time.Now().Unix(),
	}
	require.NoError(t, order.Insert())
}

func insertTopUpForPaymentGuardTest(t *testing.T, tradeNo string, userID int, paymentProvider string) {
	t.Helper()
	topUp := &TopUp{
		UserId:          userID,
		Amount:          2,
		Money:           9.99,
		TradeNo:         tradeNo,
		PaymentMethod:   paymentProvider,
		PaymentProvider: paymentProvider,
		Status:          common.TopUpStatusPending,
		CreateTime:      time.Now().Unix(),
	}
	require.NoError(t, topUp.Insert())
}

func getTopUpStatusForPaymentGuardTest(t *testing.T, tradeNo string) string {
	t.Helper()
	topUp := GetTopUpByTradeNo(tradeNo)
	require.NotNil(t, topUp)
	return topUp.Status
}

func countUserSubscriptionsForPaymentGuardTest(t *testing.T, userID int) int64 {
	t.Helper()
	var count int64
	require.NoError(t, DB.Model(&UserSubscription{}).Where("user_id = ?", userID).Count(&count).Error)
	return count
}

func getUserQuotaForPaymentGuardTest(t *testing.T, userID int) int {
	t.Helper()
	var user User
	require.NoError(t, DB.Select("quota").Where("id = ?", userID).First(&user).Error)
	return user.Quota
}

func TestRechargeWaffoPancake_RejectsMismatchedPaymentMethod(t *testing.T) {
	truncateTables(t)

	insertUserForPaymentGuardTest(t, 101, 0)
	insertTopUpForPaymentGuardTest(t, "waffo-pancake-guard", 101, PaymentProviderStripe)

	err := RechargeWaffoPancake("waffo-pancake-guard")
	require.Error(t, err)

	topUp := GetTopUpByTradeNo("waffo-pancake-guard")
	require.NotNil(t, topUp)
	assert.Equal(t, common.TopUpStatusPending, topUp.Status)
	assert.Equal(t, 0, getUserQuotaForPaymentGuardTest(t, 101))
}

func TestUpdatePendingTopUpStatus_RejectsMismatchedPaymentProvider(t *testing.T) {
	testCases := []struct {
		name                    string
		tradeNo                 string
		storedPaymentProvider   string
		expectedPaymentProvider string
		targetStatus            string
	}{
		{
			name:                    "stripe expire",
			tradeNo:                 "stripe-expire-guard",
			storedPaymentProvider:   PaymentProviderCreem,
			expectedPaymentProvider: PaymentProviderStripe,
			targetStatus:            common.TopUpStatusExpired,
		},
		{
			name:                    "waffo failed",
			tradeNo:                 "waffo-failed-guard",
			storedPaymentProvider:   PaymentProviderStripe,
			expectedPaymentProvider: PaymentProviderWaffo,
			targetStatus:            common.TopUpStatusFailed,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			truncateTables(t)
			insertUserForPaymentGuardTest(t, 150, 0)
			insertTopUpForPaymentGuardTest(t, tc.tradeNo, 150, tc.storedPaymentProvider)

			err := UpdatePendingTopUpStatus(tc.tradeNo, tc.expectedPaymentProvider, tc.targetStatus)
			require.ErrorIs(t, err, ErrPaymentMethodMismatch)
			assert.Equal(t, common.TopUpStatusPending, getTopUpStatusForPaymentGuardTest(t, tc.tradeNo))
		})
	}
}

func TestCompleteSubscriptionOrder_RejectsMismatchedPaymentProvider(t *testing.T) {
	truncateTables(t)

	insertUserForPaymentGuardTest(t, 202, 0)
	plan := insertSubscriptionPlanForPaymentGuardTest(t, 301)
	insertSubscriptionOrderForPaymentGuardTest(t, "sub-guard-order", 202, plan.Id, PaymentProviderStripe)

	err := CompleteSubscriptionOrder("sub-guard-order", `{"provider":"epay"}`, PaymentProviderEpay, "alipay")
	require.ErrorIs(t, err, ErrPaymentMethodMismatch)

	order := GetSubscriptionOrderByTradeNo("sub-guard-order")
	require.NotNil(t, order)
	assert.Equal(t, common.TopUpStatusPending, order.Status)
	assert.Zero(t, countUserSubscriptionsForPaymentGuardTest(t, 202))

	topUp := GetTopUpByTradeNo("sub-guard-order")
	assert.Nil(t, topUp)
}

func TestExpireSubscriptionOrder_RejectsMismatchedPaymentProvider(t *testing.T) {
	truncateTables(t)

	insertUserForPaymentGuardTest(t, 303, 0)
	plan := insertSubscriptionPlanForPaymentGuardTest(t, 401)
	insertSubscriptionOrderForPaymentGuardTest(t, "sub-expire-guard", 303, plan.Id, PaymentProviderStripe)

	err := ExpireSubscriptionOrder("sub-expire-guard", PaymentProviderCreem)
	require.ErrorIs(t, err, ErrPaymentMethodMismatch)

	order := GetSubscriptionOrderByTradeNo("sub-expire-guard")
	require.NotNil(t, order)
	assert.Equal(t, common.TopUpStatusPending, order.Status)
}

func createEpayTestOrder(t *testing.T, userId int, tradeNo string, provider string, status string) TopUp {
	t.Helper()
	topUp := TopUp{
		UserId:          userId,
		Amount:          2,
		Money:           10.0,
		TradeNo:         tradeNo,
		PaymentMethod:   "alipay",
		PaymentProvider: provider,
		CreateTime:      common.GetTimestamp(),
		Status:          status,
	}
	require.NoError(t, DB.Create(&topUp).Error)
	return topUp
}

func TestRechargeEpayCreditsQuotaExactlyOnce(t *testing.T) {
	truncateTables(t)

	oldQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldQuotaPerUnit })

	user := insertUserForPaymentGuardTest(t, 501, 0)
	order := createEpayTestOrder(t, user.Id, "EPAYTESTONCE", PaymentProviderEpay, common.TopUpStatusPending)

	alreadyDone, err := RechargeEpay(order.TradeNo, "alipay", "127.0.0.1")
	require.NoError(t, err)
	assert.False(t, alreadyDone)
	assert.Equal(t, 2*500000, getUserQuotaForPaymentGuardTest(t, user.Id))

	reloaded := GetTopUpByTradeNo(order.TradeNo)
	require.NotNil(t, reloaded)
	assert.Equal(t, common.TopUpStatusSuccess, reloaded.Status)
	assert.NotZero(t, reloaded.CompleteTime)

	alreadyDone, err = RechargeEpay(order.TradeNo, "alipay", "127.0.0.1")
	require.NoError(t, err)
	assert.True(t, alreadyDone)
	assert.Equal(t, 2*500000, getUserQuotaForPaymentGuardTest(t, user.Id))
}

func TestRechargeEpayKeepsRedisAndDatabaseCreditInSync(t *testing.T) {
	truncateTables(t)
	useUserCacheMiniRedis(t)

	oldQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 5
	t.Cleanup(func() { common.QuotaPerUnit = oldQuotaPerUnit })

	user := insertUserForPaymentGuardTest(t, 502, 7)
	require.NoError(t, populateUserCache(*user))
	order := createEpayTestOrder(t, user.Id, "EPAYTESTREDISSYNC", PaymentProviderEpay, common.TopUpStatusPending)

	alreadyDone, err := RechargeEpay(order.TradeNo, "alipay", "127.0.0.1")
	require.NoError(t, err)
	assert.False(t, alreadyDone)
	assert.Equal(t, 17, getUserQuotaForPaymentGuardTest(t, user.Id))
	cached, err := cacheGetUserBase(user.Id)
	require.NoError(t, err)
	assert.Equal(t, 17, cached.Quota)

	alreadyDone, err = RechargeEpay(order.TradeNo, "alipay", "127.0.0.1")
	require.NoError(t, err)
	assert.True(t, alreadyDone)
	cached, err = cacheGetUserBase(user.Id)
	require.NoError(t, err)
	assert.Equal(t, 17, cached.Quota)
}

func TestRechargeEpayUpdatesPaymentMethodToActual(t *testing.T) {
	truncateTables(t)

	oldQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldQuotaPerUnit })

	user := insertUserForPaymentGuardTest(t, 503, 0)
	order := createEpayTestOrder(t, user.Id, "EPAYTESTMETHOD", PaymentProviderEpay, common.TopUpStatusPending)

	alreadyDone, err := RechargeEpay(order.TradeNo, "wxpay", "127.0.0.1")
	require.NoError(t, err)
	assert.False(t, alreadyDone)

	reloaded := GetTopUpByTradeNo(order.TradeNo)
	require.NotNil(t, reloaded)
	assert.Equal(t, "wxpay", reloaded.PaymentMethod)
	assert.Equal(t, 2*500000, getUserQuotaForPaymentGuardTest(t, user.Id))
}

func TestRechargeEpayRejectsForeignAndNonPendingOrders(t *testing.T) {
	truncateTables(t)

	oldQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldQuotaPerUnit })

	user := insertUserForPaymentGuardTest(t, 504, 7)

	t.Run("order from another payment provider", func(t *testing.T) {
		order := createEpayTestOrder(t, user.Id, "EPAYTESTSTRIPE", PaymentProviderStripe, common.TopUpStatusPending)
		_, err := RechargeEpay(order.TradeNo, "alipay", "127.0.0.1")
		assert.ErrorIs(t, err, ErrPaymentMethodMismatch)
		assert.Equal(t, 7, getUserQuotaForPaymentGuardTest(t, user.Id))
	})

	t.Run("order that is not pending", func(t *testing.T) {
		order := createEpayTestOrder(t, user.Id, "EPAYTESTEXPIRED", PaymentProviderEpay, common.TopUpStatusExpired)
		_, err := RechargeEpay(order.TradeNo, "alipay", "127.0.0.1")
		assert.ErrorIs(t, err, ErrTopUpStatusInvalid)
		assert.Equal(t, 7, getUserQuotaForPaymentGuardTest(t, user.Id))
	})

	t.Run("missing order", func(t *testing.T) {
		_, err := RechargeEpay("EPAYTESTMISSING", "alipay", "127.0.0.1")
		assert.ErrorIs(t, err, ErrTopUpNotFound)
	})
}

func TestRechargeEpayRejectsQuotaOverflowBeforeCompletingOrder(t *testing.T) {
	truncateTables(t)

	oldQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = float64(common.MaxWalletQuota + 1)
	t.Cleanup(func() { common.QuotaPerUnit = oldQuotaPerUnit })

	user := insertUserForPaymentGuardTest(t, 505, 3)
	order := createEpayTestOrder(t, user.Id, "EPAYTESTOVERFLOW", PaymentProviderEpay, common.TopUpStatusPending)

	_, err := RechargeEpay(order.TradeNo, "alipay", "127.0.0.1")
	require.Error(t, err)
	assert.Equal(t, 3, getUserQuotaForPaymentGuardTest(t, user.Id))
	assert.Equal(t, common.TopUpStatusPending, getTopUpStatusForPaymentGuardTest(t, order.TradeNo))
}

func TestRechargeEpayEnforcesFinalWalletQuotaLimit(t *testing.T) {
	oldQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = oldQuotaPerUnit })

	testCases := []struct {
		name         string
		currentQuota int
		wantErr      bool
		wantQuota    int
		wantStatus   string
	}{
		{
			name:         "allows exact highest representable wallet balance",
			currentQuota: common.MaxWalletQuota - 1_000_000,
			wantQuota:    common.MaxWalletQuota,
			wantStatus:   common.TopUpStatusSuccess,
		},
		{
			name:         "rejects balance above wallet quota domain",
			currentQuota: common.MaxWalletQuota - 999_999,
			wantErr:      true,
			wantQuota:    common.MaxWalletQuota - 999_999,
			wantStatus:   common.TopUpStatusPending,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			truncateTables(t)
			user := insertUserForPaymentGuardTest(t, 506, tc.currentQuota)
			order := createEpayTestOrder(t, user.Id, "EPAYTESTWALLETLIMIT", PaymentProviderEpay, common.TopUpStatusPending)

			_, err := RechargeEpay(order.TradeNo, "alipay", "127.0.0.1")
			if tc.wantErr {
				require.ErrorIs(t, err, ErrTopUpQuotaLimitExceeded)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.wantQuota, getUserQuotaForPaymentGuardTest(t, user.Id))
			assert.Equal(t, tc.wantStatus, getTopUpStatusForPaymentGuardTest(t, order.TradeNo))
		})
	}
}

func TestVIPTopUpUsesNewLevelAndFrozenRules(t *testing.T) {
	truncateTables(t)
	previous := common.CurrentLinePricing()
	t.Cleanup(func() { common.PublishLinePricing(previous) })
	levels := make([]common.VIPLevel, 11)
	for i := range levels {
		levels[i] = common.VIPLevel{Threshold: int64(i) * 25_000_000, BonusBPS: int64(i) * 250}
	}
	policy := &common.LinePricing{Enabled: true, BonusEnabled: true, Version: 7, Levels: levels}
	common.PublishLinePricing(policy)
	u := insertUserForPaymentGuardTest(t, 776, 0)
	order := TopUp{UserId: u.Id, Amount: 100, PaymentProvider: PaymentProviderEpay, TradeNo: "VIP-threshold", Status: common.TopUpStatusPending}
	require.NoError(t, order.Insert())
	common.PublishLinePricing(nil)
	_, err := RechargeEpay(order.TradeNo, "alipay", "")
	require.NoError(t, err)
	require.NoError(t, ManualCompleteTopUp(order.TradeNo, ""))
	paid := GetTopUpByTradeNo(order.TradeNo)
	require.NotNil(t, paid)
	assert.Equal(t, 2, paid.VIPLevel)
	assert.Equal(t, 2_500_000, paid.BonusQuota)
	require.NoError(t, DB.First(u, u.Id).Error)
	assert.Equal(t, 52_500_000, u.Quota)
	assert.Equal(t, int64(50_000_000), u.VIPPrincipal)
	assert.Equal(t, "default", u.Group)
	common.PublishLinePricing(policy)
	for _, tc := range []struct {
		provider string
		amount   int64
		money    float64
		pay      func(string) error
	}{
		{PaymentProviderStripe, 1, 1, func(id string) error { return Recharge(id, "", "") }},
		{PaymentProviderWaffo, 1, 1, func(id string) error { return RechargeWaffo(id, "") }},
		{PaymentProviderWaffoPancake, 1, 1, func(id string) error { return RechargeWaffoPancake(id) }},
		{PaymentProviderCreem, 500000, 1, func(id string) error { return RechargeCreem(id, "", "", "") }},
		{PaymentProviderCreem, 500000, 1, func(id string) error { return ManualCompleteTopUp(id, "") }},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			order := TopUp{UserId: u.Id, Amount: tc.amount, Money: tc.money, PaymentProvider: tc.provider, PaymentMethod: tc.provider, TradeNo: t.Name(), Status: common.TopUpStatusPending}
			require.NoError(t, order.Insert())
			require.NoError(t, tc.pay(order.TradeNo))
			saved := GetTopUpByTradeNo(order.TradeNo)
			require.NotNil(t, saved)
			assert.Equal(t, 500000, saved.PrincipalQuota)
			assert.Equal(t, 25000, saved.BonusQuota)
		})
	}
	q, err := CurrentVIPRules().Quote(0, 250000002)
	require.NoError(t, err)
	assert.Equal(t, 10, q.Level)
	assert.Equal(t, 62500001, q.Bonus)
	_, err = CurrentVIPRules().Quote(0, common.MaxWalletQuota)
	require.Error(t, err)
}

func TestPendingOrderKeepsQuotedPrincipal(t *testing.T) {
	truncateTables(t)
	user := insertUserForPaymentGuardTest(t, 780, 0)
	order := TopUp{UserId: user.Id, Amount: 2, PrincipalQuota: 700000, PaymentProvider: PaymentProviderEpay, TradeNo: "fixed-principal", Status: common.TopUpStatusPending}
	require.NoError(t, order.InsertWithRules(VIPRules{}))
	require.NoError(t, ManualCompleteTopUp(order.TradeNo, ""))
	done, err := RechargeEpay(order.TradeNo, "epay", "")
	require.NoError(t, err)
	assert.True(t, done)
	require.NoError(t, DB.First(user, user.Id).Error)
	assert.Equal(t, 700000, user.Quota)
	assert.Equal(t, int64(700000), user.VIPPrincipal)
}

func TestVIPBonusRollbackAndTierValidation(t *testing.T) {
	truncateTables(t)
	levels := make([]common.VIPLevel, 11)
	for i := range levels {
		levels[i] = common.VIPLevel{Threshold: int64(i) * 500000, BonusBPS: int64(i) * 100}
	}
	rules := VIPRules{Version: 9, Enabled: true, Levels: levels}
	user := insertUserForPaymentGuardTest(t, 779, common.MaxWalletQuota-500000)
	o := TopUp{UserId: user.Id, PaymentProvider: PaymentProviderEpay, TradeNo: "over-limit", Amount: 1, Status: common.TopUpStatusPending}
	require.NoError(t, o.InsertWithRules(rules))
	_, err := RechargeEpay(o.TradeNo, "alipay", "")
	require.ErrorIs(t, err, ErrTopUpQuotaLimitExceeded)
	saved := GetTopUpByTradeNo(o.TradeNo)
	require.NotNil(t, saved)
	assert.Equal(t, common.TopUpStatusPending, saved.Status)
	assert.Zero(t, saved.BonusQuota)
	require.NoError(t, DB.First(user, user.Id).Error)
	assert.Zero(t, user.VIPPrincipal)
	assert.Equal(t, int(common.MaxWalletQuota-500000), user.Quota)
	levels[2].Threshold = levels[1].Threshold
	_, err = rules.Quote(0, 500000)
	require.ErrorIs(t, err, ErrInvalidLinePricing)
	levels[2].Threshold = 1000000
	levels[2].BonusBPS = 99
	_, err = rules.Quote(0, 500000)
	require.ErrorIs(t, err, ErrInvalidLinePricing)
}

func TestVIPPreviewBackfillsOnlyWalletPrincipal(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&Option{}))
	old := common.CurrentLinePricing()
	t.Cleanup(func() {
		common.PublishLinePricing(old)
		DB.Where(commonKeyCol+" = ?", LinePricingOption).Delete(&Option{})
	})
	u := insertUserForPaymentGuardTest(t, 778, 456)
	for _, o := range []TopUp{
		{UserId: u.Id, Amount: 80, PaymentProvider: PaymentProviderEpay, TradeNo: "old", Status: common.TopUpStatusSuccess},
		{UserId: u.Id, Money: 150, TradeNo: "subscription", Status: common.TopUpStatusSuccess},
		{UserId: u.Id, Amount: 100, TradeNo: "unknown", Status: common.TopUpStatusSuccess},
		{UserId: u.Id, Amount: 1, PaymentProvider: PaymentProviderCreem, TradeNo: "ambiguous", Status: common.TopUpStatusSuccess},
		{UserId: 100088, Amount: 1, PaymentProvider: PaymentProviderEpay, TradeNo: "orphan", Status: common.TopUpStatusSuccess},
		{UserId: u.Id, PaymentProvider: PaymentProviderWaffo, TradeNo: "empty", Status: common.TopUpStatusSuccess},
	} {
		require.NoError(t, DB.Create(&o).Error)
	}
	for _, apply := range []bool{false, true, true} {
		draft := *common.CurrentLinePricing()
		draft.Enabled = true
		result, err := PreviewLinePricing(&draft, apply)
		require.NoError(t, err)
		assert.Len(t, result.Review, 4)
		assert.Equal(t, int64(40000000), result.Totals[u.Id])
		require.NoError(t, DB.First(u, u.Id).Error)
		assert.Equal(t, 456, u.Quota)
		if !apply {
			assert.Zero(t, u.VIPPrincipal)
		} else {
			assert.Equal(t, int64(40000000), u.VIPPrincipal)
		}
	}
	_, err := PreviewLinePricing(&common.LinePricing{}, true)
	require.ErrorIs(t, err, ErrModelPricingConflict)
}
