package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func saveDashboardExpertSnapshot(t *testing.T, s TeamDashboardService, p model.TeamProject, view *dto.TeamDashboardProgress, id string) model.TeamProjectProgressSnapshot {
	t.Helper()
	body, err := common.Marshal(view)
	require.NoError(t, err)
	snapshot := model.TeamProjectProgressSnapshot{ID: id, OwnerKey: p.OwnerKey, ProjectID: p.ID, DataVersion: id, SchemaVersion: TeamDashboardSchema, SourceDigest: view.SourceWatermark.Digest, PayloadJSON: model.TeamDocument(body), PayloadSHA256: TeamBytesDigest(body), CapturedAt: s.now(), ArchiveState: "pending"}
	require.NoError(t, s.DB.Create(&snapshot).Error)
	return snapshot
}

func TestTeamDashboardExpertFeedbackChangesVersionAndKeepsFrozenResult(t *testing.T) {
	s, p := teamDashboardFixture(t)
	ctx := context.Background()
	for _, e := range []model.TeamExpertEscalation{
		{ID: "expert-old", CandidateKey: "expert-old", OwnerKey: p.OwnerKey, ProjectID: p.ID, RunID: "run-a", SourceTaskID: "task-a", ExpertTaskID: "task-b", State: "claimed", CreatedAt: 100},
		{ID: "expert-new", CandidateKey: "expert-new", OwnerKey: p.OwnerKey, ProjectID: p.ID, RunID: "run-a", SourceTaskID: "task-a", ExpertTaskID: "task-a", State: "claimed", CreatedAt: 200},
	} {
		require.NoError(t, s.DB.Create(&e).Error)
	}
	before, err := s.Capture(ctx, 1, p.ID)
	require.NoError(t, err)
	snapshot := saveDashboardExpertSnapshot(t, s, p, before, "expert-saved-before")
	first, err := s.Task(ctx, 1, p.ID, "task-a", TeamDashboardQuery{DataVersion: before.DataVersion, Limit: 1})
	require.NoError(t, err)
	require.Len(t, first.ExpertFeedback, 1)
	require.Equal(t, "expert-new", first.ExpertFeedback[0].ID)
	require.NotNil(t, first.NextCursor)
	require.NotNil(t, first.Task.IssueExpertFeedback)
	require.Len(t, *first.Task.IssueExpertFeedback, 2, "a source/expert task sharing one ID must not duplicate a receipt")
	second, err := s.Task(ctx, 1, p.ID, "task-a", TeamDashboardQuery{DataVersion: before.DataVersion, Limit: 1, Cursor: *first.NextCursor})
	require.NoError(t, err)
	require.Len(t, second.ExpertFeedback, 1)
	require.Equal(t, "expert-old", second.ExpertFeedback[0].ID)
	var taskBefore model.TeamTask
	var runBefore model.TeamRun
	require.NoError(t, s.DB.First(&taskBefore, "id = ?", "task-a").Error)
	require.NoError(t, s.DB.First(&runBefore, "id = ?", "run-a").Error)
	require.NoError(t, s.DB.Model(&model.TeamExpertEscalation{}).Where("id = ?", "expert-new").Updates(map[string]any{"state": "completed", "result_ref": "expert-report-new", "version": 2, "updated_at": 90000}).Error)
	after, err := s.Capture(ctx, 1, p.ID)
	require.NoError(t, err)
	require.NotEqual(t, before.DataVersion, after.DataVersion)
	_, err = s.Task(ctx, 1, p.ID, "task-a", TeamDashboardQuery{DataVersion: before.DataVersion, Limit: 1, Cursor: *first.NextCursor})
	var protocol *dto.TeamProtocolError
	require.ErrorAs(t, err, &protocol)
	require.Equal(t, "team_dashboard_version_changed", protocol.Code)
	require.Equal(t, 409, protocol.HTTPStatus)
	current, err := s.Task(ctx, 1, p.ID, "task-a", TeamDashboardQuery{DataVersion: after.DataVersion})
	require.NoError(t, err)
	require.Equal(t, "completed", current.ExpertFeedback[0].State)
	require.NotNil(t, current.ExpertFeedback[0].ResultRef)
	require.Equal(t, "expert-report-new", *current.ExpertFeedback[0].ResultRef)
	historical, err := s.Task(ctx, 1, p.ID, "task-a", TeamDashboardQuery{DataVersion: snapshot.DataVersion, Limit: 1})
	require.NoError(t, err)
	require.Len(t, historical.ExpertFeedback, 1)
	require.Equal(t, "expert-new", historical.ExpertFeedback[0].ID)
	require.Equal(t, "claimed", historical.ExpertFeedback[0].State)
	require.Nil(t, historical.ExpertFeedback[0].ResultRef)
	require.NotNil(t, historical.NextCursor)
	older, err := s.Task(ctx, 1, p.ID, "task-a", TeamDashboardQuery{DataVersion: snapshot.DataVersion, Limit: 1, Cursor: *historical.NextCursor})
	require.NoError(t, err)
	require.Len(t, older.ExpertFeedback, 1)
	require.Equal(t, "expert-old", older.ExpertFeedback[0].ID)
	var stored model.TeamProjectProgressSnapshot
	require.NoError(t, s.DB.First(&stored, "id = ?", snapshot.ID).Error)
	require.Equal(t, snapshot.PayloadJSON, stored.PayloadJSON)
	var taskAfter model.TeamTask
	var runAfter model.TeamRun
	require.NoError(t, s.DB.First(&taskAfter, "id = ?", "task-a").Error)
	require.NoError(t, s.DB.First(&runAfter, "id = ?", "run-a").Error)
	require.Equal(t, taskBefore, taskAfter)
	require.Equal(t, runBefore, runAfter)
}

