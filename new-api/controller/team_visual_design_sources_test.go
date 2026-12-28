package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func visualSourcesControllerRouter(owner service.TeamOwner) *gin.Engine {
	r := visualCandidateControllerRouter(owner)
	r.GET("/runs/:run_id/visual-design-candidates/:candidate_id/sources", GetTeamVisualDesignCandidateSources)
	return r
}

// The HTTP test seeds a consistent historical journal in the fixture database;
// service tests separately admit and complete real operation/Images journals.
// No native file inspection, model call or visual approval occurs here.
func TestTeamVisualSourcesControllerReturnsProjectionAndStableStorageError(t *testing.T) {
	owner, run, raw := visualCandidateControllerFixture(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.TeamTask{}, &model.TeamGrant{}, &model.TeamRoleBundleRecord{}, &model.TeamToolOperation{}))
	marshal := func(v any) []byte { b, err := common.Marshal(v); require.NoError(t, err); return b }
	digest := func(v any) string { d, err := service.TeamJSONDigest(marshal(v)); require.NoError(t, err); return d }
	var manifest dto.TeamVisualDesignManifest
	require.NoError(t, common.Unmarshal(raw, &manifest))
	opID, taskID, grantID := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)
	image := &manifest.Images[0]
	image.ArtifactRef, image.WidthPX, image.HeightPX = "artifact:"+opID+":design/reference.png", 20, 10
	candidate, err := (service.TeamVisualDesignCandidateService{DB: db}).Register(t.Context(), owner, run.ID, "http-sources", marshal(manifest))
	require.NoError(t, err)
	var receipt model.TeamContextReceipt
	require.NoError(t, db.First(&receipt, "id = ?", run.InputSnapshotID).Error)
	bundle := service.TeamRoleBundle{SchemaVersion: 1, RunID: run.ID, TaskID: taskID, ProjectID: run.ProjectID, InputSnapshotID: receipt.ID, InputDigest: receipt.Digest, WorkspaceEpoch: run.WorkspaceEpoch, RoleSnapshot: model.TeamExecutionRole{RoleKey: model.TeamRoleAssistant}, AllowedTools: []string{"inspect_image"}, Ready: true}
	bundle.Digest = digest(bundle)
	request := model.TeamDocument(marshal(map[string]any{"path": "design/reference.png", "expected_sha256": image.SHA256}))
	result := map[string]any{"success": true, "artifacts": []any{}, "facts": map[string]any{"schema": "team-image-operation/v1", "operation": "inspect_image", "source": map[string]any{"path": "design/reference.png", "sha256": image.SHA256, "mime_type": "image/png", "size_bytes": 100, "width": 20, "height": 10, "has_transparency": false, "alpha_min": 255, "alpha_max": 255, "color_space": "unknown"}, "preview": map[string]any{"sha256": service.TeamBytesDigest([]byte("fixture preview")), "mime_type": "image/png", "size_bytes": 80, "width": 20, "height": 10, "source_sha256": image.SHA256, "transform": "nearest-neighbor-fit-256/v1"}}}
	requestDigest, err := service.TeamJSONDigest([]byte(request))
	require.NoError(t, err)
	for _, row := range []any{
		&model.TeamTask{ID: taskID, RunID: run.ID, TaskKey: "historical-inspect", RoleKey: model.TeamRoleAssistant, PlanVersion: 1, WorkerEpoch: 1, State: "completed"},
		&model.TeamGrant{ID: grantID, RunID: run.ID, TaskID: taskID, RunVersion: 1, WorkerEpoch: 1, State: "revoked"},
		&model.TeamRoleBundleRecord{ID: strings.Repeat("d", 32), RunID: run.ID, TaskID: taskID, InputSnapshotID: receipt.ID, RunVersion: 1, WorkerEpoch: 1, Digest: bundle.Digest, Content: model.TeamDocument(marshal(bundle))},
		&model.TeamToolOperation{ID: opID, RunID: run.ID, TaskID: taskID, GrantID: grantID, OperationKey: "historical-inspection", ToolName: "inspect_image", RequestJSON: &request, RequestDigest: requestDigest, ResultJSON: model.TeamDocument(marshal(result)), ResultDigest: digest(result), State: "completed"},
	} {
		require.NoError(t, db.Create(row).Error)
	}
	path := "/runs/" + run.ID + "/visual-design-candidates/" + candidate.CandidateID + "/sources"
	w := httptest.NewRecorder()
	visualSourcesControllerRouter(owner).ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var response struct {
		Success bool                        `json:"success"`
		Data    dto.TeamVisualDesignSources `json:"data"`
	}
	require.NoError(t, common.DecodeJsonStrict(w.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.Equal(t, candidate.CandidateID, response.Data.CandidateID)
	require.Equal(t, candidate.RawSHA256, response.Data.ManifestRawSHA256)
	require.Equal(t, manifest.Scope, response.Data.Scope)
	require.Len(t, response.Data.Images, 1)
	require.Equal(t, "local_inspection", response.Data.Images[0].Producer.Kind)
	require.Equal(t, opID, response.Data.Images[0].Producer.OperationID)
	require.Equal(t, int64(100), response.Data.Images[0].SizeBytes)
	for _, absent := range []string{"approved", "grant_token", "RequestJSON", "facts", "source_url"} {
		require.NotContains(t, w.Body.String(), absent)
	}
	for _, table := range []string{"team_tool_operations", "team_role_bundle_records", "team_context_receipts"} {
		t.Run(table, func(t *testing.T) {
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register("visual-http-storage-error", func(query *gorm.DB) {
				if query.Statement.Table == table {
					query.AddError(errors.New("PRIVATE-storage-password-example"))
				}
			}))
			defer func() { require.NoError(t, db.Callback().Query().Remove("visual-http-storage-error")) }()
			failed := httptest.NewRecorder()
			visualSourcesControllerRouter(owner).ServeHTTP(failed, httptest.NewRequest(http.MethodGet, path, nil))
			require.Equal(t, http.StatusServiceUnavailable, failed.Code, failed.Body.String())
			require.JSONEq(t, `{"error":{"code":"team_storage_unavailable","message":"team state is temporarily unavailable","request_id":"","retryable":true}}`, failed.Body.String())
			require.NotContains(t, failed.Body.String(), "PRIVATE")
		})
	}
	var after model.TeamRun
	require.NoError(t, db.First(&after, "id = ?", run.ID).Error)
	require.Equal(t, run, after)
}

