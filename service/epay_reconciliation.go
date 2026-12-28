package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
)

const (
	epayOrderQueryResponseLimit = 32 * 1024
	epayOrderQueryTimeout       = 8 * time.Second
	epayOrderQueryWindow        = 72 * time.Hour
	epayProviderClockSkew       = 5 * time.Minute
)

var (
	ErrEpayReconciliationInvalidRequest     = errors.New("invalid_request")
	ErrEpayReconciliationOrderNotFound      = errors.New("order_not_found")
	ErrEpayReconciliationOrderMismatch      = errors.New("order_mismatch")
	ErrEpayReconciliationQueryWindowExpired = errors.New("query_window_expired")
	ErrEpayReconciliationConfiguration      = errors.New("provider_not_configured")
	ErrEpayReconciliationTransport          = errors.New("provider_transport_error")
	ErrEpayReconciliationProviderHTTP       = errors.New("provider_http_error")
	ErrEpayReconciliationProtocol           = errors.New("provider_protocol_error")
	ErrEpayReconciliationInvariant          = errors.New("provider_invariant_mismatch")
	ErrEpayReconciliationAudit              = errors.New("reconciliation_audit_error")
)

var epayReconciliationTradeNoPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{5,127}$`)
var epayProviderTradeNoPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
var epayExactTwoDecimalPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,17})\.[0-9]{2}$`)

var epayReconciliationNow = time.Now
var epayOrderQueryHTTPClient = newEpayOrderQueryHTTPClient()

type EpayReconciliationResult struct {
	TradeNo          string `json:"trade_no"`
	ProviderStatus   string `json:"provider_status"`
	OrderStatus      string `json:"order_status"`
	Credited         bool   `json:"credited"`
	AlreadyCompleted bool   `json:"already_completed"`
	QueriedAt        string `json:"queried_at"`
	ProviderTradeNo  string `json:"provider_trade_no,omitempty"`
	PaidAmount       string `json:"paid_amount,omitempty"`
	ProviderMessage  string `json:"provider_message"`
	ReconciliationID string `json:"reconciliation_id"`
}

type xiguaOrderQueryResponse struct {
	Status    *int    `json:"status"`
	Message   *string `json:"msg"`
	TradeNo   string  `json:"sdorderno"`
	TotalFee  string  `json:"total_fee"`
	PaymentNo string  `json:"sdpayno"`
	AddTime   string  `json:"addtime"`
	LastTime  string  `json:"lastime"`
	Remark    *string `json:"remark"`
	BuyerID   string  `json:"buyer_id"`
}

type xiguaOrderQueryRequest struct {
	endpoint                   string
	body                       string
	requestDigest              string
	providerRequestFingerprint string
}

type epayReconciliationAttempt struct {
	reconciliationID           string
	queriedAt                  string
	requestDigest              string
	responseDigest             string
	providerRequestFingerprint string
}

func ValidEpayReconciliationTradeNo(value string) bool {
	return epayReconciliationTradeNoPattern.MatchString(value)
}

