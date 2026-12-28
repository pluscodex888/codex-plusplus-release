package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamPlannerDeadlineSeparateRepairWindowAndBudget(t *testing.T) {
	s, runs, owner, parent := plannerDeadlineV1Fixture(t)
	ctx := context.Background()
	now := parent.CreatedAt + 5
	s.now = func() time.Time { return time.Unix(now, 0) }
	claimed, err := s.Claim(ctx, parent)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *parent, 500))
	require.NoError(t, s.BeginSend(ctx, *parent))
	now += 83 // The observed r9 slow first call; no wall-clock sleep.
	raw := plannerSchemaResponse(t, `{"version":1,"file_acceptance_rules":[]}`)
	require.NoError(t, s.Finish(ctx, *parent, raw, true, true, 120))
	cause := s.ProposeStored(ctx, owner, *parent)
	requireTeamContextError(t, cause, "team_planner_invalid")
	child, _, err := s.RejectAndPrepareRepair(ctx, owner, *parent, cause)
	require.NoError(t, err)
	claimed, err = s.Claim(ctx, child)
	require.NoError(t, err)
	require.True(t, claimed)
	rootDeadline, childDeadline, err := s.ExecutionDeadlines(ctx, *child)
	require.NoError(t, err)
	assert.Equal(t, parent.CreatedAt+240, rootDeadline.Unix())
	assert.Equal(t, now+120, childDeadline.Unix())
	assert.EqualValues(t, 83, child.AttemptDeadlineAt-parent.AttemptDeadlineAt)
	assert.EqualValues(t, 120, child.AttemptDeadlineAt-child.AttemptStartedAt)
	assert.Zero(t, child.ClaimExpiresAt-child.AttemptStartedAt-180)
	assert.Contains(t, string(child.RequestJSON), "each definite TeamReviewDecision")
	assert.Contains(t, string(child.RequestJSON), "final RoleResult as a separate model result")

	// Reconnect reads the same contract and timing, never a new attempt window.
	restarted := TeamPlannerService{DB: s.DB.Session(&gorm.Session{NewDB: true}), now: s.now}
	again, _, err := restarted.PrepareForControl(ctx, owner, parent.RunID, parent.IdempotencyKey)
	require.NoError(t, err)
	assert.Equal(t, child.RequestJSON, again.RequestJSON)
	assert.Equal(t, child.RequestDigest, again.RequestDigest)
	assert.Equal(t, child.AttemptDeadlineAt, again.AttemptDeadlineAt)
	require.NoError(t, s.Reserve(ctx, *child, 500))
	require.NoError(t, s.BeginSend(ctx, *child))
	require.NoError(t, s.Finish(ctx, *child, nil, false, false, 0))
	_, _, err = restarted.PrepareRepair(ctx, owner, *child)
	requireTeamContextError(t, err, "team_planner_repair_denied")
	run, err := runs.Read(ctx, owner, parent.RunID)
	require.NoError(t, err)
	assert.Equal(t, 2, run.StartedModelSteps)
	assert.EqualValues(t, 120, run.SettledQuota)
	assert.EqualValues(t, 500, run.ReservedQuota)
	t.Run("proposal_crosses_deadline", func(t *testing.T) {
		s, _, owner, attempt := plannerDeadlineV1Fixture(t)
		claimed, err := s.Claim(ctx, attempt)
		require.NoError(t, err)
		require.True(t, claimed)
		require.NoError(t, s.Reserve(ctx, *attempt, 500))
		require.NoError(t, s.BeginSend(ctx, *attempt))
		response := plannerSchemaResponse(t, `{"version":1,"action":"clarify","summary":"Need actual source input before implementation","tasks":[]}`)
		require.NoError(t, s.Finish(ctx, *attempt, response, true, true, 120))
		observations := 0
		s.now = func() time.Time {
			observations++
			if observations == 1 {
				return time.Unix(attempt.AttemptDeadlineAt-1, 0)
			}
			return time.Unix(attempt.AttemptDeadlineAt, 0)
		}
		requireTeamContextError(t, s.ProposeStored(ctx, owner, *attempt), "team_planner_deadline_exhausted")
		var candidates int64
		require.NoError(t, s.DB.Model(&model.TeamHandoffCandidate{}).Where("run_id = ?", attempt.RunID).Count(&candidates).Error)
		assert.Zero(t, candidates, "the final candidate transaction must recheck its execution boundary")
		var run model.TeamRun
		require.NoError(t, s.DB.First(&run, "id = ?", attempt.RunID).Error)
		assert.Equal(t, "paused", run.State)
		assert.EqualValues(t, 120, run.SettledQuota)
	})
}

