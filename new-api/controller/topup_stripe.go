package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"

	"github.com/gin-gonic/gin"
	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/checkout/session"
	"github.com/stripe/stripe-go/v81/price"
	"github.com/stripe/stripe-go/v81/webhook"
	"github.com/thanhpk/randstr"
)

var stripeAdaptor = &StripeAdaptor{}

// StripePayRequest represents a payment request for Stripe checkout.
type StripePayRequest struct {
	// Amount is the quantity of units to purchase.
	Amount int64 `json:"amount"`
	// PaymentMethod specifies the payment method (e.g., "stripe").
	PaymentMethod string `json:"payment_method"`
	// SuccessURL is the optional custom URL to redirect after successful payment.
	// If empty, defaults to the server's console log page.
	SuccessURL string `json:"success_url,omitempty"`
	// CancelURL is the optional custom URL to redirect when payment is canceled.
	// If empty, defaults to the server's console topup page.
	CancelURL string `json:"cancel_url,omitempty"`
}

type StripeAdaptor struct {
}

func (*StripeAdaptor) RequestAmount(c *gin.Context, req *StripePayRequest) {
	if req.Amount < getStripeMinTopup() {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": fmt.Sprintf("充值数量不能小于 %d", getStripeMinTopup())})
		return
	}
	payMoney := float64(req.Amount)
	if payMoney <= 0.01 {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "充值金额过低"})
		return
	}
	pricing, err := previewTopUpPricing(payMoney, setting.StripeCurrency)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "payment handling fee configuration error"})
		return
	}
	displayAmount, err := topUpPricingDisplayAmount(pricing)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "payment handling fee configuration error"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": displayAmount, "pricing": pricing})
}

func (*StripeAdaptor) requestPayLegacy(c *gin.Context, req *StripePayRequest) {
	if req.PaymentMethod != model.PaymentMethodStripe {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "不支持的支付渠道"})
		return
	}
	if req.Amount < getStripeMinTopup() {
		c.JSON(http.StatusOK, gin.H{"message": fmt.Sprintf("充值数量不能小于 %d", getStripeMinTopup()), "data": 10})
		return
	}
	if req.Amount > 10000 {
		c.JSON(http.StatusOK, gin.H{"message": "充值数量不能大于 10000", "data": 10})
		return
	}

	if req.SuccessURL != "" && common.ValidateRedirectURL(req.SuccessURL) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "支付成功重定向URL不在可信任域名列表中", "data": ""})
		return
	}

	if req.CancelURL != "" && common.ValidateRedirectURL(req.CancelURL) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "支付取消重定向URL不在可信任域名列表中", "data": ""})
		return
	}

	id := c.GetInt("id")
	user, _ := model.GetUserById(id, false)
	chargedMoney := GetChargedAmount(float64(req.Amount), *user)

	reference := fmt.Sprintf("ai-open-tool-ref-%d-%d-%s", user.Id, time.Now().UnixMilli(), randstr.String(4))
	referenceId := "ref_" + common.Sha1([]byte(reference))

	payLink, err := genStripeLink(referenceId, user.StripeCustomer, user.Email, req.Amount, req.SuccessURL, req.CancelURL)
	if err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Stripe 创建 Checkout Session 失败 user_id=%d trade_no=%s amount=%d error=%q", id, referenceId, req.Amount, err.Error()))
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "拉起支付失败"})
		return
	}

	topUp := &model.TopUp{
		UserId:          id,
		Amount:          req.Amount,
		Money:           chargedMoney,
		TradeNo:         referenceId,
		PaymentMethod:   model.PaymentMethodStripe,
		PaymentProvider: model.PaymentProviderStripe,
		CreateTime:      time.Now().Unix(),
		Status:          common.TopUpStatusPending,
	}
	err = topUp.Insert()
	if err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Stripe 创建充值订单失败 user_id=%d trade_no=%s amount=%d error=%q", id, referenceId, req.Amount, err.Error()))
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "创建订单失败"})
		return
	}
	logger.LogInfo(c.Request.Context(), fmt.Sprintf("Stripe 充值订单创建成功 user_id=%d trade_no=%s amount=%d money=%.2f", id, referenceId, req.Amount, chargedMoney))
	c.JSON(http.StatusOK, gin.H{
		"message": "success",
		"data": gin.H{
			"pay_link": payLink,
		},
	})
}

