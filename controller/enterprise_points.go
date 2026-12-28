package controller

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func EnterpriseGetPointsWallet(c *gin.Context) {
	_, requestID, ok := readEnterpriseSignedBody(c, true)
	if !ok {
		return
	}
	wallet, err := model.GetEnterprisePointsWallet(c.Param("enterprise_id"))
	if err != nil {
		enterpriseReply(c, 404, requestID, "ENTERPRISE_NOT_FOUND", "enterprise wallet not found", nil)
		return
	}
	enterpriseReply(c, 200, requestID, "OK", "", map[string]any{"wallet": wallet, "points_version": model.EnterprisePointsVersion, "expires_at": nil})
}

func EnterpriseGetPointsLedger(c *gin.Context) {
	_, requestID, ok := readEnterpriseSignedBody(c, true)
	if !ok {
		return
	}
	rows, err := model.ListEnterprisePointsTransactions(c.Param("enterprise_id"))
	if err != nil {
		enterpriseReply(c, 503, requestID, "DEPENDENCY_UNAVAILABLE", "points ledger unavailable", nil)
		return
	}
	enterpriseReply(c, 200, requestID, "OK", "", map[string]any{"items": rows})
}

func EnterpriseAllocatePoints(c *gin.Context) {
	body, requestID, ok := readEnterpriseSignedBody(c, true)
	if !ok {
		return
	}
	key, valid := requireEnterpriseIdempotencyKey(c)
	if !valid {
		enterpriseReply(c, 400, requestID, "IDEMPOTENCY_KEY_REQUIRED", "idempotency key required", nil)
		return
	}
	var input struct {
		EnterpriseID    string `json:"enterprise_id"`
		AnswerAccountID string `json:"answer_account_id"`
		ActorAccountID  string `json:"actor_account_id"`
		Points          string `json:"points"`
	}
	if err := common.DecodeJsonStrict(body, &input); err != nil {
		enterpriseReply(c, 400, requestID, "INVALID_ARGUMENT", "invalid allocation", nil)
		return
	}
	points, err := parsePositiveInt64String(input.Points)
	if err != nil {
		enterpriseReply(c, 400, requestID, "INVALID_ARGUMENT", "points must be a positive integer string", nil)
		return
	}
	// The enterprise service authenticates the owner and holds its membership
	// transaction through this call. The relay also checks the signed recipient
	// against its enterprise membership projection in the money transaction.
	source := "allocation:" + enterpriseRequestDigest([]byte(c.GetHeader("X-App-Id")+"\n"+input.EnterpriseID+"\n"+key))
	result, err := model.TransferEnterprisePoints(model.EnterprisePointsTransferCommand{EnterpriseID: input.EnterpriseID, AnswerAccountID: input.AnswerAccountID, ActorAccountID: input.ActorAccountID, Points: points, SourceKey: source, RequestDigest: enterpriseRequestDigest(body)})
	if err != nil {
		status, code := http.StatusServiceUnavailable, "DEPENDENCY_UNAVAILABLE"
		switch {
		case errors.Is(err, model.ErrEnterpriseConflict):
			status, code = 409, "IDEMPOTENCY_CONFLICT"
		case errors.Is(err, model.ErrEnterpriseInsufficient):
			status, code = 422, "ENTERPRISE_POINTS_INSUFFICIENT"
		case errors.Is(err, model.ErrEnterpriseEmployeeAbsent):
			status, code = 422, "ENTERPRISE_MEMBER_NOT_LINKED"
		case errors.Is(err, model.ErrEnterpriseInvariant):
			status, code = 400, "INVALID_ARGUMENT"
		}
		enterpriseReply(c, status, requestID, code, code, nil)
		return
	}
	enterpriseReply(c, 200, requestID, "OK", "", result)
}
