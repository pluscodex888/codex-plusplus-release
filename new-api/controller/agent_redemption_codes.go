package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type agentRedemptionCodeBatchImportRequest struct {
	BizKey              string          `json:"biz_key"`
	Name                string          `json:"name"`
	Keys                []string        `json:"keys"`
	QuotaAmount         json.RawMessage `json:"quota_amount"`
	ActivationExpiresAt int64           `json:"activation_expires_at"`
	CreditTTLSeconds    int64           `json:"credit_ttl_seconds"`
}

type agentRedemptionCodeBatchResponse struct {
	BizKey              string `json:"biz_key"`
	Name                string `json:"name"`
	CodeCount           int    `json:"code_count"`
	QuotaAmount         string `json:"quota_amount"`
	QuotaPerUnit        string `json:"quota_per_unit"`
	QuotaPerCode        int    `json:"quota_per_code"`
	ActivationExpiresAt int64  `json:"activation_expires_at"`
	CreditTTLSeconds    int64  `json:"credit_ttl_seconds"`
	ImportedAt          int64  `json:"imported_at"`
	Idempotent          bool   `json:"idempotent"`
}

func AgentRedemptionCodeBatchImport(c *gin.Context) {
	body, authenticated := authenticateAgentQuotaCreditRequest(c, service.AgentRedemptionCodeImportPath)
	if !authenticated {
		return
	}
	request, err := decodeAgentRedemptionCodeBatchImportRequest(body)
	if err != nil {
		writeAgentRedemptionCodeBatchError(c, http.StatusBadRequest, "invalid_request", "", err.Error())
		return
	}
	digest := sha256.Sum256(body)
	result, err := model.ImportAgentRedemptionCodeBatch(model.AgentRedemptionCodeBatchImportInput{
		BizKey: request.BizKey, Name: request.Name, Keys: request.Keys,
		QuotaAmount:         strings.TrimSpace(string(request.QuotaAmount)),
		ActivationExpiresAt: request.ActivationExpiresAt, CreditTTLSeconds: request.CreditTTLSeconds,
		PayloadHash: hex.EncodeToString(digest[:]),
	})
	if err != nil {
		writeAgentRedemptionCodeBatchModelError(c, request.BizKey, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": agentRedemptionCodeBatchResponseFromResult(result)})
}

func GetAgentRedemptionCodeBatch(c *gin.Context) {
	body, authenticated := authenticateAgentQuotaCreditRequest(c, service.AgentRedemptionCodeImportPath+"/"+c.Param("biz_key"))
	if !authenticated {
		return
	}
	if len(body) != 0 {
		writeAgentRedemptionCodeBatchError(c, http.StatusBadRequest, "invalid_request", c.Param("biz_key"), "GET requests must have an empty body")
		return
	}
	result, err := model.GetAgentRedemptionCodeBatch(c.Param("biz_key"))
	if err != nil {
		writeAgentRedemptionCodeBatchModelError(c, c.Param("biz_key"), err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": agentRedemptionCodeBatchResponseFromResult(result)})
}

func decodeAgentRedemptionCodeBatchImportRequest(body []byte) (agentRedemptionCodeBatchImportRequest, error) {
	var fields map[string]json.RawMessage
	if len(body) == 0 || common.Unmarshal(body, &fields) != nil || fields == nil || len(fields) != 6 {
		return agentRedemptionCodeBatchImportRequest{}, errors.New("request body must contain exactly the documented fields")
	}
	for name := range fields {
		switch name {
		case "biz_key", "name", "keys", "quota_amount", "activation_expires_at", "credit_ttl_seconds":
		default:
			return agentRedemptionCodeBatchImportRequest{}, errors.New("request body contains an unknown field")
		}
	}
	request := agentRedemptionCodeBatchImportRequest{}
	if err := common.Unmarshal(body, &request); err != nil || common.GetJsonType(request.QuotaAmount) != "number" {
		return agentRedemptionCodeBatchImportRequest{}, errors.New("request fields have invalid JSON types")
	}
	return request, nil
}

func agentRedemptionCodeBatchResponseFromResult(result *model.AgentRedemptionCodeBatchResult) agentRedemptionCodeBatchResponse {
	return agentRedemptionCodeBatchResponse{
		BizKey: result.BizKey, Name: result.Name, CodeCount: result.CodeCount,
		QuotaAmount: result.QuotaAmount, QuotaPerUnit: result.QuotaPerUnit,
		QuotaPerCode: result.QuotaPerCode, ActivationExpiresAt: result.ActivationExpiresAt,
		CreditTTLSeconds: result.CreditTTLSeconds, ImportedAt: result.ImportedAt,
		Idempotent: result.Idempotent,
	}
}

func writeAgentRedemptionCodeBatchModelError(c *gin.Context, bizKey string, err error) {
	var validation *model.AgentQuotaCreditValidationError
	switch {
	case errors.As(err, &validation):
		writeAgentRedemptionCodeBatchError(c, http.StatusUnprocessableEntity, validation.Code, bizKey, validation.Message)
	case errors.Is(err, model.ErrAgentRedemptionCodeBatchIdempotencyConflict):
		writeAgentRedemptionCodeBatchError(c, http.StatusConflict, "idempotency_conflict", bizKey, "biz_key belongs to a different import payload")
	case errors.Is(err, model.ErrAgentRedemptionCodeCollision):
		writeAgentRedemptionCodeBatchError(c, http.StatusConflict, "code_conflict", bizKey, "one or more redemption codes already exist")
	case errors.Is(err, model.ErrAgentRedemptionCodeBatchNotFound):
		writeAgentRedemptionCodeBatchError(c, http.StatusNotFound, "not_found", bizKey, "redemption code batch was not found")
	default:
		writeAgentRedemptionCodeBatchError(c, http.StatusServiceUnavailable, "temporarily_unavailable", bizKey, "redemption code batch is unavailable")
	}
}

func writeAgentRedemptionCodeBatchError(c *gin.Context, status int, code, bizKey, message string) {
	c.JSON(status, gin.H{"success": false, "error": gin.H{"code": code, "biz_key": bizKey}, "message": message})
}
