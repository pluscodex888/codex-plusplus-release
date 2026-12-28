package controller

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type agentProviderStatementRequest struct {
	Period             string                                      `json:"period"`
	PaymentProvider    string                                      `json:"payment_provider"`
	ProviderReportID   string                                      `json:"provider_report_id"`
	ProviderReportHash string                                      `json:"provider_report_hash"`
	SuccessCount       int64                                       `json:"success_count"`
	RefundCount        int64                                       `json:"refund_count"`
	DisputeCount       int64                                       `json:"dispute_count"`
	CurrencyTotals     []model.AgentProviderStatementCurrencyTotal `json:"currency_totals"`
}

func SubmitAgentProviderStatement(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128*1024)
	var request agentProviderStatementRequest
	if err := c.ShouldBindJSON(&request); err != nil || len(request.CurrencyTotals) > 64 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid provider statement"})
		return
	}
	statement, err := model.SubmitAgentPaymentProviderStatementForPeriod(model.AgentPaymentProviderStatementSubmission{
		Period: request.Period, PaymentProvider: request.PaymentProvider,
		ProviderReportID: request.ProviderReportID, ProviderReportHash: request.ProviderReportHash,
		SuccessCount: request.SuccessCount, RefundCount: request.RefundCount, DisputeCount: request.DisputeCount,
		CurrencyTotals: request.CurrencyTotals, SubmittedBy: agentAccountingActor(c),
	}, agentFinancialAuditContext(c))
	if err != nil {
		writeAgentAccountingAdminError(c, err)
		return
	}
	recordManageAudit(c, "agent.provider_statement.submit", map[string]interface{}{
		"statement_id": statement.ID, "period": statement.Period, "provider": statement.PaymentProvider,
		"content_sha256": statement.ContentSHA256, "provider_report_hash": statement.ProviderReportHash,
	})
	common.ApiSuccess(c, statement)
}

func ApproveAgentProviderStatement(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid provider statement id"})
		return
	}
	statement, err := model.ApproveAgentPaymentProviderStatement(id, agentAccountingActor(c), agentFinancialAuditContext(c))
	if err != nil {
		writeAgentAccountingAdminError(c, err)
		return
	}
	recordManageAudit(c, "agent.provider_statement.approve", map[string]interface{}{
		"statement_id": statement.ID, "period": statement.Period, "provider": statement.PaymentProvider,
		"content_sha256": statement.ContentSHA256, "provider_report_hash": statement.ProviderReportHash,
	})
	common.ApiSuccess(c, statement)
}

func ListAgentProviderStatements(c *gin.Context) {
	statements, err := model.ListAgentPaymentProviderStatements(c.Query("period"))
	if err != nil {
		writeAgentAccountingAdminError(c, err)
		return
	}
	common.ApiSuccess(c, statements)
}

func agentAccountingActor(c *gin.Context) string {
	return fmt.Sprintf("relay-root:%d", c.GetInt("id"))
}

func agentFinancialAuditContext(c *gin.Context) model.AgentFinancialAuditContext {
	return model.AgentFinancialAuditContext{
		RequestID:  c.GetString(common.RequestIdKey),
		ClientIP:   c.ClientIP(),
		AuthMethod: auditAuthMethod(c),
	}
}

func writeAgentAccountingAdminError(c *gin.Context, err error) {
	switch {
	case model.IsAgentAccountingValidationError(err):
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": sanitizedAgentAccountingError(err)})
	case errors.Is(err, model.ErrAgentPaymentPeriodConflict),
		errors.Is(err, model.ErrAgentSettlementImportConflict),
		errors.Is(err, model.ErrAgentAdjustmentImportConflict),
		errors.Is(err, model.ErrAgentPaymentEvidenceConflict),
		errors.Is(err, model.ErrAgentPaymentReconciliationLeaseLost),
		errors.Is(err, model.ErrPaymentCompletionConflict):
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": sanitizedAgentAccountingError(err)})
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "not found"})
	default:
		requestID := c.GetString(common.RequestIdKey)
		logger.LogError(c.Request.Context(), fmt.Sprintf("agent accounting request failed request_id=%s: %v", requestID, err))
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": common.MessageWithRequestId("internal server error", requestID),
		})
	}
}

func sanitizedAgentAccountingError(err error) string {
	message := strings.Join(strings.Fields(err.Error()), " ")
	if len(message) > 256 {
		message = message[:256]
	}
	return message
}
