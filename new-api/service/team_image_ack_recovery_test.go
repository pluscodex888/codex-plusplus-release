package service

import (
	"context"
	"encoding/base64"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func teamImageRecoveryFixture(t *testing.T) (TeamRunService, TeamOwner, string, TeamImageArtifactACK) {
	t.Helper()
	s, _, owner, _, receipt := teamRunFixture(t)
	accepted, _ := startTeamRun(t, s, owner, receipt)
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", accepted.RunID).Updates(map[string]any{"client_instance_id": "image-client", "state": "running"}).Error)
	run, err := s.Read(context.Background(), owner, accepted.RunID)
	require.NoError(t, err)
	task := model.TeamTask{ID: common.GetUUID(), RunID: run.ID, TaskKey: "image-recovery", RoleKey: model.TeamRoleArt, State: "ready"}
	require.NoError(t, s.DB.Create(&task).Error)
	const token = "image-recovery-grant-token"
	grant := model.TeamGrant{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, TokenHash: TeamBytesDigest([]byte(token)), RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, State: "active", ExpiresAt: time.Now().Unix() + 3600}
	require.NoError(t, s.DB.Create(&grant).Error)
	step := model.TeamModelStep{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, GrantID: grant.ID, State: "completed"}
	require.NoError(t, s.DB.Create(&step).Error)
	response := []byte(`{"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString([]byte("image-bytes")) + `"}]}`)
	require.NoError(t, s.DB.Transaction(func(tx *gorm.DB) error {
		return RecordTeamImageManifestTx(tx, &TeamRoleRelayAuthorization{Owner: owner}, step, response, TeamBytesDigest(response))
	}))
	var artifact model.TeamImageArtifact
	require.NoError(t, s.DB.Where("step_id = ?", step.ID).First(&artifact).Error)
	return s, owner, run.ID, TeamImageArtifactACK{ArtifactID: artifact.ID, GrantID: grant.ID, GrantToken: token, ClientInstanceID: "image-client", LocalCommitID: "durable-image-commit", LocalPath: "assets/result.png", SHA256: artifact.SourceDigest, Size: 11, MimeType: "image/png"}
}

func TestTeamImageACKLostReplyRecoversAfterGrantRetirement(t *testing.T) {
	for _, state := range []string{"completed", "canceled", "running"} {
		t.Run(state, func(t *testing.T) {
			s, owner, runID, ack := teamImageRecoveryFixture(t)
			ctx := context.Background()
			first, err := s.AcknowledgeImageArtifact(ctx, owner, runID, ack)
			require.NoError(t, err)
			before, err := s.Read(ctx, owner, runID)
			require.NoError(t, err)
			require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", ack.GrantID).Updates(map[string]any{"state": "revoked", "expires_at": time.Now().Unix() - 1}).Error)
			require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", runID).Updates(map[string]any{"state": state, "version": before.Version + 1, "worker_epoch": before.WorkerEpoch + 1}).Error)
			recovered, err := s.AcknowledgeImageArtifact(ctx, owner, runID, ack)
			require.NoError(t, err, "a lost reply reads the already committed fact, it must not authorize another image")
			assert.Equal(t, first, recovered)
			after, err := s.Read(ctx, owner, runID)
			require.NoError(t, err)
			assert.Equal(t, before.EventSequence, after.EventSequence)
			for _, change := range []func(*TeamImageArtifactACK){
				func(a *TeamImageArtifactACK) { a.LocalCommitID = "other-commit" },
				func(a *TeamImageArtifactACK) { a.LocalPath = "assets/other.png" },
				func(a *TeamImageArtifactACK) { a.Size++ },
				func(a *TeamImageArtifactACK) { a.MimeType = "image/jpeg" },
				func(a *TeamImageArtifactACK) { a.SHA256 = TeamBytesDigest([]byte("changed")) },
			} {
				other := ack
				change(&other)
				_, err = s.AcknowledgeImageArtifact(ctx, owner, runID, other)
				requireTeamContextError(t, err, "team_image_ack_conflict")
			}
			other := ack
			other.GrantToken = "different-invalid-token"
			_, err = s.AcknowledgeImageArtifact(ctx, owner, runID, other)
			requireTeamContextError(t, err, "team_grant_denied")
			other = ack
			other.ClientInstanceID = "other-client"
			_, err = s.AcknowledgeImageArtifact(ctx, owner, runID, other)
			requireTeamContextError(t, err, "team_image_ack_conflict")
			otherOwner := owner
			otherOwner.AnswerUserID += "-different"
			_, err = s.AcknowledgeImageArtifact(ctx, otherOwner, runID, ack)
			requireTeamContextError(t, err, "team_run_not_found")
		})
	}
}

func TestTeamImageACKRechecksCancellationAtCommitBoundary(t *testing.T) {
	s, owner, runID, ack := teamImageRecoveryFixture(t)
	var changed atomic.Bool
	const callback = "test:image-stop-after-read"
	require.NoError(t, s.DB.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Schema == nil || tx.Statement.Schema.Name != "TeamRun" || !changed.CompareAndSwap(false, true) {
			return
		}
		// Deterministic cancellation after the initial snapshot has been read,
		// before the ACK starts its write transaction. No sleeps or timing race.
		err := s.DB.Session(&gorm.Session{NewDB: true}).Model(&model.TeamRun{}).Where("id = ?", runID).Updates(map[string]any{"state": "canceled", "version": gorm.Expr("version + 1")}).Error
		require.NoError(t, err)
	}))
	t.Cleanup(func() { require.NoError(t, s.DB.Callback().Query().Remove(callback)) })
	_, err := s.AcknowledgeImageArtifact(context.Background(), owner, runID, ack)
	require.True(t, changed.Load())
	requireTeamContextError(t, err, "team_grant_denied")
	var row model.TeamImageArtifact
	require.NoError(t, s.DB.First(&row, "id = ?", ack.ArtifactID).Error)
	assert.Equal(t, "terminal_pending", row.State)
	assert.Empty(t, row.LocalCommitID)
}

func TestTeamImageACKUncommittedExpiredGrantDoesNotRecover(t *testing.T) {
	s, owner, runID, ack := teamImageRecoveryFixture(t)
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", ack.GrantID).Update("expires_at", time.Now().Unix()-1).Error)
	_, err := s.AcknowledgeImageArtifact(context.Background(), owner, runID, ack)
	requireTeamContextError(t, err, "team_grant_denied")
	var row model.TeamImageArtifact
	require.NoError(t, s.DB.First(&row, "id = ?", ack.ArtifactID).Error)
	assert.Equal(t, "terminal_pending", row.State)
}
