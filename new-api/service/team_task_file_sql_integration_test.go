package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamSQLDefaultFixtureIgnoresIntegrationEnvironment(t *testing.T) {
	for _, prefix := range []string{"TEAM_IMAGE_SELF_SQL", "TEAM_TASK_FILE_SQL"} {
		t.Setenv(prefix+"_DSN", "invalid-and-must-never-be-opened")
		t.Setenv(prefix+"_ACK", "CREATE_DROP_ISOLATED_DATABASES")
	}
	s, _, _ := teamContextFixture(t)
	assert.Equal(t, "sqlite", s.DB.Dialector.Name())
}

// This gate never changes normal test fixtures: the exact anchored selector,
// its own DSN/ACK pair and a new random database are all mandatory. It covers
// MySQL persistence/concurrency only, not a client or paid model invocation.
func TestTeamTaskFileSQLIntegration(t *testing.T) {
	enableTeamIsolatedSQLFixtures(t, "task-files")
	t.Run("two_task_coverage_and_history", func(t *testing.T) {
		f := exerciseTaskFileTwoTaskAcceptance(t)
		ctx := context.Background()
		// Both source and reviewer are accepted through the actual role handoff
		// and independent-review APIs above. Retire the grant/run generation to
		// prove immutable receipt recovery is not current execution authority.
		require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", f.grant.GrantID).Updates(map[string]any{"state": "revoked", "expires_at": time.Now().Unix() - 1}).Error)
		require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Updates(map[string]any{"state": "paused", "version": gorm.Expr("version + 1"), "worker_epoch": gorm.Expr("worker_epoch + 1")}).Error)
		var current model.TeamRun
		require.NoError(t, f.s.DB.First(&current, "id = ?", f.run.ID).Error)
		assert.Greater(t, current.Version, f.grant.RunVersion)
		assert.Greater(t, current.WorkerEpoch, f.grant.WorkerEpoch)
		receipt, err := f.s.TaskFileToolReceipt(ctx, f.owner, f.op.ID, "client1")
		require.NoError(t, err)
		assert.Equal(t, f.op.VerificationBindingDigest, receipt.BindingDigest)
		assert.Equal(t, f.op.ResultDigest, receipt.ResultDigest)
		claim, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", f.op.OperationKey, teamTaskFileTool, f.request)
		require.NoError(t, err)
		assert.Equal(t, f.op.ID, claim.ID)
		assert.Equal(t, f.op.VerificationBindingJSON, claim.VerificationBindingJSON)
		assert.Equal(t, "completed", claim.State)
		_, err = f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", TeamBytesDigest([]byte("cannot-execute-retired-grant")), teamTaskFileTool, f.request)
		require.Error(t, err)
		foreign := f.owner
		foreign.AnswerUserID = "foreign-sql-owner"
		_, err = f.s.TaskFileToolReceipt(ctx, foreign, f.op.ID, "client1")
		require.Error(t, err)
		t.Log("two distinct task coverage sets accepted; original receipt/claim recovered after generation and grant retirement; foreign owner and new key denied")
	})
	t.Run("two_connection_admission", func(t *testing.T) {
		f := prepareTaskFileFixture(t, true)
		assertTeamSQLConcurrentClaim(t, f.s, f.owner, f.grant, f.run.ID, teamTaskFileTool, f.request)
	})
	t.Run("unknown_cannot_change_key", func(t *testing.T) {
		f := newTaskFileFixture(t, true)
		ctx := context.Background()
		require.NoError(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", []byte(`{"success":false,"error_code":"execution_unknown"}`), "unknown"))
		claim, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", f.op.OperationKey, teamTaskFileTool, f.request)
		require.NoError(t, err)
		assert.Equal(t, f.op.ID, claim.ID)
		assert.Equal(t, f.op.VerificationBindingJSON, claim.VerificationBindingJSON)
		assert.Equal(t, "unknown", claim.State)
		_, err = f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", TeamBytesDigest([]byte("hide-sql-unknown")), teamTaskFileTool, f.request)
		requireTeamContextError(t, err, "team_task_file_reconcile_required")
		var count int64
		require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("run_id = ? AND task_id = ? AND tool_name = ?", f.run.ID, f.review.ID, teamTaskFileTool).Count(&count).Error)
		assert.EqualValues(t, 1, count)
		_, err = teamRoleFacts(f.s.DB, f.review, *f.bundle)
		requireTeamContextError(t, err, "team_operations_pending")
		receipt, err := f.s.TaskFileToolReceipt(ctx, f.owner, f.op.ID, "client1")
		require.NoError(t, err)
		assert.Equal(t, "unknown", receipt.State)
		t.Log("unknown original claim and receipt retained; changed-key retry refused; no pass evidence or duplicate claim created")
	})
}
