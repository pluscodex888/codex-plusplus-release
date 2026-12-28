package service

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamCapturedProgressLargeCatalogKeepsTotalsAndVersion(t *testing.T) {
	facts, p := teamFactCaptureFixture(t)
	ctx := context.Background()
	view := TeamDashboardService{DB: facts.DB, Now: facts.Now}
	require.NoError(t, facts.DB.Model(&model.TeamTask{}).Where("run_id = ?", "run-a").Update("state", "succeeded").Error)
	for start := 0; start < 5001; start += 100 {
		rows := []model.TeamTask{}
		for i := start; i < min(start+100, 5001); i++ {
			state := "succeeded"
			if i == 5000 {
				state = "running"
			}
			id := fmt.Sprintf("zz-%05d", i)
			rows = append(rows, model.TeamTask{ID: id, RunID: "run-a", TaskKey: id, RoleKey: "main_program", PlanVersion: 1, State: state, ResultJSON: `{"private":"never selected by dashboard"}`})
		}
		require.NoError(t, facts.DB.Create(&rows).Error)
	}
	current, err := facts.EnsureCurrent(ctx, p.UserID, p.ID)
	require.NoError(t, err)
	page, err := view.Progress(ctx, p.UserID, p.ID, TeamDashboardQuery{DataVersion: teamProgressCurrentVersion, Limit: 100})
	require.NoError(t, err)
	require.Equal(t, teamProgressCapturePrefix+current.Capture.ID, page.DataVersion)
	require.Equal(t, "task_page", page.PageScope)
	require.Empty(t, page.Roles[0].CurrentTaskIDs)
	require.Equal(t, "active", page.Roles[0].State, "off-page active task keeps global role state")
	require.NoError(t, facts.DB.Model(&model.TeamTask{}).Where("run_id = ?", "run-a").Updates(map[string]any{"state": "failed", "role_key": "changed"}).Error)
	require.NoError(t, facts.DB.Model(&model.TeamRun{}).Where("id = ?", "run-a").Update("labels_json", `{"main_program":"changed"}`).Error)
	seen := map[string]bool{}
	for n := 0; n < 60; n++ {
		require.Len(t, page.Roles, 1)
		role := page.Roles[0]
		require.Equal(t, 5003, role.Counts.Tasks)
		require.Zero(t, role.Counts.Failed)
		require.Equal(t, "Original label", role.DisplayName)
		require.Equal(t, "active", role.State)
		require.Nil(t, page.Progress.Percent)
		for _, task := range role.Tasks {
			require.False(t, seen[task.TaskID])
			seen[task.TaskID] = true
			require.NotEqual(t, "failed", task.State)
		}
		if page.NextCursor == nil {
			break
		}
		page, err = view.Progress(ctx, p.UserID, p.ID, TeamDashboardQuery{DataVersion: page.DataVersion, Cursor: *page.NextCursor, Limit: 100})
		require.NoError(t, err)
	}
	require.Len(t, seen, 5003)
	require.Nil(t, page.NextCursor)
	require.NotContains(t, capturedTaskColumns(), "t.result_json")
	require.NotContains(t, capturedTaskColumns(), "*")
}

func TestTeamCapturedProgressLatestDecisionMatchesSummary(t *testing.T) {
	facts, p := teamFactCaptureFixture(t)
	ctx := context.Background()
	view := TeamDashboardService{DB: facts.DB, Now: facts.Now}
	require.NoError(t, facts.DB.Create(&model.TeamRoleSubmission{ID: "sub-new", RunID: "run-a", TaskID: "task-a", State: "accepted", CreatedAt: 2, ResultDigest: "new"}).Error)
	require.NoError(t, facts.DB.Create(&model.TeamSemanticAcceptance{ID: "reject-z", RunID: "run-a", SubmissionID: "sub-new", Decision: "reject", CreatedAt: 3}).Error)
	require.NoError(t, facts.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Update("result_digest", "protected-result-digest").Error)
	_, err := facts.EnsureCurrent(ctx, p.UserID, p.ID)
	require.NoError(t, err)
	page, err := view.Progress(ctx, p.UserID, p.ID, TeamDashboardQuery{DataVersion: teamProgressCurrentVersion})
	require.NoError(t, err)
	require.Equal(t, 1, page.Roles[0].Counts.Delivered)
	require.Zero(t, page.Roles[0].Counts.Accepted)
	require.Equal(t, "reject", page.Roles[0].Tasks[0].AcceptanceState)
	require.Nil(t, page.Roles[0].Tasks[0].ResultDigest, "fixed view must not expose protected digest aliases")
}

