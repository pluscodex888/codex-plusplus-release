package service

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s TeamRunService) AcceptPlan(ctx context.Context, owner TeamOwner, runID, candidateID, commitID, receiptID string) error {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return err
	}
	var candidate model.TeamHandoffCandidate
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ? AND kind = ?", candidateID, runID, "plan").First(&candidate).Error; err != nil {
		return err
	}
	if candidate.CommitID != commitID {
		return teamProtocolError("team_handoff_conflict", 409, "handoff commit does not match the candidate")
	}
	if candidate.State == "accepted" {
		if candidate.CommittedReceiptID == receiptID {
			return nil
		}
		return teamProtocolError("team_handoff_conflict", 409, "candidate has a different committed receipt")
	}
	if candidate.RunVersion != run.Version || run.State != "awaiting_client_commit" {
		return teamProtocolError("team_run_conflict", 409, "run changed before client commit")
	}
	receipt, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, receiptID)
	if err != nil {
		return err
	}
	if receipt.BindingID != run.BindingID || receipt.ProjectID != run.ProjectID {
		return teamProtocolError("team_handoff_conflict", 409, "handoff belongs to another workspace")
	}
	var envelope dto.TeamContextEnvelope
	if err = common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope); err != nil {
		return err
	}
	goalAnchorDigest, err := teamGoalAnchorDigest(envelope)
	if err != nil {
		return err
	}
	if envelope.Handoff.Content != string(candidate.Content) || envelope.Handoff.FileDigest != candidate.FileDigest || envelope.Handoff.PayloadDigest != candidate.PayloadDigest || envelope.BaseContextReceiptID != candidate.BaseReceiptID || envelope.CapabilitiesDigest != run.CapabilitiesDigest {
		return teamProtocolError("team_handoff_conflict", 409, "local commit does not match the candidate bytes or baseline")
	}
	base, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, candidate.BaseReceiptID)
	if err != nil {
		return err
	}
	var baseEnvelope dto.TeamContextEnvelope
	if err = common.Unmarshal([]byte(base.EnvelopeJSON), &baseEnvelope); err != nil {
		return err
	}
	var plan dto.TeamPlan
	if err = common.DecodeJsonStrict([]byte(candidate.PlanJSON), &plan); err != nil {
		return err
	}
	if err = validateTeamObjectivePlanCommit(plan, baseEnvelope, envelope); err != nil {
		return err
	}
	baseFiles, err := teamObjectiveCommitFiles(plan, envelope.Objectives, baseEnvelope, false)
	if err != nil {
		return err
	}
	committedFiles, err := teamObjectiveCommitFiles(plan, envelope.Objectives, envelope, true)
	if err != nil {
		return err
	}
	before, _ := common.Marshal([]any{baseEnvelope.History.Items, baseEnvelope.Constraints, baseEnvelope.WorkspaceManifest, baseFiles})
	after, _ := common.Marshal([]any{envelope.History.Items, envelope.Constraints, envelope.WorkspaceManifest, committedFiles})
	beforeDigest, err := TeamJSONDigest(before)
	if err != nil {
		return err
	}
	afterDigest, err := TeamJSONDigest(after)
	if err != nil {
		return err
	}
	if beforeDigest != afterDigest {
		return teamProtocolError("team_handoff_conflict", 409, "workspace inputs changed while accepting the plan")
	}
	var snapshot model.TeamExecutionSnapshot
	if err = s.DB.WithContext(ctx).Where("id = ? AND user_id = ?", run.ConfigSnapshotID, owner.UserID).First(&snapshot).Error; err != nil {
		return err
	}
	if TeamBytesDigest([]byte(snapshot.ConfigJSON)) != run.ConfigSnapshotDigest {
		return model.ErrTeamSnapshotInvalid
	}
	var config model.TeamExecutionConfig
	if err = common.Unmarshal([]byte(snapshot.ConfigJSON), &config); err != nil {
		return err
	}
	roles := map[string]model.TeamExecutionRole{}
	for _, r := range config.Roles {
		roles[r.RoleKey] = r
	}
	acceptanceOwners, err := teamPlanAcceptanceOwners(plan, config, envelope)
	if err != nil {
		return err
	}
	tasks := make([]model.TeamTask, 0, len(plan.Tasks))
	ids := map[string]string{}
	now := time.Now().Unix()
	for ordinal, spec := range plan.Tasks {
		taskSpec := spec
		// The client/model cannot choose the goal anchor. It is copied from the
		// exact receipt being committed so later amendments fence old branches.
		taskSpec.GoalAnchorDigest = goalAnchorDigest
		if taskSpec.Purpose == teamInitialDecomposition {
			// The plan-level assessment is server-copied into the immutable task
			// specification; a client cannot replace the evidence at dispatch.
			taskSpec.ComplexityAssessment = plan.ComplexityAssessment
		}
		body, err := common.Marshal(taskSpec)
		if err != nil {
			return err
		}
		role, ok := roles[spec.RoleKey]
		if !ok {
			return teamProtocolError("team_plan_invalid", 422, "plan role is not in the execution snapshot")
		}
		state := "pending"
		if len(spec.Dependencies) == 0 {
			state = "ready"
		}
		task := model.TeamTask{ID: common.GetUUID(), RunID: runID, TaskKey: spec.TaskKey, PlanVersion: run.Version, RoleKey: spec.RoleKey, Purpose: spec.Purpose, Model: role.EffectiveModel, ReasoningEffort: role.ReasoningEffort, Specification: model.TeamDocument(body), State: state, Version: 1, WorkerEpoch: run.WorkerEpoch, MaxModelSteps: spec.MaxModelSteps, GoalAnchorDigest: goalAnchorDigest, CreatedAt: now, UpdatedAt: now}
		task.Ordinal = ordinal
		ids[spec.TaskKey] = task.ID
		task.CoordinatorRole = "assistant"
		task.AcceptanceOwner = teamTaskAcceptanceOwner(spec, acceptanceOwners)
		task.NextAction = "dispatch_role"
		if state == "pending" {
			task.NextAction = "await_dependency_handoff"
			task.WaitingReason = "dependency_not_accepted"
		}
		task.NextCheckAt = now + 30
		tasks = append(tasks, task)
	}
	deps := []model.TeamTaskDependency{}
	for _, spec := range plan.Tasks {
		for _, key := range spec.Dependencies {
			deps = append(deps, model.TeamTaskDependency{RunID: runID, TaskID: ids[spec.TaskKey], DependsOnID: ids[key]})
		}
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.TeamRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", runID, run.OwnerKey).First(&current).Error; err != nil {
			return err
		}
		if current.Version != candidate.RunVersion || current.State != "awaiting_client_commit" {
			return teamProtocolError("team_run_conflict", 409, "run changed before client commit")
		}
		var binding model.TeamWorkspaceBinding
		if err := tx.Where("id = ? AND latest_receipt_id = ?", run.BindingID, receiptID).First(&binding).Error; err != nil {
			return teamProtocolError("team_context_conflict", 409, "local context changed after commit")
		}
		if len(tasks) > 0 {
			if err := bindTeamAcceptedProjectInputsTx(tx, current, envelope, plan, tasks); err != nil {
				return err
			}
			if err := tx.Create(&tasks).Error; err != nil {
				return err
			}
		}
		acceptedDeps, err := teamAcceptedPlanDependencies(tx, current, plan, ids)
		if err != nil {
			return err
		}
		deps = append(deps, acceptedDeps...)
		if len(deps) > 0 {
			if err := tx.Create(&deps).Error; err != nil {
				return err
			}
		}
		if err := assignTeamResolutionTasks(tx, current, plan, ids); err != nil {
			return err
		}
		if err := acceptTeamContextContinuationPlanTx(tx, current, plan, candidateID, ids); err != nil {
			return err
		}
		updated := tx.Model(&model.TeamHandoffCandidate{}).Where("id = ? AND state = ?", candidateID, "proposed").Updates(map[string]any{"state": "accepted", "committed_receipt_id": receiptID})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return teamProtocolError("team_handoff_conflict", 409, "handoff candidate changed")
		}
		current.State = "running"
		if plan.ContextContinuation != nil {
			current.NextAction, current.NextCheckAt = "", 0
		}
		if plan.Action == "clarify" {
			current.State = "awaiting_user"
		}
		if plan.Action == "respond" {
			current.State = "completed"
			// A bounded status reply cannot abandon existing project work.
			var obligations int64
			if err := tx.Model(&model.TeamGap{}).Where("run_id = ? AND state = ?", runID, "open").Count(&obligations).Error; err != nil {
				return err
			}
			if obligations > 0 {
				current.State = "awaiting_user"
			} else {
				if err := tx.Model(&model.TeamTask{}).Where("run_id = ? AND state <> ? AND (purpose IS NULL OR purpose <> ? OR state NOT IN ?)", runID, "succeeded", teamGoalPatrolTask, []string{"failed", "canceled"}).Count(&obligations).Error; err != nil {
					return err
				}
				if obligations > 0 {
					current.State = "awaiting_user"
				}
			}
		}
		current.AcceptedCandidateID = candidateID
		current.InputSnapshotID = receiptID
		current.GoalAnchorDigest = goalAnchorDigest
		if plan.ObjectivesUpdate != nil {
			if err := registerTeamObjectiveDesignGaps(tx, current, envelope, now); err != nil {
				return err
			}
			if err := assignTeamDesignDocumentGaps(tx, current, tasks); err != nil {
				return err
			}
		}
		current.UpdatedAt = now
		if err := tx.Save(&current).Error; err != nil {
			return err
		}
		if current.State == "completed" {
			if err := settleTeamProjectCarryoverTx(tx, &current); err != nil {
				return err
			}
			if err := tx.Model(&model.TeamProject{}).Where("id = ? AND active_run_id = ?", current.ProjectID, current.ID).Updates(map[string]any{"active_run_id": "", "version": gorm.Expr("version + ?", 1)}).Error; err != nil {
				return err
			}
		}
		if err := recordTeamPlanReadyTx(tx, current, tasks, candidateID, receiptID); err != nil {
			return err
		}
		return appendTeamRunEvent(tx, &current, "handoff.accepted", map[string]any{"candidate_id": candidateID, "context_receipt_id": receiptID, "state": current.State})
	})
}

