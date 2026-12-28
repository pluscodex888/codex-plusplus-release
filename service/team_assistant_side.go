package service

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamAssistantSideTask = "assistant_side_task"

// The common root is locked by grant admission before checking active writers.
// Read-only side requests do not wait for a whole-project exclusive lease.
func validateTeamWorkstreamWriteScope(tx *gorm.DB, run model.TeamRun, task model.TeamTask) error {
	var spec dto.TeamPlannedTask
	if err := common.Unmarshal([]byte(task.Specification), &spec); err != nil {
		return err
	}
	if len(spec.WritePaths) == 0 {
		return nil
	}
	rootID := run.ID
	if run.ParentRunID != "" {
		rootID = run.ParentRunID
	}
	var relatives []model.TeamRun
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("owner_key = ? AND (id = ? OR parent_run_id = ?)", run.OwnerKey, rootID, rootID).Order("id ASC").Find(&relatives).Error; err != nil {
		return err
	}
	ids := []string{}
	for _, relative := range relatives {
		if relative.ID != run.ID {
			ids = append(ids, relative.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var active []model.TeamTask
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id, specification").Where("run_id IN ? AND state IN ?", ids, []string{"running", "waiting_tool", "result_ready", "awaiting_client_commit"}).Order("id ASC").Find(&active).Error; err != nil {
		return err
	}
	for _, other := range active {
		var otherSpec dto.TeamPlannedTask
		if err := common.Unmarshal([]byte(other.Specification), &otherSpec); err != nil {
			return err
		}
		for _, ownPath := range spec.WritePaths {
			for _, otherPath := range otherSpec.WritePaths {
				// Windows paths are case-insensitive. Comparing conservatively on
				// both clients prevents a second writer using different casing.
				a, b := strings.ToLower(ownPath), strings.ToLower(otherPath)
				if a == "." || b == "." || a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/") {
					return teamProtocolError("team_workspace_write_busy", 409, "another assignment is writing the requested workspace path")
				}
			}
		}
	}
	return nil
}

// The completed assistant intake creates one internal assignment. It never
// creates a project plan, changes the primary HANDOFF or assigns other roles.
func createTeamAssistantSideTask(tx *gorm.DB, run *model.TeamRun, plan dto.TeamPlan, previous *model.TeamTask) error {
	var snapshot model.TeamExecutionSnapshot
	var receipt model.TeamContextReceipt
	if err := tx.Where("id = ? AND user_id = ?", run.ConfigSnapshotID, run.UserID).First(&snapshot).Error; err != nil {
		return err
	}
	if err := tx.Where("id = ? AND owner_key = ?", run.InputSnapshotID, run.OwnerKey).First(&receipt).Error; err != nil {
		return err
	}
	var config model.TeamExecutionConfig
	var envelope dto.TeamContextEnvelope
	if TeamBytesDigest([]byte(snapshot.ConfigJSON)) != run.ConfigSnapshotDigest || common.Unmarshal([]byte(snapshot.ConfigJSON), &config) != nil || common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope) != nil {
		return model.ErrTeamSnapshotInvalid
	}
	var assistant model.TeamExecutionRole
	for _, role := range config.Roles {
		if role.RoleKey == model.TeamRoleAssistant {
			assistant = role
		}
	}
	if assistant.RoleKey == "" || assistant.EffectiveModel == "" {
		return model.ErrTeamSnapshotInvalid
	}
	var capabilities struct {
		Tools []string `json:"tools"`
	}
	if err := common.Unmarshal(envelope.ToolsCapabilities, &capabilities); err != nil {
		return err
	}
	work := dto.TeamAssistantWork{}
	if plan.AssistantWork != nil {
		work = *plan.AssistantWork
	} else if teamStringContains(capabilities.Tools, "read_file") {
		// Old intake outputs remain readable, but never gain implicit write or
		// terminal privileges when no execution scope was selected.
		work.AllowedTools = []string{"read_file"}
	}
	for _, tool := range work.AllowedTools {
		if !teamStringContains(capabilities.Tools, tool) {
			return teamProtocolError("team_tool_denied", 403, "assistant tool is not available in this workspace")
		}
	}
	for _, p := range work.WritePaths {
		if p == "" || p == "." || path.IsAbs(p) || path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") || strings.ContainsAny(p, "\\:\x00*?") {
			return teamProtocolError("team_tool_denied", 403, "assistant write scope must be a concrete workspace path")
		}
	}
	remaining := run.MaxModelSteps - run.StartedModelSteps
	if remaining <= 0 {
		run.NextAction = "assistant_reconcile_budget"
		return nil
	}
	taskID := common.GetUUID()
	spec := dto.TeamPlannedTask{TaskKey: "assistant-side-" + taskID, RoleKey: model.TeamRoleAssistant, Purpose: teamAssistantSideTask,
		Goal: plan.Intent.Summary, GoalAnchorDigest: run.GoalAnchorDigest,
		InputRefs:          []string{"context:" + run.InputSnapshotID},
		InputBindings:      []dto.TeamPlannedInputBinding{{Key: "requirements", Ref: "context:" + run.InputSnapshotID}},
		AcceptanceCriteria: []string{"Complete the current side request, report actual results and retain any unfinished work; do not change the primary objective."},
		AcceptanceIDs:      []string{"assistant-side:complete"}, ActivityKind: "discovery",
		AllowedTools: work.AllowedTools, WritePaths: work.WritePaths, MaxModelSteps: remaining}
	if previous != nil {
		ref := "task:" + previous.TaskKey
		spec.InputRefs = append(spec.InputRefs, ref)
		spec.InputBindings = append(spec.InputBindings, dto.TeamPlannedInputBinding{Key: "previous_assistant_result", Ref: ref})
		spec.Dependencies = []string{previous.TaskKey}
	}
	body, err := common.Marshal(spec)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	task := model.TeamTask{ID: taskID, RunID: run.ID, TaskKey: spec.TaskKey, PlanVersion: run.Version,
		RoleKey: assistant.RoleKey, Purpose: spec.Purpose, Model: assistant.EffectiveModel, ReasoningEffort: assistant.ReasoningEffort,
		Specification: model.TeamDocument(body), State: "ready", Version: 1, WorkerEpoch: run.WorkerEpoch,
		MaxModelSteps: remaining, GoalAnchorDigest: run.GoalAnchorDigest, CoordinatorRole: model.TeamRoleAssistant,
		AcceptanceOwner: model.TeamRoleAssistant, NextAction: "execute_assistant_side_request", NextCheckAt: now + 30, CreatedAt: now, UpdatedAt: now}
	if err = tx.Create(&task).Error; err != nil {
		return err
	}
	if previous != nil {
		if err = tx.Create(&model.TeamTaskDependency{RunID: run.ID, TaskID: task.ID, DependsOnID: previous.ID}).Error; err != nil {
			return err
		}
	}
	origin := teamTaskReadySource{Kind: "assistant_intake", ID: run.InputSnapshotID, ReceiptID: run.InputSnapshotID}
	if previous != nil {
		origin.Kind = "assistant_side_result"
		origin.ID = previous.ID
		origin.TaskID = previous.ID
	}
	if err := recordTeamTaskReadyTx(tx, *run, task, origin); err != nil {
		return err
	}
	run.State, run.NextAction = "running", "execute_assistant_side_request"
	return nil
}

