package service

import (
	"context"
	"errors"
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

type patrolRoleResultState struct {
	patrolExpertFixture
	grant *dto.TeamExecutionGrant
}

// Uses the real producer, reservation admission, input factory and grant.
// The upstream response is local fixture data, not a paid model call.
func patrolRoleResultFixture(t *testing.T, quality string) (patrolRoleResultState, dto.TeamRoleResult) {
	t.Helper()
	s, owner, run, report, grant := admittedPatrolFixture(t)
	var task model.TeamTask
	require.NoError(t, s.DB.First(&task, "id = ?", grant.TaskID).Error)
	f := patrolRoleResultState{patrolExpertFixture: patrolExpertFixture{s: s, owner: owner, run: *run, report: report, task: task}, grant: grant}
	prepared, err := f.s.ReadRoleBundle(context.Background(), f.owner, f.run.ID, f.task.ID)
	require.NoError(t, err)
	evaluation := teamPatrolRoleEvaluation{Schema: "team-goal-patrol-evaluation/v1", ReportID: f.report.ID, InputDigest: f.report.ExpertInputDigest, Quality: quality, Findings: []string{}, NextActions: []string{}, EvidenceRefs: []string{"goal-patrol:" + f.report.ID}}
	var frozen teamPatrolCompleteInput
	require.NoError(t, common.DecodeJsonStrict([]byte(f.report.ExpertInputJSON), &frozen))
	if frozen.Schema == teamPatrolInputV2 {
		evaluation.Schema, evaluation.RequirementsDigest = teamPatrolEvaluationV2, frozen.RequirementsDigest
		for _, item := range frozen.Requirements {
			evaluation.RequirementReviews = append(evaluation.RequirementReviews, dto.TeamPatrolRequirementReview{RequirementID: item.RequirementID, InputSHA256: item.InputSHA256, HandlingDigest: item.HandlingDigest, AssistantJudgment: "correct", Resolution: "resolved", Reason: "fixture evaluation compares the frozen original requirement and persisted handling evidence", EvidenceRefs: []string{item.EvidenceRefs[0]}})
		}
	}
	if quality != "good" {
		evaluation.Findings = []string{"business and implementation boundaries require reconciliation"}
		evaluation.NextActions = []string{"assistant reconciles the recorded design boundary"}
	}
	body, err := common.Marshal(evaluation)
	require.NoError(t, err)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.task.ID, RoleKey: f.task.RoleKey, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: prepared.Bundle.InputSnapshotID, ActivityKind: prepared.Bundle.ActivityKind, Outcome: "delivered", Summary: "Project evaluation with the complete frozen input", Decisions: []string{string(body)}, NextRecipient: model.TeamRoleAssistant, Evidence: []dto.TeamRoleEvidence{{Source: "context_receipt", Version: f.report.ExpertInputDigest, ActualResultRef: "goal-patrol:" + f.report.ID}}}
	return f, result
}

func finishPatrolRoleResult(t *testing.T, f patrolRoleResultState, result dto.TeamRoleResult) TeamRoleSubmitRequest {
	t.Helper()
	ctx := context.Background()
	grant := f.grant
	meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: f.run.ID, TaskID: grant.TaskID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: f.run.ClientInstanceID, ModelStepIdempotencyKey: "patrol-typed-step", BundleDigest: grant.BundleDigest}
	request, err := common.Marshal(map[string]any{"model": grant.Model, "reasoning": map[string]any{"effort": grant.ReasoningEffort}, "input": "evaluate the complete frozen project context"})
	require.NoError(t, err)
	a, err := f.s.AuthorizeRoleRelay(ctx, f.owner, meta, request)
	require.NoError(t, err)
	require.Contains(t, waitPolicyInstructions(t, a.Request), teamIncrementalSchedulingInstruction)
	o := &TeamRoleRelay{Service: f.s, Authorization: a}
	info := &relaycommon.RelayInfo{UserId: f.owner.UserID, AnswerUserID: f.owner.AnswerUserID, OriginModelName: grant.Model, ReasoningEffort: grant.ReasoningEffort, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
	_, err = o.Reserve(ctx, info)
	require.NoError(t, err)
	require.NoError(t, o.BeginWireSend(ctx, "responses", o.Authorization.Request))
	o.Billing.recordBilling(1, nil)
	raw, err := common.Marshal(result)
	require.NoError(t, err)
	response, err := common.Marshal(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": string(raw)}}}}, "usage": map[string]int{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}})
	require.NoError(t, err)
	o.ObserveResponse(response)
	require.NoError(t, o.Finish(ctx))
	return TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: f.run.ClientInstanceID, ModelStepID: o.Step.ID, Result: raw}
}

