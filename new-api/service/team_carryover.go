package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// teamCarryoverAdmission is derived from a source project owned by the same
// authenticated user. It is never populated from a client supplied budget.
type teamCarryoverAdmission struct {
	SourceProjectID       string
	SourceRunID           string
	OriginalMaxRequests   int
	OriginalConsumed      int
	MaxAdditionalRequests int
}

func (s TeamContextService) resolveCarryoverSource(ctx context.Context, ownerKey string, teamID int64, sourceRef string) (*teamCarryoverAdmission, error) {
	if sourceRef == "" {
		return nil, nil
	}
	if !validTeamIdentifier(sourceRef) {
		return nil, teamProtocolError("team_carryover_invalid", 400, "source project reference is invalid")
	}
	var source model.TeamProject
	if err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND team_id = ?", sourceRef, ownerKey, teamID).First(&source).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_carryover_source_not_found", 404, "source project is not available to this owner")
		}
		return nil, err
	}
	if source.ActiveRunID != "" {
		return nil, teamProtocolError("team_carryover_source_busy", 409, "source project still has an active run")
	}
	var previous model.TeamRun
	// Intake branches share the project but are not the source project's
	// committed primary run. Only a root run may establish the carryover
	// baseline; the active-run check above rejects an in-flight root.
	query := s.DB.WithContext(ctx).Where("project_id = ? AND owner_key = ? AND parent_run_id = ?", source.ID, ownerKey, "").Order("created_at DESC, id DESC").First(&previous)
	if errors.Is(query.Error, gorm.ErrRecordNotFound) {
		return nil, teamProtocolError("team_carryover_source_unavailable", 409, "source project has no committed run to continue")
	}
	if query.Error != nil {
		return nil, query.Error
	}
	admission := &teamCarryoverAdmission{SourceProjectID: source.ID, SourceRunID: previous.ID}
	if source.CarryoverSourceProjectID != "" {
		admission.OriginalMaxRequests = source.CarryoverOriginalMaxRequests
		admission.OriginalConsumed = source.CarryoverOriginalConsumed + source.CarryoverConsumedRequests
		admission.MaxAdditionalRequests = source.CarryoverMaxAdditionalRequests - source.CarryoverConsumedRequests
	} else {
		admission.OriginalMaxRequests = previous.MaxModelSteps
		admission.OriginalConsumed = previous.StartedModelSteps
		admission.MaxAdditionalRequests = previous.MaxModelSteps - previous.StartedModelSteps
	}
	if admission.OriginalMaxRequests < 1 || admission.OriginalConsumed < 0 || admission.OriginalConsumed > admission.OriginalMaxRequests || admission.MaxAdditionalRequests < 1 || admission.MaxAdditionalRequests > 100 {
		return nil, teamProtocolError("team_carryover_source_exhausted", 409, "source project has no remaining continuation budget")
	}
	return admission, nil
}

func carryoverDTO(a *teamCarryoverAdmission) *dto.TeamContextCarryover {
	if a == nil {
		return nil
	}
	return &dto.TeamContextCarryover{SchemaVersion: 1, SourceRunID: a.SourceRunID, OriginalConsumedRequests: a.OriginalConsumed, MaxAdditionalRequests: a.MaxAdditionalRequests}
}

func carryoverMatchesProject(e dto.TeamContextEnvelope, project model.TeamProject) bool {
	if project.CarryoverSourceProjectID == "" {
		return e.SourceProjectRef == "" && e.Carryover == nil
	}
	return e.SourceProjectRef == project.CarryoverSourceProjectID && e.Carryover != nil && e.Carryover.SchemaVersion == 1 && e.Carryover.SourceRunID == project.CarryoverSourceRunID && e.Carryover.OriginalConsumedRequests == project.CarryoverOriginalConsumed && e.Carryover.MaxAdditionalRequests == project.CarryoverMaxAdditionalRequests
}

func carryoverRunFields(project model.TeamProject) (sourceRef string, originalConsumed, maxAdditional int) {
	if project.CarryoverSourceProjectID == "" {
		return "", 0, 0
	}
	return project.CarryoverSourceProjectID, project.CarryoverOriginalConsumed, project.CarryoverMaxAdditionalRequests - project.CarryoverConsumedRequests
}

// claimTeamCarryoverSourceTx serializes continuation chains at their source.
// Without this source-level claim, two separately adopted destinations could
// each observe the same remaining budget and spend it independently.
func claimTeamCarryoverSourceTx(tx *gorm.DB, project model.TeamProject) error {
	if project.CarryoverSourceProjectID == "" {
		return nil
	}
	var source model.TeamProject
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND team_id = ?", project.CarryoverSourceProjectID, project.OwnerKey, project.TeamID).First(&source).Error; err != nil {
		return teamProtocolError("team_carryover_source_not_found", 404, "source project is not available to this owner")
	}
	if source.ActiveRunID != "" {
		return teamProtocolError("team_carryover_source_busy", 409, "source project still has an active run")
	}
	if source.CarryoverContinuationProjectID != "" && source.CarryoverContinuationProjectID != project.ID {
		return teamProtocolError("team_carryover_source_claimed", 409, "source project already has a continuation chain")
	}
	if source.CarryoverContinuationProjectID == "" {
		source.CarryoverContinuationProjectID = project.ID
		source.Version++
		if err := tx.Save(&source).Error; err != nil {
			return err
		}
	}
	return nil
}

// settleTeamProjectCarryoverTx records requests already spent by this new run
// before the project pointer is released. It is idempotent across recovery.
func settleTeamProjectCarryoverTx(tx *gorm.DB, run *model.TeamRun) error {
	if run == nil || run.SourceProjectRef == "" {
		return nil
	}
	// The caller may hold a stale terminal snapshot (for example, a recovery
	// callback racing the original completion). Re-read the run under the same
	// transaction before charging the project; the persisted settled bit, not
	// the caller's copy, is the idempotency fence.
	var persisted model.TeamRun
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", run.ID, run.OwnerKey).First(&persisted).Error; err != nil {
		return err
	}
	if persisted.SourceProjectRef == "" || persisted.CarryoverSettled {
		return nil
	}
	if persisted.StartedModelSteps < 0 || persisted.StartedModelSteps > persisted.MaxAdditionalRequests {
		return teamProtocolError("team_carryover_accounting_conflict", 409, "continuation request ledger is inconsistent")
	}
	var project model.TeamProject
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", persisted.ProjectID, persisted.OwnerKey).First(&project).Error; err != nil {
		return err
	}
	if project.CarryoverSourceProjectID != persisted.SourceProjectRef || project.CarryoverSourceRunID == "" {
		return teamProtocolError("team_carryover_accounting_conflict", 409, "continuation source changed")
	}
	if project.CarryoverConsumedRequests+persisted.StartedModelSteps > project.CarryoverMaxAdditionalRequests {
		return teamProtocolError("team_carryover_source_exhausted", 409, "continuation request budget is exhausted")
	}
	project.CarryoverConsumedRequests += persisted.StartedModelSteps
	project.Version++
	if err := tx.Save(&project).Error; err != nil {
		return err
	}
	persisted.CarryoverSettled = true
	if err := tx.Save(&persisted).Error; err != nil {
		return err
	}
	run.CarryoverSettled = true
	return nil
}
