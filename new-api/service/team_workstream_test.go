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

type teamWorkstreamFixture struct {
	runs       TeamRunService
	contexts   TeamContextService
	owner      TeamOwner
	parent     model.TeamRun
	grant      model.TeamGrant
	grantToken string
	binding    model.TeamWorkspaceBinding
	project    model.TeamProject
}

func newTeamWorkstreamFixture(t *testing.T) teamWorkstreamFixture {
	t.Helper()
	t.Setenv("TEAM_WORKSTREAM_ENABLED", "true")
	runs, contexts, owner, envelope, receipt := teamRunFixture(t)
	require.NoError(t, runs.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	accepted, _ := startTeamRun(t, runs, owner, receipt)
	acceptTeamPlan(t, runs, contexts, owner, envelope, receipt, accepted)
	var task model.TeamTask
	require.NoError(t, runs.DB.Where("run_id = ? AND state = ?", accepted.RunID, "ready").First(&task).Error)
	issued, err := runs.IssueGrant(context.Background(), owner, accepted.RunID, task.ID, envelope.ClientInstanceID)
	require.NoError(t, err)
	parent, err := runs.Read(context.Background(), owner, accepted.RunID)
	require.NoError(t, err)
	f := teamWorkstreamFixture{runs: runs, contexts: contexts, owner: owner, parent: *parent, grantToken: issued.Token}
	require.NoError(t, runs.DB.Where("id = ?", issued.GrantID).First(&f.grant).Error)
	require.NoError(t, runs.DB.Where("id = ?", parent.BindingID).First(&f.binding).Error)
	require.NoError(t, runs.DB.Where("id = ?", parent.ProjectID).First(&f.project).Error)
	return f
}

func (f teamWorkstreamFixture) envelope(t *testing.T, suffix string) dto.TeamContextEnvelope {
	t.Helper()
	receipt, err := f.contexts.Read(context.Background(), f.owner, f.parent.InputSnapshotID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope))
	envelope.BranchID = "intake-" + suffix
	envelope.ClientTurnID = "turn-" + suffix
	envelope.IdempotencyKey = "context-" + suffix
	envelope.BaseContextReceiptID, envelope.BaseDigest = "", ""
	envelope.History.Mode, envelope.History.BaseSnapshotID = "full", ""
	return envelope
}

func (f teamWorkstreamFixture) request(t *testing.T, suffix string) dto.TeamStartRequest {
	t.Helper()
	envelope := f.envelope(t, suffix)
	receipt, err := f.contexts.Submit(context.Background(), f.owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	return dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID,
		ClientTurnID: envelope.ClientTurnID, IdempotencyKey: "start-" + suffix,
		Input: json.RawMessage(`"write a short release note for the finished documentation update"`), MaxModelSteps: 4,
		MaxCostQuota: 900, WorkstreamProtocol: TeamWorkstreamProtocol, ParentRunID: f.parent.ID}
}

func (f teamWorkstreamFixture) assertPrimaryUnchanged(t *testing.T) {
	t.Helper()
	current, err := f.runs.Read(context.Background(), f.owner, f.parent.ID)
	require.NoError(t, err)
	assert.Equal(t, f.parent, *current)
	var grant model.TeamGrant
	var binding model.TeamWorkspaceBinding
	var project model.TeamProject
	require.NoError(t, f.runs.DB.Where("id = ?", f.grant.ID).First(&grant).Error)
	require.NoError(t, f.runs.DB.Where("id = ?", f.binding.ID).First(&binding).Error)
	require.NoError(t, f.runs.DB.Where("id = ?", f.project.ID).First(&project).Error)
	assert.Equal(t, f.grant, grant)
	assert.Equal(t, f.binding, binding)
	assert.Equal(t, f.project, project)
	assert.Equal(t, f.parent.ID, project.ActiveRunID)
}

