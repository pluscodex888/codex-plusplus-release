package service

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamVisualHandoffCommitted = "withdrawn_local_committed"

func teamVisualHandoffRecoveryRequired() error {
	return teamProtocolError("team_handoff_recovery_required", 409, "withdrawn handoff requires its exact saved local context; preserve local files and reconcile")
}

// Follow the original submission to its exact grant. A withdrawal of another
// task/state or a new grant cannot dispose this candidate.
func teamVisualHandoffGrant(tx *gorm.DB, run model.TeamRun, candidate model.TeamHandoffCandidate, current bool) (model.TeamGrant, error) {
	var grant model.TeamGrant
	if current {
		// Keep each model/WHERE independent while retaining current-read locks.
		// A reused initialized GORM chain would retain the submission table.
		tx = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Session(&gorm.Session{})
	}
	if candidate.Kind != "role_result" || candidate.RunID != run.ID || candidate.TaskID == "" {
		return grant, teamVisualHandoffRecoveryRequired()
	}
	var submission model.TeamRoleSubmission
	if err := tx.Where("candidate_id = ? AND run_id = ? AND task_id = ?", candidate.ID, run.ID, candidate.TaskID).First(&submission).Error; err != nil {
		return grant, err
	}
	var step model.TeamModelStep
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ?", submission.ModelStepID, run.ID, candidate.TaskID).First(&step).Error; err != nil {
		return grant, err
	}
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ? AND run_version = ?", step.GrantID, run.ID, candidate.TaskID, candidate.RunVersion).First(&grant).Error; err != nil {
		return grant, err
	}
	if grant.VisualBindingDigest == "" {
		return grant, teamVisualHandoffRecoveryRequired()
	}
	return grant, nil
}

func teamVisualHandoffProjection(candidate model.TeamHandoffCandidate, grant model.TeamGrant, decision string) *dto.TeamVisualHandoffRecoveryResponse {
	disposition, receipt := "recovery_required", ""
	if candidate.State == teamVisualHandoffCommitted {
		disposition, receipt = candidate.State, candidate.CommittedReceiptID
	}
	return &dto.TeamVisualHandoffRecoveryResponse{Schema: dto.TeamVisualHandoffRecoverySchema, RunID: candidate.RunID,
		CandidateID: candidate.ID, CommitID: candidate.CommitID, BaseReceiptID: candidate.BaseReceiptID,
		FileDigest: candidate.FileDigest, PayloadDigest: candidate.PayloadDigest, GrantID: grant.ID, RevokeDecisionID: decision,
		Disposition: disposition, ContextReceiptID: receipt, QuiescencePending: grant.VisualRevokeClosedAt == 0}
}

// A recovery read remains available after stop, epoch change, or feature
// disablement. It returns facts only and never repeats a file write or permit.
func (s TeamRunService) ReadVisualHandoffRecovery(ctx context.Context, owner TeamOwner, runID, candidateID string) (*dto.TeamVisualHandoffRecoveryResponse, error) {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	var result *dto.TeamVisualHandoffRecoveryResponse
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.TeamRun
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", run.ID, run.OwnerKey).First(&current).Error; e != nil {
			return e
		}
		var candidate model.TeamHandoffCandidate
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", candidateID, current.ID).First(&candidate).Error; e != nil {
			return e
		}
		grant, e := teamVisualHandoffGrant(tx, current, candidate, true)
		if e != nil {
			return e
		}
		decision, e := teamVisualGrantRevocation(tx, current, grant.ID, true)
		if e != nil {
			return e
		}
		if decision == "" || candidate.State != "proposed" && candidate.State != teamVisualHandoffCommitted {
			return teamVisualHandoffRecoveryRequired()
		}
		result = teamVisualHandoffProjection(candidate, grant, decision)
		return nil
	})
	return result, err
}

// Read-only routing hint: removed candidates are exposed as recoveries rather
// than ordinary ACK work. No synthetic receipt, new authority or local action
// is created by polling a run. Legacy/no-visual candidates retain their wire.
func (s TeamRunService) VisualHandoffRecoveries(ctx context.Context, owner TeamOwner, runID string, candidates []model.TeamHandoffCandidate) ([]dto.TeamVisualHandoffRecoveryResponse, error) {
	result := []dto.TeamVisualHandoffRecoveryResponse{}
	if len(candidates) == 0 {
		return result, nil
	}
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	var protected int64
	if err = s.DB.WithContext(ctx).Model(&model.TeamGrant{}).Where("run_id = ? AND visual_binding_digest <> ?", runID, "").Count(&protected).Error; err != nil || protected == 0 {
		return result, err
	}
	for _, candidate := range candidates {
		if candidate.Kind != "role_result" {
			continue
		}
		grant, e := teamVisualHandoffGrant(s.DB.WithContext(ctx), *run, candidate, false)
		if e != nil {
			var protocol *dto.TeamProtocolError
			if errors.As(e, &protocol) && protocol.Code == "team_handoff_recovery_required" {
				continue
			}
			return nil, e
		}
		decision, e := teamVisualGrantRevocation(s.DB.WithContext(ctx), *run, grant.ID, false)
		if e != nil {
			return nil, e
		}
		if decision != "" {
			result = append(result, *teamVisualHandoffProjection(candidate, grant, decision))
		}
	}
	return result, nil
}