func (*StripeAdaptor) RequestPay(c *gin.Context, req *StripePayRequest) {
	if req.PaymentMethod != model.PaymentMethodStripe {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "unsupported payment provider"})
		return
	}
	if req.Amount < getStripeMinTopup() || req.Amount > 10000 {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "invalid top-up amount"})
		return
	}
	if req.SuccessURL != "" && common.ValidateRedirectURL(req.SuccessURL) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "invalid success URL", "data": ""})
		return
	}
	if req.CancelURL != "" && common.ValidateRedirectURL(req.CancelURL) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "invalid cancel URL", "data": ""})
		return
	}
	if setting.StripePromotionCodesEnabled {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "promotion codes must be disabled for fixed handling-fee checkout"})
		return
	}
	id := c.GetInt("id")
	user, err := model.GetUserById(id, false)
	if err != nil || user == nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "user not found"})
		return
	}
	baseMoney := float64(req.Amount)
	reference := fmt.Sprintf("ai-open-tool-ref-%d-%d-%s", user.Id, time.Now().UnixMilli(), randstr.String(4))
	referenceID := "ref_" + common.Sha1([]byte(reference))
	topUp := &model.TopUp{
		UserId: id, Amount: req.Amount, TradeNo: referenceID,
		PaymentMethod: model.PaymentMethodStripe, PaymentProvider: model.PaymentProviderStripe,
		CreateTime: time.Now().Unix(), Status: common.TopUpStatusPending,
	}
	if err := prepareTopUpPricing(topUp, baseMoney, setting.StripeCurrency); err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Stripe pricing snapshot failed user_id=%d trade_no=%s error=%q", id, referenceID, err.Error()))
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "payment handling fee configuration error"})
		return
	}
	if err := topUp.Insert(); err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Stripe top-up insert failed user_id=%d trade_no=%s error=%q", id, referenceID, err.Error()))
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "failed to create order"})
		return
	}
	payLink, err := genStripePricedLink(topUp, user.StripeCustomer, user.Email, req.SuccessURL, req.CancelURL)
	if err != nil {
		_ = model.UpdatePendingTopUpStatus(referenceID, model.PaymentProviderStripe, common.TopUpStatusFailed)
		logger.LogError(c.Request.Context(), fmt.Sprintf("Stripe Checkout Session create failed user_id=%d trade_no=%s error=%q", id, referenceID, err.Error()))
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "failed to start payment"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": gin.H{
		"pay_link": payLink, "order_id": referenceID,
		"base_amount": topUp.BaseAmount, "handling_fee_amount": topUp.HandlingFeeAmount,
		"charged_amount": topUp.ChargedAmount, "currency": topUp.PricingCurrency,
	}})
}

func RequestStripeAmount(c *gin.Context) {
	var req StripePayRequest
	err := c.ShouldBindJSON(&req)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "参数错误"})
		return
	}
	stripeAdaptor.RequestAmount(c, &req)
}

func RequestStripePay(c *gin.Context) {
	var req StripePayRequest
	err := c.ShouldBindJSON(&req)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"message": "error", "data": "参数错误"})
		return
	}
	stripeAdaptor.RequestPay(c, &req)
}

