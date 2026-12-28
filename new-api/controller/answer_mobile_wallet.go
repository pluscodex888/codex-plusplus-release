package controller

import (
	"crypto/sha256"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

type answerMobileWalletPageRequest struct {
	answerProvisionDefaultTokenRequest
	Page     int `json:"page"`
	PageSize int `json:"page_size"`
}

type answerMobileWalletInfoRequest struct {
	answerProvisionDefaultTokenRequest
}

type answerMobileWalletAmountRequest struct {
	answerProvisionDefaultTokenRequest
	Amount        int64  `json:"amount"`
	PaymentMethod string `json:"payment_method"`
}

type answerMobileWalletCheckoutRequest struct {
	answerProvisionDefaultTokenRequest
	Amount         int64  `json:"amount"`
	PaymentMethod  string `json:"payment_method"`
	IdempotencyKey string `json:"idempotency_key"`
}

type answerMobileWalletPayMethod struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	MinTopUp int64  `json:"min_topup"`
}

type answerMobileWalletTopUpInfo struct {
	RechargePromotion         model.RechargePromotion       `json:"recharge_promotion"`
	Enabled                   bool                          `json:"enabled"`
	Currency                  string                        `json:"currency"`
	MinTopUp                  int64                         `json:"min_topup"`
	AmountOptions             []int                         `json:"amount_options"`
	PayMethods                []answerMobileWalletPayMethod `json:"pay_methods"`
	HandlingFeeBasisPoints    int                           `json:"handling_fee_basis_points"`
	MemberDayEnabled          bool                          `json:"member_day_enabled"`
	MemberDayActive           bool                          `json:"member_day_active"`
	MemberDayBonusPreview     map[int64]int64               `json:"member_day_bonus_preview"`
	MemberDayBonusExpiryHours int                           `json:"member_day_bonus_expiry_hours"`
}

type answerMobileWalletCheckoutResult struct {
	TradeNo          string `json:"trade_no"`
	Status           string `json:"status"`
	TopUpAmount      string `json:"topup_amount"`
	ChargedAmount    string `json:"charged_amount"`
	Currency         string `json:"currency"`
	PaymentMethod    string `json:"payment_method"`
	PayURL           string `json:"pay_url,omitempty"`
	IdempotentReplay bool   `json:"idempotent_replay"`
}

func AnswerMobileWalletDetails(c *gin.Context) {
	req, ok := readAnswerMobileWalletPageRequest(c)
	if !ok {
		return
	}
	details, err := model.GetAnswerMobileWalletDetails(answerMobileProvisionInput(req.answerProvisionDefaultTokenRequest, c), req.Page, req.PageSize)
	answerMobileWalletResult(c, details, err)
}

func AnswerMobileWalletPaidOrders(c *gin.Context) {
	req, ok := readAnswerMobileWalletPageRequest(c)
	if !ok {
		return
	}
	orders, err := model.GetAnswerMobilePaidOrders(answerMobileProvisionInput(req.answerProvisionDefaultTokenRequest, c), req.Page, req.PageSize)
	answerMobileWalletResult(c, orders, err)
}

