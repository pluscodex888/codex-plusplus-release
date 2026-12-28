package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Only a complete server-created check/grant/step/bundle tuple grants the
// independent read-only lane. Purpose strings and capability declarations do not.
func validateTeamFlowGrantTx(tx *gorm.DB, run model.TeamRun, grant model.TeamGrant, clientID string) (*model.TeamTask, *model.TeamGoalPatrolCheck, error) {
	denied := teamFlowExecutionError("contract_invalid")
	if !common.GetEnvOrDefaultBool("TEAM_FLOW_CHECK_EXECUTION_ENABLED", false) || !teamFlowRunStateEligible(run.State) || run.ClientInstanceID != clientID || run.Version != grant.RunVersion || run.WorkerEpoch != grant.WorkerEpoch {
		return nil, nil, denied
	}
	var check model.TeamGoalPatrolCheck
	if err := tx.Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ? AND canonical_root_id = ?", grant.FlowCheckID, run.OwnerKey, run.UserID, run.AnswerUserID, run.ID).First(&check).Error; err != nil {
		return nil, nil, err
	}
	var contract teamFlowExecutionContract
	if check.ExecutionSchema != teamFlowExecutionSchema || check.OriginalGrantID != grant.ID || check.OriginalTaskID != grant.TaskID || check.OriginalDispatchID != grant.DispatchID || check.ExecutionClientID != clientID || check.RunVersion != run.Version || check.WorkerEpoch != run.WorkerEpoch || check.SessionID != run.SessionID || check.WorkspaceEpoch != run.WorkspaceEpoch || check.DeadlineAt != grant.ExpiresAt || check.DeadlineAt <= time.Now().Unix() || TeamBytesDigest([]byte(check.ExecutionContractJSON)) != check.ExecutionContractDigest || common.DecodeJsonStrict([]byte(check.ExecutionContractJSON), &contract) != nil {
		return nil, nil, denied
	}
	if contract.WorkspaceID != run.WorkspaceID || contract.Schema != teamFlowExecutionSchema || contract.CheckID != check.ID || contract.Kind != check.Kind || contract.ReportID != check.ReportID || contract.AttemptID != check.AttemptID || contract.TaskID != grant.TaskID || contract.InputSnapshotID != check.InputSnapshotID || contract.InputDigest != check.FrozenInputDigest || contract.CoverageDigest != check.CoverageDigest || contract.CapabilitiesDigest != run.CapabilitiesDigest || contract.BundleDigest != check.ExecutionBundleDigest || contract.QuoteID != check.ExecutionQuoteID || contract.DeadlineAt != check.DeadlineAt || contract.MaxModelSteps != 1 || contract.MaxOutputTokens < 1 || contract.MaxOutputTokens > 65536 || contract.MaxOutputTokens != check.ExecutionMaxOutputTokens || len(contract.AllowedTools) != 0 || len(contract.WritePaths) != 0 || len(contract.Dependencies) != 0 {
		return nil, nil, denied
	}
	var task model.TeamTask
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", grant.TaskID, run.ID).First(&task).Error; err != nil {
		return nil, nil, err
	}
	var spec dto.TeamPlannedTask
	if task.Version != contract.TaskRevision || TeamBytesDigest([]byte(task.Specification)) != contract.TaskSpecDigest || task.State != "running" || task.WorkerEpoch != run.WorkerEpoch || task.PlanVersion != run.Version || task.MaxModelSteps != 1 || task.StartedModelSteps != 1 || task.Model != contract.Model || task.ReasoningEffort != contract.ReasoningEffort || task.RoleKey != contract.RoleKey || common.DecodeJsonStrict([]byte(task.Specification), &spec) != nil || spec.MaxModelSteps != 1 || len(spec.AllowedTools) != 0 || len(spec.WritePaths) != 0 || len(spec.Dependencies) != 0 {
		return nil, nil, denied
	}
	if check.Kind == TeamAssistantFlowCheck {
		if task.RoleKey != model.TeamRoleAssistant || task.Purpose != teamFlowAssistantPurpose {
			return nil, nil, denied
		}
	} else if check.Kind == TeamExpertFlowCheck {
		if task.RoleKey != model.TeamRoleTechnicalExpert || task.Purpose != teamGoalPatrolTask {
			return nil, nil, denied
		}
	} else {
		return nil, nil, denied
	}
	var step model.TeamModelStep
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ? AND flow_check_id = ?", check.OriginalModelStepID, run.ID, task.ID, grant.ID, check.ID).First(&step).Error; err != nil {
		return nil, nil, err
	}
	if step.IdempotencyKey != check.ExecutionStepKey || step.State != "prepared" && step.State != "reserved" {
		return nil, nil, teamFlowExecutionError("original_execution_unresolved")
	}
	var count int64
	if err := tx.Model(&model.TeamRoleBundleRecord{}).Where("id = ? AND run_id = ? AND task_id = ? AND input_snapshot_id = ? AND run_version = ? AND worker_epoch = ? AND digest = ?", check.ExecutionBundleID, run.ID, task.ID, check.InputSnapshotID, run.Version, run.WorkerEpoch, check.ExecutionBundleDigest).Count(&count).Error; err != nil {
		return nil, nil, err
	}
	if count != 1 {
		return nil, nil, denied
	}
	if err := validateTeamFlowFrozenReceipt(tx, run, check.InputSnapshotID); err != nil {
		return nil, nil, err
	}
	return &task, &check, nil
}

