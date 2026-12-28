package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const enterpriseInternalBodyLimit = 1 << 20

type enterpriseAPIEnvelope struct {
	RequestID   string `json:"request_id"`
	Code        string `json:"code"`
	Message     string `json:"message"`
	Data        any    `json:"data"`
	FieldErrors []any  `json:"field_errors"`
	ServerTime  string `json:"server_time"`
}

func enterpriseReply(c *gin.Context, status int, requestID, code, message string, data any) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Quota-Schema-Version", strconv.Itoa(model.EnterpriseQuotaSchemaVersion))
	c.Header("Vary", "X-Quota-Schema-Version")
	c.JSON(status, enterpriseAPIEnvelope{RequestID: requestID, Code: code, Message: message, Data: data,
		FieldErrors: []any{}, ServerTime: time.Now().UTC().Format(time.RFC3339Nano)})
}

func readEnterpriseSignedBody(c *gin.Context, quotaRequired bool) ([]byte, string, bool) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, enterpriseInternalBodyLimit+1))
	if err != nil || len(body) > enterpriseInternalBodyLimit {
		enterpriseReply(c, http.StatusBadRequest, "unknown", "INVALID_ARGUMENT", "request body is invalid or too large", nil)
		return nil, "", false
	}
	requestID, _, err := service.VerifyEnterpriseInternalRequest(c.Request, body, quotaRequired)
	if err != nil {
		enterpriseReply(c, http.StatusUnauthorized, "unknown", "INTERNAL_AUTH_FAILED", "internal request authentication failed", nil)
		return nil, "", false
	}
	return body, requestID, true
}

func readEnterpriseAdjustmentSignedBody(c *gin.Context, quotaRequired bool) ([]byte, string, string, bool) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, enterpriseInternalBodyLimit+1))
	if err != nil || len(body) > enterpriseInternalBodyLimit {
		enterpriseReply(c, http.StatusBadRequest, "unknown", "INVALID_ARGUMENT", "request body is invalid or too large", nil)
		return nil, "", "", false
	}
	requestID, appID, err := service.VerifyEnterpriseWalletAdjustmentRequest(c.Request, body, quotaRequired)
	if err != nil {
		enterpriseReply(c, http.StatusUnauthorized, "unknown", "INTERNAL_AUTH_FAILED", "internal request authentication failed", nil)
		return nil, "", "", false
	}
	return body, requestID, appID, true
}

func requireEnterpriseIdempotencyKey(c *gin.Context) (string, bool) {
	values := c.Request.Header.Values("Idempotency-Key")
	if len(values) != 1 || len(values[0]) < 8 || len(values[0]) > 128 || strings.TrimSpace(values[0]) != values[0] ||
		strings.Contains(values[0], ",") {
		return "", false
	}
	for _, character := range values[0] {
		if character < '!' || character > '~' {
			return "", false
		}
	}
	return values[0], true
}

