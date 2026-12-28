package service

import (
	"errors"
	"math"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type teamWorkstreamBudgetUsage struct {
	StartedModelSteps int
	SettledQuota      int64
	ReservedQuota     int64
}

// validateTeamWorkstreamBudget authorizes one additional model step and its
// reservation. The caller must already hold the root run's UPDATE lock; an
// intake caller locks root before intake. Every reservation in the family must
// use that lock, including ordinary root model steps and the root planner.
//
// Counters remain on the run that incurred them. Completed, canceled, paused
// and unresolved intakes all contribute: a lifecycle transition is not a refund.
// Settlement may reduce a reservation, but it never creates a new budget.
func validateTeamWorkstreamBudget(tx *gorm.DB, run model.TeamRun, nextQuota int64) error {
	conflict := func() error {
		return teamProtocolError("team_accounting_conflict", 409, "workstream budget requires authoritative reconciliation")
	}
	exhausted := func() error {
		return teamProtocolError("team_budget_exhausted", 409, "shared team execution budget is exhausted")
	}
	if tx == nil || run.ID == "" || run.OwnerKey == "" || nextQuota < 0 {
		return conflict()
	}
	if run.MaxModelSteps < 0 || run.MaxCostQuota < 0 || run.StartedModelSteps < 0 {
		return conflict()
	}
	ownCost, ok := addTeamWorkstreamQuota(run.SettledQuota, run.ReservedQuota)
	if !ok {
		return conflict()
	}
	if run.StartedModelSteps >= run.MaxModelSteps || ownCost > run.MaxCostQuota || nextQuota > run.MaxCostQuota-ownCost {
		return exhausted()
	}

	root := run
	if run.ParentRunID != "" {
		if run.WorkstreamKind != "intake" || run.SourceRunID != run.ParentRunID {
			return conflict()
		}
		root = model.TeamRun{}
		err := tx.Model(&model.TeamRun{}).Clauses(clause.Locking{Strength: "UPDATE"}).Select("id, owner_key, user_id, answer_user_id, team_id, project_id, session_id, client_instance_id, workspace_id, workspace_epoch, parent_run_id, workstream_kind, max_model_steps, max_cost_quota, started_model_steps, settled_quota, reserved_quota").Where("id = ? AND owner_key = ?", run.ParentRunID, run.OwnerKey).First(&root).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return conflict()
		}
		if err != nil {
			return err
		}
		if root.ParentRunID != "" || root.WorkstreamKind == "intake" || root.UserID != run.UserID || root.AnswerUserID != run.AnswerUserID || root.TeamID != run.TeamID || root.ProjectID != run.ProjectID || root.SessionID != run.SessionID || root.ClientInstanceID != run.ClientInstanceID || root.WorkspaceID != run.WorkspaceID || root.WorkspaceEpoch != run.WorkspaceEpoch {
			return conflict()
		}
	} else if run.WorkstreamKind == "intake" {
		return conflict()
	}
	if root.MaxModelSteps < 0 || root.MaxCostQuota < 0 || root.StartedModelSteps < 0 {
		return conflict()
	}
	cost, ok := addTeamWorkstreamQuota(root.SettledQuota, root.ReservedQuota)
	if !ok {
		return conflict()
	}
	steps := int64(root.StartedModelSteps)
	if steps >= int64(root.MaxModelSteps) || cost > root.MaxCostQuota || nextQuota > root.MaxCostQuota-cost {
		return exhausted()
	}

	// The parent_run_id index confines this read to one direct workstream
	// family. Only three counters are streamed, never history, task data or
	// JSON. Excluding zero-use rows avoids transferring idle intake submissions.
	// Go checked arithmetic avoids engine-specific SUM overflow behavior.
	// Locking reads also avoid a stale MySQL REPEATABLE READ snapshot created
	// before this transaction waited for the root lock.
	rows, err := tx.Model(&model.TeamRun{}).Clauses(clause.Locking{Strength: "UPDATE"}).Select("started_model_steps, settled_quota, reserved_quota").Where("parent_run_id = ? AND owner_key = ? AND workstream_kind = ?", root.ID, root.OwnerKey, "intake").Where("started_model_steps <> 0 OR settled_quota <> 0 OR reserved_quota <> 0").Order("id").Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var usage teamWorkstreamBudgetUsage
		if err := rows.Scan(&usage.StartedModelSteps, &usage.SettledQuota, &usage.ReservedQuota); err != nil {
			return err
		}
		if usage.StartedModelSteps < 0 || int64(usage.StartedModelSteps) > math.MaxInt64-steps {
			return conflict()
		}
		childCost, ok := addTeamWorkstreamQuota(usage.SettledQuota, usage.ReservedQuota)
		if !ok {
			return conflict()
		}
		cost, ok = addTeamWorkstreamQuota(cost, childCost)
		if !ok {
			return conflict()
		}
		steps += int64(usage.StartedModelSteps)
		if steps >= int64(root.MaxModelSteps) || cost > root.MaxCostQuota || nextQuota > root.MaxCostQuota-cost {
			return exhausted()
		}
	}
	return rows.Err()
}

func addTeamWorkstreamQuota(left, right int64) (int64, bool) {
	if left < 0 || right < 0 || right > math.MaxInt64-left {
		return 0, false
	}
	return left + right, true
}
