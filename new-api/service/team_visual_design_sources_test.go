package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The source operations use the existing authenticated journal fixtures. Their
// inspect/crop metadata is synthetic: these tests exercise server provenance,
// not native pixel measurement, image display or human approval. The candidate
// belongs to a NEW heavy run adopting that existing project's historical facts.
func registerVisualSourcesFromEarlierRun(t *testing.T, s TeamRunService, owner TeamOwner, sourceRunID string, images []dto.TeamVisualDesignImage) (*dto.TeamVisualDesignCandidate, model.TeamRun) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, s.DB.AutoMigrate(&model.TeamVisualDesignCandidate{}))
	source, err := s.Read(ctx, owner, sourceRunID)
	require.NoError(t, err)
	require.NoError(t, s.Cancel(ctx, owner, sourceRunID))
	require.NoError(t, s.ReconcileQuiescence(ctx, owner, sourceRunID, source.ClientInstanceID))
	var binding model.TeamWorkspaceBinding
	require.NoError(t, s.DB.First(&binding, "id = ?", source.BindingID).Error)
	var receipt model.TeamContextReceipt
	require.NoError(t, s.DB.First(&receipt, "id = ?", binding.LatestReceiptID).Error)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope))
	manifest, _, _ := visualDesignFixture(t)
	manifest.Images = images
	manifest.States = manifest.States[:len(images)]
	manifest.RequirementIDs = manifest.RequirementIDs[:len(images)]
	seen := map[string]bool{}
	for _, file := range envelope.FileContext {
		seen[file.Path] = true
	}
	for i := range manifest.States {
		state := &manifest.States[i]
		state.ReferenceImageID = images[i].ImageID
		for _, doc := range []dto.TeamVisualDesignDocumentRef{state.Environment.Document, state.DataFixture, state.DataLayoutContract, state.LayerSpecification} {
			path := strings.TrimPrefix(doc.Ref, "file:")
			if !seen[path] {
				envelope.FileContext = append(envelope.FileContext, dto.TeamContextFile{Path: path, State: "loaded", Body: path, Digest: TeamBytesDigest([]byte(path))})
				seen[path] = true
			}
		}
	}
	envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = receipt.ID, receipt.Digest, "historical-visual-context"
	envelope.ClientTurnID = "visual-followup"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.ID}
	contextReceipt, err := (TeamContextService{DB: s.DB}).Submit(ctx, owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	config := model.TeamExecutionConfig{SchemaVersion: 1, TeamID: 11, TemplateID: 1, TemplateKey: model.TeamTemplateHeavy, TemplateRevision: 3, ExecutionConfigRevision: 3, Roles: []model.TeamExecutionRole{{RoleKey: model.TeamRoleAssistant, ContractVersion: model.TeamRoleContractVersion, EffectiveModel: "glm-5.3-flash", BaseRole: true}, {RoleKey: model.TeamRoleLeadArt, ContractVersion: model.TeamLeadArtContractVersion, EffectiveModel: "gpt-5.6-sol"}}}
	configRaw := visualDesignJSON(t, config)
	require.NoError(t, s.DB.Create(&model.TeamExecutionSnapshot{ID: 3, TeamID: 11, UserID: owner.UserID, ExecutionConfigRevision: 3, TemplateRevision: 3, ConfigJSON: string(configRaw), Digest: TeamBytesDigest(configRaw)}).Error)
	require.NoError(t, s.DB.Model(&model.Team{}).Where("id = 11").Updates(map[string]any{"execution_config_revision": 3, "template_key": model.TeamTemplateHeavy}).Error)
	accepted, err := s.Start(ctx, owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: contextReceipt.SnapshotID, ClientTurnID: "visual-followup", IdempotencyKey: "visual-followup", Input: []byte(`"查看旧项目设计"`), MaxModelSteps: 8, MaxCostQuota: 10000})
	require.NoError(t, err)
	run, err := s.Read(ctx, owner, accepted.RunID)
	require.NoError(t, err)
	require.NotEqual(t, sourceRunID, run.ID)
	manifest.Scope, manifest.InputSnapshotID, manifest.GoalAnchorDigest = teamVisualCandidateScope(*run), run.InputSnapshotID, run.GoalAnchorDigest
	candidate, err := (TeamVisualDesignCandidateService{DB: s.DB}).Register(ctx, owner, run.ID, "historical-sources", append([]byte(" \r\n"), visualDesignJSON(t, manifest)...))
	require.NoError(t, err)
	return candidate, *run
}

