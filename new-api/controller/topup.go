package controller

import (
	"crypto/md5"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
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
	"gorm.io/gorm"
)

func GetTopUpInfo(c *gin.Context) {
	promotion, err := model.GetRechargePromotion(c.GetInt("id"), time.Now())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	complianceConfirmed := operation_setting.IsPaymentComplianceConfirmed()

	// 获取支付方式
	payMethods := operation_setting.PayMethods
	if !complianceConfirmed {
		payMethods = []map[string]string{}
	}

	// 如果启用了 Stripe 支付，添加到支付方法列表
	if isStripeTopUpEnabled() {
		// 检查是否已经包含 Stripe
		hasStripe := false
		for _, method := range payMethods {
			if method["type"] == "stripe" {
				hasStripe = true
				break
			}
		}

		if !hasStripe {
			stripeMethod := map[string]string{
				"name":      "Stripe",
				"type":      "stripe",
				"color":     "rgba(var(--semi-purple-5), 1)",
				"min_topup": strconv.Itoa(setting.StripeMinTopUp),
			}
			payMethods = append(payMethods, stripeMethod)
		}
	}

	// Waffo Pancake displayed above the legacy Waffo gateway.
	enableWaffoPancake := isWaffoPancakeTopUpEnabled()
	if enableWaffoPancake {
		hasWaffoPancake := false
		for _, method := range payMethods {
			if method["type"] == model.PaymentMethodWaffoPancake {
				hasWaffoPancake = true
				break
			}
		}

		if !hasWaffoPancake {
			payMethods = append(payMethods, map[string]string{
				"name":      "Waffo Pancake",
				"type":      model.PaymentMethodWaffoPancake,
				"color":     "rgba(var(--semi-orange-5), 1)",
				"min_topup": strconv.Itoa(setting.WaffoPancakeMinTopUp),
			})
		}
	}

	// 如果启用了 Waffo 支付，添加到支付方法列表
	enableWaffo := isWaffoTopUpEnabled()
	if enableWaffo {
		hasWaffo := false
		for _, method := range payMethods {
			if method["type"] == model.PaymentMethodWaffo {
				hasWaffo = true
				break
			}
		}

		if !hasWaffo {
			waffoMethod := map[string]string{
				"name":      "Waffo (Global Payment)",
				"type":      model.PaymentMethodWaffo,
				"color":     "rgba(var(--semi-blue-5), 1)",
				"min_topup": strconv.Itoa(setting.WaffoMinTopUp),
			}
			payMethods = append(payMethods, waffoMethod)
		}
	}

	data := gin.H{
		"recharge_promotion":               promotion,
		"enable_online_topup":              isEpayTopUpEnabled(),
		"enable_stripe_topup":              isStripeTopUpEnabled(),
		"enable_creem_topup":               isCreemTopUpEnabled(),
		"enable_waffo_topup":               enableWaffo,
		"enable_waffo_pancake_topup":       enableWaffoPancake,
		"enable_redemption":                complianceConfirmed,
		"payment_compliance_confirmed":     complianceConfirmed,
		"payment_compliance_terms_version": operation_setting.CurrentComplianceTermsVersion,
		"waffo_pay_methods": func() interface{} {
			if enableWaffo {
				return setting.GetWaffoPayMethods()
			}
			return nil
		}(),
		"creem_products":          setting.CreemProducts,
		"pay_methods":             payMethods,
		"min_topup":               operation_setting.MinTopUp,
		"stripe_min_topup":        setting.StripeMinTopUp,
		"stripe_currency":         setting.StripeCurrency,
		"topup_handling_fee_bps":  model.TopUpHandlingFeeBasisPoints,
		"waffo_min_topup":         setting.WaffoMinTopUp,
		"waffo_pancake_min_topup": setting.WaffoPancakeMinTopUp,
		"amount_options": func() []int {
			if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeCNY {
				return []int{1, 10, 50, 100, 200, 300, 500}
			}
			return operation_setting.GetPaymentSetting().AmountOptions
		}(),
		"discount":               operation_setting.GetPaymentSetting().AmountDiscount,
		"topup_link":             common.TopUpLink,
		"member_day_enabled":     operation_setting.GetPaymentSetting().MemberDayEnabled,
		"member_day_active":      promotion.Kind == model.RechargePromotionMemberDay,
		"member_day_bonus_rules": promotion.Rules,
		"member_day_bonus_preview": func() map[int64]int64 {
			if promotion.Kind == model.RechargePromotionMemberDay {
				return promotion.BonusPreview
			}
			return map[int64]int64{}
		}(),
		"member_day_bonus_expiry_hours": int(model.MemberDayGiftExpiry / time.Hour),
	}
	common.ApiSuccess(c, data)
}

type EpayRequest struct {
	WalletDoubleCardID int64  `json:"wallet_double_card_id"`
	WalletProduct      string `json:"wallet_product"`
	WalletPlan         string `json:"wallet_plan"`
	Amount             int64  `json:"amount"`
	PaymentMethod      string `json:"payment_method"`
}

