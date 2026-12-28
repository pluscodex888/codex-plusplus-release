package service

import (
	"encoding/json"
	"fmt"
	"strconv"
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

func patrolRequirementsFixture(t *testing.T) (TeamRunService, *model.TeamRun, model.TeamGoalPatrolReport) {
	t.Helper()
	s, _, _, run := newPatrolProducerFixture(t, nil)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	now := time.Now().Unix()
	report := model.TeamGoalPatrolReport{ID: common.GetUUID(), OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, RunID: run.ID, SessionID: run.SessionID, InputSnapshotID: run.InputSnapshotID, GoalAnchorDigest: run.GoalAnchorDigest, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, WorkspaceEpoch: run.WorkspaceEpoch, WindowStart: now - 3600, WindowEnd: now, CreatedAt: now, ObjectiveAuditJSON: model.TeamDocument(`{"schema_version":1}`)}
	return s, run, report
}

// These rows represent frozen persisted observations in the isolated fixture.
// They do not claim that an intake planner, relay or document ACK was executed.
func seedPatrolRequirementTurn(t *testing.T, db *gorm.DB, run model.TeamRun, raw string, acceptedAt int64) model.TeamRunTurn {
	t.Helper()
	id := common.GetUUID()
	turn := model.TeamRunTurn{ID: id, OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, SessionID: run.SessionID, IdempotencyKey: "requirements-" + id, ClientTurnID: "requirements-" + id, RunID: run.ID, InputSnapshotID: run.InputSnapshotID, RequestDigest: TeamBytesDigest([]byte(raw)), InputJSON: model.TeamDocument(raw), Amendment: run.ParentRunID == "", TurnKind: "bounded_amendment", WorkstreamID: run.WorkstreamID, ParentTurnID: run.LatestTurnID, RunVersion: run.Version, CreatedAt: acceptedAt}
	if run.WorkstreamKind == "intake" {
		turn.TurnKind = "pending_classification"
	}
	require.NoError(t, db.Create(&turn).Error)
	return turn
}

func seedPatrolRequirementIntake(t *testing.T, db *gorm.DB, root model.TeamRun, state string, change func(*model.TeamRun)) (model.TeamRun, model.TeamRunTurn) {
	t.Helper()
	child := root
	child.ID, child.BindingID = common.GetUUID(), common.GetUUID()
	child.ParentRunID, child.SourceRunID, child.WorkstreamKind = root.ID, root.ID, "intake"
	child.WorkstreamID, child.LatestTurnID, child.State = child.ID, root.LatestTurnID, state
	child.SourceRunVersion, child.SourceWorkerEpoch, child.SourceReceiptID, child.SourceGoalAnchor = root.Version, root.WorkerEpoch, root.InputSnapshotID, root.GoalAnchorDigest
	child.CreatedAt, child.UpdatedAt, child.EventSequence = root.CreatedAt+10, root.CreatedAt+10, 0
	child.IntentJSON, child.IntentDigest, child.IntakePlanDigest = "", "", ""
	child.AssistantReply, child.AssistantReplyDigest, child.AssistantAction = "", "", ""
	if change != nil {
		change(&child)
	}
	var receipt model.TeamContextReceipt
	var binding model.TeamWorkspaceBinding
	require.NoError(t, db.Where("id = ?", root.InputSnapshotID).First(&receipt).Error)
	require.NoError(t, db.Where("id = ?", root.BindingID).First(&binding).Error)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope))
	envelope.ProjectID, envelope.TeamID, envelope.SessionID = child.ProjectID, strconv.FormatInt(child.TeamID, 10), child.SessionID
	envelope.ClientInstanceID, envelope.WorkspaceID, envelope.WorkspaceEpoch = child.ClientInstanceID, child.WorkspaceID, child.WorkspaceEpoch
	envelopeBody, err := common.Marshal(envelope)
	require.NoError(t, err)
	receipt.ID, receipt.BindingID, receipt.IdempotencyKey = common.GetUUID(), child.BindingID, "requirements-branch-"+child.ID
	receipt.OwnerKey, receipt.UserID, receipt.AnswerUserID, receipt.TeamID = child.OwnerKey, child.UserID, child.AnswerUserID, child.TeamID
	receipt.ProjectID, receipt.SessionID, receipt.WorkspaceEpoch = child.ProjectID, child.SessionID, child.WorkspaceEpoch
	receipt.EnvelopeJSON = model.TeamDocument(envelopeBody)
	receipt.Digest, err = TeamJSONDigest(envelopeBody)
	require.NoError(t, err)
	child.InputSnapshotID = receipt.ID
	binding.ID, binding.OwnerKey, binding.UserID, binding.AnswerUserID = child.BindingID, child.OwnerKey, child.UserID, child.AnswerUserID
	binding.TeamID, binding.ProjectID, binding.SessionID = child.TeamID, child.ProjectID, child.SessionID
	binding.ClientInstanceID, binding.WorkspaceID, binding.WorkspaceEpoch = child.ClientInstanceID, child.WorkspaceID, child.WorkspaceEpoch
	binding.LatestReceiptID, binding.LatestDigest = receipt.ID, receipt.Digest
	require.NoError(t, db.Create(&binding).Error)
	require.NoError(t, db.Create(&receipt).Error)
	require.NoError(t, db.Create(&child).Error)
	raw := fmt.Sprintf(`{"request":"persisted %s intake","run":"%s"}`, state, child.ID)
	turn := seedPatrolRequirementTurn(t, db, child, raw, child.CreatedAt)
	child.LatestTurnID = turn.ID
	require.NoError(t, db.Model(&model.TeamRun{}).Where("id = ?", child.ID).Update("latest_turn_id", turn.ID).Error)
	return child, turn
}

