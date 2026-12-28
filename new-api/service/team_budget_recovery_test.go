package service

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func budgetRecoveryFixture(t *testing.T) (*TeamRoleRelay, *relaycommon.RelayInfo, dto.TeamTaskBudgetRecoveryRequest, []byte) {
	t.Helper()
	o, info := exhaustedTaskBudgetFixture(t)
	_, err := o.Reserve(t.Context(), info)
	requireTeamContextError(t, err, "team_budget_exhausted")
	var event model.TeamRunEvent
	require.NoError(t, o.Service.DB.Where("run_id = ? AND kind = ?", o.Authorization.Run.ID, teamBudgetRejectionEvent).First(&event).Error)
	// A real cold CLI may add input/metadata. The new digest is deliberately
	// distinct; this service does not assert an unseen history-prefix proof.
	newBody := []byte(strings.TrimSuffix(roleBudgetClientRequest, "}") + `,"client_metadata":{"turn_id":"cold-turn"}}`)
	digest, err := TeamJSONDigest(newBody)
	require.NoError(t, err)
	a := o.Authorization
	r := dto.TeamTaskBudgetRecoveryRequest{DecisionKey: "decision1", RejectionEventID: event.ID, RejectedRequestKey: a.Metadata.ModelStepIdempotencyKey, OldClientCanonicalDigest: a.clientCanonicalDigest, NewRecoveryKey: "cold-request-1", NewClientCanonicalDigest: digest, ClientCanonicalVersion: TeamRoleClientCanonicalVersion, TargetRemainingModelSteps: 2, ClientInstanceID: a.Run.ClientInstanceID, GrantID: a.Metadata.GrantID, RunVersion: a.Run.Version, WorkerEpoch: a.Run.WorkerEpoch, TaskRevision: a.Task.Version}
	return o, info, r, newBody
}

func recoverBudget(t *testing.T, o *TeamRoleRelay, r dto.TeamTaskBudgetRecoveryRequest) (*dto.TeamTaskBudgetRecoveryResponse, error) {
	t.Helper()
	body, err := common.Marshal(r)
	require.NoError(t, err)
	return o.Service.RecoverTaskBudget(designAckValidationContext(t, o.Authorization.Owner, body), o.Authorization.Owner, o.Authorization.Run.ID, o.Authorization.Task.ID, body)
}

func TestTeamTaskBudgetRecoveryReadyConsumesOnce(t *testing.T) {
	o, info, r, newBody := budgetRecoveryFixture(t)
	before, err := o.Service.Read(t.Context(), o.Authorization.Owner, o.Authorization.Run.ID)
	require.NoError(t, err)
	var othersBefore []model.TeamTask
	require.NoError(t, o.Service.DB.Where("run_id = ? AND id <> ?", before.ID, o.Authorization.Task.ID).Find(&othersBefore).Error)
	ready, err := recoverBudget(t, o, r)
	require.NoError(t, err)
	assert.Equal(t, "ready", ready.State)
	assert.Equal(t, "one_request", ready.Authorization)
	assert.Equal(t, 6, ready.TaskMaxAfter)
	assert.Zero(t, ready.AllocationDeficit)
	again, err := recoverBudget(t, o, r)
	require.NoError(t, err)
	assert.Equal(t, ready, again)
	after, err := o.Service.Read(t.Context(), o.Authorization.Owner, before.ID)
	require.NoError(t, err)
	assert.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	assert.Equal(t, before.MaxModelSteps, after.MaxModelSteps)
	assert.Equal(t, before.MaxCostQuota, after.MaxCostQuota)
	assert.Equal(t, before.SettledQuota, after.SettledQuota)
	assert.Equal(t, before.ReservedQuota, after.ReservedQuota)
	var othersAfter []model.TeamTask
	require.NoError(t, o.Service.DB.Where("run_id = ? AND id <> ?", before.ID, o.Authorization.Task.ID).Find(&othersAfter).Error)
	assert.Equal(t, othersBefore, othersAfter)
	// Neither another key nor the old rejected payload may spend the increase.
	for _, a := range []*TeamRoleRelayAuthorization{roleBudgetAuthorize(t, o, "bypass-key", newBody), roleBudgetAuthorize(t, o, r.NewRecoveryKey, []byte(roleBudgetClientRequest))} {
		_, err = (&TeamRoleRelay{Service: o.Service, Authorization: a}).Reserve(t.Context(), info)
		requireTeamContextError(t, err, "team_budget_decision_conflict")
	}
	o.Authorization = roleBudgetAuthorize(t, o, r.NewRecoveryKey, newBody)
	_, err = o.Reserve(t.Context(), info)
	require.NoError(t, err)
	var decision model.TeamTaskBudgetDecision
	require.NoError(t, o.Service.DB.First(&decision, "id = ?", ready.DecisionID).Error)
	assert.Equal(t, "consumed", decision.State)
	assert.Equal(t, o.Step.ID, decision.ModelStepID)
	assert.Positive(t, decision.ConsumedAt)
	_, err = (&TeamRoleRelay{Service: o.Service, Authorization: o.Authorization}).Reserve(t.Context(), info)
	requireTeamContextError(t, err, "team_step_already_sent")
	again, err = recoverBudget(t, o, r)
	require.NoError(t, err)
	assert.Equal(t, "consumed", again.State)
	assert.Equal(t, "none", again.Authorization)
	assert.Equal(t, o.Step.ID, again.ModelStepID)
	assert.Equal(t, decision.ConsumedAt, again.ConsumedAt)
	var count int64
	require.NoError(t, o.Service.DB.Model(&model.TeamModelStep{}).Where("run_id = ? AND idempotency_key = ?", before.ID, r.RejectedRequestKey).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, o.Service.DB.Model(&model.TeamModelStep{}).Count(&count).Error)
	assert.EqualValues(t, 5, count)
}