type AmountRequest struct {
	WalletDoubleCardID int64  `json:"wallet_double_card_id"`
	WalletProduct      string `json:"wallet_product"`
	WalletPlan         string `json:"wallet_plan"`
	Amount             int64  `json:"amount"`
	PaymentMethod      string `json:"payment_method"`
}

func GetEpayClient() *epay.Client {
	if operation_setting.PayAddress == "" || operation_setting.EpayId == "" || operation_setting.EpayKey == "" {
		return nil
	}
	withUrl, err := epay.NewClient(&epay.Config{
		PartnerID: operation_setting.EpayId,
		Key:       operation_setting.EpayKey,
	}, operation_setting.PayAddress)
	if err != nil {
		return nil
	}
	return withUrl
}

type xboardEpayVerifyInfo struct {
	Type           string `json:"type"`
	TradeNo        string `json:"trade_no"`
	ServiceTradeNo string `json:"out_trade_no"`
	Name           string `json:"name"`
	Money          string `json:"money"`
	TradeStatus    string `json:"trade_status"`
	VerifyStatus   bool   `json:"verify_status"`
}

func xboardEpaySign(params map[string]string, key string) string {
	values := url.Values{}
	keys := make([]string, 0, len(params))
	for k, v := range params {
		if k == "sign" || k == "sign_type" {
			continue
		}
		keys = append(keys, k)
		values.Set(k, v)
	}
	sort.Strings(keys)

	encodedParts := make([]string, 0, len(keys))
	for _, k := range keys {
		encodedParts = append(encodedParts, url.Values{k: []string{values.Get(k)}}.Encode())
	}
	signSource := strings.Join(encodedParts, "&")
	decoded, err := url.QueryUnescape(signSource)
	if err == nil {
		signSource = decoded
	}
	signSource = phpStripslashes(signSource)
	sum := md5.Sum([]byte(signSource + key))
	return fmt.Sprintf("%x", sum)
}

func phpStripslashes(value string) string {
	var b strings.Builder
	b.Grow(len(value))
	escaped := false
	for _, r := range value {
		if escaped {
			b.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		b.WriteRune(r)
	}
	if escaped {
		b.WriteRune('\\')
	}
	return b.String()
}

func buildConfiguredEpayPurchase(paymentType string, tradeNo string, money string, notifyUrl string, returnUrl string, clientIP string, descriptors ...string) (string, string, map[string]string, error) {
	return buildXiguaPayPurchase(paymentType, tradeNo, money, notifyUrl, returnUrl, clientIP, descriptors...)
}

func buildXboardEpayPurchase(paymentType string, tradeNo string, money string, notifyUrl string, returnUrl string, descriptors ...string) (string, string, map[string]string, error) {
	gateway := strings.TrimRight(strings.TrimSpace(operation_setting.PayAddress), "/") + "/submit.php"
	parsedGateway, err := url.Parse(gateway)
	if err != nil || parsedGateway.Scheme == "" || parsedGateway.Host == "" {
		return "", "", nil, fmt.Errorf("invalid epay gateway url")
	}

	name := tradeNo
	if len(descriptors) == 1 && strings.TrimSpace(descriptors[0]) != "" {
		name = strings.TrimSpace(descriptors[0])
	}
	params := map[string]string{
		"money":        money,
		"name":         name,
		"notify_url":   notifyUrl,
		"out_trade_no": tradeNo,
		"pid":          operation_setting.EpayId,
		"return_url":   returnUrl,
	}
	if strings.TrimSpace(paymentType) != "" {
		params["type"] = strings.TrimSpace(paymentType)
	}
	params["sign"] = xboardEpaySign(params, operation_setting.EpayKey)
	params["sign_type"] = "MD5"

	query := url.Values{}
	for k, v := range params {
		query.Set(k, v)
	}
	payUrl := gateway + "?" + query.Encode()
	return gateway, payUrl, params, nil
}

func xiguaPayEndpoint(endpoint string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(operation_setting.PayAddress))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("invalid xigua pay gateway url")
	}
	path := strings.TrimRight(parsed.Path, "/")
	lowerPath := strings.ToLower(path)
	switch {
	case lowerPath == "" || lowerPath == "/":
		parsed.Path = "/" + endpoint
	case strings.HasSuffix(lowerPath, "/checkout"):
		parsed.Path = strings.TrimSuffix(path, "/checkout") + "/" + endpoint
	case strings.HasSuffix(lowerPath, "/apisubmit"):
		parsed.Path = strings.TrimSuffix(path, "/apisubmit") + "/" + endpoint
	default:
		parsed.Path = path + "/" + endpoint
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String(), nil
}

func xiguaPaySign(parts ...string) string {
	sum := md5.Sum([]byte(strings.Join(parts, "&")))
	return fmt.Sprintf("%x", sum)
}

