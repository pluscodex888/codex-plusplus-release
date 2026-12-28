package service

import (
	"errors"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Read metadata only: frozen context, grant tokens and model text never enter
// the wait scanner or its public projection.
const teamWaitFlowCheckColumns = "id,schema,execution_schema,owner_key,user_id,answer_user_id,project_id,canonical_root_id,report_id,kind,session_id,workspace_epoch,run_version,worker_epoch,state,admitted_at,deadline_at,result_validated_at,document_acknowledged_at,document_receipt_id"

func (s TeamWaitService) observeFlowCheckExecution(db *gorm.DB, run model.TeamRun, check model.TeamGoalPatrolCheck, now int64) error {
	kind := "assistant_hourly_execution"
	if check.Kind == TeamExpertFlowCheck {
		kind = "expert_hourly_execution"
	}
	row := teamWaitBase(run, kind, check.ID, now)
	row.SessionID, row.WorkspaceEpoch, row.RunVersion, row.WorkerEpoch = check.SessionID, check.WorkspaceEpoch, check.RunVersion, check.WorkerEpoch
	row.StartedAt, row.DeadlineAt, row.NextCheckAt = check.AdmittedAt, check.DeadlineAt, now
	row.PatrolReportID, row.EvidenceRef = check.ReportID, "team-flow-check:"+check.ID
	if check.Kind == TeamExpertFlowCheck {
		row.ResponsibleRole = model.TeamRoleTechnicalExpert
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return err
	}
	// Read the immutable wait back. A later edit to a source row must not extend
	// the saved deadline or silently replace its original execution scope.
	if err := db.First(&row, "id = ?", row.ID).Error; err != nil {
		return err
	}
	return s.refreshFlowCheckExecution(db, row, now)
}

func (s TeamWaitService) refreshFlowCheckExecution(db *gorm.DB, row model.TeamWaitRecord, now int64) error {
	kind := TeamAssistantFlowCheck
	if row.Kind == "expert_hourly_execution" {
		kind = TeamExpertFlowCheck
	}
	var check model.TeamGoalPatrolCheck
	err := db.Select(teamWaitFlowCheckColumns).Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ? AND canonical_root_id = ? AND report_id = ? AND kind = ? AND schema = ? AND execution_schema = ?", row.SubjectID, row.OwnerKey, row.UserID, row.AnswerUserID, row.RunID, row.PatrolReportID, kind, TeamFlowCheckSchema, teamFlowExecutionSchema).First(&check).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	state, reason, action := "pending", "flow_execution_pending", "observe_original_model_step"
	resolved := int64(0)
	if row.DeadlineAt > 0 && now >= row.DeadlineAt {
		state = "overdue"
	}
	if errors.Is(err, gorm.ErrRecordNotFound) || check.SessionID != row.SessionID || check.WorkspaceEpoch != row.WorkspaceEpoch || check.RunVersion != row.RunVersion || check.WorkerEpoch != row.WorkerEpoch || check.AdmittedAt != row.StartedAt || check.DeadlineAt != row.DeadlineAt || row.DeadlineAt <= 0 {
		state, reason, action = "unknown", "original_flow_execution_unavailable", "reconcile_original_check_without_redispatch"
	} else if teamFlowCheckPerformed(check) {
		state, reason, action, resolved = "resolved", "flow_result_and_document_ack_observed", "none", check.DocumentAcknowledgedAt
	} else {
		switch check.State {
		case "claimed", "reserved", "sent":
		case "awaiting_result_validation":
			reason, action = "flow_result_validation_pending", "validate_original_model_result"
		case "awaiting_document_commit", "document_rebase_required":
			reason, action = "flow_document_ack_pending", "commit_original_audit_without_model_replay"
		default:
			state, reason, action = "unknown", "flow_execution_requires_reconciliation", "reconcile_original_check_without_redispatch"
		}
	}
	next := now + 15
	if state == "resolved" {
		next = 0
	}
	return db.Model(&model.TeamWaitRecord{}).Where("id = ?", row.ID).Updates(map[string]any{"state": state, "reason_code": reason, "next_action": action, "observed_at": now, "resolved_at": resolved, "next_check_at": next}).Error
}
