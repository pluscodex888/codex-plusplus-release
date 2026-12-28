package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func lifetimeContext(t *testing.T) func(*dto.TeamContextEnvelope) {
	t.Helper()
	return func(e *dto.TeamContextEnvelope) {
		var caps map[string]any
		require.NoError(t, common.Unmarshal(e.ToolsCapabilities, &caps))
		caps["role_lifetime"] = map[string]string{"schema": "team-role-lifetime/v1"}
		var err error
		e.ToolsCapabilities, err = common.Marshal(caps)
		require.NoError(t, err)
		e.CapabilitiesDigest, err = TeamJSONDigest(e.ToolsCapabilities)
		require.NoError(t, err)
	}
}

func refreezeLifetimeInput(p *VerifiedRoleBundle) TeamRoleBundleInput {
	b := p.Bundle
	return TeamRoleBundleInput{Run: p.Run, Task: p.Task, ActivityKind: b.ActivityKind, AcceptanceIDs: b.AcceptanceIDs, Inputs: b.Inputs, NextAction: b.Responsibility.NextAction, PendingOperations: b.PendingOperations, QuoteRef: b.QuoteRef, Deadline: b.Deadline, ReviewTargets: b.ReviewTargets}
}

func TestTeamRoleLifetimeFrozenPolicySurvivesRolloutAndRejectsChangedInputs(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy", true: "negotiated"}[enabled], func(t *testing.T) {
			t.Setenv("TEAM_ROLE_LIFETIME_ENABLED", map[bool]string{false: "false", true: "true"}[enabled])
			s, owner, task, _, _ := newDispatchGrantReplayFixture(t, dispatchGrantReplayOptions{Context: lifetimeContext(t)})
			p, err := s.ReadRoleBundle(t.Context(), owner, task.RunID, task.ID)
			require.NoError(t, err)
			t.Setenv("TEAM_ROLE_LIFETIME_ENABLED", map[bool]string{false: "true", true: "false"}[enabled])
			input := refreezeLifetimeInput(p)
			replayed, err := s.FreezeRoleBundle(t.Context(), owner, input)
			require.NoError(t, err)
			assert.Equal(t, p.Bundle, *replayed)
			if enabled {
				require.NotNil(t, replayed.ExecutionLifetime)
			} else {
				assert.Nil(t, replayed.ExecutionLifetime)
				body, err := common.Marshal(replayed)
				require.NoError(t, err)
				assert.NotContains(t, string(body), "execution_lifetime")
			}
			input.Deadline++
			_, err = s.FreezeRoleBundle(t.Context(), owner, input)
			require.Error(t, err, "a flag transition must not bypass actual input validation")
		})
	}
}

func TestTeamRoleLifetimeNegotiationAndStoredTamperingFailClosed(t *testing.T) {
	for _, change := range []string{"unsupported", "missing", "extended", "invalid_schema"} {
		t.Run(change, func(t *testing.T) {
			t.Setenv("TEAM_ROLE_LIFETIME_ENABLED", "true")
			options := []dispatchGrantReplayOptions{{Context: lifetimeContext(t)}}
			if change == "unsupported" {
				t.Setenv("TEAM_ROLE_LIFETIME_ENABLED", "false")
				options = nil
			}
			s, owner, task, _, _ := newDispatchGrantReplayFixture(t, options...)
			p, err := s.ReadRoleBundle(t.Context(), owner, task.RunID, task.ID)
			require.NoError(t, err)
			if change == "unsupported" {
				// The next genuine assignment must negotiate before any grant or reservation.
				require.NoError(t, s.DB.Delete(&model.TeamRoleBundleRecord{}, "id = ?", p.Record.ID).Error)
				t.Setenv("TEAM_ROLE_LIFETIME_ENABLED", "true")
				_, err = s.FreezeRoleBundle(t.Context(), owner, refreezeLifetimeInput(p))
				requireTeamContextError(t, err, "team_role_lifetime_unsupported")
			} else {
				// Frozen content tampering without the original digest cannot mint authority.
				require.NotNil(t, p.Bundle.ExecutionLifetime)
				if change == "missing" {
					p.Bundle.ExecutionLifetime = nil
				}
				if change == "extended" {
					p.Bundle.ExecutionLifetime.HardDeadlineAt++
				}
				if change == "invalid_schema" {
					p.Bundle.ExecutionLifetime.Schema = "future/v2"
				}
				body, e := common.Marshal(p.Bundle)
				require.NoError(t, e)
				require.NoError(t, s.DB.Model(&model.TeamRoleBundleRecord{}).Where("id = ?", p.Record.ID).Update("content", model.TeamDocument(body)).Error)
				_, err = s.ReadRoleBundle(t.Context(), owner, task.RunID, task.ID)
				require.Error(t, err)
			}
			var grants, steps int64
			require.NoError(t, s.DB.Model(&model.TeamGrant{}).Count(&grants).Error)
			require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Count(&steps).Error)
			assert.Zero(t, grants)
			assert.Zero(t, steps)
		})
	}
}