func ReconcileEpayTopUp(ctx context.Context, tradeNo string, adminUserID int, callerIP string) (*EpayReconciliationResult, error) {
	tradeNo = strings.TrimSpace(tradeNo)
	if !ValidEpayReconciliationTradeNo(tradeNo) || adminUserID <= 0 {
		return nil, ErrEpayReconciliationInvalidRequest
	}
	now := epayReconciliationNow().UTC().Truncate(time.Microsecond)
	topUp := model.GetTopUpByTradeNo(tradeNo)
	reconciliationID, err := common.GenerateRandomCharsKey(24)
	if err != nil {
		return nil, ErrEpayReconciliationAudit
	}
	attempt := &epayReconciliationAttempt{
		reconciliationID: "epq_" + reconciliationID,
		queriedAt:        now.Format(time.RFC3339Nano),
	}
	orderStatus := ""
	if topUp != nil {
		orderStatus = topUp.Status
	}
	createdAt := now.Unix()
	if err := model.CreateEpayOrderReconciliation(&model.EpayOrderReconciliation{
		ReconciliationID: attempt.reconciliationID,
		TradeNo:          tradeNo,
		AdminUserID:      adminUserID,
		ResultStatus:     model.EpayReconciliationStatusQuerying,
		OrderStatus:      orderStatus,
		QueriedAt:        attempt.queriedAt,
		CreatedAt:        createdAt,
		UpdatedAt:        createdAt,
	}); err != nil {
		return nil, ErrEpayReconciliationAudit
	}

	if topUp == nil {
		return nil, attempt.fail(model.EpayReconciliationStatusOrderMismatch, 0, "", "local order was not found", ErrEpayReconciliationOrderNotFound)
	}
	if err := validateLocalEpayReconciliationOrder(topUp, now); err != nil {
		status, publicErr, message := model.EpayReconciliationStatusOrderMismatch, ErrEpayReconciliationOrderMismatch, "local order is not eligible for provider reconciliation"
		if errors.Is(err, ErrEpayReconciliationQueryWindowExpired) {
			status, publicErr, message = model.EpayReconciliationStatusQueryWindowExpired, ErrEpayReconciliationQueryWindowExpired, "order is outside the provider query window"
		}
		return nil, attempt.fail(status, 0, topUp.Status, message, publicErr)
	}

	providerRequest, err := prepareConfiguredXiguaOrderQuery(tradeNo, now)
	if err != nil {
		return nil, attempt.fail(model.EpayReconciliationStatusProtocolError, 0, topUp.Status, "provider query is not configured", ErrEpayReconciliationConfiguration)
	}
	attempt.requestDigest = providerRequest.requestDigest
	attempt.providerRequestFingerprint = providerRequest.providerRequestFingerprint
	if err := model.SetEpayOrderReconciliationRequest(
		attempt.reconciliationID, attempt.requestDigest, attempt.providerRequestFingerprint,
	); err != nil {
		return nil, ErrEpayReconciliationAudit
	}
	providerResult, responseDigest, err := executeConfiguredXiguaOrderQuery(ctx, providerRequest)
	attempt.responseDigest = responseDigest
	if err != nil {
		status, publicErr, message := model.EpayReconciliationStatusProtocolError, ErrEpayReconciliationProtocol, "provider response was invalid"
		switch {
		case errors.Is(err, ErrEpayReconciliationConfiguration):
			status, publicErr, message = model.EpayReconciliationStatusProtocolError, ErrEpayReconciliationConfiguration, "provider query is not configured"
		case errors.Is(err, ErrEpayReconciliationTransport):
			status, publicErr, message = model.EpayReconciliationStatusTransportError, ErrEpayReconciliationTransport, "provider query was unavailable"
		case errors.Is(err, ErrEpayReconciliationProviderHTTP):
			status, publicErr, message = model.EpayReconciliationStatusProviderHTTPError, ErrEpayReconciliationProviderHTTP, "provider query returned an HTTP error"
		}
		return nil, attempt.fail(status, 0, topUp.Status, message, publicErr)
	}

	LockPaymentOrder(tradeNo)
	defer UnlockPaymentOrder(tradeNo)
	topUp = model.GetTopUpByTradeNo(tradeNo)
	if topUp == nil {
		return nil, attempt.fail(model.EpayReconciliationStatusOrderMismatch, providerResult.status(), "", "local order was not found", ErrEpayReconciliationOrderNotFound)
	}
	if err := validateLocalEpayReconciliationOrder(topUp, now); err != nil {
		return nil, attempt.fail(model.EpayReconciliationStatusOrderMismatch, providerResult.status(), topUp.Status, "local order changed during reconciliation", ErrEpayReconciliationOrderMismatch)
	}

	if providerResult.status() != 1 {
		if topUp.Status == common.TopUpStatusSuccess {
			return nil, attempt.fail(model.EpayReconciliationStatusInvariantError, providerResult.status(), topUp.Status, "provider state conflicts with the completed local order", ErrEpayReconciliationInvariant)
		}
		message := "provider reported unpaid or failed"
		if err := attempt.finish(model.EpayOrderReconciliationResult{
			ResultStatus:      model.EpayReconciliationStatusNotPaid,
			ProviderStatus:    providerResult.status(),
			OrderStatus:       topUp.Status,
			ProviderMessage:   message,
			FailureReasonCode: "provider_not_paid",
			UpdatedAt:         epayReconciliationNow().UTC().Unix(),
		}); err != nil {
			return nil, err
		}
		return &EpayReconciliationResult{
			TradeNo: tradeNo, ProviderStatus: model.EpayReconciliationStatusNotPaid,
			OrderStatus: topUp.Status, QueriedAt: attempt.queriedAt,
			ProviderMessage: message, ReconciliationID: attempt.reconciliationID,
		}, nil
	}

	paidAmount, addTime, paidAt, err := validatePaidXiguaOrder(providerResult, topUp, tradeNo, now)
	if err != nil {
		return nil, attempt.fail(model.EpayReconciliationStatusInvariantError, providerResult.status(), topUp.Status, "provider payment did not match the local order", ErrEpayReconciliationInvariant)
	}
	pricingDigest := ""
	if topUp.PricingVersion == model.TopUpPricingVersion {
		pricingDigest = topUp.PricingDigest
	}
	credited, err := model.RechargeEpayAuthoritativeReconciled(
		tradeNo, "", paidAmount, callerIP, paidAt,
		model.EpayAuthoritativeReconciliationEvidence{
			ReconciliationID: attempt.reconciliationID, ProviderStatus: providerResult.status(),
			ProviderTradeNo: providerResult.PaymentNo, PaidAmount: paidAmount,
			ProviderAddTime: addTime.Format(time.RFC3339Nano),
			ProviderPaidAt:  paidAt.Format(time.RFC3339Nano),
			RequestDigest:   attempt.requestDigest, ResponseDigest: attempt.responseDigest,
			ProviderRequestFingerprint: attempt.providerRequestFingerprint,
			UpdatedAt:                  epayReconciliationNow().UTC().Unix(),
		},
		providerResult.PaymentNo, pricingDigest,
	)
	if err != nil {
		return nil, attempt.fail(model.EpayReconciliationStatusInvariantError, providerResult.status(), topUp.Status, "authoritative payment completion was rejected", ErrEpayReconciliationInvariant)
	}
	alreadyCompleted := !credited
	providerStatus := model.EpayReconciliationStatusPaid
	message := "provider confirmed payment"
	if alreadyCompleted {
		providerStatus = model.EpayReconciliationStatusAlreadyCompleted
		message = "payment was already completed with matching evidence"
	}
	return &EpayReconciliationResult{
		TradeNo: tradeNo, ProviderStatus: providerStatus, OrderStatus: common.TopUpStatusSuccess,
		Credited: credited, AlreadyCompleted: alreadyCompleted, QueriedAt: attempt.queriedAt,
		ProviderTradeNo: providerResult.PaymentNo, PaidAmount: paidAmount,
		ProviderMessage: message, ReconciliationID: attempt.reconciliationID,
	}, nil
}

