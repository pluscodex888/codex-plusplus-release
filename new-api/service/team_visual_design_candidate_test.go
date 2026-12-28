package service

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type teamVisualCandidateFixture struct {
	service  TeamVisualDesignCandidateService
	contexts TeamContextService
	owner    TeamOwner
	run      model.TeamRun
	envelope dto.TeamContextEnvelope
	receipt  *dto.TeamContextReceipt
	manifest dto.TeamVisualDesignManifest
	raw      []byte
}

// Context adoption and Start are real service calls. Image references are
// deliberately unverified claims: this test is not native display/approval.
func newTeamVisualCandidateFixture(t *testing.T, modify ...func(*model.TeamExecutionConfig)) teamVisualCandidateFixture {
	t.Helper()
	runs, contexts, owner, envelope, receipt := teamRunFixture(t)
	db := runs.DB
	require.NoError(t, db.AutoMigrate(&model.TeamVisualDesignCandidate{}))
	manifest, _, _ := visualDesignFixture(t)
	seen := map[string]bool{}
	for _, state := range manifest.States {
		for _, doc := range []dto.TeamVisualDesignDocumentRef{state.Environment.Document, state.DataFixture, state.DataLayoutContract, state.LayerSpecification} {
			path := strings.TrimPrefix(doc.Ref, "file:")
			if !seen[path] {
				envelope.FileContext = append(envelope.FileContext, dto.TeamContextFile{Path: path, State: "loaded", Body: path, Digest: TeamBytesDigest([]byte(path))})
				seen[path] = true
			}
		}
	}
	envelope.BaseContextReceiptID, envelope.BaseDigest = receipt.SnapshotID, receipt.Digest
	envelope.IdempotencyKey = "visual-files"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	updated, err := contexts.Submit(context.Background(), owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	config := model.TeamExecutionConfig{SchemaVersion: 1, TeamID: 11, TemplateID: 1, TemplateKey: model.TeamTemplateHeavy, TemplateRevision: 2, ExecutionConfigRevision: 2, Roles: []model.TeamExecutionRole{{RoleKey: model.TeamRoleAssistant, ContractVersion: model.TeamRoleContractVersion, EffectiveModel: "glm-5.3-flash", BaseRole: true}, {RoleKey: model.TeamRoleLeadArt, ContractVersion: model.TeamLeadArtContractVersion, EffectiveModel: "gpt-5.6-sol"}}}
	for _, change := range modify {
		change(&config)
	}
	configRaw, err := common.Marshal(config)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.TeamExecutionSnapshot{ID: 2, TeamID: 11, UserID: owner.UserID, ExecutionConfigRevision: 2, TemplateRevision: 2, ConfigJSON: string(configRaw), Digest: TeamBytesDigest(configRaw)}).Error)
	require.NoError(t, db.Model(&model.Team{}).Where("id = 11").Updates(map[string]any{"execution_config_revision": 2, "template_key": model.TeamTemplateHeavy}).Error)
	accepted, _ := startTeamRun(t, runs, owner, updated)
	run, err := runs.Read(context.Background(), owner, accepted.RunID)
	require.NoError(t, err)
	manifest.Scope = teamVisualCandidateScope(*run)
	manifest.InputSnapshotID, manifest.GoalAnchorDigest = run.InputSnapshotID, run.GoalAnchorDigest
	return teamVisualCandidateFixture{TeamVisualDesignCandidateService{DB: db}, contexts, owner, *run, envelope, updated, manifest, append([]byte(" \r\n"), visualDesignJSON(t, manifest)...)}
}

