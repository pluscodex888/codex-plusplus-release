package service

import (
	"encoding/json"
	"fmt"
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

func migratePatrolProgress(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&model.TeamTaskReadyFact{}, &model.TeamWaitRecord{}, &model.TeamModelStep{}, &model.TeamToolOperation{}, &model.TeamRoleSubmission{}, &model.TeamSemanticAcceptance{}, &model.TeamGrant{}))
}

func patrolProgressWait(run model.TeamRun, id, state string, at int64) model.TeamWaitRecord {
	return model.TeamWaitRecord{ID: id, OwnerKey: run.OwnerKey, UserID: run.UserID, AnswerUserID: run.AnswerUserID, RunID: run.ID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, Kind: "dispatch_completion_ack", SubjectID: "original-dispatch", State: state, CreatedAt: at, ObservedAt: at, DeadlineAt: at + 30, ResponsibleRole: model.TeamRoleAssistant}
}

func progressSource(t *testing.T, snapshot *teamPatrolProgressSnapshot, kind string) teamPatrolProgressSource {
	t.Helper()
	for _, source := range snapshot.Sources {
		if source.Kind == kind {
			return source
		}
	}
	t.Fatalf("missing source %s", kind)
	return teamPatrolProgressSource{}
}

func TestTeamPatrolProgressBoundsScopeAndOriginalFacts(t *testing.T) {
	s, owner, run := waitFixture(t)
	migratePatrolProgress(t, s.DB)
	now := s.now().Unix()
	for i := 0; i < 80; i++ {
		row := patrolProgressWait(run, fmt.Sprintf("old-%03d", i), "resolved", now-7200)
		require.NoError(t, s.DB.Create(&row).Error)
	}
	for i := 0; i < 9; i++ {
		row := patrolProgressWait(run, fmt.Sprintf("pending-%03d", i), "overdue", now-4000)
		require.NoError(t, s.DB.Create(&row).Error)
	}
	foreign := patrolProgressWait(run, "foreign", "overdue", now-1)
	foreign.AnswerUserID = "other-owner"
	require.NoError(t, s.DB.Create(&foreign).Error)
	oldEpoch := patrolProgressWait(run, "old-epoch", "overdue", now-1)
	oldEpoch.WorkerEpoch++
	require.NoError(t, s.DB.Create(&oldEpoch).Error)
	ready := model.TeamTaskReadyFact{OwnerKey: run.OwnerKey, UserID: run.UserID, AnswerUserID: run.AnswerUserID, RunID: run.ID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, TaskID: "ready-task", TaskRevision: 1, ReadyAt: now - 4000, SourceKind: "semantic_acceptance", SourceID: "original-acceptance"}
	require.NoError(t, s.DB.Create(&ready).Error)
	dispatch, terminal := waitTerminal(t, s, run, "original-dispatch", now-10)
	_, err := (TeamDispatchService{DB: s.DB}).Acknowledge(t.Context(), owner, TeamDispatchAckRequest{RecordID: dispatch.ID, RunID: run.ID, TaskID: dispatch.TaskID, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: 1, AckID: "receipt", ObservedEventID: terminal.ID})
	require.NoError(t, err)
	// The ACK clock is real; keep it inside this synthetic report window.
	require.NoError(t, s.DB.Model(&model.TeamDispatchEvent{}).Where("state = ?", "acknowledged").Update("created_at", now-1).Error)
	for i, state := range []string{"reserved", "unknown"} {
		task := model.TeamTask{ID: fmt.Sprintf("task-%d", i), RunID: run.ID, PlanVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskKey: fmt.Sprintf("key-%d", i)}
		require.NoError(t, s.DB.Create(&task).Error)
		step := model.TeamModelStep{ID: fmt.Sprintf("step-%d", i), RunID: run.ID, TaskID: task.ID, IdempotencyKey: task.ID, State: state, CreatedAt: now - 20, UpdatedAt: now - 10}
		grant := model.TeamGrant{ID: fmt.Sprintf("grant-%d", i), RunID: run.ID, TaskID: task.ID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TokenHash: task.ID}
		if state == "unknown" {
			step.SentAt = now - 15
			grant.WorkerEpoch++
		}
		require.NoError(t, s.DB.Create(&grant).Error)
		step.GrantID = grant.ID
		require.NoError(t, s.DB.Create(&step).Error)
	}
	snapshot, err := readTeamPatrolProgress(s.DB, run, now-3600, now, now)
	require.NoError(t, err)
	assert.Equal(t, "partial", snapshot.Coverage)
	assert.Equal(t, model.TeamRoleAssistant, snapshot.ResponsibleRole)
	waits := progressSource(t, snapshot, "wait")
	assert.EqualValues(t, 89, waits.Total)
	assert.EqualValues(t, 9, waits.Relevant)
	assert.EqualValues(t, 9, waits.Unresolved)
	require.Len(t, waits.Items, 8)
	assert.True(t, waits.HasMore)
	assert.Equal(t, "pending-007", waits.AfterID)
	for _, fact := range waits.Items {
		assert.True(t, fact.Unresolved)
		assert.True(t, strings.HasPrefix(fact.ID, "pending-"))
	}
	readies := progressSource(t, snapshot, "ready")
	require.Len(t, readies.Items, 1)
	assert.Equal(t, fmt.Sprint(ready.ID), readies.Items[0].ID)
	assert.Equal(t, "original-acceptance", readies.Items[0].SourceID)
	steps := progressSource(t, snapshot, "model_step")
	require.Len(t, steps.Items, 2)
	assert.Zero(t, steps.Items[0].SentAt, "reservation does not imply start")
	assert.Equal(t, now-15, steps.Items[1].SentAt)
	assert.Equal(t, "current_assignment_scope", steps.Items[0].GrantScope)
	assert.Equal(t, "original_assignment_scope", steps.Items[1].GrantScope, "an original unknown step remains visible without becoming the current grant")
	assert.Equal(t, "grant-1", steps.Items[1].GrantID)
	events := progressSource(t, snapshot, "dispatch_event")
	require.Len(t, events.Items, 2)
	assert.Equal(t, terminal.ID, events.Items[1].ObservedEventID)
	assert.Equal(t, "transport_ack_not_semantic_acceptance", events.Items[1].ReasonCode)
	assert.Zero(t, progressSource(t, snapshot, "semantic_acceptance").Total)
	assert.Contains(t, snapshot.ClientCursorState, "not_reported")
	bytes, err := common.Marshal(snapshot)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(bytes), 64*1024)
	var after model.TeamRun
	require.NoError(t, s.DB.First(&after, "id = ?", run.ID).Error)
	assert.Equal(t, run, after, "read-only snapshot cannot resume or reserve work")
	bad := run
	bad.OwnerKey = "foreign-owner"
	_, err = readTeamPatrolProgress(s.DB, bad, now-3600, now, now)
	require.Error(t, err)
	// Corrupt oversized diagnostic text cannot expand the frozen input budget
	// or turn omission into success. Counts and original source identity survive.
	require.NoError(t, s.DB.Model(&model.TeamWaitRecord{}).Where("id = ?", "pending-000").Update("reason_code", strings.Repeat("x", 70*1024)).Error)
	bounded, err := readTeamPatrolProgress(s.DB, run, now-3600, now, now)
	require.NoError(t, err)
	bytes, err = common.Marshal(bounded)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(bytes), 64*1024)
	assert.Equal(t, "partial", bounded.Coverage)
	assert.EqualValues(t, 89, progressSource(t, bounded, "wait").Total)
}

