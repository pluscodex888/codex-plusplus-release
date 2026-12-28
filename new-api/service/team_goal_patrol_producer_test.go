package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setPatrolObjectiveDigest(t *testing.T, e *dto.TeamContextEnvelope) {
	t.Helper()
	e.Objectives.Digest = ""
	body, err := common.Marshal(e.Objectives)
	require.NoError(t, err)
	e.Objectives.Digest, err = TeamJSONDigest(body)
	require.NoError(t, err)
}

func newPatrolProducerFixture(t *testing.T, change func(*dto.TeamContextEnvelope)) (TeamRunService, TeamContextService, TeamOwner, *model.TeamRun) {
	t.Helper()
	s, c, owner, e, old := teamRunFixture(t)
	seedTeamPatrolActivity(t, s.DB, owner.UserID, time.Now().Unix())
	require.NoError(t, s.DB.AutoMigrate(&model.TeamPlannerAttempt{}, &model.TeamRoleSubmission{}))
	e.Objectives = dto.TeamObjectiveContext{SchemaVersion: 1, Revision: 1, LongTerm: "original long goal", MidTerm: "original mid goal", ShortTerm: "original short goal", BusinessDesignRefs: []string{"business.md"}, TechnicalDesignRefs: []string{"technical.md"}}
	e.FileContext = []dto.TeamContextFile{{Path: "business.md", State: "loaded", Body: "完整业务设计\n原文，不概括"}, {Path: "technical.md", State: "loaded", Body: "完整技术设计\n接口边界"}}
	for i := range e.FileContext {
		e.FileContext[i].Digest = TeamBytesDigest([]byte(e.FileContext[i].Body))
	}
	if change != nil {
		change(&e)
	}
	setPatrolObjectiveDigest(t, &e)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = old.SnapshotID, old.Digest, "patrol-original"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: old.SnapshotID}
	receipt, err := c.Submit(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	accepted, _ := startTeamRun(t, s, owner, receipt)
	acceptTeamPlan(t, s, c, owner, e, receipt, accepted)
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", accepted.RunID).Update("created_at", time.Now().Add(-time.Hour-time.Second).Unix()).Error)
	run, err := s.Read(context.Background(), owner, accepted.RunID)
	require.NoError(t, err)
	return s, c, owner, run
}

