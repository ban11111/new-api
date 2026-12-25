package controller

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
	"github.com/shopspring/decimal"
)

func topUpDiscounts() map[int]float64 {
	if common.CurrentLinePricing().Enabled {
		return map[int]float64{}
	}
	return operation_setting.GetPaymentSetting().AmountDiscount
}

func checkVIPQuote(c *gin.Context, id, principal int) error {
	rules := model.CurrentVIPRules()
	c.Set("vip_rules", rules)
	c.Set("quoted_principal", principal)
	if !rules.Enabled {
		return model.ValidateTopUpQuotaCapacity(id, principal)
	}
	total, err := model.VIPPrincipalForUser(id)
	if err != nil {
		return err
	}
	quote, err := rules.Quote(total, principal)
	if err != nil {
		return err
	}
	c.Set("vip_quote", quote)
	return model.ValidateTopUpQuotaCapacity(id, quote.Total)
}

// Store the same terms used to validate the order even when a payment
// gateway takes time to respond and an administrator edits rates meanwhile.
func insertQuotedTopUp(c *gin.Context, order *model.TopUp) error {
	rules, ok := c.Value("vip_rules").(model.VIPRules)
	if !ok {
		return model.ErrInvalidLinePricing
	}
	order.PrincipalQuota = c.GetInt("quoted_principal")
	if order.PrincipalQuota <= 0 {
		return model.ErrInvalidTopUpQuota
	}
	if common.CurrentLinePricing().Enabled {
		switch order.PaymentProvider {
		case model.PaymentProviderEpay:
			rules.PaymentCNY = decimal.NewFromFloat(order.Money).StringFixed(2)
		case model.PaymentProviderStripe:
			rules.PaymentCNY = decimal.NewFromFloat(order.Money).Mul(decimal.NewFromFloat(setting.StripeUnitPrice)).StringFixed(2)
		case model.PaymentProviderWaffo:
			rules.PaymentCNY = paymentCNY(order.Money, getWaffoCurrency())
		case model.PaymentProviderWaffoPancake:
			rules.PaymentCNY = paymentCNY(order.Money, "USD")
		case model.PaymentProviderCreem:
			rules.PaymentCNY = paymentCNY(order.Money, c.GetString("creem_currency"))
		}
	}
	return order.InsertWithRules(rules)
}

const minCNYTopUp = 10
const maxCNYTopUp = 5000

func rejectCNYAmount(c *gin.Context, amount int64) bool {
	if !common.CurrentLinePricing().Enabled {
		return false
	}
	if amount < minCNYTopUp {
		paymentError(c, common.NewMessage("Top-up amount cannot be less than {{min}}", map[string]any{"min": minCNYTopUp}))
		return true
	}
	if amount > maxCNYTopUp {
		paymentError(c, common.NewMessage("Top-up amount cannot exceed {{max}}", map[string]any{"max": maxCNYTopUp}))
		return true
	}
	return false
}

// Use the signed callback amount, never a client quote or the VIP gift.
// Unsupported or missing currency leaves the order ineligible for commission.
func confirmedCNY(raw, currency string, minor bool) string {
	if len(raw) > 32 || strings.ContainsAny(raw, "eE") {
		return ""
	}
	amount, err := decimal.NewFromString(raw)
	if err != nil || !amount.IsPositive() {
		return ""
	}
	if minor {
		amount = amount.Shift(-2)
	}
	if strings.EqualFold(currency, "USD") && operation_setting.ValidCNYRate(operation_setting.USDExchangeRate) {
		amount = amount.Mul(decimal.NewFromFloat(operation_setting.USDExchangeRate))
	} else if !strings.EqualFold(currency, "CNY") {
		return ""
	}
	return amount.StringFixed(2)
}