func parsePositiveInt64String(value string) (int64, error) {
	if value == "" || (len(value) > 1 && value[0] == '0') || value[0] == '+' || value[0] == '-' {
		return 0, fmt.Errorf("not canonical")
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil || parsed <= 0 || strconv.FormatInt(parsed, 10) != value {
		return 0, fmt.Errorf("not a positive int64")
	}
	return parsed, nil
}

func parseSignedInt64String(value string) (int64, error) {
	if value == "" || value[0] == '+' || value == "-0" || (len(value) > 1 && value[0] == '0') {
		return 0, fmt.Errorf("not canonical")
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil || strconv.FormatInt(parsed, 10) != value {
		return 0, fmt.Errorf("not int64")
	}
	return parsed, nil
}

func enterpriseRequestDigest(body []byte) string {
	digest := sha256.Sum256(body)
	return hex.EncodeToString(digest[:])
}

func enterpriseQuotaRequestDigest(body []byte) string {
	digest := sha256.Sum256(append([]byte(strconv.Itoa(model.EnterpriseQuotaSchemaVersion)+"\n"), body...))
	return hex.EncodeToString(digest[:])
}

func EnterpriseEnsureAccount(c *gin.Context) {
	body, requestID, ok := readEnterpriseSignedBody(c, true)
	if !ok {
		return
	}
	var request struct {
		CreationRequestID  string `json:"creation_request_id"`
		EnterpriseID       string `json:"enterprise_id"`
		QuotaSchemaVersion int    `json:"quota_schema_version"`
	}
	if err := common.DecodeJsonStrict(body, &request); err != nil || request.EnterpriseID != c.Param("enterprise_id") || request.CreationRequestID == "" || request.QuotaSchemaVersion != model.EnterpriseQuotaSchemaVersion {
		enterpriseReply(c, http.StatusBadRequest, requestID, "INVALID_ARGUMENT", "enterprise wallet request is invalid", nil)
		return
	}
	if err := model.EnsureEnterpriseWallet(request.EnterpriseID); err != nil {
		enterpriseReply(c, http.StatusConflict, requestID, "ENTERPRISE_WALLET_CONFLICT", err.Error(), nil)
		return
	}
	enterpriseReply(c, http.StatusOK, requestID, "OK", "", map[string]any{"enterprise_id": request.EnterpriseID, "wallet_type": "CNY_QUOTA", "wallet_schema_version": model.EnterpriseQuotaSchemaVersion, "currency": model.EnterpriseCurrency, "status": "READY"})
}

func EnterpriseGetWallet(c *gin.Context) {
	_, requestID, ok := readEnterpriseSignedBody(c, true)
	if !ok {
		return
	}
	wallet, err := model.GetEnterpriseWallet(c.Param("enterprise_id"))
	if err != nil {
		enterpriseReply(c, http.StatusNotFound, requestID, "ENTERPRISE_NOT_FOUND", "enterprise wallet was not found", nil)
		return
	}
	enterpriseReply(c, http.StatusOK, requestID, "OK", "", map[string]any{"enterprise_id": wallet.EnterpriseID, "wallet_type": "CNY_QUOTA", "cash_withdrawable": false, "currency": model.EnterpriseCurrency,
		"available_cny_amount": strconv.FormatInt(wallet.AvailableCreditUnits, 10), "pending_order_cny_amount": strconv.FormatInt(wallet.PendingOrderCreditUnits, 10),
		"frozen_cny_amount": strconv.FormatInt(wallet.FrozenCreditUnits, 10), "wallet_revision": wallet.Revision,
		"data_as_of": time.Unix(wallet.UpdatedAt, 0).UTC().Format(time.RFC3339Nano)})
}

func EnterpriseGetWalletLedger(c *gin.Context) {
	_, requestID, ok := readEnterpriseSignedBody(c, true)
	if !ok {
		return
	}
	rows, err := model.ListEnterpriseWalletTransactions(c.Param("enterprise_id"), 50)
	if err != nil {
		enterpriseReply(c, http.StatusInternalServerError, requestID, "INTERNAL_ERROR", "wallet ledger is unavailable", nil)
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, map[string]any{"transaction_id": row.ID, "event_type": row.EventType, "currency": model.EnterpriseCurrency,
			"cny_amount_delta": strconv.FormatInt(row.CreditUnitsDelta, 10), "available_cny_amount_after": strconv.FormatInt(row.AvailableAfter, 10),
			"pending_order_cny_amount_after": strconv.FormatInt(row.PendingOrdersAfter, 10), "source_type": row.SourceType, "source_id": row.SourceID,
			"wallet_revision": row.WalletRevision, "created_at": time.Unix(row.CreatedAt, 0).UTC().Format(time.RFC3339Nano)})
	}
	enterpriseReply(c, http.StatusOK, requestID, "OK", "", map[string]any{"items": items, "next_cursor": nil})
}

func EnterpriseListRechargePackages(c *gin.Context) {
	_, requestID, ok := readEnterpriseSignedBody(c, true)
	if !ok {
		return
	}
	enterpriseReply(c, http.StatusOK, requestID, "OK", "", map[string]any{"items": model.EnterpriseRechargePackages(time.Now().UTC())})
}

func EnterprisePreviewRecharge(c *gin.Context) {
	body, requestID, ok := readEnterpriseSignedBody(c, true)
	if !ok {
		return
	}
	var request struct {
		PackageCode     string `json:"package_code"`
		PaymentProvider string `json:"payment_provider"`
	}
	if err := common.DecodeJsonStrict(body, &request); err != nil || request.PaymentProvider == "" {
		enterpriseReply(c, http.StatusBadRequest, requestID, "INVALID_ARGUMENT", "recharge preview request is invalid", nil)
		return
	}
	item, err := model.CreateEnterpriseRechargeQuote(request.PackageCode, request.PaymentProvider, time.Now().UTC())
	if err == nil {
		enterpriseReply(c, http.StatusOK, requestID, "OK", "", item)
		return
	}
	enterpriseReply(c, http.StatusUnprocessableEntity, requestID, "PACKAGE_NOT_FOUND", "enterprise recharge package was not found", nil)
}

type enterpriseProviderSnapshotRequest struct {
	ServiceProviderID    string `json:"service_provider_id"`
	BindingVersion       int64  `json:"binding_version"`
	QualificationVersion int64  `json:"qualification_version"`
	CommissionPolicy     string `json:"commission_policy"`
	CommissionRateBPS    int64  `json:"commission_rate_bps"`
}
type enterpriseCreateRechargeRequest struct {
	EnterpriseID            string                             `json:"enterprise_id"`
	PackageCode             string                             `json:"package_code"`
	PaymentProvider         string                             `json:"payment_provider"`
	PricingDigest           string                             `json:"pricing_digest"`
	SuccessReturnID         string                             `json:"success_return_id"`
	CommissionScope         string                             `json:"commission_scope"`
	AcceptedBy              string                             `json:"accepted_by"`
	ServiceProviderSnapshot *enterpriseProviderSnapshotRequest `json:"service_provider_snapshot,omitempty"`
}

func EnterpriseCreateRechargeOrder(c *gin.Context) {
	body, requestID, ok := readEnterpriseSignedBody(c, true)
	if !ok {
		return
	}
	idempotencyKey, valid := requireEnterpriseIdempotencyKey(c)
	if !valid {
		enterpriseReply(c, http.StatusBadRequest, requestID, "IDEMPOTENCY_KEY_REQUIRED", "a valid Idempotency-Key is required", nil)
		return
	}
	var request enterpriseCreateRechargeRequest
	if err := common.DecodeJsonStrict(body, &request); err != nil {
		enterpriseReply(c, http.StatusBadRequest, requestID, "INVALID_ARGUMENT", "recharge order request is invalid", nil)
		return
	}
	scope := c.GetHeader("X-App-Id") + ":" + request.EnterpriseID + ":" + idempotencyKey
	digest := enterpriseRequestDigest(body)
	if replay, replayErr := model.FindEnterpriseRechargeOrderReplay(scope, digest); replayErr == nil {
		enterpriseReply(c, http.StatusCreated, requestID, "OK", "", enterpriseRechargeOrderView(replay))
		return
	} else if errors.Is(replayErr, model.ErrEnterpriseConflict) {
		enterpriseReply(c, http.StatusConflict, requestID, "IDEMPOTENCY_CONFLICT", replayErr.Error(), nil)
		return
	} else if !errors.Is(replayErr, gorm.ErrRecordNotFound) {
		enterpriseReply(c, http.StatusInternalServerError, requestID, "INTERNAL_ERROR", "order replay state is unavailable", nil)
		return
	}
	pack, found := model.GetEnterpriseRechargeQuote(request.PackageCode, request.PaymentProvider, request.PricingDigest, time.Now().UTC())
	if !found {
		enterpriseReply(c, http.StatusUnprocessableEntity, requestID, "PRICING_SNAPSHOT_INVALID", "pricing snapshot is invalid or expired", nil)
		return
	}
	cnyAmount, amountErr := strconv.ParseInt(pack.CNYAmount, 10, 64)
	rateNumerator, numeratorErr := strconv.ParseInt(pack.RawQuotaRateNumeratorSnapshot, 10, 64)
	rateDenominator, denominatorErr := strconv.ParseInt(pack.RawQuotaRateDenominatorSnapshot, 10, 64)
	if amountErr != nil || numeratorErr != nil || denominatorErr != nil || cnyAmount <= 0 || rateNumerator <= 0 || rateDenominator <= 0 ||
		pack.Currency != model.EnterpriseCurrency || pack.ConversionRoundingMode != model.EnterpriseConversionRoundingMode {
		enterpriseReply(c, http.StatusUnprocessableEntity, requestID, "PRICING_SNAPSHOT_INVALID", "pricing conversion snapshot is invalid", nil)
		return
	}
	if request.EnterpriseID == "" || request.PaymentProvider == "" || request.SuccessReturnID == "" || request.AcceptedBy == "" || (request.CommissionScope != "NONE" && request.CommissionScope != "B_DIRECT") {
		enterpriseReply(c, http.StatusBadRequest, requestID, "INVALID_ARGUMENT", "recharge order invariant mismatch", nil)
		return
	}
	order := &model.EnterpriseRechargeOrder{EnterpriseID: request.EnterpriseID, PackageCode: request.PackageCode, PaymentProvider: request.PaymentProvider,
		EnterprisePointsPurchase: pack.EnterprisePointsPurchase,
		PricingVersion:           pack.PricingVersion, PricingDigest: pack.PricingDigest, CreditUnits: cnyAmount, BaseAmount: pack.BaseAmount,
		HandlingFeeBasisPoints: pack.HandlingFeeBasisPoints, HandlingFeeAmount: pack.HandlingFeeAmount, ChargedAmount: pack.ChargedAmount, Currency: pack.Currency,
		QuotaConversionPolicyVersion: pack.QuotaConversionPolicyVersion, QuotaPerCreditUnitSnapshot: 0,
		RawQuotaRateNumeratorSnapshot: rateNumerator, RawQuotaRateDenominatorSnapshot: rateDenominator,
		ConversionRoundingMode: pack.ConversionRoundingMode,
		SuccessReturnID:        request.SuccessReturnID, CommissionScope: request.CommissionScope, RefundPolicy: pack.RefundPolicy, InvoicePolicy: pack.InvoicePolicy,
		TermsVersion: pack.TermsVersion, AcceptedAt: time.Now().UTC().Unix(), AcceptedBy: request.AcceptedBy,
		IdempotencyScope: scope, RequestDigest: digest,
		PaymentTradeNo: "ENT" + common.GetRandomString(28)}
	if request.CommissionScope == "B_DIRECT" {
		if request.ServiceProviderSnapshot == nil || request.ServiceProviderSnapshot.BindingVersion <= 0 || request.ServiceProviderSnapshot.QualificationVersion <= 0 ||
			request.ServiceProviderSnapshot.CommissionPolicy != "enterprise-direct-v1" || request.ServiceProviderSnapshot.CommissionRateBPS != model.EnterpriseCommissionRateBPS {
			enterpriseReply(c, http.StatusUnprocessableEntity, requestID, "SERVICE_PROVIDER_SNAPSHOT_INVALID", "service provider snapshot is invalid", nil)
			return
		}
		verified, err := service.VerifyEnterpriseServiceProvider(c.Request.Context(), request.ServiceProviderSnapshot.ServiceProviderID, request.ServiceProviderSnapshot.QualificationVersion)
		if err != nil || verified == nil {
			enterpriseReply(c, http.StatusServiceUnavailable, requestID, "SERVICE_PROVIDER_VERIFY_UNAVAILABLE", "service provider could not be verified", nil)
			return
		}
		order.ServiceProviderID, order.BindingVersion, order.QualificationVersion = verified.ServiceProviderID, request.ServiceProviderSnapshot.BindingVersion, verified.QualificationVersion
		order.CommissionPolicy, order.CommissionRateBPS = "enterprise-direct-v1", model.EnterpriseCommissionRateBPS
	} else if request.ServiceProviderSnapshot != nil {
		enterpriseReply(c, http.StatusBadRequest, requestID, "COMMISSION_VARIANT_INVALID", "NONE commission must omit service provider fields", nil)
		return
	}
	callbackAddress := strings.TrimRight(service.GetCallbackAddress(), "/")
	_, paymentURL, _, err := buildEnterpriseEpayPurchase(request.PaymentProvider, order.PaymentTradeNo, order.ChargedAmount,
		callbackAddress, c.ClientIP(), order.PackageCode)
	if err != nil {
		enterpriseReply(c, http.StatusServiceUnavailable, requestID, "PAYMENT_PROVIDER_UNAVAILABLE", "payment provider is unavailable", nil)
		return
	}
	order.PaymentRedirectURL = paymentURL
	created, err := model.CreateEnterpriseRechargeOrder(order)
	if err != nil {
		status, code := http.StatusConflict, "ORDER_CONFLICT"
		if errors.Is(err, model.ErrEnterpriseNotFound) || errors.Is(err, gorm.ErrRecordNotFound) {
			status, code = http.StatusNotFound, "ENTERPRISE_NOT_FOUND"
		}
		enterpriseReply(c, status, requestID, code, err.Error(), nil)
		return
	}
	enterpriseReply(c, http.StatusCreated, requestID, "OK", "", enterpriseRechargeOrderView(created))
}

// buildEnterpriseEpayPurchase intentionally shares the configured Epay/Xigua
// protocol with ordinary top-ups. The configured hostname is an endpoint only:
// it must never select a different request or callback protocol because the
// provider rotates primary and backup hostnames.
func buildEnterpriseEpayPurchase(paymentType, tradeNo, chargedAmount, callbackAddress, clientIP, packageCode string) (string, string, map[string]string, error) {
	callbackAddress = strings.TrimRight(strings.TrimSpace(callbackAddress), "/")
	// "epay" identifies the gateway; omit paytype to let its cashier choose
	// the actual payment channel. Existing order snapshots retain the provider.
	if paymentType == "epay" {
		paymentType = ""
	}
	return buildConfiguredEpayPurchase(
		paymentType,
		tradeNo,
		chargedAmount,
		callbackAddress+"/user/1Mj3OC16/epay",
		callbackAddress+"/user/1Mj3OC16/epay-return",
		clientIP,
		packageCode,
	)
}

func enterpriseRechargeOrderView(order *model.EnterpriseRechargeOrder) map[string]any {
	copyOrder := *order
	order = &copyOrder
	order.BaseAmount = model.EnterpriseMoneyString(order.BaseAmount)
	order.HandlingFeeAmount = model.EnterpriseMoneyString(order.HandlingFeeAmount)
	order.ChargedAmount = model.EnterpriseMoneyString(order.ChargedAmount)
	view := map[string]any{"order_id": order.ID, "enterprise_id": order.EnterpriseID, "package_code": order.PackageCode, "payment_provider": order.PaymentProvider,
		"pricing_version": order.PricingVersion, "pricing_digest": order.PricingDigest, "order_version": order.OrderVersion, "status": order.Status,
		"payment_status": order.PaymentStatus, "wallet_credit_status": order.WalletCreditStatus, "commission_status": order.CommissionStatus,
		"cny_amount": strconv.FormatInt(order.CreditUnits, 10), "base_amount": order.BaseAmount, "handling_fee_basis_points": order.HandlingFeeBasisPoints,
		"handling_fee_amount": order.HandlingFeeAmount, "charged_amount": order.ChargedAmount, "currency": order.Currency,
		"quota_conversion_policy_version":     order.QuotaConversionPolicyVersion,
		"raw_quota_rate_numerator_snapshot":   strconv.FormatInt(order.RawQuotaRateNumeratorSnapshot, 10),
		"raw_quota_rate_denominator_snapshot": strconv.FormatInt(order.RawQuotaRateDenominatorSnapshot, 10),
		"conversion_rounding_mode":            order.ConversionRoundingMode,
		"capacity_reservation_id":             order.CapacityReservationID, "payment_redirect_url": order.PaymentRedirectURL, "success_return_id": order.SuccessReturnID,
		"business_context": "ENTERPRISE_RECHARGE", "commission_scope": order.CommissionScope, "refund_policy": order.RefundPolicy,
		"invoice_policy": order.InvoicePolicy, "terms_version": order.TermsVersion, "accepted_at": time.Unix(order.AcceptedAt, 0).UTC().Format(time.RFC3339Nano),
		"accepted_by": order.AcceptedBy, "created_at": time.Unix(order.CreatedAt, 0).UTC().Format(time.RFC3339Nano), "updated_at": time.Unix(order.UpdatedAt, 0).UTC().Format(time.RFC3339Nano), "paid_at": nil}
	if order.PointsVersion != "" {
		view["points_version"] = order.PointsVersion
		view["purchased_points"] = strconv.FormatInt(order.PurchasedPoints, 10)
		view["bonus_points"] = strconv.FormatInt(order.BonusPoints, 10)
		view["total_points"] = strconv.FormatInt(order.TotalPoints, 10)
		view["points_expires_at"] = nil
	}
	if order.PaidAt > 0 {
		view["paid_at"] = time.Unix(order.PaidAt, 0).UTC().Format(time.RFC3339Nano)
	}
	if order.CommissionScope == "B_DIRECT" {
		view["commission_policy"], view["service_provider_id"] = order.CommissionPolicy, order.ServiceProviderID
		view["binding_version"] = order.BindingVersion
		view["qualification_version"] = order.QualificationVersion
		view["commission_rate_bps"] = order.CommissionRateBPS
	}
	return view
}

func EnterpriseGetRechargeOrder(c *gin.Context) {
	_, requestID, ok := readEnterpriseSignedBody(c, true)
	if !ok {
		return
	}
	order, err := model.GetEnterpriseRechargeOrder(c.Param("order_id"))
	if err != nil {
		enterpriseReply(c, http.StatusNotFound, requestID, "ORDER_NOT_FOUND", "recharge order was not found", nil)
		return
	}
	enterpriseReply(c, http.StatusOK, requestID, "OK", "", enterpriseRechargeOrderView(order))
}
func EnterpriseListRechargeOrders(c *gin.Context) {
	_, requestID, ok := readEnterpriseSignedBody(c, true)
	if !ok {
		return
	}
	rows, err := model.ListEnterpriseRechargeOrders(c.Query("enterprise_id"), c.Query("status"), 50)
	if err != nil {
		enterpriseReply(c, http.StatusInternalServerError, requestID, "INTERNAL_ERROR", "orders are unavailable", nil)
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for index := range rows {
		items = append(items, enterpriseRechargeOrderView(&rows[index]))
	}
	enterpriseReply(c, http.StatusOK, requestID, "OK", "", map[string]any{"items": items, "next_cursor": nil})
}

type enterpriseQuotaTransferRequest struct {
	TransferID         string `json:"transfer_id"`
	QuotaSchemaVersion int    `json:"quota_schema_version"`
	EnterpriseID       string `json:"enterprise_id"`
	AnswerAccountID    string `json:"answer_account_id"`
	CNYAmount          string `json:"cny_amount"`
	SourceRequestID    string `json:"source_request_id"`
	SourceType         string `json:"source_type"`
	PolicyRevision     int64  `json:"policy_revision"`
	OccurredBy         string `json:"occurred_by_account_id"`
}

func EnterpriseCreateQuotaTransfer(c *gin.Context) {
	body, requestID, ok := readEnterpriseSignedBody(c, true)
	if !ok {
		return
	}
	key, valid := requireEnterpriseIdempotencyKey(c)
	if !valid {
		enterpriseReply(c, 400, requestID, "IDEMPOTENCY_KEY_REQUIRED", "a valid Idempotency-Key is required", nil)
		return
	}
	var request enterpriseQuotaTransferRequest
	if err := common.DecodeJsonStrict(body, &request); err != nil || request.TransferID == "" || request.QuotaSchemaVersion != model.EnterpriseQuotaSchemaVersion || request.EnterpriseID == "" || request.AnswerAccountID == "" || request.SourceRequestID == "" || request.SourceType != "EMPLOYEE_REQUEST" || request.OccurredBy == "" || request.PolicyRevision <= 0 {
		enterpriseReply(c, 400, requestID, "INVALID_ARGUMENT", "quota transfer request is invalid", nil)
		return
	}
	units, err := parsePositiveInt64String(request.CNYAmount)
	if err != nil {
		enterpriseReply(c, 422, requestID, "AMOUNT_INVALID", "cny_amount must be a positive int64 decimal string", nil)
		return
	}
	command := model.EnterpriseQuotaTransferCommand{TransferID: request.TransferID, EnterpriseID: request.EnterpriseID, AnswerAccountID: request.AnswerAccountID, QuotaSchemaVersion: request.QuotaSchemaVersion, CreditUnits: units, SourceRequestID: request.SourceRequestID, SourceType: request.SourceType, PolicyRevision: request.PolicyRevision, OccurredBy: request.OccurredBy, IdempotencyScope: c.GetHeader("X-App-Id") + ":" + request.EnterpriseID + ":" + key, RequestDigest: enterpriseRequestDigest(body)}
	result, err := model.CreateEnterpriseQuotaTransfer(command)
	if err != nil {
		code := "INTERNAL_MANUAL_REVIEW"
		if errors.Is(err, model.ErrEnterpriseInsufficient) {
			code = "ENTERPRISE_CREDIT_UNITS_INSUFFICIENT"
		} else if errors.Is(err, model.ErrEnterpriseEmployeeAbsent) {
			code = "TARGET_IDENTITY_NOT_FOUND"
		} else if strings.Contains(err.Error(), "capacity") {
			code = "TARGET_QUOTA_LIMIT_EXCEEDED"
		} else if strings.Contains(err.Error(), "overflow") {
			code = "QUOTA_INT64_OVERFLOW"
		} else if errors.Is(err, model.ErrEnterpriseConflict) {
			enterpriseReply(c, 409, requestID, "IDEMPOTENCY_CONFLICT", err.Error(), nil)
			return
		}
		if code == "INTERNAL_MANUAL_REVIEW" {
			enterpriseReply(c, 503, requestID, code, "quota transfer outcome requires investigation", nil)
			return
		}
		rejected, rejectionErr := model.RejectEnterpriseQuotaTransfer(command, code)
		if rejectionErr != nil {
			enterpriseReply(c, 503, requestID, "INTERNAL_MANUAL_REVIEW", "quota transfer rejection could not be persisted", nil)
			return
		}
		if rejected.Status == "SUCCEEDED" {
			enterpriseReply(c, http.StatusOK, requestID, "OK", "", enterpriseQuotaTransferView(rejected))
			return
		}
		enterpriseReply(c, 422, requestID, rejected.ReasonCode, err.Error(), enterpriseQuotaTransferView(rejected))
		return
	}
	if result.Status != "SUCCEEDED" {
		enterpriseReply(c, 422, requestID, result.ReasonCode, "quota transfer was previously rejected", enterpriseQuotaTransferView(result))
		return
	}
	enterpriseReply(c, http.StatusOK, requestID, "OK", "", enterpriseQuotaTransferView(result))
}

func enterpriseQuotaTransferView(value *model.EnterpriseQuotaTransfer) map[string]any {
	retryable, commission := false, false
	if value.Status != "SUCCEEDED" {
		return map[string]any{"transfer_id": value.ID, "source_request_id": value.SourceRequestID, "quota_schema_version": model.EnterpriseQuotaSchemaVersion, "status": value.Status, "retryable": value.Retryable, "reason_code": value.ReasonCode, "commission_eligible": commission, "decided_at": time.Unix(value.CommittedAt, 0).UTC().Format(time.RFC3339Nano)}
	}
	return map[string]any{"transfer_id": value.ID, "source_request_id": value.SourceRequestID, "quota_schema_version": model.EnterpriseQuotaSchemaVersion,
		"status": value.Status, "retryable": retryable, "currency": model.EnterpriseCurrency,
		"debited_cny_amount": strconv.FormatInt(value.CreditUnits, 10), "converted_raw_quota": strconv.FormatInt(value.ConvertedQuota, 10),
		"raw_quota_rate_numerator_snapshot":   strconv.FormatInt(value.RawQuotaRateNumeratorSnapshot, 10),
		"raw_quota_rate_denominator_snapshot": strconv.FormatInt(value.RawQuotaRateDenominatorSnapshot, 10),
		"conversion_rounding_mode":            value.ConversionRoundingMode, "quota_conversion_policy_version": model.EnterpriseConversionPolicyVersion,
		"conversion_receipt_id": value.ConversionReceiptID, "conversion_lot_count": strconv.FormatInt(value.ConversionLotCount, 10),
		"conversion_digest": value.ConversionDigest, "conversion_digest_version": value.ConversionDigestVersion,
		"enterprise_transaction_id": value.EnterpriseTransactionID, "employee_quota_transaction_id": value.EmployeeQuotaTransactionID,
		"enterprise_cny_amount_after": strconv.FormatInt(value.EnterpriseCreditUnitsAfter, 10), "employee_paid_quota_after": strconv.FormatInt(value.EmployeePaidQuotaAfter, 10),
		"employee_total_quota_after": strconv.FormatInt(value.EmployeeTotalQuotaAfter, 10), "wallet_revision": value.WalletRevision,
		"commission_eligible": commission, "committed_at": time.Unix(value.CommittedAt, 0).UTC().Format(time.RFC3339Nano)}
}
func EnterpriseGetQuotaTransfer(c *gin.Context) {
	_, requestID, ok := readEnterpriseSignedBody(c, true)
	if !ok {
		return
	}
	value, err := model.GetEnterpriseQuotaTransfer(c.Param("transfer_id"))
	if err != nil {
		enterpriseReply(c, 404, requestID, "TRANSFER_NOT_FOUND", "quota transfer was not found", nil)
		return
	}
	enterpriseReply(c, 200, requestID, "OK", "", enterpriseQuotaTransferView(value))
}

type enterpriseQuotaConversionAllocationDTO struct {
	Sequence                        int    `json:"sequence"`
	CreditLotID                     string `json:"credit_lot_id"`
	Currency                        string `json:"currency"`
	TakenCNYAmount                  string `json:"taken_cny_amount"`
	RawQuotaRateNumeratorSnapshot   string `json:"raw_quota_rate_numerator_snapshot"`
	RawQuotaRateDenominatorSnapshot string `json:"raw_quota_rate_denominator_snapshot"`
	ConversionRoundingMode          string `json:"conversion_rounding_mode"`
	QuotaConversionPolicyVersion    int64  `json:"quota_conversion_policy_version"`
	ConsumedCNYBefore               string `json:"consumed_cny_before"`
	ConsumedCNYAfter                string `json:"consumed_cny_after"`
	RawConvertedBefore              string `json:"raw_converted_before"`
	RawConvertedAfter               string `json:"raw_converted_after"`
	RawQuotaContribution            string `json:"raw_quota_contribution"`
}

type enterpriseQuotaConversionDetailsDTO struct {
	TransferID                      string                                   `json:"transfer_id"`
	SourceRequestID                 string                                   `json:"source_request_id"`
	EnterpriseID                    string                                   `json:"enterprise_id"`
	AnswerAccountID                 string                                   `json:"answer_account_id"`
	QuotaSchemaVersion              int                                      `json:"quota_schema_version"`
	Status                          string                                   `json:"status"`
	Currency                        string                                   `json:"currency"`
	DebitedCNYAmount                string                                   `json:"debited_cny_amount"`
	ConversionReceiptID             string                                   `json:"conversion_receipt_id"`
	ConversionLotCount              string                                   `json:"conversion_lot_count"`
	ConvertedQuota                  string                                   `json:"converted_raw_quota"`
	RawQuotaRateNumeratorSnapshot   string                                   `json:"raw_quota_rate_numerator_snapshot"`
	RawQuotaRateDenominatorSnapshot string                                   `json:"raw_quota_rate_denominator_snapshot"`
	ConversionRoundingMode          string                                   `json:"conversion_rounding_mode"`
	QuotaConversionPolicyVersion    int64                                    `json:"quota_conversion_policy_version"`
	ConversionDigest                string                                   `json:"conversion_digest"`
	ConversionDigestVersion         string                                   `json:"conversion_digest_version"`
	Allocations                     []enterpriseQuotaConversionAllocationDTO `json:"allocations"`
}

func enterpriseQuotaConversionDetailsView(value *model.EnterpriseQuotaConversionDetails) enterpriseQuotaConversionDetailsDTO {
	allocations := make([]enterpriseQuotaConversionAllocationDTO, 0, len(value.Allocations))
	for _, item := range value.Allocations {
		allocations = append(allocations, enterpriseQuotaConversionAllocationDTO{
			Sequence: item.Sequence, CreditLotID: item.CreditLotID,
			Currency: item.Currency, TakenCNYAmount: strconv.FormatInt(item.TakenCreditUnits, 10),
			RawQuotaRateNumeratorSnapshot:   strconv.FormatInt(item.RawQuotaRateNumeratorSnapshot, 10),
			RawQuotaRateDenominatorSnapshot: strconv.FormatInt(item.RawQuotaRateDenominatorSnapshot, 10),
			ConversionRoundingMode:          item.ConversionRoundingMode,
			QuotaConversionPolicyVersion:    item.QuotaConversionPolicyVersion,
			ConsumedCNYBefore:               strconv.FormatInt(item.ConsumedCNYBefore, 10), ConsumedCNYAfter: strconv.FormatInt(item.ConsumedCNYAfter, 10),
			RawConvertedBefore: strconv.FormatInt(item.RawConvertedBefore, 10), RawConvertedAfter: strconv.FormatInt(item.RawConvertedAfter, 10),
			RawQuotaContribution: strconv.FormatInt(item.QuotaContribution, 10),
		})
	}
	return enterpriseQuotaConversionDetailsDTO{
		TransferID: value.Transfer.ID, SourceRequestID: value.Transfer.SourceRequestID,
		EnterpriseID: value.Transfer.EnterpriseID, AnswerAccountID: value.Transfer.AnswerAccountID,
		QuotaSchemaVersion: value.Transfer.QuotaSchemaVersion, Status: value.Transfer.Status,
		Currency: value.Transfer.Currency, DebitedCNYAmount: strconv.FormatInt(value.Transfer.CreditUnits, 10),
		ConversionReceiptID:             value.Transfer.ConversionReceiptID,
		ConversionLotCount:              strconv.FormatInt(value.Transfer.ConversionLotCount, 10),
		ConvertedQuota:                  strconv.FormatInt(value.Transfer.ConvertedQuota, 10),
		RawQuotaRateNumeratorSnapshot:   strconv.FormatInt(value.Transfer.RawQuotaRateNumeratorSnapshot, 10),
		RawQuotaRateDenominatorSnapshot: strconv.FormatInt(value.Transfer.RawQuotaRateDenominatorSnapshot, 10),
		ConversionRoundingMode:          value.Transfer.ConversionRoundingMode,
		QuotaConversionPolicyVersion:    model.EnterpriseConversionPolicyVersion,
		ConversionDigest:                value.Transfer.ConversionDigest, ConversionDigestVersion: value.Transfer.ConversionDigestVersion,
		Allocations: allocations,
	}
}

func EnterpriseGetQuotaTransferConversionDetails(c *gin.Context) {
	_, requestID, ok := readEnterpriseSignedBody(c, true)
	if !ok {
		return
	}
	value, err := model.GetEnterpriseQuotaConversionDetails(c.Param("transfer_id"))
	if err != nil {
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			enterpriseReply(c, http.StatusNotFound, requestID, "TRANSFER_NOT_FOUND", "quota transfer was not found", nil)
		case errors.Is(err, model.ErrEnterpriseConversionNone):
			enterpriseReply(c, http.StatusConflict, requestID, "CONVERSION_DETAILS_UNAVAILABLE", "conversion details are unavailable for this transfer", nil)
		case errors.Is(err, model.ErrEnterpriseInvariant):
			enterpriseReply(c, http.StatusServiceUnavailable, requestID, "INTERNAL_MANUAL_REVIEW", "conversion receipt requires investigation", nil)
		default:
			enterpriseReply(c, http.StatusInternalServerError, requestID, "INTERNAL_ERROR", "conversion details are unavailable", nil)
		}
		return
	}
	enterpriseReply(c, http.StatusOK, requestID, "OK", "", enterpriseQuotaConversionDetailsView(value))
}

type enterpriseWalletAdjustmentRequest struct {
	AdjustmentID                    string `json:"adjustment_id"`
	DecisionID                      string `json:"decision_id"`
	DecisionVersion                 int64  `json:"decision_version"`
	OperationDigest                 string `json:"operation_digest"`
	MakerAccountReference           string `json:"maker_account_reference"`
	CheckerAccountReference         string `json:"checker_account_reference"`
	EnterpriseID                    string `json:"enterprise_id"`
	CNYAmountDelta                  string `json:"cny_amount_delta"`
	AdjustmentType                  string `json:"adjustment_type"`
	ReasonCode                      string `json:"reason_code"`
	CaseID                          string `json:"case_id"`
	SourceReference                 string `json:"source_reference"`
	EvidenceID                      string `json:"evidence_id"`
	ExpectedWalletRevision          int64  `json:"expected_wallet_revision"`
	Currency                        string `json:"currency,omitempty"`
	RawQuotaRateNumeratorSnapshot   string `json:"raw_quota_rate_numerator_snapshot,omitempty"`
	RawQuotaRateDenominatorSnapshot string `json:"raw_quota_rate_denominator_snapshot,omitempty"`
	ConversionRoundingMode          string `json:"conversion_rounding_mode,omitempty"`
	QuotaConversionPolicyVersion    int64  `json:"quota_conversion_policy_version,omitempty"`
}

var queryEnterpriseFinancialAdjustmentDecision = service.QueryEnterpriseFinancialAdjustmentDecision

func EnterpriseApplyWalletAdjustment(c *gin.Context) {
	body, requestID, appID, ok := readEnterpriseAdjustmentSignedBody(c, true)
	if !ok {
		return
	}
	if c.Request.URL.RawQuery != "" {
		enterpriseReply(c, http.StatusBadRequest, requestID, "INVALID_ARGUMENT", "wallet adjustment does not accept URL query parameters", nil)
		return
	}
	mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		enterpriseReply(c, http.StatusUnsupportedMediaType, requestID, "UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json", nil)
		return
	}
	key, valid := requireEnterpriseIdempotencyKey(c)
	if !valid {
		enterpriseReply(c, 400, requestID, "IDEMPOTENCY_KEY_REQUIRED", "a valid Idempotency-Key is required", nil)
		return
	}
	scope, err := service.EnterpriseAdjustmentIdempotencyScope(c.Request, appID, key)
	if err != nil {
		enterpriseReply(c, 400, requestID, "INVALID_ARGUMENT", "wallet adjustment request target is invalid", nil)
		return
	}
	requestDigest := enterpriseQuotaRequestDigest(body)
	var httpClaim model.EnterpriseWalletAdjustmentHTTPClaim
	claimErr := model.DB.Select("request_digest").Where("idempotency_scope = ?", scope).First(&httpClaim).Error
	if claimErr == nil && httpClaim.RequestDigest != requestDigest {
		enterpriseReply(c, http.StatusConflict, requestID, "IDEMPOTENCY_CONFLICT", "wallet adjustment conflicts with an existing receipt", nil)
		return
	}
	if claimErr != nil && !errors.Is(claimErr, gorm.ErrRecordNotFound) {
		enterpriseReply(c, http.StatusInternalServerError, requestID, "INTERNAL_ERROR", "wallet adjustment receipt is unavailable", nil)
		return
	}
	var request enterpriseWalletAdjustmentRequest
	if err := common.DecodeJsonStrict(body, &request); err != nil ||
		!validEnterpriseAdjustmentReference(request.AdjustmentID, 64) || !validEnterpriseAdjustmentReference(request.DecisionID, 64) ||
		request.DecisionVersion <= 0 || !validEnterpriseAdjustmentDigest(request.OperationDigest) ||
		!validEnterpriseAdjustmentAccountReference(request.MakerAccountReference) ||
		!validEnterpriseAdjustmentAccountReference(request.CheckerAccountReference) ||
		!validEnterpriseAdjustmentReference(request.EnterpriseID, 64) || !validEnterpriseAdjustmentReference(request.ReasonCode, 64) ||
		!validEnterpriseAdjustmentReference(request.CaseID, 64) || !validEnterpriseAdjustmentReference(request.SourceReference, 256) ||
		!validEnterpriseAdjustmentReference(request.EvidenceID, 128) || request.ExpectedWalletRevision <= 0 {
		enterpriseReply(c, 400, requestID, "INVALID_ARGUMENT", "wallet adjustment request is invalid", nil)
		return
	}
	delta, err := parseSignedInt64String(request.CNYAmountDelta)
	if err != nil {
		enterpriseReply(c, 400, requestID, "INVALID_ARGUMENT", "cny_amount_delta must be a canonical signed int64 string", nil)
		return
	}
	rateNumerator, rateDenominator := int64(0), int64(0)
	if request.RawQuotaRateNumeratorSnapshot != "" {
		rateNumerator, err = parsePositiveInt64String(request.RawQuotaRateNumeratorSnapshot)
		if err != nil {
			enterpriseReply(c, 422, requestID, "AMOUNT_INVALID", "quota conversion rate is invalid", nil)
			return
		}
		rateDenominator, err = parsePositiveInt64String(request.RawQuotaRateDenominatorSnapshot)
		if err != nil {
			enterpriseReply(c, 422, requestID, "AMOUNT_INVALID", "quota conversion rate denominator is invalid", nil)
			return
		}
	}
	if replayed, found, replayErr := model.ReplayEnterpriseWalletAdjustment(request.AdjustmentID, request.DecisionID, scope, requestDigest); replayErr != nil {
		if errors.Is(replayErr, model.ErrEnterpriseConflict) {
			enterpriseReply(c, http.StatusConflict, requestID, "IDEMPOTENCY_CONFLICT", "wallet adjustment conflicts with an existing receipt", nil)
			return
		}
		enterpriseReply(c, http.StatusInternalServerError, requestID, "INTERNAL_ERROR", "wallet adjustment receipt is unavailable", nil)
		return
	} else if found {
		writeEnterpriseWalletAdjustmentResult(c, requestID, replayed)
		return
	}
	decision, err := queryEnterpriseFinancialAdjustmentDecision(c.Request.Context(), request.DecisionID)
	if err != nil {
		enterpriseReply(c, http.StatusServiceUnavailable, requestID, "DECISION_VERIFICATION_UNAVAILABLE", "financial decision verification is unavailable", nil)
		return
	}
	decisionDelta, err := parseSignedInt64String(decision.CNYAmountDelta)
	if err != nil {
		enterpriseReply(c, http.StatusServiceUnavailable, requestID, "DECISION_VERIFICATION_UNAVAILABLE", "financial decision verification is unavailable", nil)
		return
	}
	decisionRateNumerator, decisionRateDenominator := int64(0), int64(0)
	if decision.RawQuotaRateNumeratorSnapshot != "" {
		decisionRateNumerator, err = parsePositiveInt64String(decision.RawQuotaRateNumeratorSnapshot)
		if err != nil {
			enterpriseReply(c, http.StatusServiceUnavailable, requestID, "DECISION_VERIFICATION_UNAVAILABLE", "financial decision verification is unavailable", nil)
			return
		}
		decisionRateDenominator, err = parsePositiveInt64String(decision.RawQuotaRateDenominatorSnapshot)
		if err != nil {
			enterpriseReply(c, http.StatusServiceUnavailable, requestID, "DECISION_VERIFICATION_UNAVAILABLE", "financial decision verification is unavailable", nil)
			return
		}
	}
	value, err := model.ApplyEnterpriseWalletAdjustment(model.EnterpriseWalletAdjustmentCommand{
		ID: request.AdjustmentID, EnterpriseID: request.EnterpriseID, DecisionID: request.DecisionID,
		DecisionVersion: request.DecisionVersion, OperationDigest: request.OperationDigest,
		MakerAccountReference: request.MakerAccountReference, CheckerAccountReference: request.CheckerAccountReference,
		CreditUnitsDelta: delta, AdjustmentType: request.AdjustmentType, RequestReasonCode: request.ReasonCode,
		CaseID: request.CaseID, SourceReference: request.SourceReference, EvidenceID: request.EvidenceID,
		ExpectedWalletRevision: request.ExpectedWalletRevision, Currency: request.Currency,
		RawQuotaRateNumerator: rateNumerator, RawQuotaRateDenominator: rateDenominator,
		ConversionRoundingMode:  request.ConversionRoundingMode,
		ConversionPolicyVersion: request.QuotaConversionPolicyVersion, IdempotencyScope: scope,
		RequestDigest: requestDigest, CallerAppID: appID, RequestID: requestID,
		Decision: model.EnterpriseFinancialAdjustmentDecisionFact{
			DecisionID: decision.DecisionID, AdjustmentID: decision.AdjustmentID, State: decision.State,
			DecisionVersion: decision.DecisionVersion, StateVersion: decision.StateVersion,
			OperationType: decision.OperationType, OperationDigest: decision.OperationDigest,
			EnterpriseID: decision.EnterpriseID, EnterpriseStatus: decision.EnterpriseStatus,
			CreditUnitsDelta: decisionDelta, AdjustmentType: decision.AdjustmentType, ReasonCode: decision.ReasonCode,
			CaseID: decision.CaseID, SourceReference: decision.SourceReference, EvidenceID: decision.EvidenceID,
			ExpectedWalletRevision: decision.ExpectedWalletRevision, Currency: decision.Currency,
			RawQuotaRateNumeratorSnapshot:   decisionRateNumerator,
			RawQuotaRateDenominatorSnapshot: decisionRateDenominator,
			ConversionRoundingMode:          decision.ConversionRoundingMode,
			QuotaConversionPolicyVersion:    decision.QuotaConversionPolicyVersion,
			MakerAccountReference:           decision.MakerAccountReference, CheckerAccountReference: decision.CheckerAccountReference,
			ExecutionStatus: decision.ExecutionStatus,
		},
	})
	if err != nil {
		if errors.Is(err, model.ErrEnterpriseConflict) {
			enterpriseReply(c, http.StatusConflict, requestID, "IDEMPOTENCY_CONFLICT", "wallet adjustment conflicts with an existing receipt", nil)
			return
		}
		enterpriseReply(c, http.StatusInternalServerError, requestID, "INTERNAL_ERROR", "wallet adjustment result is unknown", nil)
		return
	}
	writeEnterpriseWalletAdjustmentResult(c, requestID, value)
}

