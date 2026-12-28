package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func flowResultFixture(t *testing.T, kind, drift string) (TeamRunService, TeamOwner, *TeamFlowCheckExecutionPrepared, TeamRoleSubmitRequest) {
	t.Helper()
	s, owner, p, req, quote := flowExecutionFixture(t, kind)
	claim := claimFlowFixture(t, s, owner, p, req, quote)
	raw := flowRoleResultBody(t, p, claim)
	o, info := flowRelayFixture(t, s, owner, p, claim)
	_, err := o.Reserve(t.Context(), info)
	require.NoError(t, err)
	require.NoError(t, o.BeginWireSend(t.Context(), "responses", o.Authorization.Request))
	if drift == "version" {
		require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", p.Run.ID).Updates(map[string]any{"version": p.Run.Version + 1, "worker_epoch": p.Run.WorkerEpoch + 1}).Error)
	}
	if drift == "session" {
		require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", p.Run.ID).Update("session_id", "other-session").Error)
	}
	response, err := common.Marshal(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": string(raw)}}}}, "usage": map[string]int{"input_tokens": 10, "output_tokens": 1, "total_tokens": 11}})
	require.NoError(t, err)
	if drift != "unknown" {
		o.Billing.recordBilling(500, nil)
		o.ObserveResponse(response)
	}
	require.NoError(t, o.Finish(t.Context()))
	return s, owner, p, TeamRoleSubmitRequest{GrantID: claim.Grant.GrantID, GrantToken: claim.Grant.Token, ClientInstanceID: req.ClientInstanceID, ModelStepID: claim.StepID, Result: raw}
}

func flowRoleResultBody(t *testing.T, p *TeamFlowCheckExecutionPrepared, claim *dto.TeamFlowCheckClaim) []byte {
	t.Helper()
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: claim.Grant.TaskID, RoleKey: p.Task.RoleKey, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: p.Run.InputSnapshotID, ActivityKind: "discovery", Outcome: "delivered", Summary: "Read-only review of original execution facts", NextRecipient: model.TeamRoleAssistant, Evidence: []dto.TeamRoleEvidence{{Source: "context_receipt", Version: p.Check.FrozenInputDigest, ActualResultRef: "goal-patrol:" + p.Check.ReportID}}}
	var decision []byte
	if p.Check.Kind == TeamAssistantFlowCheck {
		decision, _ = common.Marshal(dto.TeamAssistantFlowEvaluation{Schema: "team-assistant-flow-evaluation/v1", CheckID: p.Check.ID, ReportID: p.Check.ReportID, InputDigest: p.Check.FrozenInputDigest, Quality: "needs_attention", EvidenceRefs: []string{"goal-patrol:" + p.Check.ReportID}, Findings: []dto.TeamFlowFinding{{FactRef: "goal-patrol:" + p.Check.ReportID, Status: "unknown", Owner: model.TeamRoleAssistant, NextAction: "inspect the original execution receipt", ResumeCondition: "original execution result is available"}}})
	} else {
		var frozen teamPatrolCompleteInput
		require.NoError(t, common.DecodeJsonStrict([]byte(p.report.ExpertInputJSON), &frozen))
		evaluation := teamPatrolRoleEvaluation{Schema: teamPatrolEvaluationV2, ReportID: p.Check.ReportID, InputDigest: p.Check.FrozenInputDigest, Quality: "good", EvidenceRefs: []string{"goal-patrol:" + p.Check.ReportID}, RequirementsDigest: frozen.RequirementsDigest}
		for _, item := range frozen.Requirements {
			evaluation.RequirementReviews = append(evaluation.RequirementReviews, dto.TeamPatrolRequirementReview{RequirementID: item.RequirementID, InputSHA256: item.InputSHA256, HandlingDigest: item.HandlingDigest, AssistantJudgment: "correct", Resolution: "resolved", Reason: "compared original evidence", EvidenceRefs: []string{item.EvidenceRefs[0]}})
		}
		decision, _ = common.Marshal(evaluation)
	}
	result.Decisions = []string{string(decision)}
	raw, err := common.Marshal(result)
	require.NoError(t, err)
	return raw
}

