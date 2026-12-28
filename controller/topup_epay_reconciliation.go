package controller

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const epayReconciliationRequestBodyLimit = 4 * 1024

type epayReconciliationRequest struct {
	TradeNo string `json:"trade_no"`
}

func AdminReconcileEpayTopUp(c *gin.Context) {
	mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		common.ApiError(c, service.ErrEpayReconciliationInvalidRequest)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, epayReconciliationRequestBodyLimit)
	body, err := io.ReadAll(c.Request.Body)
	if err != nil || len(body) == 0 || len(body) > epayReconciliationRequestBodyLimit {
		common.ApiError(c, service.ErrEpayReconciliationInvalidRequest)
		return
	}
	var request epayReconciliationRequest
	if err := decodeExactEpayReconciliationRequest(body, &request); err != nil ||
		request.TradeNo != strings.TrimSpace(request.TradeNo) ||
		!service.ValidEpayReconciliationTradeNo(request.TradeNo) {
		common.ApiError(c, service.ErrEpayReconciliationInvalidRequest)
		return
	}
	result, err := service.ReconcileEpayTopUp(
		c.Request.Context(), request.TradeNo, c.GetInt("id"), c.ClientIP(),
	)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func decodeExactEpayReconciliationRequest(body []byte, target *epayReconciliationRequest) error {
	var object map[string]json.RawMessage
	if target == nil {
		return service.ErrEpayReconciliationInvalidRequest
	}
	if err := common.DecodeJsonStrict(body, &object); err != nil || len(object) != 1 {
		return service.ErrEpayReconciliationInvalidRequest
	}
	if _, ok := object["trade_no"]; !ok {
		return service.ErrEpayReconciliationInvalidRequest
	}
	return common.DecodeJsonStrict(body, target)
}
