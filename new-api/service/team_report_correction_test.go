package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type reportCorrectionFixture struct {
	o       *TeamRoleRelay
	info    *relaycommon.RelayInfo
	request dto.TeamReportCorrectionRequest
	quote   model.TeamRoleQuote
	grant   dto.TeamExecutionGrant
	result  dto.TeamRoleResult
	body    []byte
}

func makeReportCorrectionFixture(t *testing.T, options ...dispatchGrantReplayOptions) reportCorrectionFixture {
	t.Helper()
	s, owner, task, dispatch, token := newDispatchGrantReplayFixture(t, options...)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamReportCorrection{}, &model.TeamReportCorrectionRenewal{}, &model.TeamReportCorrectionConsumption{}, &model.TeamRoleQuote{}, &model.TeamRoleRelayAttempt{}))
	g0, err := s.IssueGrantWithDispatchToken(t.Context(), owner, task.RunID, task.ID, "client1", dispatch.ID, token)
	require.NoError(t, err)
	g := *g0
	meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: task.RunID, TaskID: task.ID, GrantID: g.GrantID, GrantToken: token, ClientInstanceID: g.ClientInstanceID, ModelStepIdempotencyKey: "original-report", BundleDigest: g.BundleDigest}
	a, err := s.AuthorizeRoleRelay(t.Context(), owner, meta, []byte(`{"model":"gemini-3.1-pro","input":"original complete history","tools":[]}`))
	require.NoError(t, err)
	o := &TeamRoleRelay{Service: s, Authorization: a}
	info := &relaycommon.RelayInfo{UserId: owner.UserID, AnswerUserID: owner.AnswerUserID, OriginModelName: task.Model, ReasoningEffort: task.ReasoningEffort, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
	op, err := s.AdmitToolOperation(t.Context(), a.Owner, g.GrantID, g.Token, g.ClientInstanceID, "actual-read", "exec", []byte(`{"cmd":"read fixture"}`))
	require.NoError(t, err)
	require.NoError(t, s.RecordToolResult(t.Context(), a.Owner, op.ID, g.ClientInstanceID, []byte(`{"stdout":"actual bytes","exit_code":0}`), "completed"))
	require.NoError(t, s.DB.First(op, "id = ?", op.ID).Error)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: a.Task.ID, RoleKey: a.Task.RoleKey, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: a.Bundle.InputSnapshotID, ActivityKind: a.Bundle.ActivityKind, Outcome: "delivered", Summary: "actual read must not be relabeled as a passing test", Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, TestResults: []dto.TeamRoleTestResult{{AcceptanceID: "accept1", Status: "pass", EvidenceRef: "operation:" + op.ID}}, NextRecipient: model.TeamRoleRegressionTesting}
	raw, err := common.Marshal(result)
	require.NoError(t, err)
	_, err = o.Reserve(t.Context(), info)
	require.NoError(t, err)
	require.NoError(t, o.BeginWireSend(t.Context(), "responses", a.Request))
	terminal, err := common.Marshal(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": string(raw)}}}}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 10, "total_tokens": 20}})
	require.NoError(t, err)
	o.ObserveResponse(terminal)
	o.Billing.recordBilling(25, nil)
	require.NoError(t, o.Finish(t.Context()))
	step := o.Step
	_, err = s.SubmitRoleResult(t.Context(), a.Owner, a.Run.ID, TeamRoleSubmitRequest{GrantID: g.GrantID, GrantToken: g.Token, ClientInstanceID: g.ClientInstanceID, ModelStepID: step.ID, Result: raw})
	requireTeamContextError(t, err, "team_role_evidence_required")
	// Seed a historical expired assignment in this isolated fixture. Production
	// never rewrites the original bundle; this snapshot is fixed before recovery.
	bundle := a.Bundle
	bundle.Deadline = time.Now().Unix() - 10
	if bundle.ExecutionLifetime != nil {
		bundle.ExecutionLifetime.HardDeadlineAt = bundle.Deadline
	}
	bundle.Digest = ""
	encoded, err := common.Marshal(bundle)
	require.NoError(t, err)
	bundle.Digest, err = TeamJSONDigest(encoded)
	require.NoError(t, err)
	encoded, err = common.Marshal(bundle)
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamRoleBundleRecord{}).Where("task_id = ?", a.Task.ID).Updates(map[string]any{"content": model.TeamDocument(encoded), "digest": bundle.Digest}).Error)
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", g.GrantID).Update("expires_at", time.Now().Unix()-5).Error)
	a.Bundle = bundle
	digest, err := TeamJSONDigest(raw)
	require.NoError(t, err)
	r := dto.TeamReportCorrectionRequest{RecoveryKey: "fix-rejected-report", OriginalGrantID: g.GrantID, OriginalGrantToken: g.Token, OriginalModelStepID: step.ID, OriginalReport: raw, ReportDigest: digest, RejectionCode: "team_role_evidence_required", BundleDigest: bundle.Digest, RunVersion: a.Run.Version, WorkerEpoch: a.Run.WorkerEpoch, TaskRevision: a.Task.Version}
	quote := model.TeamRoleQuote{ID: common.GetUUID(), RunID: a.Run.ID, TaskID: a.Task.ID, OwnerKey: a.Run.OwnerKey, Model: a.Task.Model, ReasoningEffort: a.Task.ReasoningEffort, InputSnapshotID: a.Run.InputSnapshotID, PriceDigest: TeamBytesDigest([]byte("current price")), EstimatedQuota: 500, CreatedAt: time.Now().Unix(), ExpiresAt: time.Now().Unix() + 3600}
	return reportCorrectionFixture{o: o, info: info, request: r, quote: quote, grant: g, result: result, body: []byte(`{"current":"signed grant_issue intent"}`)}
}

