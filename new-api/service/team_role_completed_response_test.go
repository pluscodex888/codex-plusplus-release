package service

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type completedResponseFixture struct {
	s        TeamRunService
	owner    TeamOwner
	a        TeamRoleCompletedResponseAuthorization
	r        dto.TeamRoleCompletedResponseRequest
	quote    model.TeamRoleQuote
	token    string
	root     model.TeamRoleTransportRecovery
	previous model.TeamGrant
	step     model.TeamModelStep
	meta     TeamRoleRelayMetadata
	info     *relaycommon.RelayInfo
}

func newCompletedResponseFixture(t *testing.T) completedResponseFixture {
	t.Helper()
	o, info := roleRelayFixture(t)
	s := o.Service
	require.NoError(t, s.DB.AutoMigrate(&model.TeamRoleTransportRecovery{}, &model.TeamRoleTransportRecoveryLease{}, &model.TeamRoleQuote{}, &model.TeamRoleSubmission{}))
	_, err := o.Reserve(t.Context(), info)
	require.NoError(t, err)
	require.NoError(t, o.BeginWireSend(t.Context(), "responses", o.Authorization.Request))
	o.ObserveResponse([]byte(`{"id":"saved-completed","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`))
	o.Billing.recordBilling(500, nil)
	require.NoError(t, o.Finish(t.Context()))
	var run model.TeamRun
	var task model.TeamTask
	var step model.TeamModelStep
	var previous model.TeamGrant
	var claim model.TeamRoleRelayAttempt
	require.NoError(t, s.DB.First(&run, "id = ?", o.Step.RunID).Error)
	require.NoError(t, s.DB.First(&task, "id = ?", o.Step.TaskID).Error)
	require.NoError(t, s.DB.First(&step, "id = ?", o.Step.ID).Error)
	require.NoError(t, s.DB.First(&previous, "id = ?", step.GrantID).Error)
	require.NoError(t, s.DB.First(&claim, "id = ?", step.ID).Error)
	require.Equal(t, "completed", step.State)
	// Synthetic predecessor state; never age or modify a saved/original DB.
	original := previous
	original.ID = common.GetUUID()
	original.TokenHash = TeamBytesDigest([]byte(strings.Repeat("a1", 32)))
	require.NoError(t, s.DB.Create(&original).Error)
	now := time.Now().Unix()
	root := model.TeamRoleTransportRecovery{ID: strings.Repeat("7", 64), RunID: run.ID, TaskID: task.ID, OwnerKey: run.OwnerKey, OriginalModelStepID: "reconciled-old-step", OriginalGrantID: original.ID, OriginalRequestKey: "failed-key", OriginalClaimID: "old-claim", ReceiptSequence: 1, EvidenceDigest: strings.Repeat("1", 64), PermitDigest: strings.Repeat("2", 64), ClientInstanceID: run.ClientInstanceID, ClientAttemptID: "original-attempt", NativeThreadID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", BundleDigest: o.Authorization.Bundle.Digest, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version, RunStartedModelSteps: run.StartedModelSteps - 1, TaskStartedModelSteps: task.StartedModelSteps - 1, GrantID: previous.ID, QuoteID: "original-quote", NewRequestKey: step.IdempotencyKey, NewClientCanonicalDigest: strings.Repeat("3", 64), ActivationNonce: "original-nonce", State: "active", FirstModelStepID: step.ID, FirstWireDigest: claim.WireDigest, Deadline: now - 1, CreatedAt: now - 400, ActivatedAt: now - 300}
	previous.TransportRecoveryID = root.ID
	previous.ExpiresAt = root.Deadline
	require.NoError(t, s.DB.Save(&previous).Error)
	require.NoError(t, s.DB.Create(&root).Error)
	b := dto.TeamRoleCompletedResponseBinding{Schema: dto.TeamRoleCompletedResponseBindingSchema, SourceGrantID: previous.ID, StepID: step.ID, RequestKey: step.IdempotencyKey, RequestDigest: step.RequestDigest, ResponseDigest: step.ResponseDigest, TransportSHA256: strings.Repeat("4", 64), DeliverySSESHA256: strings.Repeat("5", 64), EvidenceDigest: strings.Repeat("6", 64)}
	a := TeamRoleCompletedResponseAuthorization{Schema: "team-role-completed-response-authorization/v1", RecoveryID: root.ID, PermitDigest: strings.Repeat("8", 64), RunID: run.ID, TaskID: task.ID, ClientInstanceID: run.ClientInstanceID, ClientAttemptID: root.ClientAttemptID, NativeThreadID: root.NativeThreadID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version, IssuedAt: now, Deadline: now + 300, PredecessorGrantID: previous.ID, PredecessorPermitDigest: root.PermitDigest, PredecessorDeadline: root.Deadline, SourceEventSequence: run.EventSequence, CompletedResponse: b, CompletedClaimID: claim.ClaimID, CompletedWireDigest: claim.WireDigest, ClosureEvidenceDigest: strings.Repeat("9", 64)}
	r := dto.TeamRoleCompletedResponseRequest{Schema: dto.TeamRoleCompletedResponseRecoverySchema, Phase: "prepare", RecoveryKey: root.ID, CompletedResponse: b, ClientAttemptID: root.ClientAttemptID, NativeThreadID: root.NativeThreadID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version, ResumeGrantID: previous.ID, ResumeGrantToken: o.Authorization.Metadata.GrantToken}
	quote := model.TeamRoleQuote{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, OwnerKey: run.OwnerKey, Model: task.Model, ReasoningEffort: task.ReasoningEffort, InputSnapshotID: run.InputSnapshotID, ExpiresAt: a.Deadline, EstimatedQuota: 500, PriceDigest: strings.Repeat("a", 64)}
	return completedResponseFixture{s: s, owner: o.Authorization.Owner, a: a, r: r, quote: quote, token: strings.Repeat("b1", 32), root: root, previous: previous, step: step, meta: o.Authorization.Metadata, info: info}
}

func TestTeamRoleCompletedResponseSuccessorPreservesHistory(t *testing.T) {
	f := newCompletedResponseFixture(t)
	prepared, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	require.Equal(t, "prepared", prepared.TransportRecovery.State)
	require.Equal(t, dto.TeamRoleCompletedResponseRecoverySchema, prepared.TransportRecovery.Schema)
	require.Equal(t, f.a.CompletedResponse, *prepared.TransportRecovery.CompletedResponse)
	require.Equal(t, f.root.NewRequestKey, prepared.TransportRecovery.NewRequestKey)
	var run model.TeamRun
	require.NoError(t, f.s.DB.First(&run, "id = ?", f.a.RunID).Error)
	require.Equal(t, "running", run.State)
	require.Equal(t, f.a.SourceEventSequence+1, run.EventSequence)
	_, _, _, err = validateTeamGrantModeTx(f.s.DB, f.owner, prepared.GrantID, f.token, f.a.ClientInstanceID, true)
	require.Error(t, err)
	again, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	require.Equal(t, prepared.GrantID, again.GrantID)
	f.r.Phase = "activate"
	f.r.ActivationNonce = prepared.TransportRecovery.ActivationNonce
	f.r.DeliveryTurnID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	f.r.DeliveryProposalDigest = strings.Repeat("c", 64)
	f.r.DeliveryInputDigest = strings.Repeat("d", 64)
	active, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	require.Equal(t, "active", active.TransportRecovery.State)
	require.Equal(t, f.r.DeliveryTurnID, active.TransportRecovery.DeliveryTurnID)
	again, err = f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	require.Equal(t, active.GrantID, again.GrantID)
	bad := f.r
	bad.DeliveryTurnID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	_, err = f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, bad, f.token, f.quote)
	require.Error(t, err)
	_, _, _, err = validateTeamGrantModeTx(f.s.DB, f.owner, f.previous.ID, f.r.ResumeGrantToken, f.a.ClientInstanceID, true)
	require.Error(t, err)
	_, _, _, err = validateTeamGrantModeTx(f.s.DB, f.owner, active.GrantID, f.token, f.a.ClientInstanceID, true)
	require.NoError(t, err)
	var original model.TeamRoleTransportRecovery
	var oldGrant model.TeamGrant
	var oldStep model.TeamModelStep
	require.NoError(t, f.s.DB.First(&original, "id = ?", f.root.ID).Error)
	require.Equal(t, f.root, original)
	require.NoError(t, f.s.DB.First(&oldGrant, "id = ?", f.previous.ID).Error)
	require.Equal(t, f.previous, oldGrant)
	require.NoError(t, f.s.DB.First(&oldStep, "id = ?", f.step.ID).Error)
	require.Equal(t, f.step, oldStep)
	require.NoError(t, f.s.DB.First(&run, "id = ?", f.a.RunID).Error)
	require.Equal(t, f.a.SourceEventSequence+2, run.EventSequence)
	require.EqualValues(t, 500, run.SettledQuota)
	require.Zero(t, run.ReservedQuota)
	// Original model reservation remains unusable under the new grant.
	a := &TeamRoleRelayAuthorization{Metadata: TeamRoleRelayMetadata{GrantID: active.GrantID, ModelStepIdempotencyKey: f.root.NewRequestKey}, TransportRecovery: &original}
	err = f.s.DB.Transaction(func(tx *gorm.DB) error { return consumeTeamRoleTransportRecoveryTx(tx, a, "fresh-step") })
	require.Error(t, err)
	metadata := f.meta
	metadata.GrantID, metadata.GrantToken, metadata.ModelStepIdempotencyKey = active.GrantID, f.token, "new-tool-result-key"
	authorized, err := f.s.AuthorizeRoleRelay(t.Context(), f.owner, metadata, []byte(`{"model":"gemini-3.1-pro","input":[{"type":"function_call","call_id":"saved-call","name":"exec","arguments":"{}"},{"type":"function_call_output","call_id":"saved-call","output":"local synthetic result"}],"tools":[{"type":"function","name":"exec","parameters":{"type":"object"}}]}`))
	require.NoError(t, err)
	next := TeamRoleRelay{Service: f.s, Authorization: authorized}
	_, err = next.Reserve(t.Context(), f.info)
	require.NoError(t, err)
	require.NotEqual(t, f.step.ID, next.Step.ID)
	require.Equal(t, active.GrantID, next.Step.GrantID)
	require.NoError(t, f.s.DB.First(&run, "id = ?", f.a.RunID).Error)
	require.Equal(t, f.root.RunStartedModelSteps+2, run.StartedModelSteps)
	require.EqualValues(t, 500, run.SettledQuota)
	require.NoError(t, f.s.DB.First(&original, "id = ?", f.root.ID).Error)
	require.Equal(t, f.root, original)
	_, err = f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.Error(t, err) // The new pending request is not a replayable delivery checkpoint.
}

