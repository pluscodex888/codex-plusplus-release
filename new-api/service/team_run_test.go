package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func teamRunFixture(t *testing.T, configure ...func(*dto.TeamContextEnvelope)) (TeamRunService, TeamContextService, TeamOwner, dto.TeamContextEnvelope, *dto.TeamContextReceipt) {
	t.Helper()
	contexts, owner, e := teamContextFixture(t)
	for _, apply := range configure {
		apply(&e)
	}
	db := contexts.DB
	require.NoError(t, db.AutoMigrate(&model.TeamRole{}, &model.TeamExecutionSnapshot{}, &model.TeamRun{}, &model.TeamRunTurn{}, &model.TeamTask{}, &model.TeamTaskDependency{}, &model.TeamRunEvent{}, &model.TeamGoalPatrolReport{}, &model.TeamGoalPatrolAttempt{}, &model.TeamGrant{}, &model.TeamModelStep{}, &model.TeamToolOperation{}, &model.TeamHandoffCandidate{}))
	require.NoError(t, db.AutoMigrate(&model.TeamRoleBundleRecord{}, &model.TeamRoleSubmission{}, &model.TeamGap{}, &model.TeamSemanticAcceptance{}, &model.TeamRoleRelayAttempt{}, &model.TeamImageArtifact{}))
	require.NoError(t, db.AutoMigrate(&model.TeamVisualProtectionRevision{}, &model.TeamVisualProtectionPath{}, &model.TeamVisualGrantBinding{}, &model.TeamToolOperationStart{}))
	require.NoError(t, db.AutoMigrate(&model.TeamCoordinatorTransition{}, &model.TeamContextContinuation{}, &model.TeamWaitRecord{}, &model.TeamTaskBudgetDecision{}))
	require.NoError(t, db.AutoMigrate(model.TeamDispatchModels()...))
	require.NoError(t, db.AutoMigrate(&model.TeamIssue{}, &model.TeamIssueAttempt{}, &model.TeamExpertEscalation{}))
	config := model.TeamExecutionConfig{SchemaVersion: 1, TeamID: 11, TemplateID: 1, TemplateKey: "small_elite", TemplateRevision: 1, ExecutionConfigRevision: 1, Roles: []model.TeamExecutionRole{{RoleKey: "assistant", DefaultName: "助手", EffectiveModel: "glm-5.3-flash", ReasoningEffort: "high", BaseRole: true, ActivationMode: "on_assignment"}, {RoleKey: "main_program", DefaultName: "主程序", EffectiveModel: "gemini-3.1-pro", ReasoningEffort: "high", ActivationMode: "on_assignment"}, {RoleKey: "regression_testing", DefaultName: "回归测试", EffectiveModel: "glm-5.3-flash", ReasoningEffort: "high", ActivationMode: "on_assignment"}, {RoleKey: "technical_expert", DefaultName: "技术专家", EffectiveModel: "gpt-6-astra", ReasoningEffort: "xhigh", ActivationMode: "on_escalation"}}}
	for i := range config.Roles {
		config.Roles[i].ContractVersion = model.TeamRoleContractVersion
	}
	body, err := common.Marshal(config)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.TeamExecutionSnapshot{ID: 1, TeamID: 11, UserID: 1, ExecutionConfigRevision: 1, TemplateRevision: 1, Digest: TeamBytesDigest(body), ConfigJSON: string(body)}).Error)
	require.NoError(t, db.Model(&model.Team{}).Where("id = ?", 11).Update("execution_config_revision", 1).Error)
	require.NoError(t, db.Create(&model.TeamRole{TeamID: 11, RoleKey: "main_program", Name: "主程序", RoleNameOverride: "小明"}).Error)
	receipt, err := contexts.Adopt(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	e.ProjectID = receipt.ProjectID
	return TeamRunService{DB: db}, contexts, owner, e, receipt
}

