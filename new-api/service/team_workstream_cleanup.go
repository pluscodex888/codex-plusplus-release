package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// applyTeamWorkstreamLifecycleTx is the single transactional stop boundary.
// A primary row is already locked before its direct children are locked in ID
// order. A child completion touches only its own row; it never takes a parent
// lock. The ordinary active primary fast path makes no additional DB query.
func applyTeamWorkstreamLifecycleTx(tx *gorm.DB, run *model.TeamRun, kind string) error {
	if run.ParentRunID != "" {
		if run.WorkstreamKind == "intake" && run.State == "needs_rebase" {
			_, err := reconcileStoppedTeamIntakeTx(tx, run)
			return err
		}
		return nil
	}
	switch run.State {
	case "planning", "running", "awaiting_client_commit", "awaiting_user":
		if kind != "coordinator.gaps" {
			return nil
		}
	}
	_, err := stopTeamDirectIntakesTx(tx, run)
	return err
}

// stopTeamDirectIntakesTx never rewrites a child's immutable input, source
// version or worker epoch. A late complete response remains attributable to
// the original assignment, but needs_rebase cannot authorize another send.
func stopTeamDirectIntakesTx(tx *gorm.DB, parent *model.TeamRun) (bool, error) {
	var children []model.TeamRun
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("parent_run_id = ? AND owner_key = ? AND workstream_kind = ? AND state NOT IN ?", parent.ID, parent.OwnerKey, "intake", []string{"completed", "canceled", "failed"}).Order("id").Find(&children).Error; err != nil {
		return false, err
	}
	pending := false
	for i := range children {
		child := &children[i]
		if child.State != "needs_rebase" && validateTeamWorkstreamSource(child, parent) == nil {
			continue
		}
		firstStop := child.State != "needs_rebase"
		if firstStop {
			child.State, child.NextAction = "needs_rebase", "reconcile_primary_run_control"
			child.UpdatedAt = time.Now().Unix()
			if err := tx.Save(child).Error; err != nil {
				return false, err
			}
		}
		if err := tx.Model(&model.TeamGrant{}).Where("run_id = ? AND state = ?", child.ID, "active").Update("state", "revoked").Error; err != nil {
			return false, err
		}
		unresolved, err := reconcileStoppedTeamIntakeTx(tx, child)
		if err != nil {
			return false, err
		}
		pending = pending || unresolved
		if firstStop {
			// Persist directly: propagation is deliberately not recursive.
			if err := persistTeamRunEventTx(tx, child, "workstream.source_stopped", map[string]any{"parent_run_id": parent.ID, "source_state": parent.State, "source_version": parent.Version, "source_worker_epoch": parent.WorkerEpoch, "state": child.State, "next_action": child.NextAction, "operations_unresolved": unresolved}); err != nil {
				return false, err
			}
		}
	}
	return pending, nil
}

// Only ledger reservations proved to have no external billing observer are
// released here. A planner reservation or claimed role relay may already be
// inside normal quota pre-consumption, even before its first upstream byte.
// Its original observer alone confirms settlement/refund. This is not a user
// quota refund and never calls the monetary billing APIs.
func reconcileStoppedTeamIntakeTx(tx *gorm.DB, run *model.TeamRun) (bool, error) {
	steps, pending, err := readTeamOperationQuiescenceTx(tx, run.ID)
	if err != nil {
		return false, err
	}
	released := int64(0)
	for _, step := range steps {
		if step.ReservedQuota < 0 || step.ReservedQuota > run.ReservedQuota-released {
			return false, teamProtocolError("team_accounting_conflict", 409, "workstream reservation requires reconciliation")
		}
		released += step.ReservedQuota
		if err := tx.Model(&model.TeamModelStep{}).Where("id = ? AND run_id = ? AND state = ?", step.ID, run.ID, step.State).Updates(map[string]any{"state": "canceled", "reserved_quota": 0, "updated_at": time.Now().Unix()}).Error; err != nil {
			return false, err
		}
	}
	next, nextCheck := "await_primary_rebase", int64(0)
	if run.NextAction == "assistant_reconcile_source_version" {
		next = run.NextAction
	}
	if pending {
		next, nextCheck = "reconcile_primary_run_control", time.Now().Unix()+30
	}
	// Completed task/report facts stay immutable. Unfinished tasks retain their
	// original identity and specification for late result verification.
	updates := map[string]any{"next_action": next, "waiting_reason": "primary_source_stopped", "next_check_at": nextCheck}
	if !pending {
		updates["state"] = "canceled"
	}
	if err := tx.Model(&model.TeamTask{}).Where("run_id = ? AND state NOT IN ?", run.ID, []string{"succeeded", "failed", "handed_off", "canceled"}).Updates(updates).Error; err != nil {
		return false, err
	}
	if !pending {
		if err := cancelTeamQuiescedDispatchesTx(tx, *run); err != nil {
			return false, err
		}
	}
	if released != 0 || run.NextAction != next || run.NextCheckAt == 0 && pending || run.NextCheckAt != 0 && !pending {
		run.ReservedQuota -= released
		run.NextAction, run.NextCheckAt, run.UpdatedAt = next, nextCheck, time.Now().Unix()
		if err := tx.Save(run).Error; err != nil {
			return false, err
		}
	}
	return pending, nil
}