func TestTeamRoleCompletedResponseRejectsUnprovenSuccessor(t *testing.T) {
	for _, name := range []string{"old_schema", "missing_closure", "missing_evidence", "changed_delivery", "wrong_claim", "wrong_wire", "wrong_step", "wrong_request", "wrong_response", "old_permit", "future_predecessor", "wrong_predecessor_token", "wrong_run", "wrong_thread", "wrong_event", "paused_run", "unknown_step", "unconfirmed_billing", "reserved_cost", "pending_step", "delivered_tool", "extra_model", "changed_source_body", "used_nonce", "oversize_window"} {
		t.Run(name, func(t *testing.T) {
			f := newCompletedResponseFixture(t)
			switch name {
			case "old_schema":
				f.r.Schema = dto.TeamRoleTransportRecoverySchema
			case "missing_closure":
				f.a.ClosureEvidenceDigest = ""
			case "missing_evidence":
				f.a.CompletedResponse.EvidenceDigest = ""
				f.r.CompletedResponse = f.a.CompletedResponse
			case "changed_delivery":
				f.r.CompletedResponse.DeliverySSESHA256 = strings.Repeat("e", 64)
			case "wrong_claim":
				f.a.CompletedClaimID = "other-claim"
			case "wrong_wire":
				f.a.CompletedWireDigest = strings.Repeat("e", 64)
			case "wrong_step":
				f.a.CompletedResponse.StepID = "other-step"
				f.r.CompletedResponse = f.a.CompletedResponse
			case "wrong_request":
				f.a.CompletedResponse.RequestDigest = strings.Repeat("e", 64)
				f.r.CompletedResponse = f.a.CompletedResponse
			case "wrong_response":
				f.a.CompletedResponse.ResponseDigest = strings.Repeat("e", 64)
				f.r.CompletedResponse = f.a.CompletedResponse
			case "old_permit":
				f.a.PermitDigest = f.a.PredecessorPermitDigest
			case "future_predecessor":
				f.a.PredecessorDeadline = time.Now().Unix() + 1
			case "wrong_predecessor_token":
				f.r.ResumeGrantToken = strings.Repeat("ef", 32)
			case "wrong_run":
				f.a.RunID = "other-run"
			case "wrong_thread":
				f.a.NativeThreadID = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
				f.r.NativeThreadID = f.a.NativeThreadID
			case "wrong_event":
				f.a.SourceEventSequence++
			case "paused_run":
				require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.a.RunID).Update("state", "paused").Error)
			case "unknown_step":
				require.NoError(t, f.s.DB.Model(&model.TeamModelStep{}).Where("id = ?", f.step.ID).Update("state", "unknown").Error)
			case "unconfirmed_billing":
				require.NoError(t, f.s.DB.Model(&model.TeamModelStep{}).Where("id = ?", f.step.ID).Update("billing_confirmed", false).Error)
			case "reserved_cost":
				require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.a.RunID).Update("reserved_quota", 1).Error)
			case "pending_step":
				require.NoError(t, f.s.DB.Create(&model.TeamModelStep{ID: "pending", RunID: f.a.RunID, IdempotencyKey: "pending", State: "unknown"}).Error)
			case "delivered_tool":
				require.NoError(t, f.s.DB.Create(&model.TeamToolOperation{ID: "delivered", RunID: f.a.RunID, TaskID: f.a.TaskID, GrantID: f.previous.ID, OperationKey: "delivered", State: "completed"}).Error)
			case "extra_model":
				require.NoError(t, f.s.DB.Create(&model.TeamModelStep{ID: "extra", RunID: f.a.RunID, TaskID: f.a.TaskID, GrantID: f.previous.ID, IdempotencyKey: "extra", State: "failed"}).Error)
			case "changed_source_body":
				require.NoError(t, f.s.DB.Model(&model.TeamModelStep{}).Where("id = ?", f.step.ID).Update("response_json", `{"tampered":true}`).Error)
			case "used_nonce":
				f.r.ActivationNonce = "premature"
			case "oversize_window":
				f.a.Deadline = f.a.IssuedAt + 601
			}
			_, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
			require.Error(t, err)
			var n int64
			require.NoError(t, f.s.DB.Model(&model.TeamRoleTransportRecoveryLease{}).Count(&n).Error)
			require.Zero(t, n)
		})
	}
}