func TestTeamWorkstreamIntakePreservesPrimaryAndIsolatesRepeatedTurns(t *testing.T) {
	f := newTeamWorkstreamFixture(t)
	ctx := context.Background()
	firstRequest := f.request(t, "first")
	first, err := f.runs.Start(ctx, f.owner, firstRequest)
	require.NoError(t, err)
	assert.False(t, first.Amendment)
	assert.Equal(t, "intake", first.WorkstreamKind)
	assert.Equal(t, f.parent.ID, first.ParentRunID)
	assert.NotEqual(t, f.parent.ID, first.RunID)
	replay, err := f.runs.Start(ctx, f.owner, firstRequest)
	require.NoError(t, err)
	assert.Equal(t, first, replay)
	second, err := f.runs.Start(ctx, f.owner, f.request(t, "second"))
	require.NoError(t, err)
	assert.NotEqual(t, first.RunID, second.RunID)
	assert.NotEqual(t, first.WorkstreamID, second.WorkstreamID)
	one, err := f.runs.Read(ctx, f.owner, first.RunID)
	require.NoError(t, err)
	two, err := f.runs.Read(ctx, f.owner, second.RunID)
	require.NoError(t, err)
	assert.NotEqual(t, one.BindingID, two.BindingID)
	assert.NotEqual(t, one.InputSnapshotID, two.InputSnapshotID)
	assert.Equal(t, f.parent.Version, one.SourceRunVersion)
	assert.Equal(t, f.parent.WorkerEpoch, one.SourceWorkerEpoch)
	assert.Equal(t, f.parent.InputSnapshotID, one.SourceReceiptID)
	firstRequest.Input = json.RawMessage(`"a different request"`)
	_, err = f.runs.Start(ctx, f.owner, firstRequest)
	requireTeamContextError(t, err, "team_idempotency_conflict")
	f.assertPrimaryUnchanged(t)
}

func TestTeamWorkstreamIntakeRejectsDisabledAndMismatchedScopes(t *testing.T) {
	for _, variant := range []string{"disabled", "owner", "answer_owner", "workspace", "session", "primary_binding"} {
		t.Run(variant, func(t *testing.T) {
			f := newTeamWorkstreamFixture(t)
			ctx := context.Background()
			request := f.request(t, "scope")
			owner := f.owner
			expected := "team_workstream_scope_mismatch"
			switch variant {
			case "disabled":
				t.Setenv("TEAM_WORKSTREAM_ENABLED", "false")
				expected = "team_workstream_disabled"
			case "owner":
				owner.UserID++
				expected = "team_context_not_found"
			case "answer_owner":
				owner.AnswerUserID = "different-answer-owner"
				expected = "team_context_not_found"
			case "workspace":
				envelope := f.envelope(t, "other-workspace")
				envelope.ProjectID = ""
				envelope.WorkspaceID = "other-workspace"
				receipt, err := f.contexts.Adopt(ctx, f.owner, encodeTeamContext(t, envelope))
				require.NoError(t, err)
				request.ContextReceiptID, request.ClientTurnID = receipt.SnapshotID, envelope.ClientTurnID
			case "session":
				envelope := f.envelope(t, "other-session")
				envelope.SessionID = "another-session"
				receipt, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, envelope))
				require.NoError(t, err)
				request.ContextReceiptID, request.ClientTurnID = receipt.SnapshotID, envelope.ClientTurnID
			case "primary_binding":
				envelope := f.envelope(t, "reused-primary")
				envelope.BranchID = f.binding.BranchID
				envelope.BaseContextReceiptID, envelope.BaseDigest = f.binding.LatestReceiptID, f.binding.LatestDigest
				receipt, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, envelope))
				require.NoError(t, err)
				request.ContextReceiptID, request.ClientTurnID = receipt.SnapshotID, envelope.ClientTurnID
				expected = "team_workstream_context_required"
			}
			_, err := f.runs.Start(ctx, owner, request)
			requireTeamContextError(t, err, expected)
			if variant != "primary_binding" {
				f.assertPrimaryUnchanged(t)
			}
		})
	}
}

func teamIntakePlannerResponse(t *testing.T, run model.TeamRun) []byte {
	t.Helper()
	plan := dto.TeamPlan{Version: 1, Action: "respond", Summary: "Release note draft: This update clarifies the documentation. Review the changes before publishing.",
		Intent: &dto.TeamPlanIntent{Kind: "side_task", Confidence: "medium", Summary: "An unrelated release note draft", EvidenceRefs: []string{"turn:" + run.LatestTurnID, "context:" + run.SourceReceiptID}}, Tasks: []dto.TeamPlannedTask{}}
	return teamIntakeResponseForPlan(t, plan)
}

