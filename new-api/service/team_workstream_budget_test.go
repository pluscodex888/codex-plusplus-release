package service

import (
	"context"
	"math"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func teamWorkstreamBudgetFixture(t *testing.T) (*gorm.DB, model.TeamRun) {
	t.Helper()
	contexts, owner, _ := teamContextFixture(t)
	require.NoError(t, contexts.DB.AutoMigrate(&model.TeamRun{}))
	root := model.TeamRun{ID: "budget-root", OwnerKey: teamScopeKey(owner.UserID, owner.AnswerUserID), UserID: owner.UserID,
		AnswerUserID: owner.AnswerUserID, TeamID: 11, ProjectID: "project1", SessionID: "session1", ClientInstanceID: "client1", WorkspaceID: "workspace1", WorkspaceEpoch: "epoch1",
		State: "running", MaxModelSteps: 8, MaxCostQuota: 1000, StartedModelSteps: 2, SettledQuota: 100, ReservedQuota: 100}
	require.NoError(t, contexts.DB.Create(&root).Error)
	return contexts.DB, root
}

func teamBudgetIntake(t *testing.T, db *gorm.DB, root model.TeamRun, id, state string, steps int, settled, reserved int64) model.TeamRun {
	t.Helper()
	child := root
	child.ID, child.ParentRunID, child.SourceRunID, child.WorkstreamKind = id, root.ID, root.ID, "intake"
	child.State, child.MaxModelSteps, child.MaxCostQuota = state, 100, 10000
	child.StartedModelSteps, child.SettledQuota, child.ReservedQuota = steps, settled, reserved
	require.NoError(t, db.Create(&child).Error)
	return child
}

// Match the production contract: every root/child reservation serializes on
// the same root lock, while usage remains stored on the originating run.
func checkTeamBudgetLocked(db *gorm.DB, rootID, runID string, quota int64) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var root, run model.TeamRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", rootID).First(&root).Error; err != nil {
			return err
		}
		run = root
		if runID != rootID {
			run = model.TeamRun{}
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", runID).First(&run).Error; err != nil {
				return err
			}
		}
		return validateTeamWorkstreamBudget(tx, run, quota)
	})
}

func TestTeamWorkstreamBudgetSharesParentAndSiblingUsageWithoutMutation(t *testing.T) {
	db, root := teamWorkstreamBudgetFixture(t)
	one := teamBudgetIntake(t, db, root, "one", "completed", 1, 200, 0)
	two := teamBudgetIntake(t, db, root, "two", "planning", 1, 50, 100)
	// Total is four started steps and 550 quota, leaving 450 for either caller.
	for _, id := range []string{root.ID, one.ID, two.ID} {
		require.NoError(t, checkTeamBudgetLocked(db, root.ID, id, 450))
		requireTeamContextError(t, checkTeamBudgetLocked(db, root.ID, id, 451), "team_budget_exhausted")
	}
	var afterRoot, afterOne, afterTwo model.TeamRun
	require.NoError(t, db.Where("id = ?", root.ID).First(&afterRoot).Error)
	require.NoError(t, db.Where("id = ?", one.ID).First(&afterOne).Error)
	require.NoError(t, db.Where("id = ?", two.ID).First(&afterTwo).Error)
	assert.Equal(t, root, afterRoot)
	assert.Equal(t, one, afterOne)
	assert.Equal(t, two, afterTwo)
}

func TestTeamWorkstreamBudgetCountsTerminalAndUnknownReservations(t *testing.T) {
	for _, state := range []string{"completed", "canceled", "failed", "paused", "needs_rebase", "planning"} {
		t.Run(state, func(t *testing.T) {
			db, root := teamWorkstreamBudgetFixture(t)
			child := teamBudgetIntake(t, db, root, "retained-cost", state, 1, 300, 500)
			require.NoError(t, checkTeamBudgetLocked(db, root.ID, root.ID, 0))
			requireTeamContextError(t, checkTeamBudgetLocked(db, root.ID, root.ID, 1), "team_budget_exhausted")
			// A known settlement releases only the refunded reservation amount.
			require.NoError(t, db.Model(&model.TeamRun{}).Where("id = ?", child.ID).Updates(map[string]any{"settled_quota": 400, "reserved_quota": 0}).Error)
			require.NoError(t, checkTeamBudgetLocked(db, root.ID, root.ID, 400))
			requireTeamContextError(t, checkTeamBudgetLocked(db, root.ID, root.ID, 401), "team_budget_exhausted")
		})
	}
}

