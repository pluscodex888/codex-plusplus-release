package service

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func teamArchivePreparationFixture(t *testing.T) (TeamProjectArchiveService, TeamDashboardService, model.TeamProject, string, map[string]string) {
	t.Helper()
	view, p := teamDashboardFixture(t)
	// Explicit r482 migration: this test does not depend on another fixture's
	// migration being updated concurrently, and constructs no object store.
	require.NoError(t, view.DB.AutoMigrate(&model.TeamProjectArchivePreparationItem{}, &model.TeamProjectBlobObject{}, &model.TeamProjectBlobChunk{}))
	require.NoError(t, view.DB.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ?", p.RepositoryBindingID).Updates(map[string]any{
		"revision": 1, "evidence_prefix": "docs/team-records", "normalized_remote": "https://example.test/owned/private.git", "state": "authorized",
	}).Error)
	watch, err := os.MkdirTemp(os.TempDir(), "answer-team-prepare-r482-")
	require.NoError(t, err)
	t.Logf("retained_runtime=%s creator=service/team_project_archive_prepare_freeze_test.go", watch)
	// A configuration/key loader would fail if F1 ever called it. The empty
	// retained directory additionally detects unexpected local artifact output.
	t.Setenv("TEAM_PROJECT_OBJECT_STORE_CONFIG", filepath.Join(watch, "missing-store.json"))
	t.Setenv("TEAM_PROJECT_OBJECT_KEYRING_FILE", filepath.Join(watch, "missing-keyring.json"))
	originals := map[string]string{
		"task_result":       " {\r\n \"result\":\"original task 中文\",\"password\":\"synthetic-r482-fixture\"\r\n}\n",
		"task_gap_evidence": " [ \"original gap evidence\" ]\r\n",
		"tool_receipt":      " {\"stdout\":\"original unknown output\",\"exit_code\":null} \n",
	}
	taskDigest, err := TeamJSONDigest([]byte(originals["task_result"]))
	require.NoError(t, err)
	require.NoError(t, view.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Updates(map[string]any{"result_json": originals["task_result"], "result_digest": taskDigest}).Error)
	require.NoError(t, view.DB.Create(&model.TeamGap{ID: "prepare-gap", RunID: "run-a", TaskID: "task-a", GapKey: "prepare-gap", State: "open", EvidenceJSON: model.TeamDocument(originals["task_gap_evidence"])}).Error)
	toolDigest, err := TeamJSONDigest([]byte(originals["tool_receipt"]))
	require.NoError(t, err)
	require.NoError(t, view.DB.Create(&model.TeamToolOperation{ID: "prepare-tool", RunID: "run-a", TaskID: "task-a", OperationKey: "prepare-tool", State: "unknown", ResultJSON: model.TeamDocument(originals["tool_receipt"]), ResultDigest: toolDigest}).Error)
	return TeamProjectArchiveService{DB: view.DB, Now: view.Now}, view, p, watch, originals
}

func teamAssertPreparationHasNoObjectOutput(t *testing.T, db *gorm.DB, watch string) {
	t.Helper()
	for _, table := range []any{&model.TeamProjectBlobObject{}, &model.TeamProjectBlobChunk{}} {
		var count int64
		require.NoError(t, db.Model(table).Count(&count).Error)
		assert.Zero(t, count, "F1 must not reserve objects or nonce/chunk metadata")
	}
	files, err := os.ReadDir(watch)
	require.NoError(t, err)
	assert.Empty(t, files, "F1 must not create configuration, keys or object files")
}

func teamReadPreparationItems(t *testing.T, db *gorm.DB, snapshot string) []model.TeamProjectArchivePreparationItem {
	t.Helper()
	var rows []model.TeamProjectArchivePreparationItem
	require.NoError(t, db.Where("snapshot_id = ?", snapshot).Order("ordinal").Find(&rows).Error)
	return rows
}

