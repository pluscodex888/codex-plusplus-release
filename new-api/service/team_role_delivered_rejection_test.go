package service

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func newPreparedDeliveredRejectionFixture(t *testing.T) (completedResponseFixture, model.TeamGrant, model.TeamRoleTransportRecoveryLease) {
	t.Helper()
	f := newDeliveredRejectionFixture(t)
	prepared, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	agePreparedDeliveredRejection(t, &f, prepared)
	var grant model.TeamGrant
	var lease model.TeamRoleTransportRecoveryLease
	require.NoError(t, f.s.DB.First(&grant, "id = ?", prepared.GrantID).Error)
	require.NoError(t, f.s.DB.First(&lease, "grant_id = ?", prepared.GrantID).Error)
	return f, grant, lease
}

func agePreparedDeliveredRejection(t *testing.T, f *completedResponseFixture, prepared *dto.TeamExecutionGrant) {
	t.Helper()
	// Synthetic fixtures only. A saved-state test uses the real expired deadline.
	deadline := time.Now().Unix() - 2
	require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", prepared.GrantID).Update("expires_at", deadline).Error)
	require.NoError(t, f.s.DB.Model(&model.TeamRoleTransportRecoveryLease{}).Where("grant_id = ?", prepared.GrantID).Update("deadline", deadline).Error)
	var run model.TeamRun
	require.NoError(t, f.s.DB.First(&run, "id = ?", f.a.RunID).Error)
	f.a.PreparedPredecessor = &TeamRolePreparedContinuationPredecessor{GrantID: prepared.GrantID, PermitDigest: f.a.PermitDigest, Deadline: deadline, EventSequence: run.EventSequence}
	f.a.PermitDigest = TeamBytesDigest([]byte(common.GetUUID()))
	f.a.ClosureEvidenceDigest = TeamBytesDigest([]byte(common.GetUUID()))
	f.r.ResumeGrantID, f.r.ResumeGrantToken = prepared.GrantID, f.token
	f.token = TeamBytesDigest([]byte(common.GetUUID()))
	f.quote.ID = common.GetUUID()
}

