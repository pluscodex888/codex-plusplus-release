package service

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func teamFactPagesFinish(t *testing.T, s TeamProjectFactPageService, p model.TeamProject, id string, size int) *model.TeamProjectFactCapture {
	t.Helper()
	var result *model.TeamProjectFactCapture
	for call := 0; call < 1000; call++ {
		var err error
		result, err = s.Advance(context.Background(), 1, p.ID, id, size)
		require.NoError(t, err)
		if result.State == "ready" {
			return result
		}
	}
	t.Fatal("bounded test call count exhausted without a ready receipt")
	return nil
}
func teamFactPagesTaskEntry(t *testing.T, s TeamProjectFactPageService, p model.TeamProject, id, task string) TeamProjectFactPageEntry {
	t.Helper()
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamProjectFactPage{}).Where("capture_id = ? AND page_kind = ?", id, "tasks").Count(&count).Error)
	for page := int64(0); page < count; page++ {
		value, err := s.ReadPage(context.Background(), 1, p.ID, id, "tasks", page)
		require.NoError(t, err)
		for _, entry := range value.Entries {
			if entry.ID == task {
				return entry
			}
		}
	}
	t.Fatal("task entry missing")
	return TeamProjectFactPageEntry{}
}

func TestTeamProjectFactPagesLargeCutResumeAndPageIndependentDigest(t *testing.T) {
	capture, p := teamFactCaptureFixture(t)
	ctx := context.Background()
	for start := 0; start < 9001; start += 200 {
		batch := []model.TeamTask{}
		for i := start; i < min(start+200, 9001); i++ {
			batch = append(batch, model.TeamTask{ID: fmt.Sprintf("bulk-%05d", i), RunID: "run-a", TaskKey: fmt.Sprintf("page-key-%05d", i), PlanVersion: 1, Version: 1, State: "ready"})
		}
		require.NoError(t, capture.DB.Create(&batch).Error)
	}
	a, err := capture.Capture(ctx, 1, p.ID, "pages-small")
	require.NoError(t, err)
	b, err := capture.Capture(ctx, 1, p.ID, "pages-large")
	require.NoError(t, err)
	service := TeamProjectFactPageService{DB: capture.DB, Now: capture.Now}
	// Reach and partly consume tasks, then reconstruct the service. Every live
	// mutation below is outside the already-committed cut and cannot reset it.
	for call := 0; call < 6; call++ {
		_, err = service.Advance(ctx, 1, p.ID, a.ID, 73)
		require.NoError(t, err)
	}
	var partial model.TeamProjectFactCaptureSource
	require.NoError(t, capture.DB.First(&partial, "capture_id = ? AND source_kind = ?", a.ID, "tasks").Error)
	require.Greater(t, partial.ProcessedRows, int64(0))
	require.Less(t, partial.ProcessedRows, partial.ExpectedRows)
	require.NoError(t, capture.DB.Model(&model.TeamTask{}).Where("id = ?", "bulk-00000").Updates(map[string]any{"state": "failed", "result_json": "new live body after cut", "version": 99}).Error)
	require.NoError(t, capture.DB.Create(&model.TeamTask{ID: "aaa-new-before-cursor", RunID: "run-a", TaskKey: "new-before", PlanVersion: 1, Version: 1, State: "running"}).Error)
	service = TeamProjectFactPageService{DB: capture.DB, Now: capture.Now}
	for call := 0; call < 1000; call++ {
		if call%17 == 0 {
			require.NoError(t, capture.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Update("next_action", fmt.Sprintf("live-%d", call)).Error)
		}
		a, err = service.Advance(ctx, 1, p.ID, a.ID, 73)
		require.NoError(t, err)
		if a.State == "ready" {
			break
		}
	}
	require.Equal(t, "ready", a.State)
	b = teamFactPagesFinish(t, service, p, b.ID, 211)
	assert.Equal(t, a.SourceDigest, b.SourceDigest, "business digest must not depend on page/capture identity or concurrent live writes")
	assert.Equal(t, a.DataVersion, b.DataVersion)
	assert.NotEqual(t, a.ResultPageRoot, b.ResultPageRoot, "transport page root separately records actual pages")
	var source model.TeamProjectFactCaptureSource
	require.NoError(t, capture.DB.First(&source, "capture_id = ? AND source_kind = ?", a.ID, "tasks").Error)
	assert.EqualValues(t, 9003, source.ExpectedRows)
	assert.Equal(t, source.ExpectedRows, source.ProcessedRows)
	var pages []model.TeamProjectFactPage
	require.NoError(t, capture.DB.Where("capture_id = ? AND page_kind = ?", a.ID, "tasks").Order("page_no").Find(&pages).Error)
	seen := map[string]bool{}
	for _, page := range pages {
		payload, e := teamFactPageDecode(page)
		require.NoError(t, e)
		assert.LessOrEqual(t, len(page.PayloadJSON), teamFactPageJSONLimit)
		for _, entry := range payload.Entries {
			require.False(t, seen[entry.ID])
			seen[entry.ID] = true
		}
	}
	assert.Len(t, seen, 9003)
	assert.False(t, seen["aaa-new-before-cursor"])
	// The staged original and source checkpoint are reused on idempotent B1.
	again, err := capture.Capture(ctx, 1, p.ID, "pages-small")
	require.NoError(t, err)
	assert.Equal(t, a.ID, again.ID)
	assert.Equal(t, a.CopyAttempt, again.CopyAttempt)
	_, err = service.ReadPage(ctx, 2, p.ID, a.ID, "tasks", 0)
	require.ErrorIs(t, err, model.ErrTeamNotFound)
	require.NoError(t, capture.DB.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ?", p.RepositoryBindingID).Update("state", "revoked").Error)
	_, err = service.ReadPage(ctx, 1, p.ID, a.ID, "tasks", 0)
	require.ErrorContains(t, err, "authorization_changed")
}

func TestTeamProjectFactPagesCASRollbackAndResume(t *testing.T) {
	capture, p := teamFactCaptureFixture(t)
	ctx := context.Background()
	row, err := capture.Capture(ctx, 1, p.ID, "page-cas")
	require.NoError(t, err)
	s := TeamProjectFactPageService{DB: capture.DB, Now: capture.Now}
	injected := false
	callback := "test:r483-page-source-cas"
	require.NoError(t, capture.DB.Callback().Update().After("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table != "team_project_fact_capture_sources" {
			return
		}
		updates, ok := tx.Statement.Dest.(map[string]any)
		if !ok {
			return
		}
		if _, ok = updates["processed_rows"]; ok && !injected {
			injected = true
			tx.RowsAffected = 0
		}
	}))
	t.Cleanup(func() { _ = capture.DB.Callback().Update().Remove(callback) })
	_, err = s.Advance(ctx, 1, p.ID, row.ID, 10)
	require.ErrorContains(t, err, "source_cas")
	require.True(t, injected)
	var count int64
	require.NoError(t, capture.DB.Model(&model.TeamProjectFactPage{}).Where("capture_id = ?", row.ID).Count(&count).Error)
	assert.Zero(t, count)
	var source model.TeamProjectFactCaptureSource
	require.NoError(t, capture.DB.First(&source, "capture_id = ? AND source_kind = ?", row.ID, "projects").Error)
	assert.Zero(t, source.ProcessedRows)
	assert.Zero(t, source.PageCount)
	assert.Empty(t, source.LastTextID)
	require.NoError(t, capture.DB.First(&row, "id = ?", row.ID).Error)
	assert.Contains(t, string(row.FailureHistoryJSON), "team_fact_page_source_cas")
	assert.Equal(t, "staged", row.State)
	require.NoError(t, capture.DB.Callback().Update().Remove(callback))
	s = TeamProjectFactPageService{DB: capture.DB, Now: func() time.Time { return time.Unix(row.NextRetryAt+1, 0) }}
	done := teamFactPagesFinish(t, s, p, row.ID, 3)
	assert.Equal(t, "ready", done.State)
	assert.Contains(t, string(done.FailureHistoryJSON), "team_fact_page_source_cas")
}