func startTeamRun(t *testing.T, s TeamRunService, owner TeamOwner, r *dto.TeamContextReceipt) (*dto.TeamRunAccepted, dto.TeamStartRequest) {
	t.Helper()
	req := dto.TeamStartRequest{Model: "team:11", ContextReceiptID: r.SnapshotID, ClientTurnID: "turn1", IdempotencyKey: "start1", Input: json.RawMessage(`"开发并测试"`), MaxModelSteps: 8, MaxCostQuota: 10000}
	accepted, err := s.Start(context.Background(), owner, req)
	require.NoError(t, err)
	return accepted, req
}

func simpleTeamPlan(receiptID string) dto.TeamPlan {
	return dto.TeamPlan{Version: 1, Action: "create", Summary: "实现后测试，保留职责交接", Tasks: []dto.TeamPlannedTask{{TaskKey: "code", RoleKey: "main_program", Goal: "实现业务", InputRefs: []string{"context:" + receiptID}, AcceptanceCriteria: []string{"满足需求且自测通过"}, AllowedTools: []string{"exec", "apply_patch"}, WritePaths: []string{"src"}, MaxModelSteps: 4}, {TaskKey: "test", RoleKey: "regression_testing", Goal: "独立回归", InputRefs: []string{"task:code"}, AcceptanceCriteria: []string{"记录实际回归输出"}, Dependencies: []string{"code"}, AllowedTools: []string{"exec"}, MaxModelSteps: 2}}}
}

func acceptTeamPlan(t *testing.T, s TeamRunService, contexts TeamContextService, owner TeamOwner, e dto.TeamContextEnvelope, r *dto.TeamContextReceipt, run *dto.TeamRunAccepted, deadline ...int64) *model.TeamHandoffCandidate {
	t.Helper()
	candidate, err := s.ProposePlan(context.Background(), owner, run.RunID, run.Version, simpleTeamPlan(r.SnapshotID))
	require.NoError(t, err)
	e.BaseContextReceiptID = r.SnapshotID
	e.BaseDigest = r.Digest
	e.IdempotencyKey = "plancommit1"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: r.SnapshotID}
	e.Handoff = dto.TeamContextHandoff{Epoch: e.Handoff.Epoch, Revision: e.Handoff.Revision + 1, Content: string(candidate.Content), PayloadDigest: candidate.PayloadDigest, FileDigest: candidate.FileDigest}
	committed, err := contexts.Submit(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	require.NoError(t, s.AcceptPlan(context.Background(), owner, run.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID))
	require.NoError(t, s.AcceptPlan(context.Background(), owner, run.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID))
	var ready []model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND state = ?", run.RunID, "ready").Find(&ready).Error)
	for _, task := range ready {
		freezeTeamTestBundle(t, s, owner, task, deadline...)
	}
	return candidate
}

func freezeTeamTestBundle(t *testing.T, s TeamRunService, owner TeamOwner, task model.TeamTask, deadline ...int64) *TeamRoleBundle {
	t.Helper()
	inputs := []TeamRoleInput{}
	for _, key := range []string{"accepted_design", "source_code", "requirements", "candidate_artifacts", "verification_environment", "self_test_results"} {
		body := "fixture actual " + key
		inputs = append(inputs, TeamRoleInput{Key: key, Source: "fixture:" + key, Version: "v1", State: "loaded", Body: body, Digest: TeamBytesDigest([]byte(body))})
	}
	activity := "implementation"
	if task.RoleKey == model.TeamRoleRegressionTesting {
		activity = "verification"
	}
	until := time.Now().Unix() + 3600
	if len(deadline) > 0 && deadline[0] > 0 {
		until = deadline[0]
	}
	bundle, err := s.FreezeRoleBundle(context.Background(), owner, TeamRoleBundleInput{Run: model.TeamRun{ID: task.RunID}, Task: task, ActivityKind: activity, AcceptanceIDs: []string{"accept1"}, Inputs: inputs, NextAction: "execute_assigned_work", QuoteRef: "fixture-quote-v1", Deadline: until})
	require.NoError(t, err)
	require.True(t, bundle.Ready)
	return bundle
}