func TestTeamRoleDeliveredRejectionPreparedSuccessorPreservesHistory(t *testing.T) {
	f, oldGrant, oldLease := newPreparedDeliveredRejectionFixture(t)
	var start model.TeamRun
	require.NoError(t, f.s.DB.First(&start, "id = ?", f.a.RunID).Error)
	prepared, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	require.NotEqual(t, oldGrant.ID, prepared.GrantID)
	require.Equal(t, oldGrant.ID, prepared.TransportRecovery.PredecessorGrantID)
	require.Equal(t, start.EventSequence, prepared.TransportRecovery.PredecessorEventSequence)
	again, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	require.Equal(t, prepared.GrantID, again.GrantID)
	require.Equal(t, prepared.TransportRecovery, again.TransportRecovery)
	otherToken := TeamBytesDigest([]byte(common.GetUUID()))
	_, err = f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, otherToken, f.quote)
	require.Error(t, err) // The same predecessor cannot fork into a new intent.
	f.r.Phase, f.r.ActivationNonce = "activate", prepared.TransportRecovery.ActivationNonce
	f.r.ResumeTurnID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	f.r.ResumeProposalDigest, f.r.ResumeInputDigest = strings.Repeat("e", 64), strings.Repeat("f", 64)
	raw := []byte(`{"model":"gemini-3.1-pro","input":[{"type":"function_call","call_id":"call_denied","name":"exec","arguments":"{}"},{"type":"function_call_output","call_id":"call_denied","output":"real local denial"}],"tools":[{"type":"function","name":"exec","parameters":{"type":"object"}}]}`)
	canonical, err := TeamJSONDigest(raw)
	require.NoError(t, err)
	f.r.ResumeRequestKey, f.r.NewClientCanonicalDigest = "unforwarded-key-preserved", canonical
	active, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	again, err = f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	require.Equal(t, active.GrantID, again.GrantID)
	f.r.ResumeProposalDigest = strings.Repeat("b", 64)
	_, err = f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.Error(t, err)
	var grant model.TeamGrant
	var lease model.TeamRoleTransportRecoveryLease
	var root model.TeamRoleTransportRecovery
	var step model.TeamModelStep
	var run model.TeamRun
	require.NoError(t, f.s.DB.First(&grant, "id = ?", oldGrant.ID).Error)
	require.NoError(t, f.s.DB.First(&lease, "id = ?", oldLease.ID).Error)
	require.NoError(t, f.s.DB.First(&root, "id = ?", f.root.ID).Error)
	require.NoError(t, f.s.DB.First(&step, "id = ?", f.step.ID).Error)
	require.NoError(t, f.s.DB.First(&run, "id = ?", f.a.RunID).Error)
	require.Equal(t, oldGrant, grant)
	require.Equal(t, oldLease, lease)
	require.Equal(t, f.root, root)
	require.Equal(t, f.step, step)
	require.Equal(t, start.EventSequence+2, run.EventSequence)
	require.Equal(t, start.StartedModelSteps, run.StartedModelSteps)
	require.Equal(t, start.SettledQuota, run.SettledQuota)
	require.Zero(t, run.ReservedQuota)
	f.r.ResumeProposalDigest = strings.Repeat("e", 64)
	metadata := f.meta
	metadata.GrantID, metadata.GrantToken, metadata.ModelStepIdempotencyKey = active.GrantID, f.token, f.r.ResumeRequestKey
	wrong := metadata
	wrong.ModelStepIdempotencyKey = f.root.NewRequestKey
	_, err = f.s.AuthorizeRoleRelay(t.Context(), f.owner, wrong, raw)
	require.Error(t, err)
	_, err = f.s.AuthorizeRoleRelay(t.Context(), f.owner, metadata, []byte(strings.ReplaceAll(string(raw), "real local denial", "changed denial")))
	require.Error(t, err)
	authorization, err := f.s.AuthorizeRoleRelay(t.Context(), f.owner, metadata, raw)
	require.NoError(t, err)
	next := TeamRoleRelay{Service: f.s, Authorization: authorization}
	_, err = next.Reserve(t.Context(), f.info)
	require.NoError(t, err)
	require.NotEqual(t, f.step.ID, next.Step.ID)
	require.NoError(t, f.s.DB.First(&run, "id = ?", f.a.RunID).Error)
	require.Equal(t, start.StartedModelSteps+1, run.StartedModelSteps)
	require.Equal(t, start.SettledQuota, run.SettledQuota)
	var nextTask model.TeamTask
	require.NoError(t, f.s.DB.First(&nextTask, "id = ?", f.a.TaskID).Error)
	require.Equal(t, f.root.TaskStartedModelSteps+2, nextTask.StartedModelSteps)
	_, err = f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.Error(t, err) // An actual new reserved request cannot re-enter recovery.
}

func TestTeamRoleDeliveredRejectionPreparedSuccessorRetainsEntireChain(t *testing.T) {
	f, _, first := newPreparedDeliveredRejectionFixture(t)
	second, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	agePreparedDeliveredRejection(t, &f, second)
	third, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	require.Equal(t, second.GrantID, third.TransportRecovery.PredecessorGrantID)
	require.Equal(t, *f.a.DeliveredRejection, *third.TransportRecovery.DeliveredRejection)
	// Even a later continuation cannot skip an earlier activated/changed lease.
	require.NoError(t, f.s.DB.Model(&model.TeamRoleTransportRecoveryLease{}).Where("id = ?", first.ID).Update("activated_at", time.Now().Unix()).Error)
	_, err = f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.Error(t, err)
}

