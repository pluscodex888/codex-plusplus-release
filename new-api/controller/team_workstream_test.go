package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func teamRunProjectionFixture(t *testing.T) (*gin.Engine, model.TeamRun) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = previousDB
		require.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.TeamRun{}, &model.TeamTask{}, &model.TeamTaskDependency{}, &model.TeamRoleBundleRecord{}, &model.TeamHandoffCandidate{}, &model.TeamGap{}, &model.TeamGoalPatrolReport{}, &model.TeamModelStep{}, &model.TeamGrant{}, &model.TeamToolOperation{}))
	owner := service.TeamOwner{UserID: 941, AnswerUserID: "projection-owner"}
	ownerJSON, err := common.Marshal([]any{owner.UserID, owner.AnswerUserID})
	require.NoError(t, err)
	run := model.TeamRun{ID: "run-projection", OwnerKey: service.TeamBytesDigest(ownerJSON), UserID: owner.UserID, AnswerUserID: owner.AnswerUserID,
		ProjectID: "project-projection", SessionID: "session-projection", State: "running", Version: 4, WorkerEpoch: 3,
		InputSnapshotID: "receipt-current", GoalAnchorDigest: "current-goal-anchor", LatestTurnID: "turn-current", EventSequence: 6,
		LabelsJSON: `[{"role_key":"assistant"}]`, MaxModelSteps: 8, StartedModelSteps: 1, MaxCostQuota: 900, SettledQuota: 12, BudgetPolicyVersion: "budget-v1"}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("id", owner.UserID)
		common.SetContextKey(c, constant.ContextKeyAnswerUserID, owner.AnswerUserID)
		c.Next()
	})
	router.GET("/api/team/runs/:run_id", GetTeamRun)
	return router, run
}