func TestTeamWorkstreamBudgetZeroPriceStillConsumesSharedSteps(t *testing.T) {
	db, root := teamWorkstreamBudgetFixture(t)
	child := teamBudgetIntake(t, db, root, "zero-price", "completed", 6, 0, 0)
	for _, id := range []string{root.ID, child.ID} {
		requireTeamContextError(t, checkTeamBudgetLocked(db, root.ID, id, 0), "team_budget_exhausted")
	}
}

func TestTeamWorkstreamBudgetKeepsIntakeOwnCaps(t *testing.T) {
	for _, limited := range []string{"steps", "cost"} {
		t.Run(limited, func(t *testing.T) {
			db, root := teamWorkstreamBudgetFixture(t)
			child := teamBudgetIntake(t, db, root, "limited-child", "planning", 1, 20, 0)
			if limited == "steps" {
				require.NoError(t, db.Model(&model.TeamRun{}).Where("id = ?", child.ID).Update("max_model_steps", 1).Error)
			} else {
				require.NoError(t, db.Model(&model.TeamRun{}).Where("id = ?", child.ID).Update("max_cost_quota", 20).Error)
			}
			requireTeamContextError(t, checkTeamBudgetLocked(db, root.ID, child.ID, 1), "team_budget_exhausted")
			require.NoError(t, checkTeamBudgetLocked(db, root.ID, root.ID, 1))
		})
	}
}

func TestTeamWorkstreamBudgetUnrelatedRootsAndOwnersCannotShareUsage(t *testing.T) {
	db, root := teamWorkstreamBudgetFixture(t)
	other := root
	other.ID, other.OwnerKey, other.AnswerUserID, other.UserID = "other-root", "other-owner", "other-answer", 2
	require.NoError(t, db.Create(&other).Error)
	teamBudgetIntake(t, db, other, "other-child", "completed", 100, 9000, 0)
	foreign := teamBudgetIntake(t, db, other, "foreign-parent-reference", "completed", 1, 9000, 0)
	require.NoError(t, db.Model(&model.TeamRun{}).Where("id = ?", foreign.ID).Update("parent_run_id", root.ID).Error)
	require.NoError(t, checkTeamBudgetLocked(db, root.ID, root.ID, 800))
	requireTeamContextError(t, checkTeamBudgetLocked(db, root.ID, foreign.ID, 0), "team_accounting_conflict")
}

func TestTeamWorkstreamBudgetFailsClosedOnInvalidLedger(t *testing.T) {
	for _, field := range []string{"started_model_steps", "settled_quota", "reserved_quota"} {
		t.Run(field, func(t *testing.T) {
			db, root := teamWorkstreamBudgetFixture(t)
			child := teamBudgetIntake(t, db, root, "invalid-child", "completed", 0, 0, 0)
			require.NoError(t, db.Model(&model.TeamRun{}).Where("id = ?", child.ID).Update(field, -1).Error)
			requireTeamContextError(t, checkTeamBudgetLocked(db, root.ID, root.ID, 0), "team_accounting_conflict")
		})
	}
	db, root := teamWorkstreamBudgetFixture(t)
	requireTeamContextError(t, checkTeamBudgetLocked(db, root.ID, root.ID, -1), "team_accounting_conflict")
}

func TestTeamWorkstreamBudgetQuotaArithmeticDoesNotWrap(t *testing.T) {
	_, ok := addTeamWorkstreamQuota(math.MaxInt64, 1)
	assert.False(t, ok)
	_, ok = addTeamWorkstreamQuota(-1, 1)
	assert.False(t, ok)
	sum, ok := addTeamWorkstreamQuota(math.MaxInt64-1, 1)
	require.True(t, ok)
	assert.EqualValues(t, math.MaxInt64, sum)
	db, root := teamWorkstreamBudgetFixture(t)
	require.NoError(t, db.Model(&model.TeamRun{}).Where("id = ?", root.ID).Updates(map[string]any{"max_cost_quota": int64(math.MaxInt64), "settled_quota": int64(math.MaxInt64 - 2), "reserved_quota": 0}).Error)
	teamBudgetIntake(t, db, root, "overflow-cost", "completed", 1, 3, 0)
	requireTeamContextError(t, checkTeamBudgetLocked(db, root.ID, root.ID, 0), "team_accounting_conflict")
}