func TestTeamRunRequiresLocalPlanCommitBeforeDispatch(t *testing.T) {
	s, contexts, owner, e, r := teamRunFixture(t)
	accepted, request := startTeamRun(t, s, owner, r)
	replay, err := s.Start(context.Background(), owner, request)
	require.NoError(t, err)
	assert.Equal(t, accepted, replay)
	request.Input = json.RawMessage(`"changed"`)
	_, err = s.Start(context.Background(), owner, request)
	requireTeamContextError(t, err, "team_idempotency_conflict")
	_, err = s.IssueGrant(context.Background(), owner, accepted.RunID, "missing", "client1")
	requireTeamContextError(t, err, "team_grant_denied")
	candidate := acceptTeamPlan(t, s, contexts, owner, e, r, accepted)
	run, err := s.Read(context.Background(), owner, accepted.RunID)
	require.NoError(t, err)
	assert.Equal(t, "running", run.State)
	assert.Equal(t, candidate.ID, run.AcceptedCandidateID)
	assert.Contains(t, string(run.LabelsJSON), "小明")
	var tasks []model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ?", run.ID).Order("task_key").Find(&tasks).Error)
	require.Len(t, tasks, 2)
	assert.Equal(t, "ready", tasks[0].State)
	assert.Equal(t, "gemini-3.1-pro", tasks[0].Model)
	assert.Equal(t, "pending", tasks[1].State)
	_, err = s.IssueGrant(context.Background(), owner, run.ID, tasks[1].ID, "client1")
	requireTeamContextError(t, err, "team_task_not_ready")
	grant, err := s.IssueGrant(context.Background(), owner, run.ID, tasks[0].ID, "client1")
	require.NoError(t, err)
	assert.Equal(t, "high", grant.ReasoningEffort)
	assert.NotEmpty(t, grant.Token)
	assert.Equal(t, []string{"exec", "apply_patch"}, grant.AllowedTools)
	var stored model.TeamGrant
	require.NoError(t, s.DB.First(&stored, "id = ?", grant.GrantID).Error)
	assert.NotEqual(t, grant.Token, stored.TokenHash)
}

func TestTeamGoalPatrolFreezesDriftAndDoesNotDuplicateFinding(t *testing.T) {
	s, contexts, owner, e, receipt := teamRunFixture(t)
	accepted, _ := startTeamRun(t, s, owner, receipt)
	acceptTeamPlan(t, s, contexts, owner, e, receipt, accepted)
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", accepted.RunID).Update("created_at", time.Now().Add(-time.Hour).Unix()).Error)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "code").First(&task).Error)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", task.ID).Update("goal_anchor_digest", "stale-goal-anchor").Error)

	first, err := s.PatrolTeamGoals(context.Background(), 16)
	require.NoError(t, err)
	assert.Equal(t, 1, first.Findings)
	assert.Equal(t, 1, first.ReportsCreated)
	assert.Equal(t, TeamExpertPatrolHourlyLimit, first.PatrolExpertLimit)
	assert.Equal(t, 1, first.FrozenRuns)
	assert.Contains(t, first.FindingReasons, "task_goal_anchor_mismatch:code")
	stored, err := s.Read(context.Background(), owner, accepted.RunID)
	require.NoError(t, err)
	assert.Equal(t, "awaiting_quiescence", stored.State)
	var reports []model.TeamGoalPatrolReport
	require.NoError(t, s.DB.Where("run_id = ?", accepted.RunID).Find(&reports).Error)
	require.Len(t, reports, 1)
	assert.Equal(t, "needs_attention", reports[0].Quality)
	assert.Equal(t, "pending", reports[0].ExpertState)
	patrolReport, err := s.RecordTeamGoalPatrolExpertResult(context.Background(), owner, TeamGoalPatrolExpertResult{RunID: accepted.RunID, ReportID: reports[0].ID, Model: "gpt-6-astra", Quality: "needs_attention", Summary: "the task anchor and design inputs need assistant reconciliation", Findings: []string{"goal drift"}, NextActions: []string{"assistant updates both design documents"}, EvidenceRefs: []string{"goal-patrol:" + reports[0].ID}})
	requireTeamContextError(t, err, "team_patrol_execution_required")
	assert.Nil(t, patrolReport)
	require.NoError(t, s.DB.First(&reports[0], "id = ?", reports[0].ID).Error)
	assert.Equal(t, "pending", reports[0].ExpertState)
	assert.NotContains(t, string(reports[0].ObjectiveAuditJSON), "expert_result")

	second, err := s.PatrolTeamGoals(context.Background(), 16)
	require.NoError(t, err)
	assert.Equal(t, 0, second.Findings) // No second inspection inside the rolling interval.
	assert.Equal(t, 0, second.ReportsCreated)
	assert.Equal(t, 0, second.FrozenRuns)
	var events []model.TeamRunEvent
	require.NoError(t, s.DB.Where("run_id = ? AND kind = ?", accepted.RunID, "goal.patrol_drift").Find(&events).Error)
	assert.Len(t, events, 1)
}