func writeEnterpriseWalletAdjustmentResult(c *gin.Context, requestID string, value *model.EnterpriseWalletAdjustment) {
	if value.Status == "SUCCEEDED" && value.ResultHTTPStatus == http.StatusOK {
		enterpriseReply(c, http.StatusOK, requestID, "OK", "", enterpriseWalletAdjustmentView(value))
		return
	}
	if (value.Status != "REJECTED" && value.Status != "FAILED_FINAL") || value.ResultReasonCode == "" ||
		(value.ResultHTTPStatus != http.StatusConflict && value.ResultHTTPStatus != http.StatusUnprocessableEntity) {
		enterpriseReply(c, http.StatusInternalServerError, requestID, "INTERNAL_ERROR", "wallet adjustment receipt is invalid", nil)
		return
	}
	enterpriseReply(c, value.ResultHTTPStatus, requestID, value.ResultReasonCode, "wallet adjustment was not applied", enterpriseWalletAdjustmentView(value))
}

func enterpriseWalletAdjustmentView(value *model.EnterpriseWalletAdjustment) map[string]any {
	if value.Status != "SUCCEEDED" {
		return map[string]any{"adjustment_id": value.ID, "status": value.Status,
			"result_reason_code": value.ResultReasonCode,
			"decided_at":         time.Unix(value.DecidedAt, 0).UTC().Format(time.RFC3339Nano)}
	}
	result := map[string]any{"adjustment_id": value.ID, "status": value.Status,
		"quota_schema_version": model.EnterpriseQuotaSchemaVersion, "currency": model.EnterpriseCurrency,
		"cny_amount_delta":           strconv.FormatInt(value.CreditUnitsDelta, 10),
		"available_cny_amount_after": strconv.FormatInt(value.AvailableAfter, 10),
		"wallet_transaction_id":      value.WalletTransactionID, "wallet_revision": value.WalletRevision,
		"committed_at": time.Unix(value.CommittedAt, 0).UTC().Format(time.RFC3339Nano)}
	if value.CreditLotID != "" {
		result["credit_lot_id"] = value.CreditLotID
	}
	return result
}
func EnterpriseGetWalletAdjustment(c *gin.Context) {
	body, requestID, _, ok := readEnterpriseAdjustmentSignedBody(c, true)
	if !ok {
		return
	}
	if c.Request.URL.RawQuery != "" {
		enterpriseReply(c, http.StatusBadRequest, requestID, "INVALID_ARGUMENT", "wallet adjustment does not accept URL query parameters", nil)
		return
	}
	if len(body) != 0 {
		enterpriseReply(c, http.StatusBadRequest, requestID, "INVALID_ARGUMENT", "wallet adjustment GET body must be empty", nil)
		return
	}
	if !validEnterpriseAdjustmentReference(c.Param("adjustment_id"), 64) {
		enterpriseReply(c, http.StatusBadRequest, requestID, "INVALID_ARGUMENT", "adjustment id is invalid", nil)
		return
	}
	value, err := model.GetEnterpriseWalletAdjustment(c.Param("adjustment_id"))
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			enterpriseReply(c, http.StatusNotFound, requestID, "ADJUSTMENT_NOT_FOUND", "wallet adjustment was not found", nil)
			return
		}
		enterpriseReply(c, http.StatusInternalServerError, requestID, "INTERNAL_ERROR", "wallet adjustment receipt is unavailable", nil)
		return
	}
	enterpriseReply(c, 200, requestID, "OK", "", enterpriseWalletAdjustmentView(value))
}