func TestTeamVisualCandidatePersistsExactBytesWithoutExecutionAuthority(t *testing.T) {
	f := newTeamVisualCandidateFixture(t)
	ctx := context.Background()
	got, err := f.service.Register(ctx, f.owner, f.run.ID, "candidate-1", f.raw)
	require.NoError(t, err)
	require.Equal(t, string(f.raw), got.ManifestRaw)
	require.Equal(t, TeamBytesDigest(f.raw), got.RawSHA256)
	require.Equal(t, "requires_trusted_source", got.ProofState)
	require.NotEmpty(t, got.CandidateID)
	read, err := (TeamVisualDesignCandidateService{DB: f.service.DB}).Read(ctx, f.owner, f.run.ID, got.CandidateID)
	require.NoError(t, err)
	require.Equal(t, got, read)
	replay, err := f.service.Register(ctx, f.owner, f.run.ID, "candidate-1", f.raw)
	require.NoError(t, err)
	require.Equal(t, got, replay)
	var after model.TeamRun
	require.NoError(t, f.service.DB.First(&after, "id = ?", f.run.ID).Error)
	require.Equal(t, f.run, after)
	for _, table := range []any{&model.TeamTask{}, &model.TeamGrant{}, &model.TeamToolOperation{}, &model.TeamSemanticAcceptance{}} {
		var count int64
		require.NoError(t, f.service.DB.Model(table).Where("run_id = ?", f.run.ID).Count(&count).Error)
		require.Zero(t, count)
	}
	var row model.TeamVisualDesignCandidate
	require.NoError(t, f.service.DB.First(&row, "id = ?", got.CandidateID).Error)
	require.ErrorIs(t, f.service.DB.Model(&row).Update("revision", 2).Error, model.ErrTeamVisualDesignCandidateImmutable)
	require.ErrorIs(t, f.service.DB.Delete(&row).Error, model.ErrTeamVisualDesignCandidateImmutable)
}

func TestTeamVisualCandidateIdempotencyBindsRawBytesAndRevision(t *testing.T) {
	f := newTeamVisualCandidateFixture(t)
	ctx := context.Background()
	_, err := f.service.Register(ctx, f.owner, f.run.ID, "candidate-1", f.raw)
	require.NoError(t, err)
	for name, raw := range map[string][]byte{"same_jcs_different_bytes": visualDesignJSON(t, f.manifest), "new_revision": func() []byte { m := f.manifest; m.Revision++; return visualDesignJSON(t, m) }()} {
		t.Run(name, func(t *testing.T) {
			_, err := f.service.Register(ctx, f.owner, f.run.ID, "candidate-1", raw)
			requireTeamContextError(t, err, "team_visual_design_candidate_conflict")
		})
	}
	_, err = f.service.Register(ctx, f.owner, f.run.ID, "different-key", f.raw)
	requireTeamContextError(t, err, "team_visual_design_candidate_conflict")
	f.manifest.Revision++
	_, err = f.service.Register(ctx, f.owner, f.run.ID, "revision-2", visualDesignJSON(t, f.manifest))
	require.NoError(t, err)
}

func TestTeamVisualCandidateHistoricalReadAndReplaySurviveStopAndContextAdvance(t *testing.T) {
	f := newTeamVisualCandidateFixture(t)
	ctx := context.Background()
	got, err := f.service.Register(ctx, f.owner, f.run.ID, "candidate-1", f.raw)
	require.NoError(t, err)
	f.envelope.BaseContextReceiptID, f.envelope.BaseDigest = f.receipt.SnapshotID, f.receipt.Digest
	f.envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: f.receipt.SnapshotID}
	f.envelope.IdempotencyKey = "next-context"
	f.envelope.CurrentGoal = "a later objective"
	_, err = f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, f.envelope))
	require.NoError(t, err)
	_, err = f.service.Register(ctx, f.owner, f.run.ID, "new-key", f.raw)
	requireTeamContextError(t, err, "team_visual_design_candidate_conflict")
	require.NoError(t, f.service.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Updates(map[string]any{"state": "canceled", "version": f.run.Version + 1, "goal_anchor_digest": TeamBytesDigest([]byte("later"))}).Error)
	read, err := f.service.Read(ctx, f.owner, f.run.ID, got.CandidateID)
	require.NoError(t, err)
	require.Equal(t, got, read)
	replay, err := f.service.Register(ctx, f.owner, f.run.ID, "candidate-1", f.raw)
	require.NoError(t, err)
	require.Equal(t, got, replay)
	f.manifest.Revision++
	_, err = f.service.Register(ctx, f.owner, f.run.ID, "new-revision", visualDesignJSON(t, f.manifest))
	requireTeamContextError(t, err, "team_visual_design_candidate_conflict")
}