func TestTeamRunPlanValidationRejectsCyclesMissingInputsAndToolEscalation(t *testing.T) {
	s, _, owner, _, r := teamRunFixture(t)
	accepted, _ := startTeamRun(t, s, owner, r)
	for _, kind := range []string{"cycle", "input", "tool", "expert", "budget"} {
		t.Run(kind, func(t *testing.T) {
			p := simpleTeamPlan(r.SnapshotID)
			switch kind {
			case "cycle":
				p.Tasks[0].Dependencies = []string{"test"}
			case "input":
				p.Tasks[0].InputRefs = []string{"file:unread-secret"}
			case "tool":
				p.Tasks[0].AllowedTools = []string{"undeclared-admin-tool"}
			case "expert":
				p.Tasks[0].RoleKey = "technical_expert"
			case "budget":
				p.Tasks[0].MaxModelSteps = 8
			}
			_, err := s.ProposePlan(context.Background(), owner, accepted.RunID, accepted.Version, p)
			requireTeamContextError(t, err, "team_plan_invalid")
		})
	}
	run, err := s.Read(context.Background(), owner, accepted.RunID)
	require.NoError(t, err)
	assert.Equal(t, "planning", run.State)
}

func TestTeamRunStepDedupBudgetAndCancelFence(t *testing.T) {
	s, contexts, owner, e, r := teamRunFixture(t)
	accepted, _ := startTeamRun(t, s, owner, r)
	acceptTeamPlan(t, s, contexts, owner, e, r, accepted)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "code").First(&task).Error)
	grant, err := s.IssueGrant(context.Background(), owner, accepted.RunID, task.ID, "client1")
	require.NoError(t, err)
	// A normal long task can renew even after expiry without dispatching twice.
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", grant.GrantID).Update("expires_at", 1).Error)
	_, err = s.ReserveModelStep(context.Background(), owner, grant.GrantID, grant.Token, "client1", "expired", []byte(`{"model":"gemini-3.1-pro","reasoning":{"effort":"high"},"input":"work"}`), 1)
	requireTeamContextError(t, err, "team_grant_denied")
	renewed, err := s.RenewGrant(context.Background(), owner, accepted.RunID, grant.GrantID, grant.Token, "client1")
	require.NoError(t, err)
	assert.Equal(t, grant.GrantID, renewed.GrantID)
	assert.Equal(t, grant.TaskID, renewed.TaskID)
	_, err = s.ReserveModelStep(context.Background(), owner, grant.GrantID, grant.Token, "client1", "missing-effort", []byte(`{"model":"gemini-3.1-pro","input":"work"}`), 1)
	requireTeamContextError(t, err, "team_model_mismatch")
	request := []byte(`{"model":"gemini-3.1-pro","reasoning":{"effort":"high"},"input":"work"}`)
	step, err := s.ReserveModelStep(context.Background(), owner, grant.GrantID, grant.Token, "client1", "step1", request, 6000)
	require.NoError(t, err)
	replay, err := s.ReserveModelStep(context.Background(), owner, grant.GrantID, grant.Token, "client1", "step1", request, 6000)
	require.NoError(t, err)
	assert.Equal(t, step.ID, replay.ID)
	_, err = s.ReserveModelStep(context.Background(), owner, grant.GrantID, grant.Token, "client1", "step2", request, 6000)
	requireTeamContextError(t, err, "team_budget_exhausted")
	require.NoError(t, s.BeginModelSend(context.Background(), owner, grant.GrantID, grant.Token, "client1", step.ID))
	requireTeamContextError(t, s.BeginModelSend(context.Background(), owner, grant.GrantID, grant.Token, "client1", step.ID), "team_step_already_sent")
	require.NoError(t, s.Cancel(context.Background(), owner, accepted.RunID))
	require.NoError(t, s.Cancel(context.Background(), owner, accepted.RunID))
	_, err = s.ReserveModelStep(context.Background(), owner, grant.GrantID, grant.Token, "client1", "step3", request, 1)
	requireTeamContextError(t, err, "team_grant_denied")
	run, err := s.Read(context.Background(), owner, accepted.RunID)
	require.NoError(t, err)
	assert.Equal(t, "cancel_requested", run.State)
	assert.EqualValues(t, 6000, run.ReservedQuota)
	events, err := s.Events(context.Background(), owner, run.ID, 0)
	require.NoError(t, err)
	require.NotEmpty(t, events)
	for i, event := range events {
		assert.EqualValues(t, i+1, event.Sequence)
	}
	_, err = s.Events(context.Background(), TeamOwner{UserID: 2, AnswerUserID: owner.AnswerUserID}, run.ID, 0)
	requireTeamContextError(t, err, "team_run_not_found")
}

