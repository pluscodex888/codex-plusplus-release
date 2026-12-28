package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type TeamRunService struct {
	DB *gorm.DB
	// Internal authority only: production has no registered command-test
	// runtime provider yet. Neither a context capability nor model arguments
	// can populate this dependency. A nil provider keeps execution unavailable.
	commandTestRuntime func(context.Context, teamCommandTestRuntimeScope) (*teamCommandTestRuntimeRegistration, error)
}

func (s TeamRunService) Read(ctx context.Context, owner TeamOwner, runID string) (*model.TeamRun, error) {
	var run model.TeamRun
	if owner.UserID <= 0 || owner.AnswerUserID == "" {
		return nil, teamProtocolError("team_auth_required", 401, "authenticated owner is required")
	}
	err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ?", runID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, teamProtocolError("team_run_not_found", 404, "team run was not found")
	}
	return &run, err
}

func (s TeamRunService) Start(ctx context.Context, owner TeamOwner, request dto.TeamStartRequest) (*dto.TeamRunAccepted, error) {
	if !validTeamIdentifier(request.ClientTurnID) || !validTeamIdentifier(request.IdempotencyKey) || request.MaxModelSteps < 0 || request.MaxModelSteps > 100 || request.MaxCostQuota < 0 || request.MaxCostQuota > math.MaxInt32 || len(request.BudgetPolicyVersion) > 64 || len(request.Input) == 0 || len(request.Input) > dto.TeamHistoryByteBudget {
		return nil, teamProtocolError("team_run_invalid", 400, "invalid team turn or execution budget")
	}
	if common.ValidateJSONNoDuplicateObjectKeys(request.Input) != nil {
		return nil, teamProtocolError("team_run_invalid", 400, "invalid team turn input")
	}
	receipt, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, request.ContextReceiptID)
	if err != nil {
		return nil, err
	}
	if receipt.ClientTurnID != request.ClientTurnID {
		return nil, teamProtocolError("team_run_invalid", 400, "context belongs to another client turn")
	}
	if request.Model != "team:"+strconv.FormatInt(receipt.TeamID, 10) {
		return nil, teamProtocolError("team_model_mismatch", 409, "selected team does not match the context snapshot")
	}
	var envelope dto.TeamContextEnvelope
	if err = common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope); err != nil {
		return nil, err
	}
	if err = validateTeamCarryover(&envelope); err != nil {
		return nil, err
	}
	goalAnchorDigest, err := teamGoalAnchorDigest(envelope)
	if err != nil {
		return nil, err
	}
	raw, err := common.Marshal(request)
	if err != nil {
		return nil, err
	}
	digest, err := TeamJSONDigest(raw)
	if err != nil {
		return nil, err
	}
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	var existing model.TeamRunTurn
	err = s.DB.WithContext(ctx).Where("owner_key = ? AND project_id = ? AND session_id = ? AND (idempotency_key = ? OR client_turn_id = ?)", ownerKey, receipt.ProjectID, receipt.SessionID, request.IdempotencyKey, request.ClientTurnID).First(&existing).Error
	if err == nil {
		return s.replayTurn(ctx, owner, existing, digest)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	// Idempotency is based on the original request. A successful turn remains
	// replayable after the administrator changes the advertised default policy.
	if err = resolveTeamBudget(&request); err != nil {
		return nil, err
	}
	if request.WorkstreamProtocol != "" || request.ParentRunID != "" {
		return s.startTeamIntake(ctx, owner, request, *receipt, envelope, digest)
	}
	// Capture the current immutable configuration before short state transaction.
	var snapshot model.TeamExecutionSnapshot
	err = s.DB.WithContext(ctx).Table("team_execution_snapshots AS snapshot").Select("snapshot.*").Joins("JOIN teams ON teams.id = snapshot.team_id AND teams.execution_config_revision = snapshot.execution_config_revision").Where("teams.id = ? AND teams.user_id = ?", receipt.TeamID, owner.UserID).Take(&snapshot).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, teamProtocolError("team_config_unavailable", 409, "team execution configuration is not initialized")
	}
	if err != nil {
		return nil, err
	}
	if TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest {
		return nil, model.ErrTeamSnapshotInvalid
	}
	var labels []model.TeamRole
	if err = s.DB.WithContext(ctx).Where("team_id = ?", receipt.TeamID).Order("sort_order, role_key").Find(&labels).Error; err != nil {
		return nil, err
	}
	labelMap := map[string]string{}
	for _, role := range labels {
		labelMap[role.RoleKey] = role.DisplayName()
	}
	labelsJSON, err := common.Marshal(labelMap)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	turn := model.TeamRunTurn{ID: common.GetUUID(), OwnerKey: ownerKey, ProjectID: receipt.ProjectID, SessionID: receipt.SessionID, IdempotencyKey: request.IdempotencyKey, ClientTurnID: request.ClientTurnID, InputSnapshotID: receipt.ID, RequestDigest: digest, InputJSON: model.TeamDocument(request.Input), CreatedAt: now}
	var result dto.TeamRunAccepted
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var project model.TeamProject
		if err := tx.Where("id = ? AND owner_key = ?", receipt.ProjectID, ownerKey).First(&project).Error; err != nil {
			return err
		}
		if !carryoverMatchesProject(envelope, project) {
			return teamProtocolError("team_carryover_rebind", 409, "existing-project carryover does not match the server admission")
		}
		if project.CarryoverSourceProjectID != "" {
			if err := claimTeamCarryoverSourceTx(tx, project); err != nil {
				return err
			}
			remaining := project.CarryoverMaxAdditionalRequests - project.CarryoverConsumedRequests
			if remaining < 1 {
				return teamProtocolError("team_carryover_source_exhausted", 409, "continuation request budget is exhausted")
			}
			if request.MaxModelSteps > remaining {
				request.MaxModelSteps = remaining
			}
		}
		// Stale snapshots are not execution authorization even when readable.
		var binding model.TeamWorkspaceBinding
		if err := tx.Where("id = ? AND owner_key = ? AND latest_receipt_id = ?", receipt.BindingID, ownerKey, receipt.ID).First(&binding).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return teamProtocolError("team_context_conflict", 409, "context changed before execution")
			}
			return err
		}
		var run model.TeamRun
		if project.ActiveRunID != "" {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", project.ActiveRunID, ownerKey).First(&run).Error; err != nil {
				return err
			}
			// Match terminal transitions' lock order: run before project. The
			// initial unlocked lookup is only a hint; recheck after acquiring both.
			var lockedProject model.TeamProject
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", project.ID, ownerKey).First(&lockedProject).Error; err != nil {
				return err
			}
			if lockedProject.ActiveRunID != run.ID || lockedProject.Version != project.Version {
				return teamProtocolError("team_project_busy", 409, "project run changed; retry using the existing idempotency key")
			}
			if run.BindingID != receipt.BindingID || run.SessionID != receipt.SessionID {
				return teamProtocolError("team_project_busy", 409, "project has an active run in another session or workspace")
			}
			if run.State == "cancel_requested" {
				return teamProtocolError("team_run_stopping", 409, "team run is stopping")
			}
			if project.CarryoverSourceProjectID != "" && (run.SourceProjectRef != project.CarryoverSourceProjectID || run.OriginalConsumedRequests != project.CarryoverOriginalConsumed || run.MaxAdditionalRequests != project.CarryoverMaxAdditionalRequests-project.CarryoverConsumedRequests) {
				return teamProtocolError("team_carryover_rebind", 409, "existing-project carryover cannot be changed after admission")
			}
			turn.Amendment = true
			if err := cancelTeamContextContinuationTx(tx, &run); err != nil {
				return err
			}
			run.Version++
			run.WorkerEpoch++
			run.State = "awaiting_quiescence"
			if err := tx.Model(&model.TeamGrant{}).Where("run_id = ? AND state = ?", run.ID, "active").Update("state", "revoked").Error; err != nil {
				return err
			}
			if err := tx.Model(&model.TeamTask{}).Where("run_id = ? AND state NOT IN ?", run.ID, []string{"succeeded", "failed", "canceled"}).Updates(map[string]any{"next_action": "reconcile_operations", "waiting_reason": "new_user_turn"}).Error; err != nil {
				return err
			}
			// User amendments fence old work; no automatic replay of in-flight effects.
			run.InputSnapshotID = receipt.ID
			run.GoalAnchorDigest = goalAnchorDigest
			run.CapabilitiesDigest = envelope.CapabilitiesDigest
			run.LatestTurnID = turn.ID
			run.UpdatedAt = now
			if err := tx.Save(&run).Error; err != nil {
				return err
			}
		} else {
			sourceRef, originalConsumed, maxAdditional := carryoverRunFields(project)
			run = model.TeamRun{ID: common.GetUUID(), OwnerKey: ownerKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: receipt.TeamID, ProjectID: receipt.ProjectID, SourceProjectRef: sourceRef, OriginalConsumedRequests: originalConsumed, MaxAdditionalRequests: maxAdditional, BindingID: receipt.BindingID, SessionID: receipt.SessionID, ClientInstanceID: envelope.ClientInstanceID, WorkspaceID: envelope.WorkspaceID, WorkspaceEpoch: envelope.WorkspaceEpoch, CapabilitiesDigest: envelope.CapabilitiesDigest, InputSnapshotID: receipt.ID, GoalAnchorDigest: goalAnchorDigest, ConfigSnapshotID: snapshot.ID, ConfigSnapshotDigest: snapshot.Digest, LabelsJSON: model.TeamDocument(labelsJSON), State: "planning", Version: 1, WorkerEpoch: 1, LatestTurnID: turn.ID, MaxModelSteps: request.MaxModelSteps, MaxCostQuota: request.MaxCostQuota, BudgetPolicyVersion: request.BudgetPolicyVersion, CreatedAt: now, UpdatedAt: now}
			if err := tx.Create(&run).Error; err != nil {
				return err
			}
			updated := tx.Model(&model.TeamProject{}).Where("id = ? AND version = ? AND active_run_id = ?", project.ID, project.Version, "").Updates(map[string]any{"active_run_id": run.ID, "version": project.Version + 1})
			if updated.Error != nil {
				return updated.Error
			}
			if updated.RowsAffected != 1 {
				return teamProtocolError("team_project_busy", 409, "project has an active run")
			}
		}
		turn.RunID = run.ID
		turn.RunVersion = run.Version
		if err := tx.Create(&turn).Error; err != nil {
			return err
		}
		if err := appendTeamRunEvent(tx, &run, "turn.accepted", map[string]any{"turn_id": turn.ID, "amendment": turn.Amendment, "version": run.Version}); err != nil {
			return err
		}
		result = dto.TeamRunAccepted{RunID: run.ID, TurnID: turn.ID, State: run.State, Version: run.Version, Amendment: turn.Amendment}
		return nil
	})
	if err != nil {
		if lookup := s.DB.WithContext(ctx).Where("owner_key = ? AND project_id = ? AND session_id = ? AND (idempotency_key = ? OR client_turn_id = ?)", ownerKey, receipt.ProjectID, receipt.SessionID, request.IdempotencyKey, request.ClientTurnID).First(&existing); lookup.Error == nil {
			return s.replayTurn(ctx, owner, existing, digest)
		}
		return nil, err
	}
	if result.Amendment {
		notifyTeamStoppedWorkstreams(s.DB, result.RunID)
	}
	return &result, nil
}

