package controller

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/webhook"
	"gorm.io/gorm"
)

func TestStripeWebhookEnabledRequiresTopUpAndWebhookConfig(t *testing.T) {
	originalAPISecret := setting.StripeApiSecret
	originalWebhookSecret := setting.StripeWebhookSecret
	originalPriceID := setting.StripePriceId
	t.Cleanup(func() {
		setting.StripeApiSecret = originalAPISecret
		setting.StripeWebhookSecret = originalWebhookSecret
		setting.StripePriceId = originalPriceID
	})

	setting.StripeWebhookSecret = ""
	setting.StripeApiSecret = "sk_test_123"
	setting.StripePriceId = "price_123"
	require.False(t, isStripeWebhookEnabled())

	setting.StripeWebhookSecret = "whsec_test"
	require.True(t, isStripeWebhookEnabled())

	setting.StripePriceId = ""
	require.False(t, isStripeWebhookEnabled())
}

func TestTopUpInfoOnlyAdvertisesReadyPaymentMethods(t *testing.T) {
	originalAPISecret := setting.StripeApiSecret
	originalWebhookSecret := setting.StripeWebhookSecret
	originalPriceID := setting.StripePriceId
	originalEpayAddress := operation_setting.PayAddress
	originalMethods := operation_setting.PayMethods
	t.Cleanup(func() {
		setting.StripeApiSecret = originalAPISecret
		setting.StripeWebhookSecret = originalWebhookSecret
		setting.StripePriceId = originalPriceID
		operation_setting.PayAddress = originalEpayAddress
		operation_setting.PayMethods = originalMethods
	})
	setting.StripeApiSecret = "sk_test_fixture"
	setting.StripeWebhookSecret = "whsec_fixture"
	setting.StripePriceId = "price_fixture"
	operation_setting.PayAddress = ""
	operation_setting.PayMethods = []map[string]string{
		{"type": "alipay", "name": "Alipay"},
		{"type": model.PaymentMethodStripe, "name": "Card"},
	}

	router := gin.New()
	router.GET("/topup/info", GetTopUpInfo)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/topup/info", nil))
	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Epay       bool                `json:"enable_online_topup"`
			Stripe     bool                `json:"enable_stripe_topup"`
			Redemption bool                `json:"enable_redemption"`
			Methods    []map[string]string `json:"pay_methods"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	assert.True(t, response.Data.Stripe)
	assert.False(t, response.Data.Epay)
	assert.True(t, response.Data.Redemption)
	assert.Equal(t, []map[string]string{{"type": model.PaymentMethodStripe, "name": "Card"}}, response.Data.Methods)
	assert.Len(t, operation_setting.PayMethods, 2)
}

func forEachPaymentDatabase(t *testing.T, models []any, verify func(t *testing.T, db *gorm.DB)) {
	t.Helper()
	for _, dialect := range []struct{ kind, dsnEnv string }{
		{"sqlite", ""},
		{"mysql", "TEST_MYSQL_DSN"},
		{"postgres", "TEST_POSTGRES_DSN"},
	} {
		t.Run(dialect.kind, func(t *testing.T) {
			dsn := os.Getenv(dialect.dsnEnv)
			if dialect.dsnEnv != "" && dsn == "" {
				t.Skip("set " + dialect.dsnEnv + " to include this database")
			}
			db, _ := newAuditTestDatabase(t, dialect.kind, dsn)
			if dialect.kind == "sqlite" {
				sqlDB, err := db.DB()
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
			}

			previousDB, previousLogDB := model.DB, model.LOG_DB
			previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
			previousRedis, previousMemory, previousBatch := common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled
			dbType := common.DatabaseType(dialect.kind)
			model.DB, model.LOG_DB = db, db
			common.SetDatabaseTypes(dbType, dbType)
			common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled = false, false, false
			t.Cleanup(func() {
				model.DB, model.LOG_DB = previousDB, previousLogDB
				common.SetDatabaseTypes(previousMain, previousLog)
				common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled = previousRedis, previousMemory, previousBatch
			})

			versionSQL := "SELECT version()"
			if dialect.kind == "sqlite" {
				versionSQL = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(versionSQL).Scan(&version).Error)
			t.Logf("database: %s %s", dialect.kind, version)

			require.NoError(t, db.AutoMigrate(models...))
			verify(t, db)
		})
	}
}

func TestVerifiedHostedSubscriptionCallbacksSettleAndExpireOrders(t *testing.T) {
	previousStripeAPI, previousStripeWebhook, previousStripePrice := setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId
	previousCreemAPI, previousCreemProducts, previousCreemWebhook := setting.CreemApiKey, setting.CreemProducts, setting.CreemWebhookSecret
	t.Cleanup(func() {
		setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId = previousStripeAPI, previousStripeWebhook, previousStripePrice
		setting.CreemApiKey, setting.CreemProducts, setting.CreemWebhookSecret = previousCreemAPI, previousCreemProducts, previousCreemWebhook
	})
	setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId = "sk_test_fixture", "whsec_fixture", "price_fixture"
	setting.CreemApiKey, setting.CreemProducts, setting.CreemWebhookSecret = "creem_fixture", `[{"productId":"prod_fixture"}]`, "creem_fixture_secret"
	forEachPaymentDatabase(t, []any{
		&model.User{}, &model.SubscriptionPlan{}, &model.SubscriptionOrder{},
		&model.UserSubscription{}, &model.TopUp{}, &model.Log{},
	}, func(t *testing.T, db *gorm.DB) {
		require.NoError(t, model.PurgeSubscriptionPlanCache())
		t.Cleanup(func() { require.NoError(t, model.PurgeSubscriptionPlanCache()) })
		user := model.User{Username: "subscription-callback-user"}
		require.NoError(t, db.Create(&user).Error)
		plan := model.SubscriptionPlan{
			Title: "Callback plan", PriceAmount: 1, DurationUnit: model.SubscriptionDurationMonth, DurationValue: 1, Enabled: true,
		}
		require.NoError(t, db.Create(&plan).Error)

		router := gin.New()
		router.POST("/stripe", StripeWebhook)
		router.POST("/creem", CreemWebhook)
		for _, test := range []struct {
			name, tradeNo, path, provider, payload, wantStatus string
		}{
			{
				name: "Stripe completes paid order", tradeNo: stripeTradeNo("cs_complete"), path: "/stripe", provider: model.PaymentProviderStripe,
				payload:    `{"type":"checkout.session.completed","data":{"object":{"id":"cs_complete","client_reference_id":"irrelevant","status":"complete","payment_status":"paid"}}}`,
				wantStatus: common.TopUpStatusSuccess,
			},
			{
				name: "Stripe expires unpaid order", tradeNo: stripeTradeNo("cs_expired"), path: "/stripe", provider: model.PaymentProviderStripe,
				payload:    `{"type":"checkout.session.expired","data":{"object":{"id":"cs_expired","client_reference_id":"irrelevant","status":"expired"}}}`,
				wantStatus: common.TopUpStatusExpired,
			},
			{
				name: "Creem completes paid order", tradeNo: "sub_ref_creem", path: "/creem", provider: model.PaymentProviderCreem,
				payload:    `{"eventType":"checkout.completed","object":{"request_id":"sub_ref_creem","order":{"status":"paid"}}}`,
				wantStatus: common.TopUpStatusSuccess,
			},
			{
				name: "Stripe ignores a matching client reference from another session", tradeNo: "sub_ref_legacy", path: "/stripe", provider: model.PaymentProviderStripe,
				payload:    `{"type":"checkout.session.completed","data":{"object":{"id":"cs_other","client_reference_id":"sub_ref_legacy","status":"complete","payment_status":"paid"}}}`,
				wantStatus: common.TopUpStatusPending,
			},
			{
				name: "Stripe cannot complete a Creem order", tradeNo: stripeTradeNo("cs_wrong_provider"), path: "/stripe", provider: model.PaymentProviderCreem,
				payload:    `{"type":"checkout.session.completed","data":{"object":{"id":"cs_wrong_provider","client_reference_id":"irrelevant","status":"complete","payment_status":"paid"}}}`,
				wantStatus: common.TopUpStatusPending,
			},
		} {
			t.Run(test.name, func(t *testing.T) {
				order := model.SubscriptionOrder{
					UserId: user.Id, PlanId: plan.Id, Money: 1, TradeNo: test.tradeNo,
					PaymentProvider: test.provider, PaymentMethod: test.provider, Status: common.TopUpStatusPending,
				}
				require.NoError(t, order.Insert())
				signatureHeader, signature, unsignedStatus := CreemSignatureHeader, generateCreemSignature(test.payload, setting.CreemWebhookSecret), http.StatusUnauthorized
				invalidSignature := "invalid"
				if test.path == "/stripe" {
					signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{
						Payload: []byte(test.payload), Secret: setting.StripeWebhookSecret,
					})
					signatureHeader, signature, unsignedStatus = "Stripe-Signature", signed.Header, http.StatusBadRequest
					invalidSignature = webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{
						Payload: []byte(test.payload), Secret: setting.StripeWebhookSecret, Timestamp: time.Unix(1, 0),
					}).Header
				}
				for _, attempt := range []struct {
					signature   string
					httpStatus  int
					orderStatus string
				}{
					{"", unsignedStatus, common.TopUpStatusPending},
					{invalidSignature, unsignedStatus, common.TopUpStatusPending},
					{signature, http.StatusOK, test.wantStatus},
					{signature, http.StatusOK, test.wantStatus},
				} {
					request := httptest.NewRequest(http.MethodPost, test.path, strings.NewReader(test.payload))
					request.Header.Set("Content-Type", "application/json")
					if attempt.signature != "" {
						request.Header.Set(signatureHeader, attempt.signature)
					}
					recorder := httptest.NewRecorder()
					router.ServeHTTP(recorder, request)
					assert.Equal(t, attempt.httpStatus, recorder.Code)
					saved := model.GetSubscriptionOrderByTradeNo(order.TradeNo)
					require.NotNil(t, saved)
					assert.Equal(t, attempt.orderStatus, saved.Status)
				}
			})
		}
		count, err := model.CountUserSubscriptionsByPlan(user.Id, plan.Id)
		require.NoError(t, err)
		assert.EqualValues(t, 2, count)
	})
}

func TestPaymentFeaturesDatabaseMatrix(t *testing.T) {
	forEachPaymentDatabase(t, []any{
		&model.User{}, &model.Redemption{}, &model.Log{}, &model.AuditLog{}, &model.Option{},
		&model.SubscriptionPlan{}, &model.SystemTask{},
	}, func(t *testing.T, db *gorm.DB) {
		previousQuota, previousInviter, previousInvitee := common.QuotaPerUnit, common.QuotaForInviter, common.QuotaForInvitee
		previousNew, previousOptions := common.QuotaForNewUser, common.OptionMap
		common.QuotaPerUnit, common.QuotaForNewUser, common.OptionMap = 500000, 0, map[string]string{}
		t.Cleanup(func() {
			common.QuotaPerUnit, common.QuotaForInviter, common.QuotaForInvitee = previousQuota, previousInviter, previousInvitee
			common.QuotaForNewUser, common.OptionMap = previousNew, previousOptions
		})

		user := model.User{Username: "billing-features-user", Status: common.UserStatusEnabled}
		require.NoError(t, db.Create(&user).Error)
		router := gin.New()
		router.Use(func(c *gin.Context) { c.Set("id", user.Id); c.Set("role", common.RoleRootUser) })
		router.POST("/redemption", AddRedemption)
		router.POST("/topup", TopUp)
		router.PUT("/option", UpdateOption)

		router.GET("/plans", GetSubscriptionPlans)

		// Legacy settings can still exist in upgraded databases.
		require.NoError(t, db.Create(&model.Option{Key: "payment_setting.compliance_confirmed", Value: "false"}).Error)

		doRequest := func(t *testing.T, method, path, body string, response any) {
			t.Helper()
			request := httptest.NewRequest(method, path, strings.NewReader(body))
			request.Header.Set("Content-Type", "application/json")
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)
			require.Equal(t, http.StatusOK, recorder.Code)
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), response))
		}

		t.Run("create and redeem a code", func(t *testing.T) {
			var create struct {
				Success bool
				Data    []string
			}
			doRequest(t, http.MethodPost, "/redemption", `{"name":"test","count":1,"quota":25}`, &create)
			require.True(t, create.Success)
			require.Len(t, create.Data, 1)
			payload, err := common.Marshal(topUpRequest{Key: create.Data[0]})
			require.NoError(t, err)
			var redeem struct {
				Success bool
				Data    int
			}
			doRequest(t, http.MethodPost, "/topup", string(payload), &redeem)
			require.True(t, redeem.Success)
			assert.Equal(t, 25, redeem.Data)
		})

		t.Run("automatically credit a fixed invitation reward", func(t *testing.T) {
			for _, option := range []string{
				`{"key":"QuotaForInviter","value":500000}`,
				`{"key":"QuotaForInvitee","value":17}`,
			} {
				var settings struct{ Success bool }
				doRequest(t, http.MethodPut, "/option", option, &settings)
				require.True(t, settings.Success)
			}
			before, err := model.GetUserById(user.Id, true)
			require.NoError(t, err)
			require.Zero(t, before.AffQuota)
			previousThreshold := common.QuotaRemindThreshold
			common.QuotaRemindThreshold = before.Quota + 500000
			t.Cleanup(func() {
				common.QuotaRemindThreshold = previousThreshold
				require.NoError(t, model.ClearWalletQuotaReminder(user.Id))
			})
			due, err := model.ClaimWalletQuotaReminder(user.Id, true)
			require.NoError(t, err)
			require.True(t, due)
			invitee := model.User{Username: "billing-features-invitee", Status: common.UserStatusEnabled, InviterId: user.Id}
			require.NoError(t, invitee.Insert(user.Id))
			require.NoError(t, db.First(&invitee, invitee.Id).Error)
			assert.Equal(t, 17, invitee.Quota)
			after, err := model.GetUserById(user.Id, true)
			require.NoError(t, err)
			assert.Zero(t, after.AffQuota)
			assert.Equal(t, before.Quota+500000, after.Quota)
			require.NoError(t, model.DecreaseUserQuota(user.Id, 1, true))
			balance, err := model.GetSettledUserQuota(user.Id)
			require.NoError(t, err)
			assert.Equal(t, after.Quota-1, balance)
			due, err = model.ClaimWalletQuotaReminder(user.Id, balance < common.QuotaRemindThreshold)
			require.NoError(t, err)
			assert.True(t, due, "recovering to the threshold must rearm the next reminder")
		})

		t.Run("list an enabled subscription plan", func(t *testing.T) {
			plan := model.SubscriptionPlan{Title: "Visible plan", Enabled: true}
			require.NoError(t, db.Create(&plan).Error)
			var response struct {
				Success bool
				Data    []SubscriptionPlanDTO
			}
			doRequest(t, http.MethodGet, "/plans", "", &response)
			require.True(t, response.Success)
			require.Len(t, response.Data, 1)
			assert.Equal(t, plan.Id, response.Data[0].Plan.Id)
		})

		var historical model.Option
		require.NoError(t, db.First(&historical, &model.Option{Key: "payment_setting.compliance_confirmed"}).Error)
		assert.Equal(t, "false", historical.Value)
	})
}

func TestCreemWebhookEnabledRequiresTopUpAndWebhookConfig(t *testing.T) {
	originalAPIKey := setting.CreemApiKey
	originalProducts := setting.CreemProducts
	originalWebhookSecret := setting.CreemWebhookSecret
	t.Cleanup(func() {
		setting.CreemApiKey = originalAPIKey
		setting.CreemProducts = originalProducts
		setting.CreemWebhookSecret = originalWebhookSecret
	})

	setting.CreemWebhookSecret = ""
	setting.CreemApiKey = "creem_api_key"
	setting.CreemProducts = `[{"productId":"prod_123"}]`
	require.False(t, isCreemWebhookEnabled())

	setting.CreemWebhookSecret = "creem_secret"
	require.True(t, isCreemWebhookEnabled())

	setting.CreemProducts = "[]"
	require.False(t, isCreemWebhookEnabled())
}

func TestWaffoWebhookEnabledRequiresTopUpAndWebhookConfig(t *testing.T) {
	originalEnabled := setting.WaffoEnabled
	originalSandbox := setting.WaffoSandbox
	originalAPIKey := setting.WaffoApiKey
	originalPrivateKey := setting.WaffoPrivateKey
	originalPublicCert := setting.WaffoPublicCert
	originalSandboxAPIKey := setting.WaffoSandboxApiKey
	originalSandboxPrivateKey := setting.WaffoSandboxPrivateKey
	originalSandboxPublicCert := setting.WaffoSandboxPublicCert
	t.Cleanup(func() {
		setting.WaffoEnabled = originalEnabled
		setting.WaffoSandbox = originalSandbox
		setting.WaffoApiKey = originalAPIKey
		setting.WaffoPrivateKey = originalPrivateKey
		setting.WaffoPublicCert = originalPublicCert
		setting.WaffoSandboxApiKey = originalSandboxAPIKey
		setting.WaffoSandboxPrivateKey = originalSandboxPrivateKey
		setting.WaffoSandboxPublicCert = originalSandboxPublicCert
	})

	setting.WaffoEnabled = true
	setting.WaffoSandbox = false
	setting.WaffoApiKey = ""
	setting.WaffoPrivateKey = "private"
	setting.WaffoPublicCert = "public"
	require.False(t, isWaffoWebhookEnabled())

	setting.WaffoApiKey = "api"
	require.True(t, isWaffoWebhookEnabled())

	setting.WaffoEnabled = false
	require.False(t, isWaffoWebhookEnabled())

	setting.WaffoEnabled = true
	setting.WaffoSandbox = true
	setting.WaffoSandboxApiKey = ""
	setting.WaffoSandboxPrivateKey = "sandbox_private"
	setting.WaffoSandboxPublicCert = "sandbox_public"
	require.False(t, isWaffoWebhookEnabled())

	setting.WaffoSandboxApiKey = "sandbox_api"
	require.True(t, isWaffoWebhookEnabled())
}

func TestWaffoPancakeWebhookEnabledRequiresTopUpAndWebhookConfig(t *testing.T) {
	originalMerchantID := setting.WaffoPancakeMerchantID
	originalPrivateKey := setting.WaffoPancakePrivateKey
	originalProductID := setting.WaffoPancakeProductID
	t.Cleanup(func() {
		setting.WaffoPancakeMerchantID = originalMerchantID
		setting.WaffoPancakePrivateKey = originalPrivateKey
		setting.WaffoPancakeProductID = originalProductID
	})

	// Presence of all three credentials enables the gateway. Webhook public
	// keys are bundled in the SDK and there is no separate Enabled toggle —
	// clear any of the three fields to disable.
	setting.WaffoPancakeMerchantID = ""
	setting.WaffoPancakePrivateKey = "private"
	setting.WaffoPancakeProductID = "product"
	require.False(t, isWaffoPancakeWebhookEnabled())

	setting.WaffoPancakeMerchantID = "merchant"
	require.True(t, isWaffoPancakeWebhookEnabled())

	setting.WaffoPancakeProductID = ""
	require.False(t, isWaffoPancakeWebhookEnabled())

	setting.WaffoPancakeProductID = "product"
	setting.WaffoPancakePrivateKey = ""
	require.False(t, isWaffoPancakeWebhookEnabled())
}

func TestEpayWebhookEnabledRequiresTopUpAndWebhookConfig(t *testing.T) {
	originalPayAddress := operation_setting.PayAddress
	originalEpayID := operation_setting.EpayId
	originalEpayKey := operation_setting.EpayKey
	paymentSetting := operation_setting.GetPaymentSetting()
	originalSignType := paymentSetting.EpaySignType
	originalMerchantPrivateKey := paymentSetting.EpayMerchantPrivateKey
	originalPlatformPublicKey := paymentSetting.EpayPlatformPublicKey
	originalPayMethods := operation_setting.PayMethods
	t.Cleanup(func() {
		operation_setting.PayAddress = originalPayAddress
		operation_setting.EpayId = originalEpayID
		operation_setting.EpayKey = originalEpayKey
		paymentSetting.EpaySignType = originalSignType
		paymentSetting.EpayMerchantPrivateKey = originalMerchantPrivateKey
		paymentSetting.EpayPlatformPublicKey = originalPlatformPublicKey
		operation_setting.PayMethods = originalPayMethods
	})

	operation_setting.PayAddress = "https://pay.example.com"
	operation_setting.EpayId = "epay_id"
	operation_setting.EpayKey = ""
	paymentSetting.EpaySignType = operation_setting.EpaySignTypeMD5
	operation_setting.PayMethods = []map[string]string{{"type": "alipay"}}
	require.False(t, isEpayWebhookEnabled())

	operation_setting.EpayKey = "epay_key"
	require.True(t, isEpayWebhookEnabled())

	operation_setting.PayMethods = nil
	require.False(t, isEpayWebhookEnabled())

	// RSA needs both keys, and the MD5 key no longer counts.
	operation_setting.PayMethods = []map[string]string{{"type": "alipay"}}
	paymentSetting.EpaySignType = operation_setting.EpaySignTypeRSA
	paymentSetting.EpayMerchantPrivateKey = "merchant_private_key"
	paymentSetting.EpayPlatformPublicKey = ""
	require.False(t, isEpayWebhookEnabled())

	paymentSetting.EpayPlatformPublicKey = "platform_public_key"
	operation_setting.EpayKey = ""
	require.True(t, isEpayWebhookEnabled())
}

// epayCallbackCase is one callback sent to every Epay callback endpoint.
type epayCallbackCase struct {
	name         string
	params       map[string]string
	validPending bool
}

// setupEpayCallbackTest configures an Epay gateway and leaves model.DB nil:
// rejected callbacks and valid non-success events must never reach settlement,
// so an accidental attempt to settle fails the test.
func setupEpayCallbackTest(t *testing.T) {
	t.Helper()
	originalPayAddress := operation_setting.PayAddress
	originalEpayID := operation_setting.EpayId
	originalEpayKey := operation_setting.EpayKey
	paymentSetting := operation_setting.GetPaymentSetting()
	originalSignType := paymentSetting.EpaySignType
	originalMerchantPrivateKey := paymentSetting.EpayMerchantPrivateKey
	originalPlatformPublicKey := paymentSetting.EpayPlatformPublicKey
	originalPayMethods := operation_setting.PayMethods
	originalServerAddress := system_setting.ServerAddress
	originalDB := model.DB
	t.Cleanup(func() {
		operation_setting.PayAddress = originalPayAddress
		operation_setting.EpayId = originalEpayID
		operation_setting.EpayKey = originalEpayKey
		paymentSetting.EpaySignType = originalSignType
		paymentSetting.EpayMerchantPrivateKey = originalMerchantPrivateKey
		paymentSetting.EpayPlatformPublicKey = originalPlatformPublicKey
		operation_setting.PayMethods = originalPayMethods
		system_setting.ServerAddress = originalServerAddress
		model.DB = originalDB
	})
	operation_setting.PayAddress = "https://pay.example.com"
	operation_setting.EpayId = "epay_id"
	operation_setting.PayMethods = []map[string]string{{"type": "alipay"}}
	system_setting.ServerAddress = "https://dashboard.example.com"
	model.DB = nil
}

// assertEpayCallbacksVerifyBeforeSettlement sends each callback to the top-up
// and subscription endpoints by GET and POST. Only a valid pending callback is
// accepted; every other callback is rejected.
func assertEpayCallbacksVerifyBeforeSettlement(t *testing.T, cases []epayCallbackCase) {
	t.Helper()
	endpoints := []struct {
		name             string
		path             string
		handler          gin.HandlerFunc
		status           int
		rejectedBody     string
		pendingBody      string
		rejectedLocation string
		pendingLocation  string
	}{
		{
			name: "topup notify", path: "/api/user/epay/notify", handler: EpayNotify,
			status: http.StatusOK, rejectedBody: "fail", pendingBody: "success",
		},
		{
			name: "subscription notify", path: "/api/subscription/epay/notify", handler: SubscriptionEpayNotify,
			status: http.StatusOK, rejectedBody: "fail", pendingBody: "fail",
		},
		{
			name: "subscription return", path: "/api/subscription/epay/return", handler: SubscriptionEpayReturn,
			status:           http.StatusFound,
			rejectedLocation: "https://dashboard.example.com/wallet?pay=fail",
			pendingLocation:  "https://dashboard.example.com/wallet?pay=pending",
		},
	}
	router := gin.New()
	for _, endpoint := range endpoints {
		router.Any(endpoint.path, endpoint.handler)
	}
	for _, endpoint := range endpoints {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			for _, tc := range cases {
				t.Run(endpoint.name+"/"+method+"/"+tc.name, func(t *testing.T) {
					params := url.Values{}
					for key, value := range tc.params {
						params.Set(key, value)
					}
					request := httptest.NewRequest(method, endpoint.path+"?"+params.Encode(), nil)
					if method == http.MethodPost {
						request = httptest.NewRequest(method, endpoint.path, strings.NewReader(params.Encode()))
						request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					}
					recorder := httptest.NewRecorder()
					require.NotPanics(t, func() { router.ServeHTTP(recorder, request) })
					assert.Equal(t, endpoint.status, recorder.Code)
					wantBody, wantLocation := endpoint.rejectedBody, endpoint.rejectedLocation
					if tc.validPending {
						wantBody, wantLocation = endpoint.pendingBody, endpoint.pendingLocation
					}
					if wantBody != "" {
						assert.Equal(t, wantBody, recorder.Body.String())
					}
					assert.Equal(t, wantLocation, recorder.Header().Get("Location"))
				})
			}
		}
	}
}

// newEpayRSAKeyPairForTest returns a throwaway key pair as single-line Base64
// text, the format Epay merchant consoles show.
func newEpayRSAKeyPairForTest(t *testing.T) (string, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	privateDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	publicDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(privateDER), base64.StdEncoding.EncodeToString(publicDER)
}

func TestEpayCallbacksVerifyBeforeSettlement(t *testing.T) {
	setupEpayCallbackTest(t)
	paymentSetting := operation_setting.GetPaymentSetting()
	paymentSetting.EpaySignType = operation_setting.EpaySignTypeMD5
	operation_setting.EpayKey = "test-key"
	require.True(t, isEpayWebhookEnabled())

	// Both ambiguous maps below had this same valid signing string in v0.0.4.
	// This must fail because of parameter ambiguity, not a mismatched signature.
	ambiguousSign := epay.MD5String("money=1.00&name=item&out_trade_no=other&out_trade_no=order&pid=epay_id&trade_status=TRADE_SUCCESS&type=alipay", "test-key")
	pendingSign := epay.MD5String("money=1.00&name=item%26other&out_trade_no=order&pid=epay_id&trade_status=WAIT_BUYER_PAY&type=alipay", "test-key")
	rows := []struct {
		name         string
		productName  string
		tradeNo      string
		status       string
		sign         string
		validPending bool
	}{
		{"separator in product name", "item&out_trade_no=other", "order", epay.StatusTradeSuccess, ambiguousSign, false},
		{"separator in order number", "item", "other&out_trade_no=order", epay.StatusTradeSuccess, ambiguousSign, false},
		{"invalid signature", "item", "order", epay.StatusTradeSuccess, "invalid", false},
		{"missing signature", "item", "order", epay.StatusTradeSuccess, "", false},
		{"valid pending with literal percent escape", "item%26other", "order", "WAIT_BUYER_PAY", pendingSign, true},
	}
	cases := make([]epayCallbackCase, 0, len(rows))
	for _, row := range rows {
		params := map[string]string{
			"pid": "epay_id", "type": "alipay", "money": "1.00",
			"name": row.productName, "out_trade_no": row.tradeNo,
			"trade_status": row.status, "sign_type": "MD5",
		}
		if row.sign != "" {
			params["sign"] = row.sign
		}
		cases = append(cases, epayCallbackCase{name: row.name, params: params, validPending: row.validPending})
	}
	assertEpayCallbacksVerifyBeforeSettlement(t, cases)
}

func TestEpayWalletCallbackCreditsExistingOrderOnce(t *testing.T) {
	setupEpayCallbackTest(t)
	operation_setting.GetPaymentSetting().EpaySignType = operation_setting.EpaySignTypeMD5
	operation_setting.EpayKey = "test-key"

	originalLogDB := model.LOG_DB
	originalMainDatabase, originalLogDatabase := common.MainDatabaseType(), common.LogDatabaseType()
	originalRedisEnabled := common.RedisEnabled
	originalQuotaPerUnit := common.QuotaPerUnit
	t.Cleanup(func() {
		model.LOG_DB = originalLogDB
		common.SetDatabaseTypes(originalMainDatabase, originalLogDatabase)
		common.RedisEnabled = originalRedisEnabled
		common.QuotaPerUnit = originalQuotaPerUnit
	})
	db := setupModelListControllerTestDB(t)
	common.QuotaPerUnit = 500000
	require.NoError(t, db.AutoMigrate(&model.TopUp{}, &model.Log{}))
	user := model.User{Username: "payment-test", Quota: 7}
	require.NoError(t, db.Create(&user).Error)
	order := model.TopUp{
		UserId: user.Id, Amount: 2, Money: 1,
		TradeNo: "topup-fixture", PaymentMethod: "alipay",
		PaymentProvider: model.PaymentProviderEpay, Status: common.TopUpStatusPending,
	}
	require.NoError(t, order.Insert())

	router := gin.New()
	router.POST("/notify", EpayNotify)
	parameters := "money=1.00&name=item&out_trade_no=topup-fixture&pid=epay_id&trade_status=TRADE_SUCCESS&type=alipay"
	signed := parameters + "&sign_type=MD5&sign=" + epay.MD5String(parameters, operation_setting.EpayKey)
	for range 2 {
		request := httptest.NewRequest(http.MethodPost, "/notify", strings.NewReader(signed))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		require.Equal(t, "success", recorder.Body.String())
	}

	require.NoError(t, db.First(&user, user.Id).Error)
	require.NoError(t, db.First(&order, order.Id).Error)
	assert.Equal(t, 1_000_007, user.Quota)
	assert.Equal(t, common.TopUpStatusSuccess, order.Status)
}

func TestEpayRSAModeSignsOrdersAndVerifiesCallbacks(t *testing.T) {
	setupEpayCallbackTest(t)
	paymentSetting := operation_setting.GetPaymentSetting()
	merchantPrivateKey, merchantPublicKey := newEpayRSAKeyPairForTest(t)
	platformPrivateKey, platformPublicKey := newEpayRSAKeyPairForTest(t)
	paymentSetting.EpaySignType = operation_setting.EpaySignTypeRSA
	// A leftover MD5 key must not be accepted once RSA is selected.
	operation_setting.EpayKey = "test-key"
	paymentSetting.EpayMerchantPrivateKey = merchantPrivateKey
	paymentSetting.EpayPlatformPublicKey = platformPublicKey
	require.True(t, isEpayWebhookEnabled())

	client := GetEpayClient()
	require.NotNil(t, client)
	notifyURL, err := url.Parse("https://dashboard.example.com/api/user/epay/notify")
	require.NoError(t, err)
	returnURL, err := url.Parse("https://dashboard.example.com/usage-logs")
	require.NoError(t, err)
	paymentURL, order, err := client.Purchase(&epay.PurchaseArgs{
		Type: "alipay", ServiceTradeNo: "order", Name: "TUC1", Money: "1.00",
		Device: epay.PC, NotifyUrl: notifyURL, ReturnUrl: returnURL,
	})
	require.NoError(t, err)
	assert.Equal(t, "https://pay.example.com/api/pay/submit", paymentURL)
	assert.Equal(t, epay.SignTypeRSA, order["sign_type"])

	// The platform side holds the merchant public key and signs callbacks with its own private key.
	platform, err := epay.NewClient(&epay.Config{
		PartnerID: "epay_id", SignType: epay.SignTypeRSA,
		MerchantPrivateKey: platformPrivateKey, PlatformPublicKey: merchantPublicKey,
	}, "https://pay.example.com")
	require.NoError(t, err)
	verifiedOrder, err := platform.Verify(order)
	require.NoError(t, err)
	assert.True(t, verifiedOrder.VerifyStatus)

	pending, err := platform.SignParams(map[string]string{
		"type": "alipay", "money": "1.00", "name": "item", "out_trade_no": "order", "trade_status": "WAIT_BUYER_PAY",
	})
	require.NoError(t, err)
	paidFields := map[string]string{
		"type": "alipay", "money": "1.00", "name": "item", "out_trade_no": "order", "trade_status": epay.StatusTradeSuccess,
	}
	paid, err := platform.SignParams(paidFields)
	require.NoError(t, err)
	tampered := maps.Clone(paid)
	tampered["money"] = "100.00"
	merchantSigned, err := client.SignParams(paidFields)
	require.NoError(t, err)
	md5Client, err := epay.NewClient(&epay.Config{PartnerID: "epay_id", Key: "test-key"}, "https://pay.example.com")
	require.NoError(t, err)
	md5Signed, err := md5Client.SignParams(paidFields)
	require.NoError(t, err)
	unsigned := maps.Clone(paid)
	delete(unsigned, "sign")

	assertEpayCallbacksVerifyBeforeSettlement(t, []epayCallbackCase{
		{name: "valid pending signed by platform", params: pending, validPending: true},
		{name: "tampered amount", params: tampered},
		{name: "signed with merchant key", params: merchantSigned},
		{name: "MD5 signature in RSA mode", params: md5Signed},
		{name: "missing signature", params: unsigned},
	})
}

func TestUpdateOptionValidatesEpaySignSettings(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	originalOptionMap := common.OptionMap
	paymentSetting := operation_setting.GetPaymentSetting()
	originalSignType := paymentSetting.EpaySignType
	originalMerchantPrivateKey := paymentSetting.EpayMerchantPrivateKey
	originalPlatformPublicKey := paymentSetting.EpayPlatformPublicKey
	t.Cleanup(func() {
		common.OptionMap = originalOptionMap
		paymentSetting.EpaySignType = originalSignType
		paymentSetting.EpayMerchantPrivateKey = originalMerchantPrivateKey
		paymentSetting.EpayPlatformPublicKey = originalPlatformPublicKey
	})
	// A site upgraded from an MD5-only release has no saved RSA settings.
	common.OptionMap = map[string]string{
		operation_setting.EpaySignTypeOptionKey:           operation_setting.EpaySignTypeMD5,
		operation_setting.EpayMerchantPrivateKeyOptionKey: "",
		operation_setting.EpayPlatformPublicKeyOptionKey:  "",
	}
	paymentSetting.EpaySignType = operation_setting.EpaySignTypeMD5
	paymentSetting.EpayMerchantPrivateKey = ""
	paymentSetting.EpayPlatformPublicKey = ""
	signTypeKey := operation_setting.EpaySignTypeOptionKey
	privateKeyKey := operation_setting.EpayMerchantPrivateKeyOptionKey
	publicKeyKey := operation_setting.EpayPlatformPublicKeyOptionKey
	merchantPrivateKey, _ := newEpayRSAKeyPairForTest(t)
	_, platformPublicKey := newEpayRSAKeyPairForTest(t)
	const privateKeyError = "The Epay merchant private key is missing or invalid"
	const publicKeyError = "The Epay platform public key is missing or invalid"

	steps := []struct {
		name      string
		key       string
		value     string
		wantError string
	}{
		{"unknown signature type", signTypeKey, "SHA1", "Epay signature type must be MD5 or RSA"},
		{"RSA before keys are saved", signTypeKey, "RSA", privateKeyError},
		{"malformed private key", privateKeyKey, "not a key", privateKeyError},
		{"public key in the private key field", privateKeyKey, platformPublicKey, privateKeyError},
		{"save private key", privateKeyKey, merchantPrivateKey, ""},
		{"RSA before the public key is saved", signTypeKey, "RSA", publicKeyError},
		{"private key in the public key field", publicKeyKey, merchantPrivateKey, publicKeyError},
		{"save public key", publicKeyKey, platformPublicKey, ""},
		{"switch to RSA", signTypeKey, "RSA", ""},
		{"clear private key while RSA is active", privateKeyKey, "", privateKeyError},
		{"switch back to MD5", signTypeKey, "MD5", ""},
	}
	for _, step := range steps {
		err := model.UpdateOption(step.key, step.value)
		if step.wantError == "" {
			require.NoError(t, err, step.name)
			continue
		}
		require.Error(t, err, step.name)
		assert.Equal(t, step.wantError, err.Error(), step.name)
	}
	assert.Equal(t, operation_setting.EpaySignTypeMD5, paymentSetting.EpaySignType)
	assert.Equal(t, merchantPrivateKey, paymentSetting.EpayMerchantPrivateKey)
	assert.Equal(t, platformPublicKey, paymentSetting.EpayPlatformPublicKey)

	// The private key is never sent back to the settings page; the public key may be.
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodGet, "/api/option/", nil)
	GetOptions(context)
	var response struct {
		Success bool           `json:"success"`
		Data    []model.Option `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	returned := make(map[string]string, len(response.Data))
	for _, option := range response.Data {
		returned[option.Key] = option.Value
	}
	assert.Equal(t, operation_setting.EpaySignTypeMD5, returned[signTypeKey])
	assert.Equal(t, platformPublicKey, returned[publicKeyKey])
	assert.NotContains(t, returned, privateKeyKey)
}