func TestTeamRunAmendmentFencesOldAssignmentWithoutNewRun(t *testing.T) {
	s, contexts, owner, e, r := teamRunFixture(t)
	accepted, _ := startTeamRun(t, s, owner, r)
	e.BaseContextReceiptID = r.SnapshotID
	e.BaseDigest = r.Digest
	e.IdempotencyKey = "context2"
	e.ClientTurnID = "turn2"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: r.SnapshotID}
	e.ToolsCapabilities = json.RawMessage(`{"tools":["exec"],"cancel":true}`)
	capabilityDigest, err := TeamJSONDigest(e.ToolsCapabilities)
	require.NoError(t, err)
	e.CapabilitiesDigest = capabilityDigest
	newReceipt, err := contexts.Submit(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	request := dto.TeamStartRequest{Model: "team:11", ContextReceiptID: newReceipt.SnapshotID, ClientTurnID: "turn2", IdempotencyKey: "start2", Input: json.RawMessage(`"需求更改"`), MaxModelSteps: 100, MaxCostQuota: 100000}
	amended, err := s.Start(context.Background(), owner, request)
	require.NoError(t, err)
	assert.Equal(t, accepted.RunID, amended.RunID)
	assert.True(t, amended.Amendment)
	assert.Equal(t, "awaiting_quiescence", amended.State)
	run, err := s.Read(context.Background(), owner, amended.RunID)
	require.NoError(t, err)
	assert.Equal(t, 8, run.MaxModelSteps)
	assert.EqualValues(t, 10000, run.MaxCostQuota)
	assert.Equal(t, e.CapabilitiesDigest, run.CapabilitiesDigest)
	_, err = s.ProposePlan(context.Background(), owner, run.ID, accepted.Version, simpleTeamPlan(r.SnapshotID))
	requireTeamContextError(t, err, "team_run_conflict")
}

