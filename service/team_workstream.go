package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const TeamWorkstreamProtocol = "team-workstream/v1"

// Authorize each irreversible planner boundary against the current source.
// Parent-before-child locking serializes intake sends with primary control.
// Persist recovery state before returning the fence error; returning the error
// from inside the transaction would roll back that recovery checkpoint.
func (s TeamPlannerService) withPlannerAuthorization(ctx context.Context, runID, ownerKey string, action func(*gorm.DB, *model.TeamRun) error) error {
	var fenceErr error
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var identity, parent, run model.TeamRun
		if err := tx.Select("id, parent_run_id, workstream_kind").Where("id = ? AND owner_key = ?", runID, ownerKey).First(&identity).Error; err != nil {
			return err
		}
		if identity.WorkstreamKind == "intake" {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", identity.ParentRunID, ownerKey).First(&parent).Error; err != nil {
				return err
			}
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", runID, ownerKey).First(&run).Error; err != nil {
			return err
		}
		if run.ParentRunID != identity.ParentRunID || run.WorkstreamKind != identity.WorkstreamKind {
			return teamProtocolError("team_run_conflict", 409, "planner workstream identity changed")
		}
		if run.WorkstreamKind == "intake" {
			if run.SourceRunID != parent.ID || run.TeamID != parent.TeamID || run.ProjectID != parent.ProjectID || run.SessionID != parent.SessionID || run.ClientInstanceID != parent.ClientInstanceID || run.WorkspaceID != parent.WorkspaceID || run.WorkspaceEpoch != parent.WorkspaceEpoch {
				return teamProtocolError("team_workstream_scope_mismatch", 409, "intake source scope changed")
			}
			nextAction := "assistant_reconcile_source_version"
			if parent.Version != run.SourceRunVersion || parent.WorkerEpoch != run.SourceWorkerEpoch || parent.InputSnapshotID != run.SourceReceiptID || parent.GoalAnchorDigest != run.SourceGoalAnchor {
				fenceErr = teamProtocolError("team_intent_stale", 409, "primary run changed before classification")
			}
			switch parent.State {
			case "planning", "running", "awaiting_client_commit", "awaiting_quiescence", "awaiting_user":
			default:
				fenceErr = teamProtocolError("team_run_stopping", 409, "primary run is stopped, paused or terminal")
				nextAction = "reconcile_primary_run_control"
			}
			if fenceErr != nil {
				if run.State == "planning" {
					run.State, run.NextAction = "needs_rebase", nextAction
					run.UpdatedAt = time.Now().Unix()
					run.NextCheckAt = run.UpdatedAt + 30
					if err := tx.Save(&run).Error; err != nil {
						return err
					}
					if err := appendTeamRunEvent(tx, &run, "intent.source_fenced", map[string]any{"state": run.State, "coordinator": "assistant", "next_action": run.NextAction, "next_check_at": run.NextCheckAt, "parent_run_id": parent.ID}); err != nil {
						return err
					}
					return nil
				}
				return nil
			}
		}
		return action(tx, &run)
	})
	if err != nil {
		return err
	}
	return fenceErr
}