func TestTeamRoleLifetimeGrantReplayRenewAndExpiredSQLiteRecovery(t *testing.T) {
	t.Setenv("TEAM_ROLE_LIFETIME_ENABLED", "true")
	deadline := time.Now().Unix() + 3
	s, owner, task, admission, token := newDispatchGrantReplayFixture(t, dispatchGrantReplayOptions{Context: lifetimeContext(t), Deadline: deadline})
	binding := dispatchGrantRecoveryBinding(t, s, owner, task, admission)
	grant, err := s.IssueGrantWithDispatchToken(t.Context(), owner, task.RunID, task.ID, "client1", admission.ID, token)
	require.NoError(t, err)
	require.NotNil(t, grant.ExecutionLifetime)
	assert.Equal(t, deadline, grant.ExpiresAt)
	assert.Equal(t, deadline, grant.ExecutionLifetime.HardDeadlineAt)
	assert.Positive(t, grant.ServerNow)
	t.Setenv("TEAM_ROLE_LIFETIME_ENABLED", "false")
	renewed, err := s.RenewGrant(t.Context(), owner, task.RunID, grant.GrantID, token, "client1")
	require.NoError(t, err)
	assert.Equal(t, grant.ExecutionLifetime, renewed.ExecutionLifetime)
	assert.Equal(t, deadline, renewed.ExpiresAt)
	restarted := TeamRunService{DB: s.DB.Session(&gorm.Session{NewDB: true})}
	replayed, err := restarted.ReplayDispatchGrant(t.Context(), owner, task.RunID, task.ID, "client1", admission.ID, token)
	require.NoError(t, err)
	assert.Equal(t, grant.ExecutionLifetime, replayed.ExecutionLifetime)
	assert.Equal(t, grant.GrantID, replayed.GrantID)
	assert.Equal(t, deadline, replayed.ExpiresAt)
	assert.GreaterOrEqual(t, replayed.ServerNow, grant.ServerNow)
	// Exercise the real wall deadline; the wait is bounded independently of any lease renewal.
	wait, cancel := context.WithDeadline(t.Context(), time.Unix(deadline, 0))
	defer cancel()
	<-wait.Done()
	before := dispatchGrantRecoveryState(t, s, task.RunID)
	_, err = restarted.RenewGrant(t.Context(), owner, task.RunID, grant.GrantID, token, "client1")
	require.Error(t, err)
	_, err = restarted.ReplayDispatchGrant(t.Context(), owner, task.RunID, task.ID, "client1", admission.ID, token)
	require.Error(t, err)
	descriptor, err := restarted.RecoverDispatchGrant(t.Context(), owner, task.RunID, task.ID, "client1", admission.ID, token, binding)
	require.NoError(t, err)
	assert.False(t, descriptor.ExecutionAuthorized)
	assert.Equal(t, grant.ExecutionLifetime, descriptor.ExecutionLifetime)
	assert.GreaterOrEqual(t, descriptor.ServerNow, deadline)
	assert.Equal(t, before, dispatchGrantRecoveryState(t, s, task.RunID), "read-only recovery must not allocate or extend work")
	_, err = restarted.AdmitToolOperation(t.Context(), owner, grant.GrantID, token, "client1", "late-tool", "exec", []byte(`{"cmd":"must not execute"}`))
	require.Error(t, err)
	assert.Equal(t, before, dispatchGrantRecoveryState(t, s, task.RunID))
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", task.RunID).Update("state", "paused").Error)
	pausedBefore := dispatchGrantRecoveryState(t, s, task.RunID)
	paused, err := restarted.RecoverDispatchGrant(t.Context(), owner, task.RunID, task.ID, "client1", admission.ID, token, binding)
	require.NoError(t, err)
	assert.False(t, paused.ExecutionAuthorized)
	assert.Equal(t, grant.ExecutionLifetime, paused.ExecutionLifetime)
	assert.Equal(t, pausedBefore, dispatchGrantRecoveryState(t, s, task.RunID))
}