func TestTeamRoleDeliveredRejectionPreparedSuccessorRejectsUnprovenResume(t *testing.T) {
	cases := []struct {
		name   string
		change func(*completedResponseFixture, model.TeamGrant, model.TeamRoleTransportRecoveryLease)
	}{
		{"missing explicit predecessor", func(f *completedResponseFixture, _ model.TeamGrant, _ model.TeamRoleTransportRecoveryLease) {
			f.a.PreparedPredecessor = nil
		}},
		{"wrong predecessor grant", func(f *completedResponseFixture, _ model.TeamGrant, _ model.TeamRoleTransportRecoveryLease) {
			f.a.PreparedPredecessor.GrantID = common.GetUUID()
		}},
		{"wrong predecessor permit", func(f *completedResponseFixture, _ model.TeamGrant, _ model.TeamRoleTransportRecoveryLease) {
			f.a.PreparedPredecessor.PermitDigest = strings.Repeat("1", 64)
		}},
		{"same consumed permit", func(f *completedResponseFixture, _ model.TeamGrant, _ model.TeamRoleTransportRecoveryLease) {
			f.a.PermitDigest = f.a.PreparedPredecessor.PermitDigest
		}},
		{"wrong predecessor deadline", func(f *completedResponseFixture, _ model.TeamGrant, _ model.TeamRoleTransportRecoveryLease) {
			f.a.PreparedPredecessor.Deadline--
		}},
		{"unexpired predecessor", func(f *completedResponseFixture, _ model.TeamGrant, _ model.TeamRoleTransportRecoveryLease) {
			f.a.PreparedPredecessor.Deadline = time.Now().Unix() + 30
		}},
		{"wrong prepared event", func(f *completedResponseFixture, _ model.TeamGrant, _ model.TeamRoleTransportRecoveryLease) {
			f.a.PreparedPredecessor.EventSequence++
		}},
		{"wrong protected token", func(f *completedResponseFixture, _ model.TeamGrant, _ model.TeamRoleTransportRecoveryLease) {
			f.r.ResumeGrantToken = strings.Repeat("9", 64)
		}},
		{"changed original denial", func(f *completedResponseFixture, _ model.TeamGrant, _ model.TeamRoleTransportRecoveryLease) {
			f.a.DeliveredRejection.RejectionOutputSHA256 = strings.Repeat("9", 64)
		}},
		{"old grant already active", func(f *completedResponseFixture, g model.TeamGrant, _ model.TeamRoleTransportRecoveryLease) {
			require.NoError(t, f.s.DB.Model(&g).Update("state", "active").Error)
		}},
		{"old lease already active", func(f *completedResponseFixture, _ model.TeamGrant, l model.TeamRoleTransportRecoveryLease) {
			require.NoError(t, f.s.DB.Model(&l).Update("state", "active").Error)
		}},
		{"lease already activated", func(f *completedResponseFixture, _ model.TeamGrant, l model.TeamRoleTransportRecoveryLease) {
			require.NoError(t, f.s.DB.Model(&l).Update("activated_at", time.Now().Unix()).Error)
		}},
		{"canonical already bound", func(f *completedResponseFixture, _ model.TeamGrant, l model.TeamRoleTransportRecoveryLease) {
			require.NoError(t, f.s.DB.Model(&l).Update("new_client_canonical_digest", strings.Repeat("9", 64)).Error)
		}},
		{"new pending reservation", func(f *completedResponseFixture, _ model.TeamGrant, _ model.TeamRoleTransportRecoveryLease) {
			require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.a.RunID).Update("reserved_quota", 500).Error)
		}},
		{"new started step", func(f *completedResponseFixture, _ model.TeamGrant, _ model.TeamRoleTransportRecoveryLease) {
			require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.a.RunID).Update("started_model_steps", f.root.RunStartedModelSteps+2).Error)
		}},
		{"unknown model request", func(f *completedResponseFixture, g model.TeamGrant, _ model.TeamRoleTransportRecoveryLease) {
			require.NoError(t, f.s.DB.Create(&model.TeamModelStep{ID: common.GetUUID(), RunID: f.a.RunID, TaskID: f.a.TaskID, GrantID: g.ID, State: "unknown", IdempotencyKey: "unknown-new-key"}).Error)
		}},
		{"pending tool operation", func(f *completedResponseFixture, g model.TeamGrant, _ model.TeamRoleTransportRecoveryLease) {
			require.NoError(t, f.s.DB.Create(&model.TeamToolOperation{ID: common.GetUUID(), RunID: f.a.RunID, TaskID: f.a.TaskID, GrantID: g.ID, State: "admitted"}).Error)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, g, l := newPreparedDeliveredRejectionFixture(t)
			var before int64
			require.NoError(t, f.s.DB.Model(&model.TeamRoleTransportRecoveryLease{}).Count(&before).Error)
			c.change(&f, g, l)
			_, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
			require.Error(t, err)
			var after int64
			require.NoError(t, f.s.DB.Model(&model.TeamRoleTransportRecoveryLease{}).Count(&after).Error)
			require.Equal(t, before, after)
		})
	}
}