func seedPatrolRequirementPlanner(t *testing.T, db *gorm.DB, run model.TeamRun, turn model.TeamRunTurn, plan dto.TeamPlan) model.TeamPlannerAttempt {
	t.Helper()
	view, err := common.Marshal(map[string]any{"current_turn_id": turn.ID, "current_input": json.RawMessage(turn.InputJSON), "input_snapshot_id": turn.InputSnapshotID})
	require.NoError(t, err)
	request, err := common.Marshal(map[string]any{"model": "fixture-assistant", "instructions": "provider-request-not-in-patrol", "input": []map[string]string{{"role": "user", "content": string(view)}}})
	require.NoError(t, err)
	requestDigest, err := TeamJSONDigest(request)
	require.NoError(t, err)
	planBody, err := common.Marshal(plan)
	require.NoError(t, err)
	response, err := common.Marshal(map[string]any{"status": "completed", "output": []map[string]any{{"type": "message", "role": "assistant", "status": "completed", "content": []map[string]string{{"type": "output_text", "text": string(planBody)}}}}})
	require.NoError(t, err)
	_, err = ParseTeamPlannerResponse(response)
	require.NoError(t, err)
	responseDigest, err := TeamJSONDigest(response)
	require.NoError(t, err)
	id := common.GetUUID()
	planner := model.TeamPlannerAttempt{ID: id, RunID: run.ID, OwnerKey: run.OwnerKey, IdempotencyKey: "requirements-planner-" + id, RunVersion: turn.RunVersion, InputSnapshotID: turn.InputSnapshotID, RequestJSON: model.TeamDocument(request), RequestDigest: requestDigest, WireDigest: TeamBytesDigest([]byte("frozen-wire:" + id)), WireProtocol: "responses"}
	require.NoError(t, db.Create(&planner).Error)
	step := model.TeamModelStep{ID: planner.ID, RunID: run.ID, IdempotencyKey: "requirements-planner-" + id, State: "completed", Sequence: 1, RequestJSON: planner.RequestJSON, RequestDigest: requestDigest, ResponseJSON: model.TeamDocument(response), ResponseDigest: responseDigest}
	require.NoError(t, db.Create(&step).Error)
	return planner
}

func readPatrolRequirementsFixture(t *testing.T, db *gorm.DB, run model.TeamRun, report model.TeamGoalPatrolReport) ([]dto.TeamPatrolRequirement, []teamPatrolRequirementEvidence) {
	t.Helper()
	items, evidence, gaps, err := readTeamPatrolRequirements(db, run, report)
	require.NoError(t, err)
	require.Empty(t, gaps)
	return items, evidence
}

func patrolRequirementIndex(t *testing.T, items []dto.TeamPatrolRequirement) map[string]dto.TeamPatrolRequirement {
	t.Helper()
	byID := map[string]dto.TeamPatrolRequirement{}
	for _, item := range items {
		_, exists := byID[item.RequirementID]
		require.False(t, exists, "duplicate frozen requirement %s", item.RequirementID)
		byID[item.RequirementID] = item
	}
	return byID
}

func patrolRequirementsInput(t *testing.T, run model.TeamRun, report model.TeamGoalPatrolReport, items []dto.TeamPatrolRequirement, evidence []teamPatrolRequirementEvidence) teamPatrolCompleteInput {
	t.Helper()
	return teamPatrolCompleteInput{Schema: teamPatrolInputV2, ReportID: report.ID, RunID: run.ID, ProjectID: run.ProjectID, SessionID: run.SessionID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, WorkspaceEpoch: run.WorkspaceEpoch, ConfigSnapshotID: run.ConfigSnapshotID, ConfigSnapshotDigest: run.ConfigSnapshotDigest, WindowStart: report.WindowStart, WindowEnd: report.WindowEnd, Requirements: items, RequirementsDigest: teamPatrolRequirementsDigest(items), RequirementEvidence: evidence}
}

func patrolRequirementReviews(items []dto.TeamPatrolRequirement) []dto.TeamPatrolRequirementReview {
	reviews := make([]dto.TeamPatrolRequirementReview, len(items))
	for i, item := range items {
		reviews[i] = dto.TeamPatrolRequirementReview{RequirementID: item.RequirementID, InputSHA256: item.InputSHA256, HandlingDigest: item.HandlingDigest, AssistantJudgment: "correct", Resolution: "resolved", Reason: "Review of the frozen persisted evidence.", EvidenceRefs: append([]string(nil), item.EvidenceRefs...), CorrectionOwner: model.TeamRoleAssistant, CorrectionAction: "assistant supplies the missing evidence and reconciles this exact requirement"}
		if len(item.MissingEvidence) != 0 {
			reviews[i].AssistantJudgment, reviews[i].Resolution = "insufficient_evidence", "unknown"
		}
	}
	return reviews
}

