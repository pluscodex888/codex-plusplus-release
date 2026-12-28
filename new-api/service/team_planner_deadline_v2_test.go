package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Construct a historical persisted v1 request for migration regressions. This
// never changes product requests; old tests must keep exercising their 120/240
// contract instead of silently following the new preparation default.
func plannerDeadlineV1Fixture(t *testing.T) (TeamPlannerService, TeamRunService, TeamOwner, *model.TeamPlannerAttempt) {
	t.Helper()
	s, runs, owner, attempt := plannerFixture(t)
	raw := plannerDeadlineTestRewrite(t, attempt.RequestJSON, func(request, view map[string]json.RawMessage) {
		view["planner_deadline"], _ = common.Marshal(teamPlannerDeadlinePolicy{Schema: teamPlannerDeadlineSchema, RootAttemptID: attempt.ID, HardDeadlineAt: attempt.CreatedAt + 240, AttemptTimeoutSeconds: 120})
		var instructions string
		require.NoError(t, common.Unmarshal(request["instructions"], &instructions))
		instructions = strings.ReplaceAll(instructions, "180 seconds", "120 seconds")
		instructions = strings.ReplaceAll(instructions, "360-second", "240-second")
		request["instructions"], _ = common.Marshal(instructions)
	})
	digest, err := TeamJSONDigest([]byte(raw))
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", attempt.ID).Updates(map[string]any{"request_json": raw, "request_digest": digest}).Error)
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", attempt.ID).Updates(map[string]any{"request_json": raw, "request_digest": digest}).Error)
	attempt.RequestJSON, attempt.RequestDigest = raw, digest
	return s, runs, owner, attempt
}

func plannerDeadlineTestRewrite(t *testing.T, raw model.TeamDocument, change func(map[string]json.RawMessage, map[string]json.RawMessage)) model.TeamDocument {
	t.Helper()
	var request, view map[string]json.RawMessage
	var input []struct{ Role, Content string }
	require.NoError(t, common.Unmarshal([]byte(raw), &request))
	require.NoError(t, common.Unmarshal(request["input"], &input))
	require.Len(t, input, 1)
	require.NoError(t, common.Unmarshal([]byte(input[0].Content), &view))
	change(request, view)
	content, err := common.Marshal(view)
	require.NoError(t, err)
	request["input"], err = common.Marshal([]map[string]string{{"role": input[0].Role, "content": string(content)}})
	require.NoError(t, err)
	result, err := common.Marshal(request)
	require.NoError(t, err)
	return model.TeamDocument(result)
}

func TestTeamPlannerDeadlineV2FrozenCompletionAndRepair(t *testing.T) {
	s, runs, owner, parent := plannerFixture(t)
	ctx := context.Background()
	now := parent.CreatedAt + 5
	s.now = func() time.Time { return time.Unix(now, 0) }
	p, err := teamPlannerRequestDeadline(parent.RequestJSON)
	require.NoError(t, err)
	require.Equal(t, teamPlannerDeadlineSchemaV2, p.Schema)
	require.EqualValues(t, 180, p.AttemptTimeoutSeconds)
	require.Equal(t, parent.CreatedAt+360, p.HardDeadlineAt)
	claimed, err := s.Claim(ctx, parent)
	require.NoError(t, err)
	require.True(t, claimed)
	require.Equal(t, parent.AttemptDeadlineAt+60, parent.ClaimExpiresAt)
	require.NoError(t, s.Reserve(ctx, *parent, 500))
	require.NoError(t, s.BeginSend(ctx, *parent))
	now += 136 // The observed high-reasoning load, without sleeping or a model.
	_, deadline, err := s.ExecutionDeadlines(ctx, *parent)
	require.NoError(t, err)
	require.Equal(t, parent.AttemptDeadlineAt, deadline.Unix())
	raw := plannerSchemaResponse(t, `{"version":1,"file_acceptance_rules":[]}`)
	require.NoError(t, s.Finish(ctx, *parent, raw, true, true, 120))
	cause := s.ProposeStored(ctx, owner, *parent)
	requireTeamContextError(t, cause, "team_planner_invalid")
	child, _, err := s.RejectAndPrepareRepair(ctx, owner, *parent, cause)
	require.NoError(t, err)
	childPolicy, err := teamPlannerRequestDeadline(child.RequestJSON)
	require.NoError(t, err)
	require.Equal(t, p, childPolicy)
	claimed, err = s.Claim(ctx, child)
	require.NoError(t, err)
	require.True(t, claimed)
	require.Equal(t, now+180, child.AttemptDeadlineAt)
	require.Equal(t, child.AttemptDeadlineAt+60, child.ClaimExpiresAt)
	restarted := TeamPlannerService{DB: s.DB.Session(&gorm.Session{NewDB: true}), now: s.now}
	again, _, err := restarted.PrepareForControl(ctx, owner, parent.RunID, parent.IdempotencyKey)
	require.NoError(t, err)
	require.Equal(t, child.RequestJSON, again.RequestJSON)
	require.Equal(t, child.RequestDigest, again.RequestDigest)
	require.Equal(t, child.AttemptDeadlineAt, again.AttemptDeadlineAt)
	require.NoError(t, s.Reserve(ctx, *child, 500))
	require.NoError(t, s.BeginSend(ctx, *child))
	now = child.AttemptDeadlineAt
	// Settlement is allowed after execution cancellation; replay is not.
	require.NoError(t, s.Finish(ctx, *child, nil, false, false, 0))
	_, _, err = s.ExecutionDeadlines(ctx, *child)
	requireTeamContextError(t, err, "team_planner_deadline_exhausted")
	_, _, err = s.PrepareRepair(ctx, owner, *child)
	require.Error(t, err)
	run, err := runs.Read(ctx, owner, parent.RunID)
	require.NoError(t, err)
	require.Equal(t, 2, run.StartedModelSteps)
	require.EqualValues(t, 120, run.SettledQuota)
	require.EqualValues(t, 500, run.ReservedQuota)
}