func TestTeamVisualSourcesControllerRejectsBodiesBeforeStorage(t *testing.T) {
	owner := service.TeamOwner{UserID: 1, AnswerUserID: "owner"}
	path := "/runs/" + strings.Repeat("1", 32) + "/visual-design-candidates/" + strings.Repeat("2", 32) + "/sources"
	for _, length := range []int64{0, -1, 2} {
		req := httptest.NewRequest(http.MethodGet, path, strings.NewReader("{}"))
		req.ContentLength = length
		w := httptest.NewRecorder()
		visualSourcesControllerRouter(owner).ServeHTTP(w, req)
		require.Equal(t, 400, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "team_visual_design_invalid")
	}
	req := httptest.NewRequest(http.MethodGet, path, visualCandidateReadFailure{})
	w := httptest.NewRecorder()
	visualSourcesControllerRouter(owner).ServeHTTP(w, req)
	require.Equal(t, 400, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), "private transport failure")
}

func TestTeamVisualSourcesControllerUnprovenAndForeignCandidatesDoNotMutate(t *testing.T) {
	owner, run, raw := visualCandidateControllerFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamImageArtifact{}))
	candidate, err := (service.TeamVisualDesignCandidateService{DB: model.DB}).Register(t.Context(), owner, run.ID, "source-controller", raw)
	require.NoError(t, err)
	var beforeCandidate model.TeamVisualDesignCandidate
	require.NoError(t, model.DB.First(&beforeCandidate, "id = ?", candidate.CandidateID).Error)
	for _, tc := range []struct {
		name, runID, candidateID string
		owner                    service.TeamOwner
		status                   int
		code                     string
	}{
		{"unproven image", run.ID, candidate.CandidateID, owner, 409, "team_visual_design_source_unavailable"},
		{"missing authentication", run.ID, candidate.CandidateID, service.TeamOwner{}, 401, "team_auth_required"},
		{"foreign New API owner", run.ID, candidate.CandidateID, service.TeamOwner{UserID: owner.UserID + 1, AnswerUserID: owner.AnswerUserID}, 404, "team_visual_design_candidate_not_found"},
		{"foreign Answer owner", run.ID, candidate.CandidateID, service.TeamOwner{UserID: owner.UserID, AnswerUserID: "other"}, 404, "team_visual_design_candidate_not_found"},
		{"foreign run", strings.Repeat("e", 32), candidate.CandidateID, owner, 404, "team_visual_design_candidate_not_found"},
		{"unknown candidate", run.ID, strings.Repeat("f", 32), owner, 404, "team_visual_design_candidate_not_found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/runs/"+tc.runID+"/visual-design-candidates/"+tc.candidateID+"/sources?user_id=1", nil)
			req.Header.Set("X-Answer-User-Id", owner.AnswerUserID)
			w := httptest.NewRecorder()
			visualSourcesControllerRouter(tc.owner).ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), tc.code)
			require.NotContains(t, w.Body.String(), "manifest_raw")
			require.NotContains(t, w.Body.String(), "image-artifact:")
		})
	}
	var afterRun model.TeamRun
	require.NoError(t, model.DB.First(&afterRun, "id = ?", run.ID).Error)
	require.Equal(t, run, afterRun)
	var afterCandidate model.TeamVisualDesignCandidate
	require.NoError(t, model.DB.First(&afterCandidate, "id = ?", candidate.CandidateID).Error)
	require.Equal(t, beforeCandidate, afterCandidate)
	// Sources is independent; a failed projection does not change the original
	// candidate DTO, its raw manifest bytes or its unapproved proof state.
	read := httptest.NewRecorder()
	visualSourcesControllerRouter(owner).ServeHTTP(read, httptest.NewRequest(http.MethodGet, "/runs/"+run.ID+"/visual-design-candidates/"+candidate.CandidateID, nil))
	require.Equal(t, 200, read.Code, read.Body.String())
	var body struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, common.Unmarshal(read.Body.Bytes(), &body))
	require.Len(t, body.Data, 10)
	require.Equal(t, string(raw), body.Data["manifest_raw"])
	require.Equal(t, "requires_trusted_source", body.Data["proof_state"])
	for _, table := range []any{&model.TeamGrant{}, &model.TeamToolOperation{}, &model.TeamSemanticAcceptance{}} {
		require.False(t, model.DB.Migrator().HasTable(table))
	}
}