func TestTeamPatrolRequirementsPreserveEveryOriginalAndIntakeState(t *testing.T) {
	s, run, report := patrolRequirementsFixture(t)
	var original model.TeamRunTurn
	require.NoError(t, s.DB.Where("id = ?", run.LatestTurnID).First(&original).Error)
	middle := seedPatrolRequirementTurn(t, s.DB, *run, "{\n  \"supplement\": \"保留中间原文 <>&\", \"items\": [2, 1]\n}\n", report.WindowStart-7200)
	latest := seedPatrolRequirementTurn(t, s.DB, *run, `"later request does not replace the earlier supplement"`, report.WindowEnd)
	expected := map[string]model.TeamRunTurn{original.ID: original, middle.ID: middle, latest.ID: latest}
	states := map[string]string{}
	for _, state := range []string{"planning", "awaiting_scope_review", "awaiting_assistant", "running", "completed", "failed", "canceled", "needs_rebase"} {
		child, turn := seedPatrolRequirementIntake(t, s.DB, *run, state, nil)
		expected[turn.ID], states[child.ID] = turn, state
	}
	items, evidence := readPatrolRequirementsFixture(t, s.DB, *run, report)
	require.Len(t, items, len(expected))
	index := patrolRequirementIndex(t, items)
	for id, turn := range expected {
		item, ok := index["turn:"+id]
		require.True(t, ok, "accepted turn %s was omitted", id)
		assert.Equal(t, string(turn.InputJSON), item.UserInputJSON)
		assert.Equal(t, TeamBytesDigest([]byte(turn.InputJSON)), item.InputSHA256)
		assert.Equal(t, turn.InputSnapshotID, item.ReceiptID)
		assert.Equal(t, "unreviewed", item.CoverageReason)
		assert.Contains(t, item.EvidenceRefs, "run:"+turn.RunID)
		if state, ok := states[turn.RunID]; ok {
			assert.Equal(t, state, item.RunState)
		}
	}
	for _, item := range evidence {
		assert.Equal(t, TeamBytesDigest([]byte(item.BodyJSON)), item.SHA256)
	}
	// Delaying expert dispatch cannot rewrite this already-built v2 input.
	body, gaps, err := buildTeamPatrolCompleteInput(s.DB, *run, &report)
	require.NoError(t, err)
	require.Empty(t, gaps)
	var frozen teamPatrolCompleteInput
	require.NoError(t, common.DecodeJsonStrict(body, &frozen))
	assert.Equal(t, teamPatrolInputV2, frozen.Schema)
	require.Len(t, frozen.Requirements, len(expected))
	late := seedPatrolRequirementTurn(t, s.DB, *run, `"arrived while the report waited for dispatch"`, report.WindowEnd)
	assert.NotContains(t, patrolRequirementIndex(t, frozen.Requirements), "turn:"+late.ID)
	next, _ := readPatrolRequirementsFixture(t, s.DB, *run, report)
	assert.Contains(t, patrolRequirementIndex(t, next), "turn:"+late.ID)
}

func TestTeamPatrolRequirementsExcludeForeignScopesAndGrandchildren(t *testing.T) {
	s, root, report := patrolRequirementsFixture(t)
	allowed, allowedTurn := seedPatrolRequirementIntake(t, s.DB, *root, "completed", nil)
	mutations := map[string]func(*model.TeamRun){
		"owner":          func(r *model.TeamRun) { r.OwnerKey = "foreign-owner" },
		"user":           func(r *model.TeamRun) { r.UserID++ },
		"answer_user":    func(r *model.TeamRun) { r.AnswerUserID += "-foreign" },
		"project":        func(r *model.TeamRun) { r.ProjectID = common.GetUUID() },
		"team":           func(r *model.TeamRun) { r.TeamID++ },
		"session":        func(r *model.TeamRun) { r.SessionID += "-foreign" },
		"client":         func(r *model.TeamRun) { r.ClientInstanceID += "-foreign" },
		"workspace":      func(r *model.TeamRun) { r.WorkspaceID += "-foreign" },
		"epoch":          func(r *model.TeamRun) { r.WorkspaceEpoch += "-foreign" },
		"source_run":     func(r *model.TeamRun) { r.SourceRunID = common.GetUUID() },
		"different_root": func(r *model.TeamRun) { r.ParentRunID, r.SourceRunID, r.WorkstreamKind = "", "", "" },
		"grandchild":     func(r *model.TeamRun) { r.ParentRunID, r.SourceRunID = allowed.ID, allowed.ID },
		"not_intake":     func(r *model.TeamRun) { r.WorkstreamKind = "other" },
	}
	for name, mutate := range mutations {
		_, hidden := seedPatrolRequirementIntake(t, s.DB, *root, "completed", mutate)
		items, evidence := readPatrolRequirementsFixture(t, s.DB, *root, report)
		index := patrolRequirementIndex(t, items)
		assert.Contains(t, index, "turn:"+allowedTurn.ID, name)
		assert.NotContains(t, index, "turn:"+hidden.ID, name)
		for _, item := range evidence {
			assert.NotEqual(t, hidden.RunID, item.RunID, "foreign evidence leaked: %s", name)
		}
	}
}