func (s TeamRunService) IssueGrant(ctx context.Context, owner TeamOwner, runID, taskID, clientID string) (*dto.TeamExecutionGrant, error) {
	return s.issueGrant(ctx, owner, runID, taskID, clientID, "", false, "")
}

// IssueGrantWithDispatch is the control-plane entry point. The dispatch
// admission is checked and leased in the same transaction as grant creation;
// ordinary historical callers continue through IssueGrant while the team
// execution gate remains disabled.
func (s TeamRunService) IssueGrantWithDispatch(ctx context.Context, owner TeamOwner, runID, taskID, clientID, dispatchID string) (*dto.TeamExecutionGrant, error) {
	if dispatchID != "" && common.GetEnvOrDefaultBool("TEAM_EXECUTION_ENABLED", false) {
		return nil, ValidateTeamDispatchGrantToken("")
	}
	return s.issueGrant(ctx, owner, runID, taskID, clientID, dispatchID, true, "")
}

func (s TeamRunService) issueGrant(ctx context.Context, owner TeamOwner, runID, taskID, clientID, dispatchID string, enforceDispatch bool, clientToken string) (*dto.TeamExecutionGrant, error) {
	if clientToken != "" {
		replayed, err := s.ReplayDispatchGrant(ctx, owner, runID, taskID, clientID, dispatchID, clientToken)
		if err != nil || replayed != nil {
			return replayed, err
		}
	}
	// Preserve admission error ordering before preparing large immutable data.
	runCheck, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	if runCheck.WorkstreamKind == "intake" && runCheck.State == "needs_rebase" {
		return nil, teamProtocolError("team_run_stopping", 409, "workstream requires source reconciliation before execution")
	}
	if runCheck.State != "running" || runCheck.ClientInstanceID != clientID {
		return nil, teamProtocolError("team_grant_denied", 409, "run is not ready for this client")
	}
	var taskCheck model.TeamTask
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", taskID, runID).First(&taskCheck).Error; err != nil {
		return nil, err
	}
	if taskCheck.State != "ready" {
		if clientToken != "" {
			replayed, replayErr := s.ReplayDispatchGrant(ctx, owner, runID, taskID, clientID, dispatchID, clientToken)
			if replayErr != nil || replayed != nil {
				return replayed, replayErr
			}
		}
		return nil, teamProtocolError("team_task_not_ready", 409, "task is not ready for dispatch")
	}
	if enforceDispatch && dispatchID == "" {
		return nil, teamProtocolError("team_dispatch_required", 409, "a durable dispatch admission is required before issuing a grant")
	}
	prepared, err := s.ReadRoleBundle(ctx, owner, runID, taskID)
	if err != nil {
		return nil, err
	}
	initial, err := s.prepareInitialDecomposition(ctx, prepared)
	if err != nil {
		return nil, err
	}
	bundle := &prepared.Bundle
	var spec dto.TeamPlannedTask
	if err = common.Unmarshal([]byte(prepared.Task.Specification), &spec); err != nil {
		return nil, err
	}
	token := clientToken
	if token == "" {
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, err
		}
		token = hex.EncodeToString(secret)
	}
	now := time.Now().Unix()
	var result dto.TeamExecutionGrant
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		lockedRun, err := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), runID)
		if err != nil {
			return err
		}
		run := *lockedRun
		if run.State != "running" || run.ClientInstanceID != clientID {
			return teamProtocolError("team_grant_denied", 409, "run is not ready for this client")
		}
		var task model.TeamTask
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", taskID, runID).First(&task).Error; err != nil {
			return err
		}
		if clientToken != "" {
			replayed, err := replayTeamDispatchGrantTx(tx, owner, run, task, dispatchID, clientID, token, prepared, nil)
			if err != nil {
				return err
			}
			if replayed != nil {
				result = *replayed
				return nil
			}
		}
		if task.State != "ready" {
			return teamProtocolError("team_task_not_ready", 409, "task is not ready for dispatch")
		}
		if enforceDispatch || dispatchID != "" {
			if err := validateTaskDispatchBundleTx(tx, dispatchID, prepared); err != nil {
				return err
			}
			if err := requireTaskDispatchTx(tx, owner, run, task, dispatchID); err != nil {
				return err
			}
		}
		if err := prepared.ValidateLocked(tx, run, task); err != nil {
			return err
		}
		// A previously issued grant is replayed above, never preempted. Resolve
		// the active patrol attempt without losing its original hourly root.
		if err := RequireTeamPatrolPriorityLocked(tx, run, task); err != nil {
			return err
		}
		if err := authorizeTeamRoleLifetime(*bundle); err != nil {
			return err
		}
		if err := initial.reserveLocked(tx, run, task); err != nil {
			return err
		}
		visualBindings, err := validateTeamNewGrantExecutionTx(tx, run, task, *bundle)
		if err != nil {
			return err
		}
		grant := model.TeamGrant{ID: common.GetUUID(), RunID: runID, TaskID: taskID, DispatchID: dispatchID, TokenHash: TeamBytesDigest([]byte(token)), RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, State: "active", ExpiresAt: now + 120, CreatedAt: now}
		grant.ExpiresAt = teamRoleGrantExpiry(*bundle, now)
		if len(visualBindings) > 0 {
			grant.VisualBindingDigest = visualBindings[0].BindingDigest
		}
		if err := tx.Create(&grant).Error; err != nil {
			return err
		}
		for i := range visualBindings {
			visualBindings[i].GrantID = grant.ID
			if err := tx.Create(&visualBindings[i]).Error; err != nil {
				return err
			}
		}
		updated := tx.Model(&model.TeamTask{}).Where("id = ? AND version = ? AND state = ?", taskID, task.Version, "ready").Updates(map[string]any{"state": "running", "version": task.Version + 1, "worker_epoch": run.WorkerEpoch, "updated_at": now, "next_action": "execute_role", "waiting_reason": "", "next_check_at": now + 30})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return teamProtocolError("team_task_not_ready", 409, "task dispatch changed")
		}
		if task.Purpose != teamGoalPatrolTask && run.PatrolOrdinaryYieldPending {
			if err := tx.Model(&model.TeamRun{}).Where("id = ? AND owner_key = ?", run.ID, run.OwnerKey).Update("patrol_ordinary_yield_pending", false).Error; err != nil {
				return err
			}
			run.PatrolOrdinaryYieldPending = false
		}
		result = dto.TeamExecutionGrant{GrantID: grant.ID, DispatchID: dispatchID, Token: token, RunID: runID, TaskID: taskID, RoleKey: task.RoleKey, Model: task.Model, ReasoningEffort: task.ReasoningEffort, WorkerEpoch: run.WorkerEpoch, RunVersion: run.Version, ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, CapabilitiesDigest: run.CapabilitiesDigest, ExpiresAt: grant.ExpiresAt, AllowedTools: spec.AllowedTools, WritePaths: spec.WritePaths, BundleDigest: bundle.Digest}
		result.VisualExecution = teamVisualExecutionDescriptor(grant.VisualBindingDigest)
		observeTeamRoleLifetime(&result, *bundle)
		return appendTeamRunEvent(tx, &run, "task.dispatched", map[string]any{"task_id": task.ID, "role_key": task.RoleKey, "model": task.Model, "grant_id": grant.ID, "expires_at": grant.ExpiresAt})
	})
	return &result, err
}