func TestTeamPatrolProgressGateAndFrozenHistory(t *testing.T) {
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "false")
	s, _, _, run := newPatrolProducerFixture(t, nil)
	// The common run fixture migrates the current schema. Drop the new tables
	// here to model a pre-migration report and exercise the compatibility gate.
	require.NoError(t, s.DB.Migrator().DropTable(&model.TeamWaitScanCursor{}, &model.TeamWaitRecord{}))
	old := flowCheckReport(t, s, run, time.Now().Unix())
	assert.NotContains(t, string(old.ExpertInputJSON), "progress_snapshot")
	assert.False(t, s.DB.Migrator().HasTable(&model.TeamWaitRecord{}))
	migratePatrolProgress(t, s.DB)
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "true")
	_, err := s.patrolTeamGoalsAt(t.Context(), 16, time.Now().Unix()+30)
	require.NoError(t, err)
	var again model.TeamGoalPatrolReport
	require.NoError(t, s.DB.First(&again, "id = ?", old.ID).Error)
	assert.Equal(t, old.ExpertInputJSON, again.ExpertInputJSON)
	assert.Equal(t, old.ExpertInputDigest, again.ExpertInputDigest)

	t.Run("missing_source_is_assistant_owned", func(t *testing.T) {
		t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "false")
		fresh, _, _, current := newPatrolProducerFixture(t, nil)
		t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "true")
		report := flowCheckReport(t, fresh, current, time.Now().Unix())
		assert.Equal(t, "input_missing", report.ExpertQueueState)
		var gap model.TeamGap
		require.NoError(t, fresh.DB.Where("run_id = ? AND missing_item LIKE ?", current.ID, "progress_snapshot_unavailable:%").First(&gap).Error)
		assert.Equal(t, model.TeamRoleAssistant, gap.ResolutionOwner)
	})
}