func TestTeamPatrolRequirementsFreezePersistedHandlingEvidence(t *testing.T) {
	s, run, report := patrolRequirementsFixture(t)
	child, turn := seedPatrolRequirementIntake(t, s.DB, *run, "completed", nil)
	intent := dto.TeamPlanIntent{Kind: "side_task", Confidence: "high", Summary: "A separately handled user supplement.", WorkstreamID: child.ID, EvidenceRefs: []string{"turn:" + turn.ID}}
	intentBody, err := common.Marshal(intent)
	require.NoError(t, err)
	intentDigest, err := TeamJSONDigest(intentBody)
	require.NoError(t, err)
	reply := "Persisted complete reply\n保留已处理补充的实际答复。"
	plan := dto.TeamPlan{Version: 1, Action: "continue", Summary: "The original planner schedules the side work.", Intent: &intent}
	planBody, err := common.Marshal(plan)
	require.NoError(t, err)
	planDigest, err := TeamJSONDigest(planBody)
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", child.ID).Updates(map[string]any{"intent_json": string(intentBody), "intent_digest": intentDigest, "intake_plan_digest": planDigest, "assistant_reply": reply, "assistant_reply_digest": TeamBytesDigest([]byte(reply)), "assistant_action": "respond", "next_action": "publish_assistant_reply"}).Error)
	require.NoError(t, s.DB.Model(&model.TeamRunTurn{}).Where("id = ?", turn.ID).Updates(map[string]any{"turn_kind": "side_task", "intent_digest": intentDigest}).Error)
	result := `{"outcome":"delivered","summary":"persisted result bytes"}`
	task := model.TeamTask{ID: common.GetUUID(), RunID: child.ID, TaskKey: "seeded-side-result", PlanVersion: child.Version, RoleKey: model.TeamRoleAssistant, Purpose: "assistant_side_task", CoordinatorRole: model.TeamRoleAssistant, State: "succeeded", ResultJSON: model.TeamDocument(result), ResultDigest: TeamBytesDigest([]byte(result))}
	require.NoError(t, s.DB.Create(&task).Error)
	const secret = "private-grant-token-must-not-enter-patrol-input"
	grant := model.TeamGrant{ID: common.GetUUID(), RunID: child.ID, TaskID: task.ID, TokenHash: secret, RunVersion: child.Version, WorkerEpoch: child.WorkerEpoch, State: "completed"}
	require.NoError(t, s.DB.Create(&grant).Error)
	op := model.TeamToolOperation{ID: common.GetUUID(), RunID: child.ID, TaskID: task.ID, GrantID: grant.ID, OperationKey: "seeded-operation", ToolName: "read_file", State: "completed", ResultJSON: model.TeamDocument(result), ResultDigest: TeamBytesDigest([]byte(result))}
	require.NoError(t, s.DB.Create(&op).Error)
	planner := seedPatrolRequirementPlanner(t, s.DB, child, turn, plan)
	submission := model.TeamRoleSubmission{ID: common.GetUUID(), RunID: child.ID, TaskID: task.ID, ModelStepID: common.GetUUID(), State: "accepted", ResultJSON: model.TeamDocument(result), ResultDigest: TeamBytesDigest([]byte(result)), ValidationJSON: model.TeamDocument(`{"validated":true}`)}
	require.NoError(t, s.DB.Create(&submission).Error)
	items, evidence := readPatrolRequirementsFixture(t, s.DB, *run, report)
	item := patrolRequirementIndex(t, items)["turn:"+turn.ID]
	assert.Equal(t, "side_task", item.TurnKind)
	assert.Equal(t, "completed", item.RunState)
	assert.Empty(t, item.MissingEvidence, "a continuation reply may differ from its original planner summary")
	byRef := map[string]teamPatrolRequirementEvidence{}
	for _, entry := range evidence {
		byRef[entry.Ref] = entry
	}
	for _, ref := range []string{"run:" + child.ID, "classification:" + turn.ID, "task:" + task.ID, "grant:" + grant.ID, "operation:" + op.ID, "planner:" + planner.ID, "submission:" + submission.ID} {
		assert.Contains(t, item.EvidenceRefs, ref)
		entry, ok := byRef[ref]
		require.True(t, ok, "persisted evidence was omitted: %s", ref)
		assert.Equal(t, child.ID, entry.RunID)
		assert.Equal(t, TeamBytesDigest([]byte(entry.BodyJSON)), entry.SHA256)
	}
	var frozenRun struct {
		IntentJSON           string `json:"intent_json"`
		IntentDigest         string `json:"intent_digest"`
		AssistantReply       string `json:"assistant_reply"`
		AssistantReplyDigest string `json:"assistant_reply_digest"`
	}
	require.NoError(t, common.Unmarshal([]byte(byRef["classification:"+turn.ID].BodyJSON), &frozenRun))
	assert.Equal(t, string(intentBody), frozenRun.IntentJSON)
	assert.Equal(t, intentDigest, frozenRun.IntentDigest)
	assert.Equal(t, reply, frozenRun.AssistantReply)
	assert.Equal(t, TeamBytesDigest([]byte(reply)), frozenRun.AssistantReplyDigest)
	encoded, err := common.Marshal(evidence)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), secret)
	assert.NotContains(t, string(encoded), "provider-request-not-in-patrol")
}