func xiguaPayCheckoutSign(version string, customerID string, totalFee string, tradeNo string, notifyUrl string, returnUrl string, key string) string {
	return xiguaPaySign(
		"version="+version,
		"customerid="+customerID,
		"total_fee="+totalFee,
		"sdorderno="+tradeNo,
		"notifyurl="+notifyUrl,
		"returnurl="+returnUrl,
		key,
	)
}

func xiguaPayNotifySign(customerID string, status string, platformTradeNo string, tradeNo string, totalFee string, payType string, key string) string {
	return xiguaPaySign(
		"customerid="+customerID,
		"status="+status,
		"sdpayno="+platformTradeNo,
		"sdorderno="+tradeNo,
		"total_fee="+totalFee,
		"paytype="+payType,
		key,
	)
}

// Use only the configured server egress address. Never disclose the buyer's
// IPv4/IPv6 address to the payment provider, even when it accepts that family.
// Keep the existing environment name for persistent deployment compatibility.
func xiguaPayServerIPv4() (string, error) {
	serverIP := net.ParseIP(strings.TrimSpace(common.GetEnvOrDefaultString("XIGUA_PAY_FALLBACK_IPV4", "")))
	if serverIP == nil || serverIP.To4() == nil || !serverIP.IsGlobalUnicast() || serverIP.IsPrivate() {
		return "", fmt.Errorf("xigua pay requires a public server IPv4 in XIGUA_PAY_FALLBACK_IPV4")
	}
	return serverIP.To4().String(), nil
}

func buildXiguaPayPurchase(paymentType string, tradeNo string, money string, notifyUrl string, returnUrl string, _ string, _ ...string) (string, string, map[string]string, error) {
	gateway, err := xiguaPayEndpoint("checkout")
	if err != nil {
		return "", "", nil, err
	}
	version := "1.0"
	customerID := strings.TrimSpace(operation_setting.EpayId)
	key := strings.TrimSpace(operation_setting.EpayKey)
	if customerID == "" || key == "" {
		return "", "", nil, fmt.Errorf("missing xigua pay credentials")
	}
	paymentServerIP, err := xiguaPayServerIPv4()
	if err != nil {
		return "", "", nil, err
	}
	// Xigua does not return remark in its signed callback, so the descriptor
	// cannot be used as callback evidence. Keep remark to the short order ID:
	// Xigua applies a 100-character limit after adding its own checkout context.
	// The signed sdorderno and total_fee still bind the immutable local pricing
	// snapshot in handleVerifiedEpayTopUp.
	remark := tradeNo
	params := map[string]string{
		"version":    version,
		"customerid": customerID,
		"sdorderno":  tradeNo,
		"total_fee":  money,
		"notifyurl":  notifyUrl,
		"returnurl":  returnUrl,
		"remark":     remark,
		"ip":         paymentServerIP,
	}
	if strings.TrimSpace(paymentType) != "" {
		params["paytype"] = strings.TrimSpace(paymentType)
	}
	params["sign"] = xiguaPayCheckoutSign(version, customerID, money, tradeNo, notifyUrl, returnUrl, key)

	query := url.Values{}
	for k, v := range params {
		query.Set(k, v)
	}
	payUrl := gateway + "?" + query.Encode()
	return gateway, payUrl, params, nil
}

func verifyXboardEpayParams(params map[string]string) (*xboardEpayVerifyInfo, error) {
	if len(params) == 0 {
		return nil, fmt.Errorf("empty epay params")
	}
	sign := params["sign"]
	if sign == "" {
		return nil, fmt.Errorf("missing epay sign")
	}

	verifyInfo := &xboardEpayVerifyInfo{
		Type:           params["type"],
		TradeNo:        params["trade_no"],
		ServiceTradeNo: params["out_trade_no"],
		Name:           params["name"],
		Money:          params["money"],
		TradeStatus:    params["trade_status"],
	}
	verifyInfo.VerifyStatus = strings.EqualFold(sign, xboardEpaySign(params, operation_setting.EpayKey))
	return verifyInfo, nil
}

func verifyConfiguredEpayParams(params map[string]string) (*xboardEpayVerifyInfo, error) {
	return verifyXiguaPayParams(params)
}

func verifyXiguaPayParams(params map[string]string) (*xboardEpayVerifyInfo, error) {
	if len(params) == 0 {
		return nil, fmt.Errorf("empty xigua pay params")
	}
	sign := params["sign"]
	if sign == "" {
		return nil, fmt.Errorf("missing xigua pay sign")
	}
	status := params["status"]
	tradeStatus := status
	if status == "1" {
		tradeStatus = epay.StatusTradeSuccess
	}
	verifyInfo := &xboardEpayVerifyInfo{
		Type:           params["paytype"],
		TradeNo:        params["sdpayno"],
		ServiceTradeNo: params["sdorderno"],
		Money:          params["total_fee"],
		TradeStatus:    tradeStatus,
	}
	expected := xiguaPayNotifySign(
		params["customerid"],
		status,
		params["sdpayno"],
		params["sdorderno"],
		params["total_fee"],
		params["paytype"],
		operation_setting.EpayKey,
	)
	verifyInfo.VerifyStatus = strings.EqualFold(sign, expected)
	return verifyInfo, nil
}