func TestTeamRoleLifetimeImageLateTerminalRetainsOriginalCostWithoutDelivering(t *testing.T) {
	t.Setenv("TEAM_ROLE_LIFETIME_ENABLED", "true")
	deadline := time.Now().Unix() + 3
	s, owner, meta := imageQuoteDigestGrantFixture(t, dispatchGrantReplayOptions{Context: lifetimeContext(t), Deadline: deadline})
	a, err := s.AuthorizeRoleRelay(t.Context(), owner, meta, []byte(`{"model":"gpt-image-1.5","prompt":"A blue icon","n":1}`))
	require.NoError(t, err)
	var request dto.ImageRequest
	require.NoError(t, common.Unmarshal(a.Request, &request))
	o := &TeamRoleRelay{Service: s, Authorization: a}
	info := &relaycommon.RelayInfo{UserId: owner.UserID, AnswerUserID: owner.AnswerUserID, OriginModelName: a.Task.Model, ReasoningEffort: a.Task.ReasoningEffort, Request: &request, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
	_, err = o.Reserve(t.Context(), info)
	require.NoError(t, err)
	require.NoError(t, o.BeginWireSend(t.Context(), "images", a.Request))
	ctx, done := RegisterTeamAuthorizedRoleRelayRequest(t.Context(), o)
	defer done()
	<-ctx.Done()
	assert.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
	o.Billing.BillingStarted()
	require.NoError(t, o.Finish(t.Context()))
	o.ObserveResponse([]byte(`{"data":[{"b64_json":"aW1hZ2UtYnl0ZXM="}]}`))
	o.Billing.recordBilling(500, nil)
	require.NoError(t, o.Finish(t.Context()))
	var step model.TeamModelStep
	require.NoError(t, s.DB.First(&step, "id = ?", o.Step.ID).Error)
	assert.Equal(t, "discarded", step.State)
	assert.EqualValues(t, 500, step.ActualQuota)
	assert.NotEmpty(t, step.ResponseDigest)
	assert.NotEmpty(t, step.StoredResponseDigest)
	assert.NotContains(t, string(step.ResponseJSON), "aW1hZ2UtYnl0ZXM=")
	var artifacts int64
	require.NoError(t, s.DB.Model(&model.TeamImageArtifact{}).Where("step_id = ?", step.ID).Count(&artifacts).Error)
	assert.Zero(t, artifacts)
	_, err = o.Reserve(t.Context(), info)
	requireTeamContextError(t, err, "team_role_lifetime_expired")
}

func TestTeamRoleLifetimeTerminalObservationOrdersLateBillingAndOriginalReconciliation(t *testing.T) {
	for _, onTime := range []bool{false, true} {
		t.Run(map[bool]string{false: "late_original", true: "on_time_terminal_late_billing"}[onTime], func(t *testing.T) {
			t.Setenv("TEAM_ROLE_LIFETIME_ENABLED", "true")
			deadline := time.Now().Unix() + 3
			o, info := roleRelayFixture(t, dispatchGrantReplayOptions{Context: lifetimeContext(t), Deadline: deadline})
			_, err := o.Reserve(t.Context(), info)
			require.NoError(t, err)
			require.NoError(t, o.BeginWireSend(t.Context(), "responses", o.Authorization.Request))
			ctx, done := RegisterTeamAuthorizedRoleRelayRequest(t.Context(), o)
			defer done()
			terminal := []byte(`{"status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}`)
			if onTime {
				o.ObserveResponse(terminal)
			}
			<-ctx.Done()
			assert.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
			if !onTime {
				o.Billing.BillingStarted()
				require.NoError(t, o.Finish(t.Context()))
				var unknown model.TeamModelStep
				require.NoError(t, o.Service.DB.First(&unknown, "id = ?", o.Step.ID).Error)
				assert.Equal(t, "unknown", unknown.State)
				assert.Positive(t, unknown.ReservedQuota, "cancellation is not a confirmed refund")
			}
			o.ObserveResponse(terminal)
			o.Billing.recordBilling(125, nil)
			require.NoError(t, o.Finish(t.Context()))
			require.NoError(t, o.Finish(t.Context()))
			var step model.TeamModelStep
			require.NoError(t, o.Service.DB.First(&step, "id = ?", o.Step.ID).Error)
			assert.Equal(t, map[bool]string{false: "discarded", true: "completed"}[onTime], step.State)
			assert.EqualValues(t, 125, step.ActualQuota)
			assert.JSONEq(t, string(terminal), string(step.ResponseJSON))
			assert.Zero(t, step.ReservedQuota)
			_, err = o.Reserve(t.Context(), info)
			requireTeamContextError(t, err, "team_role_lifetime_expired")
			requireTeamContextError(t, o.BeginWireSend(t.Context(), "responses", o.Authorization.Request), "team_role_lifetime_expired")
			var count int64
			require.NoError(t, o.Service.DB.Model(&model.TeamModelStep{}).Count(&count).Error)
			assert.EqualValues(t, 1, count)
		})
	}
}
