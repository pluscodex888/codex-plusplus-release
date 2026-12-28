package controller

import (
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// All operations use signed POSTs, including queries, so account identifiers
// and request IDs are not exposed in proxy URL/access logs.
func GameVouchers(c *gin.Context) {
	config, err := service.LoadGameVoucherAuthConfig()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "code": "unavailable"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, 8193))
	if err != nil || len(body) > 8192 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "code": "invalid_request"})
		return
	}
	if err = service.VerifyGameVoucherRequest(c.Request, body, config, time.Now()); err != nil {
		status, code := http.StatusServiceUnavailable, "unavailable"
		if errors.Is(err, service.ErrGameVoucherAuth) {
			status, code = http.StatusUnauthorized, "unauthorized"
		}
		c.JSON(status, gin.H{"success": false, "code": code})
		return
	}
	var data any
	switch c.Param("action") {
	case "reserve", "cancel":
		var req model.GameVoucherReserveRequest
		if err = common.Unmarshal(body, &req); err == nil {
			if c.Param("action") == "reserve" {
				data, err = model.ReserveGameVouchers(config.AppID, req, time.Now())
			} else {
				data, err = model.CancelGameVouchers(config.AppID, req, time.Now())
			}
		} else {
			err = model.ErrGameVoucherInput
		}
	case "settle":
		var req model.GameVoucherSettleRequest
		if err = common.Unmarshal(body, &req); err == nil {
			data, err = model.SettleGameVouchers(config.AppID, req, time.Now())
		} else {
			err = model.ErrGameVoucherInput
		}
	case "query-hold", "query-round", "balance":
		var req struct {
			UserID    int    `json:"user_id"`
			RequestID string `json:"request_id"`
			RoundID   string `json:"round_id"`
		}
		if err = common.Unmarshal(body, &req); err == nil {
			if c.Param("action") == "balance" {
				data, err = model.GetGameVoucherBalance(config.AppID, req.UserID, time.Now())
			} else if c.Param("action") == "query-hold" {
				data, err = model.GetGameVoucherHold(config.AppID, req.UserID, req.RequestID)
			} else {
				data, err = model.GetGameVoucherRound(config.AppID, req.UserID, req.RoundID)
			}
		} else {
			err = model.ErrGameVoucherInput
		}
	default:
		c.JSON(http.StatusNotFound, gin.H{"success": false, "code": "unknown_action"})
		return
	}
	if err == nil {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
		return
	}
	status, code := http.StatusServiceUnavailable, "unknown_result"
	switch {
	case errors.Is(err, model.ErrGameVoucherInput):
		status, code = http.StatusBadRequest, "invalid_request"
	case errors.Is(err, model.ErrVoucherBalance):
		status, code = http.StatusConflict, "insufficient_vouchers"
	case errors.Is(err, model.ErrGameVoucherConflict):
		status, code = http.StatusConflict, "idempotency_conflict"
	case errors.Is(err, model.ErrGameVoucherClosed):
		status, code = http.StatusConflict, "closed"
	case errors.Is(err, gorm.ErrRecordNotFound):
		status, code = http.StatusNotFound, "not_found"
	}
	// A DB/commit timeout is an unknown result, never a confirmed failure or a
	// reason to invent a new business request ID. Caller queries/cancels it.
	c.JSON(status, gin.H{"success": false, "code": code})
}
