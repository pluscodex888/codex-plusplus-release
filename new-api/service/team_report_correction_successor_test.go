package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

const successorTestThread = "11111111-1111-4111-8111-111111111111"

func successorNativeRequest(t *testing.T, turn string) []byte {
	t.Helper()
	metadata := map[string]any{"turn_id": turn, "root_turn_id": turn, "thread_id": successorTestThread, "session_id": successorTestThread, "turn_started_at_unix_ms": time.Now().UnixMilli()}
	encoded, err := common.Marshal(metadata)
	require.NoError(t, err)
	delete(metadata, "turn_started_at_unix_ms")
	metadata["x-codex-turn-metadata"] = string(encoded)
	raw, err := common.Marshal(map[string]any{"model": "gemini-3.1-pro", "input": []any{map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "same complete history"}}}}, "tools": []any{}, "tool_choice": "none", "stream": true, "client_metadata": metadata})
	require.NoError(t, err)
	return raw
}

func successorFixture(t *testing.T, originalNative ...[]byte) (reportCorrectionFixture, dto.TeamReportCorrectionSuccessorRequest, string) {
	t.Helper()
	old := successorNativeRequest(t, "22222222-2222-4222-8222-222222222222")
	if len(originalNative) == 1 {
		old = originalNative[0]
	}
	f, g, _, p := reportCorrectionNotForwardedFixture(t, old)
	require.NoError(t, f.o.Service.DB.AutoMigrate(&model.TeamReportCorrectionSuccessor{}))
	raw, err := common.Marshal(p)
	require.NoError(t, err)
	r, err := f.o.Service.ReconcileVerifiedReportCorrectionNotForwarded(t.Context(), f.o.Authorization.Owner, model.TeamDocument(raw), TeamBytesDigest(raw))
	require.NoError(t, err)
	q := dto.TeamReportCorrectionSuccessorRequest{Schema: dto.TeamReportCorrectionSuccessorSchema, Phase: "prepare", CorrectionID: g.ReportCorrection.ID, OriginalStepID: p.StepID, OriginalGrantID: g.GrantID, OriginalGrantToken: g.Token, OriginalRequestKey: p.IdempotencyKey, ReportDigest: p.OriginalReportDigest, ReceiptSequence: r.ReceiptSequence, EvidenceDigest: r.EvidenceDigest, ClientAttemptID: "original-pc-attempt", NativeThreadID: successorTestThread, RunVersion: p.RunVersion, WorkerEpoch: p.WorkerEpoch, TaskRevision: p.TaskVersion, NewRequestKey: "report-successor-only"}
	return f, q, strings.Repeat("d4", 32)
}