func newDeliveredRejectionFixture(t *testing.T) completedResponseFixture {
	t.Helper()
	f := newCompletedResponseFixture(t)
	p, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	f.r.Phase, f.r.ActivationNonce = "activate", p.TransportRecovery.ActivationNonce
	f.r.DeliveryTurnID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	f.r.DeliveryProposalDigest, f.r.DeliveryInputDigest = strings.Repeat("c", 64), strings.Repeat("d", 64)
	active, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	// Only this synthetic fixture is aged; no preserved/original state is edited.
	deadline := time.Now().Unix() - 1
	require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", active.GrantID).Update("expires_at", deadline).Error)
	require.NoError(t, f.s.DB.Model(&model.TeamRoleTransportRecoveryLease{}).Where("grant_id = ?", active.GrantID).Update("deadline", deadline).Error)
	d := dto.TeamRoleDeliveredRejectionBinding{Schema: dto.TeamRoleDeliveredRejectionBindingSchema, PredecessorEventSequence: f.a.SourceEventSequence + 2, DeliveryTurnID: f.r.DeliveryTurnID, DeliveryProposalDigest: f.r.DeliveryProposalDigest, DeliveryInputDigest: f.r.DeliveryInputDigest, ToolCallID: "call_denied", ToolName: "team_verify_task_files", ArgumentsSHA256: strings.Repeat("a", 64), RejectionOutputSHA256: strings.Repeat("b", 64), EvidenceDigest: strings.Repeat("c", 64)}
	f.a.Schema = "team-role-delivered-rejection-authorization/v1"
	f.a.DeliveredRejection = &d
	f.a.PredecessorGrantID, f.a.PredecessorPermitDigest, f.a.PredecessorDeadline = active.GrantID, f.a.PermitDigest, deadline
	f.a.PermitDigest, f.a.ClosureEvidenceDigest = strings.Repeat("d", 64), strings.Repeat("e", 64)
	f.r = dto.TeamRoleCompletedResponseRequest{Schema: dto.TeamRoleDeliveredRejectionRecoverySchema, Phase: "prepare", RecoveryKey: f.a.RecoveryID, CompletedResponse: f.a.CompletedResponse, ClientAttemptID: f.a.ClientAttemptID, NativeThreadID: f.a.NativeThreadID, RunVersion: f.a.RunVersion, WorkerEpoch: f.a.WorkerEpoch, TaskRevision: f.a.TaskRevision, ResumeGrantID: active.GrantID, ResumeGrantToken: f.token, DeliveredRejection: &d}
	f.token = strings.Repeat("c1", 32)
	f.quote.ID = common.GetUUID()
	return f
}

func activateDeliveredRejection(t *testing.T, f *completedResponseFixture) *dto.TeamExecutionGrant {
	t.Helper()
	p, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	require.Equal(t, dto.TeamRoleDeliveredRejectionRecoverySchema, p.TransportRecovery.Schema)
	require.Empty(t, p.TransportRecovery.DeliveryTurnID)
	require.Empty(t, p.TransportRecovery.ResumeTurnID)
	f.r.Phase, f.r.ActivationNonce = "activate", p.TransportRecovery.ActivationNonce
	f.r.ResumeTurnID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	f.r.ResumeProposalDigest, f.r.ResumeInputDigest = strings.Repeat("e", 64), strings.Repeat("f", 64)
	f.r.ResumeRequestKey = "fresh-denial-correction"
	f.r.NewClientCanonicalDigest = strings.Repeat("a", 64)
	active, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	return active
}