// A side reply is stored as a terminal turn receipt, never a candidate for the
// primary workspace HANDOFF. All model/tool evidence was validated upstream.
func (s TeamRunService) commitTeamAssistantSideResult(ctx context.Context, owner TeamOwner, request TeamRoleSubmitRequest, prepared *VerifiedRoleBundle, step model.TeamModelStep, result dto.TeamRoleResult, digest string, versions []teamToolEvidenceVersion, validation *TeamRoleResultValidation) (*model.TeamHandoffCandidate, error) {
	validationBody, err := common.Marshal(validation)
	if err != nil {
		return nil, err
	}
	var candidate model.TeamHandoffCandidate
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		run, sourceAllowed, e := lockTeamReportedRun(tx, prepared.Run.OwnerKey, prepared.Run.ID)
		if e != nil {
			return e
		}
		var previous model.TeamRoleSubmission
		e = tx.Where("task_id = ? AND run_id = ?", result.TaskID, run.ID).First(&previous).Error
		if e == nil {
			if previous.ResultDigest != digest || previous.ModelStepID != step.ID {
				return teamProtocolError("team_role_result_conflict", 409, "assistant already submitted another result")
			}
			return tx.Where("id = ?", previous.CandidateID).First(&candidate).Error
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		grant, current, task, e := validateTeamReportGrantTx(tx, owner, request.GrantID, request.GrantToken, request.ClientInstanceID)
		if e != nil {
			return e
		}
		if current.ID != run.ID || task.ID != result.TaskID || task.Purpose != teamAssistantSideTask || run.WorkstreamKind != "intake" || run.ParentRunID == "" || task.RoleKey != model.TeamRoleAssistant {
			return teamProtocolError("team_role_result_invalid", 409, "assistant result is outside the side assignment")
		}
		if e = prepared.ValidateLocked(tx, *run, *task); e != nil {
			return e
		}
		if e = validateTeamCompletedStep(tx, step); e != nil {
			return e
		}
		var actual []teamToolEvidenceVersion
		if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Model(&model.TeamToolOperation{}).Select("id, state, result_digest").Where("task_id = ?", task.ID).Order("id ASC").Find(&actual).Error; e != nil {
			return e
		}
		if len(actual) != len(versions) {
			return teamProtocolError("team_evidence_changed", 409, "assistant tool evidence changed before commit")
		}
		for i := range actual {
			if actual[i] != versions[i] {
				return teamProtocolError("team_evidence_changed", 409, "assistant tool evidence changed before commit")
			}
		}
		var pending []model.TeamModelStep
		if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("run_id = ? AND state IN ?", run.ID, []string{"reserved", "sent", "unknown"}).Find(&pending).Error; e != nil {
			return e
		}
		if len(pending) != 0 {
			return teamProtocolError("team_operations_pending", 409, "assistant model outcomes must be reconciled")
		}
		now := time.Now().Unix()
		run.AssistantReply, run.AssistantReplyDigest = model.TeamDocument(result.Summary), TeamBytesDigest([]byte(result.Summary))
		run.State, run.NextAction, run.AssistantAction = "awaiting_assistant", "assistant_handle_side_task", "continue"
		run.NextCheckAt, run.UpdatedAt = now+30, now
		// A reported iteration has stopped writing even when work remains. Its
		// immutable facts are passed to the next assistant iteration.
		taskState := "handed_off"
		complete := result.Outcome == "delivered" && len(result.Gaps) == 0 && len(result.RemainingWork) == 0
		for _, check := range result.TestResults {
			if check.Status != "pass" {
				complete = false
			}
		}
		if complete {
			run.State, run.NextAction, run.AssistantAction = "completed", "publish_assistant_reply", "respond"
			run.NextCheckAt, taskState = 0, "succeeded"
		} else if result.Outcome == "needs_input" || result.Outcome == "needs_decision" {
			run.State, run.NextAction, run.AssistantAction = "awaiting_user", "assistant_obtain_missing_input", "clarify"
		}
		candidate = model.TeamHandoffCandidate{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, Kind: "assistant_reply", RunVersion: run.Version, BaseReceiptID: run.InputSnapshotID, Content: model.TeamDocument(result.Summary), FileDigest: run.AssistantReplyDigest, State: "accepted", CreatedAt: now}
		if e = tx.Create(&candidate).Error; e != nil {
			return e
		}
		submission := model.TeamRoleSubmission{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, BundleID: prepared.Record.ID, ModelStepID: step.ID, ResultDigest: digest, ResultJSON: model.TeamDocument(request.Result), ValidationJSON: model.TeamDocument(validationBody), CandidateID: candidate.ID, State: "accepted", CreatedAt: now, UpdatedAt: now}
		if e = tx.Create(&submission).Error; e != nil {
			return e
		}
		if e = tx.Model(&model.TeamTask{}).Where("id = ?", task.ID).Updates(map[string]any{"state": taskState, "result_json": string(request.Result), "result_digest": digest, "next_action": run.NextAction, "updated_at": now}).Error; e != nil {
			return e
		}
		if e = tx.Model(&model.TeamGrant{}).Where("id = ?", grant.ID).Update("state", "revoked").Error; e != nil {
			return e
		}
		if complete {
			if e = succeedTeamTaskDispatchTx(tx, *run, task.ID, map[string]any{"submission_id": submission.ID, "result_digest": digest, "completion_scope": "turn"}); e != nil {
				return e
			}
		}
		if !sourceAllowed {
			run.State, run.NextAction = "needs_rebase", "reconcile_primary_run_control"
			run.NextCheckAt = now + 30
		} else if run.State == "awaiting_assistant" {
			var spec dto.TeamPlannedTask
			if e = common.Unmarshal([]byte(task.Specification), &spec); e != nil {
				return e
			}
			plan := dto.TeamPlan{Summary: result.Summary, Intent: &dto.TeamPlanIntent{Summary: spec.Goal}, AssistantWork: &dto.TeamAssistantWork{AllowedTools: spec.AllowedTools, WritePaths: spec.WritePaths}}
			if e = createTeamAssistantSideTask(tx, run, plan, task); e != nil {
				return e
			}
		}
		if e = tx.Save(run).Error; e != nil {
			return e
		}
		payload := map[string]any{"task_id": task.ID, "reply": result.Summary, "reply_digest": run.AssistantReplyDigest, "state": run.State, "next_action": run.NextAction, "parent_run_id": run.ParentRunID}
		if run.State == "completed" {
			payload["completion_scope"] = "turn"
		}
		return appendTeamRunEvent(tx, run, "assistant.side_result", payload)
	})
	return &candidate, err
}
