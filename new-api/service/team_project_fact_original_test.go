package service

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamFactOriginalAllSourcesExactBytesAndCanonicalAgreement(t *testing.T) {
	s, p := teamFactCaptureFixture(t)
	ctx := context.Background()
	original := []byte{'a', 0, '\r', '\n', 0xff, 0xfe, 'z'}
	documentBody := model.TeamDocument("# 原件\r\n")
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Updates(map[string]any{"result_json": string(original), "specification": nil, "waiting_reason": "", "updated_at": 12345, "active_duration_ms": int64(9007199254740993)}).Error)
	rows := []any{
		&model.TeamTaskDependency{ID: 1, RunID: "run-a", TaskID: "task-b", DependsOnID: "task-a"},
		&model.TeamRoleSubmission{ID: "submission-a", RunID: "run-a", TaskID: "task-a", ResultJSON: " role result ", ValidationJSON: " validation "},
		&model.TeamSemanticAcceptance{ID: "acceptance-a", RunID: "run-a", SubmissionID: "submission-a", EvidenceJSON: " decision evidence "},
		&model.TeamTaskResultReviewEpisode{ID: "review-a", OwnerKey: p.OwnerKey, ProjectID: p.ID, RunID: "run-a", TaskID: "task-a", EpisodeKey: "review-a", DecisionJSON: " expert feedback ", AssistantDispositionJSON: " disposition "},
		&model.TeamProjectDocumentVersion{ID: "document-version-a", OwnerKey: p.OwnerKey, ProjectID: p.ID, DocumentID: "document-a", LogicalPath: "design/项目.md", Revision: 1, Content: &documentBody, ContentEncoding: "utf8", DataVersion: "prior-version", ArchiveGitCommit: strings.Repeat("a", 40), ObjectRef: "original-reference"},
		&model.TeamToolOperation{ID: "tool-a", RunID: "run-a", TaskID: "task-a", OperationKey: "tool-a", ResultJSON: " tool result "},
		&model.TeamGap{ID: "gap-a", RunID: "run-a", TaskID: "task-a", EvidenceJSON: " unresolved evidence "},
		&model.TeamExpertEscalation{ID: "expert-a", OwnerKey: p.OwnerKey, ProjectID: p.ID, RunID: "run-a", SourceTaskID: "task-a", ResultRef: "expert-exact-ref"},
		&model.TeamModelStep{ID: "step-a", RunID: "run-a", TaskID: "task-a", Sequence: 1, State: "sent"},
		&model.TeamRunEvent{ID: 9007199254740993, RunID: "run-a", Sequence: 1, Payload: " {\"event\": 1}\r\n"},
	}
	for _, row := range rows {
		require.NoError(t, s.DB.Create(row).Error)
	}
	cut, err := s.Capture(ctx, p.UserID, p.ID, "all-original-fields")
	require.NoError(t, err)
	pages := TeamProjectFactPageService{DB: s.DB, Now: s.Now}
	cut = teamFactPagesFinish(t, pages, p, cut.ID, 128)
	seen := map[string]map[string]teamFactOriginalRow{}
	for _, spec := range model.TeamProjectFactSourceSpecs() {
		segment, e := pages.readOriginalSegment(ctx, p.UserID, p.ID, cut.ID, spec.Kind, 0, 0)
		require.NoError(t, e, spec.Kind)
		require.True(t, segment.PageComplete, spec.Kind)
		require.NotEmpty(t, segment.Rows, spec.Kind)
		seen[spec.Kind] = map[string]teamFactOriginalRow{}
		for _, row := range segment.Rows {
			require.Len(t, row.Fields, len(spec.Columns), spec.Kind)
			seen[spec.Kind][row.ID] = row
			canonical, _, _, e := teamFactPageRow(ctx, s.DB, spec, cut.ID, row.ID, teamFactPageReadLimit)
			require.NoError(t, e)
			assert.Equal(t, canonical.RowDigest, row.CanonicalDigest, spec.Kind)
		}
	}
	require.Len(t, seen, 15)
	field := func(kind, id, name string) teamFactOriginalField {
		for _, f := range seen[kind][id].Fields {
			if f.Column == name {
				return f
			}
		}
		t.Fatalf("missing original %s/%s/%s", kind, id, name)
		return teamFactOriginalField{}
	}
	assert.Equal(t, original, field("tasks", "task-a", "result_json").Value)
	assert.True(t, field("tasks", "task-a", "specification").Null)
	assert.False(t, field("tasks", "task-a", "waiting_reason").Null)
	assert.Empty(t, field("tasks", "task-a", "waiting_reason").Value)
	assert.Equal(t, "9007199254740993", field("tasks", "task-a", "active_duration_ms").Scalar)
	assert.Equal(t, "9007199254740993", field("run_events", "9007199254740993", "id").Scalar)
	assert.Equal(t, "12345", field("tasks", "task-a", "updated_at").Scalar, "canonical exclusion must not erase source data")
	assert.Equal(t, []byte("verified"), field("repository_bindings", "repo-a", "state").Value, "business normalization must not rewrite original")
	assert.Equal(t, []byte("prior-version"), field("document_versions", "document-version-a", "data_version").Value)
	assert.Equal(t, []byte("original-reference"), field("document_versions", "document-version-a", "object_ref").Value)
	assert.Equal(t, []byte("# 原件\r\n"), field("document_versions", "document-version-a", "content").Value)
	assert.Equal(t, []byte(" expert feedback "), field("result_review_episodes", "review-a", "decision_json").Value)
	segment, err := pages.readOriginalSegment(ctx, p.UserID, p.ID, cut.ID, "tasks", 0, 0)
	require.NoError(t, err)
	encoded, err := common.Marshal(segment)
	require.NoError(t, err)
	var decoded teamFactOriginalSegment
	require.NoError(t, common.DecodeJsonStrict(encoded, &decoded))
	assert.Equal(t, *segment, decoded, "JSON must preserve bytes including invalid UTF-8")
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Updates(map[string]any{"result_json": "new live", "updated_at": 99999}).Error)
	again, err := pages.readOriginalSegment(ctx, p.UserID, p.ID, cut.ID, "tasks", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, segment, again)
}

