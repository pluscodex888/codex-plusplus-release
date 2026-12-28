package middleware

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamGrantRecoveryGatePreservesReadBodyAndExecutionGates(t *testing.T) {
	body := ` {"task_id":"task","client_instance_id":"client","grant_token":"` + strings.Repeat("a1", 32) + `","dispatch_id":"","recover_grant":{"session_id":"session","workspace_epoch":"workspace","run_version":9007199254740993,"worker_epoch":9223372036854775807,"task_revision":1,"bundle_digest":"` + strings.Repeat("b", 64) + `"}} `
	for _, disabled := range []string{"TEAM_EXECUTION_ENABLED", "TEAM_PLANNER_ENABLED", "TEAM_ROLE_RELAY_ENABLED"} {
		t.Run(disabled, func(t *testing.T) {
			for _, key := range []string{"TEAM_EXECUTION_ENABLED", "TEAM_PLANNER_ENABLED", "TEAM_ROLE_RELAY_ENABLED"} {
				t.Setenv(key, "true")
			}
			t.Setenv(disabled, "false")
			hits := 0
			r := gin.New()
			r.POST("/grants", TeamGrantExecutionGate(), func(c *gin.Context) {
				actual, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				assert.Equal(t, body, string(actual))
				hits++
				c.Status(204)
			})
			for _, item := range []struct {
				body, protocol string
				status         int
			}{
				{body, "team-context/v1", 204},
				{body, "", 400},
				{`{"task_id":"task","client_instance_id":"client"}`, "team-context/v1", 503},
				{`{"renew_grant_id":"grant","grant_token":"` + strings.Repeat("a1", 32) + `","client_instance_id":"client"}`, "team-context/v1", 503},
			} {
				request := httptest.NewRequest("POST", "/grants", strings.NewReader(item.body))
				request.Header.Set("X-AiOpenTool-Team-Protocol", item.protocol)
				response := httptest.NewRecorder()
				r.ServeHTTP(response, request)
				assert.Equal(t, item.status, response.Code)
			}
			assert.Equal(t, 1, hits)
		})
	}
}

func TestTeamGrantRecoveryGateRejectsAmbiguousObservationWithoutChangingEnabledPath(t *testing.T) {
	valid := `{"task_id":"task","client_instance_id":"client","grant_token":"` + strings.Repeat("a1", 32) + `","recover_grant":{"session_id":"session","workspace_epoch":"workspace","run_version":0,"worker_epoch":0,"task_revision":1,"bundle_digest":"` + strings.Repeat("b", 64) + `"}}`
	invalid := map[string]string{
		"renew_present":      strings.TrimSuffix(valid, "}") + `,"renew_grant_id":""}`,
		"key_present":        strings.TrimSuffix(valid, "}") + `,"dispatch_key":null}`,
		"payload_present":    strings.TrimSuffix(valid, "}") + `,"dispatch_payload":{}}`,
		"duplicate_action":   strings.TrimSuffix(valid, "}") + `,"recover_grant":null}`,
		"duplicate_nested":   strings.Replace(valid, `"task_revision":1`, `"task_revision":1,"task_revision":2`, 1),
		"null_revision":      strings.Replace(valid, `"task_revision":1`, `"task_revision":null`, 1),
		"missing_zero_fence": strings.Replace(valid, `"run_version":0,`, "", 1),
		"case_alias":         strings.Replace(valid, `"recover_grant":`, `"Recover_grant":`, 1),
		"nested_alias":       strings.Replace(valid, `"run_version":`, `"Run_version":`, 1),
		"unknown":            strings.TrimSuffix(valid, "}") + `,"ignored":true}`,
		"overflow":           strings.Replace(valid, `"run_version":0`, `"run_version":9223372036854775808`, 1),
		"exponent":           strings.Replace(valid, `"run_version":0`, `"run_version":1e2`, 1),
		"negative":           strings.Replace(valid, `"worker_epoch":0`, `"worker_epoch":-1`, 1),
		"bad_token":          strings.Replace(valid, strings.Repeat("a1", 32), strings.Repeat("A1", 32), 1),
		"bad_identity":       strings.Replace(valid, `"client"`, `"client/other"`, 1),
		"trailing_value":     valid + `{}`,
		"empty_recovery":     `{"task_id":"task","client_instance_id":"client","grant_token":"` + strings.Repeat("a1", 32) + `","recover_grant":{}}`,
		"body_limit":         strings.Repeat(" ", dto.TeamContextByteBudget) + valid,
	}
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	t.Setenv("TEAM_PLANNER_ENABLED", "true")
	t.Setenv("TEAM_ROLE_RELAY_ENABLED", "true")
	hits := 0
	r := gin.New()
	r.POST("/grants", TeamGrantExecutionGate(), func(c *gin.Context) { hits++; c.Status(204) })
	for name, body := range invalid {
		t.Run(name, func(t *testing.T) {
			request := httptest.NewRequest("POST", "/grants", strings.NewReader(body))
			request.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
			response := httptest.NewRecorder()
			r.ServeHTTP(response, request)
			require.Equal(t, 503, response.Code)
			assert.Contains(t, response.Body.String(), "team_execution_disabled")
			assert.NotContains(t, response.Body.String(), strings.Repeat("a1", 32))
		})
	}
	assert.Zero(t, hits)
	// When all consumers are enabled the controller keeps its original decoder
	// and error ordering. The gate does not classify or consume that body.
	t.Setenv("TEAM_EXECUTION_ENABLED", "true")
	r = gin.New()
	r.POST("/grants", TeamGrantExecutionGate(), func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		assert.Equal(t, invalid["duplicate_nested"], string(body))
		c.Status(204)
	})
	request := httptest.NewRequest("POST", "/grants", strings.NewReader(invalid["duplicate_nested"]))
	request.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
	response := httptest.NewRecorder()
	r.ServeHTTP(response, request)
	assert.Equal(t, 204, response.Code)
}
