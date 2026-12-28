package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type agentQuotaCreditRequest struct {
	AccountID   string          `json:"account_id"`
	BizKey      string          `json:"biz_key"`
	QuotaAmount json.RawMessage `json:"quota_amount"`
	Description string          `json:"description"`
	CreditType  string          `json:"credit_type"`
	TTLSeconds  int64           `json:"ttl_seconds"`
}

type agentQuotaCreditResponse struct {
	ReceiptID       string      `json:"receipt_id"`
	PaymentProvider string      `json:"payment_provider"`
	BizKey          string      `json:"biz_key"`
	AccountID       string      `json:"account_id"`
	QuotaAmount     json.Number `json:"quota_amount"`
	QuotaPerUnit    json.Number `json:"quota_per_unit"`
	CreditedQuota   int         `json:"credited_quota"`
	QuotaAfter      int         `json:"quota_after"`
	Description     string      `json:"description"`
	CreditType      string      `json:"credit_type"`
	TTLSeconds      int64       `json:"ttl_seconds,omitempty"`
	ExpiresAt       int64       `json:"expires_at,omitempty"`
	Granted         bool        `json:"granted"`
	Idempotent      bool        `json:"idempotent"`
	CompletedAt     int64       `json:"completed_at"`
}

type agentQuotaCreditAPIError struct {
	Code      string `json:"code"`
	BizKey    string `json:"biz_key"`
	Permanent bool   `json:"permanent"`
	Granted   bool   `json:"granted"`
}

type agentQuotaCreditEnvelope struct {
	Success bool                      `json:"success"`
	Message string                    `json:"message"`
	Data    *agentQuotaCreditResponse `json:"data,omitempty"`
	Error   *agentQuotaCreditAPIError `json:"error,omitempty"`
}

func AgentQuotaCredit(c *gin.Context) {
	body, authenticated := authenticateAgentQuotaCreditRequest(c, service.AgentQuotaCreditPath)
	if !authenticated {
		return
	}

	request, bizKey, err := decodeAgentQuotaCreditRequest(body)
	if err != nil {
		writeAgentQuotaCreditError(c, http.StatusBadRequest, "invalid_request", bizKey, true, err.Error())
		return
	}
	result, err := model.CreditAgentQuota(model.AgentQuotaCreditInput{
		AccountID:   request.AccountID,
		BizKey:      request.BizKey,
		QuotaAmount: strings.TrimSpace(string(request.QuotaAmount)),
		Description: request.Description,
		CreditType:  request.CreditType,
		TTLSeconds:  request.TTLSeconds,
		CallerIP:    directAgentQuotaCreditPeer(c.Request.RemoteAddr),
	})
	if err != nil {
		writeAgentQuotaCreditModelError(c, request.BizKey, err)
		return
	}
	writeAgentQuotaCreditSuccess(c, result)
}

func GetAgentQuotaCredit(c *gin.Context) {
	bizKey := c.Param("biz_key")
	target := service.AgentQuotaCreditPath + "/" + bizKey
	body, authenticated := authenticateAgentQuotaCreditRequest(c, target)
	if !authenticated {
		return
	}
	if len(body) != 0 {
		writeAgentQuotaCreditError(c, http.StatusBadRequest, "invalid_request", bizKey, true, "GET requests must have an empty body")
		return
	}
	result, err := model.GetAgentQuotaCredit(bizKey)
	if err != nil {
		writeAgentQuotaCreditModelError(c, bizKey, err)
		return
	}
	writeAgentQuotaCreditSuccess(c, result)
}

func authenticateAgentQuotaCreditRequest(c *gin.Context, target string) ([]byte, bool) {
	config, enabled, err := service.LoadAgentQuotaCreditConfig()
	if err != nil || !enabled {
		writeAgentQuotaCreditError(c, http.StatusServiceUnavailable, "quota_credit_unavailable", "", false, "agent quota credit is unavailable")
		return nil, false
	}
	if !service.AgentQuotaCreditPeerAllowed(c.Request.RemoteAddr, config) {
		writeAgentQuotaCreditError(c, http.StatusForbidden, "peer_forbidden", "", false, "request peer is not allowed")
		return nil, false
	}
	if c.Request.ContentLength > config.MaxBodyBytes {
		writeAgentQuotaCreditError(c, http.StatusRequestEntityTooLarge, "invalid_request", "", true, "request body is too large")
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, config.MaxBodyBytes+1))
	if err != nil {
		writeAgentQuotaCreditError(c, http.StatusBadRequest, "invalid_request", "", true, "failed to read request body")
		return nil, false
	}
	if int64(len(body)) > config.MaxBodyBytes {
		writeAgentQuotaCreditError(c, http.StatusRequestEntityTooLarge, "invalid_request", "", true, "request body is too large")
		return nil, false
	}
	if err := service.VerifyAgentQuotaCreditRequest(c.Request, target, body, config, time.Now().UTC()); err != nil {
		if errors.Is(err, service.ErrAgentQuotaCreditAuthentication) {
			writeAgentQuotaCreditError(c, http.StatusUnauthorized, "unauthorized", "", false, "invalid internal signature")
			return nil, false
		}
		writeAgentQuotaCreditError(c, http.StatusServiceUnavailable, "quota_credit_unavailable", "", false, "agent quota credit authentication is unavailable")
		return nil, false
	}
	return body, true
}

