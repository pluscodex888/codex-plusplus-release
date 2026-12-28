package service

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// An immutable decision which withdraws or replaces an approval is the durable
// notice. Keep the original error/wire identity for existing consumers; a later
// approval must never revive an old grant.
var errTeamVisualGrantRevoked = errors.New("team_visual_grant_revoked")

func teamVisualDecisionInvalidates(record model.TeamVisualDecisionRecord, binding model.TeamVisualGrantBinding) bool {
	if record.ScopeID != binding.ScopeID || record.Version <= binding.DecisionVersion {
		return false
	}
	if record.Decision != "approve" && record.Decision != "reject" && (record.Decision != "revoke" || record.TargetDecisionID != binding.DecisionID) {
		return false
	}
	var states []string
	if common.Unmarshal([]byte(record.StateIDsJSON), &states) != nil {
		return false
	}
	if _, valid := teamVisualDesignIDs(states, 32); !valid {
		return false
	}
	return teamStringContains(states, binding.StateID)
}

func teamVisualGrantRevocation(tx *gorm.DB, run model.TeamRun, grantID string, current bool) (string, error) {
	var bindings []model.TeamVisualGrantBinding
	if err := tx.Where("grant_id = ? AND run_id = ?", grantID, run.ID).Order("scope_id,state_id").Limit(33).Find(&bindings).Error; err != nil {
		return "", err
	}
	if len(bindings) == 0 {
		return "", nil
	}
	if len(bindings) > 32 {
		return "", teamVisualProtectionInvalid()
	}
	var grant model.TeamGrant
	grantQuery := tx.Select("id, visual_revoke_decision_id").Where("id = ? AND run_id = ?", grantID, run.ID)
	if current {
		grantQuery = grantQuery.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := grantQuery.First(&grant).Error; err != nil {
		return "", err
	}
	// A current transaction already owns the run lock. Scope locks follow it
	// in the same order as authorization; revoke itself never locks a run.
	if current {
		previous := ""
		for _, b := range bindings {
			if b.ScopeID == previous {
				continue
			}
			var scope model.TeamVisualDecisionScope
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND project_id = ?", b.ScopeID, run.OwnerKey, run.ProjectID).First(&scope).Error; err != nil {
				return "", err
			}
			previous = b.ScopeID
		}
	}
	// Once reconciliation has recorded its cause, subsequent decisions on any
	// other state cannot change recovery facts already persisted by clients.
	if grant.VisualRevokeDecisionID != "" {
		var record model.TeamVisualDecisionRecord
		if err := tx.Where("id = ? AND owner_key = ? AND project_id = ?", grant.VisualRevokeDecisionID, run.OwnerKey, run.ProjectID).First(&record).Error; err != nil {
			return "", err
		}
		for _, binding := range bindings {
			if teamVisualDecisionInvalidates(record, binding) {
				return record.ID, nil
			}
		}
		return "", teamVisualProtectionInvalid()
	}
	byDecision := map[string][]model.TeamVisualGrantBinding{}
	for _, b := range bindings {
		byDecision[b.DecisionID] = append(byDecision[b.DecisionID], b)
	}
	ids := make([]string, 0, len(byDecision))
	for id := range byDecision {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		var records []model.TeamVisualDecisionRecord
		bound := byDecision[id]
		query := tx.Where("owner_key = ? AND project_id = ? AND scope_id = ? AND version > ?", run.OwnerKey, run.ProjectID, bound[0].ScopeID, bound[0].DecisionVersion).
			Where("decision IN ? OR (decision = ? AND target_decision_id = ?)", []string{"approve", "reject"}, "revoke", id)
		// Match JSON array elements exactly, including case and underscores.
		// LIMIT applies after state selection: unrelated decision history must
		// neither starve this grant nor require unbounded application-side scans.
		var membership *gorm.DB
		for _, binding := range bound {
			if binding.ScopeID != bound[0].ScopeID || binding.DecisionVersion != bound[0].DecisionVersion || !validTeamIdentifier(binding.StateID) {
				return "", teamVisualProtectionInvalid()
			}
			value, err := common.Marshal([]string{binding.StateID})
			if err != nil {
				return "", err
			}
			var condition string
			var argument any = string(value)
			switch tx.Dialector.Name() {
			case "sqlite":
				condition, argument = "EXISTS (SELECT 1 FROM json_each(state_ids_json) WHERE json_each.value = ?)", binding.StateID
			case "mysql":
				condition = "JSON_CONTAINS(state_ids_json, ?)"
			case "postgres":
				condition = "CAST(state_ids_json AS jsonb) @> CAST(? AS jsonb)"
			default:
				return "", teamVisualProtectionInvalid()
			}
			if membership == nil {
				membership = tx.Session(&gorm.Session{NewDB: true}).Where(condition, argument)
			} else {
				membership = membership.Or(condition, argument)
			}
		}
		query = query.Where(membership)
		if current {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		// The first affecting decision remains the cause after later approvals,
		// even before maintenance has persisted the grant's cause marker.
		if err := query.Order("version").Limit(1).Find(&records).Error; err != nil {
			return "", err
		}
		for _, record := range records {
			for _, binding := range bound {
				if teamVisualDecisionInvalidates(record, binding) {
					return record.ID, nil
				}
			}
			return "", teamVisualProtectionInvalid()
		}
	}
	return "", nil
}

// Reconcile only this grant. It is safe after restart or a lost notification;
// the immutable record remains queryable and the marker CAS emits one event.
func reconcileTeamVisualGrant(ctx context.Context, db *gorm.DB, grantID string) (bool, error) {
	var identity model.TeamGrant
	if err := db.WithContext(ctx).Select("id,run_id,task_id,visual_binding_digest").Where("id = ?", grantID).First(&identity).Error; err != nil {
		return false, err
	}
	if identity.VisualBindingDigest == "" {
		return false, nil
	}
	var runIdentity model.TeamRun
	if err := db.WithContext(ctx).Select("id,owner_key").Where("id = ?", identity.RunID).First(&runIdentity).Error; err != nil {
		return false, err
	}
	withdrawn := false
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		run, _, err := lockTeamWorkstreamRunScope(tx, runIdentity.OwnerKey, runIdentity.ID)
		if err != nil {
			return err
		}
		var task model.TeamTask
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", identity.TaskID, run.ID).First(&task).Error; err != nil {
			return err
		}
		var grant model.TeamGrant
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", grantID, run.ID).First(&grant).Error; err != nil {
			return err
		}
		decision, err := teamVisualGrantRevocation(tx, *run, grant.ID, true)
		if err != nil {
			return err
		}
		if decision == "" {
			return nil
		}
		withdrawn = true
		if grant.VisualRevokeClosedAt != 0 {
			return nil
		}
		steps, pending, err := readTeamGrantOperationQuiescenceTx(tx, run.ID, grant.ID)
		if err != nil {
			return err
		}
		released := int64(0)
		for _, step := range steps {
			if step.ReservedQuota < 0 || step.ReservedQuota > run.ReservedQuota-released {
				return teamProtocolError("team_accounting_conflict", 409, "visual withdrawal budget requires reconciliation")
			}
			released += step.ReservedQuota
			if err = tx.Model(&model.TeamModelStep{}).Where("id = ?", step.ID).Updates(map[string]any{"state": "canceled", "reserved_quota": 0, "updated_at": time.Now().Unix()}).Error; err != nil {
				return err
			}
		}
		var other []model.TeamGrant
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("task_id = ? AND id <> ? AND state = ?", task.ID, grant.ID, "active").Limit(1).Find(&other).Error; err != nil {
			return err
		}
		pending = pending || len(other) > 0
		// A proposed local handoff has its own delivery/ACK outcome. Do not
		// silently discard it or claim that its assignment is quiescent.
		var handoffs []model.TeamHandoffCandidate
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("run_id = ? AND task_id = ? AND state = ?", run.ID, task.ID, "proposed").Limit(1).Find(&handoffs).Error; err != nil {
			return err
		}
		pending = pending || len(handoffs) > 0
		updates := map[string]any{"state": "revoked", "visual_revoke_decision_id": decision}
		if !pending {
			updates["visual_revoke_closed_at"] = time.Now().Unix()
		}
		if err = tx.Model(&model.TeamGrant{}).Where("id = ?", grant.ID).Updates(updates).Error; err != nil {
			return err
		}
		if released != 0 {
			run.ReservedQuota -= released
			if err = tx.Save(run).Error; err != nil {
				return err
			}
		}
		if !pending && task.WorkerEpoch == grant.WorkerEpoch && task.PlanVersion == grant.RunVersion && (task.State == "running" || task.State == "waiting_tool" || task.State == "awaiting_client_commit") {
			if err = tx.Model(&model.TeamTask{}).Where("id = ?", task.ID).Updates(map[string]any{"state": "canceled", "next_action": "assistant_reconcile_visual_design", "waiting_reason": "visual_approval_revoked", "next_check_at": 0, "updated_at": time.Now().Unix()}).Error; err != nil {
				return err
			}
			if err = advanceTeamDispatchTx(tx, *run, task, grant, TeamDispatchCanceled, "", map[string]any{"task_id": task.ID, "visual_revoke_decision_id": decision, "operation_quiescence_confirmed": true}); err != nil {
				return err
			}
			if err = registerTeamGap(tx, *run, task, TeamRegisteredGap{GapKey: "visual-revoke:" + decision, Kind: "visual_approval_revoked", MissingItem: "current user approval for withdrawn visual states", Impact: "only the revoked visual assignment is canceled; original results and fees remain", ResolutionOwner: model.TeamRoleAssistant, NextAction: "reconcile the user's withdrawal and propose a scoped follow-up plan", ResumeCondition: "new user-approved state binding or explicitly unrelated work with independent acceptance"}, time.Now().Unix()); err != nil {
				return err
			}
		}
		if grant.VisualRevokeDecisionID == "" {
			if err = persistTeamRunEventTx(tx, run, "visual.grant_revoked", map[string]any{"grant_id": grant.ID, "decision_id": decision, "task_id": grant.TaskID, "released_unclaimed_quota": released}); err != nil {
				return err
			}
		}
		if !pending {
			return persistTeamRunEventTx(tx, run, "visual.grant_quiescent", map[string]any{"grant_id": grant.ID, "decision_id": decision, "task_id": grant.TaskID})
		}
		return nil
	})
	if err == nil && withdrawn {
		cancelTeamVisualGrantRequests(grantID)
	}
	return withdrawn, err
}

// Called only after the decision transaction committed. Bounded local work is
// a latency optimization; other nodes and restart recovery read the same fact.
func notifyTeamVisualRevocation() { wakeTeamVisualRequestMonitor(); notifySystemTaskRunner() }