func prepareSiblingFlowFixture(t *testing.T, firstKind string) (TeamRunService, TeamOwner, *TeamFlowCheckExecutionPrepared, dto.TeamFlowCheckClaimRequest, model.TeamRoleQuote, *dto.TeamFlowCheckClaim, *model.TeamHandoffCandidate) {
	t.Helper()
	s, owner, first, result := flowResultFixture(t, firstKind, "none")
	kind := TeamAssistantFlowCheck
	if firstKind == kind {
		kind = TeamExpertFlowCheck
	}
	var check model.TeamGoalPatrolCheck
	require.NoError(t, s.DB.Where("canonical_root_id = ? AND report_id = ? AND kind = ?", first.Run.ID, first.Check.ReportID, kind).First(&check).Error)
	p, err := s.PrepareFlowCheckExecution(t.Context(), owner, first.Run.ID, check.ID, first.Run.ClientInstanceID)
	require.NoError(t, err)
	var quote model.TeamRoleQuote
	require.NoError(t, s.DB.Where("run_id = ? AND task_id = ?", first.Run.ID, first.Task.ID).First(&quote).Error)
	quote.ID, quote.TaskID, quote.Model, quote.ReasoningEffort = common.GetUUID(), p.Task.ID, p.Task.Model, p.Task.ReasoningEffort
	quote.EstimatedInputBytes = p.InputBytes
	req := dto.TeamFlowCheckClaimRequest{Schema: teamFlowClaimSchema, ClientInstanceID: first.Run.ClientInstanceID, ClaimKey: "sibling-flow-claim", GrantToken: strings.Repeat("b", 64)}
	claim := claimFlowFixture(t, s, owner, p, req, quote)
	candidate, err := s.SubmitRoleResult(t.Context(), owner, first.Run.ID, result)
	require.NoError(t, err)
	return s, owner, p, req, quote, claim, candidate
}