func TestTeamDashboardExpertFeedbackScopeAndTechnicalUpdatesDoNotChangeVersion(t *testing.T) {
	s, p := teamDashboardFixture(t)
	ctx := context.Background()
	e := model.TeamExpertEscalation{ID: "owned-expert", CandidateKey: "owned-expert", OwnerKey: p.OwnerKey, ProjectID: p.ID, RunID: "run-a", SourceTaskID: "task-a", State: "claimed", CreatedAt: 100}
	require.NoError(t, s.DB.Create(&e).Error)
	before, err := s.Capture(ctx, 1, p.ID)
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamExpertEscalation{}).Where("id = ?", e.ID).Updates(map[string]any{"version": 99, "updated_at": 999999}).Error)
	s.Now = func() time.Time { return time.Unix(90000, 0) }
	require.NoError(t, s.DB.Create(&model.TeamRun{ID: "different-project-run", OwnerKey: p.OwnerKey, UserID: 1, AnswerUserID: p.AnswerUserID, ProjectID: "different-project"}).Error)
	require.NoError(t, s.DB.Create(&model.TeamRun{ID: "different-user-run", OwnerKey: p.OwnerKey, UserID: 2, AnswerUserID: p.AnswerUserID, ProjectID: p.ID}).Error)
	for _, other := range []model.TeamExpertEscalation{
		{ID: "wrong-owner", OwnerKey: "other-owner", ProjectID: p.ID, RunID: "run-a"},
		{ID: "wrong-project", OwnerKey: p.OwnerKey, ProjectID: "different-project", RunID: "run-a"},
		{ID: "wrong-run-project", OwnerKey: p.OwnerKey, ProjectID: p.ID, RunID: "different-project-run"},
		{ID: "wrong-run-user", OwnerKey: p.OwnerKey, ProjectID: p.ID, RunID: "different-user-run"},
		{ID: "missing-run", OwnerKey: p.OwnerKey, ProjectID: p.ID, RunID: "absent-run"},
	} {
		other.CandidateKey = other.ID
		other.SourceTaskID = "task-a"
		other.State = "completed"
		other.ResultRef = "must-not-cross-scope"
		require.NoError(t, s.DB.Create(&other).Error)
	}
	after, err := s.Capture(ctx, 1, p.ID)
	require.NoError(t, err)
	require.Equal(t, before.DataVersion, after.DataVersion)
	require.NotEqual(t, before.ObservedAt, after.ObservedAt)
	detail, err := s.Task(ctx, 1, p.ID, "task-a", TeamDashboardQuery{})
	require.NoError(t, err)
	require.Len(t, detail.ExpertFeedback, 1)
	require.Equal(t, e.ID, detail.ExpertFeedback[0].ID)
	repeated, err := s.Capture(ctx, 1, p.ID)
	require.NoError(t, err)
	require.Equal(t, after.DataVersion, repeated.DataVersion)
}

func TestTeamDashboardExpertFeedbackHistoricalMissingDiffersFromCapturedEmpty(t *testing.T) {
	s, p := teamDashboardFixture(t)
	ctx := context.Background()
	empty, err := s.Capture(ctx, 1, p.ID)
	require.NoError(t, err)
	emptySnapshot := saveDashboardExpertSnapshot(t, s, p, empty, "expert-captured-empty")
	for i := range empty.Roles {
		for j := range empty.Roles[i].Tasks {
			empty.Roles[i].Tasks[j].IssueExpertFeedback = nil
		}
	}
	legacySnapshot := saveDashboardExpertSnapshot(t, s, p, empty, "expert-legacy-absent")
	legacy, err := s.Task(ctx, 1, p.ID, "task-a", TeamDashboardQuery{DataVersion: legacySnapshot.DataVersion})
	require.NoError(t, err)
	require.Contains(t, legacy.CoverageGaps, "historical_issue_expert_feedback_not_captured", "equal current digest must not fill an older missing field")
	require.Empty(t, legacy.ExpertFeedback)
	require.NoError(t, s.DB.Create(&model.TeamExpertEscalation{ID: "later-expert", CandidateKey: "later-expert", OwnerKey: p.OwnerKey, ProjectID: p.ID, RunID: "run-a", SourceTaskID: "task-a", State: "completed", ResultRef: "later-result", CreatedAt: 300}).Error)
	knownEmpty, err := s.Task(ctx, 1, p.ID, "task-a", TeamDashboardQuery{DataVersion: emptySnapshot.DataVersion})
	require.NoError(t, err)
	require.NotNil(t, knownEmpty.Task.IssueExpertFeedback)
	require.Empty(t, *knownEmpty.Task.IssueExpertFeedback)
	require.Empty(t, knownEmpty.ExpertFeedback)
	require.NotContains(t, knownEmpty.CoverageGaps, "historical_issue_expert_feedback_not_captured")
	legacy, err = s.Task(ctx, 1, p.ID, "task-a", TeamDashboardQuery{DataVersion: legacySnapshot.DataVersion})
	require.NoError(t, err)
	require.Empty(t, legacy.ExpertFeedback)
	require.Contains(t, legacy.CoverageGaps, "historical_issue_expert_feedback_not_captured")
}
