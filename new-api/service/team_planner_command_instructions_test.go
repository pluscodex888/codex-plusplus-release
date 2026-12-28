package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamPlannerCommandInstructionsFollowFrozenToolAvailability(t *testing.T) {
	for _, advertised := range []bool{false, true} {
		name := "unavailable"
		if advertised {
			name = "advertised"
		}
		t.Run(name, func(t *testing.T) {
			runs, contexts, owner, envelope, receipt := teamRunFixture(t)
			if advertised {
				fixture, _ := commandTestContractFixture(t)
				envelope.ToolsCapabilities = commandTestContractJSON(t, map[string]any{
					"tools": []string{"read_file", TeamCommandTestTool}, "cancel": true,
					"command_test": teamCommandTestCapability{Schema: "team-command-test-capability/v1",
						RunnerProfile: dto.TeamCommandTestProfile, Runtime: fixture.Runtime, Budget: TeamCommandTestBudgetV1()},
				})
				var err error
				envelope.CapabilitiesDigest, err = TeamJSONDigest(envelope.ToolsCapabilities)
				require.NoError(t, err)
				envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "planner-command-advertised"
				envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
				receipt, err = contexts.Submit(context.Background(), owner, encodeTeamContext(t, envelope))
				require.NoError(t, err)
			}
			require.NoError(t, runs.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
			run, _ := startTeamRun(t, runs, owner, receipt)
			attempt, _, err := (TeamPlannerService{DB: runs.DB}).Prepare(context.Background(), owner, run.RunID, "planner-command-policy")
			require.NoError(t, err)
			var request struct {
				Instructions string          `json:"instructions"`
				Model        string          `json:"model"`
				Reasoning    json.RawMessage `json:"reasoning"`
			}
			require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
			require.Equal(t, "glm-5.3-flash", request.Model)
			require.Contains(t, string(request.Reasoning), `"effort":"high"`)
			require.Contains(t, request.Instructions, teamPlannerClosureInstruction)
			require.Contains(t, request.Instructions, teamAssistantWaitPolicyInstruction)
			if advertised {
				require.Contains(t, request.Instructions, teamCommandAcceptancePlannerInstruction)
				require.NotContains(t, request.Instructions, "command_test_v1 is unavailable")
			} else {
				require.NotContains(t, request.Instructions, teamCommandAcceptancePlannerInstruction)
				require.Contains(t, request.Instructions, "command_test_v1 is unavailable in this frozen context; never assign it or claim its verification.")
			}
		})
	}
}