func TestTeamPatrolRequirementsInternalPaginationHasNoTurnHoles(t *testing.T) {
	s, run, report := patrolRequirementsFixture(t)
	var original []model.TeamRunTurn
	require.NoError(t, s.DB.Where("run_id = ?", run.ID).Find(&original).Error)
	expected := map[string]string{}
	for _, turn := range original {
		expected["turn:"+turn.ID] = string(turn.InputJSON)
	}
	for i := 0; i < 130; i++ {
		turn := seedPatrolRequirementTurn(t, s.DB, *run, fmt.Sprintf(`{"supplement":%d}`, i), report.WindowStart-int64(i+1))
		expected["turn:"+turn.ID] = string(turn.InputJSON)
	}
	items, _ := readPatrolRequirementsFixture(t, s.DB, *run, report)
	require.Len(t, items, len(expected), "all three internal pages must be included")
	index := patrolRequirementIndex(t, items)
	for id, raw := range expected {
		item, ok := index[id]
		require.True(t, ok, "turn disappeared across an internal page: %s", id)
		assert.Equal(t, raw, item.UserInputJSON)
	}
}

func TestTeamPatrolRequirementsRejectCumulativeRealByteOverflow(t *testing.T) {
	s, run, report := patrolRequirementsFixture(t)
	// Each individual original is valid JSON; their combined preserved bytes
	// exceed the real 4 MiB context limit, without reducing a production budget.
	require.Equal(t, 4<<20, dto.TeamContextByteBudget)
	raw := `"` + strings.Repeat("x", 64<<10) + `"`
	for i := 0; i < 65; i++ {
		seedPatrolRequirementTurn(t, s.DB, *run, raw, report.WindowStart-int64(i+1))
	}
	items, evidence, gaps, err := readTeamPatrolRequirements(s.DB, *run, report)
	require.NoError(t, err)
	assert.Nil(t, items)
	assert.Nil(t, evidence)
	assert.Contains(t, gaps, "complete_patrol_input_exceeds_byte_budget")
	body, gaps, err := buildTeamPatrolCompleteInput(s.DB, *run, &report)
	require.NoError(t, err)
	assert.Nil(t, body, "cannot dispatch a silently truncated requirement set")
	assert.Contains(t, gaps, "complete_patrol_input_exceeds_byte_budget")
}

func TestTeamPatrolRequirementsKeepMissingOriginalAndCancelExplicit(t *testing.T) {
	s, run, report := patrolRequirementsFixture(t)
	empty := seedPatrolRequirementTurn(t, s.DB, *run, "", report.WindowStart-1)
	invalid := seedPatrolRequirementTurn(t, s.DB, *run, `{"same":1,"same":2}`, report.WindowStart-1)
	cancel := model.TeamRunEvent{RunID: run.ID, Sequence: run.EventSequence + 1000, Kind: "run.cancel_requested", Payload: model.TeamDocument(`{"state":"cancel_requested"}`), CreatedAt: report.WindowStart - 7200}
	require.NoError(t, s.DB.Create(&cancel).Error)
	items, evidence := readPatrolRequirementsFixture(t, s.DB, *run, report)
	index := patrolRequirementIndex(t, items)
	for _, turn := range []model.TeamRunTurn{empty, invalid} {
		item, ok := index["turn:"+turn.ID]
		require.True(t, ok)
		assert.Equal(t, string(turn.InputJSON), item.UserInputJSON)
		assert.Contains(t, item.MissingEvidence, "original_user_input_missing_or_invalid")
	}
	control, ok := index[fmt.Sprintf("control:%d", cancel.ID)]
	require.True(t, ok)
	assert.Empty(t, control.UserInputJSON, "do not invent the user's cancellation text")
	assert.Empty(t, control.TurnID)
	assert.Equal(t, TeamBytesDigest(nil), control.InputSHA256)
	assert.Equal(t, "cancel", control.TurnKind)
	assert.Contains(t, control.MissingEvidence, "original_control_text_not_recorded")
	input := patrolRequirementsInput(t, *run, report, items, evidence)
	reviews := patrolRequirementReviews(items)
	require.NoError(t, validateTeamPatrolRequirementReviews(input, teamPatrolEvaluationV2, input.RequirementsDigest, reviews, "needs_attention"))
	requireTeamContextError(t, validateTeamPatrolRequirementReviews(input, teamPatrolEvaluationV2, input.RequirementsDigest, reviews, "good"), "team_patrol_coverage_invalid")
}