func StripeWebhook(c *gin.Context) {
	ctx := c.Request.Context()
	if !isStripeWebhookEnabled() {
		logger.LogWarn(ctx, fmt.Sprintf("Stripe webhook 被拒绝 reason=webhook_disabled path=%q client_ip=%s", c.Request.RequestURI, c.ClientIP()))
		c.AbortWithStatus(http.StatusForbidden)
		return
	}

	payload, err := io.ReadAll(c.Request.Body)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("Stripe webhook 读取请求体失败 path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}

	signature := c.GetHeader("Stripe-Signature")
	logger.LogInfo(ctx, fmt.Sprintf("Stripe webhook received path=%q client_ip=%s body_bytes=%d", c.Request.RequestURI, c.ClientIP(), len(payload)))
	event, err := webhook.ConstructEventWithOptions(payload, signature, setting.StripeWebhookSecret, webhook.ConstructEventOptions{
		IgnoreAPIVersionMismatch: true,
	})

	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("Stripe webhook 验签失败 path=%q client_ip=%s error=%q", c.Request.RequestURI, c.ClientIP(), err.Error()))
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}

	callerIp := c.ClientIP()
	logger.LogInfo(ctx, fmt.Sprintf("Stripe webhook 验签成功 event_type=%s client_ip=%s path=%q", string(event.Type), callerIp, c.Request.RequestURI))
	if err := stageStripeAgentAdjustmentNotice(event); err != nil {
		logger.LogError(ctx, fmt.Sprintf("Stripe accounting notice staging failed event_id=%s event_type=%s error=%q", event.ID, event.Type, err.Error()))
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	var processingErr error
	switch event.Type {
	case stripe.EventTypeCheckoutSessionCompleted:
		processingErr = sessionCompleted(ctx, event, callerIp)
	case stripe.EventTypeCheckoutSessionExpired:
		sessionExpired(ctx, event)
	case stripe.EventTypeCheckoutSessionAsyncPaymentSucceeded:
		processingErr = sessionAsyncPaymentSucceeded(ctx, event, callerIp)
	case stripe.EventTypeCheckoutSessionAsyncPaymentFailed:
		sessionAsyncPaymentFailed(ctx, event, callerIp)
	default:
		logger.LogInfo(ctx, fmt.Sprintf("Stripe webhook 忽略事件 event_type=%s client_ip=%s", string(event.Type), callerIp))
	}
	if processingErr != nil {
		// A non-2xx response makes Stripe retry the same signed event. This is
		// required when the stable PaymentIntent/Charge ID or the atomic local
		// transaction is temporarily unavailable.
		logger.LogError(ctx, fmt.Sprintf("Stripe webhook 处理失败，等待重试 event_type=%s client_ip=%s error=%q", string(event.Type), callerIp, processingErr.Error()))
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}

	c.Status(http.StatusOK)
}

func stageStripeAgentAdjustmentNotice(event stripe.Event) error {
	objectType := ""
	switch event.Type {
	case stripe.EventTypeRefundCreated, stripe.EventTypeRefundUpdated, stripe.EventTypeRefundFailed:
		objectType = model.AgentStripeAdjustmentObjectRefund
	case stripe.EventTypeChargeDisputeCreated, stripe.EventTypeChargeDisputeUpdated,
		stripe.EventTypeChargeDisputeClosed, stripe.EventTypeChargeDisputeFundsWithdrawn,
		stripe.EventTypeChargeDisputeFundsReinstated:
		objectType = model.AgentStripeAdjustmentObjectDispute
	default:
		return nil
	}
	objectID := strings.TrimSpace(event.GetObjectValue("id"))
	expectedPrefix := "re_"
	if objectType == model.AgentStripeAdjustmentObjectDispute {
		expectedPrefix = "dp_"
	}
	if !strings.HasPrefix(objectID, expectedPrefix) || objectID == expectedPrefix ||
		!strings.HasPrefix(strings.TrimSpace(event.ID), "evt_") || event.Created <= 0 {
		return errors.New("Stripe adjustment event lacks immutable provider identifiers")
	}
	if strings.TrimSpace(event.Account) != "" {
		return errors.New("connected-account Stripe adjustment events are not supported by the platform payment ledger")
	}
	if strings.TrimSpace(event.APIVersion) != stripe.APIVersion || stripe.APIVersion != model.AgentStripeAdjustmentAPIVersion {
		return errors.New("Stripe adjustment event API version does not match the pinned SDK authority")
	}
	return model.RecordAgentStripeAdjustmentNoticeFromEvent(
		event.ID, objectType, objectID, string(event.Type), model.AgentStripeAdjustmentPlatformScope,
		event.Account, event.APIVersion, event.Livemode, time.Unix(event.Created, 0).UTC(),
	)
}

