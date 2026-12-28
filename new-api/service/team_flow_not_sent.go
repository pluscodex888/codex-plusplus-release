package service

import (
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Only the exact server tuple and a settled zero-charge, never-sent attempt
// can discharge a client's send intent. An HTTP error alone proves nothing.
func teamFlowNotSentReceipts(db *gorm.DB, ownerKey, runID string, checks []model.TeamGoalPatrolCheck) (map[string]*dto.TeamFlowNotSentReceipt, error) {
	out := map[string]*dto.TeamFlowNotSentReceipt{}
	ids := []string{}
	for _, c := range checks {
		if c.ExecutionSchema == teamFlowExecutionSchema && c.State == "failed" && c.OriginalModelStepID != "" {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []dto.TeamFlowNotSentReceipt
	err := db.Table("team_goal_patrol_checks AS c").
		Select("c.id AS check_id,c.canonical_root_id AS run_id,c.original_task_id AS task_id,c.original_model_step_id AS step_id,c.original_grant_id AS grant_id,c.original_dispatch_id AS dispatch_id,c.execution_step_key AS model_step_idempotency_key,c.execution_client_id AS client_instance_id,c.session_id,c.workspace_epoch,c.run_version,c.worker_epoch,s.sent_at,s.actual_quota,s.reserved_quota,s.billing_confirmed,s.updated_at AS settled_at").
		Joins("JOIN team_model_steps AS s ON s.id = c.original_model_step_id AND s.flow_check_id = c.id AND s.run_id = c.canonical_root_id AND s.task_id = c.original_task_id AND s.grant_id = c.original_grant_id AND s.idempotency_key = c.execution_step_key").
		Joins("JOIN team_grants AS g ON g.id = s.grant_id AND g.flow_check_id = c.id AND g.run_id = s.run_id AND g.task_id = s.task_id AND g.dispatch_id = c.original_dispatch_id AND g.run_version = c.run_version AND g.worker_epoch = c.worker_epoch").
		Joins("LEFT JOIN team_role_relay_attempts AS a ON a.id = s.id").
		Where("c.id IN ? AND c.owner_key = ? AND c.canonical_root_id = ? AND c.execution_schema = ? AND c.state = ?", ids, ownerKey, runID, teamFlowExecutionSchema, "failed").
		Where("s.state = ? AND s.sent_at = ? AND s.actual_quota = ? AND s.reserved_quota = ? AND s.billing_confirmed = ? AND s.updated_at > ?", "failed", 0, 0, 0, true, 0).
		Where("(a.run_id = s.run_id AND a.wire_digest = '' AND a.wire_protocol = '' AND a.claim_id <> '') OR (a.id IS NULL AND c.reason_code = ? AND g.state = ?)", teamIdleBeforeReserve, "revoked").
		Limit(teamFlowCheckLimit).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for i := range rows {
		rows[i].Schema, rows[i].State = "team-flow-not-sent/v1", "not_sent_settled"
		out[rows[i].CheckID] = &rows[i]
	}
	return out, nil
}