func (attempt *epayReconciliationAttempt) finish(result model.EpayOrderReconciliationResult) error {
	result.RequestDigest = attempt.requestDigest
	result.ResponseDigest = attempt.responseDigest
	result.ProviderRequestFingerprint = attempt.providerRequestFingerprint
	if err := model.CompleteEpayOrderReconciliation(attempt.reconciliationID, result); err != nil {
		return ErrEpayReconciliationAudit
	}
	return nil
}

func (result *xiguaOrderQueryResponse) status() int {
	if result == nil || result.Status == nil {
		return 0
	}
	return *result.Status
}

func (attempt *epayReconciliationAttempt) fail(status string, providerStatus int, orderStatus string, message string, publicErr error) error {
	reasonCode := "reconciliation_failed"
	if publicErr != nil && strings.TrimSpace(publicErr.Error()) != "" {
		reasonCode = publicErr.Error()
	}
	if err := attempt.finish(model.EpayOrderReconciliationResult{
		ResultStatus: status, ProviderStatus: providerStatus, OrderStatus: orderStatus,
		ProviderMessage: message, FailureReasonCode: reasonCode,
		UpdatedAt: epayReconciliationNow().UTC().Unix(),
	}); err != nil {
		return err
	}
	return publicErr
}

func validateLocalEpayReconciliationOrder(topUp *model.TopUp, now time.Time) error {
	if topUp == nil || topUp.PaymentProvider != model.PaymentProviderEpay {
		return ErrEpayReconciliationOrderMismatch
	}
	createdAt := time.Unix(topUp.CreateTime, 0).UTC()
	if topUp.CreateTime <= 0 || createdAt.After(now.Add(epayProviderClockSkew)) {
		return ErrEpayReconciliationOrderMismatch
	}
	if now.After(createdAt.Add(epayOrderQueryWindow)) {
		return ErrEpayReconciliationQueryWindowExpired
	}
	if topUp.Status != common.TopUpStatusPending && topUp.Status != common.TopUpStatusExpired && topUp.Status != common.TopUpStatusSuccess {
		return ErrEpayReconciliationOrderMismatch
	}
	_, err := expectedEpayOrderAmount(topUp)
	return err
}