func TestTeamFactOriginalSegmentResumesWithoutTruncation(t *testing.T) {
	s, p := teamFactCaptureFixture(t)
	ctx := context.Background()
	body := strings.Repeat("x", 3<<20)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ?", "run-a").Update("result_json", body).Error)
	cut, err := s.Capture(ctx, p.UserID, p.ID, "original-segments")
	require.NoError(t, err)
	pages := TeamProjectFactPageService{DB: s.DB, Now: s.Now}
	teamFactPagesFinish(t, pages, p, cut.ID, 128)
	first, err := pages.readOriginalSegment(ctx, p.UserID, p.ID, cut.ID, "tasks", 0, 0)
	require.NoError(t, err)
	require.Len(t, first.Rows, 1)
	assert.False(t, first.PageComplete)
	second, err := pages.readOriginalSegment(ctx, p.UserID, p.ID, cut.ID, "tasks", 0, first.Next)
	require.NoError(t, err)
	require.Len(t, second.Rows, 1)
	assert.True(t, second.PageComplete)
	assert.Equal(t, []string{"task-a", "task-b"}, []string{first.Rows[0].ID, second.Rows[0].ID})
	for _, segment := range []*teamFactOriginalSegment{first, second} {
		for _, f := range segment.Rows[0].Fields {
			if f.Column == "result_json" {
				assert.Equal(t, []byte(body), f.Value)
			}
		}
	}
	_, err = pages.readOriginalSegment(ctx, p.UserID, p.ID, cut.ID, "tasks", 0, second.Next)
	assert.EqualError(t, err, "team_fact_original_position_invalid")
}