func validateTeamVisualHandoffReceipt(run model.TeamRun, candidate model.TeamHandoffCandidate, base, receipt model.TeamContextReceipt) error {
	if verifyTeamContextMirror(base) != nil || verifyTeamContextMirror(receipt) != nil {
		return teamVisualHandoffRecoveryRequired()
	}
	var original, envelope dto.TeamContextEnvelope
	if common.Unmarshal([]byte(base.EnvelopeJSON), &original) != nil || common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope) != nil {
		return teamVisualHandoffRecoveryRequired()
	}
	for _, r := range []model.TeamContextReceipt{base, receipt} {
		if r.OwnerKey != run.OwnerKey || r.UserID != run.UserID || r.AnswerUserID != run.AnswerUserID || r.ProjectID != run.ProjectID || r.BindingID != run.BindingID || r.SessionID != run.SessionID || r.WorkspaceEpoch != run.WorkspaceEpoch || r.TeamID != run.TeamID {
			return teamVisualHandoffRecoveryRequired()
		}
	}
	for _, e := range []dto.TeamContextEnvelope{original, envelope} {
		if e.ProjectID != run.ProjectID || e.TeamID != strconv.FormatInt(run.TeamID, 10) || e.SessionID != run.SessionID || e.ClientInstanceID != run.ClientInstanceID || e.WorkspaceID != run.WorkspaceID || e.WorkspaceEpoch != run.WorkspaceEpoch {
			return teamVisualHandoffRecoveryRequired()
		}
	}
	if base.ID != candidate.BaseReceiptID || original.Handoff.FileDigest != candidate.BaseFileDigest || envelope.BaseContextReceiptID != base.ID || envelope.BaseDigest != base.Digest || envelope.Handoff.Content != string(candidate.Content) || envelope.Handoff.PayloadDigest != candidate.PayloadDigest || envelope.Handoff.FileDigest != candidate.FileDigest || envelope.Handoff.Epoch != original.Handoff.Epoch || envelope.Handoff.Revision != original.Handoff.Revision+1 || len(envelope.History.Items) < len(original.History.Items) || TeamBytesDigest([]byte(candidate.Content)) != candidate.FileDigest {
		return teamVisualHandoffRecoveryRequired()
	}
	before, err := common.Marshal([]any{original.History.Items, original.Constraints, original.ToolsCapabilities, original.Objectives, original.CurrentGoal})
	if err != nil {
		return err
	}
	after, err := common.Marshal([]any{envelope.History.Items[:len(original.History.Items)], envelope.Constraints, envelope.ToolsCapabilities, envelope.Objectives, envelope.CurrentGoal})
	if err != nil {
		return err
	}
	a, e1 := TeamJSONDigest(before)
	b, e2 := TeamJSONDigest(after)
	if e1 != nil || e2 != nil || a != b {
		return teamVisualHandoffRecoveryRequired()
	}
	return validateTeamDocumentRegistryReadback([]byte(original.Handoff.Content), []byte(candidate.Content), envelope)
}