func (s TeamRunService) replayTurn(ctx context.Context, owner TeamOwner, turn model.TeamRunTurn, digest string) (*dto.TeamRunAccepted, error) {
	if turn.RequestDigest != digest {
		return nil, teamProtocolError("team_idempotency_conflict", 409, "client turn was already used for different input")
	}
	run, err := s.Read(ctx, owner, turn.RunID)
	if err != nil {
		return nil, err
	}
	return &dto.TeamRunAccepted{RunID: run.ID, TurnID: turn.ID, Version: turn.RunVersion, State: run.State, Amendment: turn.Amendment, WorkstreamID: run.WorkstreamID, WorkstreamKind: run.WorkstreamKind, ParentRunID: run.ParentRunID}, nil
}

// Caller holds the run row (or has just inserted it). Event and state commit
// together; a disconnected watch can resume by its persisted cursor.
func appendTeamRunEvent(tx *gorm.DB, run *model.TeamRun, kind string, payload any) error {
	if err := applyTeamWorkstreamLifecycleTx(tx, run, kind); err != nil {
		return err
	}
	return persistTeamRunEventTx(tx, run, kind, payload)
}

// Stop propagation records child events through this primitive, without
// recursively invoking the lifecycle boundary or acquiring a parent lock.
func persistTeamRunEventTx(tx *gorm.DB, run *model.TeamRun, kind string, payload any) error {
	data, err := common.Marshal(payload)
	if err != nil {
		return err
	}
	run.EventSequence++
	if err = tx.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("event_sequence", run.EventSequence).Error; err != nil {
		return err
	}
	return tx.Create(&model.TeamRunEvent{RunID: run.ID, Sequence: run.EventSequence, Kind: kind, Payload: model.TeamDocument(data), CreatedAt: time.Now().Unix()}).Error
}