func sessionCompleted(ctx context.Context, event stripe.Event, callerIp string) error {
	customerId := event.GetObjectValue("customer")
	referenceId := event.GetObjectValue("client_reference_id")
	status := event.GetObjectValue("status")
	if "complete" != status {
		logger.LogWarn(ctx, fmt.Sprintf("Stripe checkout.completed 状态异常，忽略处理 trade_no=%s status=%s client_ip=%s", referenceId, status, callerIp))
		return nil
	}

	paymentStatus := event.GetObjectValue("payment_status")
	if paymentStatus != "paid" {
		logger.LogInfo(ctx, fmt.Sprintf("Stripe Checkout 支付未完成，等待异步结果 trade_no=%s payment_status=%s client_ip=%s", referenceId, paymentStatus, callerIp))
		return nil
	}

	return fulfillOrder(ctx, event, referenceId, customerId, callerIp)
}

// sessionAsyncPaymentSucceeded handles delayed payment methods (bank transfer, SEPA, etc.)
// that confirm payment after the checkout session completes.
func sessionAsyncPaymentSucceeded(ctx context.Context, event stripe.Event, callerIp string) error {
	customerId := event.GetObjectValue("customer")
	referenceId := event.GetObjectValue("client_reference_id")
	logger.LogInfo(ctx, fmt.Sprintf("Stripe 异步支付成功 trade_no=%s client_ip=%s", referenceId, callerIp))

	return fulfillOrder(ctx, event, referenceId, customerId, callerIp)
}

// sessionAsyncPaymentFailed marks orders as failed when delayed payment methods
// ultimately fail (e.g. bank transfer not received, SEPA rejected).
func sessionAsyncPaymentFailed(ctx context.Context, event stripe.Event, callerIp string) {
	referenceId := event.GetObjectValue("client_reference_id")
	logger.LogWarn(ctx, fmt.Sprintf("Stripe 异步支付失败 trade_no=%s client_ip=%s", referenceId, callerIp))

	if len(referenceId) == 0 {
		logger.LogWarn(ctx, fmt.Sprintf("Stripe 异步支付失败事件缺少订单号 client_ip=%s", callerIp))
		return
	}

	LockOrder(referenceId)
	defer UnlockOrder(referenceId)

	topUp := model.GetTopUpByTradeNo(referenceId)
	if topUp == nil {
		logger.LogWarn(ctx, fmt.Sprintf("Stripe 异步支付失败但本地订单不存在 trade_no=%s client_ip=%s", referenceId, callerIp))
		return
	}

	if topUp.PaymentProvider != model.PaymentProviderStripe {
		logger.LogWarn(ctx, fmt.Sprintf("Stripe 异步支付失败但订单支付网关不匹配 trade_no=%s payment_provider=%s client_ip=%s", referenceId, topUp.PaymentProvider, callerIp))
		return
	}

	if topUp.Status != common.TopUpStatusPending {
		logger.LogInfo(ctx, fmt.Sprintf("Stripe 异步支付失败但订单状态非 pending，忽略处理 trade_no=%s status=%s client_ip=%s", referenceId, topUp.Status, callerIp))
		return
	}

	topUp.Status = common.TopUpStatusFailed
	if err := topUp.Update(); err != nil {
		logger.LogError(ctx, fmt.Sprintf("Stripe 标记充值订单失败状态失败 trade_no=%s client_ip=%s error=%q", referenceId, callerIp, err.Error()))
		return
	}
	logger.LogInfo(ctx, fmt.Sprintf("Stripe 充值订单已标记为失败 trade_no=%s client_ip=%s", referenceId, callerIp))
}