func TestTeamPatrolProducerQueuesFrozenTaskWithoutCallingExpert(t *testing.T) {
	constraint := dto.TeamContextFile{Path: "CONSTRAINTS.md", State: "loaded", Body: "项目限制：只能修改当前项目，完整保留原始目标。"}
	constraint.Digest = TeamBytesDigest([]byte(constraint.Body))
	s, _, owner, run := newPatrolProducerFixture(t, func(e *dto.TeamContextEnvelope) {
		e.Constraints = []dto.TeamContextFile{constraint}
	})
	for i := 0; i < 3; i++ {
		require.NoError(t, s.DB.Create(&model.TeamExpertEscalation{ID: common.GetUUID(), CandidateKey: common.GetUUID(), OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, State: "diagnosed", CreatedAt: time.Now().Unix()}).Error)
	}
	before := run.State
	now := time.Now().Unix()
	result, err := s.patrolTeamGoalsAt(context.Background(), 128, now)
	require.NoError(t, err)
	assert.Equal(t, 1, result.ReportsCreated)
	var report model.TeamGoalPatrolReport
	require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
	assert.Equal(t, teamPatrolExecutionContractPending, report.ExpertQueueState)
	assert.Equal(t, "pending", report.ExpertState)
	assert.Equal(t, TeamBytesDigest([]byte(report.ExpertInputJSON)), report.ExpertInputDigest)
	var spec dto.TeamPlannedTask
	require.NoError(t, common.DecodeJsonStrict([]byte(report.ExpertTaskSpecJSON), &spec))
	task := reservedPatrolTaskFixture(*run, report)
	assert.Equal(t, "pending", task.State)
	assert.Equal(t, "gpt-6-astra", task.Model)
	assert.Equal(t, "xhigh", task.ReasoningEffort)
	assert.Equal(t, 1, spec.MaxModelSteps)
	assert.Equal(t, teamGoalPatrolTask, spec.Purpose)
	var queuedTasks int64
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", task.ID).Count(&queuedTasks).Error)
	assert.Zero(t, queuedTasks, "a reservation must not become an ordinary project task")
	assert.Empty(t, report.ExpertTaskID, "queued identity is not a sent/bundle-bound claim")
	assert.Empty(t, report.ExpertModelStepID)
	var input teamPatrolCompleteInput
	require.NoError(t, common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input))
	assert.Equal(t, "original long goal", input.Original.Objectives.LongTerm)
	require.Len(t, input.Current.Documents, 2)
	assert.Equal(t, "完整业务设计\n原文，不概括", input.Current.Documents[0].File.Body)
	assert.Equal(t, []dto.TeamContextFile{constraint}, input.Original.Constraints)
	assert.Equal(t, []dto.TeamContextFile{constraint}, input.Current.Constraints)
	assert.NotEmpty(t, input.Original.UserInput)
	assert.NotEmpty(t, input.Tasks)
	requireTeamContextError(t, ValidateExpertTaskClaimLocked(s.DB, *run, task), "team_patrol_dispatch_pending")
	_, err = s.IssueGrant(context.Background(), owner, run.ID, task.ID, run.ClientInstanceID)
	require.Error(t, err, "a reserved identity has no grantable task")
	for _, table := range []any{&model.TeamGrant{}, &model.TeamModelStep{}, &model.TeamRoleRelayAttempt{}} {
		var count int64
		require.NoError(t, s.DB.Model(table).Count(&count).Error)
		assert.Zero(t, count)
	}
	var helps int64
	require.NoError(t, s.DB.Model(&model.TeamExpertEscalation{}).Count(&helps).Error)
	assert.EqualValues(t, 3, helps)
	after, err := s.Read(context.Background(), owner, run.ID)
	require.NoError(t, err)
	assert.Equal(t, before, after.State)
	_, err = s.patrolTeamGoalsAt(context.Background(), 128, now+3599)
	require.NoError(t, err)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamGoalPatrolReport{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	_, err = s.patrolTeamGoalsAt(context.Background(), 128, now+3600)
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamGoalPatrolReport{}).Where("expert_scheduled_task_id <> ''").Count(&count).Error)
	assert.EqualValues(t, 1, count, "an outstanding claim is not replaced by another hourly report")
}

// A candidate for the later admission contract, never persisted by this fixture.
func reservedPatrolTaskFixture(run model.TeamRun, report model.TeamGoalPatrolReport) model.TeamTask {
	return model.TeamTask{ID: report.ExpertScheduledTaskID, RunID: run.ID, PlanVersion: run.Version, WorkerEpoch: run.WorkerEpoch, GoalAnchorDigest: run.GoalAnchorDigest, RoleKey: model.TeamRoleTechnicalExpert, Purpose: teamGoalPatrolTask, Model: report.ExpertModel, ReasoningEffort: report.ExpertReasoningEffort, Specification: report.ExpertTaskSpecJSON, State: "pending"}
}

func TestTeamPatrolProducerKeepsOriginalAndCurrentGoalSourcesSeparate(t *testing.T) {
	s, c, owner, run := newPatrolProducerFixture(t, nil)
	receipt, err := c.Read(context.Background(), owner, run.InputSnapshotID)
	require.NoError(t, err)
	var e dto.TeamContextEnvelope
	require.NoError(t, common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &e))
	e.Objectives.Revision++
	e.Objectives.LongTerm = "new accepted long goal"
	e.FileContext[0].Body = "修订后的业务原文"
	e.FileContext[0].Digest = TeamBytesDigest([]byte(e.FileContext[0].Body))
	setPatrolObjectiveDigest(t, &e)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey, e.ClientTurnID = receipt.ID, receipt.Digest, "amended-goals", "turn2"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.ID}
	current, err := c.Submit(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	_, err = s.Start(context.Background(), owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: current.SnapshotID, ClientTurnID: "turn2", IdempotencyKey: "goal-amendment", Input: []byte(`"new instruction"`), MaxModelSteps: 8, MaxCostQuota: 10000})
	require.NoError(t, err)
	_, err = s.PatrolTeamGoals(context.Background(), 128)
	require.NoError(t, err)
	var report model.TeamGoalPatrolReport
	require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
	var input teamPatrolCompleteInput
	require.NoError(t, common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input))
	assert.NotEqual(t, input.Original.ReceiptID, input.Current.ReceiptID)
	assert.Equal(t, "original long goal", input.Original.Objectives.LongTerm)
	assert.Equal(t, "new accepted long goal", input.Current.Objectives.LongTerm)
	assert.Equal(t, "完整业务设计\n原文，不概括", input.Original.Documents[0].File.Body)
	assert.Equal(t, "修订后的业务原文", input.Current.Documents[0].File.Body)
	currentRun, err := s.Read(context.Background(), owner, run.ID)
	require.NoError(t, err)
	assert.Equal(t, "awaiting_quiescence", currentRun.State, "producer must never resume a stopped mainline")
}

