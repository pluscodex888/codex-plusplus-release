package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func teamFactCurrentReady(t *testing.T, s TeamProjectFactCaptureService, p model.TeamProject, row *model.TeamProjectFactCapture) *model.TeamProjectFactCapture {
	t.Helper()
	pages := TeamProjectFactPageService{DB: s.DB, Now: s.Now}
	for i := 0; i < 64 && row.State != "ready"; i++ {
		var err error
		row, err = pages.Advance(context.Background(), p.UserID, p.ID, row.ID, 64)
		require.NoError(t, err)
	}
	require.Equal(t, "ready", row.State)
	return row
}

func teamFactCurrentRowCount(t *testing.T, s TeamProjectFactCaptureService) int64 {
	t.Helper()
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamProjectFactCapture{}).Count(&count).Error)
	return count
}

func TestTeamProjectFactCurrentReusesCanonicalCutAndDetectsExactChanges(t *testing.T) {
	s, p := teamFactCaptureFixture(t)
	ctx := context.Background()
	force := TeamProjectFactCurrentOptions{ForceCheck: true}
	first, err := s.EnsureCurrent(ctx, 1, p.ID)
	require.NoError(t, err)
	require.False(t, first.Reused)
	ready := teamFactCurrentReady(t, s, p, first.Capture)
	var pagesBefore int64
	require.NoError(t, s.DB.Model(&model.TeamProjectFactPage{}).Count(&pagesBefore).Error)
	for i := 0; i < 3; i++ {
		same, e := s.EnsureCurrent(ctx, 1, p.ID, force)
		require.NoError(t, e)
		require.True(t, same.Reused)
		require.Equal(t, ready.ID, same.Capture.ID)
		require.Equal(t, "unchanged", same.CheckCode)
	}
	require.NoError(t, s.DB.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ?", p.RepositoryBindingID).Updates(map[string]any{"state": "authorized", "verified_at": 99999, "verified_commit": "transport-only"}).Error)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Updates(map[string]any{"updated_at": 99999, "result_review_due_at": 88888}).Error)
	same, err := s.EnsureCurrent(ctx, 1, p.ID, force)
	require.NoError(t, err)
	require.True(t, same.Reused)
	require.Equal(t, ready.DataVersion, same.Capture.DataVersion)
	require.EqualValues(t, 1, teamFactCurrentRowCount(t, s))
	var pagesAfter int64
	require.NoError(t, s.DB.Model(&model.TeamProjectFactPage{}).Count(&pagesAfter).Error)
	require.Equal(t, pagesBefore, pagesAfter)
	for _, body := range []any{nil, model.TeamDocument(""), model.TeamDocument(" {\"x\":1} "), model.TeamDocument(" {\"X\":1} "), model.TeamDocument(" {\"X\":1}  ")} {
		require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Update("result_json", body).Error)
		next, e := s.EnsureCurrent(ctx, 1, p.ID, force)
		require.NoError(t, e)
		require.False(t, next.Reused)
		require.Equal(t, ready.ID, next.Capture.PredecessorCaptureID)
		ready = teamFactCurrentReady(t, s, p, next.Capture)
	}
	// Scope is derived from current live runs, including orphan originals in
	// a run that was not present in the previous staged set.
	require.NoError(t, s.DB.Create(&model.TeamRun{ID: "new-current-run", OwnerKey: p.OwnerKey, ProjectID: p.ID, UserID: p.UserID, AnswerUserID: p.AnswerUserID, TeamID: p.TeamID}).Error)
	require.NoError(t, s.DB.Create(&model.TeamToolOperation{ID: "new-current-orphan", RunID: "new-current-run", TaskID: "not-present", OperationKey: "current-orphan", ResultJSON: "{}"}).Error)
	added, err := s.EnsureCurrent(ctx, 1, p.ID, force)
	require.NoError(t, err)
	require.False(t, added.Reused)
	counts := map[string]int64{}
	require.NoError(t, common.Unmarshal([]byte(added.Capture.SourceCountsJSON), &counts))
	require.EqualValues(t, 2, counts["runs"])
	require.EqualValues(t, 1, counts["tool_operations"])
	ready = teamFactCurrentReady(t, s, p, added.Capture)
	// This is isolated fixture mutation modeling a real business-source removal.
	require.NoError(t, s.DB.Delete(&model.TeamToolOperation{}, "id = ?", "new-current-orphan").Error)
	removed, err := s.EnsureCurrent(ctx, 1, p.ID, force)
	require.NoError(t, err)
	require.False(t, removed.Reused)
	require.Equal(t, ready.ID, removed.Capture.PredecessorCaptureID)
}