// All model steps validate the current fence, not just the original token.
func validateTeamGrantTx(tx *gorm.DB, owner TeamOwner, grantID, token, clientID string) (*model.TeamGrant, *model.TeamRun, *model.TeamTask, error) {
	return validateTeamGrantModeTx(tx, owner, grantID, token, clientID, false)
}

// Only the trusted role relay may consume a report-correction capability.
// Generic model reservation and every tool admission retain the closed path.
func validateTeamGrantModeTx(tx *gorm.DB, owner TeamOwner, grantID, token, clientID string, allowReportCorrection bool) (*model.TeamGrant, *model.TeamRun, *model.TeamTask, error) {
	denied := teamProtocolError("team_grant_denied", 409, "execution grant is invalid, expired or revoked")
	var grant model.TeamGrant
	if err := tx.Where("id = ?", grantID).First(&grant).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil, denied
		}
		return nil, nil, nil, err
	}
	hash := TeamBytesDigest([]byte(token))
	if subtle.ConstantTimeCompare([]byte(hash), []byte(grant.TokenHash)) != 1 {
		return nil, nil, nil, denied
	}
	lockedRun, err := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), grant.RunID)
	if err != nil {
		var protocol *dto.TeamProtocolError
		if errors.As(err, &protocol) {
			return nil, nil, nil, err
		}
		return nil, nil, nil, denied
	}
	run := *lockedRun
	// The first lookup resolves identity only. A locking current read after
	// acquiring the run locks observes a revocation that raced admission,
	// including under MySQL REPEATABLE READ.
	grant = model.TeamGrant{}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", grantID, run.ID).First(&grant).Error; err != nil {
		return nil, nil, nil, denied
	}
	if subtle.ConstantTimeCompare([]byte(hash), []byte(grant.TokenHash)) != 1 || grant.State != "active" || grant.ExpiresAt <= time.Now().Unix() {
		return nil, nil, nil, denied
	}
	if grant.ReportCorrectionSuccessorID != "" && (grant.ReportCorrectionID == "" || grant.TransportRecoveryID != "" || grant.FlowCheckID != "") {
		return nil, nil, nil, reportSuccessorDenied()
	}
	if (grant.ReportCorrectionID != "" || grant.ReportCorrectionSuccessorID != "") && !allowReportCorrection {
		return nil, nil, nil, reportCorrectionDenied()
	}
	if grant.FlowCheckID != "" {
		task, _, e := validateTeamFlowGrantTx(tx, run, grant, clientID)
		return &grant, &run, task, e
	}
	if run.State != "running" || run.Version != grant.RunVersion || run.WorkerEpoch != grant.WorkerEpoch || run.ClientInstanceID != clientID {
		return nil, nil, nil, denied
	}
	var task model.TeamTask
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", grant.TaskID, run.ID).First(&task).Error; err != nil {
		return nil, nil, nil, err
	}
	if task.WorkerEpoch != grant.WorkerEpoch || task.State != "running" && task.State != "waiting_tool" {
		return nil, nil, nil, denied
	}
	if recovery, err := readTeamRoleTransportRecoveryTx(tx, grant, run, task, true); err != nil {
		return nil, nil, nil, err
	} else if recovery != nil && !allowReportCorrection && recovery.FirstModelStepID == "" {
		return nil, nil, nil, roleTransportRecoveryDenied()
	}
	if err := ValidateExpertTaskClaimLocked(tx, run, task); err != nil {
		return nil, nil, nil, err
	}
	bindings, err := authorizeTeamVisualTaskTx(tx, run, task, grant.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	if (len(bindings) == 0 && grant.VisualBindingDigest != "") || (len(bindings) > 0 && grant.VisualBindingDigest != bindings[0].BindingDigest) {
		return nil, nil, nil, teamVisualProtectionClosed()
	}
	return &grant, &run, &task, nil
}