// A seeded accepted-report ledger exercises only coverage carry-forward. Real
// model terminals and ACK atomicity are exercised by the role-result tests.
func seedPatrolCoverageReport(t *testing.T, db *gorm.DB, run model.TeamRun, report model.TeamGoalPatrolReport, input teamPatrolCompleteInput, reviews []dto.TeamPatrolRequirementReview, state string) {
	t.Helper()
	input.ReportID = report.ID
	census := []teamPatrolCoverageEntry{}
	for _, item := range input.Requirements {
		census = append(census, teamPatrolCoverageEntry{RequirementID: item.RequirementID, InputSHA256: item.InputSHA256, HandlingDigest: item.HandlingDigest, RequiresReview: true})
	}
	censusBody, err := common.Marshal(census)
	require.NoError(t, err)
	report.ExpertCoverageJSON, report.ExpertCoverageDigest = model.TeamDocument(censusBody), TeamBytesDigest(censusBody)
	input.CoverageDigest, input.CoverageCount, input.ReusedCoverageCount = report.ExpertCoverageDigest, len(census), 0
	inputBody, err := common.Marshal(input)
	require.NoError(t, err)
	result := TeamGoalPatrolExpertResult{RunID: run.ID, ReportID: report.ID, Model: "gpt-6-astra", Quality: "needs_attention", Summary: "Persisted helper fixture coverage.", EvaluationSchema: teamPatrolEvaluationV2, RequirementsDigest: input.RequirementsDigest, RequirementReviews: reviews}
	resultBody, err := common.Marshal(result)
	require.NoError(t, err)
	resultDigest, err := TeamJSONDigest(resultBody)
	require.NoError(t, err)
	report.ExpertState, report.ExpertInputJSON, report.ExpertInputDigest = state, model.TeamDocument(inputBody), TeamBytesDigest(inputBody)
	report.ExpertResultJSON, report.ExpertResultDigest = model.TeamDocument(resultBody), resultDigest
	report.ExpertTaskID, report.ExpertModelStepID, report.ExpertResponseDigest = common.GetUUID(), common.GetUUID(), TeamBytesDigest([]byte("seeded terminal evidence"))
	report.PatrolWindowKey = "requirements-fixture:" + report.ID
	report.CreatedAt--
	require.NoError(t, db.Create(&report).Error)
}

func TestTeamPatrolRequirementsCarryUnresolvedAndChangedEvidence(t *testing.T) {
	s, run, report := patrolRequirementsFixture(t)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ?", run.ID).Update("state", "succeeded").Error)
	var related model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&related).Error)
	pending := seedPatrolRequirementTurn(t, s.DB, *run, `"still unfinished"`, report.WindowStart-7200)
	resolved := seedPatrolRequirementTurn(t, s.DB, *run, `"already handled"`, report.WindowStart-7200)
	require.NoError(t, s.DB.Model(&model.TeamRunTurn{}).Where("id = ?", resolved.ID).Update("target_task_id", related.ID).Error)
	items, evidence := readPatrolRequirementsFixture(t, s.DB, *run, report)
	input := patrolRequirementsInput(t, *run, report, items, evidence)
	reviews := patrolRequirementReviews(items)
	for i := range reviews {
		if reviews[i].RequirementID == "turn:"+pending.ID {
			reviews[i].AssistantJudgment, reviews[i].Resolution = "pending", "pending"
		}
	}
	old := report
	old.ID = common.GetUUID()
	seedPatrolCoverageReport(t, s.DB, *run, old, input, reviews, "completed")
	next, _ := readPatrolRequirementsFixture(t, s.DB, *run, report)
	require.Len(t, next, 1)
	assert.Equal(t, "turn:"+pending.ID, next[0].RequirementID)
	assert.Equal(t, "unresolved_or_changed", next[0].CoverageReason)
	assert.NotContains(t, patrolRequirementIndex(t, next), "turn:"+resolved.ID)
	newTurn := seedPatrolRequirementTurn(t, s.DB, *run, `"delayed discovery between patrol schedules"`, report.WindowStart-3600)
	next, _ = readPatrolRequirementsFixture(t, s.DB, *run, report)
	require.Len(t, next, 2)
	assert.Equal(t, "unreviewed", patrolRequirementIndex(t, next)["turn:"+newTurn.ID].CoverageReason)
	changed := `{"state":"new persisted result evidence"}`
	require.NoError(t, s.DB.Model(&related).Updates(map[string]any{"result_json": changed, "result_digest": TeamBytesDigest([]byte(changed))}).Error)
	next, _ = readPatrolRequirementsFixture(t, s.DB, *run, report)
	index := patrolRequirementIndex(t, next)
	assert.Contains(t, index, "turn:"+resolved.ID, "changed handling must reopen previously resolved coverage")
	assert.Equal(t, "unresolved_or_changed", index["turn:"+resolved.ID].CoverageReason)
}