// fulfillOrder is the shared logic for crediting quota after payment is confirmed.
func fulfillOrder(ctx context.Context, event stripe.Event, referenceId string, customerId string, callerIp string) error {
	if len(referenceId) == 0 {
		logger.LogWarn(ctx, fmt.Sprintf("Stripe 完成订单时缺少订单号 client_ip=%s", callerIp))
		return errors.New("Stripe Checkout Session is missing client_reference_id")
	}

	LockOrder(referenceId)
	defer UnlockOrder(referenceId)
	payload := map[string]any{
		"customer":     customerId,
		"amount_total": event.GetObjectValue("amount_total"),
		"currency":     strings.ToUpper(event.GetObjectValue("currency")),
		"event_type":   string(event.Type),
	}
	providerPaymentReference, err := stripePaymentObjectReference(event)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("Stripe 支付完成事件缺少可对账对象 trade_no=%s event_type=%s error=%q", referenceId, string(event.Type), err.Error()))
		return err
	}
	completion, err := model.NewAuthoritativePaymentCompletionFromMinorUnits(
		model.PaymentProviderStripe,
		event.GetObjectValue("amount_total"),
		strings.ToUpper(event.GetObjectValue("currency")),
		time.Unix(event.Created, 0).UTC(),
		providerPaymentReference,
	)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("Stripe 支付完成金额映射失败 trade_no=%s event_type=%s error=%q", referenceId, string(event.Type), err.Error()))
		return err
	}
	if err := model.CompleteSubscriptionOrder(referenceId, common.GetJsonString(payload), model.PaymentProviderStripe, "", completion); err == nil {
		logger.LogInfo(ctx, fmt.Sprintf("Stripe 订阅订单处理成功 trade_no=%s event_type=%s client_ip=%s", referenceId, string(event.Type), callerIp))
		return nil
	} else if err != nil && !errors.Is(err, model.ErrSubscriptionOrderNotFound) {
		logger.LogError(ctx, fmt.Sprintf("Stripe 订阅订单处理失败 trade_no=%s event_type=%s client_ip=%s error=%q", referenceId, string(event.Type), callerIp, err.Error()))
		return fmt.Errorf("complete Stripe subscription order: %w", err)
	}
	topUp := model.GetTopUpByTradeNo(referenceId)
	if topUp == nil || topUp.PaymentProvider != model.PaymentProviderStripe {
		return model.ErrTopUpNotFound
	}
	if topUp.Status == common.TopUpStatusSuccess && topUp.PricingVersion == 0 {
		return nil
	}
	pricingDigest, err := model.ValidateTopUpPricingMetadata(topUp, stripeEventMetadata(event))
	if err != nil {
		return fmt.Errorf("Stripe top-up pricing metadata: %w", err)
	}
	completion, err = model.BindTopUpPricingCompletion(completion, pricingDigest)
	if err != nil {
		return err
	}

	err = model.Recharge(referenceId, customerId, callerIp, completion)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("Stripe 充值处理失败 trade_no=%s event_type=%s client_ip=%s error=%q", referenceId, string(event.Type), callerIp, err.Error()))
		return fmt.Errorf("complete Stripe top-up: %w", err)
	}

	total, _ := strconv.ParseFloat(event.GetObjectValue("amount_total"), 64)
	currency := strings.ToUpper(event.GetObjectValue("currency"))
	logger.LogInfo(ctx, fmt.Sprintf("Stripe 充值成功 trade_no=%s amount_total=%.2f currency=%s event_type=%s client_ip=%s", referenceId, total/100, currency, string(event.Type), callerIp))
	return nil
}

func stripeEventMetadata(event stripe.Event) map[string]string {
	metadata := make(map[string]string)
	if event.Data == nil || event.Data.Object == nil {
		return metadata
	}
	raw, ok := event.Data.Object["metadata"]
	if !ok {
		return metadata
	}
	switch typed := raw.(type) {
	case map[string]string:
		for key, value := range typed {
			metadata[key] = value
		}
	case map[string]any:
		for key, value := range typed {
			if text, ok := value.(string); ok {
				metadata[key] = text
			}
		}
	}
	return metadata
}