func TestTeamRoleDeliveredRejectionSuccessorPreservesDeliveryAndBudget(t *testing.T) {
	f := newDeliveredRejectionFixture(t)
	var prior model.TeamRoleTransportRecoveryLease
	require.NoError(t, f.s.DB.Where("grant_id = ?", f.a.PredecessorGrantID).First(&prior).Error)
	active := activateDeliveredRejection(t, &f)
	require.Equal(t, *f.a.DeliveredRejection, *active.TransportRecovery.DeliveredRejection)
	require.Equal(t, f.r.ResumeTurnID, active.TransportRecovery.ResumeTurnID)
	require.Equal(t, f.r.ResumeRequestKey, active.TransportRecovery.ResumeRequestKey)
	require.Equal(t, f.root.NewRequestKey, active.TransportRecovery.NewRequestKey)
	again, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	require.Equal(t, active.GrantID, again.GrantID)
	var root model.TeamRoleTransportRecovery
	var oldLease model.TeamRoleTransportRecoveryLease
	var oldStep model.TeamModelStep
	var run model.TeamRun
	require.NoError(t, f.s.DB.First(&root, "id = ?", f.root.ID).Error)
	require.Equal(t, f.root, root)
	require.NoError(t, f.s.DB.First(&oldLease, "id = ?", prior.ID).Error)
	require.Equal(t, prior, oldLease)
	require.NoError(t, f.s.DB.First(&oldStep, "id = ?", f.step.ID).Error)
	require.Equal(t, f.step, oldStep)
	require.NoError(t, f.s.DB.First(&run, "id = ?", f.a.RunID).Error)
	require.Equal(t, f.a.SourceEventSequence+4, run.EventSequence)
	require.EqualValues(t, 500, run.SettledQuota)
	require.Equal(t, f.root.RunStartedModelSteps+1, run.StartedModelSteps)
	require.Zero(t, run.ReservedQuota)
	_, _, _, err = validateTeamGrantModeTx(f.s.DB, f.owner, f.a.PredecessorGrantID, f.r.ResumeGrantToken, f.a.ClientInstanceID, true)
	require.Error(t, err)
	metadata := f.meta
	metadata.GrantID, metadata.GrantToken, metadata.ModelStepIdempotencyKey = active.GrantID, f.token, f.r.ResumeRequestKey
	raw := []byte(`{"model":"gemini-3.1-pro","input":[{"type":"function_call","call_id":"call_denied","name":"exec","arguments":"{}"},{"type":"function_call_output","call_id":"call_denied","output":"real local denial"}],"tools":[{"type":"function","name":"exec","parameters":{"type":"object"}}]}`)
	_, err = f.s.AuthorizeRoleRelay(t.Context(), f.owner, metadata, raw)
	require.Error(t, err) // Captured input cannot be replaced after activation.
	canonical, err := TeamJSONDigest(raw)
	require.NoError(t, err)
	// The synthetic activation was created with a placeholder digest. A separate
	// fixture binds the actual request, without mutating the activated lease.
	f = newDeliveredRejectionFixture(t)
	p, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	f.r.Phase, f.r.ActivationNonce = "activate", p.TransportRecovery.ActivationNonce
	f.r.ResumeTurnID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	f.r.ResumeProposalDigest, f.r.ResumeInputDigest = strings.Repeat("e", 64), strings.Repeat("f", 64)
	f.r.ResumeRequestKey, f.r.NewClientCanonicalDigest = "fresh-denial-correction", canonical
	active, err = f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	metadata = f.meta
	metadata.GrantID, metadata.GrantToken, metadata.ModelStepIdempotencyKey = active.GrantID, f.token, f.r.ResumeRequestKey
	wrongKey := metadata
	wrongKey.ModelStepIdempotencyKey = "different-first-key"
	_, err = f.s.AuthorizeRoleRelay(t.Context(), f.owner, wrongKey, raw)
	require.Error(t, err)
	a, err := f.s.AuthorizeRoleRelay(t.Context(), f.owner, metadata, raw)
	require.NoError(t, err)
	next := TeamRoleRelay{Service: f.s, Authorization: a}
	_, err = next.Reserve(t.Context(), f.info)
	require.NoError(t, err)
	require.NotEqual(t, f.step.ID, next.Step.ID)
	run = model.TeamRun{}
	require.NoError(t, f.s.DB.First(&run, "id = ?", f.a.RunID).Error)
	require.Equal(t, f.root.RunStartedModelSteps+2, run.StartedModelSteps)
	require.EqualValues(t, 500, run.SettledQuota)
	var nextTask model.TeamTask
	require.NoError(t, f.s.DB.First(&nextTask, "id = ?", f.a.TaskID).Error)
	require.Equal(t, f.root.TaskStartedModelSteps+2, nextTask.StartedModelSteps)
	_, err = f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.Error(t, err)
}