// Both ordinary and child reconciliation classify operations identically.
// All reads are current reads: identity lookup may already have established a
// MySQL RR snapshot before this transaction waited for the run lock. Only the
// active ledger fields are read; request/response bodies and old claims are not.
func readTeamOperationQuiescenceTx(tx *gorm.DB, runID string) ([]model.TeamModelStep, bool, error) {
	return readTeamGrantOperationQuiescenceTx(tx, runID, "")
}

// An empty grant keeps the original whole-run classification. Partial visual
// withdrawal uses the identical financial rules, limited to one frozen grant.
func readTeamGrantOperationQuiescenceTx(tx *gorm.DB, runID, grantID string) ([]model.TeamModelStep, bool, error) {
	stepsQuery := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("run_id = ? AND state IN ?", runID, []string{"prepared", "reserved", "sent", "unknown"})
	if grantID != "" {
		stepsQuery = stepsQuery.Where("grant_id = ?", grantID)
	}
	var steps []model.TeamModelStep
	if err := stepsQuery.Select("id, grant_id, state, reserved_quota").Order("id").Find(&steps).Error; err != nil {
		return nil, false, err
	}
	claimIDs := make([]string, 0, len(steps))
	for _, step := range steps {
		if step.State == "reserved" && step.GrantID != "" {
			claimIDs = append(claimIDs, step.ID)
		}
	}
	var claims []model.TeamRoleRelayAttempt
	if len(claimIDs) != 0 {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("run_id = ? AND id IN ?", runID, claimIDs).Order("id").Find(&claims).Error; err != nil {
			return nil, false, err
		}
	}
	claimed := make(map[string]bool, len(claims))
	for _, claim := range claims {
		claimed[claim.ID] = true
	}
	pending := false
	releasable := make([]model.TeamModelStep, 0, len(steps))
	for _, step := range steps {
		if step.State == "sent" || step.State == "unknown" || step.State == "reserved" && (step.GrantID == "" || claimed[step.ID]) {
			pending = true
			continue
		}
		releasable = append(releasable, step)
	}
	var tools []model.TeamToolOperation
	toolsQuery := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("run_id = ? AND state IN ?", runID, []string{"admitted", "unknown"})
	if grantID != "" {
		toolsQuery = toolsQuery.Where("grant_id = ?", grantID)
	}
	if err := toolsQuery.Select("id").Order("id").Find(&tools).Error; err != nil {
		return nil, false, err
	}
	pending = pending || len(tools) != 0
	return releasable, pending, nil
}

// Cancellation of live network workers is only broadcast after a successful
// commit, from durable stopped state. An interrupted request cannot suppress
// this bounded cleanup. The DB fences remain authoritative across processes.
func notifyTeamStoppedWorkstreams(db *gorm.DB, runID string) {
	if runID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var run model.TeamRun
	if err := db.WithContext(ctx).Select("id, owner_key, parent_run_id, state").Where("id = ?", runID).First(&run).Error; err != nil {
		common.SysError("team workstream stop notification deferred run=" + runID + ": " + err.Error())
		return
	}
	switch run.State {
	case "planning", "running", "awaiting_client_commit", "awaiting_user":
	default:
		CancelTeamRoleRelayRequests(run.ID)
	}
	if run.ParentRunID != "" {
		return
	}
	teamRoleRelayRequests.Lock()
	activeIDs := make([]string, 0, len(teamRoleRelayRequests.active))
	for id := range teamRoleRelayRequests.active {
		if id != run.ID {
			activeIDs = append(activeIDs, id)
		}
	}
	teamRoleRelayRequests.Unlock()
	if len(activeIDs) == 0 {
		return
	}
	var children []model.TeamRun
	if err := db.WithContext(ctx).Select("id").Where("parent_run_id = ? AND owner_key = ? AND workstream_kind = ? AND state = ? AND id IN ?", run.ID, run.OwnerKey, "intake", "needs_rebase", activeIDs).Find(&children).Error; err != nil {
		common.SysError("team child stop notification deferred run=" + runID + ": " + err.Error())
		return
	}
	for _, child := range children {
		CancelTeamRoleRelayRequests(child.ID)
	}
}

func teamLifecycleTransaction(ctx context.Context, db *gorm.DB, runID string, action func(*gorm.DB) error) error {
	err := db.WithContext(ctx).Transaction(action)
	if err == nil {
		notifyTeamStoppedWorkstreams(db, runID)
	}
	return err
}