func (s TeamRunService) RecoverVisualHandoff(ctx context.Context, owner TeamOwner, runID, candidateID string, request dto.TeamVisualHandoffRecoveryRequest) (*dto.TeamVisualHandoffRecoveryResponse, error) {
	if request.Schema != dto.TeamVisualHandoffRecoverySchema || !teamDocumentRegistryControlID(request.CommitID) || !teamDocumentRegistryControlID(request.ContextReceiptID) || !teamSHA256Digest(request.FileDigest) {
		return nil, teamProtocolError("team_handoff_recovery_invalid", 400, "invalid handoff recovery request")
	}
	run, err := s.Read(ctx, owner, runID)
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
	var result *dto.TeamVisualHandoffRecoveryResponse
	err = teamLifecycleTransaction(ctx, s.DB, runID, func(tx *gorm.DB) error {
		current, _, e := lockTeamWorkstreamRunScope(tx, run.OwnerKey, runID)
		if e != nil {
			return e
		}
		var candidate model.TeamHandoffCandidate
		if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", candidateID, runID).First(&candidate).Error; e != nil {
			return e
		}
		if candidate.CommitID != request.CommitID || candidate.FileDigest != request.FileDigest {
			return teamVisualHandoffRecoveryRequired()
		}
		var task model.TeamTask
		if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", candidate.TaskID, runID).First(&task).Error; e != nil {
			return e
		}
		grant, e := teamVisualHandoffGrant(tx, *current, candidate, true)
		if e != nil {
			return e
		}
		decision, e := teamVisualGrantRevocation(tx, *current, grant.ID, true)
		if e != nil {
			return e
		}
		if decision == "" {
			return teamVisualHandoffRecoveryRequired()
		}
		if candidate.State == teamVisualHandoffCommitted {
			if candidate.VisualRecoveryDigest != digest || candidate.VisualRecoveryGrantID != grant.ID || candidate.VisualRecoveryDecisionID != decision || candidate.CommittedReceiptID != request.ContextReceiptID {
				return teamVisualHandoffRecoveryRequired()
			}
			result = teamVisualHandoffProjection(candidate, grant, decision)
			result.Replayed = true
			return nil
		}
		if candidate.State != "proposed" || candidate.RunVersion != current.Version || current.InputSnapshotID != candidate.BaseReceiptID || current.State != "running" && current.State != "paused" {
			return teamVisualHandoffRecoveryRequired()
		}
		if task.State != "awaiting_client_commit" || task.PlanVersion != candidate.RunVersion || task.WorkerEpoch != grant.WorkerEpoch {
			return teamVisualHandoffRecoveryRequired()
		}
		var binding model.TeamWorkspaceBinding
		if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", current.BindingID, current.OwnerKey).First(&binding).Error; e != nil {
			return e
		}
		if binding.LatestReceiptID != request.ContextReceiptID || binding.WorkspaceEpoch != current.WorkspaceEpoch || binding.ClientInstanceID != current.ClientInstanceID || binding.WorkspaceID != current.WorkspaceID || binding.ProjectID != current.ProjectID || binding.SessionID != current.SessionID || binding.TeamID != current.TeamID {
			return teamVisualHandoffRecoveryRequired()
		}
		var base, receipt model.TeamContextReceipt
		if e = tx.Where("id = ? AND owner_key = ?", candidate.BaseReceiptID, current.OwnerKey).First(&base).Error; e != nil {
			return e
		}
		if e = tx.Where("id = ? AND owner_key = ?", request.ContextReceiptID, current.OwnerKey).First(&receipt).Error; e != nil {
			return e
		}
		if binding.LatestDigest != receipt.Digest {
			return teamVisualHandoffRecoveryRequired()
		}
		if e = validateTeamVisualHandoffReceipt(*current, candidate, base, receipt); e != nil {
			return e
		}
		candidate.State, candidate.CommittedReceiptID = teamVisualHandoffCommitted, receipt.ID
		candidate.VisualRecoveryGrantID, candidate.VisualRecoveryDecisionID, candidate.VisualRecoveryDigest, candidate.VisualRecoveredAt = grant.ID, decision, digest, time.Now().Unix()
		if e = tx.Save(&candidate).Error; e != nil {
			return e
		}
		changed := tx.Model(&model.TeamRoleSubmission{}).Where("candidate_id = ? AND run_id = ? AND task_id = ? AND state = ?", candidate.ID, current.ID, task.ID, "proposed").Updates(map[string]any{"state": teamVisualHandoffCommitted, "updated_at": candidate.VisualRecoveredAt})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return teamVisualHandoffRecoveryRequired()
		}
		// Local source of truth advances; business acceptance, v2 protection
		// installation and readyTeamReviewTasks are deliberately not invoked.
		current.InputSnapshotID, current.UpdatedAt = receipt.ID, candidate.VisualRecoveredAt
		if e = tx.Save(current).Error; e != nil {
			return e
		}
		if e = persistTeamRunEventTx(tx, current, "handoff.withdrawn_local_committed", map[string]any{"candidate_id": candidate.ID, "commit_id": candidate.CommitID, "context_receipt_id": receipt.ID, "grant_id": grant.ID, "revoke_decision_id": decision, "semantic_accepted": false}); e != nil {
			return e
		}
		result = teamVisualHandoffProjection(candidate, grant, decision)
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Recovery of the saved fact must not roll back when financial/tool
	// quiescence is unknown. The durable grant sweep retries this exact grant.
	_, reconcileErr := reconcileTeamVisualGrant(ctx, s.DB, result.GrantID)
	if reconcileErr != nil {
		result.ReconciliationDeferred = true
		return result, nil
	}
	latest, err := s.ReadVisualHandoffRecovery(ctx, owner, runID, candidateID)
	if err != nil {
		result.ReconciliationDeferred = true
		return result, nil
	}
	latest.Replayed = result.Replayed
	return latest, nil
}