func newCompletedCorrectionFixture(t *testing.T) (completedResponseFixture, model.TeamRoleTransportRecoveryLease, model.TeamModelStep) {
	t.Helper()
	f, _, _ := newPreparedDeliveredRejectionFixture(t)
	prepared, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	raw := []byte(`{"model":"gemini-3.1-pro","input":[{"type":"function_call","call_id":"call_denied","name":"exec","arguments":"{}"},{"type":"function_call_output","call_id":"call_denied","output":"real local denial"}],"tools":[{"type":"function","name":"exec","parameters":{"type":"object"}}]}`)
	canonical, err := TeamJSONDigest(raw)
	require.NoError(t, err)
	f.r.Phase, f.r.ActivationNonce = "activate", prepared.TransportRecovery.ActivationNonce
	f.r.ResumeTurnID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	f.r.ResumeProposalDigest, f.r.ResumeInputDigest = strings.Repeat("e", 64), strings.Repeat("f", 64)
	f.r.ResumeRequestKey, f.r.NewClientCanonicalDigest = "correction-completed-key", canonical
	active, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	metadata := f.meta
	metadata.GrantID, metadata.GrantToken, metadata.ModelStepIdempotencyKey = active.GrantID, f.token, f.r.ResumeRequestKey
	authorized, err := f.s.AuthorizeRoleRelay(t.Context(), f.owner, metadata, raw)
	require.NoError(t, err)
	relay := TeamRoleRelay{Service: f.s, Authorization: authorized}
	_, err = relay.Reserve(t.Context(), f.info)
	require.NoError(t, err)
	require.NoError(t, relay.BeginWireSend(t.Context(), "responses", authorized.Request))
	relay.ObserveResponse([]byte(`{"id":"saved-correction","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`))
	relay.Billing.recordBilling(500, nil)
	require.NoError(t, relay.Finish(t.Context()))
	var step model.TeamModelStep
	var claim model.TeamRoleRelayAttempt
	var lease model.TeamRoleTransportRecoveryLease
	var grant model.TeamGrant
	var run model.TeamRun
	require.NoError(t, f.s.DB.First(&step, "id = ?", relay.Step.ID).Error)
	require.NoError(t, f.s.DB.First(&claim, "id = ?", relay.Step.ID).Error)
	require.NoError(t, f.s.DB.First(&lease, "grant_id = ?", active.GrantID).Error)
	require.NoError(t, f.s.DB.First(&grant, "id = ?", active.GrantID).Error)
	require.NoError(t, f.s.DB.First(&run, "id = ?", f.a.RunID).Error)
	// Only the synthetic fixture is aged; saved-source tests keep real deadlines.
	lease.Deadline, grant.ExpiresAt = time.Now().Unix()-1, time.Now().Unix()-1
	require.NoError(t, f.s.DB.Save(&lease).Error)
	require.NoError(t, f.s.DB.Save(&grant).Error)
	b := f.a.CompletedResponse
	b.SourceGrantID, b.StepID, b.RequestKey = grant.ID, step.ID, step.IdempotencyKey
	b.RequestDigest, b.ResponseDigest = step.RequestDigest, step.ResponseDigest
	f.a.Schema, f.a.DeliveredRejection, f.a.PreparedPredecessor = "team-role-completed-response-authorization/v1", nil, nil
	f.a.PredecessorGrantID, f.a.PredecessorDeadline, f.a.PredecessorPermitDigest = grant.ID, grant.ExpiresAt, lease.PermitDigest
	f.a.PermitDigest, f.a.ClosureEvidenceDigest = strings.Repeat("c", 64), strings.Repeat("d", 64)
	f.a.SourceEventSequence, f.a.CompletedResponse = run.EventSequence, b
	f.a.CompletedClaimID, f.a.CompletedWireDigest = claim.ClaimID, claim.WireDigest
	f.r = dto.TeamRoleCompletedResponseRequest{Schema: dto.TeamRoleCompletedResponseRecoverySchema, Phase: "prepare", RecoveryKey: f.root.ID, CompletedResponse: b, ClientAttemptID: f.root.ClientAttemptID, NativeThreadID: f.root.NativeThreadID, RunVersion: f.a.RunVersion, WorkerEpoch: f.a.WorkerEpoch, TaskRevision: f.a.TaskRevision, ResumeGrantID: grant.ID, ResumeGrantToken: f.token}
	f.token, f.quote.ID, f.previous = strings.Repeat("e1", 32), common.GetUUID(), grant
	return f, lease, step
}