func readTeamRunProjection(t *testing.T, router *gin.Engine, runID string) map[string]json.RawMessage {
	t.Helper()
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/team/runs/"+runID, nil))
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Header().Get("Content-Type"), "application/json")
	var response struct {
		Success bool                       `json:"success"`
		Data    map[string]json.RawMessage `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response), recorder.Body.String())
	require.True(t, response.Success)
	return response.Data
}

func TestTeamRunWorkstreamProjection(t *testing.T) {
	for _, test := range []struct {
		name            string
		state           string
		intent          model.TeamDocument
		digest          string
		assistantReply  string
		assistantAction string
		nextAction      string
	}{
		{name: "pending_classification", state: "planning", nextAction: "assistant_classify_turn"},
		{name: "completed_side_task", state: "completed", intent: `{"kind":"side_task","confidence":"high","summary":"Answer the separate terminology question","workstream_id":"workstream-projection","evidence_refs":["turn:turn-current"]}`, digest: "classified-intent-digest", assistantReply: "旁路答复：\"CAS\" 指比较后交换。\n主项目继续运行。", assistantAction: "respond", nextAction: "publish_intake_reply"},
	} {
		t.Run(test.name, func(t *testing.T) {
			router, run := teamRunProjectionFixture(t)
			parent := run
			parent.ID = "run-primary"
			require.NoError(t, model.DB.Create(&parent).Error)
			run.ParentRunID, run.SourceRunID = "run-primary", "run-primary"
			run.WorkstreamID, run.WorkstreamKind = "workstream-projection", "intake"
			run.SourceRunVersion, run.SourceWorkerEpoch = 7, 5
			run.SourceReceiptID, run.SourceGoalAnchor = "receipt-source", "source-goal-anchor"
			run.State, run.IntentJSON, run.IntentDigest = test.state, test.intent, test.digest
			run.AssistantReply, run.AssistantAction = model.TeamDocument(test.assistantReply), test.assistantAction
			if test.assistantReply != "" {
				run.AssistantReplyDigest = service.TeamBytesDigest([]byte(test.assistantReply))
			}
			run.NextAction, run.NextCheckAt = test.nextAction, 1800000030
			require.NoError(t, model.DB.Create(&run).Error)

			data := readTeamRunProjection(t, router, run.ID)
			expected := map[string]any{
				"parent_run_id": "run-primary", "workstream_id": "workstream-projection", "workstream_kind": "intake",
				"source_run_id": "run-primary", "source_run_version": 7, "source_worker_epoch": 5,
				"source_receipt_id": "receipt-source", "source_goal_anchor": "source-goal-anchor",
				"intent_digest": test.digest, "next_action": test.nextAction, "next_check_at": 1800000030,
				"assistant_reply": test.assistantReply, "assistant_reply_digest": run.AssistantReplyDigest, "assistant_action": test.assistantAction,
				"state": test.state, "input_snapshot_id": "receipt-current", "goal_anchor_digest": "current-goal-anchor",
			}
			for key, value := range expected {
				require.Contains(t, data, key)
				body, err := common.Marshal(value)
				require.NoError(t, err)
				assert.JSONEq(t, string(body), string(data[key]), key)
			}
			require.Contains(t, data, "intent")
			if test.intent == "" {
				assert.Equal(t, "null", string(data["intent"]))
			} else {
				assert.JSONEq(t, string(test.intent), string(data["intent"]))
			}
			if test.state == "completed" {
				assert.JSONEq(t, `"turn"`, string(data["completion_scope"]))
			} else {
				assert.NotContains(t, data, "completion_scope")
			}
			assert.JSONEq(t, `[]`, string(data["tasks"]))
			assert.JSONEq(t, `[]`, string(data["handoffs"]))
			assert.JSONEq(t, `{"max_model_steps":8,"started_model_steps":1,"max_cost_quota":900,"reserved_quota":0,"settled_quota":12,"policy_version":"budget-v1"}`, string(data["budget"]))
			parentData := readTeamRunProjection(t, router, parent.ID)
			assert.JSONEq(t, `"running"`, string(parentData["state"]))
			assert.NotContains(t, parentData, "completion_scope")
			assert.NotContains(t, parentData, "assistant_reply")
		})
	}
}

func TestTeamRunHistoricalProjectionWithPatrolExpertResult(t *testing.T) {
	for _, test := range []struct {
		state  string
		result model.TeamDocument
		digest string
	}{
		{state: "not_requested"},
		{state: "pending"},
		{state: "failed"},
		{state: "completed", result: `{"summary":"The objective remains aligned","findings":[]}`, digest: "expert-result-digest"},
	} {
		t.Run(test.state, func(t *testing.T) {
			router, run := teamRunProjectionFixture(t)
			require.NoError(t, model.DB.Create(&run).Error)
			report := model.TeamGoalPatrolReport{ID: "patrol-projection", OwnerKey: run.OwnerKey, RunID: run.ID, ProjectID: run.ProjectID,
				WindowStart: 1800000000, WindowEnd: 1800003600, Quality: "good", EvaluationJSON: `{"quality":"good"}`,
				ObjectiveAuditJSON: `{"revision":2}`, ExpertState: test.state, ExpertResultJSON: test.result, ExpertResultDigest: test.digest}
			require.NoError(t, model.DB.Create(&report).Error)

			data := readTeamRunProjection(t, router, run.ID)
			for _, key := range []string{"parent_run_id", "workstream_id", "workstream_kind", "source_run_id", "source_run_version", "source_worker_epoch", "source_receipt_id", "source_goal_anchor", "intent", "intent_digest", "assistant_reply", "assistant_reply_digest", "assistant_action", "completion_scope", "next_action", "next_check_at"} {
				assert.NotContains(t, data, key)
			}
			assert.JSONEq(t, `"running"`, string(data["state"]))
			assert.JSONEq(t, `[{"role_key":"assistant"}]`, string(data["roles"]))
			assert.JSONEq(t, `[]`, string(data["tasks"]))
			var reports []map[string]json.RawMessage
			require.NoError(t, common.Unmarshal(data["patrol_reports"], &reports))
			require.Len(t, reports, 1)
			assert.JSONEq(t, `{"quality":"good"}`, string(reports[0]["evaluation"]))
			assert.JSONEq(t, `{"revision":2}`, string(reports[0]["objective_audit"]))
			stateJSON, err := common.Marshal(test.state)
			require.NoError(t, err)
			assert.JSONEq(t, string(stateJSON), string(reports[0]["expert_state"]))
			require.Contains(t, reports[0], "expert_result")
			if test.result == "" {
				assert.Equal(t, "null", string(reports[0]["expert_result"]))
			} else {
				assert.JSONEq(t, string(test.result), string(reports[0]["expert_result"]))
			}
			digestJSON, err := common.Marshal(test.digest)
			require.NoError(t, err)
			assert.JSONEq(t, string(digestJSON), string(reports[0]["expert_result_digest"]))
		})
	}
}

// Execution validation is exercised by the service tests. This fixture starts
// from an accepted durable report and checks the real HTTP retry contract.
func TestTeamRoleResultStoredReplayResponseContract(t *testing.T) {
	for _, test := range []struct {
		name, kind, state, action string
	}{
		{"completed_side", "assistant_reply", "completed", "respond"},
		{"partial_side", "assistant_reply", "running", "continue"},
		{"clarification_side", "assistant_reply", "awaiting_user", "clarify"},
		{"budget_wait_side", "assistant_reply", "awaiting_assistant", "continue"},
		{"source_stopped_fact", "assistant_reply", "needs_rebase", "respond"},
		{"ordinary_project_handoff", "role_result", "running", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			router, run := teamRunProjectionFixture(t)
			require.NoError(t, model.DB.AutoMigrate(&model.TeamRoleSubmission{}))
			router.POST("/api/team/runs/:run_id/role_result", SubmitTeamRoleResult)
			parent := run
			parent.ID = "run-primary"
			if test.state == "needs_rebase" {
				parent.State = "paused"
			}
			require.NoError(t, model.DB.Create(&parent).Error)
			run.State, run.ClientInstanceID = test.state, "projection-client"
			if test.kind == "assistant_reply" {
				run.ParentRunID, run.SourceRunID = parent.ID, parent.ID
				run.WorkstreamID, run.WorkstreamKind = run.ID, "intake"
				run.AssistantReply = "持久答复：已保存当前旁路事实。\n主线未由此完成。"
				run.AssistantReplyDigest = service.TeamBytesDigest([]byte(run.AssistantReply))
				run.AssistantAction = test.action
			}
			require.NoError(t, model.DB.Create(&run).Error)
			result, err := common.Marshal(dto.TeamRoleResult{SchemaVersion: 1, TaskID: "task-replay", RoleKey: "assistant",
				ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: run.InputSnapshotID, ActivityKind: "discovery",
				Outcome: "delivered", Summary: "Stored role report", NextRecipient: "assistant"})
			require.NoError(t, err)
			digest, err := service.TeamJSONDigest(result)
			require.NoError(t, err)
			candidate := model.TeamHandoffCandidate{ID: "candidate-replay", RunID: run.ID, TaskID: "task-replay", Kind: test.kind,
				RunVersion: run.Version, State: "accepted", CommitID: "main-commit-sentinel", FileDigest: "main-file-sentinel",
				PayloadDigest: "main-payload-sentinel", Content: `{"main_handoff":"sentinel"}`}
			require.NoError(t, model.DB.Create(&candidate).Error)
			submission := model.TeamRoleSubmission{ID: "submission-replay", RunID: run.ID, TaskID: candidate.TaskID,
				ModelStepID: "model-step-replay", ResultDigest: digest, ResultJSON: model.TeamDocument(result), CandidateID: candidate.ID, State: "accepted"}
			require.NoError(t, model.DB.Create(&submission).Error)
			request, err := common.Marshal(service.TeamRoleSubmitRequest{ClientInstanceID: run.ClientInstanceID,
				ModelStepID: submission.ModelStepID, Result: result})
			require.NoError(t, err)
			var previousResponse string
			for retry := 0; retry < 2; retry++ {
				recorder := httptest.NewRecorder()
				router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/team/runs/"+run.ID+"/role_result", bytes.NewReader(request)))
				require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
				var response struct {
					Success bool                       `json:"success"`
					Data    map[string]json.RawMessage `json:"data"`
				}
				require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
				require.True(t, response.Success)
				if retry > 0 {
					assert.JSONEq(t, previousResponse, recorder.Body.String())
				}
				previousResponse = recorder.Body.String()
				if test.kind == "assistant_reply" {
					expected := map[string]any{"candidate_id": candidate.ID, "kind": test.kind, "state": test.state,
						"assistant_reply": string(run.AssistantReply), "assistant_reply_digest": run.AssistantReplyDigest, "assistant_action": test.action}
					if test.state == "completed" {
						expected["completion_scope"] = "turn"
					}
					want, err := common.Marshal(expected)
					require.NoError(t, err)
					actual, err := common.Marshal(response.Data)
					require.NoError(t, err)
					assert.JSONEq(t, string(want), string(actual))
					for _, key := range []string{"commit_id", "file_digest", "payload_digest", "content"} {
						assert.NotContains(t, response.Data, key)
					}
				} else {
					assert.Len(t, response.Data, 5)
					for key, value := range map[string]string{"candidate_id": candidate.ID, "commit_id": candidate.CommitID,
						"file_digest": candidate.FileDigest, "payload_digest": candidate.PayloadDigest, "content": string(candidate.Content)} {
						want, err := common.Marshal(value)
						require.NoError(t, err)
						assert.JSONEq(t, string(want), string(response.Data[key]), key)
					}
				}
			}
			if test.kind == "assistant_reply" {
				data := readTeamRunProjection(t, router, run.ID)
				if test.state == "completed" {
					assert.JSONEq(t, `"turn"`, string(data["completion_scope"]))
				} else {
					assert.NotContains(t, data, "completion_scope")
				}
				assert.JSONEq(t, `[]`, string(data["handoffs"]))
			}
			var unchanged model.TeamRun
			require.NoError(t, model.DB.First(&unchanged, "id = ?", parent.ID).Error)
			assert.Equal(t, parent, unchanged)
		})
	}
}