func (s TeamRunService) Events(ctx context.Context, owner TeamOwner, runID string, after int64) ([]model.TeamRunEvent, error) {
	if after < 0 {
		return nil, teamProtocolError("team_cursor_invalid", 400, "invalid event cursor")
	}
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	if after > run.EventSequence {
		return nil, teamProtocolError("team_cursor_invalid", 409, "event cursor is ahead of the committed sequence")
	}
	var events []model.TeamRunEvent
	err = s.DB.WithContext(ctx).Where("run_id = ? AND sequence > ?", runID, after).Order("sequence asc").Limit(200).Find(&events).Error
	return events, err
}

func (s TeamRunService) Cancel(ctx context.Context, owner TeamOwner, runID string) error {
	return teamLifecycleTransaction(ctx, s.DB, runID, func(tx *gorm.DB) error {
		var run model.TeamRun
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", runID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&run).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return teamProtocolError("team_run_not_found", 404, "team run was not found")
		}
		if err != nil {
			return err
		}
		if run.State == "cancel_requested" || run.State == "canceled" || run.State == "completed" || run.State == "failed" {
			_, err := stopTeamDirectIntakesTx(tx, &run)
			return err
		}
		run.State = "cancel_requested"
		if err = cancelTeamContextContinuationTx(tx, &run); err != nil {
			return err
		}
		run.Version++
		run.WorkerEpoch++
		run.UpdatedAt = time.Now().Unix()
		if err = tx.Save(&run).Error; err != nil {
			return err
		}
		if err = tx.Model(&model.TeamGrant{}).Where("run_id = ? AND state = ?", run.ID, "active").Update("state", "revoked").Error; err != nil {
			return err
		}
		if err = tx.Model(&model.TeamTask{}).Where("run_id = ? AND state NOT IN ?", run.ID, []string{"succeeded", "failed", "canceled"}).Updates(map[string]any{"next_action": "reconcile_operations", "waiting_reason": "cancel_requested"}).Error; err != nil {
			return err
		}
		return appendTeamRunEvent(tx, &run, "run.cancel_requested", map[string]any{"version": run.Version, "worker_epoch": run.WorkerEpoch})
	})
}