func visualOperationSourcesFixture(t *testing.T) (imageOperationEvidenceFixture, []*model.TeamToolOperation, *dto.TeamVisualDesignCandidate, model.TeamRun) {
	t.Helper()
	f := newImageOperationEvidenceFixture(t)
	var images []dto.TeamVisualDesignImage
	var operations []*model.TeamToolOperation
	for _, tool := range []string{"crop_image", "inspect_image"} {
		request, result := imageOperationSyntheticEvidence(t, tool)
		op := f.admit(t, tool, tool, request)
		require.NoError(t, f.s.RecordToolResult(context.Background(), f.owner, op.ID, "client1", visualDesignJSON(t, result), "completed"))
		require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
		facts := result["facts"].(teamImageOperationFacts)
		file := facts.Source
		if facts.Output != nil {
			file = *facts.Output
		}
		images = append(images, dto.TeamVisualDesignImage{ImageID: tool, ArtifactRef: "artifact:" + op.ID + ":" + file.Path, SHA256: file.SHA256, WidthPX: int64(file.Width), HeightPX: int64(file.Height)})
		operations = append(operations, op)
	}
	candidate, run := registerVisualSourcesFromEarlierRun(t, f.s, f.owner, f.grant.RunID, images)
	return f, operations, candidate, run
}

func TestTeamVisualSourcesHistoricalCropAndImportedInspection(t *testing.T) {
	f, ops, candidate, run := visualOperationSourcesFixture(t)
	s := TeamVisualDesignCandidateService{DB: f.s.DB}
	got, err := s.ReadSources(context.Background(), f.owner, run.ID, candidate.CandidateID)
	require.NoError(t, err)
	require.Equal(t, "team-visual-design-sources/v1", got.Schema)
	require.Equal(t, candidate.RawSHA256, got.ManifestRawSHA256)
	require.Equal(t, candidate.Digest, got.ManifestDigest)
	require.Equal(t, teamVisualCandidateScope(run), got.Scope)
	require.Len(t, got.Images, 2)
	for i, kind := range []string{"crop", "local_inspection"} {
		image := got.Images[i]
		require.Equal(t, kind, image.Producer.Kind)
		require.Equal(t, ops[i].ID, image.Producer.OperationID)
		require.Equal(t, ops[i].ResultDigest, image.Producer.ResultDigest)
		require.Equal(t, f.bundle.Digest, image.Producer.BundleDigest)
		require.Equal(t, f.bundle.InputSnapshotID, image.Producer.InputSnapshotID)
		require.Equal(t, f.grant.RunID, image.Producer.RunID)
		require.Equal(t, f.grant.GrantID, image.Producer.GrantID)
		require.Equal(t, "client1", image.Producer.ClientInstanceID)
		require.Empty(t, image.Producer.ModelStepID)
	}
	require.Equal(t, "references/original.png", got.Images[1].Path)
	require.Equal(t, int64(100), got.Images[1].SizeBytes)
	require.Equal(t, int64(20), got.Images[1].ExpectedWidthPX)
	t.Logf("VISUAL_SOURCES_GOLDEN=%s", visualDesignJSON(t, map[string]any{"candidate": candidate, "sources": got}))
	var source model.TeamRun
	var oldGrant model.TeamGrant
	require.NoError(t, f.s.DB.First(&source, "id = ?", f.grant.RunID).Error)
	require.NoError(t, f.s.DB.First(&oldGrant, "id = ?", f.grant.GrantID).Error)
	require.Equal(t, "canceled", source.State)
	require.Equal(t, "revoked", oldGrant.State)
	require.Greater(t, source.Version, got.Images[0].Producer.PlanVersion)
	// Both the candidate itself and already-complete sources remain readable
	// after the new run stops. Read paths do not re-open a grant or change state.
	require.NoError(t, f.s.Cancel(context.Background(), f.owner, run.ID))
	require.NoError(t, f.s.ReconcileQuiescence(context.Background(), f.owner, run.ID, "client1"))
	var before, after model.TeamRun
	require.NoError(t, f.s.DB.First(&before, "id = ?", run.ID).Error)
	again, err := s.ReadSources(context.Background(), f.owner, run.ID, candidate.CandidateID)
	require.NoError(t, err)
	require.Equal(t, got, again)
	require.NoError(t, f.s.DB.First(&after, "id = ?", run.ID).Error)
	require.Equal(t, before, after)
	for _, table := range []any{&model.TeamTask{}, &model.TeamGrant{}, &model.TeamToolOperation{}, &model.TeamSemanticAcceptance{}} {
		var count int64
		require.NoError(t, f.s.DB.Model(table).Where("run_id = ?", run.ID).Count(&count).Error)
		require.Zero(t, count)
	}
	raw := string(visualDesignJSON(t, got))
	for _, absent := range []string{"approved", "display_receipt", "test_outcome", "grant_token", "source_url"} {
		require.NotContains(t, raw, absent)
	}
}

