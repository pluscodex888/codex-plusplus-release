package service

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func roleRelayFixture(t *testing.T, options ...dispatchGrantReplayOptions) (*TeamRoleRelay, *relaycommon.RelayInfo) {
	t.Helper()
	var configure []func(*dto.TeamContextEnvelope)
	var deadline []int64
	if len(options) > 0 {
		if options[0].Context != nil {
			configure = append(configure, options[0].Context)
		}
		deadline = append(deadline, options[0].Deadline)
	}
	s, contexts, owner, e, r := teamRunFixture(t, configure...)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamRoleRelayAttempt{}))
	run, _ := startTeamRun(t, s, owner, r)
	acceptTeamPlan(t, s, contexts, owner, e, r, run, deadline...)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND state = ?", run.RunID, "ready").First(&task).Error)
	grant, err := s.IssueGrant(context.Background(), owner, run.RunID, task.ID, "client1")
	require.NoError(t, err)
	meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: run.RunID, TaskID: task.ID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepIdempotencyKey: "role-step-1", BundleDigest: grant.BundleDigest}
	body := []byte(`{"model":"gemini-3.1-pro","input":"Inspect the complete source history","tools":[{"type":"function","name":"exec","parameters":{"type":"object"}}]}`)
	a, err := s.AuthorizeRoleRelay(context.Background(), owner, meta, body)
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{UserId: owner.UserID, AnswerUserID: owner.AnswerUserID, OriginModelName: task.Model, ReasoningEffort: task.ReasoningEffort, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
	return &TeamRoleRelay{Service: s, Authorization: a}, info
}

func TestTeamRoleRelayValidateOutboundCanonicalizesInternalResponsesItems(t *testing.T) {
	authorized := []byte(`{"model":"gpt-6-sol","instructions":"role contract","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"before"}]},{"type":"additional_tools","tools":[{"name":"internal-only"}]},{"type":"message","role":"user","content":[{"type":"input_text","text":"after"}]}],"tools":[],"max_output_tokens":64,"reasoning":{"effort":"high"},"stream":false}`)
	wire, removals, err := responsescompat.StripInternalResponsesItemsWithAudit(authorized)
	require.NoError(t, err)
	require.Len(t, removals, 1)
	relay := &TeamRoleRelay{Authorization: &TeamRoleRelayAuthorization{
		Task: model.TeamTask{Model: "gpt-6-sol", ReasoningEffort: "high"},
		Request: authorized,
		Stream:  false,
	}}
	// ResponsesHelper removes additional_tools before provider conversion. The
	// team relay must compare against that same canonical request, or it would
	// reject an otherwise unchanged team request as team_model_input_changed.
	require.NoError(t, relay.ValidateOutbound(wire))
}

func TestTeamRoleRelayConfirmedFeesSurviveUnknownSettlementAndRefund(t *testing.T) {
	o, info := roleRelayFixture(t)
	_, err := o.Reserve(context.Background(), info)
	require.NoError(t, err)
	require.NoError(t, o.BeginWireSend(context.Background(), "responses", o.Authorization.Request))
	o.Billing.ObserveSurcharge(25, nil)
	o.Billing.recordBilling(0, nil)
	o.Billing.ObserveSurcharge(0, errors.New("fee settlement unavailable"))
	known, actual := o.Billing.BillingOutcome()
	assert.False(t, known)
	assert.EqualValues(t, 25, actual)
	require.NoError(t, o.Finish(context.Background()))
	run, err := o.Service.Read(context.Background(), o.Authorization.Owner, o.Authorization.Run.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 25, run.SettledQuota)
	assert.EqualValues(t, 475, run.ReservedQuota)
	assert.Equal(t, "paused", run.State)
}

func TestTeamRoleRelayCancelWaitsForClaimedPreconsume(t *testing.T) {
	o, info := roleRelayFixture(t)
	quota, err := o.Reserve(context.Background(), info)
	require.NoError(t, err)
	require.NoError(t, o.Service.Cancel(context.Background(), o.Authorization.Owner, o.Authorization.Run.ID))
	requireTeamContextError(t, o.Service.ReconcileQuiescence(context.Background(), o.Authorization.Owner, o.Authorization.Run.ID, "client1"), "team_operations_unresolved")
	run, err := o.Service.Read(context.Background(), o.Authorization.Owner, o.Authorization.Run.ID)
	require.NoError(t, err)
	assert.EqualValues(t, quota, run.ReservedQuota)
	// No upstream send took place; the real pre-consumption observer confirms
	// its refund before cancellation may release the project.
	o.Billing.recordBilling(0, nil)
	require.NoError(t, o.Finish(context.Background()))
	require.NoError(t, o.Service.ReconcileQuiescence(context.Background(), o.Authorization.Owner, o.Authorization.Run.ID, "client1"))
	run, err = o.Service.Read(context.Background(), o.Authorization.Owner, o.Authorization.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, "canceled", run.State)
	assert.Zero(t, run.ReservedQuota)
	assert.Zero(t, run.SettledQuota)
}