func TestTeamPatrolRoleEvaluationCommitsThroughExistingHandoff(t *testing.T) {
	for _, quality := range []string{"good", "needs_attention", "blocked"} {
		t.Run(quality, func(t *testing.T) {
			f, result := patrolRoleResultFixture(t, quality)
			request := finishPatrolRoleResult(t, f, result)
			candidate, err := f.s.SubmitRoleResult(context.Background(), f.owner, f.run.ID, request)
			require.NoError(t, err)
			require.Equal(t, "role_result", candidate.Kind)
			var report model.TeamGoalPatrolReport
			require.NoError(t, f.s.DB.First(&report, "id = ?", f.report.ID).Error)
			assert.Equal(t, quality, report.Quality)
			assert.Equal(t, "completed", report.ExpertState)
			assert.Equal(t, request.ModelStepID, report.ExpertModelStepID)
			var stored TeamGoalPatrolExpertResult
			require.NoError(t, common.DecodeJsonStrict([]byte(report.ExpertResultJSON), &stored))
			assert.Equal(t, teamPatrolEvaluationV2, stored.EvaluationSchema)
			assert.NotEmpty(t, stored.RequirementReviews)
			assert.Empty(t, report.GoalReceiptID, "server evaluation is not a client file commit")
			var doc map[string]any
			require.NoError(t, common.Unmarshal([]byte(candidate.Content), &doc))
			assert.Contains(t, doc["goal_patrol_audits"], f.report.ID)
			deliveries := doc["deliveries"].(map[string]any)
			assert.Equal(t, "evaluation_recorded", deliveries[f.task.TaskKey].(map[string]any)["state"])
			first, err := f.s.SubmitRoleResult(context.Background(), f.owner, f.run.ID, request)
			require.NoError(t, err)
			assert.Equal(t, candidate.ID, first.ID)
			committed := commitTeamRoleCandidate(t, f.s, TeamContextService{DB: f.s.DB}, f.owner, candidate)
			require.NoError(t, f.s.DB.First(&report, "id = ?", f.report.ID).Error)
			assert.Equal(t, committed.SnapshotID, report.GoalReceiptID)
			assert.Equal(t, candidate.CommitID, report.GoalCommitID)
			var receipt model.TeamContextReceipt
			require.NoError(t, f.s.DB.First(&receipt, "id = ?", report.GoalReceiptID).Error)
			var envelope dto.TeamContextEnvelope
			require.NoError(t, common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope))
			var handoff struct {
				Audits map[string]teamPatrolHandoffAudit `json:"goal_patrol_audits"`
			}
			require.NoError(t, common.Unmarshal([]byte(envelope.Handoff.Content), &handoff))
			var expectedEvaluation teamPatrolRoleEvaluation
			require.NoError(t, common.DecodeJsonStrict([]byte(result.Decisions[0]), &expectedEvaluation))
			require.Contains(t, handoff.Audits, report.ID)
			assert.Equal(t, expectedEvaluation, handoff.Audits[report.ID].Evaluation, "local authoritative receipt must retain every review and every field exactly")
			var task model.TeamTask
			require.NoError(t, f.s.DB.First(&task, "id = ?", f.task.ID).Error)
			assert.Equal(t, "succeeded", task.State, "read-only evaluation needs no recursive review task")
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamGap{}).Where("run_id = ? AND task_id = ? AND resolution_owner = ? AND state = ?", f.run.ID, f.task.ID, model.TeamRoleAssistant, "open").Count(&count).Error)
			if quality == "good" {
				assert.Zero(t, count)
			} else {
				assert.EqualValues(t, 1, count)
			}
			require.NoError(t, f.s.DB.Model(&model.TeamExpertEscalation{}).Count(&count).Error)
			assert.Zero(t, count, "hourly patrol is independent from ordinary help quota")
			require.NoError(t, f.s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", f.run.ID, "goal.patrol_expert_result").Count(&count).Error)
			assert.EqualValues(t, 1, count)
			recovered, err := f.s.SubmitRoleResult(context.Background(), f.owner, f.run.ID, request)
			require.NoError(t, err)
			assert.Equal(t, "accepted", recovered.State)
		})
	}
}

