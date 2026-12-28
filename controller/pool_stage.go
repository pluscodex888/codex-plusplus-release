package controller

import (
	"errors"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Both endpoints authenticate a domain-separated HMAC assertion using the
// separately configured POOL_ROUTING_STAGE_KEY. Ordinary user/admin API keys
// are insufficient, and no proposal can create its own billing request row.
func PostPoolStageProposal(c *gin.Context)          { poolStageRPC(c, false) }
func PostPoolStageReceipt(c *gin.Context)           { poolStageRPC(c, true) }
func PostPoolStageReceiptRecovery(c *gin.Context)   { poolStageRPCMode(c, true, true) }
func PostPoolStageReceiptCorrection(c *gin.Context) { poolStageCorrectionRPC(c) }

func poolStageCorrectionRPC(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 20<<10)
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "pool_stage_request_invalid"})
		return
	}
	var request struct {
		Assertion string `json:"assertion"`
	}
	if common.DecodeJsonStrict(raw, &request) != nil || request.Assertion == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "pool_stage_request_invalid"})
		return
	}
	state, err := service.CorrectUncommittedPoolBillingReceipt(request.Assertion)
	if err != nil {
		writePoolStageRPCError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"accepted": true, "state": state})
}

func poolStageRPC(c *gin.Context, receipt bool) {
	poolStageRPCMode(c, receipt, false)
}

func poolStageRPCMode(c *gin.Context, receipt, recovery bool) {
	c.Header("Cache-Control", "no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 20<<10)
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "pool_stage_request_invalid"})
		return
	}
	var request struct {
		Assertion string `json:"assertion"`
	}
	if common.DecodeJsonStrict(raw, &request) != nil || request.Assertion == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "pool_stage_request_invalid"})
		return
	}
	var result string
	if recovery {
		result, err = service.RecoverPoolBillingReceipt(request.Assertion)
	} else if receipt {
		result, err = service.AcceptPoolBillingReceipt(request.Assertion)
	} else {
		result, err = service.ProposePoolBillingStage(request.Assertion)
	}
	if err != nil {
		writePoolStageRPCError(c, err)
		return
	}
	if receipt {
		c.JSON(http.StatusOK, gin.H{"accepted": true, "state": result})
		return
	}
	c.JSON(http.StatusOK, gin.H{"grant": result})
}

func writePoolStageRPCError(c *gin.Context, err error) {
	if errors.Is(err, model.ErrUserQuotaInsufficient) {
		c.JSON(http.StatusForbidden, gin.H{"error": "insufficient_user_quota"})
		return
	}
	if errors.Is(err, service.ErrPoolStageReceiptUsagePending) {
		// Stored terminal evidence is not settled money. Keep a non-success
		// status and explicit refusal so CPA cannot publish an unpaid success.
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "pool_stage_receipt_usage_pending", "state": "settlement_pending", "accepted": false})
		return
	}
	status := http.StatusUnprocessableEntity
	if err.Error() == "pool_stage_assertion_invalid" {
		status = http.StatusUnauthorized
	}
	if errors.Is(err, service.ErrPoolStageNotReady) {
		status = http.StatusServiceUnavailable
	}
	if errors.Is(err, model.ErrPoolStageConflict) || errors.Is(err, model.ErrPoolStageInactive) {
		status = http.StatusConflict
	}
	// Internal DB errors may contain SQL or identity details; never echo them.
	code := "pool_stage_rejected"
	if status == http.StatusConflict {
		code = "pool_stage_conflict"
	}
	if status == http.StatusUnauthorized {
		code = "pool_stage_unauthorized"
	}
	if status == http.StatusServiceUnavailable {
		code = "pool_stage_disabled"
	}
	if status == http.StatusUnprocessableEntity {
		if errors.Is(err, model.ErrPoolStageUnavailable) {
			code = "pool_stage_funding_unavailable"
		} else {
			// Preserve exact public policy refusals, never arbitrary prefixes or
			// wrapped database details. This changes diagnostics, not admission.
			switch err.Error() {
			case "pool_stage_original_token_model_forbidden", "pool_stage_token_model_forbidden",
				"pool_stage_fallback_disabled", "pool_stage_cross_pool_suspended",
				"pool_stage_price_revision_changed", "pool_stage_billing_model_mapping_unproven",
				"pool_stage_user_unavailable", "pool_stage_token_unavailable",
				"pool_stage_pricing_mode_not_supported", "pool_stage_invalid_group_ratio":
				code = err.Error()
			}
		}
	}
	if errors.Is(err, model.ErrWalletMemberRateLimit) {
		status = http.StatusTooManyRequests
		code = "membership_free_rate_limit"
		c.Header("Retry-After", "60")
	}
	c.JSON(status, gin.H{"error": code})
}