func expectedEpayOrderAmount(topUp *model.TopUp) (string, error) {
	if topUp == nil {
		return "", ErrEpayReconciliationOrderMismatch
	}
	if topUp.PricingVersion == model.TopUpPricingVersion {
		if err := model.ValidateTopUpPricing(topUp); err != nil {
			return "", ErrEpayReconciliationOrderMismatch
		}
		amount, err := decimal.NewFromString(strings.TrimSpace(topUp.ChargedAmount))
		if err != nil || !amount.IsPositive() || !amount.Equal(amount.Round(2)) {
			return "", ErrEpayReconciliationOrderMismatch
		}
		return amount.StringFixed(2), nil
	}
	if topUp.PricingVersion != 0 || topUp.Money <= 0 {
		return "", ErrEpayReconciliationOrderMismatch
	}
	legacyAmount := strconv.FormatFloat(topUp.Money, 'f', 2, 64)
	amount, err := decimal.NewFromString(legacyAmount)
	if err != nil || !amount.IsPositive() {
		return "", ErrEpayReconciliationOrderMismatch
	}
	return amount.StringFixed(2), nil
}

func validatePaidXiguaOrder(providerResult *xiguaOrderQueryResponse, topUp *model.TopUp, tradeNo string, now time.Time) (string, time.Time, time.Time, error) {
	if providerResult == nil || providerResult.status() != 1 || providerResult.TradeNo != tradeNo ||
		!epayProviderTradeNoPattern.MatchString(providerResult.PaymentNo) {
		return "", time.Time{}, time.Time{}, ErrEpayReconciliationInvariant
	}
	expectedAmount, err := expectedEpayOrderAmount(topUp)
	if err != nil {
		return "", time.Time{}, time.Time{}, err
	}
	providerAmount := strings.TrimSpace(providerResult.TotalFee)
	if !epayExactTwoDecimalPattern.MatchString(providerAmount) {
		return "", time.Time{}, time.Time{}, ErrEpayReconciliationInvariant
	}
	paidAmount, err := decimal.NewFromString(providerAmount)
	if err != nil || !paidAmount.IsPositive() || !paidAmount.Equal(paidAmount.Round(2)) ||
		paidAmount.StringFixed(2) != expectedAmount {
		return "", time.Time{}, time.Time{}, ErrEpayReconciliationInvariant
	}
	addTime, err := parseXiguaCSTTime(providerResult.AddTime)
	if err != nil {
		return "", time.Time{}, time.Time{}, ErrEpayReconciliationInvariant
	}
	paidAt, err := parseXiguaCSTTime(providerResult.LastTime)
	if err != nil {
		return "", time.Time{}, time.Time{}, ErrEpayReconciliationInvariant
	}
	createdAt := time.Unix(topUp.CreateTime, 0).UTC()
	if addTime.Before(createdAt.Add(-epayProviderClockSkew)) ||
		addTime.After(createdAt.Add(epayOrderQueryWindow)) ||
		paidAt.Before(addTime) || paidAt.After(now.Add(epayProviderClockSkew)) {
		return "", time.Time{}, time.Time{}, ErrEpayReconciliationInvariant
	}
	return paidAmount.StringFixed(2), addTime.UTC(), paidAt.UTC(), nil
}