func TestTeamRoleRelayFreeStepStillNeedsActualTerminal(t *testing.T) {
	o, info := roleRelayFixture(t)
	info.PriceData.FreeModel = true
	require.NoError(t, o.Service.DB.Model(&model.TeamRun{}).Where("id = ?", o.Authorization.Run.ID).Update("max_cost_quota", 0).Error)
	quota, err := o.Reserve(context.Background(), info)
	require.NoError(t, err)
	assert.Zero(t, quota)
	require.NoError(t, o.BeginWireSend(context.Background(), "responses", o.Authorization.Request))
	o.ObserveResponse([]byte(`{"status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":0,"total_tokens":1}}`))
	require.NoError(t, o.Finish(context.Background()))
	var step model.TeamModelStep
	require.NoError(t, o.Service.DB.First(&step, "id = ?", o.Step.ID).Error)
	assert.Equal(t, "completed", step.State)
	assert.Zero(t, step.ActualQuota)
	assert.Zero(t, step.ReservedQuota)
}

func TestTeamRoleRelayMetadataAndGrantBoundary(t *testing.T) {
	o, _ := roleRelayFixture(t)
	control, err := common.Marshal(o.Authorization.Metadata)
	require.NoError(t, err)
	body, err := common.Marshal(map[string]any{"model": "gemini-3.1-pro", "input": []any{map[string]any{"type": "function_call_output", "call_id": "call_one", "output": "entire raw tool result"}}, "metadata": map[string]any{"aiopentool_team": string(control), "ordinary": "preserved"}})
	require.NoError(t, err)
	meta, sanitized, err := DecodeTeamRoleRelayMetadata(body)
	require.NoError(t, err)
	assert.Equal(t, o.Authorization.Metadata, meta)
	assert.NotContains(t, string(sanitized), meta.GrantToken)
	assert.Contains(t, string(sanitized), "entire raw tool result")
	assert.Contains(t, string(sanitized), "preserved")
	_, err = o.Service.AuthorizeRoleRelay(context.Background(), TeamOwner{UserID: 99, AnswerUserID: "foreign"}, meta, sanitized)
	require.Error(t, err)
	meta.ClientInstanceID = "foreign-client"
	_, err = o.Service.AuthorizeRoleRelay(context.Background(), o.Authorization.Owner, meta, sanitized)
	require.Error(t, err)
	meta = o.Authorization.Metadata
	meta.BundleDigest = TeamBytesDigest([]byte("stale"))
	_, err = o.Service.AuthorizeRoleRelay(context.Background(), o.Authorization.Owner, meta, sanitized)
	requireTeamContextError(t, err, "team_role_bundle_conflict")
	meta = o.Authorization.Metadata
	_, err = o.Service.AuthorizeRoleRelay(context.Background(), o.Authorization.Owner, meta, body)
	requireTeamContextError(t, err, "team_step_invalid")
	_, err = o.Service.AuthorizeRoleRelay(context.Background(), o.Authorization.Owner, meta, []byte(`{"model":"gemini-3.1-pro","input":"ok","tools":[{"type":"web_search"}]}`))
	requireTeamContextError(t, err, "team_tool_denied")
	_, err = o.Service.AuthorizeRoleRelay(context.Background(), o.Authorization.Owner, meta, []byte(`{"model":"gemini-3.1-pro","input":"ok","reasoning":{"effort":"low"}}`))
	requireTeamContextError(t, err, "team_model_mismatch")
}

