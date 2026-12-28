package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Real context Submit and run Start establish the projection source. The
// response authorizes no tool execution, image acceptance or user decision.
func TestTeamRunProjectionVisualCandidateSource(t *testing.T) {
	for _, name := range []string{"enabled", "unsupported-client", "foreign-user", "foreign-answer-user", "receipt-drift", "snapshot-drift"} {
		t.Run(name, func(t *testing.T) {
			caps := []json.RawMessage{}
			if name != "unsupported-client" {
				caps = append(caps, json.RawMessage(`{"tools":["write_file","read_file"],"context_document_registry":{"schema":"document_registry/v1","write_evidence":"fixed-context-write/v1"},"visual_design_candidate_registration":{"schema":"team-visual-design-candidate-registration/v1","kind":"visual_design_candidate_draft","draft_schema":"team-visual-design-candidate-draft/v1","max_spec_bytes":65536}}`))
			}
			owner, run, _ := visualCandidateControllerFixture(t, caps...)
			require.NoError(t, model.DB.AutoMigrate(&model.TeamTask{}, &model.TeamTaskDependency{}, &model.TeamRoleBundleRecord{}, &model.TeamHandoffCandidate{}, &model.TeamGap{}, &model.TeamGoalPatrolReport{}))
			switch name {
			case "foreign-user":
				owner.UserID++
			case "foreign-answer-user":
				owner.AnswerUserID += "-other"
			case "receipt-drift":
				require.NoError(t, model.DB.Model(&model.TeamContextReceipt{}).Where("id = ?", run.InputSnapshotID).Update("envelope_json", `{}`).Error)
			case "snapshot-drift":
				require.NoError(t, model.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("config_snapshot_digest", "0000000000000000000000000000000000000000000000000000000000000000").Error)
			}
			router := gin.New()
			router.Use(func(c *gin.Context) {
				c.Set("id", owner.UserID)
				common.SetContextKey(c, constant.ContextKeyAnswerUserID, owner.AnswerUserID)
			})
			router.GET("/runs/:run_id", GetTeamRun)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/runs/"+run.ID, nil))
			if name != "enabled" && name != "unsupported-client" {
				require.NotEqual(t, http.StatusOK, w.Code, w.Body.String())
				require.NotContains(t, w.Body.String(), "visual_candidate_source")
				return
			}
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var response struct {
				Success bool                       `json:"success"`
				Data    map[string]json.RawMessage `json:"data"`
			}
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
			require.True(t, response.Success)
			if name == "unsupported-client" {
				require.NotContains(t, response.Data, "visual_candidate_source")
				return
			}
			var source dto.TeamVisualDesignCandidateSource
			require.NoError(t, common.DecodeJsonStrict(response.Data["visual_candidate_source"], &source))
			require.Equal(t, dto.TeamVisualDesignCandidateSource{RunID: run.ID, ProjectID: run.ProjectID, SessionID: run.SessionID, TeamID: "11", ConfigSnapshotDigest: run.ConfigSnapshotDigest, ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, InputSnapshotID: run.InputSnapshotID, GoalAnchorDigest: run.GoalAnchorDigest}, source)
			require.NotContains(t, response.Data, "grant_token")
			require.NotContains(t, response.Data, "approved")
			var candidates int64
			require.NoError(t, model.DB.Model(&model.TeamVisualDesignCandidate{}).Count(&candidates).Error)
			require.Zero(t, candidates)
		})
	}
}
