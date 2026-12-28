package service

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func registerTeamDirectoryCandidate(t *testing.T, f teamVisualCandidateFixture, revision int64) *dto.TeamVisualDesignCandidate {
	t.Helper()
	manifest := f.manifest
	manifest.Revision = revision
	value, err := f.service.Register(t.Context(), f.owner, f.run.ID, fmt.Sprintf("directory-%d", revision), visualDesignJSON(t, manifest))
	require.NoError(t, err)
	return value
}

// Imports a second internally consistent historical source into this isolated
// fixture database. The real registration path is covered by the source row;
// these copies exercise persisted cross-scope records, never client authority.
func copyTeamDirectorySource(t *testing.T, f teamVisualCandidateFixture, originalID string, change func(*model.TeamRun)) (model.TeamRun, model.TeamVisualDesignCandidate) {
	t.Helper()
	db := f.service.DB
	var row model.TeamVisualDesignCandidate
	var receipt model.TeamContextReceipt
	var binding model.TeamWorkspaceBinding
	require.NoError(t, db.First(&row, "id = ?", originalID).Error)
	require.NoError(t, db.First(&receipt, "id = ?", row.InputSnapshotID).Error)
	require.NoError(t, db.First(&binding, "id = ?", row.BindingID).Error)
	run := f.run
	run.ID, run.BindingID, run.InputSnapshotID = common.GetUUID(), common.GetUUID(), common.GetUUID()
	change(&run)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope))
	envelope.ProjectID, envelope.TeamID, envelope.SessionID = run.ProjectID, strconv.FormatInt(run.TeamID, 10), run.SessionID
	envelope.ClientInstanceID, envelope.WorkspaceID, envelope.WorkspaceEpoch = run.ClientInstanceID, run.WorkspaceID, run.WorkspaceEpoch
	raw, err := common.Marshal(envelope)
	require.NoError(t, err)
	run.GoalAnchorDigest, err = teamGoalAnchorDigest(envelope)
	require.NoError(t, err)
	receipt.ID, receipt.OwnerKey, receipt.BindingID = run.InputSnapshotID, run.OwnerKey, run.BindingID
	receipt.UserID, receipt.AnswerUserID, receipt.TeamID = run.UserID, run.AnswerUserID, run.TeamID
	receipt.ProjectID, receipt.SessionID, receipt.WorkspaceEpoch = run.ProjectID, run.SessionID, run.WorkspaceEpoch
	receipt.EnvelopeJSON = model.TeamDocument(raw)
	receipt.Digest, err = TeamJSONDigest(raw)
	require.NoError(t, err)
	binding.ID, binding.OwnerKey, binding.UserID = run.BindingID, run.OwnerKey, run.UserID
	binding.AnswerUserID, binding.TeamID, binding.ProjectID = run.AnswerUserID, run.TeamID, run.ProjectID
	binding.SessionID, binding.ClientInstanceID, binding.WorkspaceID, binding.WorkspaceEpoch = run.SessionID, run.ClientInstanceID, run.WorkspaceID, run.WorkspaceEpoch
	binding.LatestReceiptID, binding.LatestDigest = receipt.ID, receipt.Digest
	var manifest dto.TeamVisualDesignManifest
	require.NoError(t, common.DecodeJsonStrict([]byte(row.ManifestJSON), &manifest))
	manifest.Scope, manifest.InputSnapshotID, manifest.GoalAnchorDigest = teamVisualCandidateScope(run), receipt.ID, run.GoalAnchorDigest
	manifestRaw := visualDesignJSON(t, manifest)
	_, proof, err := ValidateTeamVisualDesignManifest(manifestRaw, manifest.Scope)
	require.NoError(t, err)
	row.ID, row.OwnerKey, row.UserID, row.AnswerUserID = common.GetUUID(), run.OwnerKey, run.UserID, run.AnswerUserID
	row.RunID, row.TeamID, row.ProjectID, row.BindingID = run.ID, run.TeamID, run.ProjectID, run.BindingID
	row.InputSnapshotID, row.ContextDigest, row.GoalAnchorDigest = receipt.ID, receipt.Digest, run.GoalAnchorDigest
	row.ManifestJSON, row.RawSHA256, row.Digest = model.TeamDocument(manifestRaw), proof.RawSHA256, proof.Digest
	for _, value := range []any{&binding, &receipt, &run, &row} {
		require.NoError(t, db.Create(value).Error)
	}
	return run, row
}

