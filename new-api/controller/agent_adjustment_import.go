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

type agentAdjustmentImportRequest struct {
	PaymentProvider      string                                         `json:"payment_provider"`
	ProviderAccountScope string                                         `json:"provider_account_scope"`
	ProviderProfile      string                                         `json:"provider_profile"`
	ProviderReportID     string                                         `json:"provider_report_id"`
	Artifact             json.RawMessage                                `json:"artifact"`
	DeclaredLineCount    int                                            `json:"declared_line_count"`
	CurrencyTotals       []model.AgentPaymentAdjustmentImportTotalInput `json:"currency_totals"`
	Lines                []model.AgentPaymentAdjustmentImportLineInput  `json:"lines"`
}

func SubmitAgentAdjustmentImport(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, agentAccountingImportMaximumEnvelopeBytes)
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"success": false, "message": "adjustment import body is too large"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid adjustment import body"})
		return
	}
	request, err := decodeAgentAdjustmentImportRequest(body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid adjustment import body"})
		return
	}
	artifact, err := decodeAgentAccountingArtifact(request.Artifact)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid adjustment import artifact"})
		return
	}
	idempotencyValues := c.Request.Header.Values("Idempotency-Key")
	if len(idempotencyValues) != 1 || strings.TrimSpace(idempotencyValues[0]) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "exactly one Idempotency-Key header is required"})
		return
	}
	report, err := model.SubmitAgentPaymentAdjustmentImport(model.AgentPaymentAdjustmentImportSubmission{
		PaymentProvider: request.PaymentProvider, ProviderAccountScope: request.ProviderAccountScope,
		ProviderProfile: request.ProviderProfile, ProviderReportID: request.ProviderReportID,
		Artifact: artifact, DeclaredLineCount: request.DeclaredLineCount,
		CurrencyTotals: request.CurrencyTotals, Lines: request.Lines,
		SubmittedBy: agentAccountingActor(c), IdempotencyKey: idempotencyValues[0],
		Audit: agentFinancialAuditContext(c),
	})
	if err != nil {
		writeAgentAccountingAdminError(c, err)
		return
	}
	recordManageAudit(c, "agent.adjustment_import.submit", map[string]interface{}{
		"report_id": report.ID, "provider": report.PaymentProvider,
		"content_sha256": report.ContentSHA256, "provider_report_hash": report.OriginalFileSHA256,
	})
	common.ApiSuccess(c, report)
}

func ApproveAgentAdjustmentImport(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1)
	body, bodyErr := io.ReadAll(c.Request.Body)
	if bodyErr != nil || len(body) != 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "adjustment import approval requires an empty body"})
		return
	}
	id, ok := parseAgentAdjustmentImportID(c)
	if !ok {
		return
	}
	detail, err := model.ApproveAgentPaymentAdjustmentImportWithAudit(
		id, agentAccountingActor(c), agentFinancialAuditContext(c),
	)
	if err != nil {
		writeAgentAccountingAdminError(c, err)
		return
	}
	recordManageAudit(c, "agent.adjustment_import.approve", map[string]interface{}{
		"report_id": detail.Report.ID, "provider": detail.Report.PaymentProvider,
		"content_sha256": detail.Report.ContentSHA256, "provider_report_hash": detail.Report.OriginalFileSHA256,
	})
	common.ApiSuccess(c, detail)
}

func ListAgentAdjustmentImports(c *gin.Context) {
	query := c.Request.URL.Query()
	for key, values := range query {
		if (key != "payment_provider" && key != "before_id" && key != "limit") || len(values) != 1 {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid adjustment import query"})
			return
		}
	}
	limit := 50
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 || strconv.Itoa(parsed) != raw {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid adjustment import limit"})
			return
		}
		limit = parsed
	}
	var beforeID int64
	if raw := strings.TrimSpace(c.Query("before_id")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed <= 0 || strconv.FormatInt(parsed, 10) != raw {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid adjustment import cursor"})
			return
		}
		beforeID = parsed
	}
	reports, err := model.ListAgentPaymentAdjustmentImports(c.Query("payment_provider"), beforeID, limit)
	if err != nil {
		writeAgentAccountingAdminError(c, err)
		return
	}
	common.ApiSuccess(c, reports)
}

