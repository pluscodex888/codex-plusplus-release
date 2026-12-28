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

const teamFlowHandoffKind = "flow_check_result"

func (s TeamRunService) prepareTeamFlowHandoff(ctx context.Context, owner TeamOwner, runID, checkID, clientID string) (*model.TeamHandoffCandidate, error) {
	var candidate model.TeamHandoffCandidate
	err := teamLifecycleTransaction(ctx, s.DB, runID, func(tx *gorm.DB) error {
		run, e := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), runID)
		if e != nil {
			return e
		}
		source, e := readTeamFlowResultSource(tx, *run, owner, checkID, clientID)
		if e != nil {
			return e
		}
		var submission model.TeamRoleSubmission
		if e = tx.Where("id = ? AND run_id = ? AND task_id = ? AND model_step_id = ?", source.Check.ResultSubmissionID, runID, source.Task.ID, source.Step.ID).First(&submission).Error; e != nil {
			return e
		}
		if submission.ResultDigest != source.Check.ResultDigest || submission.ResultJSON != source.Check.ResultJSON {
			return teamFlowExecutionError("result_conflict")
		}
		var prior model.TeamHandoffCandidate
		if source.Check.OutboxID != "" {
			if e = tx.Where("id = ? AND flow_check_id = ? AND flow_submission_id = ?", source.Check.OutboxID, checkID, submission.ID).First(&prior).Error; e != nil {
				return e
			}
			if prior.State == "accepted" || prior.State == "proposed" && prior.BaseReceiptID == run.InputSnapshotID && prior.RunVersion == run.Version {
				candidate = prior
				return nil
			}
		}
		var receipt model.TeamContextReceipt
		if e = tx.Where("id = ? AND owner_key = ? AND binding_id = ? AND session_id = ? AND workspace_epoch = ?", run.InputSnapshotID, run.OwnerKey, run.BindingID, run.SessionID, run.WorkspaceEpoch).First(&receipt).Error; e != nil {
			return e
		}
		var binding model.TeamWorkspaceBinding
		if e = tx.Where("id = ? AND latest_receipt_id = ?", run.BindingID, receipt.ID).First(&binding).Error; e != nil {
			return teamFlowExecutionError("document_rebase_required")
		}
		var envelope dto.TeamContextEnvelope
		if verifyTeamContextMirror(receipt) != nil || common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) != nil {
			return teamFlowExecutionError("document_invalid")
		}
		audit, e := teamFlowAuditBody(source, submission)
		if e != nil {
			return e
		}
		candidate, e = makeTeamFlowHandoffCandidate(*run, source.Check, submission, receipt, envelope, audit, prior.ID)
		if e != nil {
			return e
		}
		if e = tx.Create(&candidate).Error; e != nil {
			return e
		}
		if prior.ID != "" {
			if e = tx.Model(&model.TeamHandoffCandidate{}).Where("id = ? AND state = ?", prior.ID, "proposed").Update("state", "superseded").Error; e != nil {
				return e
			}
		}
		if e = tx.Model(&model.TeamRoleSubmission{}).Where("id = ?", submission.ID).Updates(map[string]any{"candidate_id": candidate.ID, "state": "proposed", "updated_at": time.Now().Unix()}).Error; e != nil {
			return e
		}
		return tx.Model(&model.TeamGoalPatrolCheck{}).Where("id = ?", checkID).Updates(map[string]any{"outbox_id": candidate.ID, "state": "awaiting_document_commit", "reason_code": "document_candidate_ready", "revision": gorm.Expr("revision + 1")}).Error
	})
	return &candidate, err
}