func decodeAgentQuotaCreditRequest(body []byte) (agentQuotaCreditRequest, string, error) {
	var fields map[string]json.RawMessage
	if len(body) == 0 || common.Unmarshal(body, &fields) != nil || fields == nil {
		return agentQuotaCreditRequest{}, "", errors.New("request body must be a JSON object")
	}
	baseFields := map[string]struct{}{
		"account_id": {}, "biz_key": {}, "quota_amount": {}, "description": {},
	}
	packetFields := map[string]struct{}{
		"account_id": {}, "biz_key": {}, "quota_amount": {}, "description": {},
		"credit_type": {}, "ttl_seconds": {},
	}
	allowed := baseFields
	if len(fields) == len(packetFields) {
		allowed = packetFields
	}
	if len(fields) != len(allowed) {
		return agentQuotaCreditRequest{}, rawAgentQuotaCreditBizKey(fields), errors.New("request body must contain exactly the documented fields")
	}
	for name := range fields {
		if _, ok := allowed[name]; !ok {
			return agentQuotaCreditRequest{}, rawAgentQuotaCreditBizKey(fields), errors.New("request body contains an unknown field")
		}
	}

	var request agentQuotaCreditRequest
	if err := common.Unmarshal(body, &request); err != nil {
		return agentQuotaCreditRequest{}, rawAgentQuotaCreditBizKey(fields), errors.New("request fields have invalid JSON types")
	}
	if common.GetJsonType(request.QuotaAmount) != "number" {
		return agentQuotaCreditRequest{}, request.BizKey, errors.New("quota_amount must be a JSON number")
	}
	request.QuotaAmount = bytes.TrimSpace(request.QuotaAmount)
	if len(fields) == len(baseFields) {
		request.CreditType = model.AgentQuotaCreditTypePaid
	} else if request.CreditType != model.AgentQuotaCreditTypeTaskPacket {
		return agentQuotaCreditRequest{}, request.BizKey, errors.New("task red packet request has an invalid credit_type")
	}
	return request, request.BizKey, nil
}

func rawAgentQuotaCreditBizKey(fields map[string]json.RawMessage) string {
	if fields == nil {
		return ""
	}
	var value string
	if raw, ok := fields["biz_key"]; ok {
		_ = common.Unmarshal(raw, &value)
	}
	return value
}

func writeAgentQuotaCreditModelError(c *gin.Context, bizKey string, err error) {
	var validation *model.AgentQuotaCreditValidationError
	switch {
	case errors.As(err, &validation):
		writeAgentQuotaCreditError(c, http.StatusUnprocessableEntity, validation.Code, bizKey, true, validation.Message)
	case errors.Is(err, model.ErrAgentQuotaCreditNotFound):
		writeAgentQuotaCreditError(c, http.StatusNotFound, "quota_credit_not_found", bizKey, false, "quota credit was not found")
	case errors.Is(err, model.ErrAgentQuotaCreditAccountNotReady):
		writeAgentQuotaCreditError(c, http.StatusConflict, "account_not_ready", bizKey, false, "account mapping is not ready")
	case errors.Is(err, model.ErrAgentQuotaCreditAccountAmbiguous):
		writeAgentQuotaCreditError(c, http.StatusConflict, "account_id_ambiguous", bizKey, false, "account mapping is ambiguous")
	case errors.Is(err, model.ErrAgentQuotaCreditIdempotencyConflict):
		writeAgentQuotaCreditError(c, http.StatusConflict, "idempotency_conflict", bizKey, false, "biz_key belongs to a different quota credit payload")
	case errors.Is(err, model.ErrAgentQuotaCreditQuotaLimit):
		writeAgentQuotaCreditError(c, http.StatusConflict, "quota_limit_exceeded", bizKey, false, "quota credit would exceed the relay quota limit")
	default:
		writeAgentQuotaCreditError(c, http.StatusServiceUnavailable, "quota_credit_unavailable", bizKey, false, "agent quota credit is unavailable")
	}
}

func writeAgentQuotaCreditSuccess(c *gin.Context, result *model.AgentQuotaCreditResult) {
	response := &agentQuotaCreditResponse{
		ReceiptID:       result.ReceiptID,
		PaymentProvider: result.PaymentProvider,
		BizKey:          result.BizKey,
		AccountID:       result.AccountID,
		QuotaAmount:     json.Number(result.QuotaAmount),
		QuotaPerUnit:    json.Number(result.QuotaPerUnit),
		CreditedQuota:   result.CreditedQuota,
		QuotaAfter:      result.QuotaAfter,
		Description:     result.Description,
		CreditType:      result.CreditType,
		TTLSeconds:      result.TTLSeconds,
		ExpiresAt:       result.ExpiresAt,
		Granted:         result.Granted,
		Idempotent:      true,
		CompletedAt:     result.CompletedAt,
	}
	c.JSON(http.StatusOK, agentQuotaCreditEnvelope{Success: true, Message: "", Data: response})
}

func writeAgentQuotaCreditError(c *gin.Context, status int, code, bizKey string, permanent bool, message string) {
	c.JSON(status, agentQuotaCreditEnvelope{
		Success: false,
		Message: message,
		Error: &agentQuotaCreditAPIError{
			Code: code, BizKey: bizKey, Permanent: permanent, Granted: false,
		},
	})
}

func directAgentQuotaCreditPeer(remoteAddress string) string {
	remoteAddress = strings.TrimSpace(remoteAddress)
	if host, _, err := net.SplitHostPort(remoteAddress); err == nil && host != "" {
		return host
	}
	return remoteAddress
}