func TestTeamReportCorrectionSuccessorCrossDayEnvironmentPreservesWholePrefix(t *testing.T) {
	for _, extra := range []bool{false, true} {
		t.Run(map[bool]string{false: "one-native-environment", true: "extra-message-denied"}[extra], func(t *testing.T) {
			old := successorNativeRequest(t, "22222222-2222-4222-8222-222222222222")
			var body map[string]json.RawMessage
			require.NoError(t, common.Unmarshal(old, &body))
			var inputs []json.RawMessage
			require.NoError(t, common.Unmarshal(body["input"], &inputs))
			env := func(id, date string) json.RawMessage {
				raw, err := common.Marshal(map[string]any{"type": "message", "role": "user", "id": id, "content": []any{map[string]any{"type": "input_text", "text": "<environment_context>\n  <current_date>" + date + "</current_date>\n  <timezone>UTC</timezone>\n</environment_context>"}}})
				require.NoError(t, err)
				return raw
			}
			now := time.Now().UTC()
			inputs = append(inputs, env("msg_11111111-1111-4111-8111-111111111111", now.AddDate(0, 0, -2).Format("2006-01-02")), env("msg_22222222-2222-4222-8222-222222222222", now.AddDate(0, 0, -1).Format("2006-01-02")))
			body["input"], _ = common.Marshal(inputs)
			old, err := common.Marshal(body)
			require.NoError(t, err)
			f, q, token := successorFixture(t, old)
			next := successorNativeRequest(t, "33333333-3333-4333-8333-333333333333")
			require.NoError(t, common.Unmarshal(next, &body))
			inputs = append(inputs, env("msg_33333333-3333-4333-8333-333333333333", now.Format("2006-01-02")))
			if extra {
				inputs = append(inputs, env("msg_44444444-4444-4444-8444-444444444444", now.Format("2006-01-02")))
			}
			body["input"], _ = common.Marshal(inputs)
			next, err = common.Marshal(body)
			require.NoError(t, err)
			g, err := callSuccessor(t, f, q, token)
			require.NoError(t, err)
			q.Phase, q.ActivationNonce, q.NewClientRequest = "activate", g.ReportCorrectionSuccessor.ActivationNonce, next
			q.NewClientCanonicalDigest, err = TeamJSONDigest(next)
			require.NoError(t, err)
			active, err := callSuccessor(t, f, q, token)
			if extra {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			o, err := successorRelay(t, f, active, next)
			require.NoError(t, err)
			var delivered map[string]json.RawMessage
			require.NoError(t, common.Unmarshal(o.Authorization.Request, &delivered))
			want, _ := TeamJSONDigest(body["input"])
			actual, _ := TeamJSONDigest(delivered["input"])
			require.Equal(t, want, actual, "normalization only compares; real delivery keeps every old item and new environment")
		})
	}
}

func callSuccessor(t *testing.T, f reportCorrectionFixture, q dto.TeamReportCorrectionSuccessorRequest, token string) (*dto.TeamExecutionGrant, error) {
	t.Helper()
	quote := f.quote
	quote.ID = common.GetUUID()
	return f.o.Service.ContinueReportCorrection(designAckValidationContext(t, f.o.Authorization.Owner, f.body), f.o.Authorization.Owner, f.grant.RunID, f.grant.TaskID, f.grant.ClientInstanceID, token, TeamBytesDigest(f.body), q, quote)
}

func activateSuccessor(t *testing.T, f reportCorrectionFixture, q dto.TeamReportCorrectionSuccessorRequest, token string, proposed ...[]byte) (*dto.TeamExecutionGrant, dto.TeamReportCorrectionSuccessorRequest, []byte) {
	t.Helper()
	g, err := callSuccessor(t, f, q, token)
	require.NoError(t, err)
	require.Equal(t, "prepared", g.ReportCorrectionSuccessor.State)
	require.Equal(t, "consumed", g.ReportCorrection.State, "original v1 correction remains consumed; successor has its own state")
	require.Empty(t, g.AllowedTools)
	require.Empty(t, g.WritePaths)
	repeat, err := callSuccessor(t, f, q, token)
	require.NoError(t, err)
	require.Equal(t, g.GrantID, repeat.GrantID)
	run, err := f.o.Service.Read(t.Context(), f.o.Authorization.Owner, f.grant.RunID)
	require.NoError(t, err)
	require.Equal(t, "paused", run.State)
	raw := successorNativeRequest(t, "33333333-3333-4333-8333-333333333333")
	if len(proposed) == 1 {
		raw = proposed[0]
	}
	q.Phase, q.ActivationNonce = "activate", g.ReportCorrectionSuccessor.ActivationNonce
	q.NewClientRequest = append(json.RawMessage(nil), raw...)
	q.NewClientCanonicalDigest, err = TeamJSONDigest(raw)
	require.NoError(t, err)
	g, err = callSuccessor(t, f, q, token)
	require.NoError(t, err)
	repeat, err = callSuccessor(t, f, q, token)
	require.NoError(t, err)
	require.Equal(t, g.GrantID, repeat.GrantID)
	return g, q, raw
}

func TestTeamReportCorrectionSuccessorNativeProjectionCannotApproveDifferentHistory(t *testing.T) {
	for _, name := range []string{"history", "instructions", "thread", "same_turn", "tool_choice"} {
		t.Run(name, func(t *testing.T) {
			f, q, token := successorFixture(t)
			raw := successorNativeRequest(t, "33333333-3333-4333-8333-333333333333")
			var body map[string]json.RawMessage
			require.NoError(t, common.Unmarshal(raw, &body))
			switch name {
			case "history":
				body["input"] = json.RawMessage(`[]`)
			case "instructions":
				body["instructions"] = json.RawMessage(`"a new task"`)
			case "thread":
				body["client_metadata"] = json.RawMessage(`{}`)
			case "same_turn":
				raw = successorNativeRequest(t, "22222222-2222-4222-8222-222222222222")
				require.NoError(t, common.Unmarshal(raw, &body))
			case "tool_choice":
				body["tool_choice"] = json.RawMessage(`"auto"`)
			}
			raw, err := common.Marshal(body)
			require.NoError(t, err)
			g, err := callSuccessor(t, f, q, token)
			require.NoError(t, err)
			q.Phase, q.ActivationNonce, q.NewClientRequest = "activate", g.ReportCorrectionSuccessor.ActivationNonce, raw
			q.NewClientCanonicalDigest, err = TeamJSONDigest(raw)
			require.NoError(t, err)
			_, err = callSuccessor(t, f, q, token)
			require.Error(t, err)
			var row model.TeamReportCorrectionSuccessor
			require.NoError(t, f.o.Service.DB.First(&row, "id = ?", g.ReportCorrectionSuccessor.ID).Error)
			require.Empty(t, row.FirstModelStepID)
			require.Equal(t, "prepared", row.State)
			require.Empty(t, row.NewClientCanonicalDigest)
			run, err := f.o.Service.Read(t.Context(), f.o.Authorization.Owner, g.RunID)
			require.NoError(t, err)
			require.Equal(t, "paused", run.State)
			// Repair the proposal under the same inert claim, without a new grant.
			q.NewClientRequest = successorNativeRequest(t, "44444444-4444-4444-8444-444444444444")
			q.NewClientCanonicalDigest, err = TeamJSONDigest(q.NewClientRequest)
			require.NoError(t, err)
			active, err := callSuccessor(t, f, q, token)
			require.NoError(t, err)
			require.Equal(t, g.GrantID, active.GrantID)

		})
	}
}

func TestTeamReportCorrectionSuccessorConcurrentReservationAndBudgetRollback(t *testing.T) {
	for _, name := range []string{"concurrent", "quota_changed"} {
		t.Run(name, func(t *testing.T) {
			f, q, token := successorFixture(t)
			s := f.o.Service
			g, _, raw := activateSuccessor(t, f, q, token)
			a, err := successorRelay(t, f, g, raw)
			require.NoError(t, err)
			if name == "quota_changed" {
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", g.RunID).Update("max_cost_quota", 0).Error)
				_, err = a.Reserve(t.Context(), f.info)
				require.Error(t, err)
				var row model.TeamReportCorrectionSuccessor
				require.NoError(t, s.DB.First(&row, "id = ?", g.ReportCorrectionSuccessor.ID).Error)
				require.Empty(t, row.FirstModelStepID)
				require.Equal(t, "active", row.State)
				return
			}
			start := make(chan struct{})
			results := make(chan error, 2)
			for i := 0; i < 2; i++ {
				go func() {
					<-start
					_, e := (&TeamRoleRelay{Service: s, Authorization: a.Authorization}).Reserve(t.Context(), f.info)
					results <- e
				}()
			}
			close(start)
			accepted := 0
			for i := 0; i < 2; i++ {
				if <-results == nil {
					accepted++
				}
			}
			require.Equal(t, 1, accepted)
			var steps int64
			require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("grant_id = ?", g.GrantID).Count(&steps).Error)
			require.EqualValues(t, 1, steps)
			run, err := s.Read(t.Context(), f.o.Authorization.Owner, g.RunID)
			require.NoError(t, err)
			require.Equal(t, g.ReportCorrectionSuccessor.RunStartedModelSteps+1, run.StartedModelSteps)
		})
	}
}