// Renewal keeps the same task and operation identities. It never starts a new
// worker or treats the old lease expiry as proof that its tools have stopped.
func (s TeamRunService) RenewGrant(ctx context.Context, owner TeamOwner, runID, grantID, token, clientID string) (*dto.TeamExecutionGrant, error) {
	// Resolve the grant only after owner isolation; this read never authorizes it.
	if _, err := s.Read(ctx, owner, runID); err != nil {
		return nil, err
	}
	var original model.TeamGrant
	if err := s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", grantID, runID).First(&original).Error; err != nil {
		return nil, teamProtocolError("team_grant_denied", 409, "execution grant cannot be renewed")
	}
	if original.FlowCheckID != "" {
		return nil, teamFlowExecutionError("fixed_deadline")
	}
	if original.ReportCorrectionID != "" {
		return nil, reportCorrectionDenied()
	}
	if original.TransportRecoveryID != "" {
		return s.renewRoleTransportRecovery(ctx, owner, original, token, clientID)
	}
	prepared, err := s.ReadRoleBundle(ctx, owner, runID, original.TaskID)
	if err != nil {
		return nil, err
	}
	bundle := &prepared.Bundle
	var spec dto.TeamPlannedTask
	if err = common.Unmarshal([]byte(prepared.Task.Specification), &spec); err != nil {
		return nil, err
	}
	var result dto.TeamExecutionGrant
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		lockedRun, err := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), runID)
		if err != nil {
			return err
		}
		run := *lockedRun
		denied := teamProtocolError("team_grant_denied", 409, "execution grant cannot be renewed")
		if run.State != "running" || run.ClientInstanceID != clientID {
			return denied
		}
		var grant model.TeamGrant
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", grantID, runID).First(&grant).Error; err != nil {
			return denied
		}
		hash := TeamBytesDigest([]byte(token))
		if subtle.ConstantTimeCompare([]byte(hash), []byte(grant.TokenHash)) != 1 || grant.State != "active" || grant.RunVersion != run.Version || grant.WorkerEpoch != run.WorkerEpoch {
			return denied
		}
		var task model.TeamTask
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", grant.TaskID, run.ID).First(&task).Error; err != nil {
			return err
		}
		if task.WorkerEpoch != run.WorkerEpoch || task.State != "running" && task.State != "waiting_tool" {
			return denied
		}
		if err := prepared.ValidateLocked(tx, run, task); err != nil {
			return err
		}
		bindings, err := authorizeTeamVisualTaskTx(tx, run, task, grant.ID)
		if err != nil {
			return err
		}
		if (len(bindings) == 0 && grant.VisualBindingDigest != "") || (len(bindings) > 0 && grant.VisualBindingDigest != bindings[0].BindingDigest) {
			return teamVisualProtectionClosed()
		}
		if bundle.Deadline <= time.Now().Unix() {
			return teamProtocolError("team_role_quote_expired", 409, "role execution quote or deadline has expired")
		}
		if err := authorizeTeamRoleLifetime(*bundle); err != nil {
			return err
		}
		grant.ExpiresAt = teamRoleGrantExpiry(*bundle, time.Now().Unix())
		if err := tx.Save(&grant).Error; err != nil {
			return err
		}
		result = dto.TeamExecutionGrant{GrantID: grant.ID, DispatchID: grant.DispatchID, Token: token, RunID: run.ID, TaskID: task.ID, RoleKey: task.RoleKey, Model: task.Model, ReasoningEffort: task.ReasoningEffort, WorkerEpoch: run.WorkerEpoch, RunVersion: run.Version, ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, CapabilitiesDigest: run.CapabilitiesDigest, ExpiresAt: grant.ExpiresAt, AllowedTools: spec.AllowedTools, WritePaths: spec.WritePaths}
		result.BundleDigest = bundle.Digest
		observeTeamRoleLifetime(&result, *bundle)
		result.VisualExecution = teamVisualExecutionDescriptor(grant.VisualBindingDigest)
		return nil
	})
	return &result, err
}