func TestTeamProjectFactPagesCanonicalNullAndTransportNoise(t *testing.T) {
	capture, p := teamFactCaptureFixture(t)
	ctx := context.Background()
	content := model.TeamDocument("stable source")
	require.NoError(t, capture.DB.Create(&model.TeamProjectDocumentVersion{ID: "canonical-document", OwnerKey: p.OwnerKey, ProjectID: p.ID, DocumentID: "canonical-doc", Revision: 1, SourceKind: "authenticated_document_upload", Content: &content, ContentSHA256: TeamBytesDigest([]byte(content)), Bytes: int64(len(content)), ReceivedAt: 10, Availability: "received"}).Error)
	require.NoError(t, capture.DB.Create(&model.TeamExpertEscalation{ID: "canonical-expert", OwnerKey: p.OwnerKey, ProjectID: p.ID, RunID: "run-a", SourceTaskID: "task-a", State: "claimed", Version: 1}).Error)
	require.NoError(t, capture.DB.Create(&model.TeamTaskResultReviewEpisode{ID: "canonical-review", EpisodeKey: "canonical-review", OwnerKey: p.OwnerKey, ProjectID: p.ID, RunID: "run-a", TaskID: "task-a", State: "pending", Revision: 1}).Error)
	require.NoError(t, capture.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Updates(map[string]any{"waiting_reason": nil, "active_duration_ms": nil, "specification": nil}).Error)
	first, err := capture.Capture(ctx, 1, p.ID, "canonical-first")
	require.NoError(t, err)
	s := TeamProjectFactPageService{DB: capture.DB, Now: capture.Now}
	first = teamFactPagesFinish(t, s, p, first.ID, 9)
	require.NoError(t, capture.DB.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ?", p.RepositoryBindingID).Updates(map[string]any{"state": "authorized", "verified_commit": strings.Repeat("a", 40), "verified_at": 999, "git_object_format": "sha256"}).Error)
	require.NoError(t, capture.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Updates(map[string]any{"updated_at": 900, "result_review_due_at": 999}).Error)
	require.NoError(t, capture.DB.Model(&model.TeamExpertEscalation{}).Where("id = ?", "canonical-expert").Updates(map[string]any{"version": 90, "updated_at": 900}).Error)
	require.NoError(t, capture.DB.Model(&model.TeamTaskResultReviewEpisode{}).Where("id = ?", "canonical-review").Updates(map[string]any{"revision": 90, "updated_at": 900}).Error)
	require.NoError(t, capture.DB.Model(&model.TeamProjectDocumentVersion{}).Where("id = ?", "canonical-document").Updates(map[string]any{"archive_git_commit": strings.Repeat("b", 40), "data_version": "transport-version", "object_ref": strings.Repeat("c", 48)}).Error)
	noise, err := capture.Capture(ctx, 1, p.ID, "canonical-noise")
	require.NoError(t, err)
	noise = teamFactPagesFinish(t, s, p, noise.ID, 1)
	assert.Equal(t, first.SourceDigest, noise.SourceDigest)
	require.NoError(t, capture.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Updates(map[string]any{"waiting_reason": "", "active_duration_ms": 0, "specification": ""}).Error)
	empty, err := capture.Capture(ctx, 1, p.ID, "canonical-empty")
	require.NoError(t, err)
	empty = teamFactPagesFinish(t, s, p, empty.ID, 11)
	assert.NotEqual(t, first.SourceDigest, empty.SourceDigest)
	nullEntry := teamFactPagesTaskEntry(t, s, p, first.ID, "task-a")
	emptyEntry := teamFactPagesTaskEntry(t, s, p, empty.ID, "task-a")
	for _, name := range []string{"waiting_reason", "active_duration_ms", "specification"} {
		for _, field := range nullEntry.Fields {
			if field.Column == name {
				assert.True(t, field.Null)
			}
		}
		for _, field := range emptyEntry.Fields {
			if field.Column == name {
				assert.False(t, field.Null)
			}
		}
	}
	require.NoError(t, capture.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Update("version", 2).Error)
	real, err := capture.Capture(ctx, 1, p.ID, "canonical-real-version")
	require.NoError(t, err)
	real = teamFactPagesFinish(t, s, p, real.ID, 11)
	assert.NotEqual(t, empty.SourceDigest, real.SourceDigest, "Task.Version remains a real source fact")
	for _, value := range []any{int64(0), int(0), []byte("0"), "0"} {
		number, e := teamFactPageInteger(value)
		require.NoError(t, e)
		assert.Zero(t, number)
	}
}

func TestTeamProjectFactPagesMissingSourceAndCapacityDoNotAdvance(t *testing.T) {
	t.Run("missing-checkpoint", func(t *testing.T) {
		capture, p := teamFactCaptureFixture(t)
		ctx := context.Background()
		row, err := capture.Capture(ctx, 1, p.ID, "missing-source")
		require.NoError(t, err)
		// Move only synthetic metadata to an unrelated capture identity instead
		// of deleting any row. The declared source set must not become ready.
		require.NoError(t, capture.DB.Model(&model.TeamProjectFactCaptureSource{}).Where("capture_id = ? AND source_kind = ?", row.ID, "gaps").Update("capture_id", "synthetic-moved-checkpoint").Error)
		s := TeamProjectFactPageService{DB: capture.DB, Now: capture.Now}
		_, err = s.Advance(ctx, 1, p.ID, row.ID, 10)
		require.ErrorContains(t, err, "source_set_incomplete")
		require.NoError(t, capture.DB.First(&row, "id = ?", row.ID).Error)
		assert.Equal(t, "staged", row.State)
		assert.Empty(t, row.SourceDigest)
		assert.Zero(t, row.ResultPageCount)
	})
	t.Run("bounded-original", func(t *testing.T) {
		capture, p := teamFactCaptureFixture(t)
		ctx := context.Background()
		large := strings.Repeat("x", int(teamFactPageCellLimit)+1)
		require.NoError(t, capture.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Update("result_json", large).Error)
		row, err := capture.Capture(ctx, 1, p.ID, "large-original")
		require.NoError(t, err)
		s := TeamProjectFactPageService{DB: capture.DB, Now: capture.Now}
		for call := 0; call < 4; call++ {
			_, err = s.Advance(ctx, 1, p.ID, row.ID, 10)
			require.NoError(t, err)
		}
		_, err = s.Advance(ctx, 1, p.ID, row.ID, 10)
		require.ErrorContains(t, err, "original_cell_capacity")
		var source model.TeamProjectFactCaptureSource
		require.NoError(t, capture.DB.First(&source, "capture_id = ? AND source_kind = ?", row.ID, "tasks").Error)
		assert.Zero(t, source.ProcessedRows)
		assert.Zero(t, source.PageCount)
		assert.Empty(t, source.LastTextID)
		var detail TeamProjectFactSourceFailureDetail
		require.NoError(t, common.Unmarshal([]byte(source.FailureDetailJSON), &detail))
		assert.Equal(t, "team-project-fact-source-failure/v1", detail.Schema)
		assert.Equal(t, row.ID, detail.CaptureID)
		assert.Equal(t, "tasks", detail.SourceKind)
		assert.Equal(t, "task-a", detail.SourceID)
		assert.Equal(t, "result_json", detail.Column)
		assert.EqualValues(t, len(large), detail.MeasuredBytes)
		assert.Equal(t, teamFactPageCellLimit, detail.CellLimit)
		assert.Equal(t, "measured_bytes>cell_limit", detail.Condition)
		assert.Equal(t, "not_computed_length_gate", detail.OriginalSHA256State)
		assert.Equal(t, TeamProjectFactCanonicalSchema, detail.CanonicalPolicy)
		assert.Equal(t, source.Revision, detail.SourceRevision)
		assert.Equal(t, source.ProcessedRows, detail.ProcessedRows)
		assert.Equal(t, source.ExpectedRows, detail.ExpectedRows)
		assert.Equal(t, source.LastTextID, detail.LastTextID)
		require.NoError(t, capture.DB.First(&row, "id = ?", row.ID).Error)
		assert.Equal(t, "staged", row.State)
		assert.Empty(t, row.SourceDigest)
		assert.Contains(t, string(row.FailureHistoryJSON), "original_cell_capacity")
		assert.Contains(t, string(row.FailureHistoryJSON), `"source_id":"task-a"`)
		assert.Contains(t, string(row.FailureHistoryJSON), `"column":"result_json"`)
		var counts map[string]int64
		require.NoError(t, common.Unmarshal([]byte(row.SourceCountsJSON), &counts))
		assert.EqualValues(t, 2, counts["tasks"])
	})
}