func collectEpayRequestParams(c *gin.Context) (map[string]string, error) {
	form := c.Request.URL.Query()
	if c.Request.Method == http.MethodPost {
		if err := c.Request.ParseForm(); err != nil {
			return nil, err
		}
		form = c.Request.Form
	}
	return lo.Reduce(lo.Keys(form), func(r map[string]string, t string, i int) map[string]string {
		r[t] = form.Get(t)
		return r
	}, map[string]string{}), nil
}

func epayLogParams(params map[string]string) string {
	redacted := make(map[string]string, len(params))
	for key, value := range params {
		switch strings.ToLower(key) {
		case "sign", "key", "secret", "epaykey":
			redacted[key] = "<redacted>"
		default:
			redacted[key] = value
		}
	}
	return common.GetJsonString(redacted)
}

func epayWalletReturnPath(status string) string {
	return paymentReturnPath("/console/topup?show_history=true&pay=" + url.QueryEscape(status))
}

func getPayMoney(amount int64, _ string) float64 {
	// Top-up Amount is the immutable cash base. User groups, display modes and
	// preset discounts must never change the financial contract: 100 => 105.
	return decimal.NewFromInt(amount).InexactFloat64()
}

func getPaymentHandlingFee(payMoney float64, _ string) float64 {
	if payMoney <= 0 {
		return 0
	}
	base, fee, _, err := model.CalculateTopUpCharge(topUpBaseText(payMoney), "CNY")
	if err != nil {
		return 0
	}
	baseValue, _ := decimal.NewFromString(base)
	feeValue, _ := decimal.NewFromString(fee)
	if !baseValue.IsPositive() {
		return 0
	}
	return feeValue.InexactFloat64()
}

func getPayableMoney(amount int64, _ string, _ string) float64 {
	payMoney := getPayMoney(amount, "")
	charged, err := previewTopUpCharge(payMoney, "CNY")
	if err != nil {
		return 0
	}
	return charged
}

func getMinTopup() int64 {
	return int64(operation_setting.MinTopUp)
}

func requestEpayLegacy(c *gin.Context) {
	var req EpayRequest
	err := c.ShouldBindJSON(&req)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "参数错误"})
		return
	}
	if req.Amount < getMinTopup() {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": fmt.Sprintf("充值数量不能小于 %d", getMinTopup())})
		return
	}

	id := c.GetInt("id")
	baseMoney := getPayMoney(req.Amount, "")
	payMoney := getPayableMoney(req.Amount, "", req.PaymentMethod)
	if payMoney < 0.01 {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "充值金额过低"})
		return
	}

	if !operation_setting.ContainsPayMethod(req.PaymentMethod) {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "支付方式不存在"})
		return
	}

	callBackAddress := service.GetCallbackAddress()
	returnUrl, _ := url.Parse(paymentReturnPath("/console/log"))
	notifyUrl, _ := url.Parse(callBackAddress + "/api/user/epay/notify")
	tradeNo := fmt.Sprintf("%s%d", common.GetRandomString(6), time.Now().Unix())
	tradeNo = fmt.Sprintf("USR%dNO%s", id, tradeNo)
	client := GetEpayClient()
	if client == nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "当前管理员未配置支付信息"})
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
		logger.LogError(c.Request.Context(), fmt.Sprintf("易支付 拉起支付失败 user_id=%d trade_no=%s payment_method=%s amount=%d error=%q", id, tradeNo, req.PaymentMethod, req.Amount, err.Error()))
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "拉起支付失败"})
		return
	}
	topUp := &model.TopUp{
		UserId:          id,
		Amount:          req.Amount,
		Money:           payMoney,
		TradeNo:         tradeNo,
		PaymentMethod:   req.PaymentMethod,
		PaymentProvider: model.PaymentProviderEpay,
		CreateTime:      time.Now().Unix(),
		Status:          common.TopUpStatusPending,
	}
	if err := prepareTopUpPricing(topUp, baseMoney, "CNY"); err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("epay pricing snapshot failed user_id=%d trade_no=%s error=%q", id, tradeNo, err.Error()))
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "支付手续费配置错误"})
		return
	}
	err = topUp.Insert()
	if err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("易支付 创建充值订单失败 user_id=%d trade_no=%s payment_method=%s amount=%d error=%q", id, tradeNo, req.PaymentMethod, req.Amount, err.Error()))
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "创建订单失败"})
		return
	}
	logger.LogInfo(c.Request.Context(), fmt.Sprintf("易支付 充值订单创建成功 user_id=%d trade_no=%s payment_method=%s amount=%d money=%.2f uri=%q params=%q", id, tradeNo, req.PaymentMethod, req.Amount, payMoney, uri, epayLogParams(params)))
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": params, "url": uri})
}