func parseXiguaCSTTime(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	location := time.FixedZone("CST", 8*60*60)
	for _, layout := range []string{"2006-01-02 15:04:05", "20060102150405"} {
		if parsed, err := time.ParseInLocation(layout, value, location); err == nil {
			return parsed.UTC().Truncate(time.Second), nil
		}
	}
	return time.Time{}, errors.New("xigua payment time is invalid")
}

func prepareConfiguredXiguaOrderQuery(tradeNo string, now time.Time) (*xiguaOrderQueryRequest, error) {
	endpoint, customerID, apiKey, err := configuredXiguaOrderQueryEndpoint()
	if err != nil {
		return nil, ErrEpayReconciliationConfiguration
	}
	reqTime := now.In(time.FixedZone("CST", 8*60*60)).Format("20060102150405")
	form := url.Values{
		"customerid": {customerID},
		"sdorderno":  {tradeNo},
		"reqtime":    {reqTime},
		"sign":       {xiguaOrderQuerySignature(customerID, tradeNo, now, apiKey)},
	}
	body := form.Encode()
	requestDigest := sha256Hex([]byte(http.MethodPost + "\n" + endpoint + "\n" + body))
	fingerprintMAC := hmac.New(sha256.New, []byte(apiKey))
	_, _ = fingerprintMAC.Write([]byte(endpoint + "\ncustomerid=" + customerID + "\nsdorderno=" + tradeNo + "\nreqtime=" + reqTime))
	return &xiguaOrderQueryRequest{
		endpoint: endpoint, body: body, requestDigest: requestDigest,
		providerRequestFingerprint: hex.EncodeToString(fingerprintMAC.Sum(nil)),
	}, nil
}

func executeConfiguredXiguaOrderQuery(ctx context.Context, prepared *xiguaOrderQueryRequest) (*xiguaOrderQueryResponse, string, error) {
	if prepared == nil || prepared.endpoint == "" || prepared.body == "" ||
		len(prepared.requestDigest) != 64 || len(prepared.providerRequestFingerprint) != 64 {
		return nil, "", ErrEpayReconciliationConfiguration
	}
	requestContext, cancel := context.WithTimeout(ctx, epayOrderQueryTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestContext, http.MethodPost, prepared.endpoint, bytes.NewBufferString(prepared.body))
	if err != nil {
		return nil, "", ErrEpayReconciliationConfiguration
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := *epayOrderQueryHTTPClient
	client.Timeout = epayOrderQueryTimeout
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return nil, "", ErrEpayReconciliationTransport
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, epayOrderQueryResponseLimit+1))
	responseDigest := sha256Hex(body)
	if err != nil || len(body) > epayOrderQueryResponseLimit {
		return nil, responseDigest, ErrEpayReconciliationProtocol
	}
	if response.StatusCode != http.StatusOK {
		return nil, responseDigest, ErrEpayReconciliationProviderHTTP
	}
	if len(body) == 0 {
		return nil, responseDigest, ErrEpayReconciliationProtocol
	}
	if !validXiguaOrderQueryContentType(response.Header.Get("Content-Type")) || !utf8.Valid(body) {
		return nil, responseDigest, ErrEpayReconciliationProtocol
	}
	var result xiguaOrderQueryResponse
	if err := decodeExactXiguaOrderQueryResponse(body, &result); err != nil {
		return nil, responseDigest, ErrEpayReconciliationProtocol
	}
	if result.Status == nil || !validXiguaOrderQueryRequiredFields(&result) {
		return nil, responseDigest, ErrEpayReconciliationProtocol
	}
	return &result, responseDigest, nil
}