func TestTeamFlowExecutionSiblingACKPreservesFrozenClaim(t *testing.T) {
	for _, kind := range []string{TeamAssistantFlowCheck, TeamExpertFlowCheck} {
		for _, phase := range []string{"prepared", "authorized", "reserved"} {
			t.Run(kind+"/"+phase, func(t *testing.T) {
				s, owner, p, req, quote, claim, first := prepareSiblingFlowFixture(t, kind)
				var relay *TeamRoleRelay
				var info *relaycommon.RelayInfo
				if phase != "prepared" {
					relay, info = flowRelayFixture(t, s, owner, p, claim)
				}
				if phase == "reserved" {
					_, err := relay.Reserve(t.Context(), info)
					require.NoError(t, err)
				}
				firstReceipt := commitTeamRoleCandidate(t, s, TeamContextService{DB: s.DB}, owner, first)
				current, err := s.Read(t.Context(), owner, p.Run.ID)
				require.NoError(t, err)
				assert.Equal(t, firstReceipt.SnapshotID, current.InputSnapshotID)
				assert.NotEqual(t, p.Check.InputSnapshotID, current.InputSnapshotID)
				assert.Equal(t, p.Run.Version, current.Version)
				assert.Equal(t, p.Run.WorkerEpoch, current.WorkerEpoch)
				replay := claimFlowFixture(t, s, owner, p, req, quote)
				assert.Equal(t, phase == "reserved", replay.ReconciliationRequired)
				assert.Equal(t, claim.Grant, replay.Grant)
				assert.Equal(t, claim.MaxOutputTokens, replay.MaxOutputTokens)
				if phase == "prepared" {
					relay, info = flowRelayFixture(t, s, owner, p, replay)
				}
				if phase != "reserved" {
					_, err = relay.Reserve(t.Context(), info)
					require.NoError(t, err)
				}
				require.NoError(t, relay.BeginWireSend(t.Context(), "responses", relay.Authorization.Request))
				raw := flowRoleResultBody(t, p, claim)
				response, err := common.Marshal(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": string(raw)}}}}, "usage": map[string]int{"input_tokens": 10, "output_tokens": 1, "total_tokens": 11}})
				require.NoError(t, err)
				relay.Billing.recordBilling(500, nil)
				relay.ObserveResponse(response)
				require.NoError(t, relay.Finish(t.Context()))
				candidate, err := s.SubmitRoleResult(t.Context(), owner, p.Run.ID, TeamRoleSubmitRequest{GrantID: claim.Grant.GrantID, GrantToken: claim.Grant.Token, ClientInstanceID: req.ClientInstanceID, ModelStepID: claim.StepID, Result: raw})
				require.NoError(t, err)
				assert.Contains(t, string(candidate.Content), first.FlowCheckID)
				assert.Contains(t, string(candidate.Content), p.Check.ID)
				commitTeamRoleCandidate(t, s, TeamContextService{DB: s.DB}, owner, candidate)
				var checks []model.TeamGoalPatrolCheck
				require.NoError(t, s.DB.Where("canonical_root_id = ? AND report_id = ?", p.Run.ID, p.Check.ReportID).Find(&checks).Error)
				require.Len(t, checks, 2)
				for _, check := range checks {
					assert.Equal(t, "completed", check.State)
					assert.Positive(t, check.DocumentAcknowledgedAt)
				}
				after, err := s.Read(t.Context(), owner, p.Run.ID)
				require.NoError(t, err)
				assert.Equal(t, current.StartedModelSteps, after.StartedModelSteps)
				assert.Zero(t, after.ReservedQuota)
				assert.EqualValues(t, 1000, after.SettledQuota)
			})
		}
	}
}

func TestTeamFlowExecutionSiblingACKKeepsScopeAndReceiptFences(t *testing.T) {
	for _, field := range []string{"version", "worker_epoch", "session_id", "workspace_id", "workspace_epoch", "client_instance_id", "user_id", "answer_user_id", "receipt_envelope", "receipt_owner"} {
		t.Run(field, func(t *testing.T) {
			s, owner, p, _, _, claim, first := prepareSiblingFlowFixture(t, TeamAssistantFlowCheck)
			relay, info := flowRelayFixture(t, s, owner, p, claim)
			commitTeamRoleCandidate(t, s, TeamContextService{DB: s.DB}, owner, first)
			if field == "receipt_envelope" {
				require.NoError(t, s.DB.Model(&model.TeamContextReceipt{}).Where("id = ?", p.Check.InputSnapshotID).Update("envelope_json", `{}`).Error)
			} else if field == "receipt_owner" {
				require.NoError(t, s.DB.Model(&model.TeamContextReceipt{}).Where("id = ?", p.Check.InputSnapshotID).Update("answer_user_id", owner.AnswerUserID+"-other").Error)
			} else {
				var value any = "changed"
				if field == "version" || field == "worker_epoch" || field == "user_id" {
					value = 999
				}
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", p.Run.ID).Update(field, value).Error)
			}
			_, err := relay.Reserve(t.Context(), info)
			require.Error(t, err)
			var step model.TeamModelStep
			require.NoError(t, s.DB.First(&step, "id = ?", claim.StepID).Error)
			assert.Equal(t, "prepared", step.State)
			assert.Zero(t, step.SentAt)
		})
	}
}

func TestTeamFlowResultRealRelaySubmissionAndACK(t *testing.T) {
	for _, kind := range []string{TeamAssistantFlowCheck, TeamExpertFlowCheck} {
		for _, drift := range []string{"none", "version"} {
			t.Run(kind+"/"+drift, func(t *testing.T) {
				s, owner, p, req := flowResultFixture(t, kind, drift)
				before, err := s.Read(t.Context(), owner, p.Run.ID)
				require.NoError(t, err)
				candidate, err := s.SubmitRoleResult(t.Context(), owner, p.Run.ID, req)
				require.NoError(t, err)
				require.Equal(t, teamFlowHandoffKind, candidate.Kind)
				view, err := s.ListFlowChecks(t.Context(), owner, p.Run.ID)
				require.NoError(t, err)
				for _, item := range view.Items {
					if item.ID == p.Check.ID {
						assert.False(t, item.CheckPerformed)
					}
				}
				repeat, err := s.SubmitRoleResult(t.Context(), owner, p.Run.ID, req)
				require.NoError(t, err)
				assert.Equal(t, candidate.ID, repeat.ID)
				receipt := commitTeamRoleCandidate(t, s, TeamContextService{DB: s.DB}, owner, candidate)
				var check model.TeamGoalPatrolCheck
				require.NoError(t, s.DB.First(&check, "id = ?", p.Check.ID).Error)
				assert.Equal(t, "completed", check.State)
				assert.Equal(t, receipt.SnapshotID, check.DocumentReceiptID)
				view, err = s.ListFlowChecks(t.Context(), owner, p.Run.ID)
				require.NoError(t, err)
				for _, item := range view.Items {
					if item.ID == p.Check.ID {
						assert.True(t, item.CheckPerformed)
						assert.Equal(t, "none", item.Authorization)
					}
				}
				after, err := s.Read(t.Context(), owner, p.Run.ID)
				require.NoError(t, err)
				assert.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
				assert.Equal(t, before.SettledQuota, after.SettledQuota)
				assert.Equal(t, before.EventSequence, after.EventSequence)
				assert.Equal(t, before.State, after.State)
				repeat, err = s.SubmitRoleResult(t.Context(), owner, p.Run.ID, req)
				require.NoError(t, err)
				assert.Equal(t, "accepted", repeat.State)
			})
		}
	}
}

func TestTeamFlowResultUnknownAndForeignScopeDenied(t *testing.T) {
	for _, mode := range []string{"unknown", "session", "forged_result", "wrong_token"} {
		t.Run(mode, func(t *testing.T) {
			s, owner, p, req := flowResultFixture(t, TeamAssistantFlowCheck, mode)
			if mode == "forged_result" {
				var result dto.TeamRoleResult
				require.NoError(t, common.Unmarshal(req.Result, &result))
				result.Summary = "fabricated"
				req.Result, _ = common.Marshal(result)
			}
			if mode == "wrong_token" {
				req.GrantToken = strings.Repeat("b", 64)
			}
			_, err := s.SubmitRoleResult(t.Context(), owner, p.Run.ID, req)
			require.Error(t, err)
			var n int64
			require.NoError(t, s.DB.Model(&model.TeamRoleSubmission{}).Where("task_id = ?", p.Task.ID).Count(&n).Error)
			assert.Zero(t, n)
		})
	}
}

func advanceFlowDocumentFixture(t *testing.T, s TeamRunService, owner TeamOwner, runID string) {
	t.Helper()
	run, err := s.Read(t.Context(), owner, runID)
	require.NoError(t, err)
	ctxs := TeamContextService{DB: s.DB}
	base, err := ctxs.Read(t.Context(), owner, run.InputSnapshotID)
	require.NoError(t, err)
	var env dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &env))
	var doc map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(env.Handoff.Content), &doc))
	doc["ordinary_progress"] = json.RawMessage(`{"preserve":"new ordinary content"}`)
	doc["revision"], _ = common.Marshal(env.Handoff.Revision + 1)
	doc["last_commit_id"], _ = common.Marshal(common.GetUUID())
	doc["parent_digest"], _ = common.Marshal(env.Handoff.PayloadDigest)
	delete(doc, "payload_digest")
	body, _ := common.Marshal(doc)
	digest, err := TeamHandoffDigest(body)
	require.NoError(t, err)
	doc["payload_digest"], _ = common.Marshal(digest)
	body, _ = common.Marshal(doc)
	env.BaseContextReceiptID = base.ID
	env.BaseDigest = base.Digest
	env.IdempotencyKey = common.GetUUID()
	env.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: base.ID}
	env.Handoff.Revision++
	env.Handoff.Content = string(body)
	env.Handoff.PayloadDigest = digest
	env.Handoff.FileDigest = TeamBytesDigest(body)
	receipt, err := ctxs.Submit(t.Context(), owner, encodeTeamContext(t, env))
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", runID).Updates(map[string]any{"input_snapshot_id": receipt.SnapshotID, "version": run.Version + 1, "worker_epoch": run.WorkerEpoch + 1}).Error)
}

