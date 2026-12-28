package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTeamCapturedDocumentHTTPUsesFixedOriginalForPreviewHeadAndGet(t *testing.T) {
	setupTeamControllerTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamProject{}, &model.TeamProjectRepositoryBinding{}, &model.TeamProjectDocumentVersion{}, &model.TeamProjectFactCapture{}, &model.TeamProjectFactCaptureSource{}, &model.TeamCaptureProjectDocumentVersion{}))
	identity, err := common.Marshal([]any{1, ""})
	require.NoError(t, err)
	p := model.TeamProject{ID: "fixed-document-project", SourceKey: "fixed-document-source", UserID: 1, OwnerKey: service.TeamBytesDigest(identity), RepositoryBindingID: "fixed-binding"}
	require.NoError(t, model.DB.Create(&p).Error)
	require.NoError(t, model.DB.Create(&model.TeamProjectRepositoryBinding{ID: p.RepositoryBindingID, OwnerKey: p.OwnerKey, ProjectID: p.ID, Private: true, AuthorizationRef: "fixture", State: "authorized", Revision: 1}).Error)
	original := model.TeamDocument("fixed document original")
	doc := model.TeamProjectDocumentVersion{ID: "fixed-version", DocumentID: "fixed-document", OwnerKey: p.OwnerKey, ProjectID: p.ID, Revision: 1, LogicalPath: "docs/design.md", Kind: "design", Content: &original, ContentEncoding: "utf8", Bytes: int64(len(original)), ContentSHA256: service.TeamBytesDigest([]byte(original)), ReceivedAt: 100, AdoptedTaskIDsJSON: "[]"}
	require.NoError(t, model.DB.Create(&doc).Error)
	counts := map[string]int64{}
	sizes := map[string]int64{}
	for _, spec := range model.TeamProjectFactSourceSpecs() {
		counts[spec.Kind] = 0
		sizes[spec.Kind] = 0
		if spec.Kind == "document_versions" {
			counts[spec.Kind] = 1
			sizes[spec.Kind] = int64(len(original))
		}
	}
	countJSON, err := common.Marshal(counts)
	require.NoError(t, err)
	sizeJSON, err := common.Marshal(sizes)
	require.NoError(t, err)
	columns, err := service.TeamProjectFactSourceColumnsDigest()
	require.NoError(t, err)
	cut := model.TeamProjectFactCapture{ID: "fixed-cut", OwnerKey: p.OwnerKey, ProjectID: p.ID, UserID: p.UserID, BindingID: p.RepositoryBindingID, BindingRevision: 1, SchemaVersion: service.TeamProjectFactSchema, SourceColumnsDigest: columns, State: "staged", StagedAt: 100, SourceCountsJSON: model.TeamDocument(countJSON), SourceBytesJSON: model.TeamDocument(sizeJSON)}
	require.NoError(t, model.DB.Create(&cut).Error)
	for _, spec := range model.TeamProjectFactSourceSpecs() {
		require.NoError(t, model.DB.Create(&model.TeamProjectFactCaptureSource{CaptureID: cut.ID, SourceKind: spec.Kind, ExpectedRows: counts[spec.Kind]}).Error)
	}
	stage := model.TeamCaptureProjectDocumentVersion{CaptureID: cut.ID, ID: doc.ID, OwnerKey: &doc.OwnerKey, ProjectID: &doc.ProjectID, DocumentID: &doc.DocumentID, Revision: &doc.Revision, LogicalPath: &doc.LogicalPath, Kind: &doc.Kind, Content: doc.Content, ContentEncoding: &doc.ContentEncoding, ContentSHA256: &doc.ContentSHA256, Bytes: &doc.Bytes, ReceivedAt: &doc.ReceivedAt, AdoptedTaskIDsJSON: &doc.AdoptedTaskIDsJSON}
	require.NoError(t, model.DB.Create(&stage).Error)
	require.NoError(t, model.DB.Model(&model.TeamProjectDocumentVersion{}).Where("id = ?", doc.ID).Updates(map[string]any{"content": "new live content", "bytes": 16, "content_sha256": service.TeamBytesDigest([]byte("new live content"))}).Error)
	for _, tc := range []struct {
		method, query string
		user, status  int
		preview       bool
	}{
		{"GET", "?data_version=fact-documents-v1:fixed-cut", 1, 200, false},
		{"HEAD", "?data_version=fact-documents-v1:fixed-cut", 1, 200, false},
		{"GET", "?data_version=fact-documents-v1:fixed-cut", 1, 200, true},
		{"GET", "?data_version=fact-documents-v1:missing", 1, 404, false},
		{"GET", "?data_version=fact-documents-v1:fixed-cut", 2, 404, false},
		{"GET", "?data_version=fact-documents-v1:fixed-cut&data_version=other", 1, 400, false},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(tc.method, "/"+tc.query, nil)
		c.Set("id", tc.user)
		c.Params = gin.Params{{Key: "project_id", Value: p.ID}, {Key: "document_id", Value: doc.DocumentID}, {Key: "version_id", Value: doc.ID}}
		if tc.preview {
			GetTeamDashboardDocumentBody(c)
		} else {
			DownloadTeamProjectDocument(c)
		}
		require.Equal(t, tc.status, w.Code, w.Body.String())
		if tc.status == 200 {
			require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
			if tc.preview {
				require.Contains(t, w.Body.String(), string(original))
			} else {
				require.Equal(t, doc.ContentSHA256, w.Header().Get("X-Document-SHA256"))
				if tc.method == http.MethodHead {
					require.Empty(t, w.Body.String())
				} else {
					require.Equal(t, string(original), w.Body.String())
				}
			}
		} else {
			require.NotContains(t, w.Body.String(), string(original))
		}
	}
}
