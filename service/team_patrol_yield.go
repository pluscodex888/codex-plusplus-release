package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type teamPatrolOrdinaryCandidate struct {
	prepared   *VerifiedRoleBundle
	dispatchID string
}

// Prepare the large immutable inputs outside the patrol admission lock.
// Only genuinely queued ordinary work can request the durable opportunity.
func (s TeamRunService) prepareTeamPatrolOrdinaryCandidates(ctx context.Context, owner TeamOwner, run model.TeamRun, authorize func(string) error) ([]teamPatrolOrdinaryCandidate, error) {
	if !run.PatrolOrdinaryYieldPending || authorize == nil || run.State != "running" || run.ParentRunID != "" || run.WorkstreamKind != "" {
		return nil, nil
	}
	var tasks []model.TeamTask
	if err := s.DB.WithContext(ctx).Where("run_id = ? AND plan_version = ? AND worker_epoch = ? AND state = ? AND (purpose IS NULL OR purpose <> ?)", run.ID, run.Version, run.WorkerEpoch, "ready", teamGoalPatrolTask).Order("created_at, id").Find(&tasks).Error; err != nil {
		return nil, err
	}
	var candidates []teamPatrolOrdinaryCandidate
	for _, task := range tasks {
		var dispatches []model.TeamDispatchRecord
		if err := s.DB.WithContext(ctx).Where("owner_key = ? AND run_id = ? AND task_id = ? AND state = ?", run.OwnerKey, run.ID, task.ID, TeamDispatchPending).Order("created_at, id").Find(&dispatches).Error; err != nil {
			return nil, err
		}
		if len(dispatches) == 0 {
			continue
		}
		var prepared *VerifiedRoleBundle
		err := authorize(task.Model)
		if err == nil {
			prepared, err = s.ReadRoleBundle(ctx, owner, run.ID, task.ID)
		}
		if err != nil {
			if !teamPatrolOpportunityDenied(err) {
				return nil, err
			}
			prepared = nil
		}
		for _, dispatch := range dispatches {
			candidates = append(candidates, teamPatrolOrdinaryCandidate{prepared, dispatch.ID})
		}
	}
	return candidates, nil
}

func teamPatrolOpportunityDenied(err error) bool {
	var protocol *dto.TeamProtocolError
	return errors.As(err, &protocol) && protocol.HTTPStatus >= 400 && protocol.HTTPStatus < 500
}

// No lease, grant, event, quota or task state is changed by this predicate.
// New admission calls it under the run lock; GET is an observation only.
func teamPatrolOrdinaryOpportunityTx(tx *gorm.DB, run model.TeamRun, candidates []teamPatrolOrdinaryCandidate) (bool, error) {
	if !run.PatrolOrdinaryYieldPending {
		return false, nil
	}
	// A control pass may enqueue ordinary work between lock-free preparation
	// and admission. Retry rather than silently ignore that new opportunity.
	seen := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		seen[candidate.dispatchID] = true
	}
	ready := tx.Model(&model.TeamTask{}).Select("id").Where("run_id = ? AND plan_version = ? AND worker_epoch = ? AND state = ? AND (purpose IS NULL OR purpose <> ?)", run.ID, run.Version, run.WorkerEpoch, "ready", teamGoalPatrolTask)
	var ids []string
	if err := tx.Model(&model.TeamDispatchRecord{}).Where("owner_key = ? AND run_id = ? AND state = ? AND task_id IN (?)", run.OwnerKey, run.ID, TeamDispatchPending, ready).Pluck("id", &ids).Error; err != nil {
		return false, err
	}
	for _, id := range ids {
		if !seen[id] {
			return false, teamProtocolError("team_patrol_claim_conflict", 409, "ordinary dispatch changed before patrol admission")
		}
	}
	for _, candidate := range candidates {
		prepared := candidate.prepared
		if prepared == nil {
			continue
		}
		if prepared.Run.Version != run.Version || prepared.Run.WorkerEpoch != run.WorkerEpoch || prepared.Run.InputSnapshotID != run.InputSnapshotID {
			return false, teamProtocolError("team_patrol_claim_conflict", 409, "run changed while preparing the ordinary opportunity")
		}
		var task model.TeamTask
		if err := tx.Where("id = ? AND run_id = ?", prepared.Task.ID, run.ID).First(&task).Error; err != nil {
			return false, err
		}
		if task.State != "ready" || task.Purpose == teamGoalPatrolTask || task.PlanVersion != run.Version || task.WorkerEpoch != run.WorkerEpoch {
			continue
		}
		err := validateTeamPatrolOrdinaryCandidateTx(tx, run, task, candidate)
		if err == nil {
			return true, nil
		}
		if !teamPatrolOpportunityDenied(err) {
			return false, err
		}
	}
	return false, nil
}

func validateTeamPatrolOrdinaryCandidateTx(tx *gorm.DB, run model.TeamRun, task model.TeamTask, candidate teamPatrolOrdinaryCandidate) error {
	prepared := candidate.prepared
	if err := validateTaskDispatchBundleTx(tx, candidate.dispatchID, prepared); err != nil {
		return err
	}
	dispatch, err := readTaskDispatchTx(tx, run.OwnerKey, run, task, candidate.dispatchID)
	if err != nil {
		return err
	}
	if dispatch.State != TeamDispatchPending {
		return teamProtocolError("team_dispatch_state_conflict", 409, "an existing dispatch lease is not a new ordinary opportunity")
	}
	if err := prepared.ValidateLocked(tx, run, task); err != nil {
		return err
	}
	_, err = validateTeamNewGrantExecutionTx(tx, run, task, prepared.Bundle)
	return err
}

func (s TeamRunService) HasTeamPatrolOrdinaryOpportunity(ctx context.Context, owner TeamOwner, runID string, authorize func(string) error) (bool, error) {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return false, err
	}
	candidates, err := s.prepareTeamPatrolOrdinaryCandidates(ctx, owner, *run, authorize)
	if err != nil {
		return false, err
	}
	return teamPatrolOrdinaryOpportunityTx(s.DB.WithContext(ctx), *run, candidates)
}
