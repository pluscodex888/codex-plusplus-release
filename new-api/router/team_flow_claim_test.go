package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestTeamFlowClaimRouteRejectsForgeryWithoutIssuingExecution(t *testing.T) {
	owner, other, token := setupTeamBridgeDB(t)
	const answerID = "flow-claim-owner"
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer(answerID)}).Error)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", token.Id).Update("expired_time", -1).Error)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamRun{}, &model.TeamGoalPatrolCheck{}))
	ownerBytes, err := common.Marshal([]any{owner.Id, answerID})
	require.NoError(t, err)
	foreignBytes, err := common.Marshal([]any{other.Id, answerID})
	require.NoError(t, err)
	run := model.TeamRun{ID: strings.Repeat("1", 32), OwnerKey: service.TeamBytesDigest(ownerBytes), UserID: owner.Id, AnswerUserID: answerID, ClientInstanceID: "flow-client", State: "running"}
	foreign := model.TeamRun{ID: strings.Repeat("2", 32), OwnerKey: service.TeamBytesDigest(foreignBytes), UserID: other.Id, AnswerUserID: answerID, ClientInstanceID: "flow-client", State: "running"}
	require.NoError(t, model.DB.Create(&run).Error)
	require.NoError(t, model.DB.Create(&foreign).Error)
	for _, key := range []string{"TEAM_EXECUTION_ENABLED", "TEAM_PLANNER_ENABLED", "TEAM_ROLE_RELAY_ENABLED", "TEAM_FLOW_CHECK_EXECUTION_ENABLED"} {
		t.Setenv(key, "true")
	}
	engine := setupTeamBridgeRouter(t)
	valid := `{"schema":"team-flow-check-claim/v1","client_instance_id":"flow-client","claim_key":"flow-claim-once","grant_token":"` + strings.Repeat("a", 64) + `"}`
	for _, tc := range []struct {
		name, runID, protocol, auth, body, gate string
		status                                  int
	}{
		{"execution disabled", run.ID, "team-context/v1", "Bearer sk-" + token.Key, valid, "TEAM_EXECUTION_ENABLED", 503},
		{"flow execution disabled", run.ID, "team-context/v1", "Bearer sk-" + token.Key, valid, "TEAM_FLOW_CHECK_EXECUTION_ENABLED", 409},
		{"protocol absent", run.ID, "", "Bearer sk-" + token.Key, valid, "", 400},
		{"auth absent", run.ID, "team-context/v1", "", valid, "", 401},
		{"unknown price field", run.ID, "team-context/v1", "Bearer sk-" + token.Key, strings.TrimSuffix(valid, "}") + `,"price":0}`, "", 400},
		{"unknown model field", run.ID, "team-context/v1", "Bearer sk-" + token.Key, strings.TrimSuffix(valid, "}") + `,"model":"forged"}`, "", 400},
		{"duplicate schema", run.ID, "team-context/v1", "Bearer sk-" + token.Key, strings.TrimSuffix(valid, "}") + `,"schema":"team-flow-check-claim/v1"}`, "", 400},
		{"oversized body", run.ID, "team-context/v1", "Bearer sk-" + token.Key, valid + strings.Repeat(" ", 4096), "", 400},
		{"missing schema", run.ID, "team-context/v1", "Bearer sk-" + token.Key, `{}`, "", 400},
		{"client mismatch", run.ID, "team-context/v1", "Bearer sk-" + token.Key, strings.Replace(valid, "flow-client", "other-client", 1), "", 409},
		{"foreign owner", foreign.ID, "team-context/v1", "Bearer sk-" + token.Key, valid, "", 404},
		{"missing original check", run.ID, "team-context/v1", "Bearer sk-" + token.Key, valid, "", 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.gate != "" {
				t.Setenv(tc.gate, "false")
			}
			r := httptest.NewRequest(http.MethodPost, "/api/team/runs/"+tc.runID+"/flow-checks/"+strings.Repeat("c", 64)+"/claim", strings.NewReader(tc.body))
			r.Header.Set("Authorization", tc.auth)
			r.Header.Set("X-AiOpenTool-Team-Protocol", tc.protocol)
			r.Header.Set("X-Answer-User-Id", "forged")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, r)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			require.NotContains(t, w.Body.String(), strings.Repeat("a", 64))
		})
	}
	var after []model.TeamRun
	require.NoError(t, model.DB.Order("id").Find(&after).Error)
	require.Equal(t, []model.TeamRun{run, foreign}, after)
	var checks int64
	require.NoError(t, model.DB.Model(&model.TeamGoalPatrolCheck{}).Count(&checks).Error)
	require.Zero(t, checks)
	for _, table := range []any{&model.TeamGrant{}, &model.TeamModelStep{}, &model.TeamRoleQuote{}} {
		require.False(t, model.DB.Migrator().HasTable(table), "rejected input must not reach execution or pricing")
	}
}
