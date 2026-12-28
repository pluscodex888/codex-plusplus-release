package service

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Change this policy only for a relevant validation-rule change. A deployment
// timestamp/build identifier is never repair evidence.
const teamDesignAckValidationPolicy = "team-design-ack-validation/v1"

// Shared with the committing ACK path; this function performs no DB writes.
func validateTeamHandoffCommit(candidate model.TeamHandoffCandidate, receipt, base model.TeamContextReceipt, envelope, original dto.TeamContextEnvelope, verifiedHistorySupplement ...bool) error {
	if receipt.BindingID != base.BindingID || envelope.BaseContextReceiptID != base.ID || envelope.Handoff.Content != string(candidate.Content) || envelope.Handoff.PayloadDigest != candidate.PayloadDigest || envelope.Handoff.FileDigest != candidate.FileDigest || len(envelope.History.Items) < len(original.History.Items) {
		return teamProtocolError("team_handoff_conflict", 409, "local commit does not match the accepted handoff baseline")
	}
	// An ACK commits this delivery, not a new user turn. Changing its goals
	// here would advance the context without fencing the original assignment.
	if envelope.CurrentGoal != original.CurrentGoal || envelope.Objectives.Digest != original.Objectives.Digest {
		return teamProtocolError("team_handoff_conflict", 409, "handoff changed its accepted goals; submit a new user turn")
	}
	before, _ := common.Marshal([]any{original.History.Items, original.Constraints, original.ToolsCapabilities})
	retained := envelope.History.Items[:len(original.History.Items)]
	if len(verifiedHistorySupplement) == 1 && verifiedHistorySupplement[0] {
		retained = original.History.Items
	}
	after, _ := common.Marshal([]any{retained, envelope.Constraints, envelope.ToolsCapabilities})
	a, e1 := TeamJSONDigest(before)
	b, e2 := TeamJSONDigest(after)
	if e1 != nil || e2 != nil || a != b {
		return teamProtocolError("team_handoff_conflict", 409, "committed history prefix or execution constraints changed during handoff")
	}
	if err := validateTeamDocumentRegistryReadback([]byte(original.Handoff.Content), []byte(candidate.Content), envelope); err != nil {
		return err
	}
	return nil
}

func validateTeamDesignHandoffTx(tx *gorm.DB, run model.TeamRun, task model.TeamTask, candidate model.TeamHandoffCandidate, envelope dto.TeamContextEnvelope) (*model.TeamRoleSubmission, *dto.TeamRoleResult, error) {
	var submission model.TeamRoleSubmission
	var result dto.TeamRoleResult
	if err := tx.Where("candidate_id = ? AND run_id = ? AND task_id = ?", candidate.ID, run.ID, task.ID).First(&submission).Error; err != nil {
		return nil, nil, teamDesignQueryError(err)
	}
	if common.DecodeJsonStrict([]byte(submission.ResultJSON), &result) != nil {
		return nil, nil, teamDesignInvalid()
	}
	if _, _, err := teamDesignDelivery(tx, run, task, result, envelope); err != nil {
		return nil, nil, err
	}
	return &submission, &result, nil
}