func TestTeamTaskBudgetRecoveryDeferredStableNoSqueeze(t *testing.T) {
	o, _, r, _ := budgetRecoveryFixture(t)
	r.TargetRemainingModelSteps = 4 // 4 target + 2 other > 4 run remaining.
	before, err := o.Service.Read(t.Context(), o.Authorization.Owner, o.Authorization.Run.ID)
	require.NoError(t, err)
	first, err := recoverBudget(t, o, r)
	require.NoError(t, err)
	assert.Equal(t, "deferred", first.State)
	assert.Equal(t, "allocation_shortfall", first.Reason)
	assert.EqualValues(t, 2, first.AllocationDeficit)
	assert.Equal(t, first.TaskMaxBefore, first.TaskMaxAfter)
	second, err := recoverBudget(t, o, r)
	require.NoError(t, err)
	assert.Equal(t, first, second)
	after, err := o.Service.Read(t.Context(), o.Authorization.Owner, before.ID)
	require.NoError(t, err)
	assert.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	assert.Equal(t, before.SettledQuota, after.SettledQuota)
	var count int64
	require.NoError(t, o.Service.DB.Model(&model.TeamTaskBudgetDecision{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	r.TargetRemainingModelSteps = 2
	_, err = recoverBudget(t, o, r)
	requireTeamContextError(t, err, "team_budget_decision_conflict")
}

func TestTeamTaskBudgetRecoveryMissingEvidenceAndUnknownDeferred(t *testing.T) {
	for _, mode := range []string{"legacy", "unknown", "shared", "expired-grant"} {
		t.Run(mode, func(t *testing.T) {
			o, _, r, _ := budgetRecoveryFixture(t)
			switch mode {
			case "legacy":
				r.RejectionEventID += 100000
			case "unknown":
				require.NoError(t, o.Service.DB.Create(&model.TeamModelStep{ID: "unknown-budget", RunID: o.Authorization.Run.ID, TaskID: o.Authorization.Task.ID, IdempotencyKey: "unknown-key", State: "unknown", Sequence: 99}).Error)
			case "shared":
				require.NoError(t, o.Service.DB.Create(&model.TeamRun{ID: "intake-child", ParentRunID: o.Authorization.Run.ID, OwnerKey: o.Authorization.Run.OwnerKey, WorkstreamKind: "intake", State: "running"}).Error)
			case "expired-grant":
				require.NoError(t, o.Service.DB.Model(&model.TeamGrant{}).Where("id = ?", r.GrantID).Update("expires_at", time.Now().Unix()-1).Error)
			}
			out, err := recoverBudget(t, o, r)
			require.NoError(t, err)
			assert.Equal(t, "deferred", out.State)
			assert.Equal(t, "none", out.Authorization)
			assert.Equal(t, out.TaskMaxBefore, out.TaskMaxAfter)
		})
	}
}

func TestTeamTaskBudgetRecoveryCurrentProofAndStopFences(t *testing.T) {
	for _, mode := range []string{"missing-proof", "foreign-owner", "paused", "canceled", "scope"} {
		t.Run(mode, func(t *testing.T) {
			o, _, r, _ := budgetRecoveryFixture(t)
			switch mode {
			case "foreign-owner":
				o.Authorization.Owner.UserID++
			case "paused", "canceled":
				require.NoError(t, o.Service.DB.Model(&model.TeamRun{}).Where("id = ?", o.Authorization.Run.ID).Update("state", mode).Error)
			case "scope":
				r.WorkerEpoch++
			}
			var err error
			if mode == "missing-proof" {
				body, e := common.Marshal(r)
				require.NoError(t, e)
				_, err = o.Service.RecoverTaskBudget(t.Context(), o.Authorization.Owner, o.Authorization.Run.ID, o.Authorization.Task.ID, body)
			} else {
				_, err = recoverBudget(t, o, r)
			}
			require.Error(t, err)
			var count int64
			require.NoError(t, o.Service.DB.Model(&model.TeamTaskBudgetDecision{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestTeamTaskBudgetRecoveryReadyExpiryAndExplicitReplacement(t *testing.T) {
	o, _, r, _ := budgetRecoveryFixture(t)
	first, err := recoverBudget(t, o, r)
	require.NoError(t, err)
	require.Equal(t, "ready", first.State)
	require.NoError(t, o.Service.DB.Model(&model.TeamTaskBudgetDecision{}).Where("id = ?", first.DecisionID).Update("expires_at", time.Now().Unix()-1).Error)
	replay, err := recoverBudget(t, o, r)
	require.NoError(t, err)
	assert.Equal(t, "deferred", replay.State)
	assert.Equal(t, "none", replay.Authorization)
	r.DecisionKey = "decision2"
	r.NewRecoveryKey = "cold-request-2"
	replacement, err := recoverBudget(t, o, r)
	require.NoError(t, err)
	assert.Equal(t, "ready", replacement.State)
	assert.Equal(t, 6, replacement.TaskMaxAfter)
	var prior model.TeamTaskBudgetDecision
	require.NoError(t, o.Service.DB.First(&prior, "id = ?", first.DecisionID).Error)
	assert.Equal(t, "superseded", prior.State)
}

func TestTeamTaskBudgetRecoveryStorageFailureDoesNotChangeAllocation(t *testing.T) {
	o, _, r, _ := budgetRecoveryFixture(t)
	require.NoError(t, o.Service.DB.Callback().Create().Before("gorm:create").Register("fail-budget-decision", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*model.TeamTaskBudgetDecision); ok {
			tx.AddError(errors.New("decision write failed"))
		}
	}))
	t.Cleanup(func() { o.Service.DB.Callback().Create().Remove("fail-budget-decision") })
	_, err := recoverBudget(t, o, r)
	require.ErrorContains(t, err, "decision write failed")
	var task model.TeamTask
	require.NoError(t, o.Service.DB.First(&task, "id = ?", o.Authorization.Task.ID).Error)
	assert.Equal(t, 4, task.MaxModelSteps)
}

func TestTeamTaskBudgetRecoveryReserveFailureRollsBackConsumption(t *testing.T) {
	o, info, r, newBody := budgetRecoveryFixture(t)
	ready, err := recoverBudget(t, o, r)
	require.NoError(t, err)
	require.Equal(t, "ready", ready.State)
	o.Authorization = roleBudgetAuthorize(t, o, r.NewRecoveryKey, newBody)
	require.NoError(t, o.Service.DB.Callback().Create().Before("gorm:create").Register("fail-budget-step", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*model.TeamModelStep); ok {
			tx.AddError(errors.New("step storage failed"))
		}
	}))
	t.Cleanup(func() { o.Service.DB.Callback().Create().Remove("fail-budget-step") })
	_, err = o.Reserve(t.Context(), info)
	require.ErrorContains(t, err, "step storage failed")
	var saved model.TeamTaskBudgetDecision
	require.NoError(t, o.Service.DB.First(&saved, "id = ?", ready.DecisionID).Error)
	assert.Equal(t, "ready", saved.State)
	assert.Empty(t, saved.ModelStepID)
	assert.Zero(t, saved.ConsumedAt)
	run, err := o.Service.Read(t.Context(), o.Authorization.Owner, o.Authorization.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, 4, run.StartedModelSteps)
	assert.Zero(t, run.ReservedQuota)
}

func TestTeamTaskBudgetRecoveryAllocationOverflowDenied(t *testing.T) {
	for _, mode := range []string{"target", "other-sum"} {
		t.Run(mode, func(t *testing.T) {
			o, _, r, _ := budgetRecoveryFixture(t)
			if mode == "target" {
				r.TargetRemainingModelSteps = math.MaxInt
			} else {
				require.NoError(t, o.Service.DB.Model(&model.TeamTask{}).Where("run_id = ? AND id <> ?", o.Authorization.Run.ID, o.Authorization.Task.ID).Update("max_model_steps", math.MaxInt).Error)
				require.NoError(t, o.Service.DB.Create(&model.TeamTask{ID: "extra-allocation", RunID: o.Authorization.Run.ID, TaskKey: "extra", PlanVersion: r.RunVersion, State: "pending", MaxModelSteps: 2}).Error)
			}
			_, err := recoverBudget(t, o, r)
			requireTeamContextError(t, err, "team_budget_decision_conflict")
			var task model.TeamTask
			require.NoError(t, o.Service.DB.First(&task, "id = ?", o.Authorization.Task.ID).Error)
			assert.Equal(t, 4, task.MaxModelSteps)
		})
	}
}

func TestTeamTaskBudgetRecoveryDeferredReplacementKeepsBarrier(t *testing.T) {
	o, info, r, newBody := budgetRecoveryFixture(t)
	ready, err := recoverBudget(t, o, r)
	require.NoError(t, err)
	require.Equal(t, "ready", ready.State)
	require.NoError(t, o.Service.DB.Model(&model.TeamTaskBudgetDecision{}).Where("id = ?", ready.DecisionID).Update("expires_at", time.Now().Unix()-1).Error)
	r.DecisionKey, r.NewRecoveryKey, r.TargetRemainingModelSteps = "infeasible-replacement", "infeasible-key", 4
	deferred, err := recoverBudget(t, o, r)
	require.NoError(t, err)
	require.Equal(t, "deferred", deferred.State)
	require.Equal(t, "allocation_shortfall", deferred.Reason)
	var prior model.TeamTaskBudgetDecision
	require.NoError(t, o.Service.DB.First(&prior, "id = ?", ready.DecisionID).Error)
	assert.Equal(t, "ready", prior.State)
	o.Authorization = roleBudgetAuthorize(t, o, "unapproved-third-key", newBody)
	_, err = o.Reserve(t.Context(), info)
	requireTeamContextError(t, err, "team_budget_decision_conflict")
	assert.Empty(t, o.Step.ID)
	run, err := o.Service.Read(t.Context(), o.Authorization.Owner, o.Authorization.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, 4, run.StartedModelSteps)
}

func TestTeamTaskBudgetRecoveryRechecksAllocationAtConsumption(t *testing.T) {
	for _, mode := range []string{"new-intake", "new-task-allocation"} {
		t.Run(mode, func(t *testing.T) {
			o, info, r, newBody := budgetRecoveryFixture(t)
			ready, err := recoverBudget(t, o, r)
			require.NoError(t, err)
			require.Equal(t, "ready", ready.State)
			if mode == "new-intake" {
				require.NoError(t, o.Service.DB.Create(&model.TeamRun{ID: "later-intake", ParentRunID: o.Authorization.Run.ID, OwnerKey: o.Authorization.Run.OwnerKey, WorkstreamKind: "intake", State: "planning"}).Error)
			} else {
				require.NoError(t, o.Service.DB.Create(&model.TeamTask{ID: "later-task", RunID: o.Authorization.Run.ID, TaskKey: "later", PlanVersion: r.RunVersion, State: "pending", MaxModelSteps: 1}).Error)
			}
			o.Authorization = roleBudgetAuthorize(t, o, r.NewRecoveryKey, newBody)
			_, err = o.Reserve(t.Context(), info)
			requireTeamContextError(t, err, "team_budget_decision_conflict")
			var saved model.TeamTaskBudgetDecision
			require.NoError(t, o.Service.DB.First(&saved, "id = ?", ready.DecisionID).Error)
			assert.Equal(t, "ready", saved.State)
			assert.Empty(t, saved.ModelStepID)
		})
	}
}

func TestTeamTaskBudgetRecoveryPendingToolsNeverAuthorize(t *testing.T) {
	for _, phase := range []string{"decision", "consume"} {
		for _, state := range []string{"admitted", "unknown"} {
			t.Run(phase+"/"+state, func(t *testing.T) {
				o, info, r, newBody := budgetRecoveryFixture(t)
				var ready *dto.TeamTaskBudgetRecoveryResponse
				var err error
				if phase == "consume" {
					ready, err = recoverBudget(t, o, r)
					require.NoError(t, err)
					require.Equal(t, "ready", ready.State)
				}
				require.NoError(t, o.Service.DB.Create(&model.TeamToolOperation{ID: "pending-tool", RunID: o.Authorization.Run.ID, TaskID: o.Authorization.Task.ID, OperationKey: "pending-tool-key", State: state}).Error)
				if phase == "decision" {
					out, err := recoverBudget(t, o, r)
					require.NoError(t, err)
					assert.Equal(t, "deferred", out.State)
					assert.Equal(t, "tool_operation_reconciliation_required", out.Reason)
					assert.Equal(t, "none", out.Authorization)
				} else {
					o.Authorization = roleBudgetAuthorize(t, o, r.NewRecoveryKey, newBody)
					_, err = o.Reserve(t.Context(), info)
					requireTeamContextError(t, err, "team_budget_decision_conflict")
					var row model.TeamTaskBudgetDecision
					require.NoError(t, o.Service.DB.First(&row, "id = ?", ready.DecisionID).Error)
					assert.Equal(t, "ready", row.State)
					assert.Empty(t, row.ModelStepID)
				}
			})
		}
	}
}

func TestTeamTaskBudgetRecoveryFreshExpiryAfterLock(t *testing.T) {
	o, _, r, newBody := budgetRecoveryFixture(t)
	ready, err := recoverBudget(t, o, r)
	require.NoError(t, err)
	require.Equal(t, "ready", ready.State)
	require.NoError(t, o.Service.DB.Model(&model.TeamTaskBudgetDecision{}).Where("id = ?", ready.DecisionID).Update("expires_at", time.Now().Unix()-1).Error)
	o.Authorization = roleBudgetAuthorize(t, o, r.NewRecoveryKey, newBody)
	err = o.Service.DB.Transaction(func(tx *gorm.DB) error {
		_, run, task, e := validateTeamGrantTx(tx, o.Authorization.Owner, r.GrantID, o.Authorization.Metadata.GrantToken, r.ClientInstanceID)
		if e != nil {
			return e
		}
		// Simulate the original Reserve time sampled before waiting for a lock.
		return consumeTeamTaskBudgetDecision(tx, o.Authorization, *run, *task, "must-not-exist", time.Now().Unix()-120)
	})
	requireTeamContextError(t, err, "team_budget_decision_conflict")
	var saved model.TeamTaskBudgetDecision
	require.NoError(t, o.Service.DB.First(&saved, "id = ?", ready.DecisionID).Error)
	assert.Equal(t, "ready", saved.State)
	assert.Empty(t, saved.ModelStepID)
}