func TestTeamPatrolProgressSharedFrozenClaimsAndPartialReview(t *testing.T) {
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "false")
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "false")
	t.Setenv("TEAM_FLOW_CHECK_EXECUTION_ENABLED", "false")
	s, _, owner, run := newPatrolProducerFixture(t, func(e *dto.TeamContextEnvelope) {
		var caps map[string]json.RawMessage
		require.NoError(t, common.Unmarshal(e.ToolsCapabilities, &caps))
		caps["flow_check_lane"] = json.RawMessage(`{"schema":"team-flow-check-lane/v1","scheduling":"independent","max_parallel":2}`)
		e.ToolsCapabilities, _ = common.Marshal(caps)
		e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
	})
	migratePatrolProgress(t, s.DB)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamGoalPatrolCheck{}, &model.TeamRoleQuote{}))
	now := time.Now().Unix()
	for i := 0; i < 9; i++ {
		row := patrolProgressWait(*run, fmt.Sprintf("pending-%d", i), "overdue", now-100)
		require.NoError(t, s.DB.Create(&row).Error)
	}
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "true")
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "true")
	report := flowCheckReport(t, s, run, now)
	assert.Equal(t, teamPatrolExecutionContractPending, report.ExpertQueueState, "more than eight facts must still produce a check")
	var frozen teamPatrolCompleteInput
	require.NoError(t, common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &frozen))
	require.NotNil(t, frozen.ProgressSnapshot)
	assert.Equal(t, "partial", frozen.ProgressSnapshot.Coverage)
	require.NoError(t, validateTeamPatrolFrozenRequirements(frozen))
	for _, table := range []any{&model.TeamGrant{}, &model.TeamModelStep{}} {
		var count int64
		require.NoError(t, s.DB.Model(table).Count(&count).Error)
		assert.Zero(t, count, "freezing facts does not purchase execution")
	}
	// The frozen observations survive the diagnostic feature being disabled.
	t.Setenv("TEAM_WAIT_SUPERVISOR_ENABLED", "false")
	t.Setenv("TEAM_FLOW_CHECK_EXECUTION_ENABLED", "true")
	for _, kind := range []string{TeamAssistantFlowCheck, TeamExpertFlowCheck} {
		var check model.TeamGoalPatrolCheck
		require.NoError(t, s.DB.Where("canonical_root_id = ? AND kind = ?", run.ID, kind).First(&check).Error)
		p, err := s.PrepareFlowCheckExecution(t.Context(), owner, run.ID, check.ID, run.ClientInstanceID)
		require.NoError(t, err)
		assert.Equal(t, report.ExpertInputJSON, p.report.ExpertInputJSON)
		req := dto.TeamFlowCheckClaimRequest{Schema: teamFlowClaimSchema, ClientInstanceID: run.ClientInstanceID, ClaimKey: "progress-" + kind, GrantToken: TeamBytesDigest([]byte("progress-grant-" + kind))}
		price := `{"fixture":"synthetic-price"}`
		digest, _ := TeamJSONDigest([]byte(price))
		quote := model.TeamRoleQuote{ID: common.GetUUID(), RunID: run.ID, TaskID: p.Task.ID, OwnerKey: run.OwnerKey, Model: p.Task.Model, ReasoningEffort: p.Task.ReasoningEffort, InputSnapshotID: run.InputSnapshotID, PriceDigest: digest, PricesJSON: model.TeamDocument(price), EstimatedInputBytes: p.InputBytes, MaxOutputTokens: 8192, EstimatedQuota: 500, ExpiresAt: now + 3600, CreatedAt: now}
		claim := claimFlowFixture(t, s, owner, p, req, quote)
		var record model.TeamRoleBundleRecord
		require.NoError(t, s.DB.Where("task_id = ?", p.Task.ID).First(&record).Error)
		var bundle TeamRoleBundle
		require.NoError(t, common.DecodeJsonStrict([]byte(record.Content), &bundle))
		outputs := strings.Join(bundle.Contract.Outputs, "\n")
		assert.Contains(t, outputs, "coverage=partial requires quality=needs_attention or blocked, never good")
		assert.Contains(t, outputs, "owner=assistant and a concrete resume_condition")
		assert.Contains(t, outputs, "actual frozen input source goal-patrol:"+report.ID)
		assert.Contains(t, outputs, "never invent new input sources")
		found := false
		for _, input := range bundle.Inputs {
			if input.Key == "escalation_evidence" {
				found = true
				assert.Equal(t, string(report.ExpertInputJSON), input.Body)
				assert.Equal(t, report.ExpertInputDigest, input.Digest)
			}
		}
		require.True(t, found)
		for _, quality := range []string{"good", "needs_attention"} {
			raw := flowRoleResultBody(t, p, claim)
			var result dto.TeamRoleResult
			require.NoError(t, common.DecodeJsonStrict(raw, &result))
			var decision map[string]any
			require.NoError(t, common.Unmarshal([]byte(result.Decisions[0]), &decision))
			decision["quality"] = quality
			if kind == TeamExpertFlowCheck && quality != "good" {
				decision["next_actions"] = []string{"assistant inspects the omitted original facts without redispatch"}
			}
			body, err := common.Marshal(decision)
			require.NoError(t, err)
			result.Decisions[0] = string(body)
			raw, err = common.Marshal(result)
			require.NoError(t, err)
			response, err := common.Marshal(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": string(raw)}}}}})
			require.NoError(t, err)
			responseDigest, err := TeamJSONDigest(response)
			require.NoError(t, err)
			source := teamFlowResultSource{Check: p.Check, Task: p.Task, Bundle: bundle, Report: report, Step: model.TeamModelStep{State: "completed", ResponseJSON: model.TeamDocument(response), ResponseDigest: responseDigest}}
			err = validateTeamFlowRoleResult(&source, result, raw)
			if quality == "good" {
				require.Error(t, err, "partial evidence cannot attest all work is good")
			} else {
				require.NoError(t, err)
			}
		}
	}
}