func TestTeamRoleRelayAtomicClaimBillingAndTerminal(t *testing.T) {
	o, info := roleRelayFixture(t)
	quota, err := o.Reserve(context.Background(), info)
	require.NoError(t, err)
	require.Equal(t, 500, quota)
	duplicate := &TeamRoleRelay{Service: o.Service, Authorization: o.Authorization}
	_, err = duplicate.Reserve(context.Background(), info)
	requireTeamContextError(t, err, "team_step_already_sent")
	assert.Empty(t, duplicate.Attempt.ID)
	require.NoError(t, o.BeginWireSend(context.Background(), "responses", o.Authorization.Request))
	requireTeamContextError(t, o.BeginWireSend(context.Background(), "responses", o.Authorization.Request), "team_step_already_sent")
	o.Billing.recordBilling(500, nil)
	o.ObserveResponse([]byte(`{"status":"completed","output":[{"type":"function_call","id":"fc_one","call_id":"call_one","name":"exec","arguments":"{}","status":"completed"}],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}`))
	require.NoError(t, o.Finish(context.Background()))
	require.NoError(t, o.Finish(context.Background()))
	var step model.TeamModelStep
	require.NoError(t, o.Service.DB.First(&step, "id = ?", o.Step.ID).Error)
	assert.Equal(t, "completed", step.State)
	assert.EqualValues(t, 500, step.ActualQuota)
	assert.Zero(t, step.ReservedQuota)
	run, err := o.Service.Read(context.Background(), o.Authorization.Owner, o.Authorization.Run.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 500, run.SettledQuota)
	assert.Zero(t, run.ReservedQuota)
	assert.Equal(t, "running", run.State)
	var task model.TeamTask
	require.NoError(t, o.Service.DB.First(&task, "id = ?", o.Authorization.Task.ID).Error)
	assert.Equal(t, "running", task.State, "generation completion cannot complete a role task")
	assert.NotContains(t, string(step.RequestJSON), o.Authorization.Metadata.GrantToken)
}

func TestTeamRoleRelayUnknownChargesAndCancelFence(t *testing.T) {
	o, info := roleRelayFixture(t)
	_, err := o.Reserve(context.Background(), info)
	require.NoError(t, err)
	require.NoError(t, o.BeginWireSend(context.Background(), "responses", o.Authorization.Request))
	o.Billing.recordBilling(100, nil)
	o.ObserveResponse([]byte(`{"status":"incomplete","output":[],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}`))
	require.NoError(t, o.Finish(context.Background()))
	require.NoError(t, o.Finish(context.Background()))
	run, err := o.Service.Read(context.Background(), o.Authorization.Owner, o.Authorization.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, "paused", run.State)
	assert.EqualValues(t, 100, run.SettledQuota)
	assert.EqualValues(t, 400, run.ReservedQuota)
	var step model.TeamModelStep
	require.NoError(t, o.Service.DB.First(&step, "id = ?", o.Step.ID).Error)
	assert.Equal(t, "unknown", step.State)
	assert.Empty(t, step.ResponseJSON)

	o2, info2 := roleRelayFixture(t)
	_, err = o2.Reserve(context.Background(), info2)
	require.NoError(t, err)
	require.NoError(t, o2.Service.DB.Model(&model.TeamRun{}).Where("id = ?", o2.Authorization.Run.ID).Update("state", "cancel_requested").Error)
	require.Error(t, o2.BeginWireSend(context.Background(), "responses", o2.Authorization.Request))
	require.NoError(t, o2.Finish(context.Background()))
	step = model.TeamModelStep{}
	require.NoError(t, o2.Service.DB.First(&step, "id = ?", o2.Step.ID).Error)
	assert.Equal(t, "failed", step.State)
	assert.Zero(t, step.ReservedQuota)
}

func TestTeamRoleRelayImageTerminalRequiresCompleteEnvelope(t *testing.T) {
	o := &TeamRoleRelay{Authorization: &TeamRoleRelayAuthorization{Task: model.TeamTask{RoleKey: model.TeamRoleArt}}}
	o.ObserveImageResponse([]byte(`[DONE]`))
	_, complete := o.TerminalResponse()
	assert.False(t, complete, "an SSE done marker cannot prove an image was generated")
	o = &TeamRoleRelay{Authorization: &TeamRoleRelayAuthorization{Task: model.TeamTask{RoleKey: model.TeamRoleArt}}}
	o.ObserveImageResponse([]byte(`{"type":"image_generation.completed","url":"https://example.invalid/image.png"}`))
	_, complete = o.TerminalResponse()
	assert.True(t, complete)
	o.ObserveImageResponse([]byte(`{"type":"image_generation.completed","url":"https://example.invalid/other.png"}`))
	_, complete = o.TerminalResponse()
	assert.False(t, complete, "two different terminal image envelopes are conflicting evidence")
}