func (s TeamRunService) ReserveModelStep(ctx context.Context, owner TeamOwner, grantID, token, clientID, idempotencyKey string, request []byte, reserveQuota int64) (*model.TeamModelStep, error) {
	if !validTeamIdentifier(idempotencyKey) || len(request) > dto.TeamContextByteBudget || reserveQuota < 0 {
		return nil, teamProtocolError("team_step_invalid", 400, "invalid model step reservation")
	}
	digest, err := TeamJSONDigest(request)
	if err != nil {
		return nil, teamProtocolError("team_step_invalid", 400, "invalid model step request")
	}
	var step model.TeamModelStep
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		grant, run, task, err := validateTeamGrantTx(tx, owner, grantID, token, clientID)
		if err != nil {
			return err
		}
		if grant.FlowCheckID != "" {
			return teamFlowExecutionError("trusted_relay_required")
		}
		if grant.TransportRecoveryID != "" {
			return roleTransportRecoveryDenied() // Recovery must use the bound role relay.
		}
		var body struct {
			Model     string `json:"model"`
			Reasoning struct {
				Effort string `json:"effort"`
			} `json:"reasoning"`
		}
		if common.Unmarshal(request, &body) != nil || body.Model != task.Model || body.Reasoning.Effort != task.ReasoningEffort {
			return teamProtocolError("team_model_mismatch", 409, "model step does not match the assigned role")
		}
		err = tx.Where("run_id = ? AND idempotency_key = ?", run.ID, idempotencyKey).First(&step).Error
		if err == nil {
			if step.RequestDigest != digest || step.TaskID != task.ID || step.GrantID != grantID || step.ReservedQuota != reserveQuota {
				return teamProtocolError("team_idempotency_conflict", 409, "model step was used for different input")
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if task.StartedModelSteps >= task.MaxModelSteps {
			return teamProtocolError("team_budget_exhausted", 409, "team execution budget is exhausted")
		}
		if err = validateTeamWorkstreamBudget(tx, *run, reserveQuota); err != nil {
			return err
		}
		run.StartedModelSteps++
		run.ReservedQuota += reserveQuota
		run.UpdatedAt = time.Now().Unix()
		if err = tx.Save(run).Error; err != nil {
			return err
		}
		if err = tx.Model(&model.TeamTask{}).Where("id = ?", task.ID).Update("started_model_steps", task.StartedModelSteps+1).Error; err != nil {
			return err
		}
		step = model.TeamModelStep{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, GrantID: grantID, IdempotencyKey: idempotencyKey, RequestDigest: digest, RequestJSON: model.TeamDocument(request), State: "reserved", ReservedQuota: reserveQuota, CreatedAt: time.Now().Unix(), UpdatedAt: time.Now().Unix()}
		step.Sequence = run.StartedModelSteps
		if err = tx.Create(&step).Error; err != nil {
			return err
		}
		return appendTeamRunEvent(tx, run, "model_step.reserved", map[string]any{"step_id": step.ID, "task_id": task.ID})
	})
	return &step, err
}

// The network sender must win this transition immediately before sending.
// A repeated key in sent/unknown cannot start another upstream call.
func (s TeamRunService) BeginModelSend(ctx context.Context, owner TeamOwner, grantID, token, clientID, stepID string) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		grant, run, task, err := validateTeamGrantTx(tx, owner, grantID, token, clientID)
		if err != nil {
			return err
		}
		if grant.FlowCheckID != "" {
			return teamFlowExecutionError("trusted_relay_required")
		}
		if teamAutomaticPatrolTask(*task) {
			if err := requireTeamPatrolActivity(tx, run.UserID, time.Now().Unix()); err != nil {
				return err
			}
		}
		changed := tx.Model(&model.TeamModelStep{}).Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ? AND state = ?", stepID, run.ID, task.ID, grantID, "reserved").Updates(map[string]any{"state": "sent", "updated_at": time.Now().Unix()})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return teamProtocolError("team_step_already_sent", 409, "model step cannot be sent again")
		}
		return nil
	})
}