func queryConfiguredXiguaOrder(ctx context.Context, tradeNo string, now time.Time) (*xiguaOrderQueryResponse, error) {
	prepared, err := prepareConfiguredXiguaOrderQuery(tradeNo, now)
	if err != nil {
		return nil, err
	}
	result, _, err := executeConfiguredXiguaOrderQuery(ctx, prepared)
	return result, err
}

func decodeExactXiguaOrderQueryResponse(body []byte, target *xiguaOrderQueryResponse) error {
	var object map[string]json.RawMessage
	if target == nil || common.DecodeJsonStrict(body, &object) != nil {
		return errors.New("xigua response must be one JSON object")
	}
	allowed := map[string]struct{}{
		"status": {}, "msg": {}, "sdorderno": {}, "total_fee": {}, "sdpayno": {},
		"addtime": {}, "lastime": {}, "remark": {}, "buyer_id": {},
	}
	for key := range object {
		if _, ok := allowed[key]; !ok {
			return errors.New("xigua response contains a non-canonical field")
		}
	}
	return common.DecodeJsonStrict(body, target)
}

func validXiguaOrderQueryRequiredFields(result *xiguaOrderQueryResponse) bool {
	if result == nil || result.Status == nil {
		return false
	}
	if result.Message == nil || strings.TrimSpace(*result.Message) == "" || len(*result.Message) > 255 {
		return false
	}
	if *result.Status == 1 {
		return strings.TrimSpace(result.TradeNo) != "" && strings.TrimSpace(result.TotalFee) != "" &&
			strings.TrimSpace(result.PaymentNo) != "" && strings.TrimSpace(result.AddTime) != "" &&
			strings.TrimSpace(result.LastTime) != ""
	}
	return true
}

func validXiguaOrderQueryContentType(value string) bool {
	mediaType, parameters, err := mime.ParseMediaType(strings.TrimSpace(value))
	if err != nil || (!strings.EqualFold(mediaType, "application/json") && !strings.EqualFold(mediaType, "text/html")) {
		return false
	}
	if len(parameters) == 0 {
		return true
	}
	charset, ok := parameters["charset"]
	return ok && len(parameters) == 1 && strings.EqualFold(strings.TrimSpace(charset), "utf-8")
}

func configuredXiguaOrderQueryEndpoint() (string, string, string, error) {
	parsed, err := url.Parse(strings.TrimSpace(operation_setting.PayAddress))
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Host == "" ||
		parsed.Hostname() == "" || parsed.User != nil {
		return "", "", "", ErrEpayReconciliationConfiguration
	}
	customerID := strings.TrimSpace(operation_setting.EpayId)
	apiKey := strings.TrimSpace(operation_setting.EpayKey)
	if customerID == "" || apiKey == "" {
		return "", "", "", ErrEpayReconciliationConfiguration
	}
	host := strings.ToLower(parsed.Hostname())
	if port := parsed.Port(); port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	endpoint := (&url.URL{Scheme: "https", Host: host, Path: "/apiorderquery"}).String()
	return endpoint, customerID, apiKey, nil
}

func newEpayOrderQueryHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 4 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Client{
		Timeout:       epayOrderQueryTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment, DialContext: dialer.DialContext,
			ForceAttemptHTTP2: true, MaxIdleConns: 16, MaxIdleConnsPerHost: 4,
			IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: 4 * time.Second,
			ResponseHeaderTimeout: 5 * time.Second, ExpectContinueTimeout: time.Second,
			MaxResponseHeaderBytes: 32 * 1024,
			TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		},
	}
}

func xiguaOrderQuerySignature(customerID, tradeNo string, at time.Time, apiKey string) string {
	reqTime := at.In(time.FixedZone("CST", 8*60*60)).Format("20060102150405")
	digest := md5.Sum([]byte("customerid=" + customerID + "&sdorderno=" + tradeNo + "&reqtime=" + reqTime + "&" + apiKey))
	return hex.EncodeToString(digest[:])
}

func sha256Hex(value []byte) string {
	digest := sha256.Sum256(value)
	return hex.EncodeToString(digest[:])
}
