package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func executionIndexFixture(t *testing.T) (TeamProjectArchiveService, TeamProjectFactCaptureService, model.TeamProject) {
	t.Helper()
	s, p := teamFactCaptureFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamProjectExecutionIndex{}, &model.TeamProjectExecutionIndexPage{}, &model.TeamProjectExecutionIndexFailure{}))
	return TeamProjectArchiveService{DB: s.DB, Now: s.Now}, s, p
}

func TestTeamExecutionIndexRestartsFromCommittedPagesAndPreservesVersion(t *testing.T) {
	s, capture, p := executionIndexFixture(t)
	ctx := context.Background()
	for i := 0; i < 130; i++ {
		id := fmt.Sprintf("index-task-%03d", i)
		require.NoError(t, s.DB.Create(&model.TeamTask{ID: id, RunID: "run-a", TaskKey: id, PlanVersion: 1, State: "completed", ResultJSON: ` {"result":"original"} `, UpdatedAt: 100}).Error)
	}
	cut, err := capture.Capture(ctx, p.UserID, p.ID, "index-restart")
	require.NoError(t, err)
	first, err := s.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.ID, "worker-1")
	require.NoError(t, err)
	require.EqualValues(t, 1, first.PageCount)
	require.EqualValues(t, 128, first.DescriptorCount)
	// A new process reads its authoritative cursor from the database. Live
	// changes after the cut neither create another index nor alter originals.
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ?", "run-a").Update("result_json", model.TeamDocument(`{"result":"later"}`)).Error)
	var afterLiveChange model.TeamTask
	require.NoError(t, s.DB.First(&afterLiveChange, "id = ?", "index-task-000").Error)
	var final *model.TeamProjectExecutionIndex
	for n := 0; n < 15; n++ {
		restarted := TeamProjectArchiveService{DB: s.DB, Now: s.Now}
		final, err = restarted.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.ID, fmt.Sprintf("restart-%d", n))
		require.NoError(t, err)
		if final.State == "indexed" {
			break
		}
	}
	require.Equal(t, "indexed", final.State)
	require.EqualValues(t, 132, final.ScannedCount, "pending source tasks are counted without inventing evidence")
	require.EqualValues(t, 130, final.DescriptorCount)
	require.Zero(t, final.CoverageGapCount)
	require.Greater(t, final.PageCount, int64(8))
	seen := map[string]bool{}
	for no := int64(1); no <= final.PageCount; no++ {
		page, e := s.ReadExecutionIndexPage(ctx, p.UserID, p.ID, cut.ID, no)
		require.NoError(t, e)
		for _, d := range page.Descriptors {
			require.False(t, seen[d.SourceID])
			seen[d.SourceID] = true
			raw, e := ReadTeamProjectExecutionEvidence(ctx, s.DB, p, d)
			require.NoError(t, e)
			require.Equal(t, ` {"result":"original"} `, string(raw))
		}
	}
	require.Len(t, seen, 130)
	again, err := s.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.ID, "already-finished")
	require.NoError(t, err)
	require.Equal(t, final, again)
	var task model.TeamTask
	require.NoError(t, s.DB.First(&task, "id = ?", "index-task-000").Error)
	require.Equal(t, afterLiveChange.UpdatedAt, task.UpdatedAt, "maintenance must not refresh task progress")
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamProjectExecutionIndex{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	_, err = s.ReadExecutionIndexPage(ctx, 2, p.ID, cut.ID, 1)
	require.ErrorIs(t, err, model.ErrTeamNotFound)
}

func TestTeamExecutionIndexRollbackAndUnknownCommitKeepExactCursor(t *testing.T) {
	for _, mode := range []string{"rollback", "unknown_commit"} {
		t.Run(mode, func(t *testing.T) {
			s, capture, p := executionIndexFixture(t)
			ctx := context.Background()
			cut, err := capture.Capture(ctx, p.UserID, p.ID, "index-transaction")
			require.NoError(t, err)
			injected := false
			s.executionIndexTransaction = func(db *gorm.DB, work func(*gorm.DB) error) error {
				injected = true
				if mode == "rollback" {
					return db.Transaction(func(tx *gorm.DB) error {
						if e := work(tx); e != nil {
							return e
						}
						return errors.New("injected transaction rollback")
					})
				}
				if e := db.Transaction(work); e != nil {
					return e
				}
				return errors.New("injected lost commit acknowledgement")
			}
			row, err := s.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.ID, "original-worker")
			require.True(t, injected)
			var pages, failures int64
			require.NoError(t, s.DB.Model(&model.TeamProjectExecutionIndexPage{}).Count(&pages).Error)
			require.NoError(t, s.DB.Model(&model.TeamProjectExecutionIndexFailure{}).Count(&failures).Error)
			if mode == "unknown_commit" {
				require.NoError(t, err)
				require.EqualValues(t, 1, row.PageCount)
				require.EqualValues(t, 1, pages)
				require.Zero(t, failures)
			} else {
				require.ErrorContains(t, err, "injected transaction rollback")
				require.Zero(t, pages)
				require.EqualValues(t, 1, failures)
				var failed model.TeamProjectExecutionIndex
				require.NoError(t, s.DB.First(&failed, "capture_id = ?", cut.ID).Error)
				require.Empty(t, failed.NextCursor)
				require.Zero(t, failed.PageCount)
				_, err = s.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.ID, "too-early")
				require.ErrorContains(t, err, "not_due")
				s.Now = func() time.Time { return time.Unix(failed.NextRetryAt+1, 0) }
				s.executionIndexTransaction = nil
				row, err = s.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.ID, "resume-same-page")
				require.NoError(t, err)
				require.EqualValues(t, 1, row.PageCount)
				require.EqualValues(t, 1, row.FailureCount)
			}
			page, err := s.ReadExecutionIndexPage(ctx, p.UserID, p.ID, cut.ID, 1)
			require.NoError(t, err)
			require.Equal(t, "task_result", page.SourceKind)
		})
	}
}