func TestTeamProjectArchivePreparationDBOnlyStableAndImmutableOriginals(t *testing.T) {
	s, view, p, watch, originals := teamArchivePreparationFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	before, err := view.Capture(ctx, 1, p.ID)
	require.NoError(t, err)
	var taskBefore model.TeamTask
	var runBefore model.TeamRun
	require.NoError(t, s.DB.First(&taskBefore, "id = ?", "task-a").Error)
	require.NoError(t, s.DB.First(&runBefore, "id = ?", "run-a").Error)
	first, err := s.Freeze(ctx, 1, p.ID, "first-db-only")
	require.NoError(t, err, "no store or keyring is configured")
	require.Equal(t, 3, first.ArchiveVersion)
	require.Equal(t, "preparing", first.ArchiveState)
	require.Empty(t, first.ArchiveProjectionJSON)
	require.Empty(t, first.GitCommit)
	require.Equal(t, TeamBytesDigest([]byte(first.PreparationManifestJSON)), first.PreparationManifestSHA256)
	items := teamReadPreparationItems(t, s.DB, first.ID)
	require.Len(t, items, 4, "three real originals plus progress; no invented source")
	for _, item := range items {
		assert.Equal(t, "pending", item.State)
		assert.Empty(t, item.ObjectRef)
		assert.Empty(t, item.ExistingObjectRef)
		assert.Empty(t, item.ArchiveFilesJSON)
		body, decodeErr := base64.StdEncoding.DecodeString(string(item.BodyBase64))
		require.NoError(t, decodeErr)
		assert.EqualValues(t, len(body), item.Bytes)
		assert.Equal(t, TeamBytesDigest(body), item.BodySHA256)
	}
	teamAssertPreparationHasNoObjectOutput(t, s.DB, watch)
	// Wall-clock/maintenance retries do not create new sources or reset task
	// timing. The already-committed preparation remains the exact same rows.
	s.Now = func() time.Time { return time.Unix(32000, 0) }
	second, err := s.Freeze(ctx, 1, p.ID, "retry-without-configuration")
	require.NoError(t, err)
	assert.Equal(t, first.ID, second.ID)
	assert.Equal(t, first, second)
	assert.Equal(t, items, teamReadPreparationItems(t, s.DB, first.ID))
	view.Now = s.Now
	after, err := view.Capture(ctx, 1, p.ID)
	require.NoError(t, err)
	assert.Equal(t, before.SourceWatermark.Digest, after.SourceWatermark.Digest)
	var taskAfter model.TeamTask
	var runAfter model.TeamRun
	require.NoError(t, s.DB.First(&taskAfter, "id = ?", "task-a").Error)
	require.NoError(t, s.DB.First(&runAfter, "id = ?", "run-a").Error)
	assert.Equal(t, taskBefore, taskAfter)
	assert.Equal(t, runBefore, runAfter)
	teamAssertPreparationHasNoObjectOutput(t, s.DB, watch)

	// These production tables really are mutable (unknown tool state stays
	// unknown). F2 must read private frozen bytes, never reload these columns.
	changedTask := `{"result":"changed task","password":"synthetic-next"}`
	changedTool := `{"stdout":"changed unknown output","exit_code":null}`
	digest, err := TeamJSONDigest([]byte(changedTask))
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Updates(map[string]any{"result_json": changedTask, "result_digest": digest}).Error)
	require.NoError(t, s.DB.Model(&model.TeamGap{}).Where("id = ?", "prepare-gap").Update("evidence_json", `["changed gap evidence"]`).Error)
	digest, err = TeamJSONDigest([]byte(changedTool))
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", "prepare-tool").Updates(map[string]any{"result_json": changedTool, "result_digest": digest}).Error)
	var manifest teamProjectArchiveManifest
	require.NoError(t, common.Unmarshal([]byte(first.PreparationManifestJSON), &manifest))
	require.Len(t, manifest.Execution, 3)
	byTarget := map[string]model.TeamProjectArchivePreparationItem{}
	for _, item := range teamReadPreparationItems(t, s.DB, first.ID) {
		byTarget[item.TargetID] = item
	}
	for _, evidence := range manifest.Execution {
		original, ok := originals[evidence.Descriptor.SourceKind]
		require.True(t, ok)
		item, ok := byTarget[evidence.Descriptor.EvidenceID]
		require.True(t, ok)
		body, err := base64.StdEncoding.DecodeString(string(item.BodyBase64))
		require.NoError(t, err)
		assert.Equal(t, original, string(body), "preserve exact whitespace/CRLF and old bytes")
	}
	changed, err := s.Freeze(ctx, 1, p.ID, "new-real-source")
	require.NoError(t, err)
	assert.NotEqual(t, first.ID, changed.ID)
	assert.NotEqual(t, first.SourceDigest, changed.SourceDigest)
	assert.Equal(t, items, teamReadPreparationItems(t, s.DB, first.ID))
	teamAssertPreparationHasNoObjectOutput(t, s.DB, watch)
}

func TestTeamProjectArchivePreparationDatabaseFailureRollsBackAll(t *testing.T) {
	s, _, p, watch, _ := teamArchivePreparationFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sentinel := errors.New("injected F1 second-item database failure")
	attempted := 0
	callback := "test:r482-preparation-database-failure"
	require.NoError(t, s.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table != "team_project_archive_preparation_items" {
			return
		}
		attempted++
		if attempted == 2 {
			tx.AddError(sentinel)
		}
	}))
	t.Cleanup(func() { _ = s.DB.Callback().Create().Remove(callback) })
	snapshot, err := s.Freeze(ctx, 1, p.ID, "injected-failure")
	require.ErrorIs(t, err, sentinel)
	assert.Nil(t, snapshot)
	assert.Equal(t, 2, attempted, "first item inserted before the real transaction error")
	for _, table := range []any{&model.TeamProjectArchivePreparationItem{}, &model.TeamProjectProgressSnapshot{}} {
		var count int64
		require.NoError(t, s.DB.Model(table).Count(&count).Error)
		assert.Zero(t, count, "outer F1 rollback must remove both partial items and snapshot")
	}
	teamAssertPreparationHasNoObjectOutput(t, s.DB, watch)
	require.NoError(t, s.DB.Callback().Create().Remove(callback))
	retried, err := s.Freeze(ctx, 1, p.ID, "after-db-fix")
	require.NoError(t, err)
	require.Len(t, teamReadPreparationItems(t, s.DB, retried.ID), 4)
	teamAssertPreparationHasNoObjectOutput(t, s.DB, watch)
}
