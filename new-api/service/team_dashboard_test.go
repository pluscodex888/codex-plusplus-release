package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func teamDashboardFixture(t *testing.T) (TeamDashboardService, model.TeamProject) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return seedTeamDashboardFixture(t, db)
}

// The same canonical fixture is also exercised against real isolated MySQL
// and PostgreSQL servers; no generated SQL assertion substitutes for them.
func seedTeamDashboardFixture(t *testing.T, db *gorm.DB) (TeamDashboardService, model.TeamProject) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&model.TeamProjectRecordLookup{}, &model.TeamProjectRecordObject{}, &model.TeamProjectRecordLookupFailure{}, &model.TeamProjectRecordGit{}, &model.TeamProjectBlobObject{}))
	require.NoError(t, db.AutoMigrate(&model.Team{}, &model.TeamRole{}, &model.TeamExecutionSnapshot{}, &model.TeamProject{}, &model.TeamRun{}, &model.TeamTask{}, &model.TeamTaskDependency{}, &model.TeamRunEvent{}, &model.TeamRoleSubmission{}, &model.TeamSemanticAcceptance{}, &model.TeamExpertEscalation{}, &model.TeamProjectRepositoryBinding{}, &model.TeamProjectProgressSnapshot{}, &model.TeamTaskResultReviewEpisode{}, &model.TeamProjectDocumentVersion{}, &model.TeamToolOperation{}, &model.TeamGap{}))
	p := model.TeamProject{ID: "project-a", OwnerKey: teamScopeKey(1, "answer-a"), UserID: 1, AnswerUserID: "answer-a", TeamID: 11, ProjectKey: "owned", AIEnabled: true, RepositoryBindingID: "repo-a", Version: 1}
	require.NoError(t, db.Create(&p).Error)
	require.NoError(t, db.Create(&model.Team{ID: 11, UserID: 1, Name: "Original team", TemplateID: 1}).Error)
	require.NoError(t, db.Create(&model.TeamProjectRepositoryBinding{ID: "repo-a", OwnerKey: p.OwnerKey, ProjectID: p.ID, RepositoryID: "private-a", NormalizedRemote: "https://sample:invalid@example.test/owner/repo.git?token=do-not-expose", Branch: "main", AuthorizationRef: "authorization-a", Private: true, State: "verified", VerifiedAt: 100, GitObjectFormat: "sha1"}).Error)
	config := model.TeamExecutionConfig{SchemaVersion: 1, TeamID: 11, Roles: []model.TeamExecutionRole{{RoleKey: "main_program", DefaultName: "Frozen programmer"}}}
	body, err := common.Marshal(config)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.TeamExecutionSnapshot{ID: 1, TeamID: 11, UserID: 1, ConfigJSON: string(body), Digest: TeamBytesDigest(body)}).Error)
	require.NoError(t, db.Create(&model.TeamRun{ID: "run-a", OwnerKey: p.OwnerKey, UserID: 1, AnswerUserID: p.AnswerUserID, TeamID: 11, ProjectID: p.ID, ConfigSnapshotID: 1, ConfigSnapshotDigest: TeamBytesDigest(body), Version: 1, WorkerEpoch: 1, LabelsJSON: `{"main_program":"Original label"}`, State: "running", CreatedAt: 100, EventSequence: 1}).Error)
	require.NoError(t, db.Create(&model.TeamTask{ID: "task-a", RunID: "run-a", TaskKey: "implement", RoleKey: "main_program", PlanVersion: 1, Version: 1, State: "running", Specification: `{"goal":"Implement the accepted behavior"}`, TaskLineageID: "lineage-a", FirstStartedAt: 100, CurrentAttemptStartedAt: 200, AttemptCount: 2, TimingStatus: "verified"}).Error)
	require.NoError(t, db.Create(&model.TeamTask{ID: "task-b", RunID: "run-a", TaskKey: "legacy", RoleKey: "main_program", PlanVersion: 1, Version: 1, State: "ready", Specification: `{"goal":"Legacy task"}`, CreatedAt: 1, UpdatedAt: 999}).Error)
	return TeamDashboardService{DB: db, Now: func() time.Time { return time.Unix(22000, 0) }}, p
}