func TestTeamVisualDirectoryPagesKeepOrderAcrossNewCandidates(t *testing.T) {
	f := newTeamVisualCandidateFixture(t)
	var expected []*dto.TeamVisualDesignCandidate
	for i := int64(1); i <= 25; i++ {
		entry := registerTeamDirectoryCandidate(t, f, i)
		// Deliberate fixture clock groups exercise both timestamp ordering and
		// the ID tie-break; production rows remain immutable after registration.
		entry.CreatedAt = 1700000000 + i/3
		require.NoError(t, f.service.DB.Session(&gorm.Session{SkipHooks: true}).Model(&model.TeamVisualDesignCandidate{}).Where("id = ?", entry.CandidateID).Update("created_at", entry.CreatedAt).Error)
		expected = append(expected, entry)
	}
	sort.Slice(expected, func(i, j int) bool {
		if expected[i].CreatedAt != expected[j].CreatedAt {
			return expected[i].CreatedAt > expected[j].CreatedAt
		}
		return expected[i].CandidateID > expected[j].CandidateID
	})
	first, err := f.service.List(t.Context(), f.owner, f.run.ID, "")
	require.NoError(t, err)
	require.Len(t, first.Candidates, 20)
	assert.Equal(t, expected[19].CandidateID, first.NextCandidateID)
	inserted := registerTeamDirectoryCandidate(t, f, 26)
	second, err := f.service.List(t.Context(), f.owner, f.run.ID, first.NextCandidateID)
	require.NoError(t, err)
	require.Len(t, second.Candidates, 5)
	assert.Empty(t, second.NextCandidateID)
	all := append(first.Candidates, second.Candidates...)
	for i, entry := range all {
		assert.Equal(t, expected[i].CandidateID, entry.CandidateID)
		assert.Equal(t, expected[i].RawSHA256, entry.RawSHA256)
		assert.Equal(t, expected[i].Digest, entry.Digest)
		assert.NotEqual(t, inserted.CandidateID, entry.CandidateID)
	}
	refreshed, err := f.service.List(t.Context(), f.owner, f.run.ID, "")
	require.NoError(t, err)
	assert.Equal(t, inserted.CandidateID, refreshed.Candidates[0].CandidateID)
	last, err := f.service.List(t.Context(), f.owner, f.run.ID, expected[24].CandidateID)
	require.NoError(t, err)
	require.NotNil(t, last.Candidates)
	assert.Empty(t, last.Candidates)
	assert.Empty(t, last.NextCandidateID)
	require.True(t, f.service.DB.Migrator().HasIndex(&model.TeamVisualDesignCandidate{}, "idx_team_visual_directory"))
}