func TestTeamCapturedTaskIndependentStreamsAndDeletedLiveTask(t *testing.T) {
	archive, facts, p := executionIndexFixture(t)
	require.NoError(t, facts.DB.AutoMigrate(&model.TeamProjectExecutionGit{}))
	ctx := context.Background()
	view := TeamDashboardService{DB: facts.DB, Now: facts.Now}
	require.NoError(t, facts.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Updates(map[string]any{"replaces_task_id": "task-b", "result_json": model.TeamDocument(`{"result":"original"}`)}).Error)
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("child-%d", i)
		require.NoError(t, facts.DB.Create(&model.TeamTask{ID: id, RunID: "run-a", TaskKey: id, RoleKey: "main_program", PlanVersion: 1, State: "ready", ParentTaskID: "task-a"}).Error)
		require.NoError(t, facts.DB.Create(&model.TeamTaskDependency{RunID: "run-a", TaskID: "task-a", DependsOnID: id}).Error)
		require.NoError(t, facts.DB.Create(&model.TeamTaskResultReviewEpisode{ID: fmt.Sprintf("review-%d", i), OwnerKey: p.OwnerKey, ProjectID: p.ID, RunID: "run-a", TaskID: "task-a", EpisodeKey: fmt.Sprintf("episode-%d", i), State: "reviewed", DetectedAt: int64(100 + i), DecisionJSON: `{"summary":"split this task"}`, AssistantDispositionJSON: `{"summary":"split accepted"}`}).Error)
		require.NoError(t, facts.DB.Create(&model.TeamExpertEscalation{ID: fmt.Sprintf("expert-%d", i), CandidateKey: fmt.Sprintf("candidate-%d", i), OwnerKey: p.OwnerKey, ProjectID: p.ID, RunID: "run-a", SourceTaskID: "task-a", ExpertTaskID: id, State: "resolved", ResultRef: "frozen-result"}).Error)
		content := model.TeamDocument("fixed document")
		adopted := model.TeamDocument("[]")
		if i == 4 {
			adopted = `["task-a"]`
		}
		require.NoError(t, facts.DB.Create(&model.TeamProjectDocumentVersion{ID: fmt.Sprintf("doc-v-%d", i), DocumentID: fmt.Sprintf("doc-%d", i), OwnerKey: p.OwnerKey, ProjectID: p.ID, LogicalPath: "design.md", Kind: "design", Revision: 1, Content: &content, ContentEncoding: "utf8", ContentSHA256: TeamBytesDigest([]byte(content)), Bytes: int64(len(content)), ReceivedAt: 100, AdoptedTaskIDsJSON: adopted}).Error)
		payload := model.TeamDocument(`{"task_id":"other"}`)
		if i == 4 {
			payload = `{"task_id":"task-a"}`
		}
		require.NoError(t, facts.DB.Create(&model.TeamRunEvent{ID: int64(i + 1), RunID: "run-a", Sequence: int64(i + 1), Kind: "task_event", Payload: payload}).Error)
	}
	require.NoError(t, facts.DB.Model(&model.TeamRun{}).Where("id = ?", "run-a").Update("event_sequence", 5).Error)
	cut, err := facts.EnsureCurrent(ctx, p.UserID, p.ID)
	require.NoError(t, err)
	for n := 0; n < 25; n++ {
		head, e := archive.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.Capture.ID, "detail-index")
		require.NoError(t, e)
		if head.State == "indexed" {
			break
		}
		require.Less(t, n, 24)
	}
	require.NoError(t, facts.DB.Where("id = ?", "task-a").Delete(&model.TeamTask{}).Error)
	require.NoError(t, facts.DB.Model(&model.TeamExpertEscalation{}).Where("run_id = ?", "run-a").Update("result_ref", "live-changed").Error)
	version := teamProgressCapturePrefix + cut.Capture.ID
	cursor := ""
	deps, children, replaces, reviews, experts, events, docs, evidence := 0, 0, 0, 0, 0, 0, 0, 0
	for n := 0; n < 30; n++ {
		page, e := view.Task(ctx, p.UserID, p.ID, "task-a", TeamDashboardQuery{DataVersion: version, Cursor: cursor, Limit: 2})
		require.NoError(t, e)
		require.Equal(t, "running", page.Task.State)
		require.EqualValues(t, 21900, *page.Task.Timing.NoResultSeconds)
		deps += len(page.Dependencies)
		children += len(page.Children)
		replaces += len(page.Replaces)
		events += len(page.Events)
		docs += len(page.Documents)
		evidence += len(page.Evidence)
		for _, f := range page.ExpertFeedback {
			if f.Kind == "issue_expert" {
				experts++
				require.Equal(t, "frozen-result", *f.ResultRef)
			} else {
				reviews++
				require.Equal(t, "split this task", *f.Summary)
			}
		}
		for _, v := range page.Evidence {
			require.Empty(t, v.RelativeGitPath)
			require.NotEqual(t, "archived", v.Availability)
		}
		if n == 0 {
			require.Empty(t, page.Events)
			require.Empty(t, page.Documents)
			require.NotNil(t, page.NextCursor)
			_, e = view.Task(ctx, p.UserID, p.ID, "task-b", TeamDashboardQuery{DataVersion: version, Cursor: *page.NextCursor})
			require.Error(t, e)
		}
		if page.NextCursor == nil {
			break
		}
		cursor = *page.NextCursor
		require.Less(t, n, 29)
	}
	require.Equal(t, 5, deps)
	require.Equal(t, 5, children)
	require.Equal(t, 1, replaces)
	require.Equal(t, 5, reviews)
	require.Equal(t, 5, experts)
	require.Equal(t, 1, events)
	require.Equal(t, 1, docs)
	require.Greater(t, evidence, 0)
}

