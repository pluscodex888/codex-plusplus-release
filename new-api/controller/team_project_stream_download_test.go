package controller

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamProjectObjectDownloadHTTPIntegrityRangeAndOwner(t *testing.T) {
	setupTeamControllerTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamProject{}, &model.TeamProjectDocumentVersion{}, &model.TeamProjectBlobObject{}, &model.TeamProjectBlobChunk{}, &model.TeamProjectGitInventory{}, &model.TeamProjectGitInventoryPage{}, &model.TeamProjectGitTreeSpool{}))
	root, err := os.MkdirTemp(os.TempDir(), "team-download-http-r481-")
	require.NoError(t, err)
	t.Logf("retained_runtime=%s creator=controller/team_project_stream_download_test.go", root)
	config, err := common.Marshal(map[string]any{"schema": "team.project.object.store.v1", "root": filepath.Join(root, "objects"), "max_object_bytes": 16 << 20, "project_quota_bytes": 32 << 20, "total_quota_bytes": 64 << 20, "reserve_bytes": 64 << 20})
	require.NoError(t, err)
	configPath := filepath.Join(root, "store.json")
	require.NoError(t, os.WriteFile(configPath, config, 0600))
	t.Setenv("TEAM_PROJECT_OBJECT_STORE_CONFIG", configPath)
	t.Setenv("TEAM_PROJECT_OBJECT_KEYRING_FILE", "")
	store, err := service.ConfiguredTeamProjectBlobStore(model.DB)
	require.NoError(t, err)
	p := model.TeamProject{ID: "stream-project", OwnerKey: service.TeamBytesDigest([]byte(`[1,""]`)), SourceKey: "stream-source", UserID: 1, TeamID: 1}
	require.NoError(t, model.DB.Create(&p).Error)
	// Explicitly non-sensitive raw fixture. Protected restoration is separately
	// tested against the real cipher/keyring implementation in service tests.
	body := bytes.Repeat([]byte("unchanged document bytes\r\n"), 400000)
	require.Greater(t, len(body), 8<<20)
	receipt, err := store.Receive(context.Background(), service.TeamProjectBlobSource{OwnerKey: p.OwnerKey, ProjectID: p.ID, BindingID: "fixture-binding", BindingRevision: 1, Kind: "project_document", ID: "document", Version: "v1", Bytes: int64(len(body)), ExpectedSHA256: service.TeamBytesDigest(body)}, bytes.NewReader(body), 4)
	require.NoError(t, err)
	require.Equal(t, "sealed", receipt.State)
	doc := model.TeamProjectDocumentVersion{ID: "stream-version", DocumentID: "stream-document", OwnerKey: p.OwnerKey, ProjectID: p.ID, LogicalPath: "docs/原件.pdf", ContentEncoding: "object-v1", ObjectRef: receipt.ObjectRef, Bytes: receipt.Bytes, ContentSHA256: receipt.PlainSHA256, ReceivedAt: receipt.SealedAt, Revision: 1}
	require.NoError(t, model.DB.Create(&doc).Error)
	for _, tc := range []struct {
		name, method, rangeValue, ifRange string
		user, status                      int
		start, length                     int
	}{
		{"full", "GET", "", "", 1, 200, 0, len(body)},
		{"head", "HEAD", "", "", 1, 200, 0, 0},
		{"cross-chunk", "GET", "bytes=4194297-4194316", "", 1, 206, 4194297, 20},
		{"suffix", "GET", "bytes=-9", "", 1, 206, len(body) - 9, 9},
		{"open-end", "GET", "bytes=" + strconv.Itoa(len(body)-5) + "-", "", 1, 206, len(body) - 5, 5},
		{"out-of-range", "GET", "bytes=" + strconv.Itoa(len(body)) + "-", "", 1, 416, 0, -1},
		{"multiple-ranges", "GET", "bytes=0-1,4-5", "", 1, 416, 0, -1},
		{"stale-if-range", "GET", "bytes=0-1", `"old-version"`, 1, 200, 0, len(body)},
		{"other-owner", "GET", "", "", 2, 404, 0, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(tc.method, "/", nil)
			c.Request.Header.Set("Range", tc.rangeValue)
			c.Request.Header.Set("If-Range", tc.ifRange)
			c.Set("id", tc.user)
			c.Params = gin.Params{{Key: "project_id", Value: p.ID}, {Key: "document_id", Value: doc.DocumentID}, {Key: "version_id", Value: doc.ID}}
			DownloadTeamProjectDocument(c)
			assert.Equal(t, tc.status, w.Code, w.Body.String())
			assert.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
			if tc.status < 300 {
				if tc.method == "HEAD" {
					assert.Empty(t, w.Body.Bytes())
				} else {
					assert.Equal(t, body[tc.start:tc.start+tc.length], w.Body.Bytes())
				}
				assert.Equal(t, doc.ContentSHA256, w.Header().Get("X-Document-SHA256"))
				assert.Contains(t, w.Header().Get("Content-Disposition"), "attachment")
				expectedLength := tc.length
				if tc.method == "HEAD" {
					expectedLength = len(body)
				}
				assert.Equal(t, strconv.Itoa(expectedLength), w.Header().Get("Content-Length"))
			} else {
				assert.NotContains(t, w.Body.String(), "unchanged document bytes")
			}
		})
	}
	// A receipt pointing at a different digest cannot export those bytes.
	require.NoError(t, model.DB.Model(&doc).Update("content_sha256", service.TeamBytesDigest([]byte("wrong"))).Error)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/", nil)
	c.Set("id", 1)
	c.Params = gin.Params{{Key: "project_id", Value: p.ID}, {Key: "document_id", Value: doc.DocumentID}, {Key: "version_id", Value: doc.ID}}
	DownloadTeamProjectDocument(c)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.NotContains(t, w.Body.String(), "unchanged document bytes")
}
