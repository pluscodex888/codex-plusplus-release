package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Completion is a coordinator acceptance, not another recursively reviewed
// deliverable. Every other task must already have independent acceptance.
func teamProjectCompletionGate(tx *gorm.DB, run model.TeamRun, finalizerID, state string) error {
	if err := teamDecompositionCompletionGate(tx, run); err != nil {
		return err
	}
	return teamProjectExecutionCompletionGate(tx, run, finalizerID, state)
}

func teamProjectExecutionCompletionGate(tx *gorm.DB, run model.TeamRun, finalizerID, state string) error {
	denied := teamProtocolError("team_project_not_ready", 409, "project still has unaccepted work or unresolved execution")
	if run.State != "running" || run.ReservedQuota != 0 || run.SettledQuota > run.MaxCostQuota {
		return denied
	}
	if err := teamContinuationCompletionGate(tx, run, finalizerID, state); err != nil {
		return err
	}
	var final model.TeamTask
	if err := tx.Select("id, run_id, role_key, plan_version, state").Where("id = ? AND run_id = ?", finalizerID, run.ID).First(&final).Error; err != nil {
		return err
	}
	if final.RoleKey != model.TeamRoleAssistant || final.PlanVersion != run.Version || final.State != state {
		return denied
	}
	var tasks []model.TeamTask
	if err := tx.Select("id, state").Where("run_id = ? AND plan_version = ? AND id <> ? AND (purpose IS NULL OR purpose <> ? OR state NOT IN ?)", run.ID, run.Version, finalizerID, teamGoalPatrolTask, []string{"failed", "canceled"}).Find(&tasks).Error; err != nil {
		return err
	}
	if len(tasks) == 0 {
		return denied
	}
	for _, task := range tasks {
		if task.State != "succeeded" {
			return denied
		}
	}
	for _, query := range []struct {
		table any
		where string
		args  []any
	}{
		{&model.TeamGap{}, "run_id = ? AND state = ?", []any{run.ID, "open"}},
		{&model.TeamToolOperation{}, "run_id = ? AND state IN ?", []any{run.ID, []string{"admitted", "unknown"}}},
		{&model.TeamModelStep{}, "run_id = ? AND state IN ?", []any{run.ID, []string{"prepared", "reserved", "sent", "unknown"}}},
	} {
		var n int64
		if err := tx.Model(query.table).Where(query.where, query.args...).Count(&n).Error; err != nil {
			return err
		}
		if n != 0 {
			return denied
		}
	}
	return nil
}