func validEnterpriseAdjustmentReference(value string, maximum int) bool {
	return value != "" && len(value) <= maximum && strings.TrimSpace(value) == value && !strings.ContainsAny(value, "\r\n\x00")
}

func validEnterpriseAdjustmentDigest(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size
}

func validEnterpriseAdjustmentAccountReference(value string) bool {
	return strings.HasPrefix(value, "sha256:") && validEnterpriseAdjustmentDigest(strings.TrimPrefix(value, "sha256:"))
}

type enterpriseMemberEvent struct {
	EventID        string `json:"event_id"`
	EventType      string `json:"event_type"`
	EventVersion   int    `json:"event_version"`
	Source         string `json:"source"`
	EventStream    string `json:"event_stream"`
	SourceSequence int64  `json:"source_sequence"`
	OrderingKey    string `json:"ordering_key"`
	OccurredAt     string `json:"occurred_at"`
	Data           struct {
		AnswerAccountID         string  `json:"answer_account_id"`
		EnterpriseID            *string `json:"enterprise_id"`
		MembershipStatus        string  `json:"membership_status"`
		AggregateRevision       int64   `json:"aggregate_revision"`
		ProjectionSchemaVersion int     `json:"projection_schema_version"`
	} `json:"data"`
}

func EnterpriseApplyMemberProjection(c *gin.Context) {
	body, requestID, ok := readEnterpriseSignedBody(c, false)
	if !ok {
		return
	}
	var event enterpriseMemberEvent
	if err := common.DecodeJsonStrict(body, &event); err != nil || event.EventType != "enterprise.membership.changed.v1" || event.EventVersion != 1 || event.Source != "enterprise-service" || event.EventStream != "relay-member-projection-v1" || event.SourceSequence <= 0 || event.Data.AnswerAccountID == "" || event.Data.AggregateRevision <= 0 || event.Data.ProjectionSchemaVersion != 1 {
		enterpriseReply(c, 400, requestID, "INVALID_EVENT", "member projection event is invalid", nil)
		return
	}
	enterpriseID := ""
	if event.Data.EnterpriseID != nil {
		enterpriseID = *event.Data.EnterpriseID
	}
	if event.OrderingKey != "account:"+event.Data.AnswerAccountID || ((event.Data.MembershipStatus == "ACTIVE") != (enterpriseID != "")) || (event.Data.MembershipStatus != "ACTIVE" && event.Data.MembershipStatus != "NONE") {
		enterpriseReply(c, 400, requestID, "INVALID_EVENT", "member projection routing invariant mismatch", nil)
		return
	}
	duplicate, err := model.ApplyEnterpriseMemberProjection(event.EventID, event.SourceSequence, enterpriseRequestDigest(body), event.Data.AnswerAccountID, enterpriseID, event.Data.MembershipStatus, event.Data.AggregateRevision)
	if err != nil {
		status := 409
		code := "EVENT_CONFLICT"
		if strings.Contains(err.Error(), "gap") {
			status = 503
			code = "EVENT_SEQUENCE_GAP"
		}
		enterpriseReply(c, status, requestID, code, err.Error(), nil)
		return
	}
	enterpriseReply(c, 200, requestID, "OK", "", map[string]any{"duplicate": duplicate, "applied": !duplicate, "source_sequence": event.SourceSequence})
}