func TestTeamVisualSourcesGeneratedImageUsesOriginalProviderAndLocalACK(t *testing.T) {
	s, owner, meta, _, image := stagedTeamImageFixture(t)
	require.NoError(t, s.DB.First(&image, "id = ?", image.ID).Error)
	candidate, run := registerVisualSourcesFromEarlierRun(t, s, owner, meta.RunID, []dto.TeamVisualDesignImage{{ImageID: "generated", ArtifactRef: "image-artifact:" + image.ID, SHA256: image.LocalSHA256, WidthPX: 1, HeightPX: 1}})
	view, err := (TeamVisualDesignCandidateService{DB: s.DB}).ReadSources(context.Background(), owner, run.ID, candidate.CandidateID)
	require.NoError(t, err)
	require.Len(t, view.Images, 1)
	got := view.Images[0]
	require.Equal(t, "images", got.Producer.Kind)
	require.Equal(t, image.LocalPath, got.Path)
	require.Equal(t, image.LocalSize, got.SizeBytes)
	require.Equal(t, image.SourceDigest, got.SHA256)
	require.Equal(t, image.StepID, got.Producer.ModelStepID)
	require.Equal(t, image.LocalCommitID, got.Producer.LocalCommitID)
	require.Equal(t, image.ResponseDigest, got.Producer.ResponseDigest)
	require.Equal(t, "base64", got.Producer.SourceKind)
	require.Empty(t, got.Producer.OperationID)
	// Metadata-only storage does not claim it independently decoded dimensions.
	require.Equal(t, int64(1), got.ExpectedWidthPX)
	var step model.TeamModelStep
	require.NoError(t, s.DB.First(&step, "id = ?", image.StepID).Error)
	require.NotContains(t, string(step.ResponseJSON), "iVBOR")
	t.Logf("VISUAL_SOURCES_GOLDEN=%s", visualDesignJSON(t, map[string]any{"candidate": candidate, "sources": view}))
}

func TestTeamVisualSourcesImageJournalFailureAndCommitIdentity(t *testing.T) {
	s, owner, meta, _, image := stagedTeamImageFixture(t)
	require.NoError(t, s.DB.First(&image, "id = ?", image.ID).Error)
	candidate, run := registerVisualSourcesFromEarlierRun(t, s, owner, meta.RunID, []dto.TeamVisualDesignImage{{ImageID: "generated", ArtifactRef: "image-artifact:" + image.ID, SHA256: image.LocalSHA256, WidthPX: 1, HeightPX: 1}})
	reader := TeamVisualDesignCandidateService{DB: s.DB}
	sentinel := errors.New("private image relay journal failure")
	require.NoError(t, s.DB.Callback().Query().Before("gorm:query").Register("visual-image-storage-error", func(db *gorm.DB) {
		if db.Statement.Table == "team_role_relay_attempts" {
			db.AddError(sentinel)
		}
	}))
	got, err := reader.ReadSources(context.Background(), owner, run.ID, candidate.CandidateID)
	require.ErrorIs(t, err, sentinel)
	require.Nil(t, got)
	require.NoError(t, s.DB.Callback().Query().Remove("visual-image-storage-error"))
	for _, commit := range []string{"", "contains space", "line\nbreak", strings.Repeat("c", 129)} {
		require.NoError(t, s.DB.Model(&image).Update("local_commit_id", commit).Error)
		got, err := reader.ReadSources(context.Background(), owner, run.ID, candidate.CandidateID)
		requireTeamContextError(t, err, "team_visual_design_source_unavailable")
		require.Nil(t, got)
	}
}