func AnswerMobileWalletTopUpInfo(c *gin.Context) {
	body, err := readAnswerInternalBody(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "failed to read request body"})
		return
	}
	if !verifyAnswerInternalSignature(c, body) {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "invalid internal signature"})
		return
	}
	var req answerMobileWalletInfoRequest
	if err := common.DecodeJsonStrict(body, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid request body"})
		return
	}
	balance, err := model.GetAnswerRelayBalance(answerMobileProvisionInput(req.answerProvisionDefaultTokenRequest, c))
	if err != nil {
		answerMobileWalletResult(c, nil, err)
		return
	}
	promotion, err := model.GetRechargePromotion(balance.UserID, time.Now())
	if err != nil {
		answerMobileWalletResult(c, nil, err)
		return
	}
	methods := answerMobileWalletH5Methods()
	info := &answerMobileWalletTopUpInfo{
		RechargePromotion:         promotion,
		Enabled:                   isEpayTopUpEnabled() && len(methods) > 0,
		Currency:                  "CNY",
		MinTopUp:                  getMinTopup(),
		AmountOptions:             append([]int(nil), operation_setting.GetPaymentSetting().AmountOptions...),
		PayMethods:                methods,
		HandlingFeeBasisPoints:    model.TopUpHandlingFeeBasisPoints,
		MemberDayEnabled:          operation_setting.GetPaymentSetting().MemberDayEnabled,
		MemberDayActive:           promotion.Kind == model.RechargePromotionMemberDay,
		MemberDayBonusPreview:     map[int64]int64{},
		MemberDayBonusExpiryHours: int(model.MemberDayGiftExpiry / time.Hour),
	}
	if info.MemberDayActive {
		info.MemberDayBonusPreview = promotion.BonusPreview
	}
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeCNY {
		info.AmountOptions = []int{1, 10, 50, 100, 200, 300, 500}
	}
	answerMobileWalletResult(c, info, nil)
}

func AnswerMobileWalletAmount(c *gin.Context) {
	body, err := readAnswerInternalBody(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "failed to read request body"})
		return
	}
	if !verifyAnswerInternalSignature(c, body) {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "invalid internal signature"})
		return
	}
	var req answerMobileWalletAmountRequest
	if err := common.DecodeJsonStrict(body, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid request body"})
		return
	}
	if _, err := model.GetAnswerRelayBalance(answerMobileProvisionInput(req.answerProvisionDefaultTokenRequest, c)); err != nil {
		answerMobileWalletResult(c, nil, err)
		return
	}
	method, ok := answerMobileWalletH5Method(req.PaymentMethod)
	if !ok || req.Amount < maxInt64(getMinTopup(), method.MinTopUp) {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"success": false, "message": "invalid mobile top-up amount or payment method"})
		return
	}
	pricing, err := previewTopUpPricing(getPayMoney(req.Amount, ""), "CNY")
	answerMobileWalletResult(c, pricing, err)
}

func AnswerMobileWalletCheckout(c *gin.Context) {
	body, err := readAnswerInternalBody(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "failed to read request body"})
		return
	}
	if !verifyAnswerInternalSignature(c, body) {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "invalid internal signature"})
		return
	}
	var req answerMobileWalletCheckoutRequest
	if err := common.DecodeJsonStrict(body, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid request body"})
		return
	}
	balance, err := model.GetAnswerRelayBalance(answerMobileProvisionInput(req.answerProvisionDefaultTokenRequest, c))
	if err != nil {
		answerMobileWalletResult(c, nil, err)
		return
	}
	method, ok := answerMobileWalletH5Method(req.PaymentMethod)
	if !ok || req.Amount < maxInt64(getMinTopup(), method.MinTopUp) || !validAnswerMobileIdempotencyKey(req.IdempotencyKey) {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"success": false, "message": "invalid mobile checkout request"})
		return
	}
	if !isEpayTopUpEnabled() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "mobile H5 payment is unavailable"})
		return
	}
	result, err := createAnswerMobileWalletCheckout(balance.UserID, req.Amount, method.Type, req.IdempotencyKey, answerProvisionClientIP(req.ClientIP, c))
	answerMobileWalletResult(c, result, err)
}

func readAnswerMobileWalletPageRequest(c *gin.Context) (answerMobileWalletPageRequest, bool) {
	body, err := readAnswerInternalBody(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "failed to read request body"})
		return answerMobileWalletPageRequest{}, false
	}
	if !verifyAnswerInternalSignature(c, body) {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "invalid internal signature"})
		return answerMobileWalletPageRequest{}, false
	}
	var req answerMobileWalletPageRequest
	if err := common.DecodeJsonStrict(body, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid request body"})
		return answerMobileWalletPageRequest{}, false
	}
	return req, true
}

