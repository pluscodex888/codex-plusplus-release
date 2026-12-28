package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamVisualHandoffRecoveryRoutesKeepRecoveryGate(t *testing.T) {
	owner, _, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamRun{}))
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer("handoff-recovery-owner")}).Error)
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	t.Setenv("TEAM_CONTEXT_ENABLED", "false")
	engine := setupTeamBridgeRouter(t)
	path := "/api/team/runs/" + strings.Repeat("1", 32) + "/handoffs/" + strings.Repeat("2", 32) + "/visual-recovery"
	body := `{"schema":"team-visual-handoff-recovery/v1","commit_id":"` + strings.Repeat("3", 32) + `","context_receipt_id":"` + strings.Repeat("4", 32) + `","file_digest":"` + strings.Repeat("5", 64) + `"}`
	for _, tc := range []struct {
		name, method, query, body, protocol, auth string
		status                                    int
		code                                      string
	}{
		{"old_protocol", http.MethodGet, "", "", "", "Bearer sk-" + token.Key, 400, "team_client_upgrade_required"},
		{"unauthenticated", http.MethodGet, "", "", "team-context/v1", "", 401, ""},
		{"read_execution_off", http.MethodGet, "", "", "team-context/v1", "Bearer sk-" + token.Key, 404, "team_run_not_found"},
		{"write_execution_off", http.MethodPost, "", body, "team-context/v1", "Bearer sk-" + token.Key, 404, "team_run_not_found"},
		{"query", http.MethodGet, "?retry=true", "", "team-context/v1", "Bearer sk-" + token.Key, 400, "team_handoff_recovery_invalid"},
		{"unknown_field", http.MethodPost, "", strings.TrimSuffix(body, "}") + `,"not_applied":true}`, "team-context/v1", "Bearer sk-" + token.Key, 400, "team_handoff_recovery_invalid"},
		{"duplicate", http.MethodPost, "", strings.TrimSuffix(body, "}") + `,"commit_id":"duplicate"}`, "team-context/v1", "Bearer sk-" + token.Key, 400, "team_handoff_recovery_invalid"},
		{"body_budget", http.MethodPost, "", strings.Repeat(" ", 4097), "team-context/v1", "Bearer sk-" + token.Key, 400, "team_handoff_recovery_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, path+tc.query, strings.NewReader(tc.body))
			req.Header.Set("Authorization", tc.auth)
			req.Header.Set("X-AiOpenTool-Team-Protocol", tc.protocol)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.code != "" {
				require.Contains(t, w.Body.String(), tc.code)
			}
		})
	}
	var after model.Token
	require.NoError(t, model.DB.First(&after, token.Id).Error)
	require.Equal(t, token, after)
}