func (f reportCorrectionFixture) correct(t *testing.T) (*dto.TeamExecutionGrant, error) {
	t.Helper()
	return f.o.Service.CorrectRoleReport(designAckValidationContext(t, f.o.Authorization.Owner, f.body), f.o.Authorization.Owner, f.grant.RunID, f.grant.TaskID, f.grant.ClientInstanceID, strings.Repeat("b2", 32), TeamBytesDigest(f.body), f.request, f.quote)
}

func TestTeamReportCorrectionExpiredSameTaskRelayAndOrdinaryHandoff(t *testing.T) {
	t.Setenv("TEAM_ROLE_LIFETIME_ENABLED", "true")
	f := makeReportCorrectionFixture(t, dispatchGrantReplayOptions{Context: lifetimeContext(t)})
	s, a := f.o.Service, f.o.Authorization
	before, err := s.Read(t.Context(), a.Owner, a.Run.ID)
	require.NoError(t, err)
	var oldBundle model.TeamRoleBundleRecord
	require.NoError(t, s.DB.Where("task_id = ?", a.Task.ID).First(&oldBundle).Error)
	var oldGrant model.TeamGrant
	require.NoError(t, s.DB.First(&oldGrant, "id = ?", f.grant.GrantID).Error)
	grant, err := f.correct(t)
	require.NoError(t, err)
	assert.Equal(t, "ready", grant.ReportCorrection.State)
	assert.Empty(t, grant.AllowedTools)
	assert.Empty(t, grant.WritePaths)
	assert.Nil(t, grant.ExecutionLifetime)
	assert.Positive(t, grant.ServerNow)
	again, err := f.correct(t)
	require.NoError(t, err)
	assert.Equal(t, grant.GrantID, again.GrantID)
	after, err := s.Read(t.Context(), a.Owner, a.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	assert.Equal(t, before.SettledQuota, after.SettledQuota)
	assert.Equal(t, before.ReservedQuota, after.ReservedQuota)
	var unchanged model.TeamRoleBundleRecord
	require.NoError(t, s.DB.First(&unchanged, "id = ?", oldBundle.ID).Error)
	assert.Equal(t, oldBundle, unchanged)
	var unchangedGrant model.TeamGrant
	require.NoError(t, s.DB.First(&unchangedGrant, "id = ?", oldGrant.ID).Error)
	assert.Equal(t, oldGrant, unchangedGrant)
	var dispatch model.TeamDispatchRecord
	require.NoError(t, s.DB.First(&dispatch, "id = ?", oldGrant.DispatchID).Error)
	assert.Equal(t, TeamDispatchSent, dispatch.State)
	var newGrant model.TeamGrant
	require.NoError(t, s.DB.First(&newGrant, "id = ?", grant.GrantID).Error)
	assert.Empty(t, newGrant.DispatchID, "correction is not another worker dispatch")
	_, err = s.RenewGrant(t.Context(), a.Owner, a.Run.ID, oldGrant.ID, f.grant.Token, f.grant.ClientInstanceID)
	requireTeamContextError(t, err, "team_role_quote_expired")
	_, err = s.AdmitToolOperation(t.Context(), a.Owner, grant.GrantID, grant.Token, grant.ClientInstanceID, "must-not-replay-read", "exec", []byte(`{"cmd":"forbidden"}`))
	requireTeamContextError(t, err, "team_report_correction_denied")
	meta := a.Metadata
	meta.GrantID = grant.GrantID
	meta.GrantToken = grant.Token
	meta.BundleDigest = grant.BundleDigest
	meta.ModelStepIdempotencyKey = "correct-report-once"
	_, err = s.AuthorizeRoleRelay(t.Context(), a.Owner, meta, []byte(`{"model":"gemini-3.1-pro","input":"same complete history","tools":[{"type":"function","name":"exec","parameters":{}}]}`))
	requireTeamContextError(t, err, "team_tool_denied")
	auth, err := s.AuthorizeRoleRelay(t.Context(), a.Owner, meta, []byte(`{"model":"gemini-3.1-pro","input":"same complete history","tools":[]}`))
	require.NoError(t, err)
	o := &TeamRoleRelay{Service: s, Authorization: auth}
	ctx, closeRequest := RegisterTeamAuthorizedRoleRelayRequest(context.Background(), o)
	defer closeRequest()
	deadline, ok := ctx.Deadline()
	require.True(t, ok)
	assert.Equal(t, grant.ReportCorrection.Deadline, deadline.Unix())
	_, err = o.Reserve(t.Context(), f.info)
	require.NoError(t, err)
	require.NoError(t, o.BeginWireSend(t.Context(), "responses", auth.Request))
	f.result.TestResults = []dto.TeamRoleTestResult{}
	good, err := common.Marshal(f.result)
	require.NoError(t, err)
	terminal, err := common.Marshal(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": string(good)}}}}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 10, "total_tokens": 20}})
	require.NoError(t, err)
	o.ObserveResponse(terminal)
	o.Billing.recordBilling(25, nil)
	require.NoError(t, o.Finish(t.Context()))
	var step model.TeamModelStep
	require.NoError(t, s.DB.First(&step, "id = ?", o.Step.ID).Error)
	assert.Equal(t, "completed", step.State)
	again, err = f.correct(t)
	require.NoError(t, err)
	assert.Equal(t, "consumed", again.ReportCorrection.State)
	meta.ModelStepIdempotencyKey = "must-not-second-correct"
	secondAuth, err := s.AuthorizeRoleRelay(t.Context(), a.Owner, meta, []byte(`{"model":"gemini-3.1-pro","input":"same history","tools":[]}`))
	require.NoError(t, err)
	_, err = (&TeamRoleRelay{Service: s, Authorization: secondAuth}).Reserve(t.Context(), f.info)
	requireTeamContextError(t, err, "team_report_correction_denied")
	// Execution has already completed. Late delivery of that real report must
	// not be confused with permission to send another model request.
	require.NoError(t, s.DB.Model(&model.TeamReportCorrection{}).Where("id = ?", grant.ReportCorrection.ID).Update("deadline", time.Now().Unix()-1).Error)
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", grant.GrantID).Update("expires_at", time.Now().Unix()-1).Error)
	candidate, err := s.SubmitRoleResult(t.Context(), a.Owner, a.Run.ID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: grant.ClientInstanceID, ModelStepID: step.ID, Result: good})
	require.NoError(t, err)
	assert.NotEmpty(t, candidate.ID)
	commitTeamRoleCandidate(t, s, TeamContextService{DB: s.DB}, a.Owner, candidate)
	var review model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", a.Run.ID, "test").First(&review).Error)
	assert.Equal(t, "ready", review.State)
	freezeTeamTestBundle(t, s, a.Owner, review)
	_, err = s.IssueGrant(t.Context(), a.Owner, a.Run.ID, review.ID, grant.ClientInstanceID)
	require.NoError(t, err)
	final, err := s.Read(t.Context(), a.Owner, a.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, before.StartedModelSteps+1, final.StartedModelSteps)
	assert.Equal(t, before.SettledQuota+25, final.SettledQuota)
	var dispatches int64
	require.NoError(t, s.DB.Model(&model.TeamDispatchRecord{}).Where("task_id = ?", a.Task.ID).Count(&dispatches).Error)
	assert.EqualValues(t, 1, dispatches)
}

func TestTeamReportCorrectionCurrentAuthorityAndNoLoop(t *testing.T) {
	for _, name := range []string{"wrong_owner", "no_device", "revoked", "canceled", "unknown_step", "wrong_report", "budget", "new_key_after_admission"} {
		t.Run(name, func(t *testing.T) {
			f := makeReportCorrectionFixture(t)
			s, a := f.o.Service, f.o.Authorization
			switch name {
			case "wrong_owner":
				f.o.Authorization.Owner = TeamOwner{UserID: 99, AnswerUserID: "foreign"}
			case "no_device":
				_, err := s.CorrectRoleReport(t.Context(), a.Owner, a.Run.ID, a.Task.ID, f.grant.ClientInstanceID, strings.Repeat("b2", 32), TeamBytesDigest(f.body), f.request, f.quote)
				requireTeamContextError(t, err, "team_command_gateway_required")
				return
			case "revoked":
				require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", f.grant.GrantID).Update("state", "revoked").Error)
			case "canceled":
				require.NoError(t, s.Cancel(t.Context(), a.Owner, a.Run.ID))
			case "unknown_step":
				require.NoError(t, s.DB.Create(&model.TeamModelStep{ID: "unknown-original", RunID: a.Run.ID, TaskID: a.Task.ID, GrantID: f.grant.GrantID, IdempotencyKey: "unknown-send", Sequence: 99, State: "unknown"}).Error)
			case "wrong_report":
				f.request.ReportDigest = strings.Repeat("f", 64)
			case "budget":
				require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", a.Task.ID).Update("max_model_steps", 1).Error)
			case "new_key_after_admission":
				_, err := f.correct(t)
				require.NoError(t, err)
				f.request.RecoveryKey = "another-recovery-key"
			}
			_, err := f.correct(t)
			require.Error(t, err)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamReportCorrection{}).Count(&count).Error)
			if name == "new_key_after_admission" {
				assert.EqualValues(t, 1, count)
			} else {
				assert.Zero(t, count)
			}
		})
	}
}