func TestTeamRoleCompletedCorrectionDeliveryPreservesBothCompletedSteps(t *testing.T) {
	f, oldLease, source := newCompletedCorrectionFixture(t)
	var before model.TeamRun
	require.NoError(t, f.s.DB.First(&before, "id = ?", f.a.RunID).Error)
	prepared, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	require.Equal(t, f.root.NewRequestKey, prepared.TransportRecovery.NewRequestKey)
	require.Equal(t, source.IdempotencyKey, prepared.TransportRecovery.CompletedResponse.RequestKey)
	require.Nil(t, prepared.TransportRecovery.DeliveredRejection)
	again, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	require.Equal(t, prepared.GrantID, again.GrantID)
	f.r.Phase, f.r.ActivationNonce = "activate", prepared.TransportRecovery.ActivationNonce
	f.r.DeliveryTurnID = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	f.r.DeliveryProposalDigest, f.r.DeliveryInputDigest = strings.Repeat("a", 64), strings.Repeat("b", 64)
	active, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	again, err = f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.NoError(t, err)
	require.Equal(t, active.GrantID, again.GrantID)
	changed := f.r
	changed.DeliveryInputDigest = strings.Repeat("0", 64)
	_, err = f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, changed, f.token, f.quote)
	require.Error(t, err)
	var root model.TeamRoleTransportRecovery
	var prior model.TeamRoleTransportRecoveryLease
	var priorGrant model.TeamGrant
	var first, latest model.TeamModelStep
	var after model.TeamRun
	require.NoError(t, f.s.DB.First(&root, "id = ?", f.root.ID).Error)
	require.Equal(t, f.root, root)
	require.NoError(t, f.s.DB.First(&prior, "id = ?", oldLease.ID).Error)
	require.Equal(t, oldLease, prior)
	require.NoError(t, f.s.DB.First(&priorGrant, "id = ?", f.previous.ID).Error)
	require.Equal(t, f.previous, priorGrant)
	require.NoError(t, f.s.DB.First(&first, "id = ?", f.step.ID).Error)
	require.Equal(t, f.step, first)
	require.NoError(t, f.s.DB.First(&latest, "id = ?", source.ID).Error)
	require.Equal(t, source, latest)
	require.NoError(t, f.s.DB.First(&after, "id = ?", f.a.RunID).Error)
	require.Equal(t, before.EventSequence+2, after.EventSequence)
	require.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	require.Equal(t, before.SettledQuota, after.SettledQuota)
	require.Zero(t, after.ReservedQuota)
	raw := []byte(`{"model":"gemini-3.1-pro","input":[{"type":"function_call","call_id":"corrected_call","name":"exec","arguments":"{}"},{"type":"function_call_output","call_id":"corrected_call","output":"synthetic local result"}],"tools":[{"type":"function","name":"exec","parameters":{"type":"object"}}]}`)
	metadata := f.meta
	metadata.GrantID, metadata.GrantToken = active.GrantID, f.token
	for _, key := range []string{f.root.NewRequestKey, source.IdempotencyKey} {
		metadata.ModelStepIdempotencyKey = key
		authorization, e := f.s.AuthorizeRoleRelay(t.Context(), f.owner, metadata, raw)
		if e == nil {
			replay := TeamRoleRelay{Service: f.s, Authorization: authorization}
			_, e = replay.Reserve(t.Context(), f.info)
		}
		require.Error(t, e, "completed request key cannot reserve again")
	}
	metadata.ModelStepIdempotencyKey = "new-result-after-correction-delivery"
	authorization, err := f.s.AuthorizeRoleRelay(t.Context(), f.owner, metadata, raw)
	require.NoError(t, err)
	next := TeamRoleRelay{Service: f.s, Authorization: authorization}
	_, err = next.Reserve(t.Context(), f.info)
	require.NoError(t, err)
	require.NoError(t, f.s.DB.First(&after, "id = ?", f.a.RunID).Error)
	require.Equal(t, before.StartedModelSteps+1, after.StartedModelSteps)
	require.Equal(t, before.SettledQuota, after.SettledQuota)
	_, err = f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
	require.Error(t, err)
}