// An unclassified intake has no execution rights. It uses the billed assistant
// planner with a separate run and branch receipt, leaving the source task,
// grants, history and project pointer unchanged while intent is classified.
func (s TeamRunService) startTeamIntake(ctx context.Context, owner TeamOwner, request dto.TeamStartRequest, receipt model.TeamContextReceipt, envelope dto.TeamContextEnvelope, requestDigest string) (*dto.TeamRunAccepted, error) {
	if request.WorkstreamProtocol != TeamWorkstreamProtocol || !validTeamIdentifier(request.ParentRunID) {
		return nil, teamProtocolError("team_workstream_invalid", 400, "workstream protocol and parent run are required")
	}
	if !common.GetEnvOrDefaultBool("TEAM_WORKSTREAM_ENABLED", false) {
		return nil, teamProtocolError("team_workstream_disabled", 409, "workstream execution is not enabled")
	}
	anchor, err := teamGoalAnchorDigest(envelope)
	if err != nil {
		return nil, err
	}
	ownerKey, now := teamScopeKey(owner.UserID, owner.AnswerUserID), time.Now().Unix()
	runID, turnID := common.GetUUID(), common.GetUUID()
	var accepted dto.TeamRunAccepted
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var parent model.TeamRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", request.ParentRunID, ownerKey).First(&parent).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return teamProtocolError("team_run_not_found", 404, "team run was not found")
			}
			return err
		}
		if parent.TeamID != receipt.TeamID || parent.ProjectID != receipt.ProjectID || parent.SessionID != receipt.SessionID || parent.ClientInstanceID != envelope.ClientInstanceID || parent.WorkspaceID != envelope.WorkspaceID || parent.WorkspaceEpoch != envelope.WorkspaceEpoch || parent.ParentRunID != "" {
			return teamProtocolError("team_workstream_scope_mismatch", 409, "workstream must match the primary run scope")
		}
		switch parent.State {
		case "planning", "running", "awaiting_client_commit", "awaiting_quiescence", "awaiting_user":
		default:
			return teamProtocolError("team_run_stopping", 409, "the primary run is stopped, paused or terminal")
		}
		// A carryover run owns a server-derived project-level continuation
		// ceiling. Intake branches currently do not reserve that shared ceiling;
		// reject them explicitly instead of allowing a child to spend the same
		// allowance twice. The primary continuation remains available.
		if parent.SourceProjectRef != "" {
			return teamProtocolError("team_workstream_carryover_unsupported", 409, "existing-project carryover does not support intake branches")
		}
		if receipt.BindingID == parent.BindingID {
			return teamProtocolError("team_workstream_context_required", 409, "submit intake on a separate context branch")
		}
		var binding model.TeamWorkspaceBinding
		if err := tx.Where("id = ? AND owner_key = ? AND latest_receipt_id = ?", receipt.BindingID, ownerKey, receipt.ID).First(&binding).Error; err != nil {
			return teamProtocolError("team_context_conflict", 409, "intake context changed before execution")
		}
		// A branch may have one durable intake only. Serializing on the primary
		// run prevents concurrent requests from giving a branch two owners.
		var count int64
		if err := tx.Model(&model.TeamRun{}).Where("owner_key = ? AND binding_id = ?", ownerKey, receipt.BindingID).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return teamProtocolError("team_workstream_context_required", 409, "intake branch already has a run")
		}
		run := model.TeamRun{ID: runID, OwnerKey: ownerKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID,
			TeamID: parent.TeamID, ProjectID: parent.ProjectID, SourceProjectRef: parent.SourceProjectRef, OriginalConsumedRequests: parent.OriginalConsumedRequests, MaxAdditionalRequests: parent.MaxAdditionalRequests, BindingID: receipt.BindingID, SessionID: receipt.SessionID,
			ClientInstanceID: envelope.ClientInstanceID, WorkspaceID: envelope.WorkspaceID, WorkspaceEpoch: envelope.WorkspaceEpoch,
			ParentRunID: parent.ID, SourceRunID: parent.ID, WorkstreamID: runID, WorkstreamKind: "intake",
			SourceRunVersion: parent.Version, SourceWorkerEpoch: parent.WorkerEpoch, SourceReceiptID: parent.InputSnapshotID, SourceGoalAnchor: parent.GoalAnchorDigest,
			InputSnapshotID: receipt.ID, GoalAnchorDigest: anchor, CapabilitiesDigest: envelope.CapabilitiesDigest,
			ConfigSnapshotID: parent.ConfigSnapshotID, ConfigSnapshotDigest: parent.ConfigSnapshotDigest, LabelsJSON: parent.LabelsJSON,
			State: "planning", Version: 1, WorkerEpoch: 1, LatestTurnID: turnID,
			MaxModelSteps: request.MaxModelSteps, MaxCostQuota: request.MaxCostQuota, BudgetPolicyVersion: request.BudgetPolicyVersion,
			NextAction: "assistant_classify_turn", NextCheckAt: now + 30, CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(&run).Error; err != nil {
			return err
		}
		turn := model.TeamRunTurn{ID: turnID, OwnerKey: ownerKey, ProjectID: receipt.ProjectID, SessionID: receipt.SessionID,
			IdempotencyKey: request.IdempotencyKey, ClientTurnID: request.ClientTurnID, RunID: runID,
			InputSnapshotID: receipt.ID, RequestDigest: requestDigest, InputJSON: model.TeamDocument(request.Input),
			TurnKind: "pending_classification", WorkstreamID: runID, ParentTurnID: parent.LatestTurnID, RunVersion: 1, CreatedAt: now}
		if err := tx.Create(&turn).Error; err != nil {
			return err
		}
		if err := appendTeamRunEvent(tx, &run, "turn.accepted", map[string]any{"turn_id": turn.ID, "amendment": false, "workstream_id": runID, "parent_run_id": parent.ID, "coordinator": "assistant", "next_action": run.NextAction}); err != nil {
			return err
		}
		accepted = dto.TeamRunAccepted{RunID: runID, TurnID: turnID, State: run.State, Version: run.Version, WorkstreamID: runID, WorkstreamKind: run.WorkstreamKind, ParentRunID: parent.ID}
		return nil
	})
	if err != nil {
		var turn model.TeamRunTurn
		if lookup := s.DB.WithContext(ctx).Where("owner_key = ? AND project_id = ? AND session_id = ? AND (idempotency_key = ? OR client_turn_id = ?)", ownerKey, receipt.ProjectID, receipt.SessionID, request.IdempotencyKey, request.ClientTurnID).First(&turn); lookup.Error == nil {
			return s.replayTurn(ctx, owner, turn, requestDigest)
		}
		return nil, err
	}
	return &accepted, nil
}