func TestTeamWorkstreamBudgetSuccessfulReservationConsumesFamilyRoom(t *testing.T) {
	db, root := teamWorkstreamBudgetFixture(t)
	child := teamBudgetIntake(t, db, root, "reserving-child", "planning", 0, 0, 0)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var lockedRoot, lockedChild model.TeamRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", root.ID).First(&lockedRoot).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", child.ID).First(&lockedChild).Error; err != nil {
			return err
		}
		if err := validateTeamWorkstreamBudget(tx, lockedChild, 800); err != nil {
			return err
		}
		return tx.Model(&model.TeamRun{}).Where("id = ?", child.ID).Updates(map[string]any{"started_model_steps": 1, "reserved_quota": 800}).Error
	}))
	requireTeamContextError(t, checkTeamBudgetLocked(db, root.ID, root.ID, 1), "team_budget_exhausted")
	sibling := teamBudgetIntake(t, db, root, "later-sibling", "planning", 0, 0, 0)
	requireTeamContextError(t, checkTeamBudgetLocked(db, root.ID, sibling.ID, 1), "team_budget_exhausted")
}

func TestTeamWorkstreamBudgetRealPlannerUsageRestrictsPrimaryModelStep(t *testing.T) {
	for _, settled := range []bool{false, true} {
		name := "reserved_intake"
		if settled {
			name = "settled_intake"
		}
		t.Run(name, func(t *testing.T) {
			f := newTeamWorkstreamFixture(t)
			ctx := context.Background()
			require.NoError(t, f.runs.DB.Model(&model.TeamRun{}).Where("id = ?", f.parent.ID).Update("max_cost_quota", 500).Error)
			f.parent.MaxCostQuota = 500
			planner, attempt, intake := startTeamIntakePlanner(t, f)
			used := int64(300)
			if settled {
				require.NoError(t, planner.BeginSend(ctx, *attempt))
				require.NoError(t, planner.Finish(ctx, *attempt, teamIntakePlannerResponse(t, *intake), true, true, 120))
				require.NoError(t, planner.ProposeStored(ctx, f.owner, *attempt))
				used = 120
			}
			request := []byte(`{"model":"gemini-3.1-pro","reasoning":{"effort":"high"},"input":"continue primary work"}`)
			_, err := f.runs.ReserveModelStep(ctx, f.owner, f.grant.ID, f.grantToken, f.parent.ClientInstanceID, "primary-shared-budget", request, 500-used+1)
			requireTeamContextError(t, err, "team_budget_exhausted")
			// The denied reservation leaves no step, task increment or root charge.
			f.assertPrimaryUnchanged(t)
			var deniedSteps int64
			require.NoError(t, f.runs.DB.Model(&model.TeamModelStep{}).Where("run_id = ? AND idempotency_key = ?", f.parent.ID, "primary-shared-budget").Count(&deniedSteps).Error)
			assert.Zero(t, deniedSteps)
			step, err := f.runs.ReserveModelStep(ctx, f.owner, f.grant.ID, f.grantToken, f.parent.ClientInstanceID, "primary-shared-budget", request, 500-used)
			require.NoError(t, err)
			assert.EqualValues(t, 500-used, step.ReservedQuota)
			primaryAfter, err := f.runs.Read(ctx, f.owner, f.parent.ID)
			require.NoError(t, err)
			intakeAfter, err := f.runs.Read(ctx, f.owner, intake.ID)
			require.NoError(t, err)
			assert.EqualValues(t, 500, primaryAfter.ReservedQuota+primaryAfter.SettledQuota+intakeAfter.ReservedQuota+intakeAfter.SettledQuota)
		})
	}
}