func successorRelay(t *testing.T, f reportCorrectionFixture, g *dto.TeamExecutionGrant, raw []byte) (*TeamRoleRelay, error) {
	t.Helper()
	meta := f.o.Authorization.Metadata
	meta.GrantID, meta.GrantToken, meta.BundleDigest, meta.ModelStepIdempotencyKey = g.GrantID, g.Token, g.BundleDigest, g.ReportCorrectionSuccessor.NewRequestKey
	a, err := f.o.Service.AuthorizeRoleRelay(t.Context(), f.o.Authorization.Owner, meta, raw)
	return &TeamRoleRelay{Service: f.o.Service, Authorization: a}, err
}

func TestTeamReportCorrectionSuccessorFullChainPreservesOriginalAndLateReport(t *testing.T) {
	f, q, token := successorFixture(t)
	s := f.o.Service
	var original model.TeamReportCorrection
	var consumption model.TeamReportCorrectionConsumption
	var failed model.TeamModelStep
	require.NoError(t, s.DB.First(&original, "id = ?", q.CorrectionID).Error)
	require.NoError(t, s.DB.First(&consumption, "id = ?", q.CorrectionID).Error)
	require.NoError(t, s.DB.First(&failed, "id = ?", q.OriginalStepID).Error)
	before, err := s.Read(t.Context(), f.o.Authorization.Owner, f.grant.RunID)
	require.NoError(t, err)
	g, activated, raw := activateSuccessor(t, f, q, token)
	_, err = s.AdmitToolOperation(t.Context(), f.o.Authorization.Owner, g.GrantID, g.Token, g.ClientInstanceID, "no-replay", "exec", []byte(`{"cmd":"forbidden"}`))
	require.Error(t, err)
	o, err := successorRelay(t, f, g, raw)
	require.NoError(t, err)
	require.NotNil(t, o.Authorization.ReportCorrection)
	require.Nil(t, o.Authorization.TransportRecovery)
	_, err = o.Reserve(t.Context(), f.info)
	require.NoError(t, err)
	repeated := &TeamRoleRelay{Service: s, Authorization: o.Authorization}
	_, err = repeated.Reserve(t.Context(), f.info)
	require.Error(t, err)
	recovered, err := callSuccessor(t, f, activated, token)
	require.NoError(t, err)
	require.Equal(t, "consumed", recovered.ReportCorrectionSuccessor.State)
	require.Equal(t, o.Step.ID, recovered.ReportCorrectionSuccessor.FirstModelStepID)
	require.NoError(t, o.BeginWireSend(t.Context(), "responses", o.Authorization.Request))
	require.Error(t, o.BeginWireSend(t.Context(), "responses", o.Authorization.Request))
	f.result.TestResults = []dto.TeamRoleTestResult{}
	good, err := common.Marshal(f.result)
	require.NoError(t, err)
	terminal, err := common.Marshal(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": string(good)}}}}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 10, "total_tokens": 20}})
	require.NoError(t, err)
	o.ObserveResponse(terminal)
	o.Billing.recordBilling(25, nil)
	require.NoError(t, o.Finish(t.Context()))
	after, err := s.Read(t.Context(), f.o.Authorization.Owner, f.grant.RunID)
	require.NoError(t, err)
	require.Equal(t, before.StartedModelSteps+1, after.StartedModelSteps)
	require.Equal(t, before.SettledQuota+25, after.SettledQuota)
	// Synthetic clock transition after successful completion, not production mutation.
	expired := time.Now().Unix() - 1
	require.NoError(t, s.DB.Model(&model.TeamReportCorrectionSuccessor{}).Where("id = ?", g.ReportCorrectionSuccessor.ID).Update("deadline", expired).Error)
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", g.GrantID).Update("expires_at", expired).Error)
	candidate, err := s.SubmitRoleResult(t.Context(), f.o.Authorization.Owner, f.grant.RunID, TeamRoleSubmitRequest{GrantID: g.GrantID, GrantToken: g.Token, ClientInstanceID: g.ClientInstanceID, ModelStepID: o.Step.ID, Result: good})
	require.NoError(t, err)
	require.NotEmpty(t, candidate.ID)
	var originalAfter model.TeamReportCorrection
	var consumptionAfter model.TeamReportCorrectionConsumption
	var failedAfter model.TeamModelStep
	require.NoError(t, s.DB.First(&originalAfter, "id = ?", q.CorrectionID).Error)
	require.NoError(t, s.DB.First(&consumptionAfter, "id = ?", q.CorrectionID).Error)
	require.NoError(t, s.DB.First(&failedAfter, "id = ?", q.OriginalStepID).Error)
	require.Equal(t, original, originalAfter)
	require.Equal(t, consumption, consumptionAfter)
	require.Equal(t, failed, failedAfter)
}

func TestTeamReportCorrectionSuccessorRejectsChangedAuthorityAndHistory(t *testing.T) {
	for _, name := range []string{"wrong_receipt", "wrong_token", "wrong_report", "different_key", "different_digest", "tool", "history", "revoked", "budget", "unknown_after_send"} {
		t.Run(name, func(t *testing.T) {
			f, q, token := successorFixture(t)
			s := f.o.Service
			switch name {
			case "wrong_receipt":
				q.ReceiptSequence++
			case "wrong_token":
				q.OriginalGrantToken = strings.Repeat("a1", 32)
			case "wrong_report":
				q.ReportDigest = TeamBytesDigest([]byte("different"))
			case "budget":
				require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", f.grant.TaskID).UpdateColumn("max_model_steps", 2).Error)
			}
			if name == "wrong_receipt" || name == "wrong_token" || name == "wrong_report" || name == "budget" {
				_, err := callSuccessor(t, f, q, token)
				require.Error(t, err)
				var n int64
				require.NoError(t, s.DB.Model(&model.TeamReportCorrectionSuccessor{}).Count(&n).Error)
				require.Zero(t, n)
				return
			}
			g, active, raw := activateSuccessor(t, f, q, token)
			if name == "different_key" {
				active.NewRequestKey = "another-key"
				_, err := callSuccessor(t, f, active, token)
				require.Error(t, err)
				return
			}
			if name == "different_digest" {
				active.NewClientCanonicalDigest = TeamBytesDigest([]byte("changed"))
				_, err := callSuccessor(t, f, active, token)
				require.Error(t, err)
				return
			}
			if name == "revoked" {
				require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", q.OriginalGrantID).Update("state", "revoked").Error)
			}
			if name == "tool" || name == "history" {
				var body map[string]json.RawMessage
				require.NoError(t, common.Unmarshal(raw, &body))
				if name == "tool" {
					body["tools"] = json.RawMessage(`[{"type":"function","name":"exec","parameters":{}}]`)
				} else {
					body["input"] = json.RawMessage(`[]`)
				}
				var err error
				raw, err = common.Marshal(body)
				require.NoError(t, err)
			}
			o, err := successorRelay(t, f, g, raw)
			if name != "unknown_after_send" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			_, err = o.Reserve(t.Context(), f.info)
			require.NoError(t, err)
			require.NoError(t, o.BeginWireSend(t.Context(), "responses", o.Authorization.Request))
			o.Billing.recordBilling(0, nil)
			require.NoError(t, o.Finish(t.Context()))
			observed, err := callSuccessor(t, f, active, token)
			require.NoError(t, err)
			require.Equal(t, "consumed", observed.ReportCorrectionSuccessor.State)
			_, err = successorRelay(t, f, g, raw)
			require.Error(t, err)
		})
	}
}

func TestTeamReportCorrectionSuccessorPreparedLeaseReplacementDoesNotFork(t *testing.T) {
	f, q, token := successorFixture(t)
	s := f.o.Service
	g, err := callSuccessor(t, f, q, token)
	require.NoError(t, err)
	expired := time.Now().Unix() - 1
	require.NoError(t, s.DB.Model(&model.TeamReportCorrectionSuccessor{}).Where("id = ?", g.ReportCorrectionSuccessor.ID).Update("deadline", expired).Error)
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", g.GrantID).Update("expires_at", expired).Error)
	q.ResumeGrantID, q.ResumeGrantToken = g.GrantID, token
	nextToken := strings.Repeat("e5", 32)
	next, err := callSuccessor(t, f, q, nextToken)
	require.NoError(t, err)
	require.Equal(t, g.ReportCorrectionSuccessor.ID, next.ReportCorrectionSuccessor.ID)
	require.NotEqual(t, g.GrantID, next.GrantID)
	repeat, err := callSuccessor(t, f, q, nextToken)
	require.NoError(t, err)
	require.Equal(t, next.GrantID, repeat.GrantID)
	q.ResumeGrantID, q.ResumeGrantToken = "", ""
	_, err = callSuccessor(t, f, q, token)
	require.Error(t, err)
	var n int64
	require.NoError(t, s.DB.Model(&model.TeamReportCorrectionSuccessor{}).Count(&n).Error)
	require.EqualValues(t, 1, n)
}