func TestTeamFactOriginalRejectsChangedMissingUnauthorizedAndOversize(t *testing.T) {
	for _, scenario := range []string{"changed", "missing", "foreign", "revoked", "canceled", "oversize", "source", "position"} {
		t.Run(scenario, func(t *testing.T) {
			s, p := teamFactCaptureFixture(t)
			ctx := context.Background()
			cut, err := s.Capture(ctx, p.UserID, p.ID, "guard-"+scenario)
			require.NoError(t, err)
			pages := TeamProjectFactPageService{DB: s.DB, Now: s.Now}
			teamFactPagesFinish(t, pages, p, cut.ID, 128)
			user, source, offset := p.UserID, "tasks", 0
			switch scenario {
			case "changed":
				require.NoError(t, s.DB.Model(&model.TeamCaptureTask{}).Where("capture_id = ? AND id = ?", cut.ID, "task-a").Update("specification", "changed").Error)
			case "missing":
				require.NoError(t, s.DB.Where("capture_id = ? AND id = ?", cut.ID, "task-a").Delete(&model.TeamCaptureTask{}).Error)
			case "foreign":
				user++
			case "revoked":
				require.NoError(t, s.DB.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ?", p.RepositoryBindingID).Update("state", "revoked").Error)
			case "canceled":
				require.NoError(t, s.DB.Model(&model.TeamProjectFactCapture{}).Where("id = ?", cut.ID).Update("cancel_requested", true).Error)
			case "oversize":
				require.NoError(t, s.DB.Model(&model.TeamCaptureTask{}).Where("capture_id = ? AND id = ?", cut.ID, "task-a").Update("specification", strings.Repeat("x", int(teamFactPageCellLimit)+1)).Error)
			case "source":
				source = "tasks; DROP TABLE team_tasks"
			case "position":
				offset = -1
			}
			result, err := pages.readOriginalSegment(ctx, user, p.ID, cut.ID, source, 0, offset)
			require.Error(t, err)
			assert.Nil(t, result)
			if scenario == "oversize" {
				assert.EqualError(t, err, "team_fact_original_cell_capacity")
			}
			if scenario == "changed" {
				assert.EqualError(t, err, "team_fact_original_canonical_mismatch")
			}
		})
	}
}

func TestTeamFactOriginalPreparedEncryptedAndRetryReusesDurableObject(t *testing.T) {
	s, p, cut, store := executionArchiveFixture(t)
	ctx := context.Background()
	teamFactPagesFinish(t, TeamProjectFactPageService{DB: s.DB, Now: s.Now}, p, cut.ID, 128)
	prepared, err := s.prepareFactOriginalSegment(ctx, p.UserID, p.ID, cut.ID, "tasks", 0, 0)
	require.NoError(t, err)
	require.Equal(t, "encrypted-chunks-v1", prepared.Archive.Encoding)
	stream, err := store.OpenStream(ctx, p.OwnerKey, p.ID, prepared.Archive.ObjectRef, 0, -1)
	require.NoError(t, err)
	body, err := io.ReadAll(stream)
	require.NoError(t, err)
	require.NoError(t, stream.Close())
	var original teamFactOriginalSegment
	require.NoError(t, common.DecodeJsonStrict(body, &original))
	var found bool
	for _, row := range original.Rows {
		for _, field := range row.Fields {
			if row.ID == "task-a" && field.Column == "result_json" {
				found = true
				assert.Equal(t, []byte(` {"password":"fixture-secret-original"} `), field.Value)
			}
		}
	}
	require.True(t, found)
	session, err := store.PrepareArchive(ctx, p.OwnerKey, p.ID, prepared.Archive.ObjectRef)
	require.NoError(t, err)
	for _, file := range prepared.Archive.Files {
		raw, e := session.ReadFile(ctx, file.Path)
		require.NoError(t, e)
		assert.False(t, bytes.Contains(raw, []byte("fixture-secret-original")))
		assert.False(t, bytes.Contains(raw, []byte("result_json")))
		assert.Equal(t, file.SHA256, TeamBytesDigest(raw))
	}
	var before, after int64
	require.NoError(t, s.DB.Model(&model.TeamProjectBlobObject{}).Count(&before).Error)
	// Simulate losing the caller receipt: a new service instance resumes the
	// same immutable segment without a caller cache or outer transaction.
	again := TeamProjectArchiveService{DB: s.DB, Now: s.Now, Registry: s.Registry, BlobStore: store}
	replayed, err := again.prepareFactOriginalSegment(ctx, p.UserID, p.ID, cut.ID, "tasks", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, prepared, replayed)
	require.NoError(t, s.DB.Model(&model.TeamProjectBlobObject{}).Count(&after).Error)
	assert.Equal(t, before, after)
	require.NoError(t, s.DB.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ?", p.RepositoryBindingID).Update("state", "revoked").Error)
	_, err = again.prepareFactOriginalSegment(ctx, p.UserID, p.ID, cut.ID, "tasks", 0, 0)
	assert.Error(t, err)
}
