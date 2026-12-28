package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamDashboardExecutionOriginalMutationMakesFrozenViewStale(t *testing.T) {
	s, p := teamDashboardFixture(t)
	ctx := context.Background()
	body := `{"outcome":"pass","stdout":"actual first result"}`
	op := model.TeamToolOperation{ID: "watermark-tool", RunID: "run-a", TaskID: "task-a", OperationKey: "watermark-tool", State: "succeeded", ResultJSON: model.TeamDocument(body), ResultDigest: TeamBytesDigest([]byte(body))}
	require.NoError(t, s.DB.Create(&op).Error)
	before, err := s.Capture(ctx, 1, p.ID)
	require.NoError(t, err)
	require.NotEmpty(t, before.SourceWatermark.ExecutionEvidenceDigest)
	encoded, err := common.Marshal(before)
	require.NoError(t, err)
	snapshot := model.TeamProjectProgressSnapshot{ID: "watermark-snapshot", OwnerKey: p.OwnerKey, ProjectID: p.ID, DataVersion: "project-" + before.SourceWatermark.Digest, SchemaVersion: TeamDashboardSchema, PayloadJSON: model.TeamDocument(encoded), PayloadSHA256: TeamBytesDigest(encoded), ArchiveState: "pending", BindingID: p.RepositoryBindingID}
	require.NoError(t, s.DB.Create(&snapshot).Error)
	// Merely observing maintenance activity must not create a data version.
	require.NoError(t, s.DB.Model(&op).Update("updated_at", 999999).Error)
	stable, err := s.Capture(ctx, 1, p.ID)
	require.NoError(t, err)
	require.Equal(t, before.SourceWatermark.Digest, stable.SourceWatermark.Digest)
	// A repaired original is a real new fact, even if no task/run version was
	// bumped. A corrupt original must also be visible, not masked by old digest.
	require.NoError(t, s.DB.Model(&op).Update("result_json", `{"outcome":"pass","stdout":"different original"}`).Error)
	after, err := s.Capture(ctx, 1, p.ID)
	require.NoError(t, err)
	require.NotEqual(t, before.SourceWatermark.ExecutionEvidenceDigest, after.SourceWatermark.ExecutionEvidenceDigest)
	require.NotEqual(t, before.SourceWatermark.Digest, after.SourceWatermark.Digest)
	view, err := s.Progress(ctx, 1, p.ID, TeamDashboardQuery{DataVersion: snapshot.DataVersion})
	require.NoError(t, err)
	require.Equal(t, "stale", view.Freshness)
	require.Equal(t, snapshot.DataVersion, view.DataVersion)
	require.Contains(t, view.CoverageGaps, "newer_source_facts_available")
	var task model.TeamTask
	require.NoError(t, s.DB.First(&task, "id = ?", "task-a").Error)
	require.Equal(t, int64(100), task.FirstStartedAt)
	require.Zero(t, task.LastQualifyingResultAt)
}