func TestTeamFlowResultDocumentRebasePreservesEvidenceAndOrdinaryContent(t *testing.T) {
	s, owner, p, req := flowResultFixture(t, TeamAssistantFlowCheck, "none")
	first, err := s.SubmitRoleResult(t.Context(), owner, p.Run.ID, req)
	require.NoError(t, err)
	var initial model.TeamRoleSubmission
	require.NoError(t, s.DB.First(&initial, "task_id = ?", p.Task.ID).Error)
	advanceFlowDocumentFixture(t, s, owner, p.Run.ID)
	second, err := s.SubmitRoleResult(t.Context(), owner, p.Run.ID, req)
	require.NoError(t, err)
	assert.NotEqual(t, first.ID, second.ID)
	assert.Equal(t, first.ID, second.SupersedesCandidateID)
	assert.Contains(t, string(second.Content), "new ordinary content")
	receipt := commitTeamRoleCandidate(t, s, TeamContextService{DB: s.DB}, owner, second)
	assert.NotEmpty(t, receipt.SnapshotID)
	var final model.TeamRoleSubmission
	require.NoError(t, s.DB.First(&final, "id = ?", initial.ID).Error)
	assert.Equal(t, initial.ResultJSON, final.ResultJSON)
	assert.Equal(t, initial.ResultDigest, final.ResultDigest)
	assert.Equal(t, initial.ModelStepID, final.ModelStepID)
	var original model.TeamHandoffCandidate
	require.NoError(t, s.DB.First(&original, "id = ?", first.ID).Error)
	assert.Equal(t, first.Content, original.Content)
	assert.Equal(t, "superseded", original.State)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("flow_check_id = ?", p.Check.ID).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestTeamFlowResultExpiredGrantStillCollectsOriginalEvidence(t *testing.T) {
	s, owner, p, req := flowResultFixture(t, TeamAssistantFlowCheck, "version")
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", req.GrantID).Update("expires_at", time.Now().Unix()-1).Error)
	candidate, err := s.SubmitRoleResult(t.Context(), owner, p.Run.ID, req)
	require.NoError(t, err)
	require.NotNil(t, candidate)
}

func commitFlowReceiptWithoutACK(t *testing.T, s TeamRunService, owner TeamOwner, c *model.TeamHandoffCandidate) *dto.TeamContextReceipt {
	t.Helper()
	contexts := TeamContextService{DB: s.DB}
	base, err := contexts.Read(t.Context(), owner, c.BaseReceiptID)
	require.NoError(t, err)
	var env dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &env))
	env.BaseContextReceiptID, env.BaseDigest = base.ID, base.Digest
	env.IdempotencyKey = "flow-local-" + c.ID
	env.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: base.ID}
	env.Handoff = dto.TeamContextHandoff{Epoch: env.Handoff.Epoch, Revision: env.Handoff.Revision + 1, Content: string(c.Content), PayloadDigest: c.PayloadDigest, FileDigest: c.FileDigest}
	receipt, err := contexts.Submit(t.Context(), owner, encodeTeamContext(t, env))
	require.NoError(t, err)
	return receipt
}