func answerMobileProvisionInput(req answerProvisionDefaultTokenRequest, c *gin.Context) model.AnswerProvisionInput {
	return model.AnswerProvisionInput{
		ExternalUserID: req.ExternalUserID,
		Username:       req.Username,
		DisplayName:    req.DisplayName,
		Email:          req.Email,
		Status:         req.Status,
		Role:           req.Role,
		Group:          req.Group,
		UserQuota:      req.UserQuota,
		TokenName:      req.TokenName,
		TokenQuota:     req.TokenQuota,
		TokenUnlimited: req.TokenUnlimited,
		ClientIP:       answerProvisionClientIP(req.ClientIP, c),
	}
}

func answerMobileWalletResult(c *gin.Context, data any, err error) {
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": data})
}

func answerMobileWalletH5Methods() []answerMobileWalletPayMethod {
	methods := make([]answerMobileWalletPayMethod, 0, 2)
	seen := map[string]struct{}{}
	for _, configured := range operation_setting.PayMethods {
		target := answerMobileH5PaymentType(configured["type"])
		if target == "" {
			continue
		}
		if _, exists := seen[target]; exists {
			continue
		}
		seen[target] = struct{}{}
		name := strings.TrimSpace(configured["name"])
		if name == "" {
			if target == "alipaywap" {
				name = "支付宝"
			} else {
				name = "微信支付"
			}
		}
		minTopUp := getMinTopup()
		if parsed, err := strconv.ParseInt(strings.TrimSpace(configured["min_topup"]), 10, 64); err == nil && parsed > minTopUp {
			minTopUp = parsed
		}
		methods = append(methods, answerMobileWalletPayMethod{Name: name, Type: target, MinTopUp: minTopUp})
	}
	return methods
}

func answerMobileWalletH5Method(paymentMethod string) (answerMobileWalletPayMethod, bool) {
	wanted := strings.ToLower(strings.TrimSpace(paymentMethod))
	for _, method := range answerMobileWalletH5Methods() {
		if method.Type == wanted {
			return method, true
		}
	}
	return answerMobileWalletPayMethod{}, false
}

func answerMobileH5PaymentType(configured string) string {
	switch strings.ToLower(strings.TrimSpace(configured)) {
	case "alipay", "alipaywap":
		return "alipaywap"
	case "wxpay", "wechat", "wxh5":
		return "wxh5"
	default:
		return ""
	}
}

func validAnswerMobileIdempotencyKey(value string) bool {
	value = strings.TrimSpace(value)
	if len(value) < 8 || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("._:-", r) {
			continue
		}
		return false
	}
	return true
}

func createAnswerMobileWalletCheckout(userID int, amount int64, paymentMethod, idempotencyKey, clientIP string) (*answerMobileWalletCheckoutResult, error) {
	digest := sha256.Sum256([]byte(strconv.Itoa(userID) + "\n" + strings.TrimSpace(idempotencyKey)))
	tradeNo := fmt.Sprintf("MOB%dNO%X", userID, digest[:12])
	if existing := model.GetTopUpByTradeNo(tradeNo); existing != nil {
		return replayAnswerMobileWalletCheckout(existing, userID, amount, paymentMethod, clientIP)
	}
	baseMoney := getPayMoney(amount, "")
	payMoney := getPayableMoney(amount, "", paymentMethod)
	if payMoney < 0.01 || math.IsNaN(payMoney) || math.IsInf(payMoney, 0) {
		return nil, fmt.Errorf("mobile top-up amount is too low")
	}
	topUp := &model.TopUp{
		UserId:          userID,
		Amount:          amount,
		Money:           payMoney,
		TradeNo:         tradeNo,
		PaymentMethod:   paymentMethod,
		PaymentProvider: model.PaymentProviderEpay,
		CreateTime:      time.Now().Unix(),
		Status:          common.TopUpStatusPending,
	}
	if err := prepareTopUpPricing(topUp, baseMoney, "CNY"); err != nil {
		return nil, err
	}
	if err := topUp.Insert(); err != nil {
		existing := model.GetTopUpByTradeNo(tradeNo)
		if existing == nil {
			return nil, err
		}
		return replayAnswerMobileWalletCheckout(existing, userID, amount, paymentMethod, clientIP)
	}
	return buildAnswerMobileWalletCheckout(topUp, clientIP, false)
}