func TestTeamProjectFactCurrentKeepsCutOnComparisonFailureAndNewAuthorization(t *testing.T) {
	s, p := teamFactCaptureFixture(t)
	ctx := context.Background()
	force := TeamProjectFactCurrentOptions{ForceCheck: true}
	first, err := s.EnsureCurrent(ctx, 1, p.ID)
	require.NoError(t, err)
	ready := teamFactCurrentReady(t, s, p, first.Capture)
	callback := "test:current-compare-failure"
	injected := false
	require.NoError(t, s.DB.Callback().Row().Before("gorm:row").Register(callback, func(tx *gorm.DB) {
		if strings.HasPrefix(tx.Statement.SQL.String(), "SELECT EXISTS") {
			injected = true
			tx.AddError(errors.New("synthetic compare failure"))
		}
	}))
	_, err = s.EnsureCurrent(ctx, 1, p.ID, force)
	require.Error(t, err)
	require.True(t, injected)
	require.NoError(t, s.DB.Callback().Row().Remove(callback))
	require.EqualValues(t, 1, teamFactCurrentRowCount(t, s))
	var head model.TeamProjectFactCaptureHead
	require.NoError(t, s.DB.First(&head, "project_id = ?", p.ID).Error)
	require.Equal(t, ready.ID, head.ActiveCaptureID)
	require.Greater(t, head.NextCheckAt, s.now())
	require.NotEmpty(t, head.FailureHistoryJSON)
	deferred, err := s.EnsureCurrent(ctx, 1, p.ID)
	require.NoError(t, err)
	require.Equal(t, "not_due", deferred.CheckCode)
	require.Equal(t, ready.ID, deferred.Capture.ID)
	require.NoError(t, s.DB.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ?", p.RepositoryBindingID).Updates(map[string]any{"revision": 7, "state": "authorized", "authorization_ref": "new-explicit-server-authorization"}).Error)
	authorized, err := s.EnsureCurrent(ctx, 1, p.ID)
	require.NoError(t, err)
	require.False(t, authorized.Reused)
	require.Equal(t, "authorized_binding_successor", authorized.CheckCode)
	require.EqualValues(t, 7, authorized.Capture.BindingRevision)
	var old model.TeamProjectFactCapture
	require.NoError(t, s.DB.First(&old, "id = ?", ready.ID).Error)
	require.Equal(t, "ready", old.State, "past completion stays historical")
	require.Equal(t, authorized.Capture.ID, old.SupersededByCaptureID)
	require.Contains(t, string(old.SupersessionJSON), "archive_predecessor_required")
	require.NoError(t, s.DB.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ?", p.RepositoryBindingID).Update("state", "revoked").Error)
	_, err = s.EnsureCurrent(ctx, 1, p.ID, force)
	require.ErrorContains(t, err, "authorization_changed")
	require.EqualValues(t, 2, teamFactCurrentRowCount(t, s))
	_, err = s.EnsureCurrent(ctx, 2, p.ID, force)
	require.ErrorIs(t, err, model.ErrTeamNotFound)
}

func TestTeamProjectFactCurrentSlotAndUnknownCommitDoNotDuplicate(t *testing.T) {
	s, p := teamFactCaptureFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	s.copyTransaction = func(db *gorm.DB, options *sql.TxOptions, work func(*gorm.DB) error) error {
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		if err := db.Transaction(work, options); err != nil {
			return err
		}
		return errors.New("synthetic lost commit acknowledgement")
	}
	type outcome struct {
		result *TeamProjectFactCurrentResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() { r, e := s.EnsureCurrent(ctx, 1, p.ID); done <- outcome{r, e} }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	second := s
	second.copyTransaction = nil
	_, err := second.EnsureCurrent(ctx, 1, p.ID, TeamProjectFactCurrentOptions{ForceCheck: true})
	require.ErrorContains(t, err, "current_busy")
	close(release)
	var first outcome
	select {
	case first = <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.NoError(t, first.err)
	require.Equal(t, "commit_reconciled", first.result.CheckCode)
	require.False(t, first.result.Reused)
	same, err := second.EnsureCurrent(ctx, 1, p.ID)
	require.NoError(t, err)
	require.Equal(t, first.result.Capture.ID, same.Capture.ID)
	require.EqualValues(t, 1, teamFactCurrentRowCount(t, s))
}

func TestTeamProjectFactCurrentSupersedesOnlyProvenCellRepair(t *testing.T) {
	s, p := teamFactCaptureFixture(t)
	ctx := context.Background()
	force := TeamProjectFactCurrentOptions{ForceCheck: true}
	oversized := model.TeamDocument(strings.Repeat("x", int(teamFactPageCellLimit)+1))
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Update("result_json", oversized).Error)
	first, err := s.EnsureCurrent(ctx, 1, p.ID)
	require.NoError(t, err)
	pages := TeamProjectFactPageService{DB: s.DB, Now: s.Now}
	cut := first.Capture
	for i := 0; i < 32; i++ {
		cut, err = pages.Advance(ctx, 1, p.ID, first.Capture.ID, 64)
		if err != nil {
			break
		}
	}
	require.ErrorContains(t, err, "original_cell_capacity")
	cut = &model.TeamProjectFactCapture{}
	require.NoError(t, s.DB.First(cut, "id = ?", first.Capture.ID).Error)
	failureHistory := cut.FailureHistoryJSON
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-b").Update("next_action", "unrelated fact").Error)
	unchanged, err := s.EnsureCurrent(ctx, 1, p.ID, force)
	require.NoError(t, err)
	require.True(t, unchanged.Reused)
	require.Equal(t, "source_repair_not_observed", unchanged.CheckCode)
	require.False(t, unchanged.CanAdvancePages)
	require.Equal(t, "source_repair_required", unchanged.ResumeState)
	require.EqualValues(t, 1, teamFactCurrentRowCount(t, s))
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Update("result_json", model.TeamDocument("{\"bounded\":true}")).Error)
	next, err := s.EnsureCurrent(ctx, 1, p.ID, force)
	require.NoError(t, err)
	require.False(t, next.Reused)
	require.Equal(t, "source_repaired_successor", next.CheckCode)
	require.Equal(t, cut.ID, next.Capture.PredecessorCaptureID)
	var preserved model.TeamProjectFactCapture
	require.NoError(t, s.DB.First(&preserved, "id = ?", cut.ID).Error)
	require.Equal(t, "superseded", preserved.State)
	require.Equal(t, failureHistory, preserved.FailureHistoryJSON)
	require.Equal(t, next.Capture.ID, preserved.SupersededByCaptureID)
	var bytes int64
	require.NoError(t, s.DB.Raw("SELECT LENGTH(CAST(result_json AS BLOB)) FROM team_capture_tasks WHERE capture_id = ? AND id = ?", cut.ID, "task-a").Scan(&bytes).Error)
	require.Equal(t, teamFactPageCellLimit+1, bytes)
	same, err := s.EnsureCurrent(ctx, 1, p.ID, force)
	require.NoError(t, err)
	require.Equal(t, next.Capture.ID, same.Capture.ID)
	require.EqualValues(t, 2, teamFactCurrentRowCount(t, s))
	teamFactCurrentReady(t, s, p, next.Capture)
}

func TestTeamProjectFactCurrentSuppressesUnchangedCopyBudget(t *testing.T) {
	for _, dimension := range []string{"rows", "bytes"} {
		t.Run(dimension, func(t *testing.T) {
			s, p := teamFactCaptureFixture(t)
			ctx := context.Background()
			clock := s.now()
			s.Now = func() time.Time { return time.Unix(clock, 0) }
			if dimension == "rows" {
				var total int64
				for _, spec := range model.TeamProjectFactSourceSpecs() {
					from, args, err := teamFactCurrentSourceSelection(s.DB, spec, p)
					require.NoError(t, err)
					var count int64
					require.NoError(t, s.DB.Raw("SELECT COUNT(*)"+from, args...).Scan(&count).Error)
					total += count
				}
				s.MaxRows = total - 1
			} else {
				s.MaxBytes = 1
			}
			var copies int
			callback := "test:current-budget-inserts"
			require.NoError(t, s.DB.Callback().Raw().Before("gorm:raw").Register(callback, func(tx *gorm.DB) {
				query := tx.Statement.SQL.String()
				if strings.HasPrefix(query, "INSERT INTO") && strings.Contains(query, "team_capture_") {
					copies++
				}
			}))
			t.Cleanup(func() { _ = s.DB.Callback().Raw().Remove(callback) })
			_, err := s.EnsureCurrent(ctx, p.UserID, p.ID)
			require.ErrorContains(t, err, dimension+"_budget_exceeded")
			require.Zero(t, teamFactCurrentRowCount(t, s), "failed initial cut was rolled back")
			var head model.TeamProjectFactCaptureHead
			require.NoError(t, s.DB.First(&head, "project_id = ?", p.ID).Error)
			require.True(t, teamFactIsCopyBudgetCode(head.CopyFailureCode))
			require.NotEmpty(t, head.CopyFailurePolicy)
			history := head.FailureHistoryJSON
			copies = 0
			clock += 3601 // Eligibility is not proof of repaired capacity.
			for i := 0; i < 3; i++ {
				if i == 1 {
					s.CopyTimeout = time.Minute // Timeout is not capacity repair.
				}
				result, e := s.EnsureCurrent(ctx, p.UserID, p.ID, TeamProjectFactCurrentOptions{ForceCheck: true})
				require.NoError(t, e)
				require.Nil(t, result.Capture)
				require.Equal(t, "copy_budget_unresolved", result.CheckCode)
				require.Equal(t, "copy_budget_blocked", result.ResumeState)
				require.False(t, result.CanAdvancePages)
			}
			require.Zero(t, copies, "unchanged budgets must not repeat INSERT SELECT")
			require.NoError(t, s.DB.First(&head, "project_id = ?", p.ID).Error)
			require.Equal(t, history, head.FailureHistoryJSON, "observations do not append duplicate failures")
			if dimension == "rows" {
				// Isolated fixture models a real removed source, not evidence cleanup.
				require.NoError(t, s.DB.Delete(&model.TeamTask{}, "id = ?", "task-b").Error)
			} else {
				s.MaxBytes = 0 // Explicit resource policy change, not a retry clock.
			}
			recovered, err := s.EnsureCurrent(ctx, p.UserID, p.ID, TeamProjectFactCurrentOptions{ForceCheck: true})
			require.NoError(t, err)
			require.False(t, recovered.Reused)
			require.True(t, recovered.CanAdvancePages)
			require.Greater(t, copies, 0)
			require.EqualValues(t, 1, teamFactCurrentRowCount(t, s))
			require.NoError(t, s.DB.First(&head, "project_id = ?", p.ID).Error)
			require.Empty(t, head.CopyFailureCode)
			require.Equal(t, history, head.FailureHistoryJSON)
		})
	}
}

func TestTeamProjectFactCurrentResumeRequiresControlledRepair(t *testing.T) {
	for _, code := range []string{"team_fact_page_original_cell_capacity", "team_fact_page_original_row_capacity", "team_fact_page_boolean_type_invalid", "team_fact_page_integer_type_invalid", "team_fact_page_string_type_invalid", "team_fact_page_payload_capacity", "team_fact_page_source_key_invalid", "unknown_driver_failure"} {
		t.Run(code, func(t *testing.T) {
			result := &TeamProjectFactCurrentResult{Capture: &model.TeamProjectFactCapture{State: "staged", FailureCode: code, NextRetryAt: 1}}
			teamFactCurrentResume(result, 9999999)
			require.False(t, result.CanAdvancePages)
			require.Contains(t, []string{"source_repair_required", "failure_review_required"}, result.ResumeState)
		})
	}
}
