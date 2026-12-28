package service

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A current locking existence read, without FOR UPDATE on an aggregate (which
// PostgreSQL rejects). The caller already owns the run admission lock, so an
// absent row cannot race another same-run decision or reservation.
func teamBudgetCurrentExists(query *gorm.DB) (bool, error) {
	var rows []struct{ ID string }
	err := query.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Order("id").Limit(1).Find(&rows).Error
	return len(rows) != 0, err
}

// This authorizes one new request identified by a different key and digest.
// The server does not receive or claim to validate the client's history prefix.
func (s TeamRunService) RecoverTaskBudget(ctx context.Context, owner TeamOwner, runID, taskID string, body []byte) (*dto.TeamTaskBudgetRecoveryResponse, error) {
	var request dto.TeamTaskBudgetRecoveryRequest
	if len(body) == 0 || len(body) > dto.TeamTaskBudgetRecoveryBodyLimit || common.DecodeJsonStrict(body, &request) != nil || !validTeamIdentifier(request.DecisionKey) || !validTeamIdentifier(request.NewRecoveryKey) || !validTeamIdentifier(request.RejectedRequestKey) || request.NewRecoveryKey == request.RejectedRequestKey || request.RejectionEventID <= 0 || request.TargetRemainingModelSteps <= 0 || !teamSHA256Digest(request.OldClientCanonicalDigest) || !teamSHA256Digest(request.NewClientCanonicalDigest) || request.ClientCanonicalVersion != TeamRoleClientCanonicalVersion {
		return nil, teamProtocolError("team_budget_decision_invalid", 400, "invalid original task budget decision")
	}
	source, present := GetTeamCommandGatewaySource(ctx)
	current := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !present || owner.UserID <= 0 || owner.AnswerUserID == "" || source.Gateway.Version != dto.TeamCommandGatewayVersion || source.Gateway.FrameMethod != 82 || source.Gateway.UserID != owner.UserID || source.Gateway.AnswerUserID != owner.AnswerUserID || source.Gateway.BodySHA256 != TeamBytesDigest(body) || !teamVisualGatewayDeviceFresh(source.Device, source.Gateway.VerifiedAt, time.Now()) {
			return teamCommandGatewayRequired()
		}
		return nil
	}
	if err := current(); err != nil {
		return nil, err
	}
	prepared, err := s.ReadRoleBundle(ctx, owner, runID, taskID)
	if err != nil {
		return nil, err
	}
	requestDigest, err := TeamJSONDigest(body)
	if err != nil {
		return nil, err
	}
	var result dto.TeamTaskBudgetRecoveryResponse
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		run, err := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), runID)
		if err != nil {
			return err
		}
		var task model.TeamTask
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", taskID, runID).First(&task).Error; err != nil {
			return err
		}
		conflict := func() error {
			return teamProtocolError("team_budget_decision_conflict", 409, "original budget decision scope changed")
		}
		if run.State != "running" || task.State != "running" || run.ClientInstanceID != request.ClientInstanceID || run.Version != request.RunVersion || run.WorkerEpoch != request.WorkerEpoch || task.Version != request.TaskRevision || task.PlanVersion != run.Version || task.WorkerEpoch != run.WorkerEpoch {
			return conflict()
		}
		if err = prepared.ValidateLocked(tx, *run, task); err != nil {
			return err
		}
		var binding model.TeamWorkspaceBinding
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", run.BindingID, run.OwnerKey).First(&binding).Error; err != nil {
			return err
		}
		if binding.SessionID != run.SessionID || binding.ClientInstanceID != run.ClientInstanceID || binding.WorkspaceID != run.WorkspaceID || binding.WorkspaceEpoch != run.WorkspaceEpoch || binding.LatestReceiptID != run.InputSnapshotID {
			return conflict()
		}
		now := time.Now().Unix()
		var prior model.TeamTaskBudgetDecision
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("run_id = ? AND decision_key = ?", runID, request.DecisionKey).First(&prior).Error
		if err == nil {
			now = time.Now().Unix()
			if prior.TaskID != taskID || prior.OwnerKey != run.OwnerKey || prior.RequestDigest != requestDigest {
				return conflict()
			}
			if err = common.Unmarshal([]byte(prior.ResponseJSON), &result); err != nil {
				return err
			}
			if prior.State != "ready" {
				result.State = prior.State
				result.Authorization = "none"
				result.ModelStepID, result.ConsumedAt = prior.ModelStepID, prior.ConsumedAt
			}
			if prior.State == "ready" && prior.ExpiresAt <= now {
				result.State = "deferred"
				result.Reason = "decision_expired"
				result.Authorization = "none"
			}
			if result.State == "ready" {
				var grant model.TeamGrant
				e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND task_id = ?", request.GrantID, runID, taskID).First(&grant).Error
				if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
					return e
				}
				now = time.Now().Unix()
				if e != nil || grant.State != "active" || grant.ExpiresAt <= now || grant.RunVersion != run.Version || grant.WorkerEpoch != run.WorkerEpoch || prepared.Bundle.Deadline <= now || authorizeTeamRoleLifetime(prepared.Bundle) != nil || result.TaskMaxAfter != task.MaxModelSteps || result.RunStartedModelSteps != run.StartedModelSteps {
					result.State = "deferred"
					result.Reason = "current_authority_or_allocation_changed"
					result.Authorization = "none"
				}
			}
			return current()
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		occupied, err := teamBudgetCurrentExists(tx.Model(&model.TeamTaskBudgetDecision{}).Where("run_id = ? AND recovery_request_key = ?", runID, request.NewRecoveryKey))
		if err != nil {
			return err
		}
		if occupied {
			return conflict()
		}
		result = dto.TeamTaskBudgetRecoveryResponse{TeamTaskBudgetRecoveryRequest: request, Schema: dto.TeamTaskBudgetRecoverySchema, DecisionID: common.GetUUID(), State: "deferred", Reason: "requires_budget_decision", Authorization: "none", RunID: runID, TaskID: taskID, SessionID: run.SessionID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, BundleDigest: prepared.Bundle.Digest, CapabilitiesDigest: run.CapabilitiesDigest, ContextReceiptID: run.InputSnapshotID, RunMaxModelSteps: run.MaxModelSteps, RunStartedModelSteps: run.StartedModelSteps, RunMaxCostQuota: run.MaxCostQuota, TaskMaxBefore: task.MaxModelSteps, TaskMaxAfter: task.MaxModelSteps, RunRemaining: int64(run.MaxModelSteps) - int64(run.StartedModelSteps)}
		// The only mutating outcome below changes target task max. Deferred
		// decisions persist a stable reason without consuming model/cost quota.
		decide := func() error {
			var event model.TeamRunEvent
			e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND kind = ?", request.RejectionEventID, runID, teamBudgetRejectionEvent).First(&event).Error
			if errors.Is(e, gorm.ErrRecordNotFound) {
				result.Reason = "original_rejection_evidence_missing"
				return nil
			}
			if e != nil {
				return e
			}
			var payload struct {
				Request teamBudgetRejectedRequest `json:"request"`
			}
			if common.Unmarshal([]byte(event.Payload), &payload) != nil {
				return conflict()
			}
			old := payload.Request
			if old.Schema != "team-role-budget-rejection/v1" || old.ClientCanonicalVersion != TeamRoleClientCanonicalVersion || !teamSHA256Digest(old.ClientCanonicalDigest) || !teamSHA256Digest(old.AuthorizedRequestDigest) {
				result.Reason = "original_rejection_evidence_missing"
				return nil
			}
			if old.RejectedRequestKey != request.RejectedRequestKey || old.ClientCanonicalDigest != request.OldClientCanonicalDigest || old.RejectedStepState != "not_created" || old.Authorization != "none" || old.OwnerKey != run.OwnerKey || old.RunID != runID || old.TaskID != taskID || old.SessionID != run.SessionID || old.ClientInstanceID != run.ClientInstanceID || old.WorkspaceID != run.WorkspaceID || old.WorkspaceEpoch != run.WorkspaceEpoch || old.RunVersion != run.Version || old.WorkerEpoch != run.WorkerEpoch || old.TaskRevision != task.Version || old.BundleDigest != prepared.Bundle.Digest || old.CapabilitiesDigest != run.CapabilitiesDigest || old.ContextReceiptID != run.InputSnapshotID {
				return conflict()
			}
			result.PreviousGrantID = old.GrantID
			var grant model.TeamGrant
			e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND task_id = ?", request.GrantID, runID, taskID).First(&grant).Error
			if errors.Is(e, gorm.ErrRecordNotFound) {
				result.Reason = "current_grant_required"
				return nil
			}
			if e != nil {
				return e
			}
			now = time.Now().Unix()
			if grant.FlowCheckID != "" || grant.State != "active" || grant.ExpiresAt <= now || grant.RunVersion != run.Version || grant.WorkerEpoch != run.WorkerEpoch || prepared.Bundle.Deadline <= now {
				result.Reason = "current_grant_required"
				return nil
			}
			if e = authorizeTeamRoleLifetime(prepared.Bundle); e != nil {
				return e
			}
			result.ExpiresAt = min(grant.ExpiresAt, prepared.Bundle.Deadline, source.Device.AuthorizationExpiresAtMS/1000)
			exists, e := teamBudgetCurrentExists(tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND (idempotency_key IN ? OR state IN ?)", runID, []string{request.RejectedRequestKey, request.NewRecoveryKey}, []string{"prepared", "reserved", "sent", "unknown"}))
			if e != nil {
				return e
			}
			if exists {
				result.Reason = "model_step_reconciliation_required"
				return nil
			}
			if exists, e = teamBudgetCurrentExists(tx.Model(&model.TeamToolOperation{}).Where("run_id = ? AND state IN ?", runID, []string{"admitted", "unknown"})); e != nil {
				return e
			}
			if exists {
				result.Reason = "tool_operation_reconciliation_required"
				return nil
			}
			if exists, e = teamBudgetCurrentExists(tx.Model(&model.TeamRun{}).Where("parent_run_id = ?", runID)); e != nil {
				return e
			}
			if run.ParentRunID != "" || exists {
				result.Reason = "workstream_allocation_requires_review"
				return nil
			}
			var previous []model.TeamTaskBudgetDecision
			var superseded []string
			if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("run_id = ? AND task_id = ? AND state = ?", runID, taskID, "ready").Order("id").Find(&previous).Error; e != nil {
				return e
			}
			for _, pending := range previous {
				var saved dto.TeamTaskBudgetRecoveryResponse
				if common.Unmarshal([]byte(pending.ResponseJSON), &saved) != nil {
					return conflict()
				}
				if pending.ExpiresAt > now && saved.RunStartedModelSteps == run.StartedModelSteps && saved.GrantID == request.GrantID {
					result.Reason = "prior_decision_requires_reconciliation"
					return nil
				}
				if exists, e = teamBudgetCurrentExists(tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND idempotency_key = ?", runID, pending.RecoveryRequestKey)); e != nil {
					return e
				}
				if exists {
					result.Reason = "prior_decision_requires_reconciliation"
					return nil
				}
				superseded = append(superseded, pending.ID)
			}
			var others []model.TeamTask
			if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("run_id = ? AND id <> ? AND state NOT IN ?", runID, taskID, []string{"succeeded", "canceled"}).Order("id").Find(&others).Error; e != nil {
				return e
			}
			for _, other := range others {
				if other.StartedModelSteps < 0 || other.MaxModelSteps < other.StartedModelSteps || other.PlanVersion != run.Version {
					result.Reason = "task_allocation_requires_review"
					return nil
				}
				otherRemaining := int64(other.MaxModelSteps - other.StartedModelSteps)
				if otherRemaining > math.MaxInt64-result.OtherAllocatedRemaining {
					return conflict()
				}
				result.OtherAllocatedRemaining += otherRemaining
			}
			if task.StartedModelSteps < 0 || task.MaxModelSteps < task.StartedModelSteps || run.StartedModelSteps < task.StartedModelSteps || run.MaxModelSteps < run.StartedModelSteps {
				return conflict()
			}
			remaining := int64(request.TargetRemainingModelSteps)
			if remaining > math.MaxInt64-result.OtherAllocatedRemaining {
				return conflict()
			}
			if remaining < int64(task.MaxModelSteps-task.StartedModelSteps) {
				result.Reason = "allocation_cannot_shrink"
				return nil
			}
			result.AllocationDeficit = max(int64(0), remaining+result.OtherAllocatedRemaining-result.RunRemaining)
			if result.AllocationDeficit > 0 {
				result.Reason = "allocation_shortfall"
				return nil
			}
			if e = validateTeamWorkstreamBudget(tx, *run, 0); e != nil {
				var protocol *dto.TeamProtocolError
				if !errors.As(e, &protocol) {
					return e
				}
				result.Reason = "run_budget_unavailable"
				return nil
			}
			cost, ok := addTeamWorkstreamQuota(run.SettledQuota, run.ReservedQuota)
			if !ok || cost >= run.MaxCostQuota {
				result.Reason = "run_cost_budget_unavailable"
				return nil
			}
			result.TaskMaxAfter = task.StartedModelSteps + request.TargetRemainingModelSteps
			updated := tx.Model(&model.TeamTask{}).Where("id = ? AND version = ? AND max_model_steps = ? AND started_model_steps = ?", task.ID, task.Version, task.MaxModelSteps, task.StartedModelSteps).Update("max_model_steps", result.TaskMaxAfter)
			if updated.Error != nil {
				return updated.Error
			}
			if updated.RowsAffected != 1 {
				return conflict()
			}
			// Deferred decisions retain every prior barrier. Replace it only in
			// the same transaction that persists the new ready decision.
			for _, id := range superseded {
				changed := tx.Model(&model.TeamTaskBudgetDecision{}).Where("id = ? AND state = ?", id, "ready").Update("state", "superseded")
				if changed.Error != nil {
					return changed.Error
				}
				if changed.RowsAffected != 1 {
					return conflict()
				}
			}
			result.State, result.Reason, result.Authorization = "ready", "allocation_available", "one_request"
			return nil
		}
		if err = decide(); err != nil {
			return err
		}
		if err = current(); err != nil {
			return err
		}
		if result.State == "ready" && result.ExpiresAt <= time.Now().Unix() {
			return conflict()
		}
		raw, err := common.Marshal(result)
		if err != nil {
			return err
		}
		row := model.TeamTaskBudgetDecision{ID: result.DecisionID, RunID: runID, TaskID: taskID, OwnerKey: run.OwnerKey, DecisionKey: request.DecisionKey, RecoveryRequestKey: request.NewRecoveryKey, RejectionEventID: request.RejectionEventID, RequestDigest: requestDigest, ResponseJSON: model.TeamDocument(raw), State: result.State, ExpiresAt: result.ExpiresAt, CreatedAt: now}
		if err = tx.Create(&row).Error; err != nil {
			return err
		}
		return appendTeamRunEvent(tx, run, "task.budget_decision", result)
	})
	return &result, err
}