// A sibling ACK may advance the current document receipt without changing this
// assignment. Validate the original immutable input and its complete identity;
// the caller still fences run version, worker epoch and the frozen contract.
func validateTeamFlowFrozenReceipt(tx *gorm.DB, run model.TeamRun, receiptID string) error {
	var receipt model.TeamContextReceipt
	if err := tx.Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ? AND project_id = ? AND binding_id = ? AND session_id = ? AND workspace_epoch = ?", receiptID, run.OwnerKey, run.UserID, run.AnswerUserID, run.ProjectID, run.BindingID, run.SessionID, run.WorkspaceEpoch).First(&receipt).Error; err != nil {
		return err
	}
	return validateTeamFlowLane(run, receipt)
}

func (o *TeamRoleRelay) reserveFlowCheck(ctx context.Context, info *relaycommon.RelayInfo, quota int) (int, error) {
	a := o.Authorization
	digest, err := TeamJSONDigest(a.Request)
	if err != nil {
		return 0, err
	}
	usage, err := teamUsageSnapshot(info, a.Task.RoleKey, teamUsageRoleName(a.Run, a.Task.RoleKey), a.Task.Purpose)
	if err != nil {
		return 0, err
	}
	var step model.TeamModelStep
	var attempt model.TeamRoleRelayAttempt
	err = o.Service.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		grant, run, task, e := validateTeamGrantTx(tx, a.Owner, a.Metadata.GrantID, a.Metadata.GrantToken, a.Metadata.ClientInstanceID)
		if e != nil {
			return e
		}
		if grant.FlowCheckID != a.FlowCheckID || task.Model != a.Task.Model || task.ReasoningEffort != a.Task.ReasoningEffort {
			return teamFlowExecutionError("scope_changed")
		}
		var check model.TeamGoalPatrolCheck
		if e = tx.Where("id = ?", grant.FlowCheckID).First(&check).Error; e != nil {
			return e
		}
		if a.Metadata.ModelStepIdempotencyKey != check.ExecutionStepKey || a.MaxOutputTokens > check.ExecutionMaxOutputTokens || a.Bundle.Digest != check.ExecutionBundleDigest {
			return teamFlowExecutionError("contract_invalid")
		}
		if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND flow_check_id = ?", check.OriginalModelStepID, check.ID).First(&step).Error; e != nil {
			return e
		}
		if step.State != "prepared" {
			return teamProtocolError("team_step_already_sent", 409, "the original flow step must be reconciled")
		}
		if int64(quota) > step.ReservedQuota {
			return teamFlowExecutionError("quoted_budget_unavailable")
		}
		now := time.Now().Unix()
		changed := tx.Model(&model.TeamModelStep{}).Where("id = ? AND state = ?", step.ID, "prepared").Updates(map[string]any{"state": "reserved", "request_json": model.TeamDocument(a.Request), "request_digest": digest, "usage_snapshot_json": usage, "updated_at": now})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return teamFlowExecutionError("claim_conflict")
		}
		step.State = "reserved"
		step.RequestJSON = model.TeamDocument(a.Request)
		step.RequestDigest = digest
		step.UsageSnapshotJSON = usage
		step.UpdatedAt = now
		attempt = model.TeamRoleRelayAttempt{ID: step.ID, RunID: run.ID, ClaimID: common.GetUUID(), CreatedAt: now, UpdatedAt: now}
		if e = tx.Create(&attempt).Error; e != nil {
			return e
		}
		return tx.Model(&model.TeamGoalPatrolCheck{}).Where("id = ?", check.ID).Updates(map[string]any{"state": "reserved", "reason_code": "relay_reserved", "revision": gorm.Expr("revision + 1")}).Error
	})
	if err != nil {
		return 0, err
	}
	o.Step, o.Attempt = step, attempt
	return quota, nil
}