// Called by the trusted Relay completion observer, never by a client billing
// field. A full response alone is insufficient for a stream without terminal.
func (s TeamRunService) FinishModelStep(ctx context.Context, owner TeamOwner, stepID string, response []byte, terminalSeen bool, outcome string, actualQuota int64) (completionErr error) {
	var affectedRunID string
	defer func() {
		if completionErr == nil {
			notifyTeamStoppedWorkstreams(s.DB, affectedRunID)
		}
	}()
	if actualQuota < 0 || actualQuota > 2147483647 || len(response) > dto.TeamContextByteBudget || outcome != "completed" && outcome != "failed" && outcome != "unknown" {
		return teamProtocolError("team_step_invalid", 400, "invalid model completion")
	}
	if outcome == "completed" {
		var completed struct {
			Status string            `json:"status"`
			Output []json.RawMessage `json:"output"`
		}
		if !terminalSeen || common.Unmarshal(response, &completed) != nil || completed.Status != "completed" || completed.Output == nil {
			outcome = "unknown"
			response = nil
		}
	} else {
		response = nil
	}
	digest := ""
	if len(response) > 0 {
		var err error
		digest, err = TeamJSONDigest(response)
		if err != nil {
			return err
		}
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var step model.TeamModelStep
		if err := tx.Where("id = ?", stepID).First(&step).Error; err != nil {
			return err
		}
		affectedRunID = step.RunID
		var run model.TeamRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", step.RunID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&run).Error; err != nil {
			return err
		}
		// Reread under the run lock: two observers cannot settle twice.
		step = model.TeamModelStep{}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", stepID).First(&step).Error; err != nil {
			return err
		}
		if step.FlowCheckID != "" {
			return teamFlowExecutionError("trusted_relay_required")
		}
		if step.State != "sent" && step.State != "unknown" {
			if step.State == outcome && step.ResponseDigest == digest && step.ActualQuota == actualQuota {
				return nil
			}
			return teamProtocolError("team_step_conflict", 409, "model completion conflicts with the recorded outcome")
		}
		if outcome == "unknown" {
			if step.State == "unknown" {
				return nil
			}
			step.State = "unknown"
			step.UpdatedAt = time.Now().Unix()
			if err := tx.Save(&step).Error; err != nil {
				return err
			}
			if run.State == "running" {
				run.State = "paused"
				if err := tx.Save(&run).Error; err != nil {
					return err
				}
			}
			return appendTeamRunEvent(tx, &run, "model_step.unknown", map[string]any{"step_id": step.ID})
		}
		var grant model.TeamGrant
		if err := tx.Where("id = ?", step.GrantID).First(&grant).Error; err != nil {
			return err
		}
		state := outcome
		if outcome == "completed" && (run.WorkerEpoch != grant.WorkerEpoch || run.Version != grant.RunVersion || run.State == "cancel_requested" || run.State == "canceled") {
			state = "discarded"
			response = nil
			digest = ""
		}
		step.State = state
		step.ActualQuota = actualQuota
		step.ResponseJSON = model.TeamDocument(response)
		step.ResponseDigest = digest
		step.UpdatedAt = time.Now().Unix()
		run.ReservedQuota -= step.ReservedQuota
		run.SettledQuota += actualQuota
		if run.ReservedQuota < 0 {
			return teamProtocolError("team_accounting_conflict", 409, "model budget ledger needs reconciliation")
		}
		if run.SettledQuota+run.ReservedQuota > run.MaxCostQuota && run.State == "running" {
			run.State = "paused"
		}
		if err := tx.Save(&step).Error; err != nil {
			return err
		}
		if _, err := finishTeamPatrolControlStep(tx, &run, step); err != nil {
			return err
		}
		if err := tx.Save(&run).Error; err != nil {
			return err
		}
		return appendTeamRunEvent(tx, &run, "model_step.finished", map[string]any{"step_id": step.ID, "outcome": state, "charged_quota": actualQuota})
	})
}