func EnterpriseStartMemberProjectionSnapshot(c *gin.Context) {
	body, requestID, ok := readEnterpriseSignedBody(c, false)
	if !ok {
		return
	}
	if _, valid := requireEnterpriseIdempotencyKey(c); !valid {
		enterpriseReply(c, 400, requestID, "IDEMPOTENCY_KEY_REQUIRED", "a valid Idempotency-Key is required", nil)
		return
	}
	var request struct {
		SnapshotID                string `json:"snapshot_id"`
		GenerationID              string `json:"generation_id"`
		ProjectionSchemaVersion   int    `json:"projection_schema_version"`
		EventStream               string `json:"event_stream"`
		SnapshotCutSequence       int64  `json:"snapshot_cut_sequence"`
		ExpectedActiveMemberCount int64  `json:"expected_active_member_count"`
	}
	if err := common.DecodeJsonStrict(body, &request); err != nil || request.ProjectionSchemaVersion != 1 || request.EventStream != "relay-member-projection-v1" {
		enterpriseReply(c, 400, requestID, "INVALID_ARGUMENT", "member snapshot start is invalid", nil)
		return
	}
	value, err := model.StartEnterpriseMemberSnapshot(request.SnapshotID, request.GenerationID, request.SnapshotCutSequence, request.ExpectedActiveMemberCount)
	if err != nil {
		enterpriseReply(c, 409, requestID, "SNAPSHOT_CONFLICT", err.Error(), nil)
		return
	}
	enterpriseReply(c, 200, requestID, "OK", "", map[string]any{"snapshot_id": value.SnapshotID, "generation_id": value.GenerationID, "status": value.Status, "snapshot_cut_sequence": value.SnapshotCutSequence})
}