func teamIntakeResponseForPlan(t *testing.T, plan dto.TeamPlan) []byte {
	t.Helper()
	planJSON, err := common.Marshal(plan)
	require.NoError(t, err)
	raw, err := common.Marshal(map[string]any{"status": "completed", "output": []map[string]any{{"type": "message", "role": "assistant", "status": "completed", "content": []map[string]string{{"type": "output_text", "text": string(planJSON)}}}}, "usage": map[string]int{"input_tokens": 20, "output_tokens": 30, "total_tokens": 50}})
	require.NoError(t, err)
	return raw
}

func startTeamIntakePlanner(t *testing.T, f teamWorkstreamFixture) (TeamPlannerService, *model.TeamPlannerAttempt, *model.TeamRun) {
	t.Helper()
	ctx := context.Background()
	accepted, err := f.runs.Start(ctx, f.owner, f.request(t, "planner"))
	require.NoError(t, err)
	planner := TeamPlannerService{DB: f.runs.DB}
	attempt, step, err := planner.Prepare(ctx, f.owner, accepted.RunID, "intake-planner")
	require.NoError(t, err)
	assert.Equal(t, "prepared", step.State)
	assert.Contains(t, string(attempt.RequestJSON), "source_run")
	assert.Contains(t, string(attempt.RequestJSON), f.parent.ID)
	assert.Contains(t, string(attempt.RequestJSON), f.parent.InputSnapshotID)
	assert.Contains(t, string(attempt.RequestJSON), "read-only intake classification")
	assert.Equal(t, "glm-5.3-flash", attempt.Model)
	claimed, err := planner.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, planner.Reserve(ctx, *attempt, 300))
	run, err := f.runs.Read(ctx, f.owner, accepted.RunID)
	require.NoError(t, err)
	assert.EqualValues(t, 300, run.ReservedQuota)
	return planner, attempt, run
}