func (s TeamRunService) AdmitToolOperation(ctx context.Context, owner TeamOwner, grantID, token, clientID, operationKey, toolName string, request []byte) (*model.TeamToolOperation, error) {
	if !validTeamIdentifier(operationKey) || len(request) > dto.TeamContextByteBudget {
		return nil, teamProtocolError("team_operation_invalid", 400, "invalid tool operation")
	}
	if toolName == TeamCommandTestTool || toolName == "team_command_test_v1" {
		return s.admitTeamCommandTestOperation(ctx, owner, grantID, token, clientID, operationKey, request)
	}
	if toolName == teamImageVerificationTool && isTeamImageSelfRequest(request) {
		return s.admitTeamImageSelfOperation(ctx, owner, grantID, token, clientID, operationKey, toolName, request)
	}
	if toolName == teamTaskFileTool {
		return s.admitTeamTaskFileOperation(ctx, owner, grantID, token, clientID, operationKey, request)
	}
	digest, err := TeamJSONDigest(request)
	if err != nil {
		return nil, err
	}
	var operation model.TeamToolOperation
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		grant, run, task, err := validateTeamGrantTx(tx, owner, grantID, token, clientID)
		if err != nil {
			return err
		}
		var spec dto.TeamPlannedTask
		if err = common.Unmarshal([]byte(task.Specification), &spec); err != nil {
			return err
		}
		allowed := false
		for _, tool := range spec.AllowedTools {
			if tool == toolName {
				allowed = true
				break
			}
		}
		if !allowed {
			return teamProtocolError("team_tool_denied", 403, "tool is outside the execution grant")
		}
		if err = requireTeamDesignIntakeBeforeTool(tx, *run, *task, toolName); err != nil {
			return err
		}
		designWrite, err := admitTeamDesignWrite(spec, toolName, request)
		if err != nil {
			return err
		}
		if spec.Purpose == teamDesignDocumentPurpose {
			if _, _, err = readTeamDesignTask(tx, *run, *task); err != nil {
				return err
			}
		}
		contextWrite, err := admitTeamContextOutputWrite(spec, toolName, request)
		if err != nil {
			return err
		}
		if err = validateTeamVisualContextWriteTx(tx, *run, contextWrite); err != nil {
			return err
		}
		if err = validateTeamVisualToolAuthorizationTx(tx, *run, *task, *grant, toolName, request); err != nil {
			return err
		}
		if isTeamImageOperation(toolName) {
			if err = validateTeamImageOperationAdmission(toolName, request, spec.WritePaths); err != nil {
				return err
			}
		}
		if toolName == teamImageVerificationTool {
			bundle, _, e := readTeamBundle(tx, *run, *task)
			if e != nil {
				return e
			}
			if _, e = selectTeamImageVerificationBinding(*bundle, request); e != nil {
				return e
			}
			frozen := model.TeamDocument(request)
			probe := model.TeamToolOperation{RunID: run.ID, TaskID: task.ID, GrantID: grantID, ToolName: toolName, RequestJSON: &frozen, RequestDigest: digest}
			if _, e = validateTeamImageVerificationOperation(tx, probe, []byte(`{}`), "admitted"); e != nil {
				return e
			}
		}
		if toolName == teamVisualPixelTool {
			frozen := model.TeamDocument(request)
			probe := model.TeamToolOperation{RunID: run.ID, TaskID: task.ID, GrantID: grantID, ToolName: toolName, RequestJSON: &frozen, RequestDigest: digest}
			if _, e := validateTeamVisualPixelOperation(tx, probe, nil, "admitted"); e != nil {
				return e
			}
		}
		if toolName == teamVisualCompositionTool {
			frozen := model.TeamDocument(request)
			probe := model.TeamToolOperation{RunID: run.ID, TaskID: task.ID, GrantID: grantID, ToolName: toolName, RequestJSON: &frozen, RequestDigest: digest, VisualBindingDigest: grant.VisualBindingDigest}
			if _, e := validateTeamVisualCompositionOperation(tx, probe, nil, "admitted"); e != nil {
				return e
			}
		}
		if toolName == teamRuntimeCandidateTool {
			frozen := model.TeamDocument(request)
			probe := model.TeamToolOperation{RunID: run.ID, TaskID: task.ID, GrantID: grantID, ToolName: toolName, RequestJSON: &frozen, RequestDigest: digest}
			if _, e := validateTeamRuntimeCandidateOperation(tx, probe, nil, "admitted"); e != nil {
				return e
			}
		}
		if toolName == teamRuntimePageCaptureTool {
			frozen := model.TeamDocument(request)
			probe := model.TeamToolOperation{RunID: run.ID, TaskID: task.ID, GrantID: grantID, ToolName: toolName, RequestJSON: &frozen, RequestDigest: digest, VisualBindingDigest: grant.VisualBindingDigest}
			if _, e := validateTeamRuntimePageCaptureOperation(tx, probe, nil, "admitted"); e != nil {
				return e
			}
		}
		if toolName == teamDecompositionPrepareTool {
			frozen := model.TeamDocument(request)
			probe := model.TeamToolOperation{RunID: run.ID, TaskID: task.ID, GrantID: grantID, ToolName: toolName, RequestJSON: &frozen, RequestDigest: digest}
			if err := validateTeamDecompositionPrepareOperation(tx, probe, nil, "admitted"); err != nil {
				return err
			}
		}
		err = tx.Where("run_id = ? AND operation_key = ?", run.ID, operationKey).First(&operation).Error
		if err == nil {
			if operation.GrantID != grantID || operation.RequestDigest != digest || operation.ToolName != toolName {
				return teamProtocolError("team_idempotency_conflict", 409, "tool operation key has different input")
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		operation = model.TeamToolOperation{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, GrantID: grantID, OperationKey: operationKey, ToolName: toolName, RequestDigest: digest, State: "admitted", CreatedAt: time.Now().Unix(), UpdatedAt: time.Now().Unix()}
		captureSourceWrite := false
		if isTeamContextOutputTool(toolName) {
			captureSourceWrite, err = teamRuntimePageCaptureSourceWriteCapability(tx, *task)
			if err != nil {
				return err
			}
		}
		if isTeamVisualControlledWrite(toolName) {
			operation.VisualBindingDigest = grant.VisualBindingDigest
		}
		if isTeamImageOperation(toolName) || captureSourceWrite || toolName == teamImageVerificationTool || toolName == teamVisualPixelTool || toolName == teamRuntimeCandidateTool || toolName == teamDecompositionPrepareTool || contextWrite != nil || designWrite != nil || operation.VisualBindingDigest != "" {
			frozen := model.TeamDocument(request)
			operation.RequestJSON = &frozen
		}
		return tx.Create(&operation).Error
	})
	return &operation, err
}