func validateTeamDesignAckRepairTx(tx *gorm.DB, run model.TeamRun, task model.TeamTask, candidate model.TeamHandoffCandidate, base, receipt model.TeamContextReceipt, body []byte) (*dto.TeamHandoffAckValidationResponse, error) {
	var envelope, original dto.TeamContextEnvelope
	if common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope) != nil || common.Unmarshal([]byte(base.EnvelopeJSON), &original) != nil {
		return nil, teamProtocolError("team_handoff_conflict", 409, "handoff context is invalid")
	}
	if err := validateTeamHandoffCommit(candidate, receipt, base, envelope, original); err != nil {
		return nil, err
	}
	var spec dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(task.Specification), &spec) != nil || spec.Purpose != teamDesignDocumentPurpose {
		return nil, teamDesignInvalid()
	}
	// teamDesignDelivery checks the frozen small-team configuration and rejects
	// visual/context outputs: no protection installation is part of this scope.
	submission, result, err := validateTeamDesignHandoffTx(tx, run, task, candidate, envelope)
	if err != nil {
		return nil, err
	}
	bundle, bundleRow, err := readTeamBundle(tx, run, task)
	if err != nil {
		return nil, err
	}
	var snapshot model.TeamExecutionSnapshot
	if err = tx.Where("id = ? AND team_id = ? AND user_id = ?", run.ConfigSnapshotID, run.TeamID, run.UserID).First(&snapshot).Error; err != nil {
		return nil, err
	}
	var initial model.TeamContextReceipt
	if err = tx.Where("id = ? AND owner_key = ? AND binding_id = ?", bundle.InputSnapshotID, run.OwnerKey, run.BindingID).First(&initial).Error; err != nil {
		return nil, teamDesignQueryError(err)
	}
	// Include only validator inputs, with original immutable content identities.
	// Authentication freshness, observation time and build IDs are deliberately
	// absent. The frozen bundle digest includes its original lifetime unchanged.
	facts := []any{
		teamDesignAckValidationPolicy, TeamBytesDigest(body),
		[]any{run.ID, run.OwnerKey, run.UserID, run.AnswerUserID, run.TeamID, run.ProjectID, run.BindingID, run.SessionID, run.ClientInstanceID, run.WorkspaceID, run.WorkspaceEpoch, run.State, run.Version, run.WorkerEpoch, run.InputSnapshotID},
		[]any{candidate.ID, candidate.Kind, candidate.TaskID, candidate.RunVersion, candidate.BaseReceiptID, candidate.CommitID, candidate.State, candidate.FileDigest, candidate.PayloadDigest, candidate.Content},
		[]any{base.ID, base.Digest, base.EnvelopeJSON, receipt.ID, receipt.Digest, receipt.EnvelopeJSON},
		[]any{task.ID, task.RoleKey, task.AcceptanceOwner, task.State, task.PlanVersion, task.WorkerEpoch, task.Version, task.Specification},
		[]any{submission.ID, submission.CandidateID, submission.TaskID, submission.RunID, submission.ResultJSON},
		[]any{bundleRow.ID, bundleRow.RunVersion, bundleRow.WorkerEpoch, bundle.Digest},
		[]any{snapshot.ID, snapshot.Digest, snapshot.ConfigJSON, initial.ID, initial.Digest, initial.EnvelopeJSON},
	}
	for _, delivery := range result.Deliverables {
		parts := strings.SplitN(delivery.ArtifactRef, ":", 3)
		var op model.TeamToolOperation
		if err = tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ?", parts[1], run.ID, task.ID, "completed").First(&op).Error; err != nil {
			return nil, teamDesignQueryError(err)
		}
		var grant model.TeamGrant
		if err = tx.Select("id,run_id,task_id,run_version,worker_epoch").Where("id = ? AND run_id = ? AND task_id = ?", op.GrantID, run.ID, task.ID).First(&grant).Error; err != nil {
			return nil, teamDesignQueryError(err)
		}
		facts = append(facts, []any{op.ID, op.RunID, op.TaskID, op.GrantID, op.State, op.ToolName, op.RequestJSON, op.RequestDigest, op.ResultJSON, op.ResultDigest, grant.RunVersion, grant.WorkerEpoch})
	}
	raw, err := common.Marshal(facts)
	if err != nil {
		return nil, err
	}
	return &dto.TeamHandoffAckValidationResponse{Schema: dto.TeamHandoffAckValidationSchema, Ready: true, RunID: run.ID, CandidateID: candidate.ID, CommitID: candidate.CommitID, ContextReceiptID: receipt.ID, BodySHA256: TeamBytesDigest(body), RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, ValidationPolicy: teamDesignAckValidationPolicy, EvidenceDigest: TeamBytesDigest(raw), ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, SessionID: run.SessionID}, nil
}