func TestStripeCheckoutCreditsOnlyBoundWalletOnce(t *testing.T) {
	backend := stripe.GetBackend(stripe.APIBackend)
	oldKey, oldWebhook, oldPrice := setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId
	oldMin, oldUnit, oldRate := setting.StripeMinTopUp, common.QuotaPerUnit, operation_setting.USDExchangeRate
	oldPolicy := common.CurrentLinePricing()
	t.Cleanup(func() {
		stripe.SetBackend(stripe.APIBackend, backend)
		setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId = oldKey, oldWebhook, oldPrice
		setting.StripeMinTopUp, common.QuotaPerUnit, operation_setting.USDExchangeRate = oldMin, oldUnit, oldRate
		common.PublishLinePricing(oldPolicy)
	})
	setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId = "sk_test_fixture", "whsec_fixture", "price_fixture"
	setting.StripeMinTopUp, common.QuotaPerUnit, operation_setting.USDExchangeRate = 1, 500000, 7.3
	common.PublishLinePricing(&common.LinePricing{Enabled: true})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/checkout/sessions", r.URL.Path)
		assert.Equal(t, "10", r.FormValue("line_items[0][quantity]"))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"cs_wallet","url":"https://example.org/checkout"}`)
	}))
	t.Cleanup(server.Close)
	stripe.SetBackend(stripe.APIBackend, stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{URL: &server.URL}))
	forEachPaymentDatabase(t, []any{&model.User{}, &model.TopUp{}, &model.SubscriptionOrder{}, &model.Log{}}, func(t *testing.T, db *gorm.DB) {
		user := model.User{Username: "stripe-user", Quota: 7, Group: "default"}
		require.NoError(t, db.Create(&user).Error)
		router := gin.New()
		router.POST("/checkout", func(c *gin.Context) { c.Set("id", user.Id); RequestStripePay(c) })
		router.POST("/stripe", StripeWebhook)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/checkout", strings.NewReader(`{"amount":73,"payment_method":"stripe"}`)))
		require.Contains(t, rec.Body.String(), "https://example.org/checkout")
		var order model.TopUp
		require.NoError(t, db.First(&order).Error)
		assert.EqualValues(t, 73, order.Amount)
		assert.Equal(t, 5000000, order.PrincipalQuota)
		assert.NotContains(t, order.TradeNo, "cs_wallet")
		for _, tc := range []struct {
			id, event, status string
			quota             int
		}{
			{"cs_unrelated", "async_payment_failed", common.TopUpStatusPending, 7},
			{"cs_unrelated", "async_payment_succeeded", common.TopUpStatusPending, 7},
			{"cs_wallet", "async_payment_succeeded", common.TopUpStatusSuccess, 5000007},
			{"cs_wallet", "async_payment_succeeded", common.TopUpStatusSuccess, 5000007},
			{"cs_wallet", "async_payment_failed", common.TopUpStatusSuccess, 5000007},
		} {
			payload := fmt.Sprintf(`{"type":"checkout.session.%s","data":{"object":{"id":%q,"client_reference_id":%q,"payment_status":"paid"}}}`, tc.event, tc.id, order.TradeNo)
			signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: []byte(payload), Secret: setting.StripeWebhookSecret})
			request := httptest.NewRequest(http.MethodPost, "/stripe", strings.NewReader(payload))
			request.Header.Set("Stripe-Signature", signed.Header)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, request)
			require.Equal(t, http.StatusOK, rec.Code)
			require.NoError(t, db.First(&order, order.Id).Error)
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.Equal(t, tc.status, order.Status)
			assert.Equal(t, tc.quota, user.Quota)
		}
	})
}

func TestOrdinaryReferral(t *testing.T) {
	old, rate, unit := common.CurrentLinePricing(), operation_setting.USDExchangeRate, common.QuotaPerUnit
	inviterBonus, inviteeBonus, newBonus := common.QuotaForInviter, common.QuotaForInvitee, common.QuotaForNewUser
	t.Cleanup(func() {
		common.PublishLinePricing(old)
		operation_setting.USDExchangeRate, common.QuotaPerUnit = rate, unit
		common.QuotaForInviter, common.QuotaForInvitee, common.QuotaForNewUser = inviterBonus, inviteeBonus, newBonus
	})
	t.Setenv("ORDINARY_REFERRALS_ENABLED", "true")
	common.PublishLinePricing(&common.LinePricing{Enabled: true})
	operation_setting.USDExchangeRate, common.QuotaPerUnit = 7.3, 730
	common.QuotaForInviter, common.QuotaForInvitee, common.QuotaForNewUser = 15, 25, 0
	forEachPaymentDatabase(t, []any{&model.User{}, &model.TopUp{}, &model.Log{}, &model.Referral{}, &model.ReferralPayment{}}, func(t *testing.T, db *gorm.DB) {
		inviter := model.User{Username: "inviter", Status: common.UserStatusEnabled, Quota: 200, AffCode: "join"}
		require.NoError(t, db.Create(&inviter).Error)
		friend := model.User{Username: "friend", InviterId: inviter.Id, Status: common.UserStatusEnabled}
		require.NoError(t, friend.Insert(inviter.Id))
		assert.Zero(t, friend.Quota)
		var link model.Referral
		require.NoError(t, db.First(&link).Error)
		assert.Equal(t, int64(30*86400), link.Ends-link.Starts)
		require.NoError(t, db.First(&inviter, inviter.Id).Error)
		assert.Equal(t, 1, inviter.AffCount)
		summaryBefore, err := model.GetReferralSummary(friend.Id, 0)
		require.NoError(t, err)
		assert.True(t, summaryBefore.Enabled)
		assert.Zero(t, summaryBefore.Total)
		assert.Equal(t, 200, inviter.Quota)
		manual := model.TopUp{UserId: friend.Id, Amount: 100, PrincipalQuota: 10000, TradeNo: "manual-ref", PaymentProvider: model.PaymentProviderEpay, Status: common.TopUpStatusPending}
		require.NoError(t, manual.InsertWithRules(model.VIPRules{PaymentCNY: "100"}))
		require.NoError(t, model.ManualCompleteTopUp(manual.TradeNo, ""))
		assert.Equal(t, "73.00", confirmedCNY("1000", "USD", true))
		assert.Empty(t, confirmedCNY("1000", "EUR", true))
		assert.Empty(t, confirmedCNY("-1", "CNY", false))
		for _, amount := range []int{9, 10, 5000, 5001} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Set("id", friend.Id)
			rejected := rejectInvalidTopUpQuota(c, friend.Id, int64(amount))
			assert.Equal(t, amount < 10 || amount > 5000, rejected, rec.Body.String())
		}
		for i, tc := range []struct{ paid, pending int }{{10, 0}, {20, 0}, {50, 400}, {100, 900}, {500, 2000}} {
			order := model.TopUp{TradeNo: fmt.Sprintf("payment-%d", i), UserId: friend.Id, Amount: int64(tc.paid), PrincipalQuota: tc.paid * 100, PaymentProvider: model.PaymentProviderEpay, Status: common.TopUpStatusPending}
			require.NoError(t, order.InsertWithRules(model.VIPRules{PaymentCNY: fmt.Sprint(tc.paid)}))
			for _, duplicate := range []bool{false, true} {
				done, err := model.RechargeEpay(order.TradeNo, "alipay", "", model.ProcessorPayment{CNY: fmt.Sprint(tc.paid)})
				require.NoError(t, err)
				assert.Equal(t, duplicate, done)
			}
			summary, err := model.GetReferralSummary(inviter.Id, 0)
			require.NoError(t, err)
			require.Len(t, summary.Items, 1)
			assert.EqualValues(t, tc.pending, summary.Pending)
		}
		require.NoError(t, db.First(&link, link.ID).Error)
		var reached model.TopUp
		require.NoError(t, db.Where("trade_no = ?", "payment-2").First(&reached).Error)
		assert.Equal(t, reached.CompleteTime+86400, link.NextDue)
		require.NoError(t, model.SettleReferrals(link.NextDue-1))
		require.NoError(t, db.First(&inviter, inviter.Id).Error)
		assert.Equal(t, 200, inviter.Quota)
		for range 2 {
			excess, err := model.AdjustReferralRefund("payment-4", 50000, inviter.Id)
			require.NoError(t, err)
			assert.Zero(t, excess)
		}
		_, err = model.AdjustReferralRefund("payment-4", 50001, inviter.Id)
		require.Error(t, err)
		require.NoError(t, db.Model(&inviter).Update("quota", common.MaxWalletQuota).Error)
		require.Error(t, model.SettleReferrals(link.Ends))
		summary, err := model.GetReferralSummary(inviter.Id, 0)
		require.NoError(t, err)
		assert.EqualValues(t, 900, summary.Pending)
		assert.True(t, summary.Enabled)
		require.NoError(t, db.Model(&inviter).Update("quota", 200).Error)
		results := make(chan error, 2)
		for range 2 {
			go func() { results <- model.SettleReferrals(link.Ends) }()
		}
		first, second := <-results, <-results
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			require.True(t, first == nil || second == nil)
		} else {
			require.NoError(t, first)
			require.NoError(t, second)
		}
		require.NoError(t, model.SettleReferrals(link.Ends))
		summary, err = model.GetReferralSummary(inviter.Id, 0)
		require.NoError(t, err)
		assert.EqualValues(t, 900, summary.Credited)
		assert.Zero(t, summary.Pending)

		require.NoError(t, db.First(&inviter, inviter.Id).Error)
		assert.Equal(t, 1100, inviter.Quota)
		assert.Equal(t, 900, inviter.AffHistoryQuota)
		assert.Zero(t, inviter.AffQuota)
		assert.Zero(t, inviter.VIPPrincipal)
		excess, err := model.AdjustReferralRefund("payment-3", 1000, inviter.Id)
		require.NoError(t, err)
		assert.Equal(t, 50, excess)
		require.NoError(t, db.Model(&link).Update("ends", common.GetTimestamp()).Error)
		late := model.TopUp{UserId: friend.Id, Amount: 100, PrincipalQuota: 10000, TradeNo: "late", PaymentProvider: model.PaymentProviderEpay, Status: common.TopUpStatusPending}
		require.NoError(t, late.InsertWithRules(model.VIPRules{PaymentCNY: "100"}))
		_, err = model.RechargeEpay("late", "alipay", "", model.ProcessorPayment{CNY: "100"})
		require.NoError(t, err)
		var count int64
		require.NoError(t, db.Model(&model.ReferralPayment{}).Count(&count).Error)
		assert.EqualValues(t, 5, count)
	})
}

func TestFDECheckout(t *testing.T) {
	for _, key := range []string{"FDE_MAX_TOPUP_CNY", "FDE_ALERT_24H_CNY", "FDE_MAX_24H_CNY", "FDE_MAX_PENDING", "FDE_ALERT_LOCAL_PORT"} {
		t.Setenv(key, "")
	}

	old := stripe.GetBackend(stripe.APIBackend)
	policy, rate, unit := common.CurrentLinePricing(), operation_setting.USDExchangeRate, common.QuotaPerUnit
	t.Cleanup(func() {
		stripe.SetBackend(stripe.APIBackend, old)
		common.PublishLinePricing(policy)
		operation_setting.USDExchangeRate, common.QuotaPerUnit = rate, unit
	})
	common.PublishLinePricing(&common.LinePricing{Enabled: true})
	operation_setting.USDExchangeRate, common.QuotaPerUnit = 7.3, 500000
	t.Setenv("FDE_STRIPE_WEBHOOK_SECRET", "whsec_fixture")
	for _, live := range []bool{false, true} {
		t.Run(fmt.Sprintf("live=%t", live), func(t *testing.T) {
			key := "sk_test_fixture"
			if live {
				key = "sk_live_fixture"
			}
			t.Setenv("FDE_STRIPE_SECRET_KEY", key)
			t.Setenv("FDE_STRIPE_LIVE", fmt.Sprint(live))
			var getCount atomic.Int32
			var response atomic.Value
			var duringLookup atomic.Value
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					getCount.Add(1)
					switch r.URL.Path {
					case "/v1/checkout/sessions/cs_expired":
						if response.Load().(string) == "" {
							panic(http.ErrAbortHandler)
						}
					case "/v1/checkout/sessions/cs_race":
						duringLookup.Load().(func())()
					default:
						assert.Equal(t, "/v1/checkout/sessions/cs_fixture", r.URL.Path)
					}
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, response.Load().(string))
					return
				}
				assert.Equal(t, "/v1/checkout/sessions", r.URL.Path)
				assert.Equal(t, "1", r.FormValue("line_items[0][quantity]"))
				assert.Equal(t, "5000", r.FormValue("line_items[0][price_data][unit_amount]"))
				assert.Equal(t, "cny", r.FormValue("line_items[0][price_data][currency]"))
				assert.Regexp(t, `/wallet[?]show_history=true&checkout=[a-zA-Z0-9]{20}$`, r.FormValue("success_url"))
				assert.Equal(t, "xingzhi_wallet_v1", r.FormValue("metadata[purpose]"))
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"id":"cs_fixture","url":"https://checkout.stripe.com/c/pay/cs_fixture","currency":"cny","livemode":%t,"amount_total":5000}`, live)
			}))
			t.Cleanup(server.Close)
			stripe.SetBackend(stripe.APIBackend, stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{URL: &server.URL, MaxNetworkRetries: stripe.Int64(0)}))
			forEachPaymentDatabase(t, []any{&model.User{}, &model.TopUp{}, &model.Log{}}, func(t *testing.T, db *gorm.DB) {
				user := model.User{Username: "fde-user", Quota: 7, Group: "default"}
				require.NoError(t, db.Create(&user).Error)
				router := gin.New()
				router.POST("/pay", func(c *gin.Context) { c.Set("id", user.Id); c.Set("role", common.RoleCommonUser); RequestStripePay(c) })
				router.POST("/notify", FDEStripeWebhook)
				pay := func(amount int) string {
					rec := httptest.NewRecorder()
					router.ServeHTTP(rec, httptest.NewRequest("POST", "/pay", strings.NewReader(fmt.Sprintf(`{"amount":%d,"payment_method":"stripe_fde","user_id":123456}`, amount))))
					return rec.Body.String()
				}
				for _, invalid := range []int{-1, 0, 30, 5001} {
					require.NotContains(t, pay(invalid), "pay_link")
				}
				checkout := pay(50)
				require.Contains(t, checkout, "https://checkout.stripe.com/")
				require.Regexp(t, `"checkout_ref":"[a-zA-Z0-9]{20}"`, checkout)
				require.Contains(t, checkout, stripeTradeNo("cs_fixture"))
				var order model.TopUp
				require.NoError(t, db.First(&order).Error)
				assert.Equal(t, user.Id, order.UserId)
				assert.Equal(t, 3424658, order.PrincipalQuota)
				notify := func(id, currency, status string, total int, eventLive bool, secret string) int {
					payload := fmt.Sprintf(`{"livemode":%t,"type":"checkout.session.completed","data":{"object":{"id":%q,"metadata":{"purpose":"xingzhi_wallet_v1"},"mode":"payment","status":"complete","payment_status":%q,"currency":%q,"amount_total":%d,"livemode":%t}}}`, eventLive, id, status, currency, total, eventLive)
					signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: []byte(payload), Secret: secret})
					req := httptest.NewRequest("POST", "/notify", strings.NewReader(payload))
					req.Header.Set("Stripe-Signature", signed.Header)
					rec := httptest.NewRecorder()
					router.ServeHTTP(rec, req)
					return rec.Code
				}
				assert.Equal(t, 400, notify("cs_fixture", "cny", "paid", 5000, live, "wrong"))
				assert.Equal(t, 400, notify("cs_fixture", "cny", "paid", 5000, !live, "whsec_fixture"))
				assert.Equal(t, 400, notify("cs_fixture", "usd", "paid", 5000, live, "whsec_fixture"))
				assert.Equal(t, 500, notify("cs_fixture", "cny", "paid", 4900, live, "whsec_fixture"))
				assert.Equal(t, 500, notify("cs_unknown", "cny", "paid", 5000, live, "whsec_fixture"))
				assert.Equal(t, 200, notify("cs_fixture", "cny", "unpaid", 5000, live, "whsec_fixture"))
				require.NoError(t, db.First(&user, user.Id).Error)
				require.Equal(t, 7, user.Quota)
				pending := order.Status
				mode := "sandbox"
				if live {
					mode = "live"
				}
				var failures fdeReconciliationFailures
				run := func(now time.Time) { failures.reconcileFDEOrders(t.Context(), mode, now, 0) }
				created := time.Unix(order.CreateTime, 0)
				getCount.Store(0)
				response.Store("{}")
				run(created.Add(119 * time.Second))
				require.Zero(t, getCount.Load())
				paid := fmt.Sprintf(`{"id":"cs_fixture","metadata":{"purpose":"xingzhi_wallet_v1"},"mode":"payment","status":"complete","payment_status":"paid","currency":"cny","amount_total":5000,"livemode":%t}`, live)
				now := created.Add(3 * time.Minute)
				pendingResponses := []struct {
					body   string
					alerts int32
				}{
					{"{}", 0},
					{strings.Replace(paid, "cs_fixture", "cs_other", 1), 1},
					{strings.Replace(paid, "5000", "5100", 1), 2},
					{strings.Replace(paid, "xingzhi_wallet_v1", "catalog", 1), 3},
					{strings.Replace(paid, "paid", "unpaid", 1), 3},
					{strings.Replace(paid, "cny", "usd", 1), 3},
					{strings.Replace(paid, fmt.Sprintf(":%t}", live), fmt.Sprintf(":%t}", !live), 1), 4},
				}
				var alerts, queryAlerts atomic.Int32
				collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var msg struct{ Reason string }
					assert.NoError(t, common.DecodeJson(r.Body, &msg))
					switch msg.Reason {
					case "reconciliation_deferred":
						alerts.Add(1)
					case "reconciliation_query_failed":
						queryAlerts.Add(1)
					}
					w.WriteHeader(http.StatusNoContent)
				}))
				defer collector.Close()
				t.Setenv("FDE_ALERT_LOCAL_PORT", strings.TrimPrefix(collector.URL, "http://127.0.0.1:"))
				failures.record(mode, 0, "pending_orders", os.ErrDeadlineExceeded)
				assert.Zero(t, queryAlerts.Load())
				failures.record(mode, 0, "pending_orders", os.ErrDeadlineExceeded)
				assert.EqualValues(t, 1, queryAlerts.Load())
				// Valid unpaid status breaks the streak even though the order is still pending.
				for _, tc := range pendingResponses {
					response.Store(tc.body)
					run(now)
					assert.Equal(t, tc.alerts, alerts.Load())
					var current model.TopUp
					require.NoError(t, db.First(&current, order.Id).Error)
					require.Equal(t, order.Status, current.Status)
				}
				require.EqualValues(t, len(pendingResponses), getCount.Load())
				failures.record(mode, 0, "pending_orders", os.ErrDeadlineExceeded)
				assert.EqualValues(t, 1, queryAlerts.Load())
				// A missed webhook must be recovered by polling alone.
				response.Store(paid)
				run(now)
				require.NoError(t, db.First(&order, order.Id).Error)
				if live {
					require.Equal(t, common.TopUpStatusSuccess, order.Status)
				} else {
					require.Equal(t, "sandbox_success", order.Status)
				}
				run(now)
				require.Equal(t, int32(8), getCount.Load())
				for range 2 {
					require.Equal(t, 200, notify("cs_fixture", "cny", "paid", 5000, live, "whsec_fixture"))
				}
				require.NoError(t, db.First(&order, order.Id).Error)
				require.NoError(t, db.First(&user, user.Id).Error)
				if live {
					assert.Equal(t, 3424665, user.Quota)
					assert.Equal(t, common.TopUpStatusSuccess, order.Status)
				} else {
					assert.Equal(t, 7, user.Quota)
					assert.Equal(t, "sandbox_success", order.Status)
					assert.Error(t, model.ManualCompleteTopUp(order.TradeNo, ""))
				}
				// Deliver the signed webhook while the poll is in flight. Its later
				// paid response must observe the completed row, not credit again.
				race := model.TopUp{UserId: user.Id, Amount: 50, Money: 50, PrincipalQuota: 3424658, CreateTime: order.CreateTime, PaymentMethod: model.PaymentMethodStripe, PaymentProvider: model.PaymentProviderStripe, TradeNo: "fde_" + mode + "_" + stripeTradeNo("cs_race"), Status: pending}
				_, raceErr := race.ReserveFDEOrder(model.VIPRules{PaymentCNY: "50.00"}, "cs_race", fdeLimits())
				require.NoError(t, raceErr)
				result := make(chan int, 1)
				duringLookup.Store(func() { result <- notify("cs_race", "cny", "paid", 5000, live, "whsec_fixture") })
				response.Store(strings.Replace(paid, "cs_fixture", "cs_race", 1))
				run(now)
				require.Len(t, result, 1)
				require.Equal(t, 200, <-result)
				require.NoError(t, db.First(&race, race.Id).Error)
				require.Equal(t, order.Status, race.Status)
				// A dropped connection cannot expire an unpaid order. Only the
				// next definitive Stripe response can move it out of pending.
				expired := model.TopUp{UserId: user.Id, Amount: 50, Money: 50, PrincipalQuota: 3424658, CreateTime: order.CreateTime, PaymentMethod: model.PaymentMethodStripe, PaymentProvider: model.PaymentProviderStripe, TradeNo: "fde_" + mode + "_" + stripeTradeNo("cs_expired"), Status: pending}
				_, expiredErr := expired.ReserveFDEOrder(model.VIPRules{PaymentCNY: "50.00"}, "cs_expired", fdeLimits())
				require.NoError(t, expiredErr)
				response.Store("")
				run(now)
				require.NoError(t, db.First(&expired, expired.Id).Error)
				require.Equal(t, pending, expired.Status)
				response.Store(strings.NewReplacer("cs_fixture", "cs_expired", "complete", "expired", "paid", "unpaid").Replace(paid))
				run(now)
				require.NoError(t, db.First(&expired, expired.Id).Error)
				require.Equal(t, strings.Replace(pending, "pending", "expired", 1), expired.Status)
				require.NoError(t, db.First(&user, user.Id).Error)
				if live {
					assert.Equal(t, 7+2*3424658, user.Quota)
				} else {
					assert.Equal(t, 7, user.Quota)
				}

			})
		})
	}
}