func (s TeamRunService) ProposeProjectCompletion(ctx context.Context, owner TeamOwner, runID, finalizerID, stepID string) (*model.TeamHandoffCandidate, error) {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	var prior model.TeamHandoffCandidate
	err = s.DB.WithContext(ctx).Where("run_id = ? AND task_id = ? AND kind = ? AND run_version = ?", runID, finalizerID, "project_result", run.Version).First(&prior).Error
	if err == nil {
		return &prior, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	prepared, err := s.ReadRoleBundle(ctx, owner, runID, finalizerID)
	if err != nil {
		return nil, err
	}
	if prepared.Bundle.ActivityKind != "handoff" || prepared.Task.RoleKey != model.TeamRoleAssistant {
		return nil, teamProtocolError("team_project_not_ready", 409, "final acceptance requires the assigned assistant handoff role")
	}
	finalState := prepared.Task.State
	if finalState != "running" && finalState != "handed_off" {
		return nil, teamProtocolError("team_project_not_ready", 409, "finalizer has no completion-ready state")
	}
	if finalState == "handed_off" {
		if err = validateTeamCommittedFinalReport(s.DB.WithContext(ctx), *run, prepared.Task); err != nil {
			return nil, err
		}
	}
	var accepted model.TeamSemanticAcceptance
	if err = s.DB.WithContext(ctx).Where("run_id = ? AND review_task_id = ? AND model_step_id = ? AND decision = ?", runID, finalizerID, stepID, "accept").First(&accepted).Error; err != nil {
		return nil, err
	}
	var step model.TeamModelStep
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ? AND task_id = ?", stepID, runID, finalizerID).First(&step).Error; err != nil {
		return nil, err
	}
	if !teamStepContainsJSON(step, []byte(accepted.EvidenceJSON)) {
		return nil, teamProtocolError("team_role_terminal_required", 409, "final acceptance requires the complete assistant response")
	}
	if err = teamProjectCompletionGate(s.DB.WithContext(ctx), *run, finalizerID, finalState); err != nil {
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
	var outcomes []model.TeamTask
	query := s.DB.WithContext(ctx).Select("id, task_key, role_key, result_digest, plan_version").Where("run_id = ?", runID)
	progress, err := readTeamDecompositionProgressTx(s.DB.WithContext(ctx), *run)
	if err != nil {
		return nil, err
	}
	if run.ContextContinuationID != "" || progress != nil {
		var rows []model.TeamContextContinuation
		if err = s.DB.WithContext(ctx).Where("run_id = ? AND state = ?", runID, "accepted").Find(&rows).Error; err != nil {
			return nil, err
		}
		sourceIDs := []string{}
		if progress != nil {
			for _, item := range progress.Baseline.Tasks {
				if id := progress.Accepted[item.TaskID]; id != "" {
					sourceIDs = append(sourceIDs, id)
				}
			}
		}
		for _, row := range rows {
			obligations, e := readTeamContinuationObligations(row)
			if e != nil {
				return nil, e
			}
			for _, obligation := range obligations {
				sourceIDs = append(sourceIDs, obligation.TaskID)
			}
		}
		query = query.Where("plan_version = ? OR (id IN ? AND state = ?)", run.Version, sourceIDs, "succeeded")
	} else {
		query = query.Where("plan_version = ?", run.Version)
	}
	if err = query.Order("plan_version, task_key").Find(&outcomes).Error; err != nil {
		return nil, err
	}
	deliveries := []map[string]any{}
	for _, task := range outcomes {
		if task.ID != finalizerID {
			delivery := map[string]any{"task_id": task.ID, "task_key": task.TaskKey, "role_key": task.RoleKey, "result_digest": task.ResultDigest}
			if task.PlanVersion != run.Version {
				delivery["source_plan_version"] = task.PlanVersion
			}
			deliveries = append(deliveries, delivery)
		}
	}
	candidate := model.TeamHandoffCandidate{ID: common.GetUUID(), RunID: runID, TaskID: finalizerID, Kind: "project_result", RunVersion: run.Version, BaseReceiptID: receipt.ID, BaseFileDigest: envelope.Handoff.FileDigest, CommitID: common.GetUUID(), State: "proposed", CreatedAt: time.Now().Unix(), PlanJSON: accepted.EvidenceJSON}
	if envelope.Handoff.Revision >= 9007199254740991 {
		return nil, teamProtocolError("team_context_invalid", 409, "handoff revision must start a new epoch")
	}
	var handoff map[string]json.RawMessage
	if err = common.Unmarshal([]byte(envelope.Handoff.Content), &handoff); err != nil {
		return nil, err
	}
	if progress != nil {
		handoff["decomposition_progress"], err = common.Marshal(progress.projection(run.Version))
		if err != nil {
			return nil, err
		}
	}
	handoff["project_outcome"], err = common.Marshal(map[string]any{"state": "accepted", "run_id": runID, "finalizer_task_id": finalizerID, "model_step_id": stepID, "review": json.RawMessage(accepted.EvidenceJSON), "deliveries": deliveries, "settled_quota": run.SettledQuota, "model_steps": run.StartedModelSteps})
	if err != nil {
		return nil, err
	}
	handoff["revision"], _ = common.Marshal(envelope.Handoff.Revision + 1)
	handoff["last_commit_id"], _ = common.Marshal(candidate.CommitID)
	handoff["parent_digest"], _ = common.Marshal(envelope.Handoff.PayloadDigest)
	delete(handoff, "payload_digest")
	body, err := common.Marshal(handoff)
	if err != nil {
		return nil, err
	}
	candidate.PayloadDigest, err = TeamHandoffDigest(body)
	if err != nil {
		return nil, err
	}
	handoff["payload_digest"], _ = common.Marshal(candidate.PayloadDigest)
	body, err = common.Marshal(handoff)
	if err != nil {
		return nil, err
	}
	if len(body) > dto.TeamContextByteBudget {
		return nil, teamProtocolError("team_handoff_too_large", 413, "complete handoff exceeds the byte budget")
	}
	candidate.Content, candidate.FileDigest = model.TeamDocument(body), TeamBytesDigest(body)
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.TeamRun
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", runID, run.OwnerKey).First(&current).Error; e != nil {
			return e
		}
		var existing model.TeamHandoffCandidate
		e := tx.Where("run_id = ? AND task_id = ? AND kind = ? AND run_version = ?", runID, finalizerID, "project_result", run.Version).First(&existing).Error
		if e == nil {
			candidate = existing
			return nil
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		var final model.TeamTask
		if e = tx.Where("id = ? AND run_id = ?", finalizerID, runID).First(&final).Error; e != nil {
			return e
		}
		if e = prepared.ValidateLocked(tx, current, final); e != nil {
			return e
		}
		if e = validateTeamCompletedStep(tx, step); e != nil {
			return e
		}
		if finalState == "handed_off" {
			if e = validateTeamCommittedFinalReport(tx, current, final); e != nil {
				return e
			}
		}
		if e = teamProjectCompletionGate(tx, current, finalizerID, finalState); e != nil {
			return e
		}
		if e = tx.Create(&candidate).Error; e != nil {
			return e
		}
		updates := map[string]any{"state": "awaiting_client_commit", "next_action": "commit_project_result", "waiting_reason": "local_commit_required"}
		if finalState == "running" {
			updates["result_json"], updates["result_digest"] = string(accepted.EvidenceJSON), accepted.DecisionDigest
		}
		if e = tx.Model(&final).Updates(updates).Error; e != nil {
			return e
		}
		if e = tx.Model(&model.TeamGrant{}).Where("run_id = ? AND task_id = ? AND state = ?", runID, finalizerID, "active").Update("state", "revoked").Error; e != nil {
			return e
		}
		return appendTeamRunEvent(tx, &current, "project.result_proposed", map[string]any{"candidate_id": candidate.ID, "task_id": finalizerID})
	})
	return &candidate, err
}