func TestTeamExecutionIndexDeterministicFailureNeedsRelevantRepair(t *testing.T) {
	s, capture, p := executionIndexFixture(t)
	ctx := context.Background()
	cut, err := capture.Capture(ctx, p.UserID, p.ID, "index-repair")
	require.NoError(t, err)
	s.executionIndexTransaction = func(db *gorm.DB, work func(*gorm.DB) error) error {
		return errors.New("team_execution_index_test_invalid")
	}
	_, err = s.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.ID, "first")
	require.ErrorContains(t, err, "test_invalid")
	var failed model.TeamProjectExecutionIndex
	require.NoError(t, s.DB.First(&failed, "capture_id = ?", cut.ID).Error)
	require.Equal(t, "needs_review", failed.State)
	s.executionIndexTransaction = nil
	s.Now = func() time.Time { return time.Unix(failed.UpdatedAt+86400, 0) }
	_, err = s.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.ID, "day-later")
	require.ErrorContains(t, err, "repair_required")
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamProjectExecutionIndexFailure{}).Count(&count).Error)
	require.EqualValues(t, 1, count, "wall clock does not generate another failed attempt")
	// Models a narrowly revised and validated consumer implementation, not a
	// global release version or a changed timestamp. No source page is erased.
	s.executionIndexReaderRevision = "validated-test-reader-fix"
	resumed, err := s.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.ID, "fixed-consumer")
	require.NoError(t, err)
	require.Equal(t, cut.ID, resumed.CaptureID)
	require.EqualValues(t, 1, resumed.PageCount)
	require.EqualValues(t, 1, resumed.FailureCount)
	require.NoError(t, s.DB.Model(&model.TeamProjectExecutionIndexFailure{}).Count(&count).Error)
	require.EqualValues(t, 1, count, "recovery does not delete failure originals")
}

func TestTeamExecutionIndexRepeatedUnknownFailureStopsAtSamePage(t *testing.T) {
	s, capture, p := executionIndexFixture(t)
	ctx := context.Background()
	cut, err := capture.Capture(ctx, p.UserID, p.ID, "index-repeat-failure")
	require.NoError(t, err)
	// Driver messages may contain original SQL values. Only safe error class
	// enters the durable ledger; unknown faults must not retry forever.
	s.executionIndexTransaction = func(db *gorm.DB, work func(*gorm.DB) error) error {
		return errors.New("synthetic storage failure password=do-not-persist")
	}
	var head model.TeamProjectExecutionIndex
	for attempt := 1; attempt <= 3; attempt++ {
		_, err = s.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.ID, "retry-worker")
		require.ErrorContains(t, err, "synthetic storage failure")
		require.NoError(t, s.DB.First(&head, "capture_id = ?", cut.ID).Error)
		require.EqualValues(t, attempt, head.ConsecutiveFailures)
		require.Zero(t, head.PageCount)
		require.Empty(t, head.NextCursor)
		if attempt < 3 {
			require.Equal(t, "retry_pending", head.State)
		}
		next := head.NextRetryAt + 1
		s.Now = func() time.Time { return time.Unix(next, 0) }
	}
	require.Equal(t, "needs_review", head.State)
	require.Equal(t, "team_execution_index_storage_database_error", head.FailureCode)
	s.Now = func() time.Time { return time.Unix(head.UpdatedAt+86400, 0) }
	_, err = s.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.ID, "fourth-same-failure")
	require.ErrorContains(t, err, "repair_required")
	var failures []model.TeamProjectExecutionIndexFailure
	require.NoError(t, s.DB.Find(&failures).Error)
	require.Len(t, failures, 3)
	for _, failure := range failures {
		require.Equal(t, head.FailureCode, failure.Code)
		require.EqualValues(t, 1, failure.PageNo)
	}
}

