package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamRelayDurationFrozenObservation(t *testing.T) {
	start := time.Now()
	for _, tc := range []struct {
		name    string
		sent    bool
		elapsed time.Duration
		want    *int64
	}{
		{"sent", true, 1250 * time.Millisecond, usageInt(1250)},
		{"sub_millisecond_is_measured_zero", true, time.Microsecond, usageInt(0)},
		{"unsent", false, time.Second, nil},
		{"invalid_interval", true, -time.Second, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := &TeamPlannerRelay{}
			if tc.sent {
				o.startRelayObservation(start)
				o.startRelayObservation(start.Add(time.Minute))
			}
			actual := o.finishRelayObservation(start.Add(tc.elapsed))
			assert.Equal(t, tc.want, actual)
			if actual != nil {
				*actual = 99999 // caller cannot mutate the frozen observer
			}
			o.startRelayObservation(start.Add(time.Hour))
			assert.Equal(t, tc.want, o.finishRelayObservation(start.Add(2*time.Hour)))
		})
	}
}

func TestTeamRelayDurationHistoricalAndInvalidRemainUnknown(t *testing.T) {
	s, run, owner, f := teamUsageFixture(t)
	for _, tc := range []struct {
		id       string
		duration *int64
	}{
		{"historical", nil}, {"negative", usageInt(-1)}, {"overflow", usageInt(teamUsageMaxInteger + 1)}, {"measured", usageInt(1200)},
	} {
		step := seedUsageStep(t, s, run, tc.id, "completed", 150, 7)
		require.NoError(t, s.DB.Model(&step).Updates(map[string]any{"relay_duration_ms": tc.duration, "sent_at": 100, "updated_at": 2000}).Error)
	}
	page, err := s.Page(context.Background(), owner.UserID, run.TeamID, f, "")
	require.NoError(t, err)
	require.Len(t, page.Steps, 4)
	for _, step := range page.Steps {
		assert.EqualValues(t, 7, step.RecordedQuota)
		if step.ID == "measured" {
			assert.Equal(t, usageInt(1200), step.RelayDurationMS)
		} else {
			assert.Nil(t, step.RelayDurationMS)
		}
	}
}

func TestTeamRelayDurationPlannerSuccessAndUnsent(t *testing.T) {
	for _, sent := range []bool{false, true} {
		t.Run(map[bool]string{false: "unsent", true: "sent"}[sent], func(t *testing.T) {
			s, _, owner, attempt := plannerFixture(t)
			ctx := context.Background()
			claimed, err := s.Claim(ctx, attempt)
			require.NoError(t, err)
			require.True(t, claimed)
			require.NoError(t, s.Reserve(ctx, *attempt, 500))
			o := &TeamPlannerRelay{Service: s, Attempt: *attempt, Owner: owner}
			raw := []byte(`{"status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`)
			if sent {
				require.NoError(t, o.BeginWireSend(ctx, "responses", []byte(attempt.RequestJSON)))
				require.NoError(t, o.observeSuccessfulTerminal(raw, false))
				o.recordBilling(12, nil)
			}
			require.NoError(t, o.FinishObserved(ctx, raw, sent, false))
			var step model.TeamModelStep
			require.NoError(t, s.DB.First(&step, "id = ?", attempt.ID).Error)
			if sent {
				require.NotNil(t, step.RelayDurationMS)
				assert.GreaterOrEqual(t, *step.RelayDurationMS, int64(0))
			} else {
				assert.Nil(t, step.RelayDurationMS)
			}
			before := step.RelayDurationMS
			// A later public ledger reconciliation has no original monotonic clock.
			require.NoError(t, s.Finish(ctx, *attempt, raw, sent, sent, step.ActualQuota))
			require.NoError(t, s.DB.First(&step, "id = ?", attempt.ID).Error)
			assert.Equal(t, before, step.RelayDurationMS)
			encoded, err := common.Marshal(dto.TeamUsageStep{RelayDurationMS: step.RelayDurationMS})
			require.NoError(t, err)
			if !sent {
				assert.Contains(t, string(encoded), `"relay_duration_ms":null`)
			}
		})
	}
}

func TestTeamUsageExpertFailureAndReworkRemainSeparate(t *testing.T) {
	s, run, owner, f := teamUsageFixture(t)
	observer := &TeamPlannerRelay{}
	observer.observeTeamUsageEnvelope([]byte(`{"usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120,"input_tokens_details":{"cached_tokens":30,"cached_creation_tokens":0}}}`), "provider_usage_envelope")
	measurement := observer.UsageDocument()
	require.NotNil(t, measurement)
	var firstTask string
	for _, tc := range []struct {
		id, role, state string
		quota           int64
	}{
		{"work", model.TeamRoleMainProgram, "failed", 10},
		{"rework", model.TeamRoleMainProgram, "completed", 20},
		{"expert", model.TeamRoleTechnicalExpert, "completed", 30},
		{"expert_unknown", model.TeamRoleTechnicalExpert, "unknown", 4},
	} {
		step := seedUsageStep(t, s, run, tc.id, tc.state, 150, tc.quota)
		require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", step.TaskID).Update("role_key", tc.role).Error)
		if tc.id == "work" {
			firstTask = step.TaskID
		}
		updates := map[string]any{"usage_json": measurement, "sent_at": 150, "relay_duration_ms": 1200, "billing_confirmed": tc.state != "unknown"}
		if tc.id == "rework" {
			updates["task_id"] = firstTask
		}
		require.NoError(t, s.DB.Model(&step).Updates(updates).Error)
	}
	page, err := s.Page(context.Background(), owner.UserID, run.TeamID, f, "")
	require.NoError(t, err)
	require.Len(t, page.Steps, 4)
	steps := map[string]dto.TeamUsageStep{}
	for _, step := range page.Steps {
		steps[step.ID] = step
		require.NotNil(t, step.Usage)
		assert.Equal(t, usageInt(100), step.Usage.Tokens.Input)
		assert.Equal(t, usageInt(20), step.Usage.Tokens.Output)
		assert.Equal(t, usageInt(30), step.Usage.Tokens.CacheRead)
		assert.Equal(t, usageInt(0), step.Usage.Tokens.CacheWrite)
		assert.Equal(t, usageInt(1200), step.RelayDurationMS)
		assert.Equal(t, "source-model", step.Model)
	}
	assert.Equal(t, steps["work"].TaskID, steps["rework"].TaskID)
	assert.Equal(t, "failed", steps["work"].State)
	assert.Equal(t, "expert_help", steps["expert"].Purpose)
	assert.Equal(t, "unsettled", steps["expert_unknown"].Settlement)
	summary, err := s.Summary(context.Background(), owner.UserID, run.TeamID, f)
	require.NoError(t, err)
	assert.Equal(t, 4, summary.Totals.ModelAttempts)
	assert.Equal(t, 3, summary.Totals.LogicalTasks)
	assert.EqualValues(t, 64, summary.Totals.RecordedQuota)
	assert.EqualValues(t, 400, summary.Totals.Tokens.Input.Value)
	assert.EqualValues(t, 80, summary.Totals.Tokens.Output.Value)
	assert.EqualValues(t, 120, summary.Totals.Tokens.CacheRead.Value)
}