// The public/local history must contain every successful role response before
// closing the run. Planner-private steps have no grant and are not public turns.
func (s TeamRunService) verifyProjectCommittedHistory(ctx context.Context, runID string, items []json.RawMessage) error {
	digests := make([]string, len(items))
	for i, item := range items {
		d, err := TeamJSONDigest(item)
		if err != nil {
			return err
		}
		digests[i] = d
	}
	var steps []model.TeamModelStep
	if err := s.DB.WithContext(ctx).Select("id, run_id, task_id, grant_id, state, sequence, request_json, request_digest, response_json, response_digest, stored_response_digest").Where("run_id = ? AND state = ? AND grant_id <> ?", runID, "completed", "").Order("sequence").Find(&steps).Error; err != nil {
		return err
	}
	cursor, lastSequence := 0, 0
	for _, step := range steps {
		if step.Sequence <= lastSequence {
			return teamProtocolError("team_evidence_invalid", 409, "model response ordering evidence is unavailable")
		}
		lastSequence = step.Sequence
		var response struct {
			Output []json.RawMessage `json:"output"`
		}
		if step.StoredResponseDigest != "" {
			item, err := teamImageHistoryItem(s.DB.WithContext(ctx), step)
			if err != nil {
				return err
			}
			response.Output = []json.RawMessage{item}
		} else {
			digest, err := TeamJSONDigest([]byte(step.ResponseJSON))
			if err != nil || digest != step.ResponseDigest {
				return teamProtocolError("team_evidence_invalid", 409, "complete response evidence is inconsistent")
			}
			if common.Unmarshal([]byte(step.ResponseJSON), &response) != nil {
				return teamProtocolError("team_evidence_invalid", 409, "complete response evidence is invalid")
			}
		}
		inputEnd := len(digests)
		firstOutput := true
		for _, output := range response.Output {
			d, err := TeamJSONDigest(output)
			if err != nil {
				return err
			}
			for cursor < len(digests) && digests[cursor] != d {
				cursor++
			}
			if cursor == len(digests) {
				return teamProtocolError("team_history_incomplete", 409, "successful role responses are missing from committed history")
			}
			if firstOutput {
				inputEnd = cursor
				firstOutput = false
			}
			cursor++
		}
		// A matching tool call/output ID is insufficient: preserve the complete
		// tool output actually submitted to the next model, including extensions.
		requestDigest, err := TeamJSONDigest([]byte(step.RequestJSON))
		if err != nil || requestDigest != step.RequestDigest {
			return teamProtocolError("team_evidence_invalid", 409, "model request evidence is inconsistent")
		}
		var request struct {
			Input json.RawMessage `json:"input"`
		}
		if common.Unmarshal([]byte(step.RequestJSON), &request) != nil {
			return teamProtocolError("team_evidence_invalid", 409, "model request evidence is invalid")
		}
		if common.GetJsonType(request.Input) == "array" {
			var input []json.RawMessage
			if err = common.Unmarshal(request.Input, &input); err != nil {
				return err
			}
			for _, item := range input {
				var kind struct {
					Type string `json:"type"`
				}
				if common.Unmarshal(item, &kind) != nil {
					return teamProtocolError("team_evidence_invalid", 409, "model input evidence is invalid")
				}
				if kind.Type != "function_call_output" && kind.Type != "custom_tool_call_output" {
					continue
				}
				d, e := TeamJSONDigest(item)
				if e != nil {
					return e
				}
				found := false
				for i := 0; i < inputEnd; i++ {
					if digests[i] == d {
						found = true
						break
					}
				}
				if !found {
					return teamProtocolError("team_history_incomplete", 409, "actual tool output is missing from committed history")
				}
			}
		}
	}
	return nil
}