func TestTeamDashboardOwnedReadOnlyProjection(t *testing.T) {
	s, p := teamDashboardFixture(t)
	ctx := context.Background()
	require.NoError(t, s.DB.Create(&model.TeamProject{ID: "project-b", OwnerKey: teamScopeKey(2, "answer-b"), UserID: 2, AnswerUserID: "answer-b", TeamID: 22, SourceKey: "other-source", ProjectKey: "private"}).Error)
	require.NoError(t, s.DB.Create(&model.TeamProject{ID: "project-c", OwnerKey: p.OwnerKey, UserID: 1, AnswerUserID: p.AnswerUserID, TeamID: 11, SourceKey: "inactive-source", ProjectKey: "not-enabled"}).Error)
	require.NoError(t, s.DB.Create(&model.TeamRole{TeamID: 11, RoleKey: "main_program", Name: "New unrelated label"}).Error)
	before := map[string]int64{}
	for _, table := range []string{"team_tasks", "team_runs", "team_run_events", "team_task_result_review_episodes", "team_project_progress_snapshots"} {
		var n int64
		require.NoError(t, s.DB.Table(table).Count(&n).Error)
		before[table] = n
	}
	list, err := s.Projects(ctx, 1, TeamDashboardQuery{})
	require.NoError(t, err)
	require.Len(t, list.Items, 2)
	assert.Equal(t, "https://example.test/owner/repo.git", list.Items[0].Repository.RemoteURL)
	assert.True(t, list.Items[0].BoardAvailable)
	assert.False(t, list.Items[1].BoardAvailable)
	assert.Equal(t, "team_not_enabled", *list.Items[1].UnavailableReason)
	view, err := s.Progress(ctx, 1, p.ID, TeamDashboardQuery{})
	require.NoError(t, err)
	require.Len(t, view.Roles, 1)
	assert.Equal(t, "Original label", view.Roles[0].DisplayName)
	assert.Nil(t, view.Progress.Total)
	assert.Nil(t, view.Progress.Percent)
	assert.Equal(t, int64(21900), *view.Roles[0].Tasks[0].Timing.NoResultSeconds)
	assert.Equal(t, int64(21800), *view.Roles[0].Tasks[0].Timing.CurrentAttemptSeconds)
	assert.Nil(t, view.Roles[0].Tasks[1].Timing.StartedAt)
	assert.Nil(t, view.Roles[0].Tasks[1].Timing.WallSeconds)
	assert.Equal(t, "time_evidence_missing", view.Roles[0].Tasks[1].Timing.Status)
	_, err = s.Progress(ctx, 2, p.ID, TeamDashboardQuery{})
	assert.ErrorIs(t, err, model.ErrTeamNotFound)
	for table, n := range before {
		var after int64
		require.NoError(t, s.DB.Table(table).Count(&after).Error)
		assert.Equal(t, n, after, table)
	}
}

func TestTeamDashboardVersionStableAcrossClockAndPinnedPagination(t *testing.T) {
	s, p := teamDashboardFixture(t)
	ctx := context.Background()
	first, err := s.Progress(ctx, 1, p.ID, TeamDashboardQuery{Limit: 1})
	require.NoError(t, err)
	require.NotNil(t, first.NextCursor)
	s.Now = func() time.Time { return time.Unix(23000, 0) }
	second, err := s.Progress(ctx, 1, p.ID, TeamDashboardQuery{Limit: 1, Cursor: *first.NextCursor, DataVersion: first.DataVersion})
	require.NoError(t, err)
	assert.Equal(t, first.DataVersion, second.DataVersion)
	require.Len(t, second.Roles[0].Tasks, 1)
	assert.Equal(t, "task-b", second.Roles[0].Tasks[0].TaskID)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-b").Updates(map[string]any{"state": "running", "version": 2}).Error)
	_, err = s.Progress(ctx, 1, p.ID, TeamDashboardQuery{Limit: 1, Cursor: *first.NextCursor, DataVersion: first.DataVersion})
	var protocol *dto.TeamProtocolError
	require.ErrorAs(t, err, &protocol)
	assert.Equal(t, "team_dashboard_version_changed", protocol.Code)
	_, err = s.Progress(ctx, 1, p.ID, TeamDashboardQuery{Limit: 1, Cursor: *first.NextCursor})
	require.ErrorAs(t, err, &protocol)
	assert.Equal(t, "team_dashboard_version_required", protocol.Code)
}