func TestTeamVisualCandidateOwnerAndPathIsolation(t *testing.T) {
	f := newTeamVisualCandidateFixture(t)
	ctx := context.Background()
	got, err := f.service.Register(ctx, f.owner, f.run.ID, "candidate-1", f.raw)
	require.NoError(t, err)
	for _, owner := range []TeamOwner{{UserID: 2, AnswerUserID: f.owner.AnswerUserID}, {UserID: f.owner.UserID, AnswerUserID: "other"}} {
		_, err = f.service.Read(ctx, owner, f.run.ID, got.CandidateID)
		requireTeamContextError(t, err, "team_visual_design_candidate_not_found")
		_, err = f.service.Register(ctx, owner, f.run.ID, "candidate-1", f.raw)
		requireTeamContextError(t, err, "team_visual_design_candidate_not_found")
	}
	_, err = f.service.Read(ctx, f.owner, strings.Repeat("e", 32), got.CandidateID)
	requireTeamContextError(t, err, "team_visual_design_candidate_not_found")
	f.manifest.Scope.RunID = strings.Repeat("e", 32)
	_, err = f.service.Register(ctx, f.owner, f.run.ID, "spoof-route", visualDesignJSON(t, f.manifest))
	requireTeamContextError(t, err, "team_visual_design_invalid")
	require.NoError(t, f.service.DB.Model(&model.TeamProject{}).Where("id = ?", f.run.ProjectID).Update("owner_key", "unrelated").Error)
	_, err = f.service.Read(ctx, f.owner, f.run.ID, got.CandidateID)
	requireTeamContextError(t, err, "team_visual_design_candidate_not_found")
}

func TestTeamVisualCandidateRequiresFrozenHeavyLeadArtConfiguration(t *testing.T) {
	for name, change := range map[string]func(*model.TeamExecutionConfig){"small": func(c *model.TeamExecutionConfig) { c.TemplateKey = model.TeamTemplateSmallElite }, "medium": func(c *model.TeamExecutionConfig) { c.TemplateKey = "medium" }, "legacy_heavy_without_lead": func(c *model.TeamExecutionConfig) { c.Roles = c.Roles[:1] }, "wrong_lead_contract": func(c *model.TeamExecutionConfig) { c.Roles[1].ContractVersion = model.TeamRoleContractVersion }} {
		t.Run(name, func(t *testing.T) {
			f := newTeamVisualCandidateFixture(t, change)
			_, err := f.service.Register(context.Background(), f.owner, f.run.ID, "candidate-1", f.raw)
			requireTeamContextError(t, err, "team_visual_design_candidate_conflict")
		})
	}
}