func EnterprisePutMemberProjectionSnapshotChunk(c *gin.Context) {
	body, requestID, ok := readEnterpriseSignedBody(c, false)
	if !ok {
		return
	}
	if _, valid := requireEnterpriseIdempotencyKey(c); !valid {
		enterpriseReply(c, 400, requestID, "IDEMPOTENCY_KEY_REQUIRED", "a valid Idempotency-Key is required", nil)
		return
	}
	chunkNo, err := strconv.Atoi(c.Param("chunk_no"))
	if err != nil {
		enterpriseReply(c, 400, requestID, "INVALID_ARGUMENT", "chunk number is invalid", nil)
		return
	}
	var request struct {
		SnapshotID   string                                    `json:"snapshot_id"`
		GenerationID string                                    `json:"generation_id"`
		ChunkNo      int                                       `json:"chunk_no"`
		Items        []model.EnterpriseMemberSnapshotItemInput `json:"items"`
		ChunkSHA256  string                                    `json:"chunk_sha256"`
	}
	if err := common.DecodeJsonStrict(body, &request); err != nil || request.SnapshotID != c.Param("snapshot_id") || request.ChunkNo != chunkNo || request.GenerationID == "" {
		enterpriseReply(c, 400, requestID, "INVALID_ARGUMENT", "member snapshot chunk is invalid", nil)
		return
	}
	if err := model.PutEnterpriseMemberSnapshotChunk(request.SnapshotID, request.ChunkNo, request.Items, request.ChunkSHA256); err != nil {
		enterpriseReply(c, 409, requestID, "SNAPSHOT_CHUNK_CONFLICT", err.Error(), nil)
		return
	}
	enterpriseReply(c, 200, requestID, "OK", "", map[string]any{"snapshot_id": request.SnapshotID, "chunk_no": request.ChunkNo, "accepted": true})
}