func TestTeamDashboardSavedSnapshotStaysHistoricalAndBecomesStale(t *testing.T) {
	s, p := teamDashboardFixture(t)
	ctx := context.Background()
	saved, err := s.Capture(ctx, 1, p.ID)
	require.NoError(t, err)
	body, err := common.Marshal(saved)
	require.NoError(t, err)
	require.NoError(t, s.DB.Create(&model.TeamProjectProgressSnapshot{ID: "snapshot-a", OwnerKey: p.OwnerKey, ProjectID: p.ID, DataVersion: "saved-v1", SchemaVersion: TeamDashboardSchema, PayloadJSON: model.TeamDocument(body), PayloadSHA256: TeamBytesDigest(body), CapturedAt: 22000, ArchiveState: "pending"}).Error)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Updates(map[string]any{"state": "failed", "version": 2}).Error)
	view, err := s.Progress(ctx, 1, p.ID, TeamDashboardQuery{DataVersion: "saved-v1"})
	require.NoError(t, err)
	assert.Equal(t, "stale", view.Freshness)
	assert.Equal(t, "running", view.Roles[0].Tasks[0].State)
	assert.Equal(t, "pending", view.Archive.State)
	require.NoError(t, s.DB.Model(&model.TeamProject{}).Where("id = ?", p.ID).Update("ai_enabled", false).Error)
	view, err = s.Progress(ctx, 1, p.ID, TeamDashboardQuery{})
	require.NoError(t, err)
	assert.False(t, view.BoardAvailable)
	assert.Empty(t, view.Roles)
}

func TestTeamDashboardDocumentBodyOwnershipIntegrityAndMissingAreDistinct(t *testing.T) {
	s, p := teamDashboardFixture(t)
	ctx := context.Background()
	body := model.TeamDocument("原始文档\r\n保持换行\n")
	doc := model.TeamProjectDocumentVersion{ID: "version-a", DocumentID: "document-a", OwnerKey: p.OwnerKey, ProjectID: p.ID, Revision: 1, LogicalPath: "docs/design.md", Kind: "design", Content: &body, ContentSHA256: TeamBytesDigest([]byte(body)), Bytes: int64(len(body)), ReceivedAt: 100, Availability: "received", ContentType: "text/markdown", AdoptedTaskIDsJSON: `["task-a"]`}
	require.NoError(t, s.DB.Create(&doc).Error)
	result, err := s.DocumentBody(ctx, 1, p.ID, doc.DocumentID, doc.ID)
	require.NoError(t, err)
	assert.Equal(t, string(body), result.Content)
	_, err = s.DocumentBody(ctx, 2, p.ID, doc.DocumentID, doc.ID)
	assert.ErrorIs(t, err, model.ErrTeamNotFound)
	list, err := s.Documents(ctx, 1, p.ID, "", TeamDashboardQuery{TaskID: "task-a"})
	require.NoError(t, err)
	require.Len(t, list.Items, 1)
	require.NoError(t, s.DB.Model(&model.TeamProjectDocumentVersion{}).Where("id = ?", doc.ID).Update("content", "changed").Error)
	_, err = s.DocumentBody(ctx, 1, p.ID, doc.DocumentID, doc.ID)
	var protocol *dto.TeamProtocolError
	require.ErrorAs(t, err, &protocol)
	assert.Equal(t, "team_document_integrity_failed", protocol.Code)
	require.NoError(t, s.DB.Model(&model.TeamProjectDocumentVersion{}).Where("id = ?", doc.ID).Update("content", nil).Error)
	s.ReadContent = func(context.Context, model.TeamProjectDocumentVersion) ([]byte, error) {
		return nil, errors.New("private backend location must not leak")
	}
	_, err = s.DocumentBody(ctx, 1, p.ID, doc.DocumentID, doc.ID)
	require.ErrorAs(t, err, &protocol)
	assert.Equal(t, "team_document_body_unavailable", protocol.Code)
	assert.NotContains(t, err.Error(), "private backend")
}