func makeTeamFlowHandoffCandidate(run model.TeamRun, check model.TeamGoalPatrolCheck, submission model.TeamRoleSubmission, receipt model.TeamContextReceipt, envelope dto.TeamContextEnvelope, audit []byte, priorID string) (model.TeamHandoffCandidate, error) {
	c := model.TeamHandoffCandidate{ID: common.GetUUID(), RunID: run.ID, TaskID: check.OriginalTaskID, Kind: teamFlowHandoffKind, RunVersion: run.Version, BaseReceiptID: receipt.ID, BaseFileDigest: envelope.Handoff.FileDigest, CommitID: common.GetUUID(), State: "proposed", FlowCheckID: check.ID, FlowSubmissionID: submission.ID, SupersedesCandidateID: priorID, CreatedAt: time.Now().Unix()}
	invalid := teamFlowExecutionError("document_conflict")
	if envelope.Handoff.Revision >= 9007199254740991 {
		return c, invalid
	}
	var document map[string]json.RawMessage
	if common.DecodeJsonStrict([]byte(envelope.Handoff.Content), &document) != nil || document == nil {
		return c, invalid
	}
	audits := map[string]json.RawMessage{}
	if raw := document["goal_patrol_audits"]; len(raw) > 0 {
		if common.DecodeJsonStrict(raw, &audits) != nil || audits == nil {
			return c, invalid
		}
	}
	report := map[string]json.RawMessage{}
	if raw := audits[check.ReportID]; len(raw) > 0 {
		if common.DecodeJsonStrict(raw, &report) != nil || report == nil {
			return c, invalid
		}
	}
	checks := map[string]json.RawMessage{}
	if raw := report["flow_checks"]; len(raw) > 0 {
		if common.DecodeJsonStrict(raw, &checks) != nil || checks == nil {
			return c, invalid
		}
	}
	if old := checks[check.ID]; len(old) > 0 {
		a, e1 := TeamJSONDigest(old)
		b, e2 := TeamJSONDigest(audit)
		if e1 != nil || e2 != nil || a != b {
			return c, invalid
		}
	}
	checks[check.ID] = audit
	report["flow_checks"], _ = common.Marshal(checks)
	audits[check.ReportID], _ = common.Marshal(report)
	document["goal_patrol_audits"], _ = common.Marshal(audits)
	document["revision"], _ = common.Marshal(envelope.Handoff.Revision + 1)
	document["last_commit_id"], _ = common.Marshal(c.CommitID)
	document["parent_digest"], _ = common.Marshal(envelope.Handoff.PayloadDigest)
	delete(document, "payload_digest")
	body, e := common.Marshal(document)
	if e != nil {
		return c, e
	}
	c.PayloadDigest, e = TeamHandoffDigest(body)
	if e != nil {
		return c, e
	}
	document["payload_digest"], _ = common.Marshal(c.PayloadDigest)
	body, e = common.Marshal(document)
	if e != nil {
		return c, e
	}
	if len(body) > dto.TeamContextByteBudget {
		return c, teamProtocolError("team_handoff_too_large", 413, "flow audit document exceeds its byte budget")
	}
	c.Content = model.TeamDocument(body)
	c.FileDigest = TeamBytesDigest(body)
	return c, nil
}

