package service

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

var errTeamPatrolRequirementBudget = errors.New("patrol requirement evidence exceeds byte budget")

// Evidence is local to one accepted turn. The caller deduplicates shared refs
// only after deciding which requirements still need review.
func readTeamPatrolTurnEvidence(tx *gorm.DB, root, source model.TeamRun, turn model.TeamRunTurn) ([]teamPatrolRequirementEvidence, []string, bool, error) {
	evidence := []teamPatrolRequirementEvidence{}
	missing := []string{}
	pending := false
	bytesUsed := 0
	seen := map[string]bool{}
	add := func(kind, id, runID string, value any) error {
		ref := kind + ":" + id
		if seen[ref] {
			return nil
		}
		body, err := common.Marshal(value)
		if err != nil {
			return err
		}
		item := teamPatrolRequirementEvidence{Ref: ref, RunID: runID, Kind: kind, BodyJSON: string(body), SHA256: TeamBytesDigest(body)}
		encoded, err := common.Marshal(item)
		if err != nil {
			return err
		}
		bytesUsed += len(encoded)
		if bytesUsed > dto.TeamContextByteBudget {
			return errTeamPatrolRequirementBudget
		}
		seen[ref] = true
		evidence = append(evidence, item)
		return nil
	}
	miss := func(reason string) {
		if !containsTeamString(missing, reason) {
			missing = append(missing, reason)
		}
	}
	if !teamPatrolEvidenceRunScope(root, source) || turn.RunID != source.ID || turn.OwnerKey != source.OwnerKey || turn.ProjectID != source.ProjectID || turn.SessionID != source.SessionID {
		return evidence, []string{"requirement_source_scope_invalid"}, false, nil
	}
	// Root state, current plan version and run-wide NextAction are intentionally
	// absent: unrelated progress cannot reopen a closed requirement.
	if err := add("run", source.ID, source.ID, map[string]any{
		"run_id": source.ID, "owner_key": source.OwnerKey, "user_id": source.UserID, "answer_user_id": source.AnswerUserID,
		"team_id": source.TeamID, "project_id": source.ProjectID, "session_id": source.SessionID, "binding_id": source.BindingID,
		"client_instance_id": source.ClientInstanceID, "workspace_id": source.WorkspaceID, "workspace_epoch": source.WorkspaceEpoch,
		"parent_run_id": source.ParentRunID, "source_run_id": source.SourceRunID, "source_run_version": source.SourceRunVersion, "workstream_kind": source.WorkstreamKind,
	}); err != nil {
		return nil, nil, false, err
	}
	if err := add("turn", turn.ID, source.ID, map[string]any{"turn_id": turn.ID, "run_id": turn.RunID, "receipt_id": turn.InputSnapshotID, "input_sha256": TeamBytesDigest([]byte(turn.InputJSON)), "request_digest": turn.RequestDigest, "run_version": turn.RunVersion, "turn_kind": turn.TurnKind, "target_task_id": turn.TargetTaskID, "parent_turn_id": turn.ParentTurnID}); err != nil {
		return nil, nil, false, err
	}
	var receipt model.TeamContextReceipt
	err := tx.Where("id = ?", turn.InputSnapshotID).First(&receipt).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		miss("requirement_receipt_missing")
	} else if err != nil {
		return nil, nil, false, err
	} else {
		var envelope dto.TeamContextEnvelope
		valid := receipt.OwnerKey == source.OwnerKey && receipt.UserID == source.UserID && receipt.AnswerUserID == source.AnswerUserID && receipt.TeamID == source.TeamID && receipt.ProjectID == source.ProjectID && receipt.SessionID == source.SessionID && receipt.BindingID == source.BindingID && receipt.WorkspaceEpoch == source.WorkspaceEpoch && verifyTeamContextMirror(receipt) == nil && common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) == nil
		valid = valid && envelope.ProjectID == source.ProjectID && envelope.TeamID == strconv.FormatInt(source.TeamID, 10) && envelope.SessionID == source.SessionID && envelope.ClientInstanceID == source.ClientInstanceID && envelope.WorkspaceID == source.WorkspaceID && envelope.WorkspaceEpoch == source.WorkspaceEpoch
		if !valid {
			miss("requirement_receipt_scope_or_integrity_invalid")
		} else if err = add("context", receipt.ID, source.ID, map[string]any{"receipt_id": receipt.ID, "receipt_digest": receipt.Digest, "binding_id": receipt.BindingID, "workspace_epoch": receipt.WorkspaceEpoch}); err != nil {
			return nil, nil, false, err
		}
	}

	// Real planner requests wrap a JSON view in input[].content. Only the
	// view's exact current_turn_id (legacy turn_id) binds the response here.
	classificationTerminal := false
	relatedVersions := []int64{}
	if turn.RunVersion > 0 {
		relatedVersions = append(relatedVersions, turn.RunVersion)
	}
	var planners []model.TeamPlannerAttempt
	err = tx.Where("run_id = ? AND owner_key = ?", source.ID, source.OwnerKey).Order("id").FindInBatches(&planners, 64, func(_ *gorm.DB, _ int) error {
		for _, planner := range planners {
			boundTurn, originalInput, parseErr := teamPatrolPlannerTurn([]byte(planner.RequestJSON))
			if parseErr != nil || boundTurn != turn.ID {
				continue
			}
			requestDigest, digestErr := TeamJSONDigest([]byte(planner.RequestJSON))
			originalDigest, originalErr := TeamJSONDigest(originalInput)
			turnDigest, turnErr := TeamJSONDigest([]byte(turn.InputJSON))
			if digestErr != nil || requestDigest != planner.RequestDigest || originalErr != nil || turnErr != nil || originalDigest != turnDigest {
				miss("requirement_planner_input_invalid:" + planner.ID)
				continue
			}
			if planner.RunVersion > 0 {
				found := false
				for _, version := range relatedVersions {
					if version == planner.RunVersion {
						found = true
					}
				}
				if !found {
					relatedVersions = append(relatedVersions, planner.RunVersion)
				}
			}
			var step model.TeamModelStep
			stepErr := tx.Where("id = ? AND run_id = ?", planner.ID, source.ID).First(&step).Error
			if stepErr != nil && !errors.Is(stepErr, gorm.ErrRecordNotFound) {
				return stepErr
			}
			if stepErr != nil {
				miss("requirement_planner_step_missing:" + planner.ID)
			} else if step.RequestDigest != planner.RequestDigest {
				miss("requirement_planner_step_binding_invalid:" + planner.ID)
			}
			if step.State == "completed" {
				responseDigest, responseErr := TeamJSONDigest([]byte(step.ResponseJSON))
				if responseErr != nil || responseDigest != step.ResponseDigest {
					miss("requirement_planner_response_invalid:" + planner.ID)
				} else if source.WorkstreamKind == "intake" && turn.ID == source.LatestTurnID && step.RequestDigest == planner.RequestDigest && planner.WireDigest != "" {
					plan, planErr := ParseTeamPlannerResponse([]byte(step.ResponseJSON))
					if planErr == nil {
						planBody, marshalErr := common.Marshal(plan)
						planDigest, planDigestErr := TeamJSONDigest(planBody)
						if marshalErr == nil && planDigestErr == nil && planDigest == source.IntakePlanDigest && plan.Intent != nil {
							intent := *plan.Intent
							intent.WorkstreamID = source.WorkstreamID // Same server normalization as intake admission.
							intentBody, e := common.Marshal(intent)
							intentDigest, d := TeamJSONDigest(intentBody)
							classificationTerminal = e == nil && d == nil && intentDigest == source.IntentDigest
						}
					}
				}
			}
			if e := add("planner", planner.ID, source.ID, map[string]any{"turn_id": turn.ID, "run_version": planner.RunVersion, "input_snapshot_id": planner.InputSnapshotID, "request_digest": planner.RequestDigest, "state": step.State, "response_json": string(step.ResponseJSON), "response_digest": step.ResponseDigest, "wire_sent": planner.WireDigest != ""}); e != nil {
				return e
			}
		}
		return nil
	}).Error
	if err != nil {
		return nil, nil, false, err
	}

	if source.WorkstreamKind == "intake" && turn.ID == source.LatestTurnID {
		var intent dto.TeamPlanIntent
		intentDigest, intentErr := TeamJSONDigest([]byte(source.IntentJSON))
		classified := source.IntentDigest != "" || source.IntentJSON != "" || source.AssistantReply != ""
		valid := classified && intentErr == nil && intentDigest == source.IntentDigest && source.IntentDigest == turn.IntentDigest && common.DecodeJsonStrict([]byte(source.IntentJSON), &intent) == nil && intent.Kind == turn.TurnKind && intent.TargetTaskID == turn.TargetTaskID && intent.WorkstreamID == source.WorkstreamID && TeamBytesDigest([]byte(source.AssistantReply)) == source.AssistantReplyDigest && classificationTerminal
		if classified && !valid {
			miss("requirement_classification_evidence_invalid")
		}
		if err = add("classification", turn.ID, source.ID, map[string]any{"turn_id": turn.ID, "state": source.State, "intent_json": string(source.IntentJSON), "intent_digest": source.IntentDigest, "intake_plan_digest": source.IntakePlanDigest, "assistant_reply": string(source.AssistantReply), "assistant_reply_digest": source.AssistantReplyDigest, "assistant_action": source.AssistantAction, "next_action": source.NextAction, "verified_terminal": classificationTerminal}); err != nil {
			return nil, nil, false, err
		}
		if teamPatrolEvidenceNextAction(source.NextAction) {
			if source.State == "planning" && source.NextAction == "assistant_classify_turn" && !classified {
				pending = true
			} else if valid && containsTeamString([]string{"awaiting_assistant", "awaiting_scope_review", "awaiting_user", "needs_rebase", "running"}, source.State) {
				pending = true
			}
		}
	}

	query := tx.Where("run_id = ? AND plan_version IN ? AND (purpose IS NULL OR purpose <> ?)", source.ID, relatedVersions, teamGoalPatrolTask)
	if turn.TargetTaskID != "" {
		var target model.TeamTask
		err = tx.Where("id = ?", turn.TargetTaskID).First(&target).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, false, err
		}
		// An explicit same-run task ID remains meaningful after a later plan;
		// its actual PlanVersion is retained in the evidence. Only a broad
		// version selection requires the accepted turn's exact RunVersion.
		allowed := err == nil && target.Purpose != teamGoalPatrolTask && target.RunID == source.ID
		if err == nil && source.WorkstreamKind == "intake" && source.SourceRunID == root.ID && source.SourceRunVersion > 0 && target.RunID == root.ID && target.PlanVersion == source.SourceRunVersion && target.Purpose != teamGoalPatrolTask {
			allowed = true
		}
		if !allowed {
			miss("requirement_target_task_scope_invalid")
			return evidence, missing, pending, nil
		}
		query = tx.Where("id = ? AND run_id = ?", target.ID, target.RunID)
		if source.WorkstreamKind == "intake" && target.RunID == root.ID && turn.RunVersion > 0 {
			query = tx.Where("(id = ? AND run_id = ?) OR (run_id = ? AND plan_version = ? AND purpose = ?)", target.ID, target.RunID, source.ID, turn.RunVersion, teamAssistantSideTask)
		}
	} else if len(relatedVersions) == 0 {
		miss("requirement_task_plan_version_missing")
		return evidence, missing, pending, nil
	}
	var tasks []model.TeamTask
	err = query.Order("id").FindInBatches(&tasks, 64, func(_ *gorm.DB, _ int) error {
		for _, task := range tasks {
			if e := add("task", task.ID, task.RunID, task); e != nil {
				return e
			}
			var steps []model.TeamModelStep
			if e := tx.Select("id", "run_id", "task_id", "grant_id", "state", "request_digest", "response_digest").Where("run_id = ? AND task_id = ?", task.RunID, task.ID).Order("id").FindInBatches(&steps, 64, func(_ *gorm.DB, _ int) error {
				for _, step := range steps {
					if e := add("model_step", step.ID, task.RunID, map[string]any{"task_id": step.TaskID, "grant_id": step.GrantID, "state": step.State, "request_digest": step.RequestDigest, "response_digest": step.ResponseDigest}); e != nil {
						return e
					}
				}
				return nil
			}).Error; e != nil {
				return e
			}
			if task.CoordinatorRole != "" && teamPatrolEvidenceNextAction(task.NextAction) && strings.TrimSpace(task.WaitingReason) != "" && !containsTeamString([]string{"succeeded", "failed", "canceled"}, task.State) {
				pending = true
			}
			// A ready role need not be waiting on anyone. Its persisted, frozen
			// dispatch is a recorded next action; a bare ready task is not.
			if task.State == "ready" && task.RunID == source.ID && task.PlanVersion == source.Version && task.WorkerEpoch == source.WorkerEpoch {
				var dispatches []model.TeamDispatchRecord
				if e := tx.Where("owner_key = ? AND run_id = ? AND task_id = ? AND session_id = ? AND workspace_epoch = ? AND run_version = ? AND worker_epoch = ? AND task_revision = ? AND state = ?", source.OwnerKey, source.ID, task.ID, source.SessionID, source.WorkspaceEpoch, source.Version, source.WorkerEpoch, task.Version, "pending").Find(&dispatches).Error; e != nil {
					return e
				}
				for _, dispatch := range dispatches {
					bundle, record, e := readTeamBundle(tx, source, task)
					if e != nil {
						var protocol *dto.TeamProtocolError
						if !errors.As(e, &protocol) {
							return e
						}
						miss("requirement_dispatch_bundle_invalid:" + dispatch.ID)
						continue
					}
					prepared := &VerifiedRoleBundle{Run: source, Task: task, Bundle: *bundle, Record: *record}
					if e = validateTaskDispatchBundleTx(tx, dispatch.ID, prepared); e != nil {
						var protocol *dto.TeamProtocolError
						if !errors.As(e, &protocol) {
							return e
						}
						miss("requirement_dispatch_binding_invalid:" + dispatch.ID)
						continue
					}
					if e = add("dispatch", dispatch.ID, task.RunID, map[string]any{"task_id": task.ID, "state": dispatch.State, "request_digest": dispatch.RequestDigest, "bundle_digest": record.Digest, "input_snapshot_id": record.InputSnapshotID}); e != nil {
						return e
					}
					pending = true
				}
			}
			var grants []model.TeamGrant
			if e := tx.Select("id", "run_id", "task_id", "run_version", "worker_epoch", "state", "expires_at", "created_at").Where("run_id = ? AND task_id = ?", task.RunID, task.ID).Order("id").FindInBatches(&grants, 64, func(_ *gorm.DB, _ int) error {
				for _, grant := range grants {
					if e := add("grant", grant.ID, task.RunID, map[string]any{"task_id": grant.TaskID, "state": grant.State, "run_version": grant.RunVersion, "worker_epoch": grant.WorkerEpoch, "expires_at": grant.ExpiresAt}); e != nil {
						return e
					}
				}
				return nil
			}).Error; e != nil {
				return e
			}
			var operations []model.TeamToolOperation
			if e := tx.Select("id", "run_id", "task_id", "grant_id", "tool_name", "state", "result_json", "result_digest").Where("run_id = ? AND task_id = ?", task.RunID, task.ID).Order("id").FindInBatches(&operations, 64, func(_ *gorm.DB, _ int) error {
				for _, op := range operations {
					if e := add("operation", op.ID, task.RunID, map[string]any{"task_id": op.TaskID, "grant_id": op.GrantID, "tool_name": op.ToolName, "state": op.State, "result_json": string(op.ResultJSON), "result_digest": op.ResultDigest}); e != nil {
						return e
					}
				}
				return nil
			}).Error; e != nil {
				return e
			}
			var submissions []model.TeamRoleSubmission
			if e := tx.Where("run_id = ? AND task_id = ?", task.RunID, task.ID).Order("id").FindInBatches(&submissions, 64, func(_ *gorm.DB, _ int) error {
				for _, submission := range submissions {
					if e := add("submission", submission.ID, task.RunID, map[string]any{"task_id": submission.TaskID, "model_step_id": submission.ModelStepID, "state": submission.State, "candidate_id": submission.CandidateID, "result_json": string(submission.ResultJSON), "result_digest": submission.ResultDigest, "validation_json": string(submission.ValidationJSON)}); e != nil {
						return e
					}
				}
				return nil
			}).Error; e != nil {
				return e
			}
			var handoffs []model.TeamHandoffCandidate
			if e := tx.Select("id", "run_id", "task_id", "kind", "run_version", "state", "commit_id", "committed_receipt_id", "payload_digest", "file_digest").Where("run_id = ? AND task_id = ?", task.RunID, task.ID).Order("id").FindInBatches(&handoffs, 64, func(_ *gorm.DB, _ int) error {
				for _, handoff := range handoffs {
					if e := add("handoff", handoff.ID, task.RunID, map[string]any{"task_id": handoff.TaskID, "kind": handoff.Kind, "run_version": handoff.RunVersion, "state": handoff.State, "commit_id": handoff.CommitID, "committed_receipt_id": handoff.CommittedReceiptID, "payload_digest": handoff.PayloadDigest, "file_digest": handoff.FileDigest}); e != nil {
						return e
					}
				}
				return nil
			}).Error; e != nil {
				return e
			}
		}
		return nil
	}).Error
	if err != nil {
		return nil, nil, false, err
	}
	return evidence, missing, pending, nil
}