func TestTeamDashboardTaskHistoryDoesNotExposePrivateEventPayload(t *testing.T) {
	s, p := teamDashboardFixture(t)
	ctx := context.Background()
	require.NoError(t, s.DB.Create(&model.TeamRunEvent{RunID: "run-a", Sequence: 1, Kind: "task.started", Payload: `{"task_id":"task-a","secret":"private prompt"}`, CreatedAt: 100}).Error)
	require.NoError(t, s.DB.Create(&model.TeamRunEvent{RunID: "run-a", Sequence: 2, Kind: "other.started", Payload: `{"task_id":"task-b","secret":"other private prompt"}`, CreatedAt: 100}).Error)
	require.NoError(t, s.DB.Create(&model.TeamTaskDependency{RunID: "run-a", TaskID: "task-a", DependsOnID: "task-b"}).Error)
	result, err := s.Task(ctx, 1, p.ID, "task-a", TeamDashboardQuery{})
	require.NoError(t, err)
	require.Len(t, result.Events, 1)
	require.Len(t, result.Dependencies, 1)
	b, err := common.Marshal(result)
	require.NoError(t, err)
	assert.NotContains(t, string(b), "private prompt")
	_, err = s.Task(ctx, 2, p.ID, "task-a", TeamDashboardQuery{})
	assert.ErrorIs(t, err, model.ErrTeamNotFound)
}