func TestTeamPatrolRequirementsNonCompletedReportsNeverHideTurns(t *testing.T) {
	for _, state := range []string{"pending", "failed", "canceled"} {
		t.Run(state, func(t *testing.T) {
			s, run, report := patrolRequirementsFixture(t)
			items, evidence := readPatrolRequirementsFixture(t, s.DB, *run, report)
			input := patrolRequirementsInput(t, *run, report, items, evidence)
			old := report
			old.ID = common.GetUUID()
			seedPatrolCoverageReport(t, s.DB, *run, old, input, patrolRequirementReviews(items), state)
			next, _ := readPatrolRequirementsFixture(t, s.DB, *run, report)
			require.Len(t, next, len(items))
			for _, item := range next {
				assert.Equal(t, "unreviewed", item.CoverageReason)
			}
		})
	}
}

func TestTeamPatrolRequirementsCorruptPriorCoverageCannotHideTurns(t *testing.T) {
	for _, field := range []string{"expert_input_digest", "expert_result_digest", "expert_model_step_id", "expert_response_digest"} {
		t.Run(field, func(t *testing.T) {
			s, run, report := patrolRequirementsFixture(t)
			items, evidence := readPatrolRequirementsFixture(t, s.DB, *run, report)
			input := patrolRequirementsInput(t, *run, report, items, evidence)
			old := report
			old.ID = common.GetUUID()
			seedPatrolCoverageReport(t, s.DB, *run, old, input, patrolRequirementReviews(items), "completed")
			require.NoError(t, s.DB.Model(&model.TeamGoalPatrolReport{}).Where("id = ?", old.ID).Update(field, "").Error)
			next, evidence, gaps, err := readTeamPatrolRequirements(s.DB, *run, report)
			require.NoError(t, err)
			assert.Nil(t, next, "corrupt ledger cannot silently remove its user turns")
			assert.Nil(t, evidence)
			assert.Contains(t, gaps, "previous_requirement_coverage_invalid")
		})
	}
}

func TestTeamPatrolRequirementsPendingQualityNeedsRecordedAction(t *testing.T) {
	s, run, report := patrolRequirementsFixture(t)
	child, turn := seedPatrolRequirementIntake(t, s.DB, *run, "planning", func(child *model.TeamRun) { child.NextAction = "" })
	items, evidence := readPatrolRequirementsFixture(t, s.DB, *run, report)
	input := patrolRequirementsInput(t, *run, report, items, evidence)
	reviews := patrolRequirementReviews(items)
	for i := range reviews {
		if reviews[i].RequirementID == "turn:"+turn.ID {
			reviews[i].Resolution = "pending"
		}
	}
	assert.False(t, patrolRequirementIndex(t, items)["turn:"+turn.ID].PendingActionRecorded)
	requireTeamContextError(t, validateTeamPatrolRequirementReviews(input, teamPatrolEvaluationV2, input.RequirementsDigest, reviews, "good"), "team_patrol_coverage_invalid")
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", child.ID).Update("next_action", "assistant_classify_turn").Error)
	items, evidence = readPatrolRequirementsFixture(t, s.DB, *run, report)
	input = patrolRequirementsInput(t, *run, report, items, evidence)
	reviews = patrolRequirementReviews(items)
	for i := range reviews {
		if reviews[i].RequirementID == "turn:"+turn.ID {
			reviews[i].Resolution = "pending"
		}
	}
	assert.True(t, patrolRequirementIndex(t, items)["turn:"+turn.ID].PendingActionRecorded)
	require.NoError(t, validateTeamPatrolRequirementReviews(input, teamPatrolEvaluationV2, input.RequirementsDigest, reviews, "good"))
}

func TestTeamPatrolRequirementsRootNextActionCannotCoverNewTurn(t *testing.T) {
	s, run, report := patrolRequirementsFixture(t)
	unplanned := *run
	unplanned.Version += 100
	turn := seedPatrolRequirementTurn(t, s.DB, unplanned, `"an unhandled new original"`, report.WindowEnd)
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("next_action", "handle_some_other_task").Error)
	items, evidence := readPatrolRequirementsFixture(t, s.DB, *run, report)
	assert.False(t, patrolRequirementIndex(t, items)["turn:"+turn.ID].PendingActionRecorded)
	input := patrolRequirementsInput(t, *run, report, items, evidence)
	reviews := patrolRequirementReviews(items)
	for i := range reviews {
		if reviews[i].RequirementID == "turn:"+turn.ID {
			reviews[i].Resolution = "pending"
		}
	}
	requireTeamContextError(t, validateTeamPatrolRequirementReviews(input, teamPatrolEvaluationV2, input.RequirementsDigest, reviews, "good"), "team_patrol_coverage_invalid")
}