func TestTeamCapturedProgressReadOnlyPendingAndAccess(t *testing.T) {
	_, facts, p := executionIndexFixture(t)
	ctx := context.Background()
	view := TeamDashboardService{DB: facts.DB, Now: facts.Now}
	_, err := view.Progress(ctx, p.UserID, p.ID, TeamDashboardQuery{DataVersion: teamProgressCurrentVersion})
	var protocol *dto.TeamProtocolError
	require.ErrorAs(t, err, &protocol)
	require.Equal(t, "team_dashboard_capture_pending", protocol.Code)
	var count int64
	require.NoError(t, facts.DB.Model(&model.TeamProjectFactCapture{}).Count(&count).Error)
	require.Zero(t, count)
	cut, err := facts.EnsureCurrent(ctx, p.UserID, p.ID)
	require.NoError(t, err)
	version := teamProgressCapturePrefix + cut.Capture.ID
	first, err := view.Progress(ctx, p.UserID, p.ID, TeamDashboardQuery{DataVersion: version, Limit: 1})
	require.NoError(t, err)
	require.NotNil(t, first.NextCursor)
	_, err = view.Progress(ctx, p.UserID, p.ID, TeamDashboardQuery{DataVersion: teamProgressCurrentVersion, Cursor: *first.NextCursor})
	require.Error(t, err)
	_, err = view.Progress(ctx, 2, p.ID, TeamDashboardQuery{DataVersion: version})
	require.ErrorIs(t, err, model.ErrTeamNotFound)
	_, err = view.Task(ctx, p.UserID, p.ID, "task-a", TeamDashboardQuery{DataVersion: teamProgressCapturePrefix + strings.Repeat("a", 64)})
	require.Error(t, err)
	detail, err := view.Task(ctx, p.UserID, p.ID, "task-a", TeamDashboardQuery{DataVersion: version})
	require.NoError(t, err)
	require.Contains(t, detail.CoverageGaps, "execution_index_pending")
	require.NoError(t, facts.DB.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ?", p.RepositoryBindingID).Update("state", "revoked").Error)
	_, err = view.Progress(ctx, p.UserID, p.ID, TeamDashboardQuery{DataVersion: version})
	require.Error(t, err)
	_, err = view.Task(ctx, p.UserID, p.ID, "task-a", TeamDashboardQuery{DataVersion: version})
	require.Error(t, err)
}