func TestTeamPatrolProducerMissingAndAmbiguousDocumentsStayAssistantOwned(t *testing.T) {
	for _, kind := range []string{"not_loaded", "ambiguous", "missing_ref", "budget"} {
		t.Run(kind, func(t *testing.T) {
			s, _, owner, run := newPatrolProducerFixture(t, func(e *dto.TeamContextEnvelope) {
				switch kind {
				case "not_loaded":
					e.FileContext[0].State = "not_loaded"
					e.FileContext[0].Body = ""
					e.FileContext[0].Digest = ""
				case "ambiguous":
					e.Constraints = append(e.Constraints, e.FileContext[0])
				case "missing_ref":
					e.Objectives.TechnicalDesignRefs = []string{"missing.md"}
				}
			})
			if kind == "budget" {
				require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ? AND task_key = ?", run.ID, "code").Update("result_json", strings.Repeat("x", dto.TeamContextByteBudget)).Error)
			}
			_, err := s.PatrolTeamGoals(context.Background(), 128)
			require.NoError(t, err)
			var report model.TeamGoalPatrolReport
			require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
			assert.Equal(t, "input_missing", report.ExpertQueueState)
			assert.Empty(t, report.ExpertInputJSON)
			assert.Empty(t, report.ExpertScheduledTaskID)
			var gaps []model.TeamGap
			require.NoError(t, s.DB.Where("run_id = ?", run.ID).Find(&gaps).Error)
			require.NotEmpty(t, gaps)
			for _, gap := range gaps {
				assert.Equal(t, model.TeamRoleAssistant, gap.ResolutionOwner)
				assert.NotEmpty(t, gap.NextAction)
				assert.NotEmpty(t, gap.ResumeCondition)
			}
			after, err := s.Read(context.Background(), owner, run.ID)
			require.NoError(t, err)
			assert.Equal(t, "running", after.State)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ? AND purpose = ?", run.ID, teamGoalPatrolTask).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestTeamPatrolProducerClaimRejectsChangedScopeAndPayload(t *testing.T) {
	for _, kind := range []string{"owner", "epoch", "receipt", "task_body", "input_body", "config", "role", "forged_task"} {
		t.Run(kind, func(t *testing.T) {
			s, _, _, run := newPatrolProducerFixture(t, nil)
			_, err := s.PatrolTeamGoals(context.Background(), 128)
			require.NoError(t, err)
			var report model.TeamGoalPatrolReport
			require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
			task := reservedPatrolTaskFixture(*run, report)
			switch kind {
			case "owner":
				run.OwnerKey = "other"
			case "epoch":
				run.WorkerEpoch++
			case "receipt":
				run.InputSnapshotID = "other"
			case "task_body":
				task.Specification = `{"goal":"unrelated work"}`
			case "input_body":
				require.NoError(t, s.DB.Model(&model.TeamGoalPatrolReport{}).Where("id = ?", report.ID).Update("expert_input_json", `{}`).Error)
			case "config":
				run.ConfigSnapshotID++
			case "role":
				task.RoleKey = model.TeamRoleMainProgram
			case "forged_task":
				task.ID = common.GetUUID()
			}
			requireTeamContextError(t, validateTeamPatrolQueueClaim(s.DB, *run, task), "team_patrol_claim_conflict")
		})
	}
}

func TestTeamPatrolProducerReportTaskAndEventCommitAtomically(t *testing.T) {
	s, _, _, run := newPatrolProducerFixture(t, nil)
	require.NoError(t, s.DB.Callback().Create().Before("gorm:create").Register("fail_patrol_queue_event", func(tx *gorm.DB) {
		if event, ok := tx.Statement.Dest.(*model.TeamRunEvent); ok && event.Kind == "goal.patrol_task_queued" {
			tx.AddError(context.Canceled)
		}
	}))
	_, err := s.PatrolTeamGoals(context.Background(), 128)
	require.ErrorIs(t, err, context.Canceled)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamGoalPatrolReport{}).Where("run_id = ?", run.ID).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ? AND purpose = ?", run.ID, teamGoalPatrolTask).Count(&count).Error)
	assert.Zero(t, count)
}

func TestTeamPatrolProducerLegacyOriginalIsExplicitAndNeverReplaced(t *testing.T) {
	for _, kind := range []string{"absent", "partial", "bad_digest"} {
		t.Run(kind, func(t *testing.T) {
			s, _, _, run := newPatrolProducerFixture(t, nil)
			var turn model.TeamRunTurn
			require.NoError(t, s.DB.Where("run_id = ? AND amendment = ?", run.ID, false).First(&turn).Error)
			var receipt model.TeamContextReceipt
			require.NoError(t, s.DB.First(&receipt, "id = ?", turn.InputSnapshotID).Error)
			var e dto.TeamContextEnvelope
			require.NoError(t, common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &e))
			// Seed historic unstructured/corrupt source bytes with a matching mirror
			// digest, so the objective-format boundary (not just mirror hashing) runs.
			switch kind {
			case "absent":
				e.Objectives = dto.TeamObjectiveContext{}
			case "partial":
				e.Objectives = dto.TeamObjectiveContext{LongTerm: "partial historical goal"}
			case "bad_digest":
				e.Objectives.Digest = TeamBytesDigest([]byte("wrong"))
			}
			body, err := common.Marshal(e)
			require.NoError(t, err)
			digest, err := TeamJSONDigest(body)
			require.NoError(t, err)
			require.NoError(t, s.DB.Model(&model.TeamContextReceipt{}).Where("id = ?", receipt.ID).Updates(map[string]any{"envelope_json": string(body), "digest": digest}).Error)
			_, err = s.PatrolTeamGoals(context.Background(), 128)
			require.NoError(t, err)
			var report model.TeamGoalPatrolReport
			require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
			if kind != "absent" {
				assert.Equal(t, "input_missing", report.ExpertQueueState)
				assert.Empty(t, report.ExpertScheduledTaskID)
				return
			}
			var input teamPatrolCompleteInput
			require.NoError(t, common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input))
			assert.Equal(t, "legacy_unstructured", input.Original.ObjectiveState)
			assert.Equal(t, e.CurrentGoal, input.Original.CurrentGoal)
			assert.Equal(t, string(turn.InputJSON), input.Original.UserInput)
			assert.Equal(t, dto.TeamObjectiveContext{}, input.Original.Objectives)
			assert.Equal(t, "versioned", input.Current.ObjectiveState)
			assert.Equal(t, "original long goal", input.Current.Objectives.LongTerm)
		})
	}
}