func ValidateTeamPlan(plan dto.TeamPlan, config model.TeamExecutionConfig, envelope dto.TeamContextEnvelope, contextID string, maxSteps int) error {
	return validateTeamPlanWithIssueRefs(plan, config, envelope, contextID, maxSteps, nil)
}

func validateTeamPlanWithIssueRefs(plan dto.TeamPlan, config model.TeamExecutionConfig, envelope dto.TeamContextEnvelope, contextID string, maxSteps int, issueRefs map[string]bool, decompositionContinuation ...bool) error {
	continuation := len(decompositionContinuation) > 0 && decompositionContinuation[0]
	return validateTeamPlanWithOptions(plan, config, envelope, contextID, maxSteps, issueRefs, continuation, false)
}

// validateTeamPlanWithOptions keeps the ordinary validator strict while
// allowing the authenticated stored-request path to preserve the admission
// rules of historical plans. The compatibility switch is deliberately not
// exposed through ValidateTeamPlan or live ProposePlan.
func validateTeamPlanWithOptions(plan dto.TeamPlan, config model.TeamExecutionConfig, envelope dto.TeamContextEnvelope, contextID string, maxSteps int, issueRefs map[string]bool, decompositionContinuation bool, preserveLegacySourceAdmission bool) error {
	invalid := teamProtocolError("team_plan_invalid", 422, "plan does not satisfy team roles, inputs, dependencies or budget")
	if err := validateTeamPlanIntent(plan.Intent); err != nil {
		return err
	}
	if plan.Version != 1 || len(plan.Summary) == 0 || len(plan.Summary) > 8000 {
		return invalid
	}
	if plan.Action != "create" && plan.Action != "continue" && plan.Action != "replan" && plan.Action != "respond" && plan.Action != "clarify" {
		return invalid
	}
	if plan.Action == "respond" || plan.Action == "clarify" {
		if len(plan.Tasks) != 0 {
			return invalid
		}
		return nil
	}
	if len(plan.Tasks) < 1 || len(plan.Tasks) > 32 {
		return invalid
	}
	roles := map[string]model.TeamExecutionRole{}
	for _, role := range config.Roles {
		roles[role.RoleKey] = role
	}
	var capabilities struct {
		Tools []string `json:"tools"`
	}
	if common.Unmarshal(envelope.ToolsCapabilities, &capabilities) != nil {
		return invalid
	}
	tools := map[string]bool{}
	for _, tool := range capabilities.Tools {
		tools[tool] = true
	}
	if err := validateTeamContextOutputsPlan(plan, envelope.ToolsCapabilities); err != nil {
		return err
	}
	if err := validateTeamVisualDesignDraftTasks(plan, config.TemplateKey); err != nil {
		return err
	}
	inputs := map[string]bool{"context:" + contextID: true}
	for _, file := range append(append([]dto.TeamContextFile{}, envelope.Constraints...), envelope.FileContext...) {
		if file.State == "loaded" {
			inputs["file:"+file.Path] = true
		}
	}
	if err := validateTeamComplexityRouting(plan, config, envelope, contextID, inputs, decompositionContinuation); err != nil {
		return err
	}
	tasks := map[string]dto.TeamPlannedTask{}
	total := 0
	for _, task := range plan.Tasks {
		role, ok := roles[task.RoleKey]
		if task.ParentTaskID != "" && !validTeamIdentifier(task.ParentTaskID) || task.ReplacesTaskID != "" && !validTeamIdentifier(task.ReplacesTaskID) || len(task.DecompositionReason) > 512 {
			return invalid
		}
		if err := validateTeamVisualExecutionRefs(task.VisualDesignRefs, config.TemplateKey); err != nil {
			return err
		}
		if !ok || role.EffectiveModel == "" || !validTeamIdentifier(task.TaskKey) || task.Goal == "" || len(task.Goal) > 8000 || len(task.AcceptanceCriteria) == 0 || len(task.InputRefs) == 0 || task.MaxModelSteps < 1 || task.MaxModelSteps > maxSteps {
			return invalid
		}
		if role.ActivationMode == "on_escalation" && task.EscalationReason == "" {
			return invalid
		}
		if task.ActivityKind != "" && !validTeamActivity(task.ActivityKind) {
			return invalid
		}
		if len(task.AcceptanceIDs) != 0 && len(task.AcceptanceIDs) != len(task.AcceptanceCriteria) {
			return invalid
		}
		ids, keys := map[string]bool{}, map[string]bool{}
		for _, id := range task.AcceptanceIDs {
			if !validTeamIdentifier(id) || ids[id] {
				return invalid
			}
			ids[id] = true
		}
		for _, binding := range task.InputBindings {
			if !validTeamIdentifier(binding.Key) || keys[binding.Key] || !teamStringContains(task.InputRefs, binding.Ref) {
				return invalid
			}
			keys[binding.Key] = true
		}
		if err := validateTeamImageAcceptancePlan(task, envelope); err != nil {
			return err
		}
		if err := validateTeamTaskFilePlan(task, envelope); err != nil {
			return err
		}
		if err := validateTeamSourceAcceptancePlan(task, envelope); err != nil {
			return err
		}
		for _, rule := range task.SourceAcceptanceRules {
			matched := false
			if plan.ContextContinuation != nil {
				for _, review := range plan.ContextContinuation.Reviews {
					matched = matched || review.ReviewTaskKey == task.TaskKey && rule.SourceRef == "continuation:"+review.SourceTaskID
				}
			}
			if !matched {
				return teamSourceAcceptanceInvalid()
			}
		}
		if err := validateTeamCommandAcceptancePlan(task, envelope); err != nil {
			return err
		}
		if err := validateTeamDecompositionPrepareTask(task, config); err != nil {
			return err
		}
		if _, exists := tasks[task.TaskKey]; exists {
			return invalid
		}
		tasks[task.TaskKey] = task
		total += task.MaxModelSteps
		if total > maxSteps {
			return invalid
		}
		for _, criterion := range task.AcceptanceCriteria {
			if strings.TrimSpace(criterion) == "" || len(criterion) > 2000 {
				return invalid
			}
		}
		for _, tool := range task.AllowedTools {
			if !tools[tool] {
				return invalid
			}
			if tool == teamRuntimePageCaptureTool && (config.TemplateKey != model.TeamTemplateHeavy || task.RoleKey != model.TeamRoleLeadArt && task.RoleKey != model.TeamRoleRegressionTesting || !hasTeamRuntimePageCaptureCapability(envelope.ToolsCapabilities)) {
				return teamRuntimePageCaptureError("capability_missing")
			}
		}
		for _, p := range task.WritePaths {
			if p == "" || path.IsAbs(p) || p == ".." || path.Clean(p) != p || strings.HasPrefix(p, "../") || strings.ContainsAny(p, "\\:\x00") {
				return invalid
			}
		}
	}
	for key, task := range tasks {
		deps := map[string]bool{}
		for _, dep := range task.Dependencies {
			if dep == key || deps[dep] {
				return invalid
			}
			if _, exists := tasks[dep]; !exists {
				return invalid
			}
			deps[dep] = true
		}
		for _, ref := range task.InputRefs {
			acceptedInput := teamAcceptedSourceID(ref) != ""
			if acceptedInput {
				acceptedInput = false
				for _, binding := range task.InputBindings {
					acceptedInput = acceptedInput || binding.Ref == ref
				}
			}
			ownedIssue := task.RoleKey == model.TeamRoleTechnicalExpert && ref == "issue:"+task.EscalationIssueID && issueRefs[ref]
			continuationInput := false
			if plan.ContextContinuation != nil {
				for _, review := range plan.ContextContinuation.Reviews {
					if review.ReviewTaskKey == task.TaskKey && ref == "continuation:"+review.SourceTaskID {
						continuationInput = true
					}
				}
			}
			if !inputs[ref] && !ownedIssue && !continuationInput && !acceptedInput && !(strings.HasPrefix(ref, "task:") && deps[strings.TrimPrefix(ref, "task:")]) {
				return invalid
			}
		}
	}
	// Kahn's algorithm also rejects cycles through more than two roles.
	remaining := map[string]int{}
	for key, task := range tasks {
		remaining[key] = len(task.Dependencies)
	}
	visited := 0
	for len(remaining) > 0 {
		ready := ""
		for key, n := range remaining {
			if n == 0 {
				ready = key
				break
			}
		}
		if ready == "" {
			return invalid
		}
		delete(remaining, ready)
		visited++
		for key := range remaining {
			for _, dep := range tasks[key].Dependencies {
				if dep == ready {
					remaining[key]--
				}
			}
		}
	}
	if visited != len(tasks) {
		return invalid
	}
	if err := validateTeamTaskFileSourceDependencies(plan); err != nil {
		return err
	}
	if preserveLegacySourceAdmission {
		return nil
	}
	return validateTeamSourceFilePlanClosure(plan)
}