func teamPatrolEvidenceRunScope(root, source model.TeamRun) bool {
	if root.OwnerKey != source.OwnerKey || root.UserID != source.UserID || root.AnswerUserID != source.AnswerUserID || root.TeamID != source.TeamID || root.ProjectID != source.ProjectID || root.SessionID != source.SessionID || root.ClientInstanceID != source.ClientInstanceID || root.WorkspaceID != source.WorkspaceID || root.WorkspaceEpoch != source.WorkspaceEpoch {
		return false
	}
	// A task-level review may inspect the child run's own accepted turn. It
	// does not turn that child into authority over its parent or descendants.
	if source.ID == root.ID {
		return true
	}
	return root.ParentRunID == "" && root.WorkstreamKind != "intake" && source.ParentRunID == root.ID && source.SourceRunID == root.ID && source.WorkstreamKind == "intake"
}

func teamPatrolEvidenceNextAction(action string) bool {
	return strings.TrimSpace(action) != "" && action != "none"
}

func teamPatrolPlannerTurn(raw []byte) (string, []byte, error) {
	var request struct {
		Input []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"input"`
	}
	if common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.Unmarshal(raw, &request) != nil {
		return "", nil, errors.New("invalid frozen planner request")
	}
	var found string
	var original []byte
	for _, entry := range request.Input {
		if entry.Role != "user" {
			continue
		}
		var content string
		if common.Unmarshal(entry.Content, &content) != nil {
			continue
		}
		var view struct {
			CurrentTurnID string          `json:"current_turn_id"`
			TurnID        string          `json:"turn_id"`
			CurrentInput  json.RawMessage `json:"current_input"`
		}
		if common.ValidateJSONNoDuplicateObjectKeys([]byte(content)) != nil || common.Unmarshal([]byte(content), &view) != nil {
			continue
		}
		id := view.CurrentTurnID
		if id == "" {
			id = view.TurnID
		}
		if id == "" {
			continue
		}
		if view.CurrentTurnID != "" && view.TurnID != "" && view.CurrentTurnID != view.TurnID || found != "" {
			return "", nil, errors.New("ambiguous frozen planner turn")
		}
		found, original = id, append([]byte(nil), view.CurrentInput...)
	}
	return found, original, nil
}
