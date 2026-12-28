package controller

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

func timedPoolPaymentMethods() []map[string]string {
	methods := []map[string]string{}
	if !isEpayWebhookConfigured() || !operation_setting.IsPaymentComplianceConfirmed() {
		return methods
	}
	for _, method := range operation_setting.PayMethods {
		switch method["type"] {
		case "alipay", "wxpay", "alipaywap", "wxh5":
			methods = append(methods, map[string]string{"type": method["type"], "name": method["name"]})
		}
	}
	return methods
}

func CheckoutTimedPool(c *gin.Context) {
	if !requirePaymentCompliance(c) {
		return
	}
	var request struct {
		Date          string `json:"date"`
		PriceQuota    int    `json:"price_quota"`
		PaymentMethod string `json:"payment_method"`
	}
	if c.ShouldBindJSON(&request) != nil {
		c.JSON(400, gin.H{"success": false, "message": "无效的购买请求"})
		return
	}
	allowed := false
	for _, method := range timedPoolPaymentMethods() {
		if method["type"] == request.PaymentMethod {
			allowed = true
		}
	}
	if !allowed {
		c.JSON(400, gin.H{"success": false, "message": "请选择已启用的在线支付方式"})
		return
	}
	order, err := model.CreateTimedPoolOrder(c.GetInt("id"), request.Date, request.PriceQuota, request.PaymentMethod, time.Now())
	if err != nil {
		c.JSON(409, gin.H{"success": false, "message": err.Error()})
		return
	}
	base := strings.TrimRight(service.GetCallbackAddress(), "/")
	_, payURL, _, err := buildConfiguredEpayPurchase(order.PaymentMethod, order.TradeNo, fmt.Sprintf("%d.%02d", order.AmountCents/100, order.AmountCents%100), base+"/api/timed-pool/payment/notify", base+"/api/timed-pool/payment/return", c.ClientIP())
	parsed, parseErr := url.Parse(payURL)
	if err != nil || parseErr != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		c.JSON(503, gin.H{"success": false, "message": "支付入口暂不可用，请稍后重试或取消待支付订单"})
		return
	}
	c.JSON(200, gin.H{"success": true, "data": gin.H{"pay_url": payURL, "order": order}})
}

func CancelTimedPoolPayment(c *gin.Context) {
	if err := model.CancelTimedPoolOrder(c.GetInt("id"), c.Param("trade")); err != nil {
		c.JSON(409, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(200, gin.H{"success": true})
}

func TimedPoolPaymentNotify(c *gin.Context) {
	if !isEpayWebhookConfigured() {
		c.String(http.StatusServiceUnavailable, "fail")
		return
	}
	params, err := collectEpayRequestParams(c)
	if err != nil || params["customerid"] != strings.TrimSpace(operation_setting.EpayId) {
		c.String(400, "fail")
		return
	}
	evidence, err := verifyConfiguredEpayParams(params)
	if err != nil || !evidence.VerifyStatus || evidence.TradeStatus != "TRADE_SUCCESS" {
		c.String(400, "fail")
		return
	}
	if err := model.CompleteTimedPoolOrder(evidence.ServiceTradeNo, evidence.Type, evidence.Money, evidence.TradeNo, time.Now()); err != nil {
		c.String(409, "fail")
		return
	}
	c.String(200, "success")
}

// Browser redirects are not evidence of payment. Only the signed notification
// changes entitlement; the wallet polls today's authoritative payment state.
func TimedPoolPaymentReturn(c *gin.Context) {
	c.Redirect(http.StatusFound, paymentReturnPath("/wallet?timed_pool=returned"))
}