func TestSanitizeTeamImageResponseRemovesInlineBytes(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString([]byte("image-bytes"))
	clean := sanitizeTeamImageResponse([]byte(`{"data":[{"b64_json":"` + b64 + `","url":"https://example.invalid/image.png"}]}`))
	assert.NotContains(t, string(clean), `"b64_json":"`)
	assert.Contains(t, string(clean), "b64_json_sha256")
	assert.Contains(t, string(clean), TeamBytesDigest([]byte("image-bytes")))
	assert.Contains(t, string(clean), "https://example.invalid/image.png")
}

func TestTeamImageQuotaBoundUsesFrozenCountOnce(t *testing.T) {
	info := &relaycommon.RelayInfo{PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
	one, err := TeamImageQuotaBound(info, 128, 1)
	require.NoError(t, err)
	two, err := TeamImageQuotaBound(info, 128, 2)
	require.NoError(t, err)
	assert.Equal(t, one*2, two)
	_, err = TeamImageQuotaBound(info, 128, 0)
	require.Error(t, err)
}

func TestTeamImageManifestAndACKAreMetadataOnlyAndIdempotent(t *testing.T) {
	s, _, owner, _, receipt := teamRunFixture(t)
	run, _ := startTeamRun(t, s, owner, receipt)
	clientInstanceID := "client-image"
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", run.RunID).Updates(map[string]any{"client_instance_id": clientInstanceID, "state": "running"}).Error)
	var storedRun model.TeamRun
	require.NoError(t, s.DB.First(&storedRun, "id = ?", run.RunID).Error)
	task := model.TeamTask{ID: common.GetUUID(), RunID: run.RunID, TaskKey: "image", RoleKey: model.TeamRoleArt, State: "ready"}
	require.NoError(t, s.DB.Create(&task).Error)
	auth := &TeamRoleRelayAuthorization{Owner: owner}
	grantToken := "grant-token-image-123456"
	grant := model.TeamGrant{ID: common.GetUUID(), RunID: run.RunID, TaskID: task.ID, TokenHash: TeamBytesDigest([]byte(grantToken)), RunVersion: storedRun.Version, WorkerEpoch: storedRun.WorkerEpoch, State: "active", ExpiresAt: time.Now().Unix() + 3600}
	require.NoError(t, s.DB.Create(&grant).Error)
	step := model.TeamModelStep{ID: common.GetUUID(), RunID: run.RunID, TaskID: task.ID, GrantID: grant.ID, State: "completed"}
	require.NoError(t, s.DB.Create(&step).Error)
	b64 := base64.StdEncoding.EncodeToString([]byte("image-bytes"))
	response := []byte(`{"data":[{"b64_json":"` + b64 + `"}]}`)
	digest := TeamBytesDigest(response)
	tx := s.DB.Begin()
	require.NoError(t, RecordTeamImageManifestTx(tx, auth, step, response, digest))
	require.NoError(t, tx.Commit().Error)
	var row model.TeamImageArtifact
	require.NoError(t, s.DB.Where("step_id = ?", step.ID).First(&row).Error)
	assert.Equal(t, "base64", row.SourceKind)
	assert.Equal(t, TeamBytesDigest([]byte("image-bytes")), row.SourceDigest)
	assert.Empty(t, row.SourceURL)
	assert.NotContains(t, string(row.SourceDigest), b64)

	acked, err := s.AcknowledgeImageArtifact(context.Background(), owner, run.RunID, TeamImageArtifactACK{ArtifactID: row.ID, GrantID: step.GrantID, GrantToken: grantToken, ClientInstanceID: clientInstanceID, LocalCommitID: "commit-1", LocalPath: "workspace/assets/image.png", SHA256: row.SourceDigest, Size: 11, MimeType: "image/png"})
	require.NoError(t, err)
	assert.Equal(t, "staged", acked.State)
	acked, err = s.AcknowledgeImageArtifact(context.Background(), owner, run.RunID, TeamImageArtifactACK{ArtifactID: row.ID, GrantID: step.GrantID, GrantToken: grantToken, ClientInstanceID: clientInstanceID, LocalCommitID: "commit-1", LocalPath: "workspace/assets/image.png", SHA256: row.SourceDigest, Size: 11, MimeType: "image/png"})
	require.NoError(t, err)
	assert.Equal(t, "staged", acked.State)
	_, err = s.AcknowledgeImageArtifact(context.Background(), owner, run.RunID, TeamImageArtifactACK{ArtifactID: row.ID, GrantID: step.GrantID, GrantToken: grantToken, ClientInstanceID: clientInstanceID, LocalCommitID: "commit-1", LocalPath: "workspace/assets/other.png", SHA256: row.SourceDigest, Size: 11, MimeType: "image/png"})
	requireTeamContextError(t, err, "team_image_ack_conflict")
}
