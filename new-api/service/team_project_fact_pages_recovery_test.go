package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamProjectFactPagesReconcileCommitOutcome(t *testing.T) {
	t.Run("commit-ack-lost", func(t *testing.T) {
		capture, project := teamFactCaptureFixture(t)
		ctx := context.Background()
		row, err := capture.Capture(ctx, 1, project.ID, "page-commit-ack-lost")
		require.NoError(t, err)
		s := TeamProjectFactPageService{DB: capture.DB, Now: capture.Now}
		transactions := 0
		s.pageTransaction = func(db *gorm.DB, work func(*gorm.DB) error) error {
			transactions++
			if e := db.Transaction(work); e != nil {
				return e
			}
			return errors.New("synthetic page connection lost after commit")
		}
		done := teamFactPagesFinish(t, s, project, row.ID, 10)
		require.NoError(t, VerifyTeamProjectFactReady(ctx, capture.DB, *done))
		assert.Empty(t, done.FailureCode)
		assert.Empty(t, done.FailureHistoryJSON, "confirmed commits must not be rewritten as failed pages")
		assert.EqualValues(t, done.ResultPageCount, transactions, "every committed page is consumed exactly once")
		var count int64
		require.NoError(t, capture.DB.Model(&model.TeamProjectFactPage{}).Where("capture_id = ? AND page_kind = ?", row.ID, "projects").Count(&count).Error)
		assert.EqualValues(t, 1, count)
		s = TeamProjectFactPageService{DB: capture.DB, Now: capture.Now}
		again, err := s.Advance(ctx, 1, project.ID, row.ID, 1)
		require.NoError(t, err)
		assert.Equal(t, done.ResultPageRoot, again.ResultPageRoot)
		assert.Equal(t, done.ResultPageCount, again.ResultPageCount)
		bad := *done
		bad.SourceDigest = "unverified"
		require.ErrorContains(t, VerifyTeamProjectFactReady(ctx, capture.DB, bad), "ready_receipt_invalid")
	})
	t.Run("rolled-back-page", func(t *testing.T) {
		capture, project := teamFactCaptureFixture(t)
		ctx := context.Background()
		row, err := capture.Capture(ctx, 1, project.ID, "page-rollback")
		require.NoError(t, err)
		s := TeamProjectFactPageService{DB: capture.DB, Now: capture.Now}
		s.pageTransaction = func(db *gorm.DB, work func(*gorm.DB) error) error {
			return db.Transaction(func(tx *gorm.DB) error {
				if e := work(tx); e != nil {
					return e
				}
				return errors.New("synthetic confirmed page rollback")
			})
		}
		_, err = s.Advance(ctx, 1, project.ID, row.ID, 10)
		require.ErrorContains(t, err, "synthetic confirmed page rollback")
		var saved model.TeamProjectFactCapture
		require.NoError(t, capture.DB.First(&saved, "id = ?", row.ID).Error)
		assert.Zero(t, saved.ResultPageCount)
		assert.Empty(t, saved.SourceDigest)
		assert.Equal(t, "staged", saved.State)
		assert.NotEmpty(t, saved.FailureHistoryJSON)
		var pages int64
		require.NoError(t, capture.DB.Model(&model.TeamProjectFactPage{}).Where("capture_id = ?", row.ID).Count(&pages).Error)
		assert.Zero(t, pages)
		s = TeamProjectFactPageService{DB: capture.DB, Now: func() time.Time { return time.Unix(saved.NextRetryAt+1, 0) }}
		done := teamFactPagesFinish(t, s, project, row.ID, 10)
		assert.Equal(t, "ready", done.State)
		assert.Equal(t, saved.FailureHistoryJSON, done.FailureHistoryJSON)
		require.NoError(t, VerifyTeamProjectFactReady(ctx, capture.DB, *done))
	})
}