func (s TeamRunService) ProposePlan(ctx context.Context, owner TeamOwner, runID string, version int64, plan dto.TeamPlan) (*model.TeamHandoffCandidate, error) {
	return s.proposePlan(ctx, owner, runID, version, plan, nil)
}

func (s TeamRunService) proposePlan(ctx context.Context, owner TeamOwner, runID string, version int64, plan dto.TeamPlan, normalization *teamPlannerInputEdgeAudit) (*model.TeamHandoffCandidate, error) {
	return s.proposePlanWithSourceCompatibility(ctx, owner, runID, version, plan, normalization, false)
}

func (s TeamRunService) proposePlanWithSourceCompatibility(ctx context.Context, owner TeamOwner, runID string, version int64, plan dto.TeamPlan, normalization *teamPlannerInputEdgeAudit, preserveLegacySourceAdmission bool) (*model.TeamHandoffCandidate, error) {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	if run.Version != version || run.State != "planning" {
		return nil, teamProtocolError("team_run_conflict", 409, "run is not ready for this plan")
	}
	if run.WorkstreamKind == "intake" || plan.Intent != nil && (plan.Intent.Kind == "side_task" || plan.Intent.Kind == "new_project") {
		return nil, teamProtocolError("team_intent_requires_routing", 409, "the classified turn must be routed before planning executable work")
	}
	var snapshot model.TeamExecutionSnapshot
	if err = s.DB.WithContext(ctx).Where("id = ? AND team_id = ? AND user_id = ?", run.ConfigSnapshotID, run.TeamID, owner.UserID).First(&snapshot).Error; err != nil {
		return nil, err
	}
	if snapshot.Digest != run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest {
		return nil, model.ErrTeamSnapshotInvalid
	}
	var config model.TeamExecutionConfig
	if err = common.Unmarshal([]byte(snapshot.ConfigJSON), &config); err != nil {
		return nil, err
	}
	receipt, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, run.InputSnapshotID)
	if err != nil {
		return nil, err
	}
	var envelope dto.TeamContextEnvelope
	if err = common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope); err != nil {
		return nil, err
	}
	issueRefs, err := s.validatedExpertPlanRefs(ctx, owner, *run, plan)
	if err != nil {
		return nil, err
	}
	continuation, err := validateTeamContextContinuationPlanTx(s.DB.WithContext(ctx), *run, plan)
	if err != nil {
		return nil, err
	}
	initialContinuation := continuation != nil && continuation.TriggerKind == teamInitialDecomposition
	acceptedDecomposition, err := acceptedTeamDecompositionRoutingTx(s.DB.WithContext(ctx), *run, envelope)
	if err != nil {
		return nil, err
	}
	remainingSteps := run.MaxModelSteps - run.StartedModelSteps
	if run.MaxAdditionalRequests > 0 && run.MaxAdditionalRequests-run.StartedModelSteps < remainingSteps {
		remainingSteps = run.MaxAdditionalRequests - run.StartedModelSteps
	}
	if remainingSteps < 0 {
		remainingSteps = 0
	}
	if err = validateTeamPlanWithOptions(plan, config, envelope, receipt.ID, remainingSteps, issueRefs, initialContinuation || acceptedDecomposition, preserveLegacySourceAdmission); err != nil {
		return nil, err
	}
	if err = s.validateInitialDecompositionUniqueness(ctx, *run, plan, envelope); err != nil {
		return nil, err
	}
	if err = validateTeamPlanGapAssignments(s.DB.WithContext(ctx), runID, plan); err != nil {
		return nil, err
	}
	if _, err = validateTeamContextContinuationPlanTx(s.DB.WithContext(ctx), *run, plan); err != nil {
		return nil, err
	}
	if _, err = teamAcceptedPlanDependencies(s.DB.WithContext(ctx), *run, plan, nil); err != nil {
		return nil, err
	}
	planJSON, err := common.Marshal(plan)
	if err != nil {
		return nil, err
	}
	var handoff map[string]json.RawMessage
	if err = common.Unmarshal([]byte(envelope.Handoff.Content), &handoff); err != nil {
		return nil, err
	}
	if err = applyTeamObjectiveUpdate(ctx, s.DB, owner, *run, envelope, plan, handoff); err != nil {
		return nil, err
	}
	designEnvelope := envelope
	if raw, ok := handoff["objectives"]; ok {
		if common.DecodeJsonStrict(raw, &designEnvelope.Objectives) != nil {
			return nil, teamDesignInvalid()
		}
	}
	if _, err = teamPlanAcceptanceOwners(plan, config, designEnvelope); err != nil {
		return nil, err
	}
	if envelope.Handoff.Revision >= 9007199254740991 {
		return nil, teamProtocolError("team_context_invalid", 409, "handoff revision must start a new epoch")
	}
	candidate := model.TeamHandoffCandidate{ID: common.GetUUID(), RunID: run.ID, Kind: "plan", RunVersion: version, BaseReceiptID: receipt.ID, BaseFileDigest: envelope.Handoff.FileDigest, CommitID: common.GetUUID(), PlanJSON: model.TeamDocument(planJSON), State: "proposed", CreatedAt: time.Now().Unix()}
	handoff["revision"], _ = common.Marshal(envelope.Handoff.Revision + 1)
	handoff["last_commit_id"], _ = common.Marshal(candidate.CommitID)
	handoff["parent_digest"], _ = common.Marshal(envelope.Handoff.PayloadDigest)
	handoff["plan"] = planJSON
	progress, err := readTeamDecompositionProgressTx(s.DB.WithContext(ctx), *run)
	if err != nil {
		return nil, err
	}
	if progress != nil {
		handoff["decomposition_progress"], err = common.Marshal(progress.projection(run.Version))
		if err != nil {
			return nil, err
		}
	}
	delete(handoff, "payload_digest")
	content, err := common.Marshal(handoff)
	if err != nil {
		return nil, err
	}
	candidate.PayloadDigest, err = TeamHandoffDigest(content)
	if err != nil {
		return nil, err
	}
	handoff["payload_digest"], _ = common.Marshal(candidate.PayloadDigest)
	content, err = common.Marshal(handoff)
	if err != nil {
		return nil, err
	}
	candidate.Content = model.TeamDocument(content)
	candidate.FileDigest = TeamBytesDigest(content)
	if len(content) > dto.TeamContextByteBudget {
		return nil, teamProtocolError("team_context_too_large", 413, "objective handoff exceeds the byte budget; original input was not truncated")
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		updated := tx.Model(&model.TeamRun{}).Where("id = ? AND owner_key = ? AND version = ? AND state = ? AND input_snapshot_id = ? AND worker_epoch = ?", run.ID, run.OwnerKey, version, "planning", receipt.ID, run.WorkerEpoch).Updates(map[string]any{"state": "awaiting_client_commit", "updated_at": time.Now().Unix()})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return teamProtocolError("team_run_conflict", 409, "run changed before plan acceptance")
		}
		if err := validateTeamPlanGapAssignments(tx, runID, plan); err != nil {
			return err
		}
		if _, err := validateTeamContextContinuationPlanTx(tx, *run, plan); err != nil {
			return err
		}
		if acceptedDecomposition {
			accepted, err := acceptedTeamDecompositionRoutingTx(tx, *run, envelope)
			if err != nil || !accepted {
				return teamContinuationConflict()
			}
		}
		if _, err := teamAcceptedPlanDependencies(tx, *run, plan, nil); err != nil {
			return err
		}
		if _, err := (TeamRunService{DB: tx}).validatedExpertPlanRefs(ctx, owner, *run, plan); err != nil {
			return err
		}
		if err := tx.Create(&candidate).Error; err != nil {
			return err
		}
		if err := recordTeamPlannerInputEdgeAudit(tx, run, candidate, normalization); err != nil {
			return err
		}
		return appendTeamRunEvent(tx, run, "handoff.proposed", map[string]any{"candidate_id": candidate.ID, "kind": "plan"})
	})
	return &candidate, err
}