// Run lock, real token/grant and unknown-step barriers have already passed.
// A ready task decision blocks other keys until its exact request is consumed.
func consumeTeamTaskBudgetDecision(tx *gorm.DB, a *TeamRoleRelayAuthorization, run model.TeamRun, task model.TeamTask, stepID string, now int64) error {
	var rows []model.TeamTaskBudgetDecision
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("run_id = ? AND (recovery_request_key = ? OR (task_id = ? AND state = ?))", run.ID, a.Metadata.ModelStepIdempotencyKey, task.ID, "ready").Order("id").Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	denied := func() error {
		return teamProtocolError("team_budget_decision_conflict", 409, "budget decision does not authorize this exact request")
	}
	if len(rows) != 1 {
		return denied()
	}
	row := rows[0]
	now = time.Now().Unix()
	var decision dto.TeamTaskBudgetRecoveryResponse
	if common.Unmarshal([]byte(row.ResponseJSON), &decision) != nil {
		return denied()
	}
	if row.State != "ready" || row.OwnerKey != run.OwnerKey || row.TaskID != task.ID || row.RecoveryRequestKey != a.Metadata.ModelStepIdempotencyKey || row.ExpiresAt <= now || decision.NewClientCanonicalDigest != a.clientCanonicalDigest || decision.GrantID != a.Metadata.GrantID || decision.RunVersion != run.Version || decision.WorkerEpoch != run.WorkerEpoch || decision.TaskRevision != task.Version || decision.ClientInstanceID != run.ClientInstanceID || decision.SessionID != run.SessionID || decision.WorkspaceID != run.WorkspaceID || decision.WorkspaceEpoch != run.WorkspaceEpoch || decision.BundleDigest != a.Bundle.Digest || decision.CapabilitiesDigest != run.CapabilitiesDigest || decision.ContextReceiptID != run.InputSnapshotID || decision.TaskMaxAfter != task.MaxModelSteps || decision.RunStartedModelSteps != run.StartedModelSteps || decision.RunMaxModelSteps != run.MaxModelSteps || decision.RunMaxCostQuota != run.MaxCostQuota {
		return denied()
	}
	exists, err := teamBudgetCurrentExists(tx.Model(&model.TeamRun{}).Where("parent_run_id = ?", run.ID))
	if err != nil {
		return err
	}
	if run.ParentRunID != "" || exists {
		return denied()
	}
	// Admission may have changed since the decision was issued. Preserve
	// current sibling allocations too, under the same root admission lock.
	var others []model.TeamTask
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("run_id = ? AND id <> ? AND state NOT IN ?", run.ID, task.ID, []string{"succeeded", "canceled"}).Order("id").Find(&others).Error; err != nil {
		return err
	}
	remaining := int64(task.MaxModelSteps - task.StartedModelSteps)
	for _, other := range others {
		if other.PlanVersion != run.Version || other.StartedModelSteps < 0 || other.MaxModelSteps < other.StartedModelSteps {
			return denied()
		}
		next := int64(other.MaxModelSteps - other.StartedModelSteps)
		if remaining < 0 || next > math.MaxInt64-remaining {
			return denied()
		}
		remaining += next
	}
	if remaining > int64(run.MaxModelSteps)-int64(run.StartedModelSteps) {
		return denied()
	}
	if exists, err = teamBudgetCurrentExists(tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND idempotency_key = ?", run.ID, decision.RejectedRequestKey)); err != nil {
		return err
	}
	if exists {
		return denied()
	}
	if exists, err = teamBudgetCurrentExists(tx.Model(&model.TeamToolOperation{}).Where("run_id = ? AND state IN ?", run.ID, []string{"admitted", "unknown"})); err != nil {
		return err
	}
	if exists {
		return denied()
	}
	now = time.Now().Unix()
	updated := tx.Model(&model.TeamTaskBudgetDecision{}).Where("id = ? AND state = ? AND expires_at > ?", row.ID, "ready", now).Updates(map[string]any{"state": "consumed", "consumed_at": now, "model_step_id": stepID})
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected != 1 {
		return denied()
	}
	return nil
}