func TestTeamVisualSourcesRejectsForeignIncompleteOrAlteredOperation(t *testing.T) {
	for name, change := range map[string]func(*testing.T, imageOperationEvidenceFixture, []*model.TeamToolOperation){
		"unknown": func(t *testing.T, f imageOperationEvidenceFixture, ops []*model.TeamToolOperation) {
			require.NoError(t, f.s.DB.Model(ops[0]).Update("state", "unknown").Error)
		},
		"failed": func(t *testing.T, f imageOperationEvidenceFixture, ops []*model.TeamToolOperation) {
			require.NoError(t, f.s.DB.Model(ops[1]).Update("state", "failed").Error)
		},
		"result_digest": func(t *testing.T, f imageOperationEvidenceFixture, ops []*model.TeamToolOperation) {
			require.NoError(t, f.s.DB.Model(ops[0]).Update("result_digest", strings.Repeat("f", 64)).Error)
		},
		"request_digest": func(t *testing.T, f imageOperationEvidenceFixture, ops []*model.TeamToolOperation) {
			require.NoError(t, f.s.DB.Model(ops[0]).Update("request_digest", strings.Repeat("f", 64)).Error)
		},
		"grant_epoch": func(t *testing.T, f imageOperationEvidenceFixture, ops []*model.TeamToolOperation) {
			require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", ops[0].GrantID).Update("worker_epoch", 999).Error)
		},
		"source_owner": func(t *testing.T, f imageOperationEvidenceFixture, ops []*model.TeamToolOperation) {
			require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", ops[0].RunID).Update("owner_key", "other").Error)
		},
		"source_project": func(t *testing.T, f imageOperationEvidenceFixture, ops []*model.TeamToolOperation) {
			require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", ops[0].RunID).Update("project_id", strings.Repeat("f", 32)).Error)
		},
		"source_workspace": func(t *testing.T, f imageOperationEvidenceFixture, ops []*model.TeamToolOperation) {
			require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", ops[0].RunID).Update("workspace_epoch", "other").Error)
		},
		"snapshot_owner": func(t *testing.T, f imageOperationEvidenceFixture, ops []*model.TeamToolOperation) {
			require.NoError(t, f.s.DB.Model(&model.TeamContextReceipt{}).Where("id = ?", f.bundle.InputSnapshotID).Update("answer_user_id", "other").Error)
		},
		"bundle_digest": func(t *testing.T, f imageOperationEvidenceFixture, ops []*model.TeamToolOperation) {
			require.NoError(t, f.s.DB.Model(&model.TeamRoleBundleRecord{}).Where("task_id = ?", ops[0].TaskID).Update("digest", strings.Repeat("f", 64)).Error)
		},
		"source_missing": func(t *testing.T, f imageOperationEvidenceFixture, ops []*model.TeamToolOperation) {
			require.NoError(t, f.s.DB.Delete(ops[1]).Error)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, ops, candidate, run := visualOperationSourcesFixture(t)
			change(t, f, ops)
			got, err := (TeamVisualDesignCandidateService{DB: f.s.DB}).ReadSources(context.Background(), f.owner, run.ID, candidate.CandidateID)
			requireTeamContextError(t, err, "team_visual_design_source_unavailable")
			require.Nil(t, got)
		})
	}
}

func TestTeamVisualSourcesCandidateIdentityAndStorageFailure(t *testing.T) {
	f, _, candidate, run := visualOperationSourcesFixture(t)
	s := TeamVisualDesignCandidateService{DB: f.s.DB}
	for _, owner := range []TeamOwner{{UserID: 2, AnswerUserID: f.owner.AnswerUserID}, {UserID: f.owner.UserID, AnswerUserID: "other"}} {
		_, err := s.ReadSources(context.Background(), owner, run.ID, candidate.CandidateID)
		requireTeamContextError(t, err, "team_visual_design_candidate_not_found")
	}
	sentinel := errors.New("fixture storage failure")
	for _, table := range []string{"team_tool_operations", "team_role_bundle_records", "team_context_receipts"} {
		t.Run(table, func(t *testing.T) {
			require.NoError(t, f.s.DB.Callback().Query().Before("gorm:query").Register("visual-source-storage-error", func(db *gorm.DB) {
				if db.Statement.Table == table {
					db.AddError(sentinel)
				}
			}))
			defer func() { require.NoError(t, f.s.DB.Callback().Query().Remove("visual-source-storage-error")) }()
			got, err := s.ReadSources(context.Background(), f.owner, run.ID, candidate.CandidateID)
			require.ErrorIs(t, err, sentinel)
			require.Nil(t, got)
		})
	}
}