func replayAnswerMobileWalletCheckout(topUp *model.TopUp, userID int, amount int64, paymentMethod, clientIP string) (*answerMobileWalletCheckoutResult, error) {
	if topUp.UserId != userID || topUp.Amount != amount || topUp.PaymentMethod != paymentMethod || topUp.PaymentProvider != model.PaymentProviderEpay {
		return nil, fmt.Errorf("mobile checkout idempotency conflict")
	}
	if topUp.Status != common.TopUpStatusPending && topUp.Status != common.TopUpStatusSuccess {
		return nil, fmt.Errorf("mobile checkout idempotency key is no longer reusable")
	}
	return buildAnswerMobileWalletCheckout(topUp, clientIP, true)
}

func buildAnswerMobileWalletCheckout(topUp *model.TopUp, clientIP string, replay bool) (*answerMobileWalletCheckoutResult, error) {
	chargedAmount := strconv.FormatFloat(topUp.Money, 'f', 2, 64)
	currency := "CNY"
	if topUp.PricingVersion == model.TopUpPricingVersion {
		if strings.TrimSpace(topUp.PricingCurrency) != "" {
			currency = strings.TrimSpace(topUp.PricingCurrency)
		}
		var err error
		chargedAmount, err = answerMobileWalletProviderAmount(topUp.ChargedAmount, currency)
		if err != nil {
			return nil, err
		}
	}
	result := &answerMobileWalletCheckoutResult{
		TradeNo:          topUp.TradeNo,
		Status:           topUp.Status,
		TopUpAmount:      strconv.FormatInt(topUp.Amount, 10),
		ChargedAmount:    chargedAmount,
		Currency:         currency,
		PaymentMethod:    topUp.PaymentMethod,
		IdempotentReplay: replay,
	}
	if topUp.Status == common.TopUpStatusSuccess {
		return result, nil
	}
	descriptor, err := topUpPricingDescriptor(topUp)
	if err != nil {
		return nil, err
	}
	callbackAddress := strings.TrimRight(service.GetCallbackAddress(), "/")
	_, payURL, _, err := buildConfiguredEpayPurchase(
		topUp.PaymentMethod,
		topUp.TradeNo,
		chargedAmount,
		callbackAddress+"/user/1Mj3OC16/epay",
		callbackAddress+"/user/1Mj3OC16/epay-return",
		clientIP,
		descriptor,
	)
	if err != nil {
		if !replay {
			_ = model.UpdatePendingTopUpStatus(topUp.TradeNo, model.PaymentProviderEpay, common.TopUpStatusFailed)
		}
		return nil, err
	}
	result.PayURL = payURL
	return result, nil
}

func answerMobileWalletProviderAmount(raw string, currency string) (string, error) {
	amount, err := decimal.NewFromString(strings.TrimSpace(raw))
	if err != nil || !amount.IsPositive() {
		return "", fmt.Errorf("mobile top-up charged amount is invalid")
	}
	scale, err := model.TopUpCurrencyScale(currency)
	if err != nil {
		return "", err
	}
	if !amount.Equal(amount.Round(scale)) {
		return "", fmt.Errorf("mobile top-up charged amount exceeds currency precision")
	}
	return amount.StringFixed(scale), nil
}

func maxInt64(left, right int64) int64 {
	if left > right {
		return left
	}
	return right
}
