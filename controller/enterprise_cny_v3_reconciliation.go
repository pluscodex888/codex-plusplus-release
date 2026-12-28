package controller

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const (
	enterpriseCNYV3ReconciliationRequestLimit = 2048
	enterpriseCNYV3ApplyConfirmation          = "APPLY_ENTERPRISE_CNY_V3_CORRECTIONS"
)

type enterpriseCNYV3ReconciliationRequest struct {
	Mode         string `json:"mode"`
	Confirmation string `json:"confirmation,omitempty"`
}

type enterpriseCNYV3ReconciliationItemView struct {
	CorrectionID      string `json:"correction_id"`
	TransferID        string `json:"transfer_id"`
	EnterpriseID      string `json:"enterprise_id"`
	AnswerAccountID   string `json:"answer_account_id"`
	UserID            int    `json:"user_id"`
	DebitedCNYAmount  string `json:"debited_cny_amount"`
	LegacyRawQuota    string `json:"legacy_raw_quota"`
	CorrectedRawQuota string `json:"corrected_raw_quota"`
	CorrectionRaw     string `json:"correction_raw"`
	Status            string `json:"status"`
	ReasonCode        string `json:"reason_code,omitempty"`
}

type enterpriseCNYV3ReconciliationReportView struct {
	Mode                string                                  `json:"mode"`
	BatchStatus         string                                  `json:"batch_status"`
	ApplyAllowed        bool                                    `json:"apply_allowed"`
	GeneratedAt         string                                  `json:"generated_at"`
	LegacyLotCount      int                                     `json:"legacy_lot_count"`
	OverlayPendingCount int                                     `json:"overlay_pending_count"`
	Items               []enterpriseCNYV3ReconciliationItemView `json:"items"`
}

// AdminReconcileEnterpriseCNYV3 is an explicit root-only release operation.
// It is intentionally not wired into startup migrations or ordinary traffic.
func AdminReconcileEnterpriseCNYV3(c *gin.Context) {
	mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid reconciliation request"})
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, enterpriseCNYV3ReconciliationRequestLimit)
	body, err := io.ReadAll(c.Request.Body)
	if err != nil || len(body) == 0 || len(body) > enterpriseCNYV3ReconciliationRequestLimit {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid reconciliation request"})
		return
	}
	var request enterpriseCNYV3ReconciliationRequest
	if err := decodeEnterpriseCNYV3ReconciliationRequest(body, &request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid reconciliation request"})
		return
	}
	apply := request.Mode == "apply"
	if request.Mode != "dry_run" && !apply {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid reconciliation mode"})
		return
	}
	if (apply && request.Confirmation != enterpriseCNYV3ApplyConfirmation) ||
		(!apply && request.Confirmation != "") {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid reconciliation confirmation"})
		return
	}
	report, err := model.ReconcileEnterpriseCNYV3(apply)
	if err != nil {
		requestID := c.GetString(common.RequestIdKey)
		logger.LogError(c.Request.Context(), fmt.Sprintf("enterprise CNY v3 reconciliation failed request_id=%s mode=%s: %v", requestID, request.Mode, err))
		c.JSON(http.StatusInternalServerError, gin.H{"success": false,
			"message": common.MessageWithRequestId("enterprise CNY reconciliation failed", requestID)})
		return
	}
	recordManageAudit(c, "enterprise.cny_v3.reconciliation."+request.Mode, map[string]interface{}{
		"batch_status": report.BatchStatus, "apply_allowed": report.ApplyAllowed,
		"legacy_lot_count": report.LegacyLotCount, "overlay_pending_count": report.OverlayPendingCount,
		"correction_count": len(report.Items),
	})
	common.ApiSuccess(c, enterpriseCNYV3ReconciliationReportViewOf(report))
}

func decodeEnterpriseCNYV3ReconciliationRequest(body []byte, target *enterpriseCNYV3ReconciliationRequest) error {
	if target == nil {
		return fmt.Errorf("nil reconciliation request")
	}
	var object map[string]json.RawMessage
	if err := common.DecodeJsonStrict(body, &object); err != nil || len(object) < 1 || len(object) > 2 {
		return fmt.Errorf("invalid reconciliation object")
	}
	if _, ok := object["mode"]; !ok {
		return fmt.Errorf("missing reconciliation mode")
	}
	for key := range object {
		if key != "mode" && key != "confirmation" {
			return fmt.Errorf("unknown reconciliation field")
		}
	}
	return common.DecodeJsonStrict(body, target)
}

func enterpriseCNYV3ReconciliationReportViewOf(report *model.EnterpriseCNYV3ReconciliationReport) enterpriseCNYV3ReconciliationReportView {
	view := enterpriseCNYV3ReconciliationReportView{Items: []enterpriseCNYV3ReconciliationItemView{}}
	if report == nil {
		return view
	}
	view.Mode, view.BatchStatus, view.ApplyAllowed = report.Mode, report.BatchStatus, report.ApplyAllowed
	view.GeneratedAt = time.Unix(report.GeneratedAt, 0).UTC().Format(time.RFC3339)
	view.LegacyLotCount, view.OverlayPendingCount = report.LegacyLotCount, report.OverlayPendingCount
	for _, item := range report.Items {
		view.Items = append(view.Items, enterpriseCNYV3ReconciliationItemView{
			CorrectionID: item.CorrectionID, TransferID: item.TransferID, EnterpriseID: item.EnterpriseID,
			AnswerAccountID: item.AnswerAccountID, UserID: item.UserID,
			DebitedCNYAmount: strconv.FormatInt(item.DebitedCNYAmount, 10),
			LegacyRawQuota:   strconv.FormatInt(item.LegacyRawQuota, 10), CorrectedRawQuota: strconv.FormatInt(item.CorrectedRawQuota, 10),
			CorrectionRaw: strconv.FormatInt(item.CorrectionRaw, 10), Status: item.Status, ReasonCode: item.ReasonCode,
		})
	}
	return view
}
