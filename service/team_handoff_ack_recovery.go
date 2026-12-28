package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RecoverHandoffAck delivers only an already committed role-result receipt.
// The current gateway principal authorizes delivery, not a past model grant.
// Ordinary projects have no whole-run deadline; current device authority and
// the original run/context fences apply at the transaction's write boundary.
func (s TeamRunService) RecoverHandoffAck(ctx context.Context, owner TeamOwner, runID, candidateID, commitID, receiptID string) error {
	_, err := s.recoverOrValidateHandoffAck(ctx, owner, runID, candidateID, commitID, receiptID, nil)
	return err
}

// ValidateHandoffAck only checks the saved design-document delivery. The body
// digest binds the result to the exact failed request, including whitespace.
func (s TeamRunService) ValidateHandoffAck(ctx context.Context, owner TeamOwner, runID, candidateID string, body []byte) (*dto.TeamHandoffAckValidationResponse, error) {
	var request dto.TeamHandoffAckRequest
	if len(body) == 0 || len(body) > 32*1024 || common.DecodeJsonStrict(body, &request) != nil || request.CommitID == "" || request.ContextReceiptID == "" {
		return nil, teamProtocolError("team_control_invalid", 400, "invalid team control request")
	}
	source, present := GetTeamCommandGatewaySource(ctx)
	if !present || source.Gateway.BodySHA256 != TeamBytesDigest(body) {
		return nil, teamCommandGatewayRequired()
	}
	return s.recoverOrValidateHandoffAck(ctx, owner, runID, candidateID, request.CommitID, request.ContextReceiptID, body)
}

// Both operations share current owner/device and original receipt/CAS fences.
// A non-nil validation body takes the read-only branch before AcceptHandoff.
func (s TeamRunService) recoverOrValidateHandoffAck(ctx context.Context, owner TeamOwner, runID, candidateID, commitID, receiptID string, validationBody []byte) (*dto.TeamHandoffAckValidationResponse, error) {
	source, present := GetTeamCommandGatewaySource(ctx)
	current := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if owner.UserID <= 0 || owner.AnswerUserID == "" || !present || source.Gateway.Version != dto.TeamCommandGatewayVersion || source.Gateway.FrameMethod != 82 ||
			source.Gateway.UserID != owner.UserID || source.Gateway.AnswerUserID != owner.AnswerUserID ||
			!teamVisualGatewayDeviceFresh(source.Device, source.Gateway.VerifiedAt, time.Now()) {
			return teamCommandGatewayRequired()
		}
		return nil
	}
	if err := current(); err != nil {
		return nil, err
	}
	var validation *dto.TeamHandoffAckValidationResponse
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var run model.TeamRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", runID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&run).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return teamProtocolError("team_run_not_found", 404, "team run was not found")
			}
			return err
		}
		var candidate model.TeamHandoffCandidate
		if err := tx.Where("id = ? AND run_id = ?", candidateID, runID).First(&candidate).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return teamProtocolError("team_handoff_not_found", 404, "handoff candidate was not found")
			}
			return err
		}
		conflict := func() error {
			return teamProtocolError("team_handoff_conflict", 409, "original role handoff identity changed")
		}
		if candidate.Kind != "role_result" || candidate.CommitID != commitID {
			return conflict()
		}
		contexts := TeamContextService{DB: tx}
		receipt, err := contexts.Read(ctx, owner, receiptID)
		if err != nil {
			return err
		}
		base, err := contexts.Read(ctx, owner, candidate.BaseReceiptID)
		if err != nil {
			return err
		}
		var binding model.TeamWorkspaceBinding
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", run.BindingID, run.OwnerKey).First(&binding).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return conflict()
			}
			return err
		}
		if binding.ClientInstanceID != run.ClientInstanceID || binding.WorkspaceID != run.WorkspaceID || binding.WorkspaceEpoch != run.WorkspaceEpoch ||
			binding.SessionID != run.SessionID || binding.ProjectID != run.ProjectID || binding.TeamID != run.TeamID {
			return conflict()
		}
		for _, snapshot := range []*model.TeamContextReceipt{base, receipt} {
			var envelope dto.TeamContextEnvelope
			if common.Unmarshal([]byte(snapshot.EnvelopeJSON), &envelope) != nil || snapshot.BindingID != run.BindingID ||
				snapshot.ProjectID != run.ProjectID || snapshot.SessionID != run.SessionID || snapshot.WorkspaceEpoch != run.WorkspaceEpoch || snapshot.TeamID != run.TeamID ||
				envelope.ClientInstanceID != run.ClientInstanceID || envelope.WorkspaceID != run.WorkspaceID || envelope.WorkspaceEpoch != run.WorkspaceEpoch || envelope.SessionID != run.SessionID {
				return conflict()
			}
		}
		if err = current(); err != nil {
			return err
		}
		// Confirmation survives a later pause/cancel/context revision; it writes
		// nothing. An unaccepted candidate still passes the original live CAS.
		if validationBody == nil && candidate.State == "accepted" && candidate.CommittedReceiptID == receiptID {
			return nil
		}
		if candidate.State != "proposed" || run.State != "running" || run.Version != candidate.RunVersion ||
			run.InputSnapshotID != candidate.BaseReceiptID || binding.LatestReceiptID != receiptID {
			return conflict()
		}
		var task model.TeamTask
		if err = tx.Where("id = ? AND run_id = ?", candidate.TaskID, runID).First(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return conflict()
			}
			return err
		}
		if task.PlanVersion != candidate.RunVersion || task.WorkerEpoch != run.WorkerEpoch {
			return conflict()
		}
		if validationBody != nil {
			if task.State != "awaiting_client_commit" {
				return conflict()
			}
			validation, err = validateTeamDesignAckRepairTx(tx, run, task, candidate, *base, *receipt, validationBody)
			if err != nil {
				return err
			}
			return current()
		}
		if err = (TeamRunService{DB: tx}).AcceptHandoff(ctx, owner, runID, candidateID, commitID, receiptID); err != nil {
			return err
		}
		// A lock/SQL wait cannot extend current delivery authorization.
		return current()
	})
	return validation, err
}
