package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func readReportSuccessorTx(tx *gorm.DB, grant model.TeamGrant, run model.TeamRun, task model.TeamTask, current bool) (*model.TeamReportCorrectionSuccessor, error) {
	if grant.ReportCorrectionSuccessorID == "" {
		return nil, nil
	}
	var row model.TeamReportCorrectionSuccessor
	if grant.ReportCorrectionID == "" || grant.TransportRecoveryID != "" || grant.FlowCheckID != "" || grant.VisualBindingDigest != "" || tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND grant_id = ? AND correction_id = ?", grant.ReportCorrectionSuccessorID, grant.ID, grant.ReportCorrectionID).First(&row).Error != nil || row.RunID != run.ID || row.TaskID != task.ID || row.OwnerKey != run.OwnerKey || row.ClientInstanceID != run.ClientInstanceID || row.RunVersion != run.Version || row.WorkerEpoch != run.WorkerEpoch || row.TaskRevision != task.Version || row.State != "active" && row.State != "consumed" || row.ActivatedAt <= 0 || !teamSHA256Digest(row.NewClientCanonicalDigest) || row.Deadline != grant.ExpiresAt || current && row.Deadline <= time.Now().Unix() {
		return nil, reportSuccessorDenied()
	}
	var original model.TeamGrant
	var consumption model.TeamReportCorrectionConsumption
	// Read the original authority by identity. Neither a missing row nor an
	// explicit revocation can be replaced by the successor's execution history.
	originalErr := tx.Where("id = ?", row.OriginalGrantID).First(&original).Error
	if originalErr != nil || original.RunID != run.ID || original.TaskID != task.ID || original.ReportCorrectionID != row.CorrectionID || original.State != "active" || original.RunVersion != run.Version || original.WorkerEpoch != run.WorkerEpoch {
		return nil, reportSuccessorDenied()
	}
	if tx.Where("id = ?", row.CorrectionID).First(&consumption).Error != nil || consumption.ModelStepID != row.OriginalModelStepID {
		return nil, reportSuccessorDenied()
	}
	return &row, nil
}

func validateReportSuccessorReservation(tx *gorm.DB, a *TeamRoleRelayAuthorization, grant model.TeamGrant, run model.TeamRun, task model.TeamTask) error {
	row, err := readReportSuccessorTx(tx, grant, run, task, true)
	if err != nil {
		return err
	}
	if row == nil || a.ReportSuccessor == nil || row.ID != a.ReportSuccessor.ID || row.State != "active" || row.FirstModelStepID != "" || row.NewRequestKey != a.Metadata.ModelStepIdempotencyKey || row.NewClientCanonicalDigest != a.clientCanonicalDigest || row.BundleDigest != a.Bundle.Digest || run.StartedModelSteps != row.RunStartedModelSteps || task.StartedModelSteps != row.TaskStartedModelSteps {
		return reportSuccessorDenied()
	}
	return nil
}

func consumeReportSuccessorTx(tx *gorm.DB, a *TeamRoleRelayAuthorization, stepID string) error {
	r := a.ReportSuccessor
	if r == nil {
		return reportSuccessorDenied()
	}
	changed := tx.Model(&model.TeamReportCorrectionSuccessor{}).Where("id = ? AND grant_id = ? AND state = ? AND first_model_step_id = ? AND new_request_key = ? AND new_client_canonical_digest = ?", r.ID, a.Metadata.GrantID, "active", "", a.Metadata.ModelStepIdempotencyKey, a.clientCanonicalDigest).Updates(map[string]any{"state": "consumed", "first_model_step_id": stepID})
	if changed.Error != nil {
		return changed.Error
	}
	if changed.RowsAffected != 1 {
		return reportSuccessorDenied()
	}
	var stored model.TeamReportCorrectionSuccessor
	if tx.Where("id = ?", r.ID).First(&stored).Error != nil || stored.FirstModelStepID != stepID {
		return reportSuccessorDenied()
	}
	return nil
}

// Compare the persisted server request before adding the new budget frame.
// Reuse only pure native-metadata normalization, never ordinary recovery rights.
func (s TeamRunService) bindReportSuccessorRequest(ctx context.Context, a *TeamRoleRelayAuthorization) error {
	return validateReportSuccessorRequest(s.DB.WithContext(ctx), a)
}

func validateReportSuccessorRequest(tx *gorm.DB, a *TeamRoleRelayAuthorization) error {
	r := a.ReportSuccessor
	if r == nil {
		return nil
	}
	if r.State != "active" || r.FirstModelStepID != "" || r.NewRequestKey != a.Metadata.ModelStepIdempotencyKey || r.NewClientCanonicalDigest != a.clientCanonicalDigest || r.BundleDigest != a.Bundle.Digest {
		return reportSuccessorDenied()
	}
	var old model.TeamModelStep
	if tx.Where("id = ? AND run_id = ? AND task_id = ?", r.OriginalModelStepID, r.RunID, r.TaskID).First(&old).Error != nil || old.State != "failed" || old.ActualQuota != 0 || old.ReservedQuota != 0 {
		return reportSuccessorDenied()
	}
	digest, err := TeamJSONDigest([]byte(old.RequestJSON))
	if err != nil || digest != old.RequestDigest {
		return reportSuccessorDenied()
	}
	var saved, compared map[string]json.RawMessage
	var instructions string
	if common.Unmarshal([]byte(old.RequestJSON), &saved) != nil || common.Unmarshal(a.Request, &compared) != nil || common.Unmarshal(saved["instructions"], &instructions) != nil {
		return reportSuccessorDenied()
	}
	budget, base, err := splitTeamRoleRequestBudget(instructions)
	if err != nil || budget == nil || budget.RunID != r.RunID || budget.TaskID != r.TaskID || budget.RequestKey != r.OriginalRequestKey {
		return reportSuccessorDenied()
	}
	if err = reportSuccessorProvenanceBudget(tx, r, old, budget); err != nil {
		return err
	}
	saved["instructions"], err = common.Marshal(base)
	if err != nil {
		return err
	}
	// This value is solely an argument to pure comparison helpers. It is never
	// stored, exposed, or assigned to Authorization.TransportRecovery.
	comparison := model.TeamRoleTransportRecovery{NativeThreadID: r.NativeThreadID, CreatedAt: r.LeaseCreatedAt, Deadline: r.Deadline}
	if r.ActivatedAt > 0 {
		// Activation already validated these exact canonical bytes within its
		// bounded lease. A later authority renewal cannot change their turn time.
		// Compare retained provenance against activation, not the renewed lease.
		// Current authority expiry/revocation is still checked by
		// readReportSuccessorTx and again during reservation. The digest guard
		// above prevents this historical comparison from admitting new content.
		comparison.CreatedAt = r.ActivatedAt - 600
		comparison.Deadline = r.ActivatedAt + 1 // activation is stored in seconds
	}
	saved["client_metadata"], compared["client_metadata"], err = normalizeRoleTransportTurnMetadata(saved["client_metadata"], compared["client_metadata"], comparison)
	if err != nil {
		return reportSuccessorDenied()
	}
	compared["input"], err = normalizeRoleTransportEnvironment(saved["input"], compared["input"], comparison)
	if err != nil {
		return reportSuccessorDenied()
	}
	left, err := common.Marshal(saved)
	if err != nil {
		return err
	}
	right, err := common.Marshal(compared)
	if err != nil {
		return err
	}
	ld, le := TeamJSONDigest(left)
	rd, re := TeamJSONDigest(right)
	if le != nil || re != nil || ld != rd {
		return reportSuccessorDenied()
	}
	return nil
}