func TestTeamVisualDirectoryPreservesHistoricalSourceAcrossActualNewRun(t *testing.T) {
	f := newTeamVisualCandidateFixture(t)
	candidate := registerTeamDirectoryCandidate(t, f, 1)
	runs := TeamRunService{DB: f.service.DB}
	require.NoError(t, runs.Cancel(t.Context(), f.owner, f.run.ID))
	require.NoError(t, runs.ReconcileQuiescence(t.Context(), f.owner, f.run.ID, f.run.ClientInstanceID))
	f.envelope.BaseContextReceiptID, f.envelope.BaseDigest = f.receipt.SnapshotID, f.receipt.Digest
	f.envelope.ClientTurnID, f.envelope.IdempotencyKey = "new-display-turn", "new-display-context"
	f.envelope.CurrentGoal = "review the existing historical design"
	f.envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: f.receipt.SnapshotID}
	receipt, err := f.contexts.Submit(t.Context(), f.owner, encodeTeamContext(t, f.envelope))
	require.NoError(t, err)
	accepted, err := runs.Start(t.Context(), f.owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: f.envelope.ClientTurnID, IdempotencyKey: "new-display-run", Input: []byte(`"review existing design"`), MaxModelSteps: 1, MaxCostQuota: 1000})
	require.NoError(t, err)
	require.NotEqual(t, f.run.ID, accepted.RunID)
	for _, runID := range []string{accepted.RunID, f.run.ID} {
		page, err := f.service.List(t.Context(), f.owner, runID, "")
		require.NoError(t, err)
		require.Len(t, page.Candidates, 1)
		entry := page.Candidates[0]
		assert.Equal(t, candidate.CandidateID, entry.CandidateID)
		assert.Equal(t, dto.TeamVisualDesignCandidateSource{RunID: f.run.ID, ProjectID: f.run.ProjectID, SessionID: f.run.SessionID, TeamID: "11", ConfigSnapshotDigest: f.run.ConfigSnapshotDigest, ClientInstanceID: f.run.ClientInstanceID, WorkspaceID: f.run.WorkspaceID, WorkspaceEpoch: f.run.WorkspaceEpoch, InputSnapshotID: f.run.InputSnapshotID, GoalAnchorDigest: f.run.GoalAnchorDigest}, entry.Source)
	}
	read, err := f.service.Read(t.Context(), f.owner, f.run.ID, candidate.CandidateID)
	require.NoError(t, err)
	assert.Equal(t, candidate, read)
	var grants int64
	require.NoError(t, f.service.DB.Model(&model.TeamGrant{}).Count(&grants).Error)
	assert.Zero(t, grants)
}

func TestTeamVisualDirectoryScopeAndCursorIsolation(t *testing.T) {
	f := newTeamVisualCandidateFixture(t)
	candidate := registerTeamDirectoryCandidate(t, f, 1)
	for name, change := range map[string]func(*model.TeamRun){
		"owner": func(run *model.TeamRun) {
			run.UserID, run.AnswerUserID, run.OwnerKey = 2, "other-owner", teamScopeKey(2, "other-owner")
		},
		"project":   func(run *model.TeamRun) { run.ProjectID = common.GetUUID() },
		"team":      func(run *model.TeamRun) { run.TeamID = 12 },
		"workspace": func(run *model.TeamRun) { run.WorkspaceID = "another-workspace" },
		"epoch":     func(run *model.TeamRun) { run.WorkspaceEpoch = "another-epoch" },
	} {
		t.Run(name, func(t *testing.T) {
			_, hidden := copyTeamDirectorySource(t, f, candidate.CandidateID, change)
			page, err := f.service.List(t.Context(), f.owner, f.run.ID, "")
			require.NoError(t, err)
			require.Len(t, page.Candidates, 1)
			assert.Equal(t, candidate.CandidateID, page.Candidates[0].CandidateID)
			_, err = f.service.List(t.Context(), f.owner, f.run.ID, hidden.ID)
			requireTeamContextError(t, err, "team_visual_design_candidate_not_found")
		})
	}
	for _, owner := range []TeamOwner{{UserID: 2, AnswerUserID: f.owner.AnswerUserID}, {UserID: f.owner.UserID, AnswerUserID: "other-owner"}} {
		_, err := f.service.List(t.Context(), owner, f.run.ID, "")
		requireTeamContextError(t, err, "team_visual_design_candidate_not_found")
	}
	_, err := f.service.List(t.Context(), f.owner, f.run.ID, "ABCDEF")
	requireTeamContextError(t, err, "team_visual_design_directory_invalid")
	_, err = f.service.List(t.Context(), f.owner, f.run.ID, strings.Repeat("f", 32))
	requireTeamContextError(t, err, "team_visual_design_candidate_not_found")
	// Different historical session/client is legal only through its real
	// binding and receipt; it is not rewritten to the display run's tuple.
	source, visible := copyTeamDirectorySource(t, f, candidate.CandidateID, func(run *model.TeamRun) { run.SessionID, run.ClientInstanceID = "original-session", "original-client" })
	page, err := f.service.List(t.Context(), f.owner, f.run.ID, "")
	require.NoError(t, err)
	require.Len(t, page.Candidates, 2)
	for _, entry := range page.Candidates {
		if entry.CandidateID == visible.ID {
			assert.Equal(t, source.SessionID, entry.Source.SessionID)
			assert.Equal(t, source.ClientInstanceID, entry.Source.ClientInstanceID)
		}
	}
}