func (s TeamRunService) acceptTeamFlowHandoff(ctx context.Context, owner TeamOwner, candidate model.TeamHandoffCandidate, commitID, receiptID string) error {
	if candidate.FlowCheckID == "" || candidate.FlowSubmissionID == "" || candidate.CommitID != commitID {
		return teamFlowExecutionError("document_conflict")
	}
	receipt, e := (TeamContextService{DB: s.DB}).Read(ctx, owner, receiptID)
	if e != nil {
		return e
	}
	base, e := (TeamContextService{DB: s.DB}).Read(ctx, owner, candidate.BaseReceiptID)
	if e != nil {
		return e
	}
	var envelope, original dto.TeamContextEnvelope
	if common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) != nil || common.DecodeJsonStrict([]byte(base.EnvelopeJSON), &original) != nil {
		return teamFlowExecutionError("document_invalid")
	}
	if receipt.BindingID != base.BindingID || envelope.BaseContextReceiptID != base.ID || envelope.Handoff.Content != string(candidate.Content) || envelope.Handoff.PayloadDigest != candidate.PayloadDigest || envelope.Handoff.FileDigest != candidate.FileDigest || len(envelope.History.Items) < len(original.History.Items) {
		return teamFlowExecutionError("document_conflict")
	}
	before, _ := common.Marshal([]any{original.History.Items, original.Constraints, original.ToolsCapabilities, original.CurrentGoal, original.Objectives})
	after, _ := common.Marshal([]any{envelope.History.Items[:len(original.History.Items)], envelope.Constraints, envelope.ToolsCapabilities, envelope.CurrentGoal, envelope.Objectives})
	a, e1 := TeamJSONDigest(before)
	b, e2 := TeamJSONDigest(after)
	if e1 != nil || e2 != nil || a != b {
		return teamFlowExecutionError("document_conflict")
	}
	if e = validateTeamDocumentRegistryReadback([]byte(original.Handoff.Content), []byte(candidate.Content), envelope); e != nil {
		return e
	}
	conflict := false
	e = teamLifecycleTransaction(ctx, s.DB, candidate.RunID, func(tx *gorm.DB) error {
		run, err := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), candidate.RunID)
		if err != nil {
			return err
		}
		source, err := readTeamFlowResultSource(tx, *run, owner, candidate.FlowCheckID, envelope.ClientInstanceID)
		if err != nil {
			return err
		}
		if receipt.UserID != run.UserID || receipt.AnswerUserID != run.AnswerUserID || receipt.ProjectID != run.ProjectID || receipt.BindingID != run.BindingID || receipt.SessionID != run.SessionID || receipt.WorkspaceEpoch != run.WorkspaceEpoch || envelope.WorkspaceID != run.WorkspaceID {
			return teamFlowExecutionError("result_identity_conflict")
		}
		var current model.TeamHandoffCandidate
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND flow_check_id = ? AND flow_submission_id = ?", candidate.ID, source.Check.ID, source.Check.ResultSubmissionID).First(&current).Error; err != nil {
			return err
		}
		if current.Content != candidate.Content || current.CommitID != commitID {
			return teamFlowExecutionError("document_conflict")
		}
		if current.State == "accepted" && current.CommittedReceiptID == receiptID && source.Check.DocumentReceiptID == receiptID {
			return nil
		}
		if source.Check.OutboxID != candidate.ID || current.State != "proposed" || run.Version != candidate.RunVersion || run.InputSnapshotID != candidate.BaseReceiptID {
			conflict = true
			return tx.Model(&model.TeamGoalPatrolCheck{}).Where("id = ?", source.Check.ID).Updates(map[string]any{"state": "document_rebase_required", "reason_code": "document_base_changed", "revision": gorm.Expr("revision + 1")}).Error
		}
		var binding model.TeamWorkspaceBinding
		if err = tx.Where("id = ? AND latest_receipt_id = ?", run.BindingID, receiptID).First(&binding).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return teamFlowExecutionError("document_rebase_required")
			}
			return err
		}
		var submission model.TeamRoleSubmission
		if err = tx.Where("id = ? AND model_step_id = ? AND result_digest = ?", candidate.FlowSubmissionID, source.Step.ID, source.Check.ResultDigest).First(&submission).Error; err != nil {
			return err
		}
		expected, err := teamFlowAuditBody(source, submission)
		if err != nil {
			return err
		}
		rebuilt, err := makeTeamFlowHandoffCandidate(*run, source.Check, submission, *base, original, expected, candidate.SupersedesCandidateID)
		if err != nil {
			return err
		}
		// Generated commit IDs differ, so compare the complete audit namespace;
		// all remaining fields were already frozen by this exact candidate.
		var got, want map[string]json.RawMessage
		if common.Unmarshal([]byte(candidate.Content), &got) != nil || common.Unmarshal([]byte(rebuilt.Content), &want) != nil {
			return teamFlowExecutionError("document_invalid")
		}
		gd, ge := TeamJSONDigest(got["goal_patrol_audits"])
		wd, we := TeamJSONDigest(want["goal_patrol_audits"])
		if ge != nil || we != nil || gd != wd {
			return teamFlowExecutionError("document_conflict")
		}
		now := time.Now().Unix()
		if err = tx.Model(&current).Updates(map[string]any{"state": "accepted", "committed_receipt_id": receiptID}).Error; err != nil {
			return err
		}
		if err = tx.Model(&submission).Updates(map[string]any{"state": "accepted", "updated_at": now}).Error; err != nil {
			return err
		}
		if err = tx.Model(&model.TeamGoalPatrolCheck{}).Where("id = ?", source.Check.ID).Updates(map[string]any{"state": "completed", "reason_code": "validated_audit_document_acknowledged", "document_receipt_id": receiptID, "document_acknowledged_at": now, "revision": gorm.Expr("revision + 1")}).Error; err != nil {
			return err
		}
		if err = tx.Model(&model.TeamGrant{}).Where("id = ?", source.Grant.ID).Update("state", "revoked").Error; err != nil {
			return err
		}
		if err = tx.Model(&model.TeamTask{}).Where("id = ?", source.Task.ID).Updates(map[string]any{"state": "succeeded", "next_action": "none", "waiting_reason": "", "result_json": submission.ResultJSON, "result_digest": submission.ResultDigest, "updated_at": now}).Error; err != nil {
			return err
		}
		originalRun := *run
		originalRun.Version = source.Check.RunVersion
		originalRun.WorkerEpoch = source.Check.WorkerEpoch
		if err = advanceTeamDispatchTx(tx, originalRun, source.Task, source.Grant, TeamDispatchSucceeded, "", map[string]any{"flow_check_id": source.Check.ID, "audit_receipt_id": receiptID}); err != nil {
			return err
		}
		// The original expert report remains the original admission/accounting
		// identity. Update that exact historical row, never its active successor.
		if source.Check.Kind == TeamExpertFlowCheck {
			var result dto.TeamRoleResult
			if err = common.DecodeJsonStrict([]byte(submission.ResultJSON), &result); err != nil {
				return err
			}
			evaluation, err := decodeTeamPatrolRoleEvaluation(source.Task, result)
			if err != nil {
				return err
			}
			mapped := TeamGoalPatrolExpertResult{RunID: run.ID, ReportID: source.Check.ReportID, Model: source.Task.Model, Quality: evaluation.Quality, Summary: result.Summary, Findings: evaluation.Findings, NextActions: evaluation.NextActions, EvidenceRefs: evaluation.EvidenceRefs, EvaluationSchema: evaluation.Schema, RequirementsDigest: evaluation.RequirementsDigest, RequirementReviews: evaluation.RequirementReviews, LoopFollowupReviews: evaluation.LoopFollowupReviews}
			mappedBody, err := common.Marshal(mapped)
			if err != nil {
				return err
			}
			mappedDigest, err := TeamJSONDigest(mappedBody)
			if err != nil {
				return err
			}
			target := tx.Model(&model.TeamGoalPatrolReport{}).Where("id = ? AND owner_key = ?", source.Check.ReportID, run.OwnerKey)
			if source.Check.AttemptID != "" {
				target = tx.Model(&model.TeamGoalPatrolAttempt{}).Where("id = ? AND report_id = ?", source.Check.AttemptID, source.Check.ReportID)
			}
			if err = target.Updates(map[string]any{"expert_state": "completed", "quality": evaluation.Quality, "expert_result_json": model.TeamDocument(mappedBody), "expert_result_digest": mappedDigest, "expert_response_digest": source.Step.ResponseDigest, "goal_commit_id": commitID, "goal_receipt_id": receiptID, "updated_at": now}).Error; err != nil {
				return err
			}
		}
		return tx.Model(&model.TeamRun{}).Where("id = ? AND input_snapshot_id = ? AND version = ?", run.ID, base.ID, run.Version).Updates(map[string]any{"input_snapshot_id": receiptID, "updated_at": now}).Error
	})
	if e == nil && conflict {
		return teamFlowExecutionError("document_rebase_required")
	}
	return e
}