func RequestEpay(c *gin.Context) {
	var req EpayRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "参数错误"})
		return
	}
	if model.WalletPointsEnabled() && req.WalletProduct == "" {
		req.WalletProduct = "points"
	}
	if req.WalletProduct != "" {
		price, err := model.WalletPurchasePrice(req.WalletProduct, req.WalletPlan, req.Amount)
		if err != nil {
			c.JSON(http.StatusOK, gin.H{"message": "error", "data": "无效的积分或会员商品"})
			return
		}
		req.Amount = price
	}
	if req.WalletProduct == "" && req.Amount < getMinTopup() {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": fmt.Sprintf("充值数量不能小于 %d", getMinTopup())})
		return
	}

	id := c.GetInt("id")
	baseMoney := getPayMoney(req.Amount, "")
	payMoney := getPayableMoney(req.Amount, "", req.PaymentMethod)
	if payMoney < 0.01 {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "充值金额过低"})
		return
	}
	if !operation_setting.ContainsPayMethod(req.PaymentMethod) {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "支付方式不存在"})
		return
	}
	if !isEpayWebhookConfigured() {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "当前管理员未配置支付信息"})
		return
	}

	tradeNo := fmt.Sprintf("USR%dNO%s%d", id, common.GetRandomString(6), time.Now().Unix())
	topUp := &model.TopUp{
		WalletDoubleCardID: req.WalletDoubleCardID,
		WalletProduct:      req.WalletProduct,
		WalletPlan:         req.WalletPlan,
		UserId:             id,
		Amount:             req.Amount,
		Money:              payMoney,
		TradeNo:            tradeNo,
		PaymentMethod:      req.PaymentMethod,
		PaymentProvider:    model.PaymentProviderEpay,
		CreateTime:         time.Now().Unix(),
		Status:             common.TopUpStatusPending,
	}
	if err := prepareTopUpPricing(topUp, baseMoney, "CNY"); err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("epay pricing snapshot failed user_id=%d trade_no=%s error=%q", id, tradeNo, err.Error()))
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "支付手续费配置错误"})
		return
	}
	if err := topUp.Insert(); err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("epay topup order create failed user_id=%d trade_no=%s payment_method=%s amount=%d error=%q", id, tradeNo, req.PaymentMethod, req.Amount, err.Error()))
		message := "创建订单失败"
		if errors.Is(err, model.ErrDoubleCardUnavailable) {
			message = "充值翻倍卡不可用，请刷新后选择对应档位的有效卡片"
		}
		if errors.Is(err, model.ErrWalletMembershipActive) {
			message = "当前会员尚未到期，到期后可再次购买"
		}
		if errors.Is(err, model.ErrWalletMembershipPending) {
			message = "已有待支付的会员订单，请先完成支付或等待订单过期"
		}
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": message})
		return
	}

	callbackAddress := strings.TrimRight(service.GetCallbackAddress(), "/")
	notifyUrl := callbackAddress + "/user/1Mj3OC16/epay"
	returnUrl := callbackAddress + "/user/1Mj3OC16/epay-return"
	descriptor, err := topUpPricingDescriptor(topUp)
	if err != nil {
		_ = model.UpdatePendingTopUpStatus(tradeNo, model.PaymentProviderEpay, common.TopUpStatusFailed)
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "支付手续费配置错误"})
		return
	}
	uri, payUrl, params, err := buildConfiguredEpayPurchase(
		req.PaymentMethod,
		tradeNo,
		strconv.FormatFloat(payMoney, 'f', 2, 64),
		notifyUrl,
		returnUrl,
		c.ClientIP(),
		descriptor,
	)
	if err != nil {
		_ = model.UpdatePendingTopUpStatus(tradeNo, model.PaymentProviderEpay, common.TopUpStatusFailed)
		logger.LogError(c.Request.Context(), fmt.Sprintf("epay payment url create failed user_id=%d trade_no=%s payment_method=%s amount=%d error=%q", id, tradeNo, req.PaymentMethod, req.Amount, err.Error()))
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "拉起支付失败"})
		return
	}

	logger.LogInfo(c.Request.Context(), fmt.Sprintf("epay topup order created user_id=%d trade_no=%s payment_method=%s amount=%d money=%.2f uri=%q notify_url=%q return_url=%q params=%q", id, tradeNo, req.PaymentMethod, req.Amount, payMoney, uri, notifyUrl, returnUrl, epayLogParams(params)))
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": params, "url": uri, "pay_url": payUrl})
}

// LockOrder 尝试对给定订单号加锁
func LockOrder(tradeNo string) {
	service.LockPaymentOrder(tradeNo)
}

// UnlockOrder 释放给定订单号的锁
func UnlockOrder(tradeNo string) {
	service.UnlockPaymentOrder(tradeNo)
}