func GetTopUpInfo(c *gin.Context) {
	enableEpay := isEpayTopUpEnabled()
	enableStripe := isStripeTopUpEnabled()
	enableWaffo := isWaffoTopUpEnabled()
	enableWaffoPancake := isWaffoPancakeTopUpEnabled()

	payMethods := make([]map[string]string, 0, len(operation_setting.PayMethods))
	for _, method := range operation_setting.PayMethods {
		enabled := enableEpay
		switch method["type"] {
		case model.PaymentMethodStripe:
			enabled = enableStripe
		case model.PaymentMethodWaffo:
			enabled = enableWaffo
		case model.PaymentMethodWaffoPancake:
			enabled = enableWaffoPancake
		}
		if enabled {
			payMethods = append(payMethods, method)
		}
	}
	for _, method := range []struct {
		kind, name, color string
		minTopUp          int
		enabled           bool
	}{
		{kind: model.PaymentMethodStripe, name: "Stripe", color: "#635BFF", minTopUp: setting.StripeMinTopUp, enabled: enableStripe},
		{kind: model.PaymentMethodWaffoPancake, name: "Waffo Pancake", color: "#F97316", minTopUp: setting.WaffoPancakeMinTopUp, enabled: enableWaffoPancake},
		{kind: model.PaymentMethodWaffo, name: "Waffo (Global Payment)", color: "#3B82F6", minTopUp: setting.WaffoMinTopUp, enabled: enableWaffo},
	} {
		if !method.enabled || slices.ContainsFunc(payMethods, func(row map[string]string) bool {
			return row["type"] == method.kind
		}) {
			continue
		}
		payMethods = append(payMethods, map[string]string{
			"name":      method.name,
			"type":      method.kind,
			"color":     method.color,
			"min_topup": strconv.Itoa(method.minTopUp),
		})
	}

	data := gin.H{
		"amount_in_cny":              common.CurrentLinePricing().Enabled,
		"enable_online_topup":        enableEpay,
		"fde_stripe_mode":            fdeWalletMode(),
		"enable_stripe_topup":        enableStripe,
		"enable_creem_topup":         isCreemWebhookEnabled(),
		"enable_waffo_topup":         enableWaffo,
		"enable_waffo_pancake_topup": enableWaffoPancake,
		"enable_redemption":          true,
		"waffo_pay_methods": func() any {
			if enableWaffo {
				return setting.GetWaffoPayMethods()
			}
			return nil
		}(),
		"creem_products":          setting.CreemProducts,
		"pay_methods":             payMethods,
		"min_topup":               operation_setting.MinTopUp,
		"stripe_min_topup":        setting.StripeMinTopUp,
		"waffo_min_topup":         setting.WaffoMinTopUp,
		"waffo_pancake_min_topup": setting.WaffoPancakeMinTopUp,
		"amount_options":          operation_setting.GetPaymentSetting().AmountOptions,
		"discount":                topUpDiscounts(),
		"topup_link":              common.TopUpLink,
	}
	if common.CurrentLinePricing().Enabled {
		data["min_topup"] = max(minCNYTopUp, operation_setting.MinTopUp)
		data["max_topup"] = maxCNYTopUp
		if isCreemWebhookEnabled() {
			var products []CreemProduct
			if common.UnmarshalJsonStr(setting.CreemProducts, &products) == nil {
				products = slices.DeleteFunc(products, func(p CreemProduct) bool { return !p.validCNYPrice() })
				raw, err := common.Marshal(products)
				if err != nil {
					common.ApiError(c, err)
					return
				}
				data["creem_products"] = string(raw)
				data["enable_creem_topup"] = len(products) > 0
			}
		}
		data["stripe_unit_cny"] = operation_setting.USDExchangeRate
	}
	if model.CommerceEnabled() {
		amounts, err := model.FixedTopUpAmounts(c.GetInt("id"), fdeWalletMode() == "sandbox")
		if err != nil {
			common.ApiError(c, err)
			return
		}
		data["fixed_amounts"] = true
		if fdeWalletMode() == "live" {
			offer, _, err := model.FirstBonusOffer(model.DB, c.GetInt("id"))
			if err != nil {
				common.ApiError(c, err)
				return
			}
			data["first_bonus_fen"] = offer
		}
		data["amount_in_cny"] = true
		data["stripe_unit_cny"] = operation_setting.USDExchangeRate
		data["trial_pending"] = len(amounts) == 0
		data["amount_options"] = amounts
		data["discount"] = map[int]float64{}
		data["min_topup"] = 30
		data["max_topup"] = 5000
		data["pay_methods"] = []map[string]string{}
		for _, key := range []string{"enable_online_topup", "enable_stripe_topup", "enable_creem_topup", "enable_waffo_topup", "enable_waffo_pancake_topup"} {
			data[key] = false
		}
		common.ApiSuccess(c, data)
		return
	}
	if rules := model.CurrentVIPRules(); rules.Enabled {
		total, err := model.VIPPrincipalForUser(c.GetInt("id"))
		if err != nil {
			common.ApiError(c, err)
			return
		}
		if !operation_setting.ValidCNYRate(operation_setting.USDExchangeRate) {
			common.ApiError(c, model.ErrInvalidLinePricing)
			return
		}
		data["membership"] = gin.H{"principal": total, "levels": rules.Levels, "minimum_quota": rules.MinimumQuota, "version": rules.Version, "quota_per_unit": common.QuotaPerUnit / operation_setting.USDExchangeRate, "token_mode": false}
	}
	common.ApiSuccess(c, data)
}

