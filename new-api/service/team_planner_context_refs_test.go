package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamPlannerContextRefsR34RetainsOriginalAndDiagnosesReplan(t *testing.T) {
	for _, tc := range []struct {
		name, id, requestDigest, responseDigest string
		want                                    []teamPlannerDiagnostic
	}{
		{"initial", "726ad6a8e185d812e4e6c31c8c67e11f", "47b145a559879883c773effd0b005ba41a97c667053f9db2085bb20f0ee1b3cb", "b0ade80c8d3694536e362cd8b43c35c85658cf9ff1e2e69d9d7cb9779ab63ee8", []teamPlannerDiagnostic{}},
		{"replan", "69430ec0a6124c68119767b9cb68215c", "2ae2ff76a7bedf59a43da36472755c0586a619e6783817283ec3a6ad0cff4910", "4d8da242a3005f54ab8acde7c16b810741b2f53aa2375d9dae5ed7700016c2dc", []teamPlannerDiagnostic{
			{Path: "$.tasks[0].input_refs", Reason: "context_ref_must_match_input_snapshot"},
			{Path: "$.tasks[1].input_refs", Reason: "context_ref_must_match_input_snapshot"},
			{Path: "$.tasks[2].input_refs", Reason: "context_ref_must_match_input_snapshot"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join("..", "..", "..", "..", "docs", "maintenance", "team-live-sidecar-native-20261005", "delivery-live-r34")
			requestPath := filepath.Join(root, "provider-request-"+tc.id+".json")
			responsePath := filepath.Join(root, "provider-response-"+tc.id+".json")
			requestRaw, err := os.ReadFile(requestPath)
			require.NoError(t, err)
			responseRaw, err := os.ReadFile(responsePath)
			require.NoError(t, err)
			require.Equal(t, tc.requestDigest, TeamBytesDigest(requestRaw))
			require.Equal(t, tc.responseDigest, TeamBytesDigest(responseRaw))
			var request struct {
				Input []struct{ Role, Content string }
			}
			require.NoError(t, common.Unmarshal(requestRaw, &request))
			require.Len(t, request.Input, 1)
			require.Equal(t, "user", request.Input[0].Role)
			var view struct {
				InputSnapshotID string `json:"input_snapshot_id"`
			}
			require.NoError(t, common.Unmarshal([]byte(request.Input[0].Content), &view))
			require.NotEmpty(t, view.InputSnapshotID)
			plan, err := ParseTeamPlannerResponse(responseRaw)
			require.NoError(t, err)
			require.Len(t, plan.Tasks, 3)
			assert.Nil(t, plan.ObjectivesUpdate, "both captured plans omitted an objective update")
			before, err := common.Marshal(plan)
			require.NoError(t, err)
			assert.Equal(t, tc.want, teamPlannerContextRefDiagnostics(*plan, view.InputSnapshotID))
			after, err := common.Marshal(plan)
			require.NoError(t, err)
			assert.Equal(t, before, after, "diagnosis cannot replace the stale reference or rewrite the plan")
			requestAfter, err := os.ReadFile(requestPath)
			require.NoError(t, err)
			responseAfter, err := os.ReadFile(responsePath)
			require.NoError(t, err)
			assert.Equal(t, requestRaw, requestAfter)
			assert.Equal(t, responseRaw, responseAfter, "the rejected model response remains original evidence")
		})
	}
}