func acceptTeamProjectCompletion(tx *gorm.DB, run *model.TeamRun, candidate model.TeamHandoffCandidate, receiptID string) error {
	if err := teamProjectCompletionGate(tx, *run, candidate.TaskID, "awaiting_client_commit"); err != nil {
		return err
	}
	if err := tx.Model(&model.TeamTask{}).Where("id = ? AND run_id = ?", candidate.TaskID, run.ID).Updates(map[string]any{"state": "succeeded", "next_action": "none", "waiting_reason": ""}).Error; err != nil {
		return err
	}
	if err := succeedTeamTaskDispatchTx(tx, *run, candidate.TaskID, map[string]any{"candidate_id": candidate.ID, "context_receipt_id": receiptID, "project_completed": true}); err != nil {
		return err
	}
	if err := tx.Model(&candidate).Updates(map[string]any{"state": "accepted", "committed_receipt_id": receiptID}).Error; err != nil {
		return err
	}
	if err := settleTeamProjectCarryoverTx(tx, run); err != nil {
		return err
	}
	run.State, run.InputSnapshotID, run.UpdatedAt = "completed", receiptID, time.Now().Unix()
	if err := tx.Save(run).Error; err != nil {
		return err
	}
	if err := tx.Model(&model.TeamProject{}).Where("id = ? AND active_run_id = ?", run.ProjectID, run.ID).Updates(map[string]any{"active_run_id": "", "version": gorm.Expr("version + ?", 1)}).Error; err != nil {
		return err
	}
	return appendTeamRunEvent(tx, run, "project.completed", map[string]any{"candidate_id": candidate.ID, "context_receipt_id": receiptID, "finalizer_task_id": candidate.TaskID})
}