func TestTeamWorkstreamBudgetRealPlannerUsageRestrictsRoleRelay(t *testing.T) {
	for _, settled := range []bool{false, true} {
		name := "reserved_intake"
		if settled {
			name = "settled_intake"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("TEAM_WORKSTREAM_ENABLED", "true")
			o, info := roleRelayFixture(t)
			ctx := context.Background()
			require.NoError(t, o.Service.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
			require.NoError(t, o.Service.DB.Model(&model.TeamRun{}).Where("id = ?", o.Authorization.Run.ID).Update("max_cost_quota", 600).Error)
			parent, err := o.Service.Read(ctx, o.Authorization.Owner, o.Authorization.Run.ID)
			require.NoError(t, err)
			f := teamWorkstreamFixture{runs: o.Service, contexts: TeamContextService{DB: o.Service.DB}, owner: o.Authorization.Owner, parent: *parent, grantToken: o.Authorization.Metadata.GrantToken}
			require.NoError(t, f.runs.DB.Where("id = ?", o.Authorization.Metadata.GrantID).First(&f.grant).Error)
			require.NoError(t, f.runs.DB.Where("id = ?", parent.BindingID).First(&f.binding).Error)
			require.NoError(t, f.runs.DB.Where("id = ?", parent.ProjectID).First(&f.project).Error)
			planner, attempt, intake := startTeamIntakePlanner(t, f)
			if settled {
				require.NoError(t, planner.BeginSend(ctx, *attempt))
				require.NoError(t, planner.Finish(ctx, *attempt, teamIntakePlannerResponse(t, *intake), true, true, 120))
				require.NoError(t, planner.ProposeStored(ctx, f.owner, *attempt))
			}
			// The real role quote is 500. The root's 600 cap cannot cover that
			// plus the intake's reserved 300 or already-settled 120.
			_, err = o.Reserve(ctx, info)
			requireTeamContextError(t, err, "team_budget_exhausted")
			assert.Empty(t, o.Attempt.ID)
			assert.Empty(t, o.Step.ID)
			f.assertPrimaryUnchanged(t)
			var steps, relayAttempts int64
			require.NoError(t, f.runs.DB.Model(&model.TeamModelStep{}).Where("run_id = ?", parent.ID).Count(&steps).Error)
			require.NoError(t, f.runs.DB.Model(&model.TeamRoleRelayAttempt{}).Where("run_id = ?", parent.ID).Count(&relayAttempts).Error)
			assert.Zero(t, steps)
			assert.Zero(t, relayAttempts)
			if !settled {
				// Only an authoritative refund restores family room; a denied
				// role request can then reserve exactly once on the same key.
				require.NoError(t, planner.Finish(ctx, *attempt, nil, false, true, 0))
				quota, err := o.Reserve(ctx, info)
				require.NoError(t, err)
				assert.Equal(t, 500, quota)
				assert.NotEmpty(t, o.Attempt.ID)
				assert.NotEmpty(t, o.Step.ID)
			}
		})
	}
}

func TestTeamWorkstreamBudgetPrimaryReservationRestrictsBothIntakeSiblings(t *testing.T) {
	f := newTeamWorkstreamFixture(t)
	ctx := context.Background()
	require.NoError(t, f.runs.DB.Model(&model.TeamRun{}).Where("id = ?", f.parent.ID).Update("max_cost_quota", 500).Error)
	request := []byte(`{"model":"gemini-3.1-pro","reasoning":{"effort":"high"},"input":"primary request"}`)
	primaryStep, err := f.runs.ReserveModelStep(ctx, f.owner, f.grant.ID, f.grantToken, f.parent.ClientInstanceID, "primary-first", request, 300)
	require.NoError(t, err)
	assert.EqualValues(t, 300, primaryStep.ReservedQuota)
	planner := TeamPlannerService{DB: f.runs.DB}
	prepareSibling := func(suffix string) *model.TeamPlannerAttempt {
		accepted, err := f.runs.Start(ctx, f.owner, f.request(t, suffix))
		require.NoError(t, err)
		attempt, _, err := planner.Prepare(ctx, f.owner, accepted.RunID, "planner-"+suffix)
		require.NoError(t, err)
		claimed, err := planner.Claim(ctx, attempt)
		require.NoError(t, err)
		require.True(t, claimed)
		return attempt
	}
	one := prepareSibling("one-budget")
	two := prepareSibling("two-budget")
	requireTeamContextError(t, planner.Reserve(ctx, *one, 201), "team_budget_exhausted")
	require.NoError(t, planner.Reserve(ctx, *two, 200))
	requireTeamContextError(t, planner.Reserve(ctx, *one, 1), "team_budget_exhausted")
	parent, err := f.runs.Read(ctx, f.owner, f.parent.ID)
	require.NoError(t, err)
	first, err := f.runs.Read(ctx, f.owner, one.RunID)
	require.NoError(t, err)
	second, err := f.runs.Read(ctx, f.owner, two.RunID)
	require.NoError(t, err)
	assert.EqualValues(t, 300, parent.ReservedQuota)
	assert.Zero(t, first.ReservedQuota)
	assert.Zero(t, first.StartedModelSteps)
	assert.EqualValues(t, 200, second.ReservedQuota)
	assert.Equal(t, 1, second.StartedModelSteps)
}