const teamIntakeInstruction = `This is a read-only intake classification and direct assistant response, not a new multi-role project plan. The assistant owns ordinary side requests and completes them directly. Return one TeamPlan with version=1, action=respond, continue, or clarify, tasks=[], and intent {kind,confidence,summary,target_task_id,evidence_refs}. Classify kind as in_scope_continue, bounded_amendment, side_task, new_project, or status_or_control. Separate an unrelated request from a change to the primary goal. For a side question or drafting request answerable from loaded information, use action=respond and put the actual complete user-facing answer in the top-level summary; the intent summary is only a short task label. A classification, promise, plan to act or unsupported claim of tool work is never a completed answer. For a side request that actually requires tools or further work, use action=continue and summarize the assistant's concrete next action; do not ask the user to prepare a new project, DAG, role handoff, design documents or approval for routine authorized work. Use clarify only for a specific indispensable missing input that the assistant cannot obtain within existing access, not merely because classification confidence is medium. Multiple ordinary side items stay assistant-owned; complete answerable items and keep unfinished items visible, never declare the whole request complete while any remain. Do not change or complete the main project. Use only turn:<current_turn_id>, context:<input_snapshot_id>, context:<source_receipt_id>, or the supplied task IDs as evidence. Do not invent IDs; workstream_id is server assigned. Only an explicitly separate project/workspace needs a new binding; do not transfer private project data without authorization. For action=continue, include optional assistant_work {allowed_tools,write_paths} selecting only tools present in tools_capabilities and concrete relative paths needed by this request. This machine scope is not a task DAG or user handoff. Without assistant_work the continuation is read-only. No tools or primary-run changes occur in this intake call. Explicit stop/permission commands belong to the immediate control endpoint.`