func TestTeamWorkstreamAssistantAnswersSideRequestWithoutHandoffAndKeepsBudget(t *testing.T) {
	f := newTeamWorkstreamFixture(t)
	ctx := context.Background()
	planner, attempt, intake := startTeamIntakePlanner(t, f)
	require.NoError(t, planner.BeginSend(ctx, *attempt))
	raw := teamIntakePlannerResponse(t, *intake)
	require.True(t, TeamPlannerResponseComplete(raw))
	require.NoError(t, planner.Finish(ctx, *attempt, raw, true, true, 120))
	require.NoError(t, planner.ProposeStored(ctx, f.owner, *attempt))
	require.NoError(t, planner.ProposeStored(ctx, f.owner, *attempt))
	classified, err := f.runs.Read(ctx, f.owner, intake.ID)
	require.NoError(t, err)
	assert.Equal(t, "completed", classified.State)
	assert.Equal(t, "publish_assistant_reply", classified.NextAction)
	assert.Equal(t, "respond", classified.AssistantAction)
	assert.Contains(t, string(classified.AssistantReply), "Release note draft:")
	assert.Equal(t, TeamBytesDigest([]byte(classified.AssistantReply)), classified.AssistantReplyDigest)
	assert.Zero(t, classified.NextCheckAt)
	assert.NotEmpty(t, classified.IntentDigest)
	assert.Equal(t, 4, classified.MaxModelSteps)
	assert.Equal(t, 1, classified.StartedModelSteps)
	assert.EqualValues(t, 900, classified.MaxCostQuota)
	assert.EqualValues(t, 120, classified.SettledQuota)
	assert.Zero(t, classified.ReservedQuota)
	var intent dto.TeamPlanIntent
	require.NoError(t, common.Unmarshal([]byte(classified.IntentJSON), &intent))
	assert.Equal(t, classified.WorkstreamID, intent.WorkstreamID)
	var turns []model.TeamRunTurn
	require.NoError(t, f.runs.DB.Where("run_id = ?", classified.ID).Find(&turns).Error)
	require.Len(t, turns, 1)
	assert.Equal(t, "side_task", turns[0].TurnKind)
	assert.Equal(t, classified.IntentDigest, turns[0].IntentDigest)
	var count int64
	require.NoError(t, f.runs.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", classified.ID, "intent.classified").Count(&count).Error)
	assert.EqualValues(t, 1, count)
	for _, table := range []any{&model.TeamTask{}, &model.TeamGrant{}, &model.TeamHandoffCandidate{}} {
		require.NoError(t, f.runs.DB.Model(table).Where("run_id = ?", classified.ID).Count(&count).Error)
		assert.Zero(t, count)
	}
	f.assertPrimaryUnchanged(t)
}

func TestTeamWorkstreamUnfinishedSideWorkRemainsAssistantOwned(t *testing.T) {
	for _, action := range []string{"continue", "clarify"} {
		t.Run(action, func(t *testing.T) {
			f := newTeamWorkstreamFixture(t)
			ctx := context.Background()
			request := f.request(t, "side-tools")
			request.Input = json.RawMessage(`"draft a release note and inspect the local report"`)
			accepted, err := f.runs.Start(ctx, f.owner, request)
			require.NoError(t, err)
			planner := TeamPlannerService{DB: f.runs.DB}
			attempt, _, err := planner.Prepare(ctx, f.owner, accepted.RunID, "side-tool-plan")
			require.NoError(t, err)
			claimed, err := planner.Claim(ctx, attempt)
			require.NoError(t, err)
			require.True(t, claimed)
			require.NoError(t, planner.Reserve(ctx, *attempt, 300))
			require.NoError(t, planner.BeginSend(ctx, *attempt))
			plan := dto.TeamPlan{Version: 1, Action: action, Summary: "The release note draft is ready; assistant still needs to read the local report.",
				Intent: &dto.TeamPlanIntent{Kind: "side_task", Confidence: "medium", Summary: "Two side items with report work remaining", EvidenceRefs: []string{"turn:" + accepted.TurnID}}}
			raw := teamIntakeResponseForPlan(t, plan)
			require.NoError(t, planner.Finish(ctx, *attempt, raw, true, true, 100))
			require.NoError(t, planner.ProposeStored(ctx, f.owner, *attempt))
			current, err := f.runs.Read(ctx, f.owner, accepted.RunID)
			require.NoError(t, err)
			if action == "continue" {
				assert.Equal(t, "running", current.State)
				assert.Equal(t, "execute_assistant_side_request", current.NextAction)
			} else {
				assert.Equal(t, "awaiting_user", current.State)
			}
			assert.Equal(t, plan.Summary, string(current.AssistantReply))
			assert.Greater(t, current.NextCheckAt, int64(0))
			events, err := f.runs.Events(ctx, f.owner, current.ID, 0)
			require.NoError(t, err)
			var result map[string]any
			require.NoError(t, common.Unmarshal([]byte(events[len(events)-1].Payload), &result))
			assert.Equal(t, "assistant", result["coordinator"])
			assert.Equal(t, action, result["action"])
			assert.NotContains(t, result, "completion_scope")
			f.assertPrimaryUnchanged(t)
		})
	}
}

func TestTeamWorkstreamAssistantIntakeSkipsOwnPatrolAndHonorsPrimaryStop(t *testing.T) {
	f := newTeamWorkstreamFixture(t)
	ctx := context.Background()
	require.NoError(t, f.runs.DB.Model(&model.TeamRun{}).Where("id = ?", f.parent.ID).Update("created_at", time.Now().Add(-time.Hour).Unix()).Error)
	accepted, err := f.runs.Start(ctx, f.owner, f.request(t, "no-project-gates"))
	require.NoError(t, err)
	before, err := f.runs.Read(ctx, f.owner, accepted.RunID)
	require.NoError(t, err)
	_, err = f.runs.PatrolTeamGoals(ctx, 128)
	require.NoError(t, err)
	after, err := f.runs.Read(ctx, f.owner, accepted.RunID)
	require.NoError(t, err)
	parent, err := f.runs.Read(ctx, f.owner, f.parent.ID)
	require.NoError(t, err)
	assert.Equal(t, "awaiting_quiescence", parent.State)
	assert.Equal(t, "needs_rebase", after.State)
	assert.Equal(t, before.InputSnapshotID, after.InputSnapshotID)
	assert.Equal(t, before.SourceRunVersion, after.SourceRunVersion)
	assert.Equal(t, before.GoalAnchorDigest, after.GoalAnchorDigest)
	var sourceStops int64
	require.NoError(t, f.runs.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", accepted.RunID, "workstream.source_stopped").Count(&sourceStops).Error)
	assert.EqualValues(t, 1, sourceStops)
	var reports int64
	require.NoError(t, f.runs.DB.Model(&model.TeamGoalPatrolReport{}).Where("run_id = ?", accepted.RunID).Count(&reports).Error)
	assert.Zero(t, reports)
}

func TestTeamWorkstreamIncompleteOrFailedPlannerCannotClassify(t *testing.T) {
	for _, sent := range []bool{false, true} {
		name := "failed_before_send"
		if sent {
			name = "interrupted_after_send"
		}
		t.Run(name, func(t *testing.T) {
			f := newTeamWorkstreamFixture(t)
			ctx := context.Background()
			planner, attempt, intake := startTeamIntakePlanner(t, f)
			if sent {
				require.NoError(t, planner.BeginSend(ctx, *attempt))
			}
			require.NoError(t, planner.Finish(ctx, *attempt, nil, false, !sent, 0))
			require.Error(t, planner.ProposeStored(ctx, f.owner, *attempt))
			current, err := f.runs.Read(ctx, f.owner, intake.ID)
			require.NoError(t, err)
			assert.Empty(t, current.IntentDigest)
			assert.Empty(t, current.IntentJSON)
			assert.Empty(t, current.AssistantReply)
			assert.Empty(t, current.AssistantReplyDigest)
			assert.Equal(t, "paused", current.State)
			if sent {
				assert.EqualValues(t, 300, current.ReservedQuota)
			} else {
				assert.Zero(t, current.ReservedQuota)
			}
			var count int64
			require.NoError(t, f.runs.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", intake.ID, "intent.classified").Count(&count).Error)
			assert.Zero(t, count)
			f.assertPrimaryUnchanged(t)
		})
	}
}

func TestTeamWorkstreamChangedPrimaryProducesNeedsRebaseWithoutApplyingIntent(t *testing.T) {
	f := newTeamWorkstreamFixture(t)
	ctx := context.Background()
	planner, attempt, intake := startTeamIntakePlanner(t, f)
	require.NoError(t, planner.BeginSend(ctx, *attempt))
	require.NoError(t, planner.Finish(ctx, *attempt, teamIntakePlannerResponse(t, *intake), true, true, 120))
	require.NoError(t, f.runs.DB.Model(&model.TeamRun{}).Where("id = ?", f.parent.ID).Update("version", f.parent.Version+1).Error)
	f.parent.Version++
	require.NoError(t, planner.ProposeStored(ctx, f.owner, *attempt))
	current, err := f.runs.Read(ctx, f.owner, intake.ID)
	require.NoError(t, err)
	assert.Equal(t, "needs_rebase", current.State)
	assert.Equal(t, "assistant_reconcile_source_version", current.NextAction)
	assert.NotEmpty(t, current.IntentDigest)
	f.assertPrimaryUnchanged(t)
}

func TestTeamWorkstreamClassificationCannotBypassStoredPlanner(t *testing.T) {
	f := newTeamWorkstreamFixture(t)
	ctx := context.Background()
	accepted, err := f.runs.Start(ctx, f.owner, f.request(t, "bypass"))
	require.NoError(t, err)
	_, err = f.runs.ProposePlan(ctx, f.owner, accepted.RunID, accepted.Version, dto.TeamPlan{Version: 1, Action: "respond", Summary: "pretend classified"})
	requireTeamContextError(t, err, "team_intent_requires_routing")
	_, err = f.runs.IssueGrant(ctx, f.owner, accepted.RunID, "unassigned-task", f.parent.ClientInstanceID)
	requireTeamContextError(t, err, "team_grant_denied")
	current, err := f.runs.Read(ctx, f.owner, accepted.RunID)
	require.NoError(t, err)
	assert.Empty(t, current.IntentDigest)
	assert.Zero(t, current.StartedModelSteps)
	f.assertPrimaryUnchanged(t)
}

// A stopped source cannot authorize a new billed classification at any of the
// preparation boundaries. Repeated observations preserve one durable next action.
func TestTeamWorkstreamParentStopFencesEachPlannerBoundary(t *testing.T) {
	for _, phase := range []string{"prepare", "claim", "reserve", "begin_send"} {
		t.Run(phase, func(t *testing.T) {
			f := newTeamWorkstreamFixture(t)
			ctx := context.Background()
			accepted, err := f.runs.Start(ctx, f.owner, f.request(t, "stop"))
			require.NoError(t, err)
			planner := TeamPlannerService{DB: f.runs.DB}
			var attempt *model.TeamPlannerAttempt
			if phase != "prepare" {
				attempt, _, err = planner.Prepare(ctx, f.owner, accepted.RunID, "stop-check")
				require.NoError(t, err)
			}
			if phase == "reserve" || phase == "begin_send" {
				claimed, err := planner.Claim(ctx, attempt)
				require.NoError(t, err)
				require.True(t, claimed)
			}
			if phase == "begin_send" {
				require.NoError(t, planner.Reserve(ctx, *attempt, 300))
			}
			require.NoError(t, f.runs.Cancel(ctx, f.owner, f.parent.ID))
			stoppedParent, err := f.runs.Read(ctx, f.owner, f.parent.ID)
			require.NoError(t, err)
			check := func() error {
				switch phase {
				case "prepare":
					_, _, err := planner.Prepare(ctx, f.owner, accepted.RunID, "stop-check")
					return err
				case "claim":
					claimed, err := planner.Claim(ctx, attempt)
					assert.False(t, claimed)
					return err
				case "reserve":
					return planner.Reserve(ctx, *attempt, 300)
				default:
					return planner.BeginSend(ctx, *attempt)
				}
			}
			requireTeamContextError(t, check(), "team_run_stopping")
			intake, err := f.runs.Read(ctx, f.owner, accepted.RunID)
			require.NoError(t, err)
			assert.Equal(t, "needs_rebase", intake.State)
			assert.NotEmpty(t, intake.NextAction)
			assert.NotEqual(t, "assistant_classify_turn", intake.NextAction)
			assert.Empty(t, intake.IntentDigest)
			events, err := f.runs.Events(ctx, f.owner, intake.ID, 0)
			require.NoError(t, err)
			requireTeamContextError(t, check(), "team_run_stopping")
			repeated, err := f.runs.Read(ctx, f.owner, intake.ID)
			require.NoError(t, err)
			afterEvents, err := f.runs.Events(ctx, f.owner, intake.ID, 0)
			require.NoError(t, err)
			assert.Equal(t, intake.EventSequence, repeated.EventSequence)
			assert.Equal(t, len(events), len(afterEvents))
			assert.Equal(t, intake.NextAction, repeated.NextAction)
			assert.Zero(t, repeated.SettledQuota)
			if phase == "begin_send" {
				assert.EqualValues(t, 300, repeated.ReservedQuota)
				assert.Equal(t, 1, repeated.StartedModelSteps)
				var step model.TeamModelStep
				require.NoError(t, f.runs.DB.Where("id = ?", attempt.ID).First(&step).Error)
				assert.Equal(t, "reserved", step.State)
				// A trusted refund after a denied send settles the existing hold.
				require.NoError(t, planner.Finish(ctx, *attempt, nil, false, true, 0))
				require.NoError(t, planner.Finish(ctx, *attempt, nil, false, true, 0))
				reconciled, err := f.runs.Read(ctx, f.owner, intake.ID)
				require.NoError(t, err)
				assert.Zero(t, reconciled.ReservedQuota)
				assert.Zero(t, reconciled.SettledQuota)
				assert.Equal(t, "needs_rebase", reconciled.State)
			} else {
				assert.Zero(t, repeated.ReservedQuota)
				assert.Zero(t, repeated.StartedModelSteps)
			}
			parentAfter, err := f.runs.Read(ctx, f.owner, f.parent.ID)
			require.NoError(t, err)
			assert.Equal(t, *stoppedParent, *parentAfter)
		})
	}
}

func TestTeamWorkstreamSourceIdentityChangeDeniesReservation(t *testing.T) {
	for _, field := range []string{"version", "worker_epoch", "input_snapshot_id", "goal_anchor_digest"} {
		t.Run(field, func(t *testing.T) {
			f := newTeamWorkstreamFixture(t)
			ctx := context.Background()
			accepted, err := f.runs.Start(ctx, f.owner, f.request(t, "stale"))
			require.NoError(t, err)
			planner := TeamPlannerService{DB: f.runs.DB}
			attempt, _, err := planner.Prepare(ctx, f.owner, accepted.RunID, "stale-check")
			require.NoError(t, err)
			claimed, err := planner.Claim(ctx, attempt)
			require.NoError(t, err)
			require.True(t, claimed)
			var value any
			switch field {
			case "version":
				value = f.parent.Version + 1
			case "worker_epoch":
				value = f.parent.WorkerEpoch + 1
			case "input_snapshot_id":
				value = "replacement-receipt"
			case "goal_anchor_digest":
				value = TeamBytesDigest([]byte("updated-source-goal"))
			}
			require.NoError(t, f.runs.DB.Model(&model.TeamRun{}).Where("id = ?", f.parent.ID).Update(field, value).Error)
			requireTeamContextError(t, planner.Reserve(ctx, *attempt, 300), "team_intent_stale")
			intake, err := f.runs.Read(ctx, f.owner, accepted.RunID)
			require.NoError(t, err)
			assert.Equal(t, "needs_rebase", intake.State)
			assert.NotEmpty(t, intake.NextAction)
			assert.Empty(t, intake.IntentDigest)
			assert.Zero(t, intake.ReservedQuota)
			assert.Zero(t, intake.StartedModelSteps)
			requireTeamContextError(t, planner.Reserve(ctx, *attempt, 300), "team_intent_stale")
			replay, err := f.runs.Read(ctx, f.owner, accepted.RunID)
			require.NoError(t, err)
			assert.Equal(t, intake.EventSequence, replay.EventSequence)
		})
	}
}

func TestTeamWorkstreamPausedOrTerminalSourceCannotClaim(t *testing.T) {
	for _, state := range []string{"paused", "canceled", "completed", "failed"} {
		t.Run(state, func(t *testing.T) {
			f := newTeamWorkstreamFixture(t)
			ctx := context.Background()
			accepted, err := f.runs.Start(ctx, f.owner, f.request(t, "terminal"))
			require.NoError(t, err)
			planner := TeamPlannerService{DB: f.runs.DB}
			attempt, _, err := planner.Prepare(ctx, f.owner, accepted.RunID, "terminal-check")
			require.NoError(t, err)
			// State-only transitions must be fenced even without a version change.
			require.NoError(t, f.runs.DB.Model(&model.TeamRun{}).Where("id = ?", f.parent.ID).Update("state", state).Error)
			claimed, err := planner.Claim(ctx, attempt)
			requireTeamContextError(t, err, "team_run_stopping")
			assert.False(t, claimed)
			intake, err := f.runs.Read(ctx, f.owner, accepted.RunID)
			require.NoError(t, err)
			assert.Equal(t, "needs_rebase", intake.State)
			assert.Zero(t, intake.StartedModelSteps)
			assert.Zero(t, intake.ReservedQuota)
		})
	}
}

func TestTeamWorkstreamAlreadySentBeforeStopKeepsRealBilling(t *testing.T) {
	f := newTeamWorkstreamFixture(t)
	ctx := context.Background()
	planner, attempt, intake := startTeamIntakePlanner(t, f)
	require.NoError(t, planner.BeginSend(ctx, *attempt))
	require.NoError(t, f.runs.Cancel(ctx, f.owner, f.parent.ID))
	raw := teamIntakePlannerResponse(t, *intake)
	require.NoError(t, planner.Finish(ctx, *attempt, raw, true, true, 120))
	require.NoError(t, planner.Finish(ctx, *attempt, raw, true, true, 120))
	require.NoError(t, planner.ProposeStored(ctx, f.owner, *attempt))
	require.NoError(t, planner.ProposeStored(ctx, f.owner, *attempt))
	current, err := f.runs.Read(ctx, f.owner, intake.ID)
	require.NoError(t, err)
	assert.Equal(t, "needs_rebase", current.State)
	assert.NotEmpty(t, current.NextAction)
	assert.EqualValues(t, 120, current.SettledQuota)
	assert.Zero(t, current.ReservedQuota)
	assert.Equal(t, 1, current.StartedModelSteps)
	var step model.TeamModelStep
	require.NoError(t, f.runs.DB.Where("id = ?", attempt.ID).First(&step).Error)
	assert.EqualValues(t, 120, step.ActualQuota)
	assert.NotEmpty(t, step.ResponseDigest)
	var grants int64
	require.NoError(t, f.runs.DB.Model(&model.TeamGrant{}).Where("run_id = ?", intake.ID).Count(&grants).Error)
	assert.Zero(t, grants)
}

func TestTeamWorkstreamOrdinaryPrimaryProgressDoesNotFenceClassification(t *testing.T) {
	f := newTeamWorkstreamFixture(t)
	ctx := context.Background()
	accepted, err := f.runs.Start(ctx, f.owner, f.request(t, "progress"))
	require.NoError(t, err)
	planner := TeamPlannerService{DB: f.runs.DB}
	attempt, _, err := planner.Prepare(ctx, f.owner, accepted.RunID, "progress-check")
	require.NoError(t, err)
	_, err = f.runs.RenewGrant(ctx, f.owner, f.parent.ID, f.grant.ID, f.grantToken, f.parent.ClientInstanceID)
	require.NoError(t, err)
	primaryStep, err := f.runs.ReserveModelStep(ctx, f.owner, f.grant.ID, f.grantToken, f.parent.ClientInstanceID, "ordinary-primary-progress", []byte(`{"model":"gemini-3.1-pro","reasoning":{"effort":"high"},"input":"continue primary work"}`), 50)
	require.NoError(t, err)
	require.NoError(t, f.runs.BeginModelSend(ctx, f.owner, f.grant.ID, f.grantToken, f.parent.ClientInstanceID, primaryStep.ID))
	operation, err := f.runs.AdmitToolOperation(ctx, f.owner, f.grant.ID, f.grantToken, f.parent.ClientInstanceID, "primary-read", "exec", []byte(`{"cmd":"read source"}`))
	require.NoError(t, err)
	require.NoError(t, f.runs.RecordToolResult(ctx, f.owner, operation.ID, f.parent.ClientInstanceID, []byte(`{"stdout":"source read","exit_code":0}`), "completed"))
	primary, err := f.runs.Read(ctx, f.owner, f.parent.ID)
	require.NoError(t, err)
	assert.Equal(t, f.parent.Version, primary.Version)
	assert.Equal(t, f.parent.WorkerEpoch, primary.WorkerEpoch)
	assert.Equal(t, f.parent.InputSnapshotID, primary.InputSnapshotID)
	assert.Equal(t, f.parent.GoalAnchorDigest, primary.GoalAnchorDigest)
	assert.Greater(t, primary.EventSequence, f.parent.EventSequence)
	assert.Equal(t, f.parent.StartedModelSteps+1, primary.StartedModelSteps)
	claimed, err := planner.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, planner.Reserve(ctx, *attempt, 300))
	require.NoError(t, planner.BeginSend(ctx, *attempt))
	current, err := f.runs.Read(ctx, f.owner, accepted.RunID)
	require.NoError(t, err)
	require.NoError(t, planner.Finish(ctx, *attempt, teamIntakePlannerResponse(t, *current), true, true, 120))
	require.NoError(t, planner.ProposeStored(ctx, f.owner, *attempt))
	current, err = f.runs.Read(ctx, f.owner, accepted.RunID)
	require.NoError(t, err)
	assert.Equal(t, "completed", current.State)
}