// stripePaymentObjectReference accepts only Stripe objects that the fee worker
// can query directly. Checkout Session totals and local order IDs are never
// persisted as a substitute for PaymentIntent/Charge settlement evidence.
func stripePaymentObjectReference(event stripe.Event) (string, error) {
	if event.Data == nil || event.Data.Object == nil {
		return "", errors.New("Stripe event data is missing")
	}
	for _, candidate := range []struct {
		field  string
		prefix string
	}{
		{field: "payment_intent", prefix: "pi_"},
		{field: "charge", prefix: "ch_"},
	} {
		value := event.Data.Object[candidate.field]
		reference := ""
		switch typed := value.(type) {
		case string:
			reference = typed
		case map[string]any:
			if id, ok := typed["id"].(string); ok {
				reference = id
			}
		}
		reference = strings.TrimSpace(reference)
		if strings.HasPrefix(reference, candidate.prefix) && len(reference) > len(candidate.prefix) {
			return reference, nil
		}
	}
	return "", errors.New("Stripe event has no stable PaymentIntent or Charge ID")
}

func sessionExpired(ctx context.Context, event stripe.Event) {
	referenceId := event.GetObjectValue("client_reference_id")
	status := event.GetObjectValue("status")
	if "expired" != status {
		logger.LogWarn(ctx, fmt.Sprintf("Stripe checkout.expired 状态异常，忽略处理 trade_no=%s status=%s", referenceId, status))
		return
	}

	if len(referenceId) == 0 {
		logger.LogWarn(ctx, "Stripe checkout.expired 缺少订单号")
		return
	}

	// Subscription order expiration
	LockOrder(referenceId)
	defer UnlockOrder(referenceId)
	if err := model.ExpireSubscriptionOrder(referenceId, model.PaymentProviderStripe); err == nil {
		logger.LogInfo(ctx, fmt.Sprintf("Stripe 订阅订单已过期 trade_no=%s", referenceId))
		return
	} else if err != nil && !errors.Is(err, model.ErrSubscriptionOrderNotFound) {
		logger.LogError(ctx, fmt.Sprintf("Stripe 订阅订单过期处理失败 trade_no=%s error=%q", referenceId, err.Error()))
		return
	}

	err := model.UpdatePendingTopUpStatus(referenceId, model.PaymentProviderStripe, common.TopUpStatusExpired)
	if errors.Is(err, model.ErrTopUpNotFound) {
		logger.LogWarn(ctx, fmt.Sprintf("Stripe 充值订单不存在，无法标记过期 trade_no=%s", referenceId))
		return
	}
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("Stripe 充值订单过期处理失败 trade_no=%s error=%q", referenceId, err.Error()))
		return
	}

	logger.LogInfo(ctx, fmt.Sprintf("Stripe 充值订单已过期 trade_no=%s", referenceId))
}