// Called only after ProposeStored has checked a completed, charged planner
// response. Client text or direct ProposePlan calls cannot classify a turn.
func (s TeamRunService) recordTeamIntakeClassification(ctx context.Context, owner TeamOwner, run model.TeamRun, plan dto.TeamPlan) error {
	if plan.Version != 1 || plan.Intent == nil || len(plan.Tasks) != 0 || (plan.Action != "respond" && plan.Action != "clarify" && plan.Action != "continue") || strings.TrimSpace(plan.Summary) == "" || len(plan.Summary) > 8000 {
		return teamProtocolError("team_intent_invalid", 422, "intake requires a non-executable classification")
	}
	if plan.Action == "continue" && plan.Intent.Kind != "side_task" {
		return teamProtocolError("team_intent_invalid", 422, "only an assistant side request can continue without a project plan")
	}
	if err := validateTeamPlanIntent(plan.Intent); err != nil {
		return err
	}
	intent := *plan.Intent
	if intent.WorkstreamID != "" && intent.WorkstreamID != run.WorkstreamID {
		return teamProtocolError("team_intent_invalid", 422, "workstream identity is assigned by the server")
	}
	intent.WorkstreamID = run.WorkstreamID
	refs := map[string]bool{"turn:" + run.LatestTurnID: true, "context:" + run.InputSnapshotID: true, "context:" + run.SourceReceiptID: true}
	var tasks []model.TeamTask
	if err := s.DB.WithContext(ctx).Where("run_id = ? AND plan_version = ?", run.SourceRunID, run.SourceRunVersion).Find(&tasks).Error; err != nil {
		return err
	}
	validTarget := intent.TargetTaskID == ""
	for _, task := range tasks {
		refs["task:"+task.ID] = true
		if task.ID == intent.TargetTaskID {
			validTarget = true
		}
	}
	if !validTarget || len(intent.EvidenceRefs) == 0 {
		return teamProtocolError("team_intent_invalid", 422, "classification requires loaded evidence and a valid task")
	}
	for _, ref := range intent.EvidenceRefs {
		if !refs[ref] {
			return teamProtocolError("team_intent_invalid", 422, "classification evidence was not loaded")
		}
	}
	body, err := common.Marshal(intent)
	if err != nil {
		return err
	}
	digest, err := TeamJSONDigest(body)
	if err != nil {
		return err
	}
	planBody, err := common.Marshal(plan)
	if err != nil {
		return err
	}
	planDigest, err := TeamJSONDigest(planBody)
	if err != nil {
		return err
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Parent-before-child is shared with intake and future scope admission.
		var parent, current model.TeamRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", run.ParentRunID, run.OwnerKey).First(&parent).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", run.ID, run.OwnerKey).First(&current).Error; err != nil {
			return err
		}
		if current.IntentDigest != "" {
			if current.IntentDigest == digest && (current.IntakePlanDigest == planDigest || current.IntakePlanDigest == "" && current.AssistantAction == plan.Action && string(current.AssistantReply) == plan.Summary && plan.AssistantWork == nil) {
				return nil
			}
			return teamProtocolError("team_intent_conflict", 409, "intake already has a different classification")
		}
		if current.WorkstreamKind != "intake" || (current.State != "planning" && current.State != "needs_rebase") || current.Version != run.Version || current.WorkerEpoch != run.WorkerEpoch {
			return teamProtocolError("team_run_conflict", 409, "intake changed before classification")
		}
		current.IntentJSON, current.IntentDigest = model.TeamDocument(body), digest
		current.IntakePlanDigest = planDigest
		current.AssistantReply = model.TeamDocument(plan.Summary)
		current.AssistantReplyDigest = TeamBytesDigest([]byte(plan.Summary))
		current.AssistantAction = plan.Action
		current.State, current.NextAction = "awaiting_scope_review", "assistant_apply_scoped_amendment"
		switch intent.Kind {
		case "side_task":
			current.State, current.NextAction = "awaiting_assistant", "assistant_handle_side_task"
			if plan.Action == "respond" {
				current.State, current.NextAction = "completed", "publish_assistant_reply"
			}
		case "new_project":
			current.State, current.NextAction = "awaiting_user", "bind_new_project_without_inheriting_private_context"
		case "status_or_control":
			current.State, current.NextAction = "completed", "publish_intake_reply"
		}
		if plan.Action == "clarify" || intent.Confidence != "high" && intent.Kind != "side_task" && intent.Kind != "status_or_control" {
			current.State, current.NextAction = "awaiting_user", "assistant_clarify_turn_scope"
		}
		if parent.Version != run.SourceRunVersion || parent.WorkerEpoch != run.SourceWorkerEpoch || parent.GoalAnchorDigest != run.SourceGoalAnchor || parent.InputSnapshotID != run.SourceReceiptID {
			current.State, current.NextAction = "needs_rebase", "assistant_reconcile_source_version"
		}
		switch parent.State {
		case "paused", "cancel_requested", "canceled", "completed", "failed":
			current.State, current.NextAction = "needs_rebase", "reconcile_primary_run_control"
		}
		current.UpdatedAt, current.NextCheckAt = time.Now().Unix(), time.Now().Unix()+30
		if current.State == "completed" {
			current.NextCheckAt = 0
		}
		if current.State == "awaiting_assistant" && plan.Action == "continue" {
			if err := createTeamAssistantSideTask(tx, &current, plan, nil); err != nil {
				return err
			}
		}
		if err := tx.Save(&current).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.TeamRunTurn{}).Where("id = ? AND run_id = ?", run.LatestTurnID, run.ID).Updates(map[string]any{"turn_kind": intent.Kind, "target_task_id": intent.TargetTaskID, "intent_digest": digest}).Error; err != nil {
			return err
		}
		payload := map[string]any{"intent": intent, "digest": digest, "reply": plan.Summary, "reply_digest": current.AssistantReplyDigest, "action": plan.Action, "state": current.State, "coordinator": "assistant", "next_action": current.NextAction, "next_check_at": current.NextCheckAt, "parent_run_id": parent.ID}
		if current.State == "completed" {
			payload["completion_scope"] = "turn"
		}
		return appendTeamRunEvent(tx, &current, "intent.classified", payload)
	})
}