func TestTeamPlannerDeadlineExpiryRecoveryAndReplay(t *testing.T) {
	for _, scenario := range []string{"root_expired", "insufficient_window", "reserved_expired", "prepared_recovery", "sent_recovery"} {
		t.Run(scenario, func(t *testing.T) {
			s, runs, owner, attempt := plannerDeadlineV1Fixture(t)
			ctx := context.Background()
			now := attempt.CreatedAt
			s.now = func() time.Time { return time.Unix(now, 0) }
			original := attempt.RequestJSON
			if scenario == "reserved_expired" || scenario == "sent_recovery" {
				claimed, err := s.Claim(ctx, attempt)
				require.NoError(t, err)
				require.True(t, claimed)
				require.NoError(t, s.Reserve(ctx, *attempt, 500))
				if scenario == "sent_recovery" {
					require.NoError(t, s.BeginSend(ctx, *attempt))
				}
				now += 120
			} else if scenario == "insufficient_window" {
				now += 121
			} else {
				now += 240
			}
			if scenario == "prepared_recovery" || scenario == "sent_recovery" {
				marked, err := s.markStalePlannerWake(ctx, attempt.RunID, now)
				require.NoError(t, err)
				require.True(t, marked)
			} else if scenario == "reserved_expired" {
				requireTeamContextError(t, s.BeginSend(ctx, *attempt), "team_planner_deadline_exhausted")
			} else {
				claimed, err := s.Claim(ctx, attempt)
				requireTeamContextError(t, err, "team_planner_deadline_exhausted")
				assert.False(t, claimed)
			}
			restarted := TeamPlannerService{DB: s.DB.Session(&gorm.Session{NewDB: true}), now: s.now}
			again, _, err := restarted.PrepareForControl(ctx, owner, attempt.RunID, attempt.IdempotencyKey)
			require.NoError(t, err)
			assert.Equal(t, original, again.RequestJSON)
			assert.Equal(t, attempt.ID, again.ID)
			_, err = restarted.Claim(ctx, again)
			requireTeamContextError(t, err, "team_planner_deadline_exhausted")
			run, err := runs.Read(ctx, owner, attempt.RunID)
			require.NoError(t, err)
			assert.Equal(t, "paused", run.State)
			assert.Equal(t, "assistant_review_planner_deadline", run.NextAction)
			var events []model.TeamRunEvent
			require.NoError(t, s.DB.Where("run_id = ? AND kind = ?", run.ID, "planner.deadline_exhausted").Find(&events).Error)
			require.Len(t, events, 1)
			assert.Contains(t, string(events[0].Payload), `"coordinator":"assistant"`)
			assert.NotContains(t, string(events[0].Payload), "instructions")
			if scenario == "reserved_expired" || scenario == "sent_recovery" {
				assert.Equal(t, 1, run.StartedModelSteps)
				assert.EqualValues(t, 500, run.ReservedQuota, "deadline is not a refund")
			} else {
				assert.Zero(t, run.StartedModelSteps)
				assert.Zero(t, run.ReservedQuota)
			}
		})
	}
}

func TestTeamPlannerDeadlineRejectsForgedOrDriftedPolicy(t *testing.T) {
	for _, scenario := range []string{"caller_request", "stored_digest", "root_time", "claim_time", "caller_time"} {
		t.Run(scenario, func(t *testing.T) {
			s, _, _, attempt := plannerDeadlineV1Fixture(t)
			ctx := context.Background()
			claimed, err := s.Claim(ctx, attempt)
			require.NoError(t, err)
			require.True(t, claimed)
			switch scenario {
			case "caller_request":
				attempt.RequestJSON = model.TeamDocument(`{"input":[]}`)
			case "stored_digest":
				require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", attempt.ID).Update("request_digest", "changed").Error)
			case "root_time":
				require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", attempt.ID).Update("created_at", attempt.CreatedAt-1).Error)
			case "claim_time":
				require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", attempt.ID).Update("attempt_deadline_at", attempt.AttemptDeadlineAt+1).Error)
			case "caller_time":
				want := attempt.AttemptDeadlineAt
				attempt.AttemptDeadlineAt += 5000
				_, observed, err := s.ExecutionDeadlines(ctx, *attempt)
				require.NoError(t, err)
				assert.Equal(t, want, observed.Unix(), "caller timing is not authoritative")
				return
			}
			requireTeamContextError(t, s.Reserve(ctx, *attempt, 500), "team_planner_deadline_invalid")
			var step model.TeamModelStep
			require.NoError(t, s.DB.First(&step, "id = ?", attempt.ID).Error)
			assert.Equal(t, "prepared", step.State)
			assert.Zero(t, step.ReservedQuota)
		})
	}
}

func TestTeamPlannerDeadlineLegacyPreparedRetainsBehavior(t *testing.T) {
	s, _, owner, attempt := plannerDeadlineV1Fixture(t)
	ctx := context.Background()
	var request map[string]json.RawMessage
	var inputs []struct{ Role, Content string }
	var view map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
	require.NoError(t, common.Unmarshal(request["input"], &inputs))
	require.NoError(t, common.Unmarshal([]byte(inputs[0].Content), &view))
	delete(view, "planner_deadline")
	viewRaw, err := common.Marshal(view)
	require.NoError(t, err)
	request["input"], err = common.Marshal([]map[string]string{{"role": "user", "content": string(viewRaw)}})
	require.NoError(t, err)
	raw, err := common.Marshal(request)
	require.NoError(t, err)
	digest, err := TeamJSONDigest(raw)
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(attempt).Updates(map[string]any{"request_json": string(raw), "request_digest": digest}).Error)
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", attempt.ID).Updates(map[string]any{"request_json": string(raw), "request_digest": digest}).Error)
	again, _, err := s.Prepare(ctx, owner, attempt.RunID, attempt.IdempotencyKey)
	require.NoError(t, err)
	assert.Equal(t, raw, []byte(again.RequestJSON))
	s.now = func() time.Time { return time.Unix(attempt.CreatedAt+1000, 0) }
	claimed, err := s.Claim(ctx, again)
	require.NoError(t, err)
	require.True(t, claimed)
	assert.Zero(t, again.AttemptStartedAt)
	assert.Zero(t, again.AttemptDeadlineAt)
	root, execution, err := s.ExecutionDeadlines(ctx, *again)
	require.NoError(t, err)
	assert.True(t, root.IsZero())
	assert.True(t, execution.IsZero())
	require.NoError(t, s.Reserve(ctx, *again, 500))
	require.NoError(t, s.BeginSend(ctx, *again))
}