// genStripeLink generates a Stripe Checkout session URL for payment.
// It creates a new checkout session with the specified parameters and returns the payment URL.
//
// Parameters:
//   - referenceId: unique reference identifier for the transaction
//   - customerId: existing Stripe customer ID (empty string if new customer)
//   - email: customer email address for new customer creation
//   - amount: quantity of units to purchase
//   - successURL: custom URL to redirect after successful payment (empty for default)
//   - cancelURL: custom URL to redirect when payment is canceled (empty for default)
//
// Returns the checkout session URL or an error if the session creation fails.
func genStripePricedLink(topUp *model.TopUp, customerID string, email string, successURL string, cancelURL string) (string, error) {
	if !strings.HasPrefix(setting.StripeApiSecret, "sk_") && !strings.HasPrefix(setting.StripeApiSecret, "rk_") {
		return "", fmt.Errorf("invalid Stripe API key")
	}
	if topUp == nil || model.ValidateTopUpPricing(topUp) != nil {
		return "", model.ErrTopUpPricingRequired
	}
	if setting.StripePromotionCodesEnabled {
		return "", errors.New("Stripe promotion codes are incompatible with exact 5% handling-fee checkout")
	}
	stripe.Key = setting.StripeApiSecret
	templatePrice, err := price.Get(strings.TrimSpace(setting.StripePriceId), nil)
	if err != nil {
		return "", fmt.Errorf("retrieve Stripe price template: %w", err)
	}
	if templatePrice == nil || templatePrice.Product == nil || strings.TrimSpace(templatePrice.Product.ID) == "" ||
		!strings.EqualFold(string(templatePrice.Currency), topUp.PricingCurrency) {
		return "", errors.New("Stripe price template product/currency does not match top-up pricing")
	}
	minorAmount, err := model.TopUpChargedMinorUnits(topUp)
	if err != nil {
		return "", err
	}
	metadata, err := model.TopUpPricingMetadata(topUp)
	if err != nil {
		return "", err
	}
	if successURL == "" {
		successURL = paymentReturnPath("/console/log")
	}
	if cancelURL == "" {
		cancelURL = paymentReturnPath("/console/topup")
	}
	params := &stripe.CheckoutSessionParams{
		ClientReferenceID: stripe.String(topUp.TradeNo), SuccessURL: stripe.String(successURL),
		CancelURL: stripe.String(cancelURL), Mode: stripe.String(string(stripe.CheckoutSessionModePayment)),
		AllowPromotionCodes: stripe.Bool(false), Metadata: metadata,
		PaymentIntentData: &stripe.CheckoutSessionPaymentIntentDataParams{Metadata: metadata},
		LineItems: []*stripe.CheckoutSessionLineItemParams{{
			Quantity: stripe.Int64(1), PriceData: &stripe.CheckoutSessionLineItemPriceDataParams{
				Currency: stripe.String(strings.ToLower(topUp.PricingCurrency)),
				Product:  stripe.String(templatePrice.Product.ID), UnitAmount: stripe.Int64(minorAmount),
			},
		}},
	}
	if customerID == "" {
		if email != "" {
			params.CustomerEmail = stripe.String(email)
		}
		params.CustomerCreation = stripe.String(string(stripe.CheckoutSessionCustomerCreationAlways))
	} else {
		params.Customer = stripe.String(customerID)
	}
	result, err := session.New(params)
	if err != nil {
		return "", err
	}
	if result == nil || strings.TrimSpace(result.URL) == "" {
		return "", errors.New("Stripe returned an empty checkout URL")
	}
	return result.URL, nil
}

func genStripeLink(referenceId string, customerId string, email string, amount int64, successURL string, cancelURL string) (string, error) {
	if !strings.HasPrefix(setting.StripeApiSecret, "sk_") && !strings.HasPrefix(setting.StripeApiSecret, "rk_") {
		return "", fmt.Errorf("无效的Stripe API密钥")
	}

	stripe.Key = setting.StripeApiSecret

	// Use custom URLs if provided, otherwise use defaults
	if successURL == "" {
		successURL = paymentReturnPath("/console/log")
	}
	if cancelURL == "" {
		cancelURL = paymentReturnPath("/console/topup")
	}

	params := &stripe.CheckoutSessionParams{
		ClientReferenceID: stripe.String(referenceId),
		SuccessURL:        stripe.String(successURL),
		CancelURL:         stripe.String(cancelURL),
		LineItems: []*stripe.CheckoutSessionLineItemParams{
			{
				Price:    stripe.String(setting.StripePriceId),
				Quantity: stripe.Int64(amount),
			},
		},
		Mode:                stripe.String(string(stripe.CheckoutSessionModePayment)),
		AllowPromotionCodes: stripe.Bool(setting.StripePromotionCodesEnabled),
	}

	if "" == customerId {
		if "" != email {
			params.CustomerEmail = stripe.String(email)
		}

		params.CustomerCreation = stripe.String(string(stripe.CheckoutSessionCustomerCreationAlways))
	} else {
		params.Customer = stripe.String(customerId)
	}

	result, err := session.New(params)
	if err != nil {
		return "", err
	}

	return result.URL, nil
}

func GetChargedAmount(count float64, _ model.User) float64 {
	return count
}

func getStripePayMoney(amount float64, _ string) float64 {
	return amount
}

func getStripeMinTopup() int64 {
	return int64(setting.StripeMinTopUp)
}
