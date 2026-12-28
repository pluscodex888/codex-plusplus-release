package controller

import (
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

func TestTeamLoopHTTPRejectsAmbiguousAndForgedAuthority(t *testing.T) {
	for _, body := range []string{`{"observations":[],"observations":[]}`, `{"execution_authority":true}`, `{} {}`, strings.Repeat("x", 2*1024*1024+1)} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		c.Set("id", 1)
		ReceiveTeamLoopObservations(c)
		require.Equal(t, 400, w.Code)
	}
}

func TestTeamLoopHTTPRegisterReadAndOwnerIsolation(t *testing.T) {
	setupTeamControllerTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamProject{}, &model.TeamProjectDocumentVersion{}, &model.TeamLoopWorkflow{}, &model.TeamLoopObservationRecord{}, &model.TeamLoopCheckReceipt{}, &model.TeamLoopPersistentFinding{}))
	require.NoError(t, model.DB.Create(&model.TeamProject{ID: "loop-project", OwnerKey: service.TeamBytesDigest([]byte(`[1,""]`)), UserID: 1, SourceKey: "loop-source", AIEnabled: true}).Error)
	input := service.TeamLoopObservationInput{SourceGitCommit: strings.Repeat("a", 40), Observations: []service.TeamLoopObservation{{EventID: "event-one", ParentStage: "release", Node: "install", NodeOrdinal: 1, AttemptID: "attempt-one", Action: "install", Outcome: "failed", FailureCode: "test_failure", RelevantInputDigest: strings.Repeat("b", 64), OccurredAt: 100, EvidenceRefs: []string{"docs/evidence.json"}}}}
	body, err := common.Marshal(input)
	require.NoError(t, err)
	for _, user := range []int{1, 2} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("id", user)
		c.Params = gin.Params{{Key: "project_id", Value: "loop-project"}, {Key: "workflow_key", Value: "release"}}
		c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
		ReceiveTeamLoopObservations(c)
		if user == 2 {
			require.Equal(t, 404, w.Code)
			continue
		}
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), `"execution_authority":false`)
		require.Contains(t, w.Body.String(), "not_independently_verified")
	}
	for _, user := range []int{1, 2} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("id", user)
		c.Params = gin.Params{{Key: "project_id", Value: "loop-project"}, {Key: "workflow_key", Value: "release"}}
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		GetTeamLoopObservationStatus(c)
		if user == 2 {
			require.Equal(t, 404, w.Code)
			require.NotContains(t, w.Body.String(), "event-one")
			continue
		}
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), `"status":"overdue"`)
		require.Contains(t, w.Body.String(), `"observation_due_at":`)
		require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
	}
}