func TestTeamVisualDirectoryNeverSkipsCorruptSource(t *testing.T) {
	for _, kind := range []string{"manifest", "receipt", "source_run_missing", "source_binding_missing", "binding_mismatch", "two_foreign_workspaces", "display_binding"} {
		t.Run(kind, func(t *testing.T) {
			f := newTeamVisualCandidateFixture(t)
			original := registerTeamDirectoryCandidate(t, f, 1)
			display, _ := copyTeamDirectorySource(t, f, original.CandidateID, func(*model.TeamRun) {})
			db := f.service.DB
			expected := "team_visual_design_source_unavailable"
			switch kind {
			case "manifest":
				expected = "team_visual_design_candidate_conflict"
				require.NoError(t, db.Session(&gorm.Session{SkipHooks: true}).Model(&model.TeamVisualDesignCandidate{}).Where("id = ?", original.CandidateID).Update("raw_sha256", strings.Repeat("0", 64)).Error)
			case "receipt":
				require.NoError(t, db.Model(&model.TeamContextReceipt{}).Where("id = ?", f.run.InputSnapshotID).Update("digest", strings.Repeat("0", 64)).Error)
			case "source_run_missing":
				require.NoError(t, db.Where("id = ?", f.run.ID).Delete(&model.TeamRun{}).Error)
			case "source_binding_missing":
				require.NoError(t, db.Where("id = ?", f.run.BindingID).Delete(&model.TeamWorkspaceBinding{}).Error)
			case "binding_mismatch":
				require.NoError(t, db.Model(&model.TeamWorkspaceBinding{}).Where("id = ?", f.run.BindingID).Update("workspace_epoch", "wrong-epoch").Error)
			case "two_foreign_workspaces":
				require.NoError(t, db.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("workspace_id", "foreign-workspace-B").Error)
				require.NoError(t, db.Model(&model.TeamWorkspaceBinding{}).Where("id = ?", f.run.BindingID).Update("workspace_id", "foreign-workspace-C").Error)
			case "display_binding":
				require.NoError(t, db.Model(&model.TeamWorkspaceBinding{}).Where("id = ?", display.BindingID).Update("client_instance_id", "wrong-client").Error)
			}
			page, err := f.service.List(t.Context(), f.owner, display.ID, "")
			requireTeamContextError(t, err, expected)
			assert.Nil(t, page, "cannot return a partial directory")
		})
	}
}

func TestTeamVisualDirectoryStorageErrorsAndEmptyDirectory(t *testing.T) {
	f := newTeamVisualCandidateFixture(t)
	empty, err := f.service.List(t.Context(), f.owner, f.run.ID, "")
	require.NoError(t, err)
	require.NotNil(t, empty.Candidates)
	assert.Empty(t, empty.Candidates)
	assert.Empty(t, empty.NextCandidateID)
	registerTeamDirectoryCandidate(t, f, 1)
	for _, table := range []string{"candidate", "team_context_receipts", "team_workspace_bindings"} {
		t.Run(table, func(t *testing.T) {
			failure := errors.New("isolated directory storage failure")
			require.NoError(t, f.service.DB.Callback().Query().Before("gorm:query").Register("directory-storage-error", func(query *gorm.DB) {
				if query.Statement.Table == table {
					query.AddError(failure)
				}
			}))
			defer func() { require.NoError(t, f.service.DB.Callback().Query().Remove("directory-storage-error")) }()
			page, err := f.service.List(t.Context(), f.owner, f.run.ID, "")
			require.ErrorIs(t, err, failure)
			assert.Nil(t, page)
		})
	}
}