func TestTeamRoleCompletedCorrectionRejectsUnprovenSource(t *testing.T) {
	for _, name := range []string{"wrong_key", "wrong_source_grant", "old_source", "wrong_claim", "wrong_wire", "wrong_event", "unconfirmed_billing", "unknown", "reserved", "wrong_source_json", "changed_resume_binding", "changed_activation", "prepared_predecessor", "unknown_other_step", "admitted_tool", "wrong_budget", "forked_intent"} {
		t.Run(name, func(t *testing.T) {
			f, lease, source := newCompletedCorrectionFixture(t)
			switch name {
			case "wrong_key":
				f.a.CompletedResponse.RequestKey = "different-key"
			case "wrong_source_grant":
				f.a.CompletedResponse.SourceGrantID = f.root.GrantID
			case "old_source":
				f.a.CompletedResponse.StepID, f.a.CompletedResponse.RequestKey = f.root.FirstModelStepID, f.root.NewRequestKey
			case "wrong_claim":
				f.a.CompletedClaimID = "wrong-claim"
			case "wrong_wire":
				f.a.CompletedWireDigest = strings.Repeat("0", 64)
			case "wrong_event":
				f.a.SourceEventSequence--
			case "unconfirmed_billing":
				require.NoError(t, f.s.DB.Model(&source).Update("billing_confirmed", false).Error)
			case "unknown":
				require.NoError(t, f.s.DB.Model(&source).Update("state", "unknown").Error)
			case "reserved":
				require.NoError(t, f.s.DB.Model(&source).Update("reserved_quota", 500).Error)
			case "wrong_source_json":
				require.NoError(t, f.s.DB.Model(&source).Update("response_json", `{}`).Error)
			case "changed_resume_binding":
				require.NoError(t, f.s.DB.Model(&lease).Update("completed_response_json", strings.ReplaceAll(string(lease.CompletedResponseJSON), source.IdempotencyKey, "different-key")).Error)
			case "changed_activation":
				require.NoError(t, f.s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND sequence = ?", f.a.RunID, lease.PredecessorEventSequence+2).Update("payload", `{}`).Error)
			case "prepared_predecessor":
				require.NoError(t, f.s.DB.Model(&lease).Update("state", "prepared").Error)
			case "unknown_other_step":
				require.NoError(t, f.s.DB.Create(&model.TeamModelStep{ID: common.GetUUID(), RunID: f.a.RunID, TaskID: f.a.TaskID, GrantID: f.previous.ID, State: "unknown", IdempotencyKey: "another-unknown"}).Error)
			case "admitted_tool":
				require.NoError(t, f.s.DB.Create(&model.TeamToolOperation{ID: common.GetUUID(), RunID: f.a.RunID, TaskID: f.a.TaskID, GrantID: f.previous.ID, State: "admitted"}).Error)
			case "wrong_budget":
				require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.a.RunID).Update("started_model_steps", f.root.RunStartedModelSteps+3).Error)
			case "forked_intent":
				_, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
				require.NoError(t, err)
				f.token = strings.Repeat("f1", 32)
			}
			f.r.CompletedResponse = f.a.CompletedResponse
			_, err := f.s.ContinueVerifiedRoleCompletedResponse(t.Context(), f.owner, f.a, f.r, f.token, f.quote)
			require.Error(t, err)
		})
	}
}
