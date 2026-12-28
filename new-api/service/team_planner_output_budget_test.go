package service

import (
	"context"
	"encoding/json"
	"math"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamPlannerOutputAllowanceAndQuotaBound(t *testing.T) {
	s, runs, owner, attempt := plannerFixture(t)
	var request struct {
		MaxOutputTokens int  `json:"max_output_tokens"`
		Stream          bool `json:"stream"`
	}
	require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
	require.Equal(t, 8192, request.MaxOutputTokens)
	require.False(t, request.Stream)
	info := &relaycommon.RelayInfo{PriceData: types.PriceData{ModelRatio: 0.01, CompletionRatio: 2, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
	quota, err := TeamPlannerQuotaBound(info, len(attempt.RequestJSON))
	require.NoError(t, err)
	// Independently price the actual request allowance, including its framing;
	// an output increase must never leave the former 2048-token reservation.
	expected := int(math.Ceil(float64(len(attempt.RequestJSON)+1024+8192*2) * 0.01))
	require.Equal(t, expected, quota)
	claimed, err := s.Claim(context.Background(), attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(context.Background(), *attempt, int64(quota)))
	run, err := runs.Read(context.Background(), owner, attempt.RunID)
	require.NoError(t, err)
	assert.EqualValues(t, quota, run.ReservedQuota)
	assert.Equal(t, 1, run.StartedModelSteps)
	info.PriceData.ModelRatio = math.MaxFloat64
	_, err = TeamPlannerQuotaBound(info, len(attempt.RequestJSON))
	requireTeamContextError(t, err, "team_planner_price_invalid")
}

func TestTeamPlannerTruncatedOutputCannotBecomePlanOrFreeRetry(t *testing.T) {
	s, runs, owner, attempt := plannerFixture(t)
	ctx := context.Background()
	claimed, err := s.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *attempt, 500))
	require.NoError(t, s.BeginSend(ctx, *attempt, "responses", "wire-digest"))
	// A complete HTTP JSON envelope can still contain a truncated generation.
	raw := []byte(`{"id":"resp_bounded_fixture","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","role":"assistant","status":"incomplete","content":[{"type":"output_text","text":"{\"version\":1,\"tasks\":["}]}],"usage":{"input_tokens":7381,"output_tokens":2048,"total_tokens":9429,"output_tokens_details":{"reasoning_tokens":1186}}}`)
	observer := &TeamPlannerRelay{}
	requireTeamContextError(t, observer.ObserveProviderResponse(raw), "team_planner_incomplete")
	require.False(t, observer.ProviderCompleted())
	require.False(t, TeamPlannerResponseComplete(raw))
	_, err = ParseTeamPlannerResponse(raw)
	requireTeamContextError(t, err, "team_planner_incomplete")
	require.NoError(t, s.Finish(ctx, *attempt, raw, false, true, 120, observer.UsageDocument()))
	run, err := runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	assert.Equal(t, "paused", run.State)
	assert.EqualValues(t, 120, run.SettledQuota)
	assert.EqualValues(t, 380, run.ReservedQuota)
	assert.Equal(t, 1, run.StartedModelSteps)
	require.Error(t, s.ProposeStored(ctx, owner, *attempt))
	claimed, err = s.Claim(ctx, attempt)
	require.Error(t, err)
	assert.False(t, claimed)
	var candidates int64
	require.NoError(t, s.DB.Model(&model.TeamHandoffCandidate{}).Where("run_id = ?", run.ID).Count(&candidates).Error)
	assert.Zero(t, candidates)
}

func TestTeamPlannerFixedFileInstructionPreservesOtherCapabilities(t *testing.T) {
	for _, tools := range [][]string{{"read_file", "write_file", "verify_task_files"}, {"read_file", "exec", "apply_patch", "process_start", "verify_task_files"}} {
		t.Run(tools[1], func(t *testing.T) {
			runs, contexts, owner, envelope, receipt := teamRunFixture(t)
			require.NoError(t, runs.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
			var capabilities map[string]any
			require.NoError(t, common.Unmarshal([]byte(teamTaskFileTestCapability), &capabilities))
			capabilities["tools"] = tools
			raw, err := common.Marshal(capabilities)
			require.NoError(t, err)
			envelope.ToolsCapabilities = raw
			envelope.CapabilitiesDigest, err = TeamJSONDigest(raw)
			require.NoError(t, err)
			envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "planner-capabilities"
			envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
			receipt, err = contexts.Submit(context.Background(), owner, encodeTeamContext(t, envelope))
			require.NoError(t, err)
			run, _ := startTeamRun(t, runs, owner, receipt)
			attempt, _, err := (TeamPlannerService{DB: runs.DB}).Prepare(context.Background(), owner, run.RunID, "capability-planner")
			require.NoError(t, err)
			var request struct {
				Instructions string `json:"instructions"`
				Input        []struct {
					Content string `json:"content"`
				} `json:"input"`
			}
			require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
			require.Len(t, request.Input, 1)
			var view struct {
				Context struct {
					ToolsCapabilities json.RawMessage `json:"tools_capabilities"`
				} `json:"context"`
			}
			require.NoError(t, common.Unmarshal([]byte(request.Input[0].Content), &view))
			assert.JSONEq(t, string(raw), string(view.Context.ToolsCapabilities))
			assert.Contains(t, request.Instructions, "This limitation applies only to verify_task_files")
			assert.Contains(t, request.Instructions, "other advertised tools remain available subject to the frozen allowed_tools and write_paths")
			assert.NotContains(t, request.Instructions, "never project code execution")
			assert.Contains(t, request.Instructions, "command_test_v1 is unavailable in this frozen context; never assign it or claim its verification")
			assert.NotContains(t, request.Instructions, teamCommandAcceptancePlannerInstruction)
		})
	}
}