func TestTeamReportCorrectionCompletionFences(t *testing.T) {
	for _, name := range []string{"original_revoked", "late_terminal", "expired_unsent"} {
		t.Run(name, func(t *testing.T) {
			f := makeReportCorrectionFixture(t)
			s, a := f.o.Service, f.o.Authorization
			grant, err := f.correct(t)
			require.NoError(t, err)
			meta := a.Metadata
			meta.GrantID, meta.GrantToken = grant.GrantID, grant.Token
			meta.BundleDigest = grant.BundleDigest
			meta.ModelStepIdempotencyKey = "correct-report-once"
			auth, err := s.AuthorizeRoleRelay(t.Context(), a.Owner, meta, []byte(`{"model":"gemini-3.1-pro","input":"same complete history","tools":[]}`))
			require.NoError(t, err)
			o := &TeamRoleRelay{Service: s, Authorization: auth}
			if name == "expired_unsent" {
				require.NoError(t, s.DB.Model(&model.TeamReportCorrection{}).Where("id = ?", grant.ReportCorrection.ID).Update("deadline", time.Now().Unix()-1).Error)
				require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", grant.GrantID).Update("expires_at", time.Now().Unix()-1).Error)
				_, err = o.Reserve(t.Context(), f.info)
				require.Error(t, err)
				_, err = s.RenewGrant(t.Context(), a.Owner, a.Run.ID, grant.GrantID, grant.Token, grant.ClientInstanceID)
				requireTeamContextError(t, err, "team_report_correction_denied")
				replay, err := f.correct(t)
				require.NoError(t, err)
				assert.Equal(t, "expired", replay.ReportCorrection.State)
				var steps int64
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("grant_id = ?", grant.GrantID).Count(&steps).Error)
				assert.Zero(t, steps)
				return
			}
			_, err = o.Reserve(t.Context(), f.info)
			require.NoError(t, err)
			require.NoError(t, o.BeginWireSend(t.Context(), "responses", auth.Request))
			f.result.TestResults = []dto.TeamRoleTestResult{}
			good, err := common.Marshal(f.result)
			require.NoError(t, err)
			terminal, err := common.Marshal(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": string(good)}}}}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 10, "total_tokens": 20}})
			require.NoError(t, err)
			o.ObserveResponse(terminal)
			if name == "late_terminal" {
				// Deterministic arrival timestamp at the new recovery deadline;
				// no sleeping and no change to persisted authority.
				o.terminalObservedAt = time.Unix(auth.ReportCorrection.Deadline, 0)
			}
			o.Billing.recordBilling(25, nil)
			require.NoError(t, o.Finish(t.Context()))
			var step model.TeamModelStep
			require.NoError(t, s.DB.First(&step, "id = ?", o.Step.ID).Error)
			if name == "late_terminal" {
				assert.Equal(t, "discarded", step.State)
				assert.EqualValues(t, 25, step.ActualQuota, "observed upstream charge is retained")
			} else {
				require.Equal(t, "completed", step.State)
				require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", f.grant.GrantID).Update("state", "revoked").Error)
			}
			_, err = s.SubmitRoleResult(t.Context(), a.Owner, a.Run.ID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: grant.ClientInstanceID, ModelStepID: step.ID, Result: good})
			require.Error(t, err)
			var submissions int64
			require.NoError(t, s.DB.Model(&model.TeamRoleSubmission{}).Where("task_id = ?", a.Task.ID).Count(&submissions).Error)
			assert.Zero(t, submissions)
		})
	}
}