func TestTeamPatrolProducerDoesNotActivateOrBlockOrdinaryCompletion(t *testing.T) {
	ctx := context.Background()
	s, contexts, owner, run := newPatrolProducerFixture(t, nil)
	_, err := s.PatrolTeamGoals(ctx, 128)
	require.NoError(t, err)
	var report model.TeamGoalPatrolReport
	require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
	var code, test model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.ID, "code").First(&code).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.ID, "test").First(&test).Error)
	codeGrant, err := s.IssueGrant(ctx, owner, run.ID, code.ID, "client1")
	require.NoError(t, err)
	codeOp := teamRecordedTestOperation(t, s, owner, codeGrant, "patrol-mainline-code")
	commitTeamRoleCandidate(t, s, contexts, owner, completeTeamRoleFixture(t, s, owner, codeGrant, codeOp, "patrol-code-result"))
	freezeTeamTestBundle(t, s, owner, test)
	testGrant, err := s.IssueGrant(ctx, owner, run.ID, test.ID, "client1")
	require.NoError(t, err)
	testOp := teamRecordedTestOperation(t, s, owner, testGrant, "patrol-independent-test")
	reviewTeamRoleFixture(t, s, owner, testGrant, code.ID, testOp.ID, "patrol-code-review")
	var activated int64
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", report.ExpertScheduledTaskID).Count(&activated).Error)
	assert.Zero(t, activated, "ordinary ACK/review cannot activate an unimplemented patrol execution contract")
	commitTeamRoleCandidate(t, s, contexts, owner, completeTeamRoleFixture(t, s, owner, testGrant, testOp, "patrol-test-result"))
	// Seed the assigned final acceptance task, then exercise the same production
	// bundle, grant, semantic-review and project-completion APIs as an ordinary plan.
	finalSpec, err := common.Marshal(dto.TeamPlannedTask{TaskKey: "final", RoleKey: model.TeamRoleAssistant, Goal: "accept independently verified work", ActivityKind: "handoff", InputRefs: []string{"task:test"}, Dependencies: []string{"test"}, AcceptanceCriteria: []string{"complete verified work"}, MaxModelSteps: 1})
	require.NoError(t, err)
	final := model.TeamTask{ID: common.GetUUID(), RunID: run.ID, TaskKey: "final", RoleKey: model.TeamRoleAssistant, PlanVersion: run.Version, WorkerEpoch: run.WorkerEpoch, GoalAnchorDigest: run.GoalAnchorDigest, Model: "glm-5.3-flash", ReasoningEffort: "high", State: "ready", Version: 1, MaxModelSteps: 1, Specification: model.TeamDocument(finalSpec)}
	require.NoError(t, s.DB.Create(&final).Error)
	require.NoError(t, s.DB.Create(&model.TeamTaskDependency{RunID: run.ID, TaskID: final.ID, DependsOnID: test.ID}).Error)
	current, err := s.Read(ctx, owner, run.ID)
	require.NoError(t, err)
	base, err := contexts.Read(ctx, owner, current.InputSnapshotID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &envelope))
	inputs := []TeamRoleInput{{Key: "project_state", Source: "context:" + base.ID, Version: base.Digest, State: "loaded", Body: envelope.Handoff.Content, Digest: envelope.Handoff.FileDigest}, {Key: "in_flight_operations", Source: "journal", Version: "current", State: "loaded", Body: "[]", Digest: TeamBytesDigest([]byte("[]"))}}
	_, err = s.FreezeRoleBundle(ctx, owner, TeamRoleBundleInput{Run: *current, Task: final, ActivityKind: "handoff", AcceptanceIDs: []string{"accept1"}, Inputs: inputs, NextAction: "review_actual_tests", QuoteRef: "fixture-quote", Deadline: time.Now().Unix() + 600})
	require.NoError(t, err)
	finalGrant, err := s.IssueGrant(ctx, owner, run.ID, final.ID, "client1")
	require.NoError(t, err)
	step := reviewTeamRoleFixture(t, s, owner, finalGrant, test.ID, testOp.ID, "patrol-final-acceptance")
	control := reservedPatrolTaskFixture(*run, report)
	control.TaskKey = "patrol-control-completion"
	control.State = "ready"
	require.NoError(t, s.DB.Create(&control).Error)
	for _, state := range []string{"ready", "running", "awaiting_client_commit"} {
		require.NoError(t, s.DB.Model(&control).Update("state", state).Error)
		_, blocked := s.ProposeProjectCompletion(ctx, owner, run.ID, final.ID, step.ID)
		requireTeamContextError(t, blocked, "team_project_not_ready")
	}
	for _, state := range []string{"failed", "canceled"} {
		require.NoError(t, s.DB.Model(&control).Update("state", state).Error)
		require.NoError(t, teamProjectCompletionGate(s.DB, *current, final.ID, "running"), "known terminal patrol does not become a business acceptance obligation")
	}
	unresolved := model.TeamModelStep{ID: common.GetUUID(), RunID: run.ID, TaskID: control.ID, State: "unknown", Sequence: 999, IdempotencyKey: "patrol-completion-unknown"}
	require.NoError(t, s.DB.Create(&unresolved).Error)
	_, blocked := s.ProposeProjectCompletion(ctx, owner, run.ID, final.ID, step.ID)
	requireTeamContextError(t, blocked, "team_project_not_ready")
	require.NoError(t, s.DB.Delete(&unresolved).Error)
	completion, err := s.ProposeProjectCompletion(ctx, owner, run.ID, final.ID, step.ID)
	require.NoError(t, err, "queued patrol must not add a mainline completion obligation")
	assert.Equal(t, "project_result", completion.Kind)
	var after model.TeamGoalPatrolReport
	require.NoError(t, s.DB.First(&after, "id = ?", report.ID).Error)
	assert.Equal(t, report.ExpertInputJSON, after.ExpertInputJSON)
	assert.Equal(t, teamPatrolExecutionContractPending, after.ExpertQueueState)
}