func TestTeamRoleDeliveredRejectionRejectsUnprovenContinuation(t *testing.T) {
	for _, name := range []string{"old_schema", "missing_proof", "wrong_event", "wrong_delivery_turn", "wrong_delivery_input", "wrong_delivery_proposal", "old_source_as_predecessor", "pending_model", "new_tool_operation", "old_window", "missing_capture", "old_completed_key", "old_delivery_turn", "changed_capture_reentry"} {
		t.Run(name, func(t *testing.T) {
			f := newDeliveredRejectionFixture(t)
			switch name {
			case "old_schema":
				f.a.Schema = "team-role-completed-response-authorization/v1"
			case "missing_proof":
				f.a.DeliveredRejection.EvidenceDigest = ""
			case "wrong_event":
				f.a.DeliveredRejection.PredecessorEventSequence = f.a.SourceEventSequence
			case "wrong_delivery_turn":
				f.a.DeliveredRejection.DeliveryTurnID = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
			case "wrong_delivery_input":
				f.a.DeliveredRejection.DeliveryInputDigest = strings.Repeat("0", 64)
			case "wrong_delivery_proposal":
				f.a.DeliveredRejection.DeliveryProposalDigest = strings.Repeat("0", 64)
			case "old_source_as_predecessor":
				f.a.PredecessorGrantID = f.a.CompletedResponse.SourceGrantID
				f.r.ResumeGrantID = f.a.PredecessorGrantID
			case "pending_model":
				require.NoError(t, f.s.DB.Create(&model.TeamModelStep{ID: common.GetUUID(), RunID: f.a.RunID, TaskID: f.a.TaskID, GrantID: f.a.PredecessorGrantID, State: "unknown", IdempotencyKey: "unknown-new-key"}).Error)
			case "new_tool_operation":
				require.NoError(t, f.s.DB.Create(&model.TeamToolOperation{ID: common.GetUUID(), RunID: f.a.RunID, TaskID: f.a.TaskID, GrantID: f.a.PredecessorGrantID, State: "admitted"}).Error)
			case "old_window":
				f.a.PermitDigest = f.a.PredecessorPermitDigest
			default:
				active := activateDeliveredRejection(t, &f)
				if name == "missing_capture" {
					f.r.ResumeInputDigest = ""
				}
				if name == "old_completed_key" {
					f.r.ResumeRequestKey = f.root.NewRequestKey
				}
				if name == "old_delivery_turn" {
					f.r.ResumeTurnID = f.a.DeliveredRejection.DeliveryTurnID
				}
				if name == "changed_capture_reentry" {
					f.r.ResumeProposalDigest = strings.Repeat("0", 64)
				}
				require.NotEmpty(t, active.GrantID)
			}
			_, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
			require.Error(t, err)
		})
	}
}
