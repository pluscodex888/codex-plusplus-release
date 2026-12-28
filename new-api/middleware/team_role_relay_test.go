package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamRoleRelayOrdinaryBodyUnchangedAndGateRedacts(t *testing.T) {
	t.Setenv("TEAM_ROLE_RELAY_ENABLED", "")
	t.Setenv("TEAM_EXECUTION_ENABLED", "")
	router := gin.New()
	router.Use(BodyStorageCleanup())
	router.POST("/v1/responses", TeamRoleRelay(), func(c *gin.Context) {
		storage, err := common.GetBodyStorage(c)
		require.NoError(t, err)
		body, err := storage.Bytes()
		require.NoError(t, err)
		c.Data(200, "application/json", body)
	})
	body := []byte("{\n  \"model\":\"ordinary\", \"input\":\"entire normal history\", \"stream\":false, \"temperature\":0.0 }")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body)))
	require.Equal(t, 200, w.Code)
	assert.Equal(t, body, w.Body.Bytes())
	control := service.TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: "run1", TaskID: "task1", GrantID: "grant1", GrantToken: strings.Repeat("secret", 8), ClientInstanceID: "client1", ModelStepIdempotencyKey: "step1", BundleDigest: strings.Repeat("a", 64)}
	encoded, err := common.Marshal(control)
	require.NoError(t, err)
	body, err = common.Marshal(map[string]any{"input": "raw tool output remains normal data", "metadata": map[string]string{"aiopentool_team": string(encoded)}})
	require.NoError(t, err)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body)))
	require.Equal(t, 503, w.Code)
	assert.Contains(t, w.Body.String(), "team_execution_disabled")
	assert.NotContains(t, w.Body.String(), control.GrantToken)
	router.POST("/v1/chat/completions", TeamRoleRelay(), func(c *gin.Context) {
		t.Error("a role grant must never reach an unsupported provider path")
		c.Status(200)
	})
	router.POST("/v1/images/generations", TeamRoleRelay(), func(c *gin.Context) {
		t.Error("a disabled team image grant must not reach an execution handler")
		c.Status(200)
	})
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, request)
	assert.Equal(t, 400, w.Code)
	assert.NotContains(t, w.Body.String(), control.GrantToken)
	request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, request)
	assert.Equal(t, 503, w.Code, "an authenticated team image path reaches the team gate before authorization")
	assert.NotContains(t, w.Body.String(), control.GrantToken)
	duplicate := append([]byte(`{"metadata":{},`), body[1:]...)
	require.True(t, service.HasTeamRoleRelayMetadata(duplicate))
	w = httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(duplicate)))
	assert.Equal(t, 400, w.Code)
	assert.NotContains(t, w.Body.String(), control.GrantToken)
}

func TestTeamRoleRelaySSEProofAndByteTransparency(t *testing.T) {
	terminal := `{"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","name":"exec","arguments":"{}"}],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}`
	for _, tc := range []struct {
		name, stream string
		complete     bool
	}{
		{"terminal", ": heartbeat\r\n\r\nevent: response.completed\r\ndata: " + terminal + "\r\n\r\n", true},
		{"done_only", "data: [DONE]\n\n", false},
		{"unterminated", "data: " + terminal, false},
		{"missing_usage", "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\n\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			observer := &service.TeamRoleRelay{}
			writer := &teamRoleResponseWriter{ResponseWriter: c.Writer, observer: observer, stream: true}
			cut := len(tc.stream) / 2
			_, err := writer.Write([]byte(tc.stream[:cut]))
			require.NoError(t, err)
			_, err = writer.WriteString(tc.stream[cut:])
			require.NoError(t, err)
			_, complete := observer.TerminalResponse()
			assert.Equal(t, tc.complete, complete)
			assert.Equal(t, tc.stream, recorder.Body.String())
		})
	}
}
