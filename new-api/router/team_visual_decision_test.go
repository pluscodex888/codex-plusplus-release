package router

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamVisualDecisionRoutesRecoveryAndV2Writes(t *testing.T) {
	owner, _, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamVisualGatewayNonce{}, &model.TeamVisualDecisionScope{}, &model.TeamVisualDecisionRecord{}, &model.TeamVisualStateAuthorization{}))
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer("visual_confirmation_owner")}).Error)
	t.Setenv("TEAM_CONTEXT_ENABLED", "false")
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	t.Setenv("TEAM_PLANNER_ENABLED", "false")
	t.Setenv("TEAM_ROLE_RELAY_ENABLED", "false")
	key := bytes.Repeat([]byte{0x25}, 32)
	t.Setenv("TEAM_VISUAL_GATEWAY_KEY_ID", "visual-confirmation-key")
	t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_BASE64", base64.StdEncoding.EncodeToString(key))
	t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_FILE", "")
	engine := setupTeamBridgeRouter(t)
	id := strings.Repeat("1", 32)
	project := "/api/team/projects/" + id + "/visual-design-decisions"
	for i, path := range []string{"/api/team/runs/" + id + "/visual-design-candidates/" + id + "/decisions", project + "/" + id + "/revoke", project + "/" + id + "/revoke-context"} {
		t.Run(path, func(t *testing.T) {
			for j, version := range []string{"", dto.TeamVisualGatewayVersion, dto.TeamVisualGatewayDeviceVersion} {
				body := []byte(`{}`)
				req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
				req.Header.Set("Authorization", "Bearer sk-"+token.Key)
				req.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
				if version != "" {
					signTeamVisualConfirmationRequest(req, body, key, version, byte(20+i*4+j))
				}
				w := httptest.NewRecorder()
				engine.ServeHTTP(w, req)
				if version == dto.TeamVisualGatewayDeviceVersion {
					require.Equal(t, 422, w.Code, w.Body.String())
					require.Contains(t, w.Body.String(), "team_visual_decision_invalid")
				} else {
					require.Equal(t, 401, w.Code, w.Body.String())
					require.Contains(t, w.Body.String(), "team_visual_gateway_required")
				}
			}
		})
	}
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", token.Id).Updates(map[string]any{"remain_quota": 0, "unlimited_quota": false}).Error)
	for i, suffix := range []string{"", "?ttl=60"} {
		body := []byte(`{"schema":"team-visual-revoke-context/v1"}`)
		req := httptest.NewRequest(http.MethodPost, project+"/"+id+"/revoke-context"+suffix, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer sk-"+token.Key)
		req.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
		signTeamVisualConfirmationRequest(req, body, key, dto.TeamVisualGatewayDeviceVersion, byte(80+i))
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if suffix == "" {
			require.Equal(t, 404, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), "team_visual_decision_not_found")
		} else {
			// The v2 middleware rejects query-altered provenance before dispatch.
			require.Equal(t, 401, w.Code, w.Body.String())
		}
	}
	for _, tc := range []struct {
		suffix string
		status int
		code   string
	}{
		{"/" + id, 404, "team_visual_decision_not_found"}, {"?idempotency_key=lost_ack", 404, "team_visual_decision_not_found"}, {"", 400, "team_visual_decision_invalid"}, {"?idempotency_key=a&idempotency_key=b", 400, "team_visual_decision_invalid"}, {"?idempotency_key=a&limit=100", 400, "team_visual_decision_invalid"}, {"/" + id + "?ignored=true", 400, "team_visual_decision_invalid"},
	} {
		t.Run(tc.suffix, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, project+tc.suffix, nil)
			req.Header.Set("Authorization", "Bearer sk-"+token.Key)
			req.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), tc.code)
		})
	}
	var count int64
	require.NoError(t, model.DB.Model(&model.TeamVisualDecisionRecord{}).Count(&count).Error)
	require.Zero(t, count)
}