func TestTeamPatrolRoleEvaluationRejectsUnboundMeaning(t *testing.T) {
	for _, name := range []string{"natural language", "duplicate field", "unknown field", "wrong report", "wrong input", "invented evidence", "v1 downgrade", "missing requirement"} {
		t.Run(name, func(t *testing.T) {
			f, result := patrolRoleResultFixture(t, "good")
			var evaluation map[string]any
			require.NoError(t, common.Unmarshal([]byte(result.Decisions[0]), &evaluation))
			switch name {
			case "natural language":
				result.Decisions[0] = "Everything looks good."
			case "duplicate field":
				result.Decisions[0] = `{"quality":"blocked",` + result.Decisions[0][1:]
			case "v1 downgrade":
				evaluation["schema"] = "team-goal-patrol-evaluation/v1"
				delete(evaluation, "requirements_digest")
				delete(evaluation, "requirement_reviews")
				body, e := common.Marshal(evaluation)
				require.NoError(t, e)
				result.Decisions[0] = string(body)
			case "missing requirement":
				evaluation["requirement_reviews"] = []any{}
				body, e := common.Marshal(evaluation)
				require.NoError(t, e)
				result.Decisions[0] = string(body)
			default:
				switch name {
				case "unknown field":
					evaluation["overwrite_goal"] = true
				case "wrong report":
					evaluation["report_id"] = common.GetUUID()
				case "wrong input":
					evaluation["input_digest"] = TeamBytesDigest([]byte("other"))
				case "invented evidence":
					evaluation["evidence_refs"] = []string{"operation:never-executed"}
				}
				raw, err := common.Marshal(evaluation)
				require.NoError(t, err)
				result.Decisions[0] = string(raw)
			}
			request := finishPatrolRoleResult(t, f, result)
			_, err := f.s.SubmitRoleResult(context.Background(), f.owner, f.run.ID, request)
			require.Error(t, err)
			var report model.TeamGoalPatrolReport
			require.NoError(t, f.s.DB.First(&report, "id = ?", f.report.ID).Error)
			assert.Equal(t, "pending", report.ExpertState)
			assert.Empty(t, report.GoalReceiptID)
		})
	}
}

func TestTeamPatrolRoleEvaluationCandidateFailureRollsBackReport(t *testing.T) {
	f, result := patrolRoleResultFixture(t, "good")
	request := finishPatrolRoleResult(t, f, result)
	const callback = "test:patrol-handoff-event-failure"
	require.NoError(t, f.s.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if event, ok := tx.Statement.Dest.(*model.TeamRunEvent); ok && event.Kind == "handoff.proposed" {
			tx.AddError(errors.New("fixture handoff event failure"))
		}
	}))
	t.Cleanup(func() { require.NoError(t, f.s.DB.Callback().Create().Remove(callback)) })
	_, err := f.s.SubmitRoleResult(context.Background(), f.owner, f.run.ID, request)
	require.ErrorContains(t, err, "fixture handoff event failure")
	var report model.TeamGoalPatrolReport
	require.NoError(t, f.s.DB.First(&report, "id = ?", f.report.ID).Error)
	assert.Equal(t, "pending", report.ExpertState)
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamRoleSubmission{}).Where("task_id = ?", f.task.ID).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, f.s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", f.run.ID, "goal.patrol_expert_result").Count(&count).Error)
	assert.Zero(t, count)
}

func TestTeamPatrolRoleEvaluationRequiresActualOuterTerminal(t *testing.T) {
	for _, name := range []string{"forged outer result", "partial response", "newer unsuccessful step"} {
		t.Run(name, func(t *testing.T) {
			f, result := patrolRoleResultFixture(t, "good")
			request := finishPatrolRoleResult(t, f, result)
			switch name {
			case "forged outer result":
				result.Summary = "client text that never appeared in the completed model response"
				var err error
				request.Result, err = common.Marshal(result)
				require.NoError(t, err)
			case "partial response":
				require.NoError(t, f.s.DB.Model(&model.TeamModelStep{}).Where("id = ?", request.ModelStepID).Update("state", "unknown").Error)
			case "newer unsuccessful step":
				later := model.TeamModelStep{ID: common.GetUUID(), RunID: f.run.ID, TaskID: f.task.ID, GrantID: request.GrantID, Sequence: 2, IdempotencyKey: "later-failed", State: "failed"}
				require.NoError(t, f.s.DB.Create(&later).Error)
			}
			_, err := f.s.SubmitRoleResult(context.Background(), f.owner, f.run.ID, request)
			require.Error(t, err)
			var report model.TeamGoalPatrolReport
			require.NoError(t, f.s.DB.First(&report, "id = ?", f.report.ID).Error)
			assert.Equal(t, "pending", report.ExpertState)
			assert.Empty(t, report.ExpertResultDigest)
		})
	}
}