func TestTeamExecutionIndexRejectsMissingSourceAndTamperedPages(t *testing.T) {
	t.Run("source-row-missing", func(t *testing.T) {
		s, capture, p := executionIndexFixture(t)
		ctx := context.Background()
		cut, err := capture.Capture(ctx, p.UserID, p.ID, "index-missing-source")
		require.NoError(t, err)
		// Fault injection into synthetic staging, never a production repair.
		require.NoError(t, s.DB.Delete(&model.TeamCaptureTask{}, "capture_id = ? AND id = ?", cut.ID, "task-b").Error)
		_, err = s.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.ID, "counter-check")
		require.ErrorContains(t, err, "source_count_mismatch")
		var head model.TeamProjectExecutionIndex
		require.NoError(t, s.DB.First(&head, "capture_id = ?", cut.ID).Error)
		require.Equal(t, "needs_review", head.State)
		require.Zero(t, head.PageCount)
	})
	t.Run("page-integrity", func(t *testing.T) {
		s, capture, p := executionIndexFixture(t)
		ctx := context.Background()
		cut, err := capture.Capture(ctx, p.UserID, p.ID, "index-page-integrity")
		require.NoError(t, err)
		var head *model.TeamProjectExecutionIndex
		for i := 0; i < 12; i++ {
			head, err = s.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.ID, "index-all")
			require.NoError(t, err)
			if head.State == "indexed" {
				break
			}
		}
		require.Equal(t, "indexed", head.State)
		var page model.TeamProjectExecutionIndexPage
		require.NoError(t, s.DB.First(&page, "capture_id = ? AND page_no = ?", cut.ID, 2).Error)
		require.NoError(t, s.DB.Model(&model.TeamProjectExecutionIndexPage{}).Where("capture_id = ? AND page_no = ?", cut.ID, 2).Update("payload_json", model.TeamDocument(`{}`)).Error)
		_, err = s.ReadExecutionIndexPage(ctx, p.UserID, p.ID, cut.ID, 2)
		require.ErrorContains(t, err, "page_integrity")
		require.NoError(t, s.DB.Model(&model.TeamProjectExecutionIndexPage{}).Where("capture_id = ? AND page_no = ?", cut.ID, 2).Update("payload_json", page.PayloadJSON).Error)
		require.NoError(t, s.DB.Model(&model.TeamProjectExecutionIndexPage{}).Where("capture_id = ? AND page_no = ?", cut.ID, 2).Update("input_cursor", "forged").Error)
		_, err = s.ReadExecutionIndexPage(ctx, p.UserID, p.ID, cut.ID, 2)
		require.ErrorContains(t, err, "page_chain_invalid")
		require.NoError(t, s.DB.Delete(&model.TeamProjectExecutionIndexPage{}, "capture_id = ? AND page_no = ?", cut.ID, 2).Error)
		_, err = s.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.ID, "no-false-complete")
		require.ErrorContains(t, err, "page_set_incomplete")
	})
}

func TestTeamExecutionIndexCompetingWorkersAndCommitAuthorization(t *testing.T) {
	t.Run("lease", func(t *testing.T) {
		s, capture, p := executionIndexFixture(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cut, err := capture.Capture(ctx, p.UserID, p.ID, "index-lease")
		require.NoError(t, err)
		entered, release := make(chan struct{}), make(chan struct{})
		s.executionIndexTransaction = func(db *gorm.DB, work func(*gorm.DB) error) error {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
			return db.Transaction(work)
		}
		done := make(chan error, 1)
		go func() { _, e := s.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.ID, "lease-owner"); done <- e }()
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		other := TeamProjectArchiveService{DB: s.DB, Now: s.Now}
		_, secondErr := other.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.ID, "competitor")
		close(release)
		require.ErrorContains(t, secondErr, "busy")
		require.NoError(t, <-done)
		var count int64
		require.NoError(t, s.DB.Model(&model.TeamProjectExecutionIndexPage{}).Count(&count).Error)
		require.EqualValues(t, 1, count)
	})
	t.Run("revoked-before-commit", func(t *testing.T) {
		s, capture, p := executionIndexFixture(t)
		ctx := context.Background()
		cut, err := capture.Capture(ctx, p.UserID, p.ID, "index-revoked")
		require.NoError(t, err)
		s.executionIndexTransaction = func(db *gorm.DB, work func(*gorm.DB) error) error {
			if e := db.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ?", p.RepositoryBindingID).Update("state", "revoked").Error; e != nil {
				return e
			}
			return db.Transaction(work)
		}
		_, err = s.AdvanceExecutionIndex(ctx, p.UserID, p.ID, cut.ID, "revoked-worker")
		require.ErrorContains(t, err, "authorization_changed")
		var count int64
		require.NoError(t, s.DB.Model(&model.TeamProjectExecutionIndexPage{}).Count(&count).Error)
		require.Zero(t, count)
		_, err = s.ReadExecutionIndexPage(ctx, p.UserID, p.ID, cut.ID, 1)
		require.ErrorContains(t, err, "authorization_changed")
	})
}