func TestTeamRunCompletionKeepsFailedAndInterruptedOutputsOutOfHistory(t *testing.T) {
	for _, scenario := range []string{"success", "missing-terminal", "failed", "late-cancel"} {
		t.Run(scenario, func(t *testing.T) {
			s, contexts, owner, e, r := teamRunFixture(t)
			accepted, _ := startTeamRun(t, s, owner, r)
			acceptTeamPlan(t, s, contexts, owner, e, r, accepted)
			var task model.TeamTask
			require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "code").First(&task).Error)
			grant, err := s.IssueGrant(context.Background(), owner, accepted.RunID, task.ID, "client1")
			require.NoError(t, err)
			step, err := s.ReserveModelStep(context.Background(), owner, grant.GrantID, grant.Token, "client1", "send1", []byte(`{"model":"gemini-3.1-pro","reasoning":{"effort":"high"},"input":"task"}`), 100)
			require.NoError(t, err)
			require.NoError(t, s.BeginModelSend(context.Background(), owner, grant.GrantID, grant.Token, "client1", step.ID))
			response := []byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":"final answer"}]}`)
			terminal := scenario != "missing-terminal"
			outcome := "completed"
			if scenario == "failed" {
				outcome = "failed"
			}
			if scenario == "late-cancel" {
				require.NoError(t, s.Cancel(context.Background(), owner, accepted.RunID))
			}
			require.NoError(t, s.FinishModelStep(context.Background(), owner, step.ID, response, terminal, outcome, 20))
			var stored model.TeamModelStep
			require.NoError(t, s.DB.First(&stored, "id = ?", step.ID).Error)
			run, err := s.Read(context.Background(), owner, accepted.RunID)
			require.NoError(t, err)
			if scenario == "success" {
				assert.Equal(t, "completed", stored.State)
				assert.Equal(t, string(response), string(stored.ResponseJSON))
				assert.EqualValues(t, 20, run.SettledQuota)
				assert.Zero(t, run.ReservedQuota)
			} else {
				assert.Empty(t, stored.ResponseJSON)
			}
			if scenario == "missing-terminal" {
				assert.Equal(t, "unknown", stored.State)
				assert.Equal(t, "paused", run.State)
				assert.EqualValues(t, 100, run.ReservedQuota)
			}
			if scenario == "late-cancel" {
				assert.Equal(t, "discarded", stored.State)
				require.NoError(t, s.ReconcileQuiescence(context.Background(), owner, run.ID, "client1"))
			}
			// Role output does not automatically append to public committed history.
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamContextReceipt{}).Count(&count).Error)
			assert.EqualValues(t, 2, count)
		})
	}
}

func TestTeamRunCancelWaitsForActualToolJournal(t *testing.T) {
	s, contexts, owner, e, r := teamRunFixture(t)
	accepted, _ := startTeamRun(t, s, owner, r)
	acceptTeamPlan(t, s, contexts, owner, e, r, accepted)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "code").First(&task).Error)
	grant, err := s.IssueGrant(context.Background(), owner, accepted.RunID, task.ID, "client1")
	require.NoError(t, err)
	operation, err := s.AdmitToolOperation(context.Background(), owner, grant.GrantID, grant.Token, "client1", "op1", "exec", []byte(`{"cmd":"run test"}`))
	require.NoError(t, err)
	replay, err := s.AdmitToolOperation(context.Background(), owner, grant.GrantID, grant.Token, "client1", "op1", "exec", []byte(`{"cmd":"run test"}`))
	require.NoError(t, err)
	assert.Equal(t, operation.ID, replay.ID)
	require.NoError(t, s.Cancel(context.Background(), owner, accepted.RunID))
	requireTeamContextError(t, s.ReconcileQuiescence(context.Background(), owner, accepted.RunID, "client1"), "team_operations_unresolved")
	_, err = s.AdmitToolOperation(context.Background(), owner, grant.GrantID, grant.Token, "client1", "op2", "exec", []byte(`{}`))
	requireTeamContextError(t, err, "team_grant_denied")
	require.NoError(t, s.RecordToolResult(context.Background(), owner, operation.ID, "client1", []byte(`{"exit_code":130,"interrupted":true}`), "canceled"))
	require.NoError(t, s.ReconcileQuiescence(context.Background(), owner, accepted.RunID, "client1"))
	run, err := s.Read(context.Background(), owner, accepted.RunID)
	require.NoError(t, err)
	assert.Equal(t, "canceled", run.State)
}
