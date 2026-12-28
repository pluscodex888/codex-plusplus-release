package controller

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTeamProjectDocumentHTTPRejectsAmbiguousGrantAndForgedAdoption(t *testing.T) {
	// Invalid JSON must be rejected before any registry or DB mutation.
	for _, test := range []struct {
		body    string
		handler gin.HandlerFunc
	}{
		{`{"content":"a","content":"b"}`, ReceiveTeamProjectDocument},
		{`{"adopted_task_ids":["made-up-task"]}`, ReceiveTeamProjectDocument},
		{`{} {}`, ReceiveTeamProjectDocument},
		{`{"confirm_repository_authorization":false,"confirm_repository_authorization":true}`, BindTeamProjectRepository},
		{`{"repository_id":"id","private":true,"remote":"https://attacker.invalid/repo"}`, BindTeamProjectRepository},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(test.body))
		c.Set("id", 1)
		test.handler(c)
		require.Equal(t, 400, w.Code, w.Body.String())
	}
}

func TestTeamProjectDocumentHTTPBinaryRoundTripAndOwnerIsolation(t *testing.T) {
	setupTeamControllerTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamProject{}, &model.TeamProjectRepositoryBinding{}, &model.TeamProjectDocumentVersion{}))
	p := model.TeamProject{ID: "binary-project", OwnerKey: service.TeamBytesDigest([]byte(`[1,""]`)), UserID: 1, TeamID: 1, SourceKey: "binary-source", ProjectKey: "binary"}
	require.NoError(t, model.DB.Create(&p).Error)
	original := []byte{0, 255, 254, 'P', 'D', 'F', '\r', '\n'}
	encoded := base64.StdEncoding.EncodeToString(original)
	body, err := common.Marshal(service.TeamProjectDocumentInput{LogicalPath: "docs/design.pdf", Kind: "design", ContentBase64: &encoded, ContentType: "application/pdf", ContentSHA256: service.TeamBytesDigest(original)})
	require.NoError(t, err)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
	c.Set("id", 1)
	c.Params = gin.Params{{Key: "project_id", Value: p.ID}}
	ReceiveTeamProjectDocument(c)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), encoded)
	var doc model.TeamProjectDocumentVersion
	require.NoError(t, model.DB.Where("project_id = ?", p.ID).First(&doc).Error)
	for _, user := range []int{1, 2} {
		w = httptest.NewRecorder()
		c, _ = gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		c.Set("id", user)
		c.Params = gin.Params{{Key: "project_id", Value: p.ID}, {Key: "document_id", Value: doc.DocumentID}, {Key: "version_id", Value: doc.ID}}
		DownloadTeamProjectDocument(c)
		if user == 2 {
			require.Equal(t, 404, w.Code)
			require.NotContains(t, w.Body.String(), "design.pdf")
			continue
		}
		require.Equal(t, 200, w.Code)
		require.Equal(t, original, w.Body.Bytes())
		require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
		require.Contains(t, w.Header().Get("Content-Disposition"), "attachment")
		require.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	}
	require.NoError(t, model.DB.Model(&model.TeamProjectDocumentVersion{}).Where("id = ?", doc.ID).Update("content", "corrupt").Error)
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	c.Set("id", 1)
	c.Params = gin.Params{{Key: "project_id", Value: p.ID}, {Key: "document_id", Value: doc.DocumentID}, {Key: "version_id", Value: doc.ID}}
	DownloadTeamProjectDocument(c)
	require.Equal(t, 409, w.Code)
}