func TestTeamVisualCandidateRequiresAcceptedSourceAndDocuments(t *testing.T) {
	for name, change := range map[string]func(*teamVisualCandidateFixture){
		"goal":     func(f *teamVisualCandidateFixture) { f.manifest.GoalAnchorDigest = TeamBytesDigest([]byte("wrong")) },
		"snapshot": func(f *teamVisualCandidateFixture) { f.manifest.InputSnapshotID = strings.Repeat("a", 32) },
		"config": func(f *teamVisualCandidateFixture) {
			f.manifest.Scope.ConfigSnapshotDigest = TeamBytesDigest([]byte("wrong"))
		},
		"document_sha": func(f *teamVisualCandidateFixture) {
			f.manifest.States[0].DataFixture.SHA256 = TeamBytesDigest([]byte("wrong"))
		},
		"undeclared_document": func(f *teamVisualCandidateFixture) { f.manifest.States[0].DataFixture.Ref = "file:missing.json" },
		"inactive_project": func(f *teamVisualCandidateFixture) {
			require.NoError(t, f.service.DB.Model(&model.TeamProject{}).Where("id = ?", f.run.ProjectID).Update("active_run_id", "").Error)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTeamVisualCandidateFixture(t)
			change(&f)
			_, err := f.service.Register(context.Background(), f.owner, f.run.ID, "candidate-1", visualDesignJSON(t, f.manifest))
			require.Error(t, err)
			var count int64
			require.NoError(t, f.service.DB.Model(&model.TeamVisualDesignCandidate{}).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}

func TestTeamVisualCandidateTwoConnectionsAndDiskRecovery(t *testing.T) {
	f := newTeamVisualCandidateFixture(t)
	path := filepath.Join(t.TempDir(), "visual-candidates.sqlite")
	open := func() *gorm.DB {
		db, err := gorm.Open(sqlite.Open(path+"?_pragma=busy_timeout(5000)"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		require.NoError(t, err)
		sql, err := db.DB()
		require.NoError(t, err)
		sql.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = sql.Close() })
		return db
	}
	first, second := open(), open()
	require.NoError(t, first.AutoMigrate(&model.TeamRun{}, &model.TeamProject{}, &model.TeamWorkspaceBinding{}, &model.TeamContextReceipt{}, &model.TeamExecutionSnapshot{}, &model.TeamVisualDesignCandidate{}))
	// Transfer only this test's committed source fixture into the real disk
	// database; no production database or global model.DB is read or modified.
	for _, records := range []any{&[]model.TeamRun{}, &[]model.TeamProject{}, &[]model.TeamWorkspaceBinding{}, &[]model.TeamContextReceipt{}, &[]model.TeamExecutionSnapshot{}} {
		require.NoError(t, f.service.DB.Find(records).Error)
		require.NoError(t, first.Create(records).Error)
	}
	type outcome struct {
		value *dto.TeamVisualDesignCandidate
		err   error
	}
	start, done := make(chan struct{}), make(chan outcome, 2)
	for _, db := range []*gorm.DB{first, second} {
		go func(db *gorm.DB) {
			<-start
			value, err := (TeamVisualDesignCandidateService{DB: db}).Register(context.Background(), f.owner, f.run.ID, "concurrent-key", f.raw)
			done <- outcome{value, err}
		}(db)
	}
	close(start)
	a, b := <-done, <-done
	require.NoError(t, a.err)
	require.NoError(t, b.err)
	require.Equal(t, a.value, b.value)
	var count int64
	require.NoError(t, first.Model(&model.TeamVisualDesignCandidate{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	for _, db := range []*gorm.DB{first, second} {
		sql, err := db.DB()
		require.NoError(t, err)
		require.NoError(t, sql.Close())
	}
	read, err := (TeamVisualDesignCandidateService{DB: open()}).Read(context.Background(), f.owner, f.run.ID, a.value.CandidateID)
	require.NoError(t, err)
	require.Equal(t, a.value, read)
}

func TestTeamVisualCandidatePreservesStorageErrors(t *testing.T) {
	for _, table := range []string{"team_projects", "team_execution_snapshots", "team_workspace_bindings", "team_context_receipts"} {
		t.Run(table, func(t *testing.T) {
			f := newTeamVisualCandidateFixture(t)
			sentinel := errors.New("fixture storage unavailable")
			injected := false
			require.NoError(t, f.service.DB.Callback().Query().Before("gorm:query").Register("visual-fixture-storage-error", func(tx *gorm.DB) {
				_, transactional := tx.Statement.ConnPool.(gorm.TxCommitter)
				if transactional && tx.Statement.Table == table {
					injected = true
					tx.AddError(sentinel)
				}
			}))
			_, err := f.service.Register(context.Background(), f.owner, f.run.ID, "storage-failure", f.raw)
			require.True(t, injected)
			require.ErrorIs(t, err, sentinel)
			require.NoError(t, f.service.DB.Callback().Query().Remove("visual-fixture-storage-error"))
			var count int64
			require.NoError(t, f.service.DB.Model(&model.TeamVisualDesignCandidate{}).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}