// The authenticated client journal supplies facts; an expired/revoked grant
// may still report its already-admitted operation, but may not admit a new one.
func (s TeamRunService) RecordToolResult(ctx context.Context, owner TeamOwner, operationID, clientID string, result []byte, state string) error {
	if state != "completed" && state != "failed" && state != "canceled" && state != "unknown" || len(result) > dto.TeamContextByteBudget {
		return teamProtocolError("team_operation_invalid", 400, "invalid tool result")
	}
	digest, err := TeamJSONDigest(result)
	if err != nil {
		return err
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var operation model.TeamToolOperation
		if err := tx.Where("id = ?", operationID).First(&operation).Error; err != nil {
			return err
		}
		var run model.TeamRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND client_instance_id = ?", operation.RunID, teamScopeKey(owner.UserID, owner.AnswerUserID), clientID).First(&run).Error; err != nil {
			return err
		}
		operation = model.TeamToolOperation{}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", operationID).First(&operation).Error; err != nil {
			return err
		}
		if err := validateTeamVisualOperationResultStart(tx, operation, state); err != nil {
			return err
		}
		if isTeamImageOperation(operation.ToolName) {
			if _, err := validateTeamImageOperationResult(operation, result, state); err != nil {
				return err
			}
		}
		if operation.ToolName == teamImageVerificationTool {
			if _, err := validateTeamImageVerificationJournal(tx, operation, result, state); err != nil {
				return err
			}
		}
		if operation.ToolName == teamTaskFileTool {
			if _, err := validateTeamTaskFileOperation(tx, operation, result, state); err != nil {
				return err
			}
		}
		if operation.ToolName == TeamCommandTestTool {
			if _, err := validateTeamCommandTestOperation(tx, operation, result, state); err != nil {
				return err
			}
			// An ACK retry of a saved unknown observation is facts-only too.
			// Do not append another event or manufacture a new execution claim.
			if operation.State == state && operation.ResultDigest == digest {
				return nil
			}
		}
		if operation.ToolName == teamVisualPixelTool {
			if _, err := validateTeamVisualPixelOperation(tx, operation, result, state); err != nil {
				return err
			}
		}
		if operation.ToolName == teamVisualCompositionTool {
			if _, err := validateTeamVisualCompositionOperation(tx, operation, result, state); err != nil {
				return err
			}
		}
		if operation.ToolName == teamRuntimeCandidateTool {
			if _, err := validateTeamRuntimeCandidateOperation(tx, operation, result, state); err != nil {
				return err
			}
		}
		if operation.ToolName == teamRuntimePageCaptureTool {
			if _, err := validateTeamRuntimePageCaptureOperation(tx, operation, result, state); err != nil {
				return err
			}
			if operation.State == state && operation.ResultDigest == digest {
				return nil
			}
		}
		if operation.ToolName == teamDecompositionPrepareTool {
			if err := validateTeamDecompositionPrepareOperation(tx, operation, result, state); err != nil {
				return err
			}
		}
		if isTeamContextOutputTool(operation.ToolName) {
			if _, err := validateTeamContextOutputOperation(tx, operation, result, state); err != nil {
				return err
			}
		}
		if operation.State != "admitted" && operation.State != "unknown" {
			if operation.State == state && operation.ResultDigest == digest {
				return nil
			}
			return teamProtocolError("team_operation_conflict", 409, "tool result differs from the recorded outcome")
		}
		operation.State = state
		operation.ResultJSON = model.TeamDocument(result)
		operation.ResultDigest = digest
		operation.UpdatedAt = time.Now().Unix()
		if err := tx.Save(&operation).Error; err != nil {
			return err
		}
		return appendTeamRunEvent(tx, &run, "tool.result", map[string]any{"operation_id": operation.ID, "state": state})
	})
}

// This is an explicit journal reconciliation, never timeout-based success.
func (s TeamRunService) ReconcileQuiescence(ctx context.Context, owner TeamOwner, runID, clientID string) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		locked, _, err := lockTeamWorkstreamRunScope(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), runID)
		if err != nil {
			return err
		}
		run := *locked
		if run.ClientInstanceID != clientID {
			return teamProtocolError("team_grant_denied", 409, "run belongs to another registered client")
		}
		if run.WorkstreamKind == "intake" && run.State == "needs_rebase" {
			pending, err := reconcileStoppedTeamIntakeTx(tx, &run)
			if err != nil {
				return err
			}
			if pending {
				return teamProtocolError("team_operations_unresolved", 409, "workstream operations are still unresolved")
			}
			return nil
		}
		if run.State != "awaiting_quiescence" && run.State != "cancel_requested" {
			return teamProtocolError("team_run_conflict", 409, "run is not waiting for operation reconciliation")
		}
		if run.ParentRunID == "" {
			pending, err := stopTeamDirectIntakesTx(tx, &run)
			if err != nil {
				return err
			}
			if pending {
				return teamProtocolError("team_operations_unresolved", 409, "child workstream operations are still unresolved")
			}
		}
		reserved, pending, err := readTeamOperationQuiescenceTx(tx, run.ID)
		if err != nil {
			return err
		}
		if pending {
			return teamProtocolError("team_operations_unresolved", 409, "model or tool operations are still unresolved")
		}
		for _, step := range reserved {
			if step.ReservedQuota < 0 || step.ReservedQuota > run.ReservedQuota {
				return teamProtocolError("team_accounting_conflict", 409, "model budget ledger needs reconciliation")
			}
			run.ReservedQuota -= step.ReservedQuota
		}
		if run.ReservedQuota < 0 {
			return teamProtocolError("team_accounting_conflict", 409, "model budget ledger needs reconciliation")
		}
		if err := tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND state = ?", runID, "reserved").Update("state", "canceled").Error; err != nil {
			return err
		}
		if err := tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND state = ?", runID, "prepared").Update("state", "canceled").Error; err != nil {
			return err
		}
		if handled, err := reconcileTeamContextContinuationTx(tx, &run); handled || err != nil {
			return err
		}
		if err := tx.Model(&model.TeamTask{}).Where("run_id = ? AND state NOT IN ?", runID, []string{"succeeded", "canceled", "failed"}).Updates(map[string]any{"state": "canceled", "next_action": "none", "waiting_reason": "", "next_check_at": 0}).Error; err != nil {
			return err
		}
		if err := cancelTeamQuiescedDispatchesTx(tx, run); err != nil {
			return err
		}
		if run.State == "cancel_requested" {
			if err := cancelTeamTaskResultReviewsTx(tx, run, time.Now().Unix()); err != nil {
				return err
			}
			run.State = "canceled"
			if err := settleTeamProjectCarryoverTx(tx, &run); err != nil {
				return err
			}
			if err := tx.Model(&model.TeamProject{}).Where("id = ? AND active_run_id = ?", run.ProjectID, run.ID).Updates(map[string]any{"active_run_id": "", "version": gorm.Expr("version + ?", 1)}).Error; err != nil {
				return err
			}
		} else {
			run.State = "planning"
		}
		if err := tx.Save(&run).Error; err != nil {
			return err
		}
		return appendTeamRunEvent(tx, &run, "run.quiescent", map[string]any{"state": run.State})
	})
}
