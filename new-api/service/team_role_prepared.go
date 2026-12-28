package service

import (
	"context"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// VerifiedRoleBundle is prepared without an open transaction. Large JSON,
// canonicalization and file/context validation must never hold the run lock.
// The locked phase compares immutable record identity and assignment fences.
type VerifiedRoleBundle struct {
	Run    model.TeamRun
	Task   model.TeamTask
	Bundle TeamRoleBundle
	Record model.TeamRoleBundleRecord
}

func (s TeamRunService) ReadRoleBundle(ctx context.Context, owner TeamOwner, runID, taskID string) (*VerifiedRoleBundle, error) {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	var task model.TeamTask
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", taskID, run.ID).First(&task).Error; err != nil {
		return nil, err
	}
	bundle, row, err := readTeamBundle(s.DB.WithContext(ctx), *run, task)
	if err != nil {
		return nil, err
	}
	if bundle.ExecutionLifetime != nil {
		var receipt model.TeamContextReceipt
		if err := s.DB.WithContext(ctx).Where("id = ?", bundle.InputSnapshotID).First(&receipt).Error; err != nil {
			return nil, err
		}
		var envelope dto.TeamContextEnvelope
		if err := common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope); err != nil {
			return nil, err
		}
		if err := validateTeamRoleLifetimeCapability(envelope, run.CapabilitiesDigest); err != nil {
			return nil, err
		}
	}
	return &VerifiedRoleBundle{Run: *run, Task: task, Bundle: *bundle, Record: *row}, nil
}

func (p VerifiedRoleBundle) ValidateLocked(tx *gorm.DB, run model.TeamRun, task model.TeamTask) error {
	conflict := teamProtocolError("team_role_bundle_conflict", 409, "role assignment changed while preparing inputs")
	if run.ID != p.Run.ID || run.OwnerKey != p.Run.OwnerKey || run.Version != p.Run.Version || run.WorkerEpoch != p.Run.WorkerEpoch || run.InputSnapshotID != p.Run.InputSnapshotID || run.ConfigSnapshotID != p.Run.ConfigSnapshotID || run.ConfigSnapshotDigest != p.Run.ConfigSnapshotDigest || task.ID != p.Task.ID || task.Version != p.Task.Version || task.PlanVersion != p.Task.PlanVersion || task.Model != p.Task.Model || task.ReasoningEffort != p.Task.ReasoningEffort {
		return conflict
	}
	var count int64
	// The record's input is frozen. The current receipt is separately checked
	// against p.Run above so an ACK racing preparation still requires a retry.
	if err := tx.Model(&model.TeamRoleBundleRecord{}).Where("id = ? AND task_id = ? AND run_id = ? AND digest = ? AND input_snapshot_id = ? AND run_version = ? AND worker_epoch = ?", p.Record.ID, task.ID, run.ID, p.Record.Digest, p.Record.InputSnapshotID, run.Version, run.WorkerEpoch).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return conflict
	}
	return nil
}

type teamToolEvidenceVersion struct{ ID, State, ResultDigest string }

func teamEvidenceVersions(tx *gorm.DB, taskID string) ([]teamToolEvidenceVersion, error) {
	var versions []teamToolEvidenceVersion
	err := tx.Model(&model.TeamToolOperation{}).Select("id, state, result_digest").Where("task_id = ?", taskID).Order("id ASC").Find(&versions).Error
	return versions, err
}

func validateTeamEvidenceVersions(tx *gorm.DB, taskID string, expected []teamToolEvidenceVersion) error {
	actual, err := teamEvidenceVersions(tx, taskID)
	if err != nil {
		return err
	}
	conflict := teamProtocolError("team_evidence_changed", 409, "execution evidence changed while preparing handoff")
	if len(actual) != len(expected) {
		return conflict
	}
	for i := range actual {
		if actual[i] != expected[i] {
			return conflict
		}
	}
	return nil
}

func validateTeamCompletedStep(tx *gorm.DB, step model.TeamModelStep) error {
	var count int64
	if err := tx.Model(&model.TeamModelStep{}).Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ? AND state = ? AND response_digest = ?", step.ID, step.RunID, step.TaskID, step.GrantID, "completed", step.ResponseDigest).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return teamProtocolError("team_role_terminal_required", 409, "complete model evidence changed before handoff")
	}
	return nil
}