type EpayRequest struct {
	Amount        int64  `json:"amount"`
	PaymentMethod string `json:"payment_method"`
}

type AmountRequest struct {
	Amount int64 `json:"amount"`
}

func GetEpayClient() *epay.Client {
	if operation_setting.PayAddress == "" || operation_setting.EpayId == "" {
		return nil
	}
	config := &epay.Config{
		PartnerID: operation_setting.EpayId,
		Key:       operation_setting.EpayKey,
	}
	if paymentSetting := operation_setting.GetPaymentSetting(); paymentSetting.EpaySignType == operation_setting.EpaySignTypeRSA {
		config.SignType = epay.SignTypeRSA
		config.MerchantPrivateKey = paymentSetting.EpayMerchantPrivateKey
		config.PlatformPublicKey = paymentSetting.EpayPlatformPublicKey
	} else if operation_setting.EpayKey == "" {
		return nil
	}
	withUrl, err := epay.NewClient(config, operation_setting.PayAddress)
	if err != nil {
		return nil
	}
	return withUrl
}

func epayCallbackPartnerMatches(client *epay.Client, params map[string]string) bool {
	if client == nil || client.Config == nil {
		return false
	}
	if !strings.EqualFold(client.Config.SignType, epay.SignTypeRSA) {
		return true
	}
	expectedPID := client.Config.PartnerID
	if strings.TrimSpace(expectedPID) == "" {
		return false
	}
	return params["pid"] == expectedPID
}

func getPayMoney(amount int64, group string) float64 {
	if common.CurrentLinePricing().Enabled {
		return decimal.NewFromInt(amount).InexactFloat64()
	}
	dAmount := decimal.NewFromInt(amount)
	// 充值金额以“展示类型”为准：
	// - USD/CNY: 前端传 amount 为金额单位；TOKENS: 前端传 tokens，需要换成 USD 金额
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
		dAmount = dAmount.Div(dQuotaPerUnit)
	}

	topupGroupRatio := common.GetTopupGroupRatio(group)
	if topupGroupRatio == 0 {
		topupGroupRatio = 1
	}

	dTopupGroupRatio := decimal.NewFromFloat(topupGroupRatio)
	dPrice := decimal.NewFromFloat(operation_setting.Price)
	// apply optional preset discount by the original request amount (if configured), default 1.0
	discount := 1.0
	if ds, ok := topUpDiscounts()[int(amount)]; ok {
		if ds > 0 {
			discount = ds
		}
	}
	dDiscount := decimal.NewFromFloat(discount)

	payMoney := dAmount.Mul(dPrice).Mul(dTopupGroupRatio).Mul(dDiscount)

	return payMoney.InexactFloat64()
}

func getMinTopup() int64 {
	minTopup := operation_setting.MinTopUp
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		dMinTopup := decimal.NewFromInt(int64(minTopup))
		dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
		quota, err := common.WalletQuotaFromDecimalStrict(dMinTopup.Mul(dQuotaPerUnit))
		if err != nil {
			return common.MaxWalletQuota
		}
		minTopup = quota
	}
	return int64(minTopup)
}