func TestTeamFlowResultACKRaceKeepsResultAndRebasesWithoutModel(t *testing.T) {
	s, owner, p, req := flowResultFixture(t, TeamExpertFlowCheck, "none")
	candidate, err := s.SubmitRoleResult(t.Context(), owner, p.Run.ID, req)
	require.NoError(t, err)
	receipt := commitFlowReceiptWithoutACK(t, s, owner, candidate)
	// A separately accepted ordinary continuation advances the run after the
	// local write but before this check's ACK. It retains the written audit.
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", p.Run.ID).Updates(map[string]any{"input_snapshot_id": receipt.SnapshotID, "version": p.Run.Version + 1}).Error)
	advanceFlowDocumentFixture(t, s, owner, p.Run.ID)
	requireTeamContextError(t, s.AcceptHandoff(t.Context(), owner, p.Run.ID, candidate.ID, candidate.CommitID, receipt.SnapshotID), "team_flow_document_rebase_required")
	var check model.TeamGoalPatrolCheck
	require.NoError(t, s.DB.First(&check, "id = ?", p.Check.ID).Error)
	assert.Equal(t, "document_rebase_required", check.State)
	assert.NotEmpty(t, check.ResultJSON)
	assert.Zero(t, check.DocumentAcknowledgedAt)
	before, err := s.Read(t.Context(), owner, p.Run.ID)
	require.NoError(t, err)
	rebased, err := s.SubmitRoleResult(t.Context(), owner, p.Run.ID, req)
	require.NoError(t, err)
	assert.Equal(t, candidate.ID, rebased.SupersedesCandidateID)
	assert.Contains(t, string(rebased.Content), "new ordinary content")
	commitTeamRoleCandidate(t, s, TeamContextService{DB: s.DB}, owner, rebased)
	after, err := s.Read(t.Context(), owner, p.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	assert.Equal(t, before.SettledQuota, after.SettledQuota)
	assert.Equal(t, before.ReservedQuota, after.ReservedQuota)
}

func TestTeamFlowResultFrozenTaskAndScopeRemainStrict(t *testing.T) {
	for _, field := range []string{"task_version", "task_spec", "task_state", "session_id", "workspace_id", "workspace_epoch", "client_instance_id", "answer_user_id"} {
		t.Run(field, func(t *testing.T) {
			s, owner, p, req := flowResultFixture(t, TeamAssistantFlowCheck, "none")
			switch field {
			case "task_version":
				require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", p.Task.ID).Update("version", 999).Error)
			case "task_spec":
				require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", p.Task.ID).Update("specification", `{}`).Error)
			case "task_state":
				require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", p.Task.ID).Update("state", "canceled").Error)
			default:
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", p.Run.ID).Update(field, "changed").Error)
			}
			candidate, err := s.SubmitRoleResult(t.Context(), owner, p.Run.ID, req)
			if field == "task_state" {
				require.NoError(t, err)
				assert.NotNil(t, candidate)
			} else {
				require.Error(t, err)
			}
		})
	}
}