func TestTeamPatrolRequirementReviewsRequireExactIDsAndEvidence(t *testing.T) {
	s, run, report := patrolRequirementsFixture(t)
	seedPatrolRequirementTurn(t, s.DB, *run, `"second independent requirement"`, report.WindowEnd)
	items, evidence := readPatrolRequirementsFixture(t, s.DB, *run, report)
	require.GreaterOrEqual(t, len(items), 2)
	input := patrolRequirementsInput(t, *run, report, items, evidence)
	require.NoError(t, validateTeamPatrolRequirementReviews(input, teamPatrolEvaluationV2, input.RequirementsDigest, patrolRequirementReviews(items), "good"))
	mutations := map[string]func(*teamPatrolCompleteInput, *string, *string, *[]dto.TeamPatrolRequirementReview){
		"omitted": func(_ *teamPatrolCompleteInput, _, _ *string, r *[]dto.TeamPatrolRequirementReview) { *r = (*r)[1:] },
		"duplicate": func(_ *teamPatrolCompleteInput, _, _ *string, r *[]dto.TeamPatrolRequirementReview) {
			(*r)[1] = (*r)[0]
		},
		"unknown_id": func(_ *teamPatrolCompleteInput, _, _ *string, r *[]dto.TeamPatrolRequirementReview) {
			(*r)[0].RequirementID = "turn:" + common.GetUUID()
		},
		"wrong_sha": func(_ *teamPatrolCompleteInput, _, _ *string, r *[]dto.TeamPatrolRequirementReview) {
			(*r)[0].InputSHA256 = strings.Repeat("0", 64)
		},
		"wrong_handling": func(_ *teamPatrolCompleteInput, _, _ *string, r *[]dto.TeamPatrolRequirementReview) {
			(*r)[0].HandlingDigest = strings.Repeat("0", 64)
		},
		"wrong_set_digest": func(_ *teamPatrolCompleteInput, _ *string, digest *string, _ *[]dto.TeamPatrolRequirementReview) {
			*digest = strings.Repeat("0", 64)
		},
		"mutated_frozen_set": func(input *teamPatrolCompleteInput, _, _ *string, _ *[]dto.TeamPatrolRequirementReview) {
			input.Requirements[0].UserInputJSON += " "
		},
		"missing_frozen_evidence": func(input *teamPatrolCompleteInput, _, _ *string, _ *[]dto.TeamPatrolRequirementReview) {
			input.RequirementEvidence = nil
		},
		"corrupt_frozen_evidence": func(input *teamPatrolCompleteInput, _, _ *string, _ *[]dto.TeamPatrolRequirementReview) {
			input.RequirementEvidence[0].BodyJSON += " "
		},
		"foreign_frozen_evidence": func(input *teamPatrolCompleteInput, _, _ *string, _ *[]dto.TeamPatrolRequirementReview) {
			input.RequirementEvidence[0].RunID = common.GetUUID()
		},
		"unknown_schema": func(_ *teamPatrolCompleteInput, schema, _ *string, _ *[]dto.TeamPatrolRequirementReview) {
			*schema = "team-goal-patrol-evaluation/v99"
		},
		"legacy_downgrade": func(_ *teamPatrolCompleteInput, schema, _ *string, _ *[]dto.TeamPatrolRequirementReview) {
			*schema = "team-goal-patrol-evaluation/v1"
		},
		"unknown_judgment": func(_ *teamPatrolCompleteInput, _, _ *string, r *[]dto.TeamPatrolRequirementReview) {
			(*r)[0].AssistantJudgment = "looks_good"
		},
		"unknown_resolution": func(_ *teamPatrolCompleteInput, _, _ *string, r *[]dto.TeamPatrolRequirementReview) {
			(*r)[0].Resolution = "probably_done"
		},
		"unknown_not_good": func(_ *teamPatrolCompleteInput, _, _ *string, r *[]dto.TeamPatrolRequirementReview) {
			(*r)[0].Resolution = "unknown"
		},
		"blank_reason": func(_ *teamPatrolCompleteInput, _, _ *string, r *[]dto.TeamPatrolRequirementReview) {
			(*r)[0].Reason = " \n"
		},
		"no_evidence": func(_ *teamPatrolCompleteInput, _, _ *string, r *[]dto.TeamPatrolRequirementReview) {
			(*r)[0].EvidenceRefs = nil
		},
		"foreign_evidence": func(_ *teamPatrolCompleteInput, _, _ *string, r *[]dto.TeamPatrolRequirementReview) {
			(*r)[0].EvidenceRefs = []string{"task:" + common.GetUUID()}
		},
		"duplicate_evidence": func(_ *teamPatrolCompleteInput, _, _ *string, r *[]dto.TeamPatrolRequirementReview) {
			ref := (*r)[0].EvidenceRefs[0]
			(*r)[0].EvidenceRefs = []string{ref, ref}
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			badInput := input
			badInput.Requirements = append([]dto.TeamPatrolRequirement(nil), input.Requirements...)
			badInput.RequirementEvidence = append([]teamPatrolRequirementEvidence(nil), input.RequirementEvidence...)
			schema, digest := teamPatrolEvaluationV2, input.RequirementsDigest
			reviews := patrolRequirementReviews(items)
			mutate(&badInput, &schema, &digest, &reviews)
			requireTeamContextError(t, validateTeamPatrolRequirementReviews(badInput, schema, digest, reviews, "good"), "team_patrol_coverage_invalid")
		})
	}
}