func TestTeamDashboardAcceptedPlanBindsReceivedDocumentVersion(t *testing.T) {
	file := dto.TeamContextFile{Path: "docs/design.md", State: "loaded", Body: "Accepted design\n"}
	file.Digest = TeamBytesDigest([]byte(file.Body))
	s, contexts, owner, envelope, receipt := teamRunFixture(t, func(e *dto.TeamContextEnvelope) { e.FileContext = append(e.FileContext, file) })
	require.NoError(t, s.DB.AutoMigrate(&model.TeamProjectDocumentVersion{}))
	body := model.TeamDocument(file.Body)
	doc := model.TeamProjectDocumentVersion{ID: "accepted-document-version", DocumentID: "design-document", OwnerKey: teamScopeKey(owner.UserID, owner.AnswerUserID), ProjectID: receipt.ProjectID, LogicalPath: file.Path, Revision: 1, Content: &body, ContentSHA256: file.Digest, Bytes: int64(len(file.Body)), ReceivedAt: time.Now().Unix(), Availability: "received"}
	require.NoError(t, s.DB.Create(&doc).Error)
	run, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	plan.Tasks[0].InputRefs = append(plan.Tasks[0].InputRefs, "file:"+file.Path)
	candidate, err := s.ProposePlan(context.Background(), owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "document-plan-commit"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	envelope.Handoff = dto.TeamContextHandoff{Epoch: envelope.Handoff.Epoch, Revision: envelope.Handoff.Revision + 1, Content: string(candidate.Content), PayloadDigest: candidate.PayloadDigest, FileDigest: candidate.FileDigest}
	committed, err := contexts.Submit(context.Background(), owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	require.NoError(t, s.AcceptPlan(context.Background(), owner, run.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID))
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
	assert.Equal(t, task.ID, task.TaskLineageID)
	assert.Equal(t, task.ID, task.RootTaskID)
	assert.Zero(t, task.FirstStartedAt)
	assert.JSONEq(t, `["accepted-document-version"]`, string(task.DocumentVersionIDsJSON))
	require.NoError(t, s.DB.First(&doc, "id = ?", doc.ID).Error)
	assert.JSONEq(t, `["`+task.ID+`"]`, string(doc.AdoptedTaskIDsJSON))
	// Replaying the accepted ACK cannot manufacture a new adoption or task.
	require.NoError(t, s.AcceptPlan(context.Background(), owner, run.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID))
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ?", run.RunID).Count(&count).Error)
	assert.Equal(t, int64(2), count)
}

func TestTeamDashboardLineageKeepsClockAndRejectsCrossProjectParent(t *testing.T) {
	s, p := teamDashboardFixture(t)
	var run model.TeamRun
	require.NoError(t, s.DB.First(&run, "id = ?", "run-a").Error)
	run.Version = 2
	plan := dto.TeamPlan{Tasks: []dto.TeamPlannedTask{{TaskKey: "retry", ReplacesTaskID: "task-a"}}}
	tasks := []model.TeamTask{{ID: "replacement", RunID: run.ID, PlanVersion: 2}}
	require.NoError(t, s.DB.Transaction(func(tx *gorm.DB) error {
		return bindTeamAcceptedProjectInputsTx(tx, run, dto.TeamContextEnvelope{}, plan, tasks)
	}))
	assert.Equal(t, "lineage-a", tasks[0].TaskLineageID)
	assert.Equal(t, int64(100), tasks[0].FirstStartedAt)
	assert.Equal(t, 2, tasks[0].AttemptCount)
	require.NoError(t, s.DB.Create(&model.TeamRun{ID: "other-run", OwnerKey: teamScopeKey(2, "other"), UserID: 2, ProjectID: "other-project"}).Error)
	require.NoError(t, s.DB.Create(&model.TeamTask{ID: "other-parent", RunID: "other-run", PlanVersion: 1}).Error)
	plan.Tasks[0].ParentTaskID = "other-parent"
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		return bindTeamAcceptedProjectInputsTx(tx, run, dto.TeamContextEnvelope{}, plan, tasks)
	})
	var protocol *dto.TeamProtocolError
	require.ErrorAs(t, err, &protocol)
	assert.Equal(t, "team_task_lineage_invalid", protocol.Code)
	assert.Equal(t, p.ID, run.ProjectID)
}

func TestTeamDashboardEvidenceDirectoryPinsArchiveMetadata(t *testing.T) {
	s, p := teamDashboardFixture(t)
	ctx := context.Background()
	manifest := model.TeamDocument(`{"evidence":[],"coverage_gaps":[]}`)
	for _, id := range []string{"archive-a", "archive-b"} {
		require.NoError(t, s.DB.Create(&model.TeamProjectProgressSnapshot{ID: id, OwnerKey: p.OwnerKey, ProjectID: p.ID, DataVersion: id, ManifestJSON: manifest, ManifestSHA256: TeamBytesDigest([]byte(manifest)), ArchiveState: "pending"}).Error)
	}
	first, err := s.EvidenceVersions(ctx, 1, p.ID, TeamDashboardQuery{Limit: 1})
	require.NoError(t, err)
	require.NotNil(t, first.NextCursor)
	second, err := s.EvidenceVersions(ctx, 1, p.ID, TeamDashboardQuery{Limit: 1, Cursor: *first.NextCursor, DataVersion: first.DataVersion})
	require.NoError(t, err)
	assert.Equal(t, first.DataVersion, second.DataVersion)
	require.NoError(t, s.DB.Model(&model.TeamProjectProgressSnapshot{}).Where("id = ?", "archive-a").Update("archive_state", "verifying").Error)
	_, err = s.EvidenceVersions(ctx, 1, p.ID, TeamDashboardQuery{Limit: 1, Cursor: *first.NextCursor, DataVersion: first.DataVersion})
	var protocol *dto.TeamProtocolError
	require.ErrorAs(t, err, &protocol)
	assert.Equal(t, "team_dashboard_version_changed", protocol.Code)
}