func GetAgentAdjustmentImport(c *gin.Context) {
	if c.Request.URL.RawQuery != "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "adjustment import detail does not accept query parameters"})
		return
	}
	id, ok := parseAgentAdjustmentImportID(c)
	if !ok {
		return
	}
	detail, err := model.GetAgentPaymentAdjustmentImport(id)
	if err != nil {
		writeAgentAccountingAdminError(c, err)
		return
	}
	common.ApiSuccess(c, detail)
}

func decodeAgentAdjustmentImportRequest(body []byte) (agentAdjustmentImportRequest, error) {
	if len(body) == 0 || common.ValidateJSONNoDuplicateObjectKeys(body) != nil {
		return agentAdjustmentImportRequest{}, errors.New("adjustment import body is invalid")
	}
	var fields map[string]json.RawMessage
	if err := common.Unmarshal(body, &fields); err != nil || fields == nil {
		return agentAdjustmentImportRequest{}, errors.New("adjustment import body must be an object")
	}
	allowed := map[string]struct{}{
		"payment_provider": {}, "provider_account_scope": {}, "provider_profile": {},
		"provider_report_id": {}, "artifact": {}, "declared_line_count": {},
		"currency_totals": {}, "lines": {},
	}
	if len(fields) != len(allowed) {
		return agentAdjustmentImportRequest{}, errors.New("adjustment import body fields are invalid")
	}
	for name := range fields {
		if _, ok := allowed[name]; !ok {
			return agentAdjustmentImportRequest{}, errors.New("adjustment import body contains an unknown field")
		}
	}
	var rawTotals []map[string]json.RawMessage
	if err := common.Unmarshal(fields["currency_totals"], &rawTotals); err != nil || len(rawTotals) < 1 || len(rawTotals) > 64 {
		return agentAdjustmentImportRequest{}, errors.New("adjustment import currency totals are invalid")
	}
	totalFields := map[string]struct{}{
		"currency": {}, "line_count": {}, "provider_gross_effect": {},
		"provider_fee_effect": {}, "provider_net_effect": {},
	}
	for _, total := range rawTotals {
		if len(total) != len(totalFields) {
			return agentAdjustmentImportRequest{}, errors.New("adjustment import currency total fields are invalid")
		}
		for name := range total {
			if _, ok := totalFields[name]; !ok {
				return agentAdjustmentImportRequest{}, errors.New("adjustment import currency total contains an unknown field")
			}
		}
	}
	var rawLines []map[string]json.RawMessage
	if err := common.Unmarshal(fields["lines"], &rawLines); err != nil || len(rawLines) < 1 || len(rawLines) > model.AgentAdjustmentImportMaximumLines {
		return agentAdjustmentImportRequest{}, errors.New("adjustment import lines are invalid")
	}
	lineFields := map[string]struct{}{
		"row_locator": {}, "artifact_offset": {}, "artifact_length": {},
		"source_order_id": {}, "provider_payment_reference": {},
		"provider_object_type": {}, "provider_object_id": {}, "provider_artifact_type": {},
		"provider_artifact_id": {}, "provider_lifecycle": {}, "adjustment_state_version": {},
		"reinstates_provider_artifact_id": {}, "provider_effect_category": {},
		"provider_gross_effect": {}, "provider_fee_effect": {}, "provider_net_effect": {},
		"currency": {}, "adjusted_at": {}, "fee_evidence_reference": {},
	}
	for _, line := range rawLines {
		if len(line) != len(lineFields) {
			return agentAdjustmentImportRequest{}, errors.New("adjustment import line fields are invalid")
		}
		for name := range line {
			if _, ok := lineFields[name]; !ok {
				return agentAdjustmentImportRequest{}, errors.New("adjustment import line contains an unknown field")
			}
		}
	}
	var request agentAdjustmentImportRequest
	if err := common.Unmarshal(body, &request); err != nil || request.DeclaredLineCount != len(rawLines) {
		return agentAdjustmentImportRequest{}, errors.New("adjustment import fields have invalid JSON types or counts")
	}
	return request, nil
}

func parseAgentAdjustmentImportID(c *gin.Context) (int64, bool) {
	raw := c.Param("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != raw {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid adjustment import id"})
		return 0, false
	}
	return id, true
}