func EnterpriseCompleteMemberProjectionSnapshot(c *gin.Context) {
	body, requestID, ok := readEnterpriseSignedBody(c, false)
	if !ok {
		return
	}
	if _, valid := requireEnterpriseIdempotencyKey(c); !valid {
		enterpriseReply(c, 400, requestID, "IDEMPOTENCY_KEY_REQUIRED", "a valid Idempotency-Key is required", nil)
		return
	}
	var request struct {
		SnapshotID          string `json:"snapshot_id"`
		GenerationID        string `json:"generation_id"`
		ChunkCount          int    `json:"chunk_count"`
		ActiveMemberCount   int64  `json:"active_member_count"`
		FullSnapshotSHA256  string `json:"full_snapshot_sha256"`
		CompleteCutSequence int64  `json:"complete_cut_sequence"`
	}
	if err := common.DecodeJsonStrict(body, &request); err != nil || request.SnapshotID != c.Param("snapshot_id") || request.GenerationID == "" {
		enterpriseReply(c, 400, requestID, "INVALID_ARGUMENT", "member snapshot completion is invalid", nil)
		return
	}
	value, err := model.CompleteEnterpriseMemberSnapshot(request.SnapshotID, request.GenerationID, request.ChunkCount, request.ActiveMemberCount, request.FullSnapshotSHA256, request.CompleteCutSequence)
	if err != nil {
		enterpriseReply(c, 409, requestID, "SNAPSHOT_NOT_READY", err.Error(), nil)
		return
	}
	enterpriseReply(c, 200, requestID, "OK", "", map[string]any{"snapshot_id": value.SnapshotID, "generation_id": value.GenerationID, "status": value.Status, "active_member_count": value.ActualMemberCount, "complete_cut_sequence": value.CompleteCutSequence, "activated_at": time.Unix(value.ActivatedAt, 0).UTC().Format(time.RFC3339Nano)})
}

