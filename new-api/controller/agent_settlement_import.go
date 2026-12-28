package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

type agentSettlementImportRequest struct {
	Period               string                                        `json:"period"`
	PaymentProvider      string                                        `json:"payment_provider"`
	ProviderAccountScope string                                        `json:"provider_account_scope"`
	ProviderProfile      string                                        `json:"provider_profile"`
	ProviderReportID     string                                        `json:"provider_report_id"`
	Artifact             json.RawMessage                               `json:"artifact"`
	Lines                []model.AgentPaymentSettlementImportLineInput `json:"lines"`
}

func SubmitAgentSettlementImport(c *gin.Context) {
	body, err := readAgentSettlementImportBody(c)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"success": false, "message": "settlement import body is too large"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid settlement import body"})
		return
	}
	request, err := decodeAgentSettlementImportRequest(body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid settlement import body"})
		return
	}
	artifact, err := decodeAgentAccountingArtifact(request.Artifact)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid settlement import artifact"})
		return
	}
	idempotencyValues := c.Request.Header.Values("Idempotency-Key")
	if len(idempotencyValues) != 1 || strings.TrimSpace(idempotencyValues[0]) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "exactly one Idempotency-Key header is required"})
		return
	}
	batch, err := model.SubmitAgentPaymentSettlementImport(model.AgentPaymentSettlementImportSubmission{
		Period: request.Period, PaymentProvider: request.PaymentProvider,
		ProviderAccountScope: request.ProviderAccountScope, ProviderProfile: request.ProviderProfile,
		ProviderReportID: request.ProviderReportID, Artifact: artifact,
		Lines: request.Lines, SubmittedBy: agentAccountingActor(c),
		IdempotencyKey: idempotencyValues[0],
		Audit:          agentFinancialAuditContext(c),
	})
	if err != nil {
		writeAgentAccountingAdminError(c, err)
		return
	}
	recordManageAudit(c, "agent.settlement_import.submit", map[string]interface{}{
		"batch_id": batch.ID, "period": batch.Period, "provider": batch.PaymentProvider,
		"content_sha256": batch.ContentSHA256, "provider_report_hash": batch.ProviderReportHash,
	})
	common.ApiSuccess(c, batch)
}

func ApproveAgentSettlementImport(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1)
	body, bodyErr := io.ReadAll(c.Request.Body)
	if bodyErr != nil || len(body) != 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "settlement import approval requires an empty body"})
		return
	}
	id, ok := parseAgentSettlementImportID(c)
	if !ok {
		return
	}
	detail, err := model.ApproveAgentPaymentSettlementImportWithAudit(
		id, agentAccountingActor(c), agentFinancialAuditContext(c),
	)
	if err != nil {
		writeAgentAccountingAdminError(c, err)
		return
	}
	recordManageAudit(c, "agent.settlement_import.approve", map[string]interface{}{
		"batch_id": detail.Batch.ID, "period": detail.Batch.Period, "provider": detail.Batch.PaymentProvider,
		"content_sha256": detail.Batch.ContentSHA256, "provider_report_hash": detail.Batch.ProviderReportHash,
	})
	common.ApiSuccess(c, detail)
}

func ListAgentSettlementImports(c *gin.Context) {
	query := c.Request.URL.Query()
	for key, values := range query {
		if (key != "period" && key != "payment_provider" && key != "before_id" && key != "limit") || len(values) != 1 {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid settlement import query"})
			return
		}
	}
	limit := 50
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 || strconv.Itoa(parsed) != raw {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid settlement import limit"})
			return
		}
		limit = parsed
	}
	var beforeID int64
	if raw := strings.TrimSpace(c.Query("before_id")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed <= 0 || strconv.FormatInt(parsed, 10) != raw {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid settlement import cursor"})
			return
		}
		beforeID = parsed
	}
	batches, err := model.ListAgentPaymentSettlementImports(c.Query("period"), c.Query("payment_provider"), beforeID, limit)
	if err != nil {
		writeAgentAccountingAdminError(c, err)
		return
	}
	common.ApiSuccess(c, batches)
}

func GetAgentSettlementImport(c *gin.Context) {
	if c.Request.URL.RawQuery != "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "settlement import detail does not accept query parameters"})
		return
	}
	id, ok := parseAgentSettlementImportID(c)
	if !ok {
		return
	}
	detail, err := model.GetAgentPaymentSettlementImport(id)
	if err != nil {
		writeAgentAccountingAdminError(c, err)
		return
	}
	common.ApiSuccess(c, detail)
}

func readAgentSettlementImportBody(c *gin.Context) ([]byte, error) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, agentAccountingImportMaximumEnvelopeBytes)
	return io.ReadAll(c.Request.Body)
}

func decodeAgentSettlementImportRequest(body []byte) (agentSettlementImportRequest, error) {
	var fields map[string]json.RawMessage
	if len(body) == 0 || common.ValidateJSONNoDuplicateObjectKeys(body) != nil ||
		common.Unmarshal(body, &fields) != nil || fields == nil {
		return agentSettlementImportRequest{}, errors.New("settlement import body must be a JSON object")
	}
	allowed := map[string]struct{}{
		"period": {}, "payment_provider": {}, "provider_account_scope": {}, "provider_profile": {},
		"provider_report_id": {}, "artifact": {}, "lines": {},
	}
	if len(fields) != len(allowed) {
		return agentSettlementImportRequest{}, errors.New("settlement import body fields are invalid")
	}
	for name := range fields {
		if _, ok := allowed[name]; !ok {
			return agentSettlementImportRequest{}, errors.New("settlement import body contains an unknown field")
		}
	}
	var rawLines []map[string]json.RawMessage
	if err := common.Unmarshal(fields["lines"], &rawLines); err != nil || len(rawLines) == 0 || len(rawLines) > model.AgentSettlementImportMaximumLines {
		return agentSettlementImportRequest{}, errors.New("settlement import lines are invalid")
	}
	lineFields := map[string]struct{}{
		"row_locator": {}, "artifact_offset": {}, "artifact_length": {},
		"source_order_id": {}, "provider_payment_reference": {}, "gross_amount": {},
		"channel_fee_amount": {}, "net_amount": {}, "currency": {}, "fee_evidence_reference": {},
	}
	for _, line := range rawLines {
		if len(line) != len(lineFields) {
			return agentSettlementImportRequest{}, errors.New("settlement import line fields are invalid")
		}
		for name := range line {
			if _, ok := lineFields[name]; !ok {
				return agentSettlementImportRequest{}, errors.New("settlement import line contains an unknown field")
			}
		}
	}
	var request agentSettlementImportRequest
	if err := common.Unmarshal(body, &request); err != nil {
		return agentSettlementImportRequest{}, errors.New("settlement import fields have invalid JSON types")
	}
	return request, nil
}

func parseAgentSettlementImportID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != c.Param("id") {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid settlement import id"})
		return 0, false
	}
	return id, true
}