func getTopUpQuota(amount int64) (int, error) {
	if model.CommerceEnabled() || common.CurrentLinePricing().Enabled {
		if amount <= 0 || amount > common.MaxWalletQuota || !operation_setting.ValidCNYRate(operation_setting.USDExchangeRate) || !operation_setting.ValidCNYRate(common.QuotaPerUnit) {
			return 0, model.ErrInvalidTopUpQuota
		}
		principal := decimal.NewFromInt(amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).DivRound(decimal.NewFromFloat(operation_setting.USDExchangeRate), 0)
		return common.WalletQuotaFromDecimalStrict(principal)
	}
	quota := decimal.NewFromInt(amount)
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		quotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
		quota = decimal.NewFromInt(quota.Div(quotaPerUnit).IntPart()).Mul(quotaPerUnit)
	} else {
		quota = quota.Mul(decimal.NewFromFloat(common.QuotaPerUnit))
	}
	return common.WalletQuotaFromDecimalStrict(quota)
}

func getMaxTopUpAmount() int64 {
	if common.CurrentLinePricing().Enabled {
		if !operation_setting.ValidCNYRate(operation_setting.USDExchangeRate) || !operation_setting.ValidCNYRate(common.QuotaPerUnit) {
			return 0
		}
		maxAmount := decimal.NewFromInt(common.MaxWalletQuota).Mul(decimal.NewFromFloat(operation_setting.USDExchangeRate)).Div(decimal.NewFromFloat(common.QuotaPerUnit)).Floor()
		return decimal.Min(maxAmount, decimal.NewFromInt(common.MaxWalletQuota)).IntPart()
	}
	if common.QuotaPerUnit <= 0 {
		return 0
	}
	quotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
	maxStoredAmount := decimal.NewFromInt(common.MaxWalletQuota).
		Div(quotaPerUnit).
		Floor()
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		return maxStoredAmount.Add(decimal.NewFromInt(1)).
			Mul(quotaPerUnit).
			Ceil().
			Sub(decimal.NewFromInt(1)).
			IntPart()
	}
	return maxStoredAmount.IntPart()
}

func validateCreditedQuota(quota decimal.Decimal) (int, error) {
	value, err := common.WalletQuotaFromDecimalStrict(quota)
	if err != nil {
		return 0, common.NewMessage("Top-up quota exceeds the range the system can represent")
	}
	if value <= 0 {
		return 0, common.NewMessage("Top-up quota must be greater than 0")
	}
	return value, nil
}

func validateTopUpQuota(amount int64) (int, error) {
	quota, err := getTopUpQuota(amount)
	if err == nil && quota > 0 {
		return quota, nil
	}
	maxAmount := getMaxTopUpAmount()
	if maxAmount > 0 && amount > maxAmount {
		return 0, common.NewMessage("Top-up amount cannot exceed {{max}}", map[string]any{"max": maxAmount})
	}
	return 0, common.NewMessage("Invalid top-up amount")
}

// paymentError answers payment endpoints in their {"message": "error",
// "data": text} shape. When err is or wraps a *common.Message, the response
// also carries message_key and message_params for the web console.
func paymentError(c *gin.Context, err error) {
	err = common.PublicError(err)
	body := gin.H{"message": "error", "data": err.Error()}
	var message *common.Message
	if errors.As(err, &message) {
		maps.Copy(body, message.Fields())
	}
	c.JSON(http.StatusOK, body)
}

func rejectInvalidCreditedQuota(c *gin.Context, userId int, quota decimal.Decimal) bool {
	creditedQuota, err := validateCreditedQuota(quota)
	if err == nil {
		err = checkVIPQuote(c, userId, creditedQuota)
	}
	if err != nil {
		paymentError(c, err)
		return true
	}
	return false
}

func rejectInvalidTopUpQuota(c *gin.Context, userId int, amount int64) bool {
	if rejectCNYAmount(c, amount) {
		return true
	}
	creditedQuota, err := validateTopUpQuota(amount)
	if err == nil {
		err = checkVIPQuote(c, userId, creditedQuota)
	}
	if err != nil {
		paymentError(c, err)
		return true
	}
	return false
}