// Stripe can deliver consulting and wallet events to both sandbox endpoints.
// Even a valid signature must not turn a consulting payment into wallet funds.
func TestFDECheckoutIgnoresConsultingPayments(t *testing.T) {
	t.Setenv("FDE_STRIPE_SECRET_KEY", "rk_test_fixture")
	t.Setenv("FDE_STRIPE_WEBHOOK_SECRET", "whsec_wallet_fixture")
	router := gin.New()
	router.POST("/notify", FDEStripeWebhook)
	for _, kind := range []string{"catalog", "custom_amount"} {
		payload := fmt.Sprintf(`{"livemode":false,"type":"checkout.session.completed","data":{"object":{"id":"cs_test_consulting","metadata":{"kind":%q},"mode":"payment","status":"complete","payment_status":"paid","currency":"cny","amount_total":5000,"livemode":false}}}`, kind)
		signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: []byte(payload), Secret: "whsec_wallet_fixture"})
		req := httptest.NewRequest(http.MethodPost, "/notify", strings.NewReader(payload))
		req.Header.Set("Stripe-Signature", signed.Header)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
	}
}

func TestFDEWalletAdjustments(t *testing.T) {
	t.Setenv("FDE_STRIPE_WEBHOOK_SECRET", "whsec_local")
	t.Setenv("FDE_STRIPE_SECRET_KEY", "rk_test_local")
	t.Setenv("FDE_STRIPE_LIVE", "false")
	alerts := make(chan string, 128)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/stripe-wallet", r.URL.Path)
		var msg struct{ Mode, Reason string }
		assert.NoError(t, common.DecodeJson(r.Body, &msg))
		assert.Equal(t, "sandbox", msg.Mode)
		alerts <- msg.Reason
		w.WriteHeader(http.StatusNoContent)
	}))
	defer collector.Close()
	t.Setenv("FDE_ALERT_LOCAL_PORT", strings.TrimPrefix(collector.URL, "http://127.0.0.1:"))
	backend := stripe.GetBackend(stripe.APIBackend)
	defer stripe.SetBackend(stripe.APIBackend, backend)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/v1/checkout/sessions", r.URL.Path)
		pi := r.URL.Query().Get("payment_intent")
		purpose := "xingzhi_wallet_v1"
		if pi == "pi_other" {
			purpose = "consulting"
		}
		if pi == "pi_mismatch" {
			pi = "pi_wrong"
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"object":"list","data":[{"id":"cs_test_wallet","livemode":false,"currency":"cny","mode":"payment","amount_total":1000,"status":"complete","payment_status":"paid","payment_intent":%q,"metadata":{"purpose":%q}}]}`, pi, purpose)
	}))
	defer api.Close()
	stripe.SetBackend(stripe.APIBackend, stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{URL: &api.URL, MaxNetworkRetries: stripe.Int64(0)}))
	router := gin.New()
	router.POST("/notify", FDEStripeWebhook)
	forEachPaymentDatabase(t, []any{&model.User{}, &model.TopUp{}, &model.Log{}}, func(t *testing.T, db *gorm.DB) {
		u := model.User{Username: "sandbox-user", Quota: 123}
		require.NoError(t, db.Create(&u).Error)
		order := model.TopUp{UserId: u.Id, TradeNo: "fde_sandbox_" + stripeTradeNo("cs_test_wallet"), Amount: 10, PaymentProvider: "stripe", PaymentMethod: "stripe", PrincipalQuota: 10001, Status: model.FDESandboxPending}
		_, err := order.ReserveFDEOrder(model.VIPRules{}, "cs_test_wallet", model.FDELimits{})
		require.NoError(t, err)
		post := func(typ, id, status, pi string, amount, created int, secret string) int {
			object := "refund"
			if strings.HasPrefix(typ, "charge.dispute.") {
				object = "dispute"
			}
			raw := fmt.Sprintf(`{"object":"event","id":"evt_%d","created":%d,"livemode":false,"type":%q,"data":{"object":{"id":%q,"object":%q,"currency":"cny","payment_intent":%q,"amount":%d,"status":%q}}}`, created, created, typ, id, object, pi, amount, status)
			req := httptest.NewRequest("POST", "/notify", strings.NewReader(raw))
			signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: []byte(raw), Secret: secret})
			req.Header.Set("Stripe-Signature", signed.Header)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			return rec.Code
		}
		require.Equal(t, 400, post("refund.created", "re_a", "succeeded", "pi_ok", 200, 1, "wrong"))
		require.Equal(t, 200, post("refund.created", "re_a", "succeeded", "pi_other", 200, 1, "whsec_local"))
		require.Equal(t, 503, post("refund.created", "re_a", "succeeded", "pi_mismatch", 200, 1, "whsec_local"))
		require.Equal(t, 503, post("refund.created", "re_a", "succeeded", "pi_ok", 200, 1, "whsec_local"))
		require.NoError(t, model.SettleFDETopUp(order.TradeNo, 10, common.TopUpStatusSuccess, "", true))
		for _, tc := range []struct {
			typ, id, status string
			fen, created    int
			reversed, held  int64
			quota           int
		}{
			{"refund.created", "re_a", "succeeded", 200, 1, 200, 0, 2000},
			{"refund.updated", "re_a", "succeeded", 200, 2, 200, 0, 2000},
			{"charge.dispute.created", "du_a", "needs_response", 1000, 3, 200, 800, 10001},
			{"charge.dispute.funds_withdrawn", "du_a", "needs_response", 1000, 3, 200, 800, 10001},
			{"charge.dispute.closed", "du_a", "won", 1000, 5, 200, 0, 2000},
			{"charge.dispute.funds_reinstated", "du_a", "won", 1000, 5, 200, 0, 2000},
			{"charge.dispute.updated", "du_a", "under_review", 1000, 4, 200, 0, 2000},
			{"refund.created", "re_b", "pending", 300, 6, 200, 0, 2000},
			{"refund.updated", "re_b", "succeeded", 300, 7, 500, 0, 5001},
			{"refund.failed", "re_b", "failed", 300, 8, 200, 0, 2000},
			{"charge.dispute.closed", "dp_b", "lost", 500, 9, 700, 0, 7001},
			{"refund.created", "re_c", "succeeded", 800, 10, 1000, 0, 10001},
		} {
			for range 2 {
				require.Equal(t, 200, post(tc.typ, tc.id, tc.status, "pi_ok", tc.fen, tc.created, "whsec_local"))
			}
			require.NoError(t, db.First(&order, order.Id).Error)
			var snap model.FDEOrderSnapshot
			require.NoError(t, common.UnmarshalJsonStr(order.VIPSnapshot, &snap))
			assert.Equal(t, tc.reversed, snap.ReversedFen)
			assert.Equal(t, tc.held, snap.HeldFen)
			assert.Equal(t, tc.quota, snap.WithheldQuota)
		}
		require.NoError(t, db.First(&u, u.Id).Error)
		assert.Equal(t, 123, u.Quota)
		assert.Zero(t, u.VIPPrincipal)
		var reasons []string
		for len(alerts) > 0 {
			reasons = append(reasons, <-alerts)
		}
		assert.Equal(t, []string{"signature_or_mode_rejected", "adjustment_session_mismatch", "adjustment_deferred", "refund_succeeded", "dispute_needs_response", "dispute_won", "refund_pending", "refund_succeeded", "refund_failed", "dispute_lost", "refund_succeeded"}, reasons)
	})
}

func TestFDEWalletBalanceAndLimits(t *testing.T) {
	forEachPaymentDatabase(t, []any{&model.User{}, &model.TopUp{}, &model.Referral{}, &model.ReferralPayment{}}, func(t *testing.T, db *gorm.DB) {
		u := model.User{Username: "wallet-fixture", Quota: 11005, InviterId: 101}
		require.NoError(t, db.Create(&u).Error)
		require.NoError(t, db.Table("users").Where("id = ?", u.Id).Update("vip_principal", 10000).Error)
		raw, err := common.Marshal(model.FDEOrderSnapshot{SessionID: "cs_fixture"})
		require.NoError(t, err)
		o := model.TopUp{UserId: u.Id, TradeNo: "fde_live_" + stripeTradeNo("cs_fixture"), Amount: 100, PrincipalQuota: 10000, BonusQuota: 1000, PaymentProvider: "stripe", PaymentMethod: "stripe", Status: common.TopUpStatusSuccess, CompleteTime: common.GetTimestamp(), VIPSnapshot: string(raw)}
		require.NoError(t, db.Create(&o).Error)
		referral := model.Referral{Invitee: u.Id, Inviter: u.InviterId, Unit: "100", MinimumFen: 1, RateBPS: 500, CapFen: 2000, Pending: 500, Target: 500, NetFen: 10000}
		require.NoError(t, db.Create(&referral).Error)
		p := model.ReferralPayment{TopUpID: o.Id, ReferralID: referral.ID, PaidFen: 10000, Pending: 500, Due: common.GetTimestamp() + 3600}
		require.NoError(t, db.Create(&p).Error)
		for i, tc := range []struct {
			id, status string
			fen        int64
			balance    int
			vip        int64
			pending    int
		}{
			{"re_1", "succeeded", 2000, 8805, 8000, 400},
			{"du_1", "needs_response", 9000, 5, 0, 0},
			{"du_1", "won", 9000, 8805, 8000, 400},
			{"dp_2", "lost", 8000, 5, 0, 0},
		} {
			for j := range 2 {
				res, err := model.ApplyFDEChange(o.TradeNo, "cs_fixture", tc.id, model.FDEChange{Fen: tc.fen, Status: tc.status, Created: int64(i + 1)}, 10000, false)
				require.NoError(t, err)
				assert.Equal(t, j == 0, res.Changed)
			}
			require.NoError(t, db.First(&u, u.Id).Error)
			assert.Equal(t, tc.balance, u.Quota)
			assert.Equal(t, tc.vip, u.VIPPrincipal)
			require.NoError(t, db.First(&referral, referral.ID).Error)
			assert.Equal(t, tc.pending, referral.Pending)
		}
		next := model.TopUp{UserId: u.Id, Amount: 500, PrincipalQuota: 1000, Status: model.FDESandboxPending, PaymentProvider: "stripe", PaymentMethod: "stripe"}
		limits := model.FDELimits{Single: 500, Warn: 1000, Pending: 5}
		for i := range 3 {
			item := next
			item.TradeNo = "fde_sandbox_" + stripeTradeNo(fmt.Sprintf("cs_%d", i))
			warn, err := item.ReserveFDEOrder(model.VIPRules{}, fmt.Sprintf("cs_%d", i), limits)
			require.NoError(t, err)
			assert.Equal(t, i == 2, warn)
		}
		limits.Daily = 1500
		require.ErrorIs(t, next.CheckFDELimits(limits), model.ErrTopUpQuotaLimitExceeded)
		limits.Daily = 0
		limits.Pending = 3
		require.ErrorIs(t, next.CheckFDELimits(limits), model.ErrTopUpQuotaLimitExceeded)
		require.NoError(t, model.SettleFDETopUp("fde_sandbox_"+stripeTradeNo("cs_0"), 500, common.TopUpStatusExpired, "", true))
		require.NoError(t, next.CheckFDELimits(limits))
		// Two simultaneously submitted orders must not both acquire the last slot.
		var wg sync.WaitGroup
		var results [2]error
		for i := range results {
			wg.Go(func() {
				id := fmt.Sprintf("cs_parallel_%d", i)
				candidate := next
				candidate.TradeNo = "fde_sandbox_" + stripeTradeNo(id)
				_, results[i] = candidate.ReserveFDEOrder(model.VIPRules{}, id, limits)
			})
		}
		wg.Wait()
		require.True(t, (results[0] == nil) != (results[1] == nil), "exactly one reservation must succeed: %v", results)
		require.ErrorIs(t, next.CheckFDELimits(limits), model.ErrTopUpQuotaLimitExceeded)
		limits.Pending = 0
		limits.Single = 200
		require.ErrorIs(t, next.CheckFDELimits(limits), model.ErrTopUpQuotaLimitExceeded)
		limits.Single = 500
		limits.Daily = 2000
		require.NoError(t, next.CheckFDELimits(limits))
		require.NoError(t, model.SettleFDETopUp("fde_sandbox_"+stripeTradeNo("cs_1"), 500, common.TopUpStatusSuccess, "", true))
		limits.Daily = 1500
		require.ErrorIs(t, next.CheckFDELimits(limits), model.ErrTopUpQuotaLimitExceeded)
		require.NoError(t, db.Model(&model.TopUp{}).Where("trade_no = ?", "fde_sandbox_"+stripeTradeNo("cs_1")).Update("complete_time", common.GetTimestamp()-86401).Error)
		require.NoError(t, next.CheckFDELimits(limits))

	})
}

func TestInvitationCheck(t *testing.T) {
	t.Setenv("STARLACE_COMMERCE", "true")
	t.Setenv("STARLACE_COMMERCE_FLAG", "")
	t.Setenv("ORDINARY_REFERRALS_ENABLED", "true")
	t.Setenv("FDE_STRIPE_LIVE", "true")
	t.Setenv("FDE_STRIPE_WEBHOOK_SECRET", "whsec_fixture")
	t.Setenv("FDE_STRIPE_SECRET_KEY", "sk_live_fixture")
	forEachPaymentDatabase(t, []any{&model.User{}, &model.CommerceAccount{}}, func(t *testing.T, db *gorm.DB) {
		user := model.User{Username: "inviter", AffCode: "sameLink", Status: common.UserStatusEnabled}
		require.NoError(t, db.Create(&user).Error)
		router := gin.New()
		router.GET("/api/invitation/check", InvitationCheck)
		check := func(code, want string) {
			t.Helper()
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/invitation/check?code="+code, nil))
			require.Equal(t, http.StatusOK, w.Code)
			assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			assert.JSONEq(t, `{"success":true,"message":"","data":`+want+`}`, w.Body.String())
		}
		check("sameLink", `{"valid":true}`)
		require.NoError(t, db.Create(&model.CommerceAccount{UserID: user.Id, Partner: true}).Error)
		check("sameLink", `{"valid":true,"first_bonus_fen":1000}`)
		check("unknown", `{"valid":false}`)
		t.Setenv("FDE_STRIPE_SECRET_KEY", "sk_test_fixture")
		check("sameLink", `{"valid":true}`)
		t.Setenv("FDE_STRIPE_SECRET_KEY", "sk_live_fixture")
		t.Setenv("ORDINARY_REFERRALS_ENABLED", "false")
		check("sameLink", `{"valid":false}`)
		t.Setenv("ORDINARY_REFERRALS_ENABLED", "true")
		require.NoError(t, db.Model(&user).Update("status", common.UserStatusDisabled).Error)
		check("sameLink", `{"valid":false}`)
	})
}

func TestFDECommerce(t *testing.T) {
	t.Setenv("STARLACE_COMMERCE", "true")
	flag := t.TempDir() + "/commerce.enabled"
	t.Setenv("STARLACE_COMMERCE_FLAG", flag)
	require.False(t, model.CommerceEnabled())
	require.NoError(t, os.WriteFile(flag, []byte("false"), 0600))
	require.False(t, model.CommerceEnabled())
	require.NoError(t, os.WriteFile(flag, []byte("true\n"), 0600))
	require.True(t, model.CommerceEnabled())
	t.Setenv("ORDINARY_REFERRALS_ENABLED", "true")
	oldQ, oldRate := common.QuotaPerUnit, operation_setting.USDExchangeRate
	common.QuotaPerUnit, operation_setting.USDExchangeRate = 100, 1
	t.Cleanup(func() { common.QuotaPerUnit, operation_setting.USDExchangeRate = oldQ, oldRate })
	models := []any{&model.User{}, &model.CommerceAccount{}, &model.CommerceAction{}, &model.TopUp{}, &model.Referral{}, &model.ReferralPayment{}, &model.Log{}}
	forEachPaymentDatabase(t, models, func(t *testing.T, db *gorm.DB) {
		require.NoError(t, db.AutoMigrate(models...))
		if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
			// Simulate an upgrade with existing v1 referrals and rewards.
			r := model.Referral{Invitee: 500, Inviter: 501, Pending: 123}
			require.NoError(t, db.Create(&r).Error)
			require.NoError(t, db.Create(&model.ReferralPayment{ReferralID: r.ID, TopUpID: 500, Pending: 123}).Error)
			require.NoError(t, db.Migrator().DropColumn(&r, "Campaign"))
			require.NoError(t, db.Migrator().DropColumn(&r, "FirstOrderID"))
			require.NoError(t, db.Migrator().DropColumn(&r, "FirstPaidAt"))
			require.NoError(t, db.Migrator().DropColumn(&r, "IgnoreBefore"))
			require.NoError(t, db.Migrator().DropColumn(&model.TopUp{}, "PartnerBonusFen"))
			require.NoError(t, db.Migrator().DropColumn(&model.TopUp{}, "FixedAmounts"))
			for _, c := range []string{"FullQuota", "CashFen"} {
				require.NoError(t, db.Migrator().DropColumn(&model.ReferralPayment{}, c))
			}
			require.NoError(t, db.Migrator().DropTable(&model.CommerceAction{}, &model.CommerceAccount{}))
			for range 2 {
				require.NoError(t, db.AutoMigrate(models...))
			}
			var p model.ReferralPayment
			require.NoError(t, db.Where("top_up_id = ?", 500).First(&p).Error)
			assert.Equal(t, 123, p.Pending)
			assert.True(t, db.Migrator().HasIndex(&model.CommerceAction{}, "Reference"))
		}
		const start int64 = 1700000000
		const end = start + 90*86400
		for id := range 4 {
			require.NoError(t, db.Create(&model.User{Id: id + 1, Username: fmt.Sprintf("user%d", id), AffCode: fmt.Sprintf("aff%d", id), CreatedAt: start, Status: common.UserStatusEnabled}).Error)
		}
		bind := model.CommerceAction{Actor: 99, UserID: 2, Action: "bind", InviterID: 1, Retroactive: true}
		require.NoError(t, model.ApplyCommerceAction(bind))
		require.Error(t, model.ApplyCommerceAction(bind))
		require.Error(t, model.ApplyCommerceAction(model.CommerceAction{Actor: 99, UserID: 1, Action: "bind", InviterID: 2}))
		require.NoError(t, model.ApplyCommerceAction(model.CommerceAction{Actor: 99, UserID: 1, Action: "partner"}))
		reserve := func(user int, amount int64, session string) (model.TopUp, error) {
			o := model.TopUp{UserId: user, Amount: amount, TradeNo: "fde_live_" + stripeTradeNo(session), PrincipalQuota: int(amount * 100), CreateTime: start, Status: common.TopUpStatusPending, PaymentMethod: model.PaymentMethodStripe, PaymentProvider: model.PaymentProviderStripe}
			_, err := o.ReserveFDEOrder(model.VIPRules{PaymentCNY: fmt.Sprintf("%d.00", amount), Enabled: true}, session, model.FDELimits{})
			return o, err
		}
		pay := func(o model.TopUp, at int64) {
			t.Helper()
			for range 2 {
				require.NoError(t, model.SettleFDETopUp(o.TradeNo, o.Amount, common.TopUpStatusSuccess, "", false, at))
			}
		}
		require.NoError(t, db.Create(&model.TopUp{TradeNo: "fde_live_stripe_abc", UserId: 2, Amount: 100, Status: common.TopUpStatusSuccess, PaymentMethod: model.PaymentMethodStripe, PaymentProvider: model.PaymentProviderStripe}).Error)
		trial, err := reserve(2, 30, "cs_trial")
		require.NoError(t, err)
		_, err = reserve(2, 100, "cs_block")
		require.ErrorIs(t, err, model.ErrTopUpQuotaLimitExceeded)
		pay(trial, start)
		for _, amount := range []int64{30, 99, 1000} {
			_, err = reserve(2, amount, "cs_block")
			require.ErrorIs(t, err, model.ErrTopUpQuotaLimitExceeded)
		}
		retail, err := reserve(2, 100, "cs_retail")
		require.NoError(t, err)
		require.NoError(t, model.ApplyCommerceAction(model.CommerceAction{Actor: 99, UserID: 2, Action: "upgrade"}))
		amounts, err := model.FixedTopUpAmounts(2, false)
		require.NoError(t, err)
		assert.Equal(t, []int64{1000, 2000, 5000}, amounts)
		// Reconciliation occurs after the 90 day window, but the actual event
		// occurred inside it. Neither a different session nor Checkout creation counts.
		require.ErrorIs(t, model.SettleFDETopUp(retail.TradeNo, 100, common.TopUpStatusSuccess, "", false), model.ErrPaymentMethodMismatch)
		t.Setenv("FDE_STRIPE_SECRET_KEY", "sk_live_local_fixture")
		const sessionBody = `{"object":"checkout.session","id":"cs_retail","created":1700000001,"livemode":true,"mode":"payment","currency":"cny","amount_total":10000,"status":"complete","payment_status":"paid","metadata":{"purpose":"xingzhi_wallet_v1"}}`
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1/checkout/sessions/cs_retail":
				fmt.Fprint(w, sessionBody)
			case "/v1/events":
				fmt.Fprintf(w, `{"object":"list","has_more":false,"data":[{"type":"checkout.session.completed","livemode":true,"created":%d,"data":{"object":%s}},{"type":"checkout.session.async_payment_succeeded","livemode":true,"created":%d,"data":{"object":%s}}]}`, end, strings.Replace(sessionBody, "cs_retail", "cs_other", 1), end-2, sessionBody)
			default:
				t.Errorf("unexpected endpoint %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()
		backend := stripe.GetBackend(stripe.APIBackend)
		defer stripe.SetBackend(stripe.APIBackend, backend)
		stripe.SetBackend(stripe.APIBackend, stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{URL: &server.URL, MaxNetworkRetries: stripe.Int64(0)}))
		new(fdeReconciliationFailures).reconcileFDEOrders(t.Context(), "live", time.Unix(end+3600, 0), 0)
		require.NoError(t, db.First(&retail, retail.Id).Error)
		assert.Equal(t, end-2, retail.CompleteTime)
		pay(retail, end+3600)
		corp, err := reserve(2, 5000, "cs_corporate")
		require.NoError(t, err)
		pay(corp, end-1)
		late, err := reserve(2, 1000, "cs_late")
		require.NoError(t, err)
		pay(late, end)
		summary, err := model.GetReferralSummary(1, 0)
		require.NoError(t, err)
		assert.EqualValues(t, 11000, summary.Pending)
		require.NoError(t, model.SettleReferrals(end+86400))
		for range 2 {
			_, err = model.ApplyFDEChange(retail.TradeNo, "cs_retail", "re_partial", model.FDEChange{Status: "succeeded", Fen: 2500, Created: end + 86401}, 10000, false)
			require.NoError(t, err)
		}
		var inviter model.User
		require.NoError(t, db.First(&inviter, 1).Error)
		assert.Equal(t, 10750, inviter.Quota)
		paid, err := model.NetPaidFen(2)
		require.NoError(t, err)
		assert.EqualValues(t, 610500, paid)
		for _, id := range []int{3, 4} {
			cs := fmt.Sprintf("cs_partner_%d", id)
			o, err := reserve(id, 200, cs)
			require.NoError(t, err)
			pay(o, end+123)
			bind.UserID, bind.Retroactive = id, id == 3
			require.NoError(t, model.ApplyCommerceAction(bind))
		}
		info, err := model.GetCommerceInfo(1)
		require.NoError(t, err)
		assert.EqualValues(t, 1000, info.CashFen)
		ref := "receipt01"
		settlement := model.CommerceAction{Actor: 99, UserID: 1, Action: "settle", AmountFen: 500, Reference: &ref}
		require.NoError(t, model.ApplyCommerceAction(settlement))
		require.Error(t, model.ApplyCommerceAction(settlement))
		_, err = model.ApplyFDEChange("fde_live_"+stripeTradeNo("cs_partner_3"), "cs_partner_3", "re_cash", model.FDEChange{Status: "succeeded", Fen: 15000, Created: end + 500}, 20000, false)
		require.NoError(t, err)
		info, err = model.GetCommerceInfo(1)
		require.NoError(t, err)
		assert.EqualValues(t, -250, info.CashFen)
		summary, err = model.GetReferralSummary(1, 0)
		require.NoError(t, err)
		require.Len(t, summary.Items, 3)
		assert.Equal(t, "partner", summary.Items[1].Campaign)
		assert.EqualValues(t, 250, summary.Items[1].CashFen)
		assert.EqualValues(t, 500, info.SettledFen)
		var retro model.User
		require.NoError(t, db.First(&retro, 3).Error)
		assert.Equal(t, 5250, retro.Quota) // ¥50 retained plus ¥2.50 of the retroactive bonus
		paid, err = model.NetPaidFen(3)
		require.NoError(t, err)
		assert.EqualValues(t, 5000, paid)
		var gifted model.TopUp
		require.NoError(t, db.Where("user_id = ?", 3).First(&gifted).Error)
		assert.EqualValues(t, 250, gifted.PartnerBonusFen)
		assert.Equal(t, 1000, gifted.BonusQuota)
		offer, _, err := model.FirstBonusOffer(db, 4)
		require.NoError(t, err)
		assert.Zero(t, offer)

		if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
			invitee := model.User{Id: 5, Username: "partner-signup", InviterId: 1, CreatedAt: start}
			require.NoError(t, invitee.Insert(1))
			var campaign model.Referral
			require.NoError(t, db.Where("invitee = ?", invitee.Id).First(&campaign).Error)
			assert.Equal(t, "partner", campaign.Campaign)
			assert.Zero(t, campaign.Ends)
			results := make(chan error, 2)
			for n := range 2 {
				go func() { _, err := reserve(invitee.Id, 30, fmt.Sprintf("cs_trial_%d", n)); results <- err }()
			}
			successes := 0
			for range 2 {
				if err := <-results; err == nil {
					successes++
				} else {
					assert.ErrorIs(t, err, model.ErrTopUpQuotaLimitExceeded)
				}
			}
			require.Equal(t, 1, successes)
			var first model.TopUp
			require.NoError(t, db.Where("user_id = ?", invitee.Id).First(&first).Error)
			pay(first, start+1)
			info, err = model.GetCommerceInfo(1)
			require.NoError(t, err)
			assert.EqualValues(t, -250, info.CashFen)
			offer, q, err := model.FirstBonusOffer(db, invitee.Id)
			require.NoError(t, err)
			assert.EqualValues(t, 1000, offer)
			assert.Equal(t, 1000, q)
			require.NoError(t, model.ApplyCommerceAction(model.CommerceAction{Actor: 99, UserID: invitee.Id, Action: "upgrade"}))
			earlier, err := reserve(invitee.Id, 1000, "cs_earlier")
			require.NoError(t, err)
			later, err := reserve(invitee.Id, 2000, "cs_later")
			require.NoError(t, err)
			assert.EqualValues(t, 1000, later.FirstBonusFen)
			pay(later, start+3)
			offer, _, err = model.FirstBonusOffer(db, invitee.Id)
			require.NoError(t, err)
			assert.Zero(t, offer)
			_, err = model.ApplyFDEChange(later.TradeNo, "cs_later", "re_later", model.FDEChange{Status: "succeeded", Fen: 100000, Created: start + 4}, 200000, false)
			require.NoError(t, err)
			pay(earlier, start+2) // the bonus must move from the half-refunded order
			var recipient model.User
			require.NoError(t, db.First(&recipient, invitee.Id).Error)
			assert.Equal(t, invitee.Quota+204000, recipient.Quota)
			require.NoError(t, db.First(&later, later.Id).Error)
			require.NoError(t, db.First(&earlier, earlier.Id).Error)
			assert.Zero(t, later.BonusQuota)
			assert.Zero(t, later.PartnerBonusFen)
			assert.EqualValues(t, 1000, earlier.PartnerBonusFen)
			for range 2 {
				_, err = model.ApplyFDEChange(earlier.TradeNo, "cs_earlier", "re_earlier", model.FDEChange{Status: "succeeded", Fen: 100000, Created: start + 5}, 100000, false)
				require.NoError(t, err)
			}
			require.NoError(t, db.First(&recipient, invitee.Id).Error)
			assert.Equal(t, invitee.Quota+103000, recipient.Quota)
			info, err = model.GetCommerceInfo(1)
			require.NoError(t, err)
			assert.EqualValues(t, 4750, info.CashFen)
			offer, _, err = model.FirstBonusOffer(db, invitee.Id)
			require.NoError(t, err)
			assert.Zero(t, offer)
			next, err := reserve(4, 100, "cs_no_retro")
			require.NoError(t, err)
			pay(next, common.GetTimestamp()+2)
			var excluded model.User
			require.NoError(t, db.First(&excluded, 4).Error)
			assert.Equal(t, 30000, excluded.Quota)
			require.NoError(t, db.Create(&model.User{Id: 6, Username: "late-bind", AffCode: "late", CreatedAt: start}).Error)
			delayed, err := reserve(6, 100, "cs_pre_bind")
			require.NoError(t, err)
			bind.UserID, bind.Retroactive = 6, false
			require.NoError(t, model.ApplyCommerceAction(bind))
			after, err := reserve(6, 100, "cs_after_bind")
			require.NoError(t, err)
			pay(after, common.GetTimestamp()+1)
			pay(delayed, start+10)
			var bound model.User
			require.NoError(t, db.First(&bound, 6).Error)
			assert.Equal(t, 20000, bound.Quota)
			info, err = model.GetCommerceInfo(1)
			require.NoError(t, err)
			assert.EqualValues(t, 5750, info.CashFen)

		}
	})
}

// A shared Stripe account can deliver the same live-mode shopping event to
// both endpoints. Even matching a pending wallet session must not bypass the
// purpose check. Only the local Stripe fixture below receives SDK requests.
func TestFDELiveCatalogCannotSettleWalletOrReferrals(t *testing.T) {
	const secret = "whsec_local_catalog_isolation"
	t.Setenv("FDE_STRIPE_WEBHOOK_SECRET", secret)
	t.Setenv("FDE_STRIPE_SECRET_KEY", "rk_live_local_catalog_fixture")
	t.Setenv("FDE_STRIPE_LIVE", "true")
	t.Setenv("FDE_ALERT_LOCAL_PORT", "")
	t.Setenv("STARLACE_COMMERCE", "true")
	t.Setenv("STARLACE_COMMERCE_FLAG", "")
	t.Setenv("ORDINARY_REFERRALS_ENABLED", "true")
	oldRate, oldQuota := operation_setting.USDExchangeRate, common.QuotaPerUnit
	operation_setting.USDExchangeRate, common.QuotaPerUnit = 1, 100
	t.Cleanup(func() { operation_setting.USDExchangeRate, common.QuotaPerUnit = oldRate, oldQuota })
	models := []any{&model.User{}, &model.TopUp{}, &model.Log{}, &model.Referral{}, &model.ReferralPayment{}, &model.CommerceAccount{}, &model.CommerceAction{}}
	forEachPaymentDatabase(t, models, func(t *testing.T, db *gorm.DB) {
		const wallet = "xingzhi_wallet_v1"
		const catalog = "arcbridge_catalog_v1"
		const webhookPath = "/api/stripe/fde-webhook"
		const checkoutPath = "/api/user/stripe/pay"
		const paidAt int64 = 1700000020
		var issued atomic.Int32
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/v1/checkout/sessions", r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			switch r.Method {
			case http.MethodPost:
				assert.Equal(t, wallet, r.FormValue("metadata[purpose]"))
				assert.Equal(t, "10000", r.FormValue("line_items[0][price_data][unit_amount]"))
				fmt.Fprintf(w, `{"id":"cs_wallet_%d","url":"https://checkout.stripe.com/c/pay/local","livemode":true,"currency":"cny","amount_total":10000}`, issued.Add(1))
			case http.MethodGet:
				pi := r.URL.Query().Get("payment_intent")
				id := strings.TrimPrefix(pi, "pi_cart_")
				assert.Contains(t, []string{"1", "2"}, id)
				fmt.Fprintf(w, `{"object":"list","data":[{"id":"cs_wallet_%s","livemode":true,"currency":"cny","mode":"payment","amount_total":10000,"status":"complete","payment_status":"paid","payment_intent":%q,"metadata":{"purpose":%q}}]}`, id, pi, catalog)
			default:
				t.Errorf("unexpected Stripe method %s", r.Method)
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
		}))
		defer api.Close()
		original := stripe.GetBackend(stripe.APIBackend)
		defer stripe.SetBackend(stripe.APIBackend, original)
		stripe.SetBackend(stripe.APIBackend, stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{URL: &api.URL, MaxNetworkRetries: stripe.Int64(0)}))
		var buyer int
		routes := gin.New()
		routes.POST(checkoutPath, func(c *gin.Context) { c.Set("id", buyer); c.Set("role", common.RoleCommonUser) }, RequestStripePay)
		routes.POST(webhookPath, middleware.AnonymousRequestBodyLimit(), FDEStripeWebhook)
		notify := func(eventID, kind, object string) {
			t.Helper()
			payload := fmt.Sprintf(`{"object":"event","id":%q,"livemode":true,"type":%q,"created":%d,"data":{"object":%s}}`, eventID, kind, paidAt, object)
			signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: []byte(payload), Secret: secret})
			req := httptest.NewRequest(http.MethodPost, webhookPath, strings.NewReader(payload))
			req.Header.Set("Stripe-Signature", signed.Header)
			rec := httptest.NewRecorder()
			routes.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)
		}
		for _, n := range []int{1, 2} {
			buyer = n + 10
			for _, id := range []int{n, buyer} {
				require.NoError(t, db.Create(&model.User{Id: id, Username: fmt.Sprintf("isolation%d", id), AffCode: fmt.Sprintf("ref%d", id), Status: common.UserStatusEnabled, CreatedAt: paidAt - 10}).Error)
			}
			if n == 2 {
				require.NoError(t, model.ApplyCommerceAction(model.CommerceAction{UserID: n, Actor: 99, Action: "partner"}))
			}
			require.NoError(t, model.ApplyCommerceAction(model.CommerceAction{UserID: buyer, InviterID: n, Actor: 99, Action: "bind", Retroactive: true}))
			checkout := httptest.NewRecorder()
			routes.ServeHTTP(checkout, httptest.NewRequest(http.MethodPost, checkoutPath, strings.NewReader(`{"payment_method":"stripe_fde","amount":100}`)))
			require.Contains(t, checkout.Body.String(), "pay_link")
			session := fmt.Sprintf("cs_wallet_%d", n)
			completed := func(id, purpose string) string {
				return fmt.Sprintf(`{"object":"checkout.session","id":%q,"client_reference_id":"%d","livemode":true,"metadata":{"purpose":%q},"mode":"payment","status":"complete","payment_status":"paid","currency":"cny","amount_total":10000}`, id, buyer, purpose)
			}
			for range 2 {
				notify(fmt.Sprintf("evt_cart_%d", n), "checkout.session.completed", completed(fmt.Sprintf("cs_cart_%d", n), catalog))
				notify(fmt.Sprintf("evt_collision_%d", n), "checkout.session.async_payment_succeeded", completed(session, catalog))
			}
			var pending model.TopUp
			require.NoError(t, db.Where("user_id = ?", buyer).First(&pending).Error)
			assert.Equal(t, common.TopUpStatusPending, pending.Status)
			var u model.User
			require.NoError(t, db.First(&u, buyer).Error)
			assert.Zero(t, u.Quota)
			before, err := model.GetReferralSummary(n, 0)
			require.NoError(t, err)
			assert.Zero(t, before.Qualified)
			assert.Zero(t, before.Pending)
			assert.Zero(t, before.CashFen)
			offer, _, err := model.FirstBonusOffer(db, buyer)
			require.NoError(t, err)
			if n == 2 {
				assert.EqualValues(t, 1000, offer)
			} else {
				assert.Zero(t, offer)
			}
			for range 2 {
				notify(fmt.Sprintf("evt_wallet_%d", n), "checkout.session.completed", completed(session, wallet))
				notify(fmt.Sprintf("evt_cart_%d", n), "checkout.session.completed", completed(fmt.Sprintf("cs_cart_%d", n), catalog))
				notify(fmt.Sprintf("evt_refund_%d", n), "refund.updated", fmt.Sprintf(`{"object":"refund","id":"re_cart_%d","payment_intent":"pi_cart_%d","amount":10000,"currency":"cny","status":"succeeded","livemode":true}`, n, n))
			}
			require.NoError(t, model.SettleReferrals(paidAt+86400))
			require.NoError(t, db.First(&u, buyer).Error)
			paid, err := model.NetPaidFen(buyer)
			require.NoError(t, err)
			assert.EqualValues(t, 10000, paid)
			reward, err := model.GetReferralSummary(n, 0)
			require.NoError(t, err)
			assert.EqualValues(t, 1, reward.Qualified)
			assert.Zero(t, reward.Pending)
			var owner model.User
			require.NoError(t, db.First(&owner, n).Error)
			if n == 1 {
				assert.Equal(t, 10000, u.Quota)
				assert.Equal(t, 1000, owner.Quota)
				assert.EqualValues(t, 1000, reward.Credited)
				assert.Zero(t, reward.CashFen)
			} else {
				assert.Equal(t, 11000, u.Quota)
				assert.Zero(t, owner.Quota)
				assert.Zero(t, reward.Credited)
				assert.EqualValues(t, 500, reward.CashFen)
			}
		}
		for _, table := range []any{&model.TopUp{}, &model.ReferralPayment{}} {
			var count int64
			require.NoError(t, db.Model(table).Count(&count).Error)
			assert.EqualValues(t, 2, count)
		}
	})
}

func TestFDEOrderReportAccess(t *testing.T) {
	admin, legacy := setupAccessTokenAudit(t)
	_, browser := createAccessTokenTestSession(t, admin.Id, "catalog-report")
	const path = "/api/user/fde-orders"
	routes := gin.New()
	api := routes.Group(path, middleware.AdminAuth(), middleware.DisableCache())
	api.GET("", FDEOrders)
	api.GET("/:id", FDEOrders)
	previous := fdeReports
	t.Cleanup(func() { fdeReports = previous })
	fdeReports = func() (*gorm.DB, error) { return nil, fmt.Errorf("private connection information") }
	request := func(suffix, token string) *httptest.ResponseRecorder {
		return auditRequest(routes, http.MethodGet, path+suffix, token)
	}
	for _, suffix := range []string{"", "/" + strings.Repeat("a", 32)} {
		assert.Equal(t, 401, request(suffix, "").Code)
		assert.Equal(t, 403, request(suffix, legacy).Code)
		w := request(suffix, browser)
		require.Equal(t, 503, w.Code)
		assert.NotContains(t, w.Body.String(), "private connection")
		assert.Contains(t, w.Header().Get("Cache-Control"), "no-store")
	}
	for _, suffix := range []string{"?from=2026-02-29", "?from=2026-12-02&to=2026-12-01", "?currency=eur", "?status=other", "?order_id=%25", "?p=-1", "?page_size=101", "/invalid"} {
		assert.Equal(t, 400, request(suffix, browser).Code, suffix)
	}
	user := model.User{Username: "customer", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "customer"}
	require.NoError(t, model.DB.Create(&user).Error)
	_, ordinary := createAccessTokenTestSession(t, user.Id, "catalog-user")
	assert.Equal(t, 403, request("", ordinary).Code)
	assert.Equal(t, 403, request("/"+strings.Repeat("a", 32), ordinary).Code)

	// The integration fixture requires an isolated, migrated FDE database with
	// reporting.sql applied. Only a loopback PostgreSQL test database is writable.
	t.Run("postgres", func(t *testing.T) {
		dsn := os.Getenv("FDE_TEST_REPORT_OWNER_DSN")
		if dsn == "" {
			t.Skip("set FDE_TEST_REPORT_OWNER_DSN to run against the migrated test catalog")
		}
		u, err := url.Parse(dsn)
		require.NoError(t, err)
		require.True(t, net.ParseIP(u.Hostname()).IsLoopback() && strings.HasPrefix(u.Path, "/xz_order_"))
		owner, err := model.OpenFDEReports(dsn)
		require.NoError(t, err)
		ownerPool, err := owner.DB()
		require.NoError(t, err)
		defer ownerPool.Close()
		params := u.Query()
		params.Set("role", "fde_reporter")
		u.RawQuery = params.Encode()
		reader, err := model.OpenFDEReports(u.String())
		require.NoError(t, err)
		pool, err := reader.DB()
		require.NoError(t, err)
		defer pool.Close()
		fdeReports = func() (*gorm.DB, error) { return reader, nil }
		assert.Error(t, reader.Exec("SELECT request_hash FROM public.catalog_orders LIMIT 0").Error)
		assert.Error(t, reader.Exec("UPDATE fde_reporting.orders SET status = 'paid' WHERE false").Error)
		var count int64
		require.NoError(t, owner.Table("catalog_orders").Count(&count).Error)
		require.Zero(t, count, "report fixture requires an empty catalog")
		const items = `[{"id":"workshop","name":"Workshop","quantity":1,"unit_minor":10000}]`
		day := time.Date(2026, 12, 2, 0, 0, 0, 0, model.FDETimeZone)
		id := strings.Repeat("a", 32)
		require.NoError(t, owner.Transaction(func(tx *gorm.DB) error {
			for i, row := range []struct {
				status, currency string
				amount, paid     int64
			}{
				{"paid", "cny", 10000, day.Unix()}, {"paid", "cny", 20000, day.Unix() - 1}, {"paid", "sgd", 1900, day.AddDate(0, -1, 0).Unix()},
				{"pending", "sgd", 600, 0}, {"processing", "cny", 3000, 0}, {"expired", "cny", 5000, 0}, {"failed", "cny", 4000, 0},
			} {
				orderID := strings.Repeat(string("abcdef1"[i]), 32)
				record := map[string]any{"id": orderID, "request_hash": "test-" + orderID, "items": items, "status": row.status, "currency": row.currency, "amount_minor": row.amount, "created_at": day.Unix() - int64(i), "paid_at": row.paid, "contact_email": "buyer@example.org", "session_id": "cs_live_" + orderID}
				if i == 0 {
					record["payment_intent"] = "pi_fixture"
					record["settlement_currency"] = "sgd"
					record["fee_minor"] = 80
					record["net_minor"] = 1820
				}
				if err := tx.Table("catalog_orders").Create(record).Error; err != nil {
					return err
				}
			}
			for _, env := range []string{"test", "live"} {
				if err := tx.Table("stripe_events").Create(map[string]any{"event_id": "evt_report_" + env, "environment": env, "account": "arcbridge-live", "type": "checkout.session.completed", "created": day.Unix(), "session_id": "cs_live_" + id, "payment_status": "paid", "amount_minor": 10000, "currency": "cny", "received_at": day.UnixMilli()}).Error; err != nil {
					return err
				}
			}
			return nil
		}))
		defer func() {
			require.NoError(t, owner.Table("stripe_events").Where("event_id IN ?", []string{"evt_report_test", "evt_report_live"}).Delete(map[string]any{}).Error)
			require.NoError(t, owner.Table("catalog_orders").Where("request_hash LIKE ?", "test-%").Delete(map[string]any{}).Error)
		}()
		page, err := model.ReadFDEOrders(t.Context(), reader, model.FDEOrderFilter{Page: 1, PageSize: 2}, day)
		require.NoError(t, err)
		assert.Equal(t, model.FDEReceipts{Today: 10000, Month: 30000, Total: 30000}, page.Summary.CNY)
		assert.Equal(t, model.FDEReceipts{Total: 1900}, page.Summary.SGD)
		assert.Equal(t, int64(2), page.Summary.Pending)
		assert.Equal(t, int64(7), page.Total)
		require.Len(t, page.Items, 2)
		next, err := model.ReadFDEOrders(t.Context(), reader, model.FDEOrderFilter{Page: 2, PageSize: 2}, day)
		require.NoError(t, err)
		require.Len(t, next.Items, 2)
		assert.Equal(t, strings.Repeat("c", 32), next.Items[0].ID)
		empty, err := model.ReadFDEOrders(t.Context(), reader, model.FDEOrderFilter{Page: 1, PageSize: 2, Prefix: "ff00"}, day)
		require.NoError(t, err)
		assert.Empty(t, empty.Items)
		assert.Zero(t, empty.Total)
		assert.Equal(t, page.Summary, empty.Summary)
		w := request("?currency=cny&status=paid&from=2026-12-02&to=2026-12-02&order_id=AA", browser)
		require.Equal(t, 200, w.Code)
		assert.NotContains(t, w.Body.String(), "buyer@")
		assert.NotContains(t, w.Body.String(), "cs_live_")
		assert.NotContains(t, w.Body.String(), "request_hash")
		var list struct {
			Data model.FDEOrderPage `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &list))
		require.Len(t, list.Data.Items, 1)
		assert.Equal(t, "***@example.org", list.Data.Items[0].ContactEmail)
		assert.Equal(t, id, list.Data.Items[0].ID)
		assert.Equal(t, int64(1), list.Data.Total)
		assert.Equal(t, int64(30000), list.Data.Summary.CNY.Total)
		w = request("/"+id, browser)
		require.Equal(t, 200, w.Code)
		var result struct {
			Data model.FDEOrderDetail `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
		assert.Equal(t, "buyer@example.org", result.Data.ContactEmail)
		require.Len(t, result.Data.Items, 1)
		assert.Equal(t, int64(10000), result.Data.Items[0].UnitMinor)
		require.Len(t, result.Data.Events, 1)
		assert.Equal(t, "evt_report_live", result.Data.Events[0].EventID)
		assert.Equal(t, "pi_fixture", result.Data.PaymentIntent)
		assert.Equal(t, "sgd", result.Data.SettlementCurrency)
		require.NotNil(t, result.Data.NetMinor)
		assert.Equal(t, int64(1820), *result.Data.NetMinor)
		assert.Contains(t, request("/"+strings.Repeat("b", 32), browser).Body.String(), `"fee_minor":null`)
		assert.Equal(t, 404, request("/"+strings.Repeat("0", 32), browser).Code)
	})
}

func TestFDEFailureCauseRedaction(t *testing.T) {
	assert.Equal(t, "stripe_http_403", fdeFailureCause(&stripe.Error{HTTPStatusCode: 403, Msg: "sensitive response"}))
	assert.Equal(t, "timeout", fdeFailureCause(&url.Error{URL: "sensitive session URL", Err: os.ErrDeadlineExceeded}))
	assert.Equal(t, "other", fdeFailureCause(fmt.Errorf("sensitive database details")))
}