func epayNotifyLegacy(c *gin.Context) {
	if !isEpayWebhookEnabled() {
		logger.LogWarn(c.Request.Context(), fmt.Sprintf("易支付 webhook 被拒绝 reason=webhook_disabled path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}

	var params map[string]string

	if c.Request.Method == "POST" {
		// POST 请求：从 POST body 解析参数
		if err := c.Request.ParseForm(); err != nil {
			logger.LogError(c.Request.Context(), fmt.Sprintf("易支付 webhook POST 表单解析失败 path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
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
	logger.LogInfo(c.Request.Context(), fmt.Sprintf("易支付 webhook 收到请求 path=%q client_ip=%s method=%s params=%q", c.Request.RequestURI, c.ClientIP(), c.Request.Method, epayLogParams(params)))

	if len(params) == 0 {
		logger.LogWarn(c.Request.Context(), fmt.Sprintf("易支付 webhook 参数为空 path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}
	client := GetEpayClient()
	if client == nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("易支付 client 未初始化 path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		_, err := c.Writer.Write([]byte("fail"))
		if err != nil {
			logger.LogError(c.Request.Context(), fmt.Sprintf("易支付 webhook 响应写入失败 path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		}
		return
	}
	verifyInfo, err := client.Verify(params)
	if err == nil && verifyInfo.VerifyStatus {
		logger.LogInfo(c.Request.Context(), fmt.Sprintf("易支付 webhook 验签成功 trade_no=%s callback_type=%s trade_status=%s client_ip=%s verify_info=%q", verifyInfo.ServiceTradeNo, verifyInfo.Type, verifyInfo.TradeStatus, c.ClientIP(), common.GetJsonString(verifyInfo)))
		_, err := c.Writer.Write([]byte("success"))
		if err != nil {
			logger.LogError(c.Request.Context(), fmt.Sprintf("易支付 webhook 响应写入失败 trade_no=%s client_ip=%s error=%q", verifyInfo.ServiceTradeNo, c.ClientIP(), err.Error()))
		}
	} else {
		_, err := c.Writer.Write([]byte("fail"))
		if err != nil {
			logger.LogError(c.Request.Context(), fmt.Sprintf("易支付 webhook 响应写入失败 path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		}
		if err != nil {
			logger.LogWarn(c.Request.Context(), fmt.Sprintf("易支付 webhook 验签失败 path=%q client_ip=%s verify_error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		} else {
			logger.LogWarn(c.Request.Context(), fmt.Sprintf("易支付 webhook 验签失败 path=%q client_ip=%s verify_status=false", c.Request.RequestURI, c.ClientIP()))
		}
		return
	}

	if verifyInfo.TradeStatus == epay.StatusTradeSuccess {
		LockOrder(verifyInfo.ServiceTradeNo)
		defer UnlockOrder(verifyInfo.ServiceTradeNo)
		topUp := model.GetTopUpByTradeNo(verifyInfo.ServiceTradeNo)
		if topUp == nil {
			logger.LogWarn(c.Request.Context(), fmt.Sprintf("易支付 回调订单不存在 trade_no=%s callback_type=%s client_ip=%s verify_info=%q", verifyInfo.ServiceTradeNo, verifyInfo.Type, c.ClientIP(), common.GetJsonString(verifyInfo)))
			return
		}
		if topUp.PaymentProvider != model.PaymentProviderEpay {
			logger.LogWarn(c.Request.Context(), fmt.Sprintf("易支付 订单支付网关不匹配 trade_no=%s order_provider=%s callback_type=%s client_ip=%s", verifyInfo.ServiceTradeNo, topUp.PaymentProvider, verifyInfo.Type, c.ClientIP()))
			return
		}
		if topUp.Status == common.TopUpStatusPending {
			if topUp.PaymentMethod != verifyInfo.Type {
				logger.LogInfo(c.Request.Context(), fmt.Sprintf("易支付 实际支付方式与订单不同 trade_no=%s order_payment_method=%s actual_type=%s client_ip=%s", verifyInfo.ServiceTradeNo, topUp.PaymentMethod, verifyInfo.Type, c.ClientIP()))
				topUp.PaymentMethod = verifyInfo.Type
			}
			topUp.Status = common.TopUpStatusSuccess
			err := topUp.Update()
			if err != nil {
				logger.LogError(c.Request.Context(), fmt.Sprintf("易支付 更新充值订单失败 trade_no=%s user_id=%d client_ip=%s error=%q topup=%q", topUp.TradeNo, topUp.UserId, c.ClientIP(), err.Error(), common.GetJsonString(topUp)))
				return
			}
			//user, _ := model.GetUserById(topUp.UserId, false)
			//user.Quota += topUp.Amount * 500000
			dAmount := decimal.NewFromInt(int64(topUp.Amount))
			dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
			quotaToAdd := int(dAmount.Mul(dQuotaPerUnit).IntPart())
			err = model.CreditPaidQuota(topUp.UserId, quotaToAdd, "topup", topUp.TradeNo)
			if err != nil {
				logger.LogError(c.Request.Context(), fmt.Sprintf("易支付 更新用户额度失败 trade_no=%s user_id=%d client_ip=%s quota_to_add=%d error=%q topup=%q", topUp.TradeNo, topUp.UserId, c.ClientIP(), quotaToAdd, err.Error(), common.GetJsonString(topUp)))
				return
			}
			logger.LogInfo(c.Request.Context(), fmt.Sprintf("易支付 充值成功 trade_no=%s user_id=%d client_ip=%s quota_to_add=%d money=%.2f topup=%q", topUp.TradeNo, topUp.UserId, c.ClientIP(), quotaToAdd, topUp.Money, common.GetJsonString(topUp)))
			model.RecordTopupLog(topUp.UserId, fmt.Sprintf("使用在线充值成功，充值金额: %v，支付金额：%f", logger.LogQuota(quotaToAdd), topUp.Money), c.ClientIP(), topUp.PaymentMethod, "epay")
		}
	} else {
		logger.LogInfo(c.Request.Context(), fmt.Sprintf("易支付 webhook 忽略事件 trade_no=%s callback_type=%s trade_status=%s client_ip=%s verify_info=%q", verifyInfo.ServiceTradeNo, verifyInfo.Type, verifyInfo.TradeStatus, c.ClientIP(), common.GetJsonString(verifyInfo)))
	}
}

func handleVerifiedEpayTopUp(c *gin.Context, verifyInfo *xboardEpayVerifyInfo) error {
	if verifyInfo.TradeStatus != epay.StatusTradeSuccess {
		return fmt.Errorf("epay trade status is %s", verifyInfo.TradeStatus)
	}
	if strings.TrimSpace(verifyInfo.ServiceTradeNo) == "" {
		return fmt.Errorf("missing epay out_trade_no")
	}

	LockOrder(verifyInfo.ServiceTradeNo)
	defer UnlockOrder(verifyInfo.ServiceTradeNo)
	providerPaymentReference := verifyInfo.TradeNo
	if providerPaymentReference == "" {
		providerPaymentReference = verifyInfo.ServiceTradeNo
	}
	if strings.HasPrefix(verifyInfo.ServiceTradeNo, "ENT") {
		if _, err := model.GetEnterpriseRechargeOrderByTradeNo(verifyInfo.ServiceTradeNo); err == nil {
			_, err = model.CompleteEnterpriseRecharge(verifyInfo.ServiceTradeNo, providerPaymentReference, verifyInfo.Money, time.Now().UTC())
			return err
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	topUp := model.GetTopUpByTradeNo(verifyInfo.ServiceTradeNo)
	if topUp == nil || topUp.PaymentProvider != model.PaymentProviderEpay {
		return model.ErrTopUpNotFound
	}
	if topUp.Status == common.TopUpStatusSuccess && topUp.PricingVersion == 0 {
		return nil
	}
	pricingDigest := ""
	var err error
	if strings.TrimSpace(verifyInfo.Name) != "" {
		pricingDigest, err = parseTopUpPricingDescriptor(verifyInfo.Name)
	} else {
		// Xigua's signed callback has no description field. Its signed
		// sdorderno binds the immutable local pricing snapshot and total_fee.
		if err = model.ValidateTopUpPricing(topUp); err == nil {
			pricingDigest = topUp.PricingDigest
		}
	}
	if err != nil || pricingDigest != topUp.PricingDigest {
		return model.ErrTopUpPricingConflict
	}
	return model.RechargeEpay(
		verifyInfo.ServiceTradeNo, verifyInfo.Type, verifyInfo.Money, c.ClientIP(),
		providerPaymentReference, pricingDigest,
	)
}

func EpayNotify(c *gin.Context) {
	if !isEpayWebhookEnabled() {
		logger.LogWarn(c.Request.Context(), fmt.Sprintf("epay webhook rejected reason=webhook_disabled path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}

	params, err := collectEpayRequestParams(c)
	if err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("epay webhook form parse failed path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}
	logger.LogInfo(c.Request.Context(), fmt.Sprintf("epay webhook received path=%q client_ip=%s method=%s params=%q", c.Request.RequestURI, c.ClientIP(), c.Request.Method, epayLogParams(params)))
	if len(params) == 0 {
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}

	verifyInfo, err := verifyConfiguredEpayParams(params)
	if err != nil || !verifyInfo.VerifyStatus {
		if err != nil {
			logger.LogWarn(c.Request.Context(), fmt.Sprintf("epay webhook verify failed path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		} else {
			logger.LogWarn(c.Request.Context(), fmt.Sprintf("epay webhook verify failed path=%q client_ip=%s trade_no=%s callback_no=%s", c.Request.RequestURI, c.ClientIP(), verifyInfo.ServiceTradeNo, verifyInfo.TradeNo))
		}
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}

	if err := handleVerifiedEpayTopUp(c, verifyInfo); err != nil {
		logger.LogWarn(c.Request.Context(), fmt.Sprintf("epay webhook handle failed path=%q client_ip=%s trade_no=%s callback_no=%s trade_status=%s error=%q", c.Request.RequestURI, c.ClientIP(), verifyInfo.ServiceTradeNo, verifyInfo.TradeNo, verifyInfo.TradeStatus, err.Error()))
		_, _ = c.Writer.Write([]byte("fail"))
		return
	}

	logger.LogInfo(c.Request.Context(), fmt.Sprintf("epay webhook handled successfully trade_no=%s callback_no=%s payment_type=%s client_ip=%s", verifyInfo.ServiceTradeNo, verifyInfo.TradeNo, verifyInfo.Type, c.ClientIP()))
	_, _ = c.Writer.Write([]byte("success"))
}

func EpayReturn(c *gin.Context) {
	params, err := collectEpayRequestParams(c)
	if err != nil || len(params) == 0 {
		c.Redirect(http.StatusFound, epayWalletReturnPath("pending"))
		return
	}

	verifyInfo, err := verifyConfiguredEpayParams(params)
	if err != nil || !verifyInfo.VerifyStatus {
		c.Redirect(http.StatusFound, epayWalletReturnPath("fail"))
		return
	}

	if verifyInfo.TradeStatus != epay.StatusTradeSuccess {
		c.Redirect(http.StatusFound, epayWalletReturnPath("pending"))
		return
	}

	if err := handleVerifiedEpayTopUp(c, verifyInfo); err != nil {
		logger.LogWarn(c.Request.Context(), fmt.Sprintf("epay return handle failed path=%q client_ip=%s trade_no=%s callback_no=%s error=%q", c.Request.RequestURI, c.ClientIP(), verifyInfo.ServiceTradeNo, verifyInfo.TradeNo, err.Error()))
		c.Redirect(http.StatusFound, epayWalletReturnPath("fail"))
		return
	}

	c.Redirect(http.StatusFound, epayWalletReturnPath("success"))
}

func RequestAmount(c *gin.Context) {
	var req AmountRequest
	err := c.ShouldBindJSON(&req)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "参数错误"})
		return
	}

	if model.WalletPointsEnabled() && req.WalletProduct == "" {
		req.WalletProduct = "points"
	}
	if req.WalletProduct != "" {
		price, err := model.WalletPurchasePrice(req.WalletProduct, req.WalletPlan, req.Amount)
		if err != nil {
			c.JSON(http.StatusOK, gin.H{"message": "error", "data": "无效的积分或会员商品"})
			return
		}
		req.Amount = price
	}
	if req.WalletProduct == "" && req.Amount < getMinTopup() {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": fmt.Sprintf("充值数量不能小于 %d", getMinTopup())})
		return
	}
	if err := model.ValidateWalletDoubleCard(c.GetInt("id"), req.WalletDoubleCardID, req.Amount, req.WalletProduct, time.Now()); err != nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "充值翻倍卡不可用，请重新选择"})
		return
	}
	baseMoney := getPayMoney(req.Amount, "")
	pricing, err := previewTopUpPricing(baseMoney, "CNY")
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "payment handling fee configuration error"})
		return
	}
	payMoney, err := decimal.NewFromString(pricing.ChargedAmount)
	if err != nil || payMoney.LessThanOrEqual(decimal.NewFromFloat(0.01)) {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "充值金额过低"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": payMoney.StringFixed(2), "pricing": pricing})
}

func GetUserTopUps(c *gin.Context) {
	userId := c.GetInt("id")
	pageInfo := common.GetPageQuery(c)
	keyword := c.Query("keyword")

	topups, total, err := model.GetUserWalletTransactions(userId, keyword, pageInfo)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(topups)
	common.ApiSuccess(c, pageInfo)
}

func GetUserWalletDetails(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	details, err := model.GetUserWalletDetails(c.GetInt("id"), pageInfo.Page, pageInfo.PageSize)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.Header("X-Quota-Schema-Version", "2")
	c.Header("Vary", "X-Quota-Schema-Version")
	common.ApiSuccess(c, details)
}

// GetAllTopUps 管理员获取全平台充值记录
func GetAllTopUps(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	keyword := c.Query("keyword")

	topups, total, err := model.GetAllWalletTransactions(keyword, pageInfo)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(topups)
	common.ApiSuccess(c, pageInfo)
}

func GetBillingAdminStats(c *gin.Context) {
	days, _ := strconv.Atoi(c.DefaultQuery("days", "30"))
	timezoneOffsetMinutes, _ := strconv.Atoi(c.DefaultQuery("timezone_offset_minutes", "480"))
	stats, err := model.GetBillingAdminSummary(days, timezoneOffsetMinutes)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, stats)
}

func GetQuotaTransactions(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("p", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "50"))
	userId, _ := strconv.Atoi(c.Query("user_id"))
	startAt, _ := strconv.ParseInt(c.Query("start_at"), 10, 64)
	endAt, _ := strconv.ParseInt(c.Query("end_at"), 10, 64)
	result, err := model.GetQuotaTransactions(page, pageSize, userId, c.Query("account_type"), c.Query("event_type"), c.Query("source_type"), startAt, endAt)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

type AdminCompleteTopupRequest struct {
	TradeNo string `json:"trade_no"`
}

// AdminCompleteTopUp 管理员补单接口
func AdminCompleteTopUp(c *gin.Context) {
	var req AdminCompleteTopupRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.TradeNo == "" {
		common.ApiErrorMsg(c, "参数错误")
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