func enterpriseSelfContext(user *model.User) (map[string]any, string, bool) {
	entryExists := strings.TrimSpace(common.AgentCenterURL()) != ""
	mode := strings.ToUpper(strings.TrimSpace(common.GetEnvOrDefaultString("RELAY_AGENT_ENTRY_VISIBILITY_MODE", "LEGACY_GLOBAL")))
	if mode != "MEMBER_FILTERED" {
		mode = "LEGACY_GLOBAL"
	}
	context := map[string]any{"membership_status": "NONE", "membership_revision": int64(0), "projection_state": "UNKNOWN", "projection_generation": "",
		"event_stream": "relay-member-projection-v1", "source_high_watermark": int64(0), "projection_as_of": nil}
	if user.IdentityProvider == nil || *user.IdentityProvider != "answer" || user.ExternalUserID == nil || *user.ExternalUserID == "" {
		return context, mode, mode == "LEGACY_GLOBAL" && entryExists
	}
	projection, state, err := model.GetEnterpriseMemberProjection(*user.ExternalUserID)
	if state != nil {
		context["projection_generation"] = state.ActiveGeneration
		context["source_high_watermark"] = state.AppliedSourceSequence
	}
	if err != nil || projection == nil || state == nil || state.Status != "ACTIVE" || state.ActiveGeneration == "" ||
		projection.Generation != state.ActiveGeneration {
		return context, mode, mode == "LEGACY_GLOBAL" && entryExists
	}
	staleSeconds, _ := strconv.ParseInt(common.GetEnvOrDefaultString("RELAY_ENTERPRISE_PROJECTION_STALE_SECONDS", "300"), 10, 64)
	if staleSeconds <= 0 {
		staleSeconds = 300
	}
	context["membership_status"] = projection.MembershipStatus
	context["membership_revision"] = projection.AffiliationRevision
	context["projection_as_of"] = time.Unix(projection.UpdatedAt, 0).UTC().Format(time.RFC3339Nano)
	if projection.MembershipStatus == "UNKNOWN" {
		return context, mode, mode == "LEGACY_GLOBAL" && entryExists
	}
	if time.Now().Unix()-projection.UpdatedAt > staleSeconds {
		context["projection_state"] = "STALE"
		return context, mode, mode == "LEGACY_GLOBAL" && entryExists
	}
	context["projection_state"] = "KNOWN"
	if mode == "LEGACY_GLOBAL" {
		return context, mode, entryExists
	}
	return context, mode, entryExists && projection.MembershipStatus == "NONE"
}

func maxEnterpriseInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

var _ = math.MaxInt64
