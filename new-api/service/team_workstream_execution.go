package service

import (
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// lockTeamExecutionRun is the shared admission lock for grants, new model
// sends and tool operations. New execution acquires parent before intake;
// observers of already executed effects must not call this admission gate.
func lockTeamExecutionRun(tx *gorm.DB, ownerKey, runID string) (*model.TeamRun, error) {
	run, parent, err := lockTeamWorkstreamRunScope(tx, ownerKey, runID)
	if err != nil {
		return nil, err
	}
	if err := validateTeamWorkstreamSource(run, parent); err != nil {
		return nil, err
	}
	return run, nil
}

// lockTeamReportedRun collects already executed facts under the same parent
// then child locks, without converting a primary stop/amendment into lost
// evidence. sourceAllowed only describes the parent source fence: callers
// must still validate the child assignment, authentic result and own state.
// A false result must never authorize another grant, send or publication.
func lockTeamReportedRun(tx *gorm.DB, ownerKey, runID string) (run *model.TeamRun, sourceAllowed bool, err error) {
	run, parent, err := lockTeamWorkstreamRunScope(tx, ownerKey, runID)
	if err != nil {
		return nil, false, err
	}
	if run.WorkstreamKind == "intake" && run.State == "needs_rebase" {
		return run, false, nil
	}
	return run, validateTeamWorkstreamSource(run, parent) == nil, nil
}

// Parent/source identity is server-created and immutable. Scope validation
// applies equally to execution and result reporting, even after cancellation.
func lockTeamWorkstreamRunScope(tx *gorm.DB, ownerKey, runID string) (*model.TeamRun, *model.TeamRun, error) {
	var identity model.TeamRun
	if err := tx.Select("id, parent_run_id, workstream_kind").Where("id = ? AND owner_key = ?", runID, ownerKey).First(&identity).Error; err != nil {
		return nil, nil, err
	}
	var parent model.TeamRun
	if identity.ParentRunID != "" {
		if identity.WorkstreamKind != "intake" {
			return nil, nil, teamProtocolError("team_workstream_scope_mismatch", 409, "execution workstream scope is invalid")
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", identity.ParentRunID, ownerKey).First(&parent).Error; err != nil {
			return nil, nil, err
		}
	}
	var run model.TeamRun
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", runID, ownerKey).First(&run).Error; err != nil {
		return nil, nil, err
	}
	if run.ParentRunID != identity.ParentRunID || run.WorkstreamKind != identity.WorkstreamKind {
		return nil, nil, teamProtocolError("team_run_conflict", 409, "execution workstream identity changed")
	}
	if run.ParentRunID == "" {
		if run.WorkstreamKind == "intake" {
			return nil, nil, teamProtocolError("team_workstream_scope_mismatch", 409, "intake execution requires a primary run")
		}
		return &run, nil, nil
	}
	if parent.ParentRunID != "" || parent.WorkstreamKind == "intake" || run.SourceRunID != parent.ID || run.UserID != parent.UserID || run.AnswerUserID != parent.AnswerUserID || run.TeamID != parent.TeamID || run.ProjectID != parent.ProjectID || run.SessionID != parent.SessionID || run.ClientInstanceID != parent.ClientInstanceID || run.WorkspaceID != parent.WorkspaceID || run.WorkspaceEpoch != parent.WorkspaceEpoch || run.BindingID == parent.BindingID {
		return nil, nil, teamProtocolError("team_workstream_scope_mismatch", 409, "intake source scope changed")
	}
	return &run, &parent, nil
}

func validateTeamWorkstreamSource(run, parent *model.TeamRun) error {
	if parent == nil {
		return nil
	}
	switch parent.State {
	case "planning", "running", "awaiting_client_commit", "awaiting_user":
	default:
		return teamProtocolError("team_run_stopping", 409, "primary run does not authorize new workstream execution")
	}
	// A normal primary-role handoff advances InputSnapshotID. It does not
	// invalidate an independently frozen side task; scope/control changes do.
	if parent.Version != run.SourceRunVersion || parent.WorkerEpoch != run.SourceWorkerEpoch || parent.GoalAnchorDigest != run.SourceGoalAnchor {
		return teamProtocolError("team_intent_stale", 409, "primary run scope changed before workstream execution")
	}
	return nil
}