func finishTeamFlowCheckTx(tx *gorm.DB, run model.TeamRun, step model.TeamModelStep, terminalInOriginalScope bool) error {
	var check model.TeamGoalPatrolCheck
	if err := tx.Where("id = ? AND owner_key = ? AND canonical_root_id = ? AND original_model_step_id = ? AND original_grant_id = ? AND original_task_id = ? AND execution_schema = ?", step.FlowCheckID, run.OwnerKey, run.ID, step.ID, step.GrantID, step.TaskID, teamFlowExecutionSchema).First(&check).Error; err != nil {
		return err
	}
	// A provider terminal is not semantic acceptance or a local ACK. Preserve
	// its original evidence and leave downstream handoff/reconciliation explicit.
	state := step.State
	if state == "completed" {
		state = "awaiting_result_validation"
	}
	updates := map[string]any{"state": state, "reason_code": "model_" + step.State, "original_result_digest": step.ResponseDigest, "revision": gorm.Expr("revision + 1")}
	if terminalInOriginalScope && step.ResponseDigest != "" && step.BillingConfirmed != nil && *step.BillingConfirmed {
		updates["terminal_evidence_state"] = "complete_original_scope"
		updates["terminal_evidence_digest"] = step.ResponseDigest
		updates["state"] = "awaiting_result_validation"
	}
	if err := tx.Model(&check).Updates(updates).Error; err != nil {
		return err
	}
	return closeTeamFlowNotSentQueue(tx, run, check, step)
}

// Ordinary admission ignores only the exact server-persisted read-only tuple.
// This does not release its reserved quota or exempt it from cancellation or
// project completion accounting. Gate-off keeps the historical query unchanged.
func teamOrdinarySteps(tx *gorm.DB, run model.TeamRun) *gorm.DB {
	q := tx.Model(&model.TeamModelStep{})
	if !common.GetEnvOrDefaultBool("TEAM_FLOW_CHECK_EXECUTION_ENABLED", false) {
		return q
	}
	return q.Where("id NOT IN (?)", teamFlowTupleQuery(tx, run).Select("s.id"))
}
func teamOrdinaryTasks(tx *gorm.DB, run model.TeamRun) *gorm.DB {
	q := tx.Model(&model.TeamTask{})
	if !common.GetEnvOrDefaultBool("TEAM_FLOW_CHECK_EXECUTION_ENABLED", false) {
		return q
	}
	return q.Where("id NOT IN (?)", teamFlowTupleQuery(tx, run).Select("t.id"))
}
func teamFlowTupleQuery(tx *gorm.DB, run model.TeamRun) *gorm.DB {
	return tx.Table("team_goal_patrol_checks AS c").
		Joins("JOIN team_grants AS g ON g.id = c.original_grant_id AND g.flow_check_id = c.id AND g.task_id = c.original_task_id AND g.run_id = c.canonical_root_id AND g.dispatch_id = c.original_dispatch_id AND g.run_version = c.run_version AND g.worker_epoch = c.worker_epoch").
		Joins("JOIN team_model_steps AS s ON s.id = c.original_model_step_id AND s.flow_check_id = c.id AND s.grant_id = g.id AND s.task_id = g.task_id AND s.run_id = g.run_id AND s.idempotency_key = c.execution_step_key").
		Joins("JOIN team_tasks AS t ON t.id = g.task_id AND t.run_id = g.run_id AND t.plan_version = c.run_version AND t.worker_epoch = c.worker_epoch AND t.max_model_steps = 1 AND t.started_model_steps = 1").
		Joins("JOIN team_role_bundle_records AS b ON b.id = c.execution_bundle_id AND b.task_id = t.id AND b.run_id = g.run_id AND b.digest = c.execution_bundle_digest AND b.input_snapshot_id = c.input_snapshot_id AND b.run_version = c.run_version AND b.worker_epoch = c.worker_epoch").
		Where("c.owner_key = ? AND c.user_id = ? AND c.answer_user_id = ? AND c.canonical_root_id = ? AND c.schema = ? AND c.execution_schema = ? AND c.execution_contract_digest <> '' AND ((c.kind = ? AND t.role_key = ? AND t.purpose = ?) OR (c.kind = ? AND t.role_key = ? AND t.purpose = ?))", run.OwnerKey, run.UserID, run.AnswerUserID, run.ID, TeamFlowCheckSchema, teamFlowExecutionSchema, TeamAssistantFlowCheck, model.TeamRoleAssistant, teamFlowAssistantPurpose, TeamExpertFlowCheck, model.TeamRoleTechnicalExpert, teamGoalPatrolTask)
}
