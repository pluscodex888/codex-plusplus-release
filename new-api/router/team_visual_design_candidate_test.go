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

func TestTeamVisualCandidateRoutesUseContextGateAndAuthenticatedOwner(t *testing.T) {
	owner, _, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamRun{}))
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer("visual-linked-owner")}).Error)
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	t.Setenv("TEAM_PLANNER_ENABLED", "false")
	t.Setenv("TEAM_ROLE_RELAY_ENABLED", "false")
	engine := setupTeamBridgeRouter(t)
	path := "/api/team/runs/" + strings.Repeat("1", 32) + "/visual-design-candidates"
	for _, method := range []string{http.MethodPost, http.MethodGet} {
		t.Run(method, func(t *testing.T) {
			disabledStatus, disabledCode := 503, "team_context_disabled"
			if method == http.MethodGet {
				disabledStatus, disabledCode = 404, "team_visual_design_candidate_not_found"
			}
			for _, tc := range []struct {
				name, enabled, protocol, auth string
				status                        int
				code                          string
			}{
				{"default disabled", "", "team-context/v1", "Bearer sk-" + token.Key, disabledStatus, disabledCode},
				{"protocol required", "true", "", "Bearer sk-" + token.Key, 400, "team_client_upgrade_required"},
				{"token required", "true", "team-context/v1", "", 401, ""},
				{"available without model execution", "true", "team-context/v1", "Bearer sk-" + token.Key, 404, "team_visual_design_candidate_not_found"},
				{"disabled read still needs protocol", "", "", "Bearer sk-" + token.Key, func() int {
					if method == http.MethodPost {
						return 503
					}
					return 400
				}(), func() string {
					if method == http.MethodPost {
						return "team_context_disabled"
					}
					return "team_client_upgrade_required"
				}()},
				{"disabled read still needs token", "", "team-context/v1", "", func() int {
					if method == http.MethodPost {
						return 503
					}
					return 401
				}(), ""},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Setenv("TEAM_CONTEXT_ENABLED", tc.enabled)
					url := path
					body := "{}"
					if method == http.MethodGet {
						url += "/" + strings.Repeat("2", 32)
						body = ""
					}
					req := httptest.NewRequest(method, url, strings.NewReader(body))
					req.Header.Set("X-AiOpenTool-Team-Protocol", tc.protocol)
					req.Header.Set("Authorization", tc.auth)
					req.Header.Set("Idempotency-Key", "candidate-1")
					req.Header.Set("X-Answer-User-Id", "forged-owner")
					req.Header.Set("New-Api-User", "202")
					w := httptest.NewRecorder()
					engine.ServeHTTP(w, req)
					require.Equal(t, tc.status, w.Code, w.Body.String())
					if tc.code != "" {
						require.Contains(t, w.Body.String(), tc.code)
					}
				})
			}
		})
	}
	// Candidate transport must not install an approval/decision endpoint.
	for _, action := range []string{"approve", "decision", "execute"} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path+"/"+strings.Repeat("2", 32)+"/"+action, nil))
		require.Equal(t, 404, w.Code)
	}
	require.False(t, model.DB.Migrator().HasTable(&model.TeamVisualDesignCandidate{}))
	require.False(t, model.DB.Migrator().HasTable(&model.TeamPlannerAttempt{}))
}

func TestTeamVisualCandidateReadUsesReadOnlyTokenAndRejectsUnlinkedOwner(t *testing.T) {
	owner, _, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamRun{}))
	t.Setenv("TEAM_CONTEXT_ENABLED", "true")
	engine := setupTeamBridgeRouter(t)
	path := "/api/team/runs/" + strings.Repeat("1", 32) + "/visual-design-candidates/" + strings.Repeat("2", 32)
	send := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer sk-"+token.Key)
		req.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
		req.Header.Set("X-Answer-User-Id", "forged-linked-owner")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}
	unlinked := send()
	require.Equal(t, 401, unlinked.Code, unlinked.Body.String())
	require.Contains(t, unlinked.Body.String(), "team_auth_required")
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer("visual-linked-owner")}).Error)
	linked := send()
	require.Equal(t, 404, linked.Code, linked.Body.String())
	var after model.Token
	require.NoError(t, model.DB.First(&after, token.Id).Error)
	require.Equal(t, token, after, "read transport must not debit quota or mutate token access state")
}