func TestTeamPatrolV2CannotUseLegacyResultEndpoint(t *testing.T) {
	f, result := patrolRoleResultFixture(t, "good")
	legacy := TeamGoalPatrolExpertResult{RunID: f.run.ID, ReportID: f.report.ID, Model: f.task.Model, Quality: "good", Summary: "unreviewed legacy summary"}
	_, err := f.s.RecordTeamGoalPatrolExpertResult(context.Background(), f.owner, legacy)
	requireTeamContextError(t, err, "team_patrol_result_conflict")
	request := finishPatrolRoleResult(t, f, result)
	_, err = f.s.SubmitRoleResult(context.Background(), f.owner, f.run.ID, request)
	require.NoError(t, err)
	var report model.TeamGoalPatrolReport
	require.NoError(t, f.s.DB.First(&report, "id = ?", f.report.ID).Error)
	require.NoError(t, common.Unmarshal([]byte(report.ExpertResultJSON), &legacy))
	legacy.RunID = f.run.ID
	_, err = f.s.RecordTeamGoalPatrolExpertResult(context.Background(), f.owner, legacy)
	requireTeamContextError(t, err, "team_patrol_result_conflict") // V2 cannot replay through the legacy endpoint either.
}

func TestTeamPatrolHistoricalV1ReservationAndHandoffRemainCompatible(t *testing.T) {
	s, _, owner, run := newPatrolProducerFixture(t, nil)
	_, err := s.PatrolTeamGoals(context.Background(), 16)
	require.NoError(t, err)
	var report model.TeamGoalPatrolReport
	require.NoError(t, s.DB.First(&report, "run_id = ?", run.ID).Error)
	var frozen teamPatrolCompleteInput
	require.NoError(t, common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &frozen))
	// Reconstruct a previously persisted v1 reservation, not a downgraded new
	// model answer. Its frozen input identity determines the output contract.
	frozen.Schema, frozen.Requirements, frozen.RequirementsDigest, frozen.RequirementEvidence = "team-goal-patrol-input/v1", nil, "", nil
	frozen.CoverageDigest, frozen.CoverageCount, frozen.ReusedCoverageCount = "", 0, 0
	report.ExpertCoverageJSON, report.ExpertCoverageDigest = "", ""
	input, err := common.Marshal(frozen)
	require.NoError(t, err)
	report.ExpertInputJSON, report.ExpertInputDigest = model.TeamDocument(input), TeamBytesDigest(input)
	require.NoError(t, s.DB.Save(&report).Error)
	_, err = s.AdmitTeamPatrolReservation(context.Background(), owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID, func(string) error { return nil })
	require.NoError(t, err)
	_, err = s.PrepareRoleBundleFromPlan(context.Background(), owner, run.ID, report.ExpertScheduledTaskID, "legacy-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	require.NoError(t, s.BindTeamGoalPatrolExpertTask(context.Background(), owner, run.ID, report.ID, report.ExpertScheduledTaskID))
	grant, err := s.IssueGrant(context.Background(), owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID)
	require.NoError(t, err)
	var task model.TeamTask
	require.NoError(t, s.DB.First(&task, "id = ?", grant.TaskID).Error)
	f := patrolRoleResultState{patrolExpertFixture: patrolExpertFixture{s: s, owner: owner, run: *run, report: report, task: task}, grant: grant}
	prepared, err := s.ReadRoleBundle(context.Background(), owner, run.ID, task.ID)
	require.NoError(t, err)
	assert.Contains(t, prepared.Bundle.Contract.Outputs[0], "team-goal-patrol-evaluation/v1")
	evaluation := teamPatrolRoleEvaluation{Schema: "team-goal-patrol-evaluation/v1", ReportID: report.ID, InputDigest: report.ExpertInputDigest, Quality: "good", Findings: []string{}, NextActions: []string{}, EvidenceRefs: []string{"goal-patrol:" + report.ID}}
	raw, err := common.Marshal(evaluation)
	require.NoError(t, err)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: task.RoleKey, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: prepared.Bundle.InputSnapshotID, ActivityKind: prepared.Bundle.ActivityKind, Outcome: "delivered", Summary: "historical v1 evaluation", Decisions: []string{string(raw)}, NextRecipient: model.TeamRoleAssistant, Evidence: []dto.TeamRoleEvidence{{Source: "context_receipt", Version: report.ExpertInputDigest, ActualResultRef: "goal-patrol:" + report.ID}}}
	request := finishPatrolRoleResult(t, f, result)
	candidate, err := s.SubmitRoleResult(context.Background(), owner, run.ID, request)
	require.NoError(t, err)
	committed := commitTeamRoleCandidate(t, s, TeamContextService{DB: s.DB}, owner, candidate)
	require.NoError(t, s.DB.First(&report, "id = ?", report.ID).Error)
	assert.Equal(t, committed.SnapshotID, report.GoalReceiptID)
	assert.NotContains(t, string(report.ExpertResultJSON), "requirement_reviews")
}