func RequestEpay(c *gin.Context) {
	var req EpayRequest
	err := c.ShouldBindJSON(&req)
	if err != nil {
		paymentError(c, common.NewMessage("Invalid parameters"))
		return
	}
	if common.CurrentLinePricing().Enabled {
		for _, method := range operation_setting.PayMethods {
			if method["type"] != req.PaymentMethod {
				continue
			}
			minimum, _ := strconv.ParseInt(method["min_topup"], 10, 64)
			if req.Amount < minimum {
				paymentError(c, common.NewMessage("Top-up amount cannot be less than {{min}}", map[string]any{"min": minimum}))
				return
			}
		}
	}
	if req.Amount < getMinTopup() {
		paymentError(c, common.NewMessage("Top-up amount cannot be less than {{min}}", map[string]any{"min": getMinTopup()}))
		return
	}
	id := c.GetInt("id")
	if rejectInvalidTopUpQuota(c, id, req.Amount) {
		return
	}

	group, err := model.GetUserGroup(id, true)
	if err != nil {
		paymentError(c, common.NewMessage("Failed to get the user group"))
		return
	}
	payMoney := getPayMoney(req.Amount, group)
	if payMoney < 0.01 {
		paymentError(c, common.NewMessage("Payment amount is too low"))
		return
	}

	if !operation_setting.ContainsPayMethod(req.PaymentMethod) {
		paymentError(c, common.NewMessage("Payment method does not exist"))
		return
	}

	callBackAddress := service.GetCallbackAddress()
	returnUrl, _ := url.Parse(paymentReturnPath("/usage-logs"))
	notifyUrl, _ := url.Parse(callBackAddress + "/api/user/epay/notify")
	tradeNo := fmt.Sprintf("USRNO%s%d", common.GetRandomString(12), time.Now().Unix())
	client := GetEpayClient()
	if client == nil {
		paymentError(c, common.NewMessage("Payment information has not been configured by administrator"))
		return
	}
	uri, params, err := client.Purchase(&epay.PurchaseArgs{
		Type:           req.PaymentMethod,
		ServiceTradeNo: tradeNo,
		Name:           fmt.Sprintf("TUC%d", req.Amount),
		Money:          strconv.FormatFloat(payMoney, 'f', 2, 64),
		Device:         epay.PC,
		NotifyUrl:      notifyUrl,
		ReturnUrl:      returnUrl,
	})
	if err != nil {
		logger.LogError(c.Request.Context(), common.LogText("Epay failed to start payment user_id=%d trade_no=%s payment_method=%s amount=%d error=%q", id, tradeNo, req.PaymentMethod, req.Amount, err.Error()))
		paymentError(c, common.NewMessage("Failed to start payment"))
		return
	}
	amount := req.Amount
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		dAmount := decimal.NewFromInt(int64(amount))
		dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
		amount = dAmount.Div(dQuotaPerUnit).IntPart()
	}
	topUp := &model.TopUp{
		UserId:          id,
		Amount:          amount,
		Money:           payMoney,
		TradeNo:         tradeNo,
		PaymentMethod:   req.PaymentMethod,
		PaymentProvider: model.PaymentProviderEpay,
		CreateTime:      time.Now().Unix(),
		Status:          common.TopUpStatusPending,
	}
	err = insertQuotedTopUp(c, topUp)
	if err != nil {
		logger.LogError(c.Request.Context(), common.LogText("Epay failed to create top-up order user_id=%d trade_no=%s payment_method=%s amount=%d error=%q", id, tradeNo, req.PaymentMethod, req.Amount, err.Error()))
		paymentError(c, common.NewMessage("Failed to create order"))
		return
	}
	logger.LogInfo(c.Request.Context(), common.LogText("Epay top-up order created user_id=%d trade_no=%s payment_method=%s amount=%d money=%.2f uri=%q params=%q", id, tradeNo, req.PaymentMethod, req.Amount, payMoney, uri, common.GetJsonString(params)))
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": params, "url": uri})
}

// tradeNo lock
var orderLocks sync.Map
var createLock sync.Mutex

// refCountedMutex 带引用计数的互斥锁，确保最后一个使用者才从 map 中删除
type refCountedMutex struct {
	mu       sync.Mutex
	refCount int
}