func TestTeamPlannerDeadlineV2ReclaimDoesNotSlide(t *testing.T) {
	s, _, _, attempt := plannerFixture(t)
	ctx := context.Background()
	now := attempt.CreatedAt
	s.now = func() time.Time { return time.Unix(now, 0) }
	claimed, err := s.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	started, deadline, expiry := attempt.AttemptStartedAt, attempt.AttemptDeadlineAt, attempt.ClaimExpiresAt
	// A controlled expired claim tests reclaim without waiting or extending the
	// actual execution deadline. The shared step still proves never reserved/sent.
	require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", attempt.ID).Update("claim_expires_at", now-1).Error)
	now += 12
	claimed, err = s.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.Equal(t, started, attempt.AttemptStartedAt)
	require.Equal(t, deadline, attempt.AttemptDeadlineAt)
	require.Equal(t, expiry, attempt.ClaimExpiresAt)
	var stored model.TeamPlannerAttempt
	require.NoError(t, s.DB.First(&stored, "id = ?", attempt.ID).Error)
	require.Equal(t, expiry, stored.ClaimExpiresAt)
}

func TestTeamPlannerDeadlineV2PolicyBoundary(t *testing.T) {
	for _, scenario := range []string{"clock_regressed", "root_expired", "insufficient_window", "exact_full_window", "exact_attempt_expired"} {
		t.Run(scenario, func(t *testing.T) {
			s, _, _, a := plannerFixture(t)
			p, err := teamPlannerRequestDeadline(a.RequestJSON)
			require.NoError(t, err)
			now, want := a.CreatedAt, ""
			switch scenario {
			case "clock_regressed":
				now--
				want = "execution_clock_regressed"
			case "root_expired":
				now += 360
				want = "root_deadline_expired"
			case "insufficient_window":
				now += 181
				want = "insufficient_attempt_window"
			case "exact_full_window":
				now += 180
			case "exact_attempt_expired":
				a.AttemptStartedAt, a.AttemptDeadlineAt = now, now+180
				now += 180
				want = "attempt_deadline_expired"
			}
			require.Equal(t, want, teamPlannerDeadlineReason(*a, p, now, a.AttemptStartedAt == 0))
			if scenario == "insufficient_window" || scenario == "exact_full_window" {
				s.now = func() time.Time { return time.Unix(now, 0) }
				claimed, err := s.Claim(context.Background(), a)
				if want == "" {
					require.NoError(t, err)
					require.True(t, claimed)
				} else {
					requireTeamContextError(t, err, "team_planner_deadline_exhausted")
					require.False(t, claimed)
				}
			}
		})
	}
	for _, modelEffort := range [][2]string{{"glm-5.3-flash", "low"}, {"gpt-6.1-sol", "high"}} {
		p := newTeamPlannerDeadline(modelEffort[0], modelEffort[1], "test", 1000)
		assert.Equal(t, teamPlannerDeadlineSchema, p.Schema)
		assert.EqualValues(t, 120, p.AttemptTimeoutSeconds)
		assert.EqualValues(t, 1240, p.HardDeadlineAt)
	}
}

func TestTeamPlannerDeadlineV2RejectsPolicySubstitution(t *testing.T) {
	_, _, _, a := plannerFixture(t)
	for _, scenario := range []string{"mixed_duration", "unknown_schema", "model", "effort", "output_cap"} {
		t.Run(scenario, func(t *testing.T) {
			raw := plannerDeadlineTestRewrite(t, a.RequestJSON, func(request, view map[string]json.RawMessage) {
				var p teamPlannerDeadlinePolicy
				require.NoError(t, common.Unmarshal(view["planner_deadline"], &p))
				switch scenario {
				case "mixed_duration":
					p.AttemptTimeoutSeconds = 120
				case "unknown_schema":
					p.Schema = "team-planner-deadline/v3"
				case "model":
					request["model"] = json.RawMessage(`"another-model"`)
				case "effort":
					request["reasoning"] = json.RawMessage(`{"effort":"low"}`)
				case "output_cap":
					request["max_output_tokens"] = json.RawMessage(`16384`)
				}
				view["planner_deadline"], _ = common.Marshal(p)
			})
			_, err := teamPlannerRequestDeadline(raw)
			requireTeamContextError(t, err, "team_planner_deadline_invalid")
		})
	}
}