// LockOrder 尝试对给定订单号加锁
func LockOrder(tradeNo string) {
	createLock.Lock()
	var rcm *refCountedMutex
	if v, ok := orderLocks.Load(tradeNo); ok {
		rcm = v.(*refCountedMutex)
	} else {
		rcm = &refCountedMutex{}
		orderLocks.Store(tradeNo, rcm)
	}
	rcm.refCount++
	createLock.Unlock()
	rcm.mu.Lock()
}

// UnlockOrder 释放给定订单号的锁
func UnlockOrder(tradeNo string) {
	v, ok := orderLocks.Load(tradeNo)
	if !ok {
		return
	}
	rcm := v.(*refCountedMutex)
	rcm.mu.Unlock()

	createLock.Lock()
	rcm.refCount--
	if rcm.refCount == 0 {
		orderLocks.Delete(tradeNo)
	}
	createLock.Unlock()
}

func EpayNotify(c *gin.Context) {
	if !isEpayWebhookEnabled() {
		logger.LogWarn(c.Request.Context(), common.LogText("Epay webhook rejected reason=webhook_disabled path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}

	var params map[string]string

	if c.Request.Method == "POST" {
		// POST 请求：从 POST body 解析参数
		if err := c.Request.ParseForm(); err != nil {
			logger.LogError(c.Request.Context(), common.LogText("Epay webhook failed to parse POST form path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
			_, _ = c.Writer.Write([]byte("fail"))
			return
		}
		params = lo.Reduce(lo.Keys(c.Request.PostForm), func(r map[string]string, t string, i int) map[string]string {
			r[t] = c.Request.PostForm.Get(t)
			return r
		}, map[string]string{})
	} else {
		// GET 请求：从 URL Query 解析参数
		params = lo.Reduce(lo.Keys(c.Request.URL.Query()), func(r map[string]string, t string, i int) map[string]string {
			r[t] = c.Request.URL.Query().Get(t)
			return r
		}, map[string]string{})
	}
	logger.LogInfo(c.Request.Context(), common.LogText("Epay webhook received request path=%q client_ip=%s method=%s params=%q", c.Request.RequestURI, c.ClientIP(), c.Request.Method, common.GetJsonString(params)))

	if len(params) == 0 {
		logger.LogWarn(c.Request.Context(), common.LogText("Epay webhook params are empty path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}
	client := GetEpayClient()
	if client == nil {
		logger.LogError(c.Request.Context(), common.LogText("Epay client is not initialized path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		_, err := c.Writer.Write([]byte("fail"))
		if err != nil {
			logger.LogError(c.Request.Context(), common.LogText("Epay webhook failed to write response path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		}
		return
	}
	verifyInfo, err := client.Verify(params)
	if err != nil || !verifyInfo.VerifyStatus {
		if _, writeErr := c.Writer.Write([]byte("fail")); writeErr != nil {
			logger.LogError(c.Request.Context(), common.LogText("Epay webhook failed to write response path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), writeErr.Error()))
		}
		if err != nil {
			logger.LogWarn(c.Request.Context(), common.LogText("Epay webhook signature verification failed path=%q client_ip=%s verify_error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		} else {
			logger.LogWarn(c.Request.Context(), common.LogText("Epay webhook signature verification failed path=%q client_ip=%s verify_status=false", c.Request.RequestURI, c.ClientIP()))
		}
		return
	}
	if !epayCallbackPartnerMatches(client, params) {
		if _, writeErr := c.Writer.Write([]byte("fail")); writeErr != nil {
			logger.LogError(c.Request.Context(), common.LogText("Epay webhook failed to write response path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), writeErr.Error()))
		}
		logger.LogWarn(c.Request.Context(), common.LogText("Epay webhook partner id mismatch path=%q client_ip=%s callback_pid=%q", c.Request.RequestURI, c.ClientIP(), params["pid"]))
		return
	}
	logger.LogInfo(c.Request.Context(), common.LogText("Epay webhook signature verified trade_no=%s callback_type=%s trade_status=%s client_ip=%s verify_info=%q", verifyInfo.ServiceTradeNo, verifyInfo.Type, verifyInfo.TradeStatus, c.ClientIP(), common.GetJsonString(verifyInfo)))

	if verifyInfo.TradeStatus == epay.StatusTradeSuccess {
		// 进程内锁只是优化；重复/并发回调的正确性由 RechargeEpay 的
		// 数据库行锁 + 事务内状态校验保证（多实例部署下同样安全）。
		LockOrder(verifyInfo.ServiceTradeNo)
		defer UnlockOrder(verifyInfo.ServiceTradeNo)
		alreadyDone, err := model.RechargeEpay(verifyInfo.ServiceTradeNo, verifyInfo.Type, c.ClientIP(), processorPayment(params["money"], "CNY", false))
		if err != nil {
			switch {
			case errors.Is(err, model.ErrTopUpNotFound):
				logger.LogWarn(c.Request.Context(), common.LogText("Epay callback order not found trade_no=%s callback_type=%s client_ip=%s verify_info=%q", verifyInfo.ServiceTradeNo, verifyInfo.Type, c.ClientIP(), common.GetJsonString(verifyInfo)))
			case errors.Is(err, model.ErrPaymentMethodMismatch):
				logger.LogWarn(c.Request.Context(), common.LogText("Epay order payment gateway mismatch trade_no=%s callback_type=%s client_ip=%s", verifyInfo.ServiceTradeNo, verifyInfo.Type, c.ClientIP()))
			case errors.Is(err, model.ErrTopUpStatusInvalid):
				logger.LogWarn(c.Request.Context(), common.LogText("Epay order status invalid trade_no=%s callback_type=%s client_ip=%s", verifyInfo.ServiceTradeNo, verifyInfo.Type, c.ClientIP()))
			default:
				logger.LogError(c.Request.Context(), common.LogText("Epay top-up processing failed trade_no=%s client_ip=%s error=%q", verifyInfo.ServiceTradeNo, c.ClientIP(), err.Error()))
			}
			if _, writeErr := c.Writer.Write([]byte("fail")); writeErr != nil {
				logger.LogError(c.Request.Context(), common.LogText("Epay webhook failed to write response trade_no=%s client_ip=%s error=%q", verifyInfo.ServiceTradeNo, c.ClientIP(), writeErr.Error()))
			}
			return
		}
		if alreadyDone {
			logger.LogInfo(c.Request.Context(), common.LogText("Epay duplicate callback ignored trade_no=%s callback_type=%s client_ip=%s", verifyInfo.ServiceTradeNo, verifyInfo.Type, c.ClientIP()))
		} else {
			logger.LogInfo(c.Request.Context(), common.LogText("Epay top-up succeeded trade_no=%s callback_type=%s client_ip=%s", verifyInfo.ServiceTradeNo, verifyInfo.Type, c.ClientIP()))
		}
	} else {
		logger.LogInfo(c.Request.Context(), common.LogText("Epay webhook ignored event trade_no=%s callback_type=%s trade_status=%s client_ip=%s verify_info=%q", verifyInfo.ServiceTradeNo, verifyInfo.Type, verifyInfo.TradeStatus, c.ClientIP(), common.GetJsonString(verifyInfo)))
	}
	if _, writeErr := c.Writer.Write([]byte("success")); writeErr != nil {
		logger.LogError(c.Request.Context(), common.LogText("Epay webhook failed to write response trade_no=%s client_ip=%s error=%q", verifyInfo.ServiceTradeNo, c.ClientIP(), writeErr.Error()))
	}
}

func RequestAmount(c *gin.Context) {
	var req AmountRequest
	err := c.ShouldBindJSON(&req)
	if err != nil {
		paymentError(c, common.NewMessage("Invalid parameters"))
		return
	}

	if req.Amount < getMinTopup() {
		paymentError(c, common.NewMessage("Top-up amount cannot be less than {{min}}", map[string]any{"min": getMinTopup()}))
		return
	}
	id := c.GetInt("id")
	if rejectInvalidTopUpQuota(c, id, req.Amount) {
		return
	}
	group, err := model.GetUserGroup(id, true)
	if err != nil {
		paymentError(c, common.NewMessage("Failed to get the user group"))
		return
	}
	payMoney := getPayMoney(req.Amount, group)
	if payMoney <= 0.01 {
		paymentError(c, common.NewMessage("Payment amount is too low"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "success", "vip_quote": c.Value("vip_quote"), "data": strconv.FormatFloat(payMoney, 'f', 2, 64)})
}

// Keep the processor's native amount intact. Never guess an exchange rate
// for earlier orders without a recorded currency.
func paymentCNY(amount float64, currency string) string {
	switch strings.ToUpper(currency) {
	case "CNY":
		return decimal.NewFromFloat(amount).StringFixed(2)
	case "USD":
		return decimal.NewFromFloat(amount).Round(2).Mul(decimal.NewFromFloat(operation_setting.USDExchangeRate)).StringFixed(2)
	}
	return ""
}

type walletOrder struct {
	Invoice *model.InvoiceInfo `json:"invoice,omitempty"`
	*model.TopUp
	Username   string `json:"username,omitempty"`
	PaymentCNY string `json:"payment_cny,omitempty"`
}

func walletOrders(orders []*model.TopUp) []walletOrder {
	out := make([]walletOrder, len(orders))
	for i, order := range orders {
		out[i].TopUp = order
		var rules model.VIPRules
		if order.VIPSnapshot != "" && common.UnmarshalJsonStr(order.VIPSnapshot, &rules) == nil {
			out[i].PaymentCNY = rules.PaymentCNY
		}
	}
	return out
}

func GetUserTopUps(c *gin.Context) {
	userId := c.GetInt("id")
	pageInfo := common.GetPageQuery(c)
	keyword := c.Query("keyword")

	var (
		topups []*model.TopUp
		total  int64
		err    error
	)
	allTime := c.Query("range") == "all" && !c.GetBool("use_access_token")
	if keyword != "" || allTime {
		topups, total, err = model.SearchUserTopUps(userId, keyword, pageInfo, allTime)
	} else {
		topups, total, err = model.GetUserTopUps(userId, pageInfo)
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}

	pageInfo.SetTotal(int(total))
	orders := walletOrders(topups)
	if !attachInvoices(c, topups, orders, false) {
		return
	}
	for _, order := range topups {
		order.MaskOwner()
	}
	pageInfo.SetItems(orders)
	common.ApiSuccess(c, pageInfo)
}

// GetAllTopUps 管理员获取全平台充值记录
func GetAllTopUps(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	var filters model.TopUpFilters
	if err := c.ShouldBindQuery(&filters); err != nil ||
		(filters.Start != nil && filters.End != nil && *filters.Start > *filters.End) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if c.GetBool("use_access_token") {
		filters.InvoiceReview = ""
	}
	topups, summary, err := model.GetAllTopUps(c.Request.Context(), filters, pageInfo)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	orders := walletOrders(topups)
	if !attachInvoices(c, topups, orders, true) {
		return
	}
	if len(orders) > 0 {
		ids := make([]int, len(orders))
		for i, order := range orders {
			ids[i] = order.UserId
		}
		var users []struct {
			Id       int
			Username string
		}
		if err := model.DB.Model(&model.User{}).Select("id", "username").Where("id IN ?", ids).Find(&users).Error; err != nil {
			common.ApiError(c, err)
			return
		}
		names := make(map[int]string, len(users))
		for _, user := range users {
			names[user.Id] = user.Username
		}
		for i := range orders {
			orders[i].Username = names[orders[i].UserId]
		}
	}
	if c.GetBool("use_access_token") {
		summary.PendingReviews = 0
	}
	pageInfo.SetTotal(summary.Total)
	pageInfo.SetItems(orders)
	common.ApiSuccess(c, struct {
		*common.PageInfo
		SuccessfulAmount string `json:"successful_amount"`
		PendingReviews   int64  `json:"pending_reviews"`
	}{pageInfo, summary.SuccessfulAmount.StringFixed(2), summary.PendingReviews})
}

type AdminCompleteTopupRequest struct {
	TradeNo string `json:"trade_no"`
}

// AdminCompleteTopUp 管理员补单接口
func AdminCompleteTopUp(c *gin.Context) {
	var req AdminCompleteTopupRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.TradeNo == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}

	// 订单级互斥，防止并发补单
	LockOrder(req.TradeNo)
	defer UnlockOrder(req.TradeNo)

	if err := model.ManualCompleteTopUp(req.TradeNo, c.ClientIP()); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}
