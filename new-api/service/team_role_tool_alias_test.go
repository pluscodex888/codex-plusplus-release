package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

// Linux's existing sandboxed functions also carry the native prefix. Merely
// allowing the image aliases must not leave ordinary granted tools unusable.
func TestTeamRoleLinuxExistingAliasesUseTheirActualGrant(t *testing.T) {
	o, info := roleRelayFixture(t)
	body := []byte(`{"model":"gemini-3.1-pro","input":"fixture","tools":[{"type":"function","name":"team_exec","parameters":{"type":"object"}},{"type":"function","name":"team_apply_patch","parameters":{"type":"object"}}]}`)
	auth, err := o.Service.AuthorizeRoleRelay(context.Background(), o.Authorization.Owner, o.Authorization.Metadata, body)
	require.NoError(t, err)
	require.Contains(t, string(auth.Request), "team_exec")
	require.Contains(t, string(auth.Request), "team_apply_patch")
	o.Authorization = auth
	_, err = o.Reserve(context.Background(), info)
	require.NoError(t, err)
	require.NoError(t, o.BeginWireSend(context.Background(), "responses", auth.Request))
	_, err = o.Service.AuthorizeRoleRelay(context.Background(), o.Authorization.Owner, o.Authorization.Metadata, []byte(`{"model":"gemini-3.1-pro","input":"fixture","tools":[{"type":"function","name":"team_process_start","parameters":{"type":"object"}}]}`))
	requireTeamContextError(t, err, "team_tool_denied")
}

func TestTeamRoleToolFixedAliases(t *testing.T) {
	for _, logical := range []string{"read_file", "write_file", "create_directory", "inspect_image", "crop_image", "exec", "create_file", "apply_patch", "process_start", "process_read", "process_write", "process_terminate"} {
		t.Run(logical, func(t *testing.T) {
			raw, err := common.Marshal([]any{map[string]any{"type": "function", "name": "team_" + logical}})
			require.NoError(t, err)
			original := string(raw)
			require.NoError(t, validateTeamRoleTools(raw, []string{logical}, ""))
			require.Equal(t, original, string(raw), "authorization must not rewrite native function names")
			requireTeamContextError(t, validateTeamRoleTools(raw, []string{"unrelated"}, ""), "team_tool_denied")
		})
	}
	for _, raw := range []string{
		`[{"type":"custom","name":"team_read_file"}]`,
		`[{"type":"function","name":"team_exec_command"}]`,
		`[{"type":"function","name":"team_unregistered_admin_tool"}]`,
		`[{"type":"function","name":"team_team_read_file"}]`,
		`[{"type":"namespace","name":"evil","tools":[{"type":"function","name":"team_read_file"}]}]`,
	} {
		t.Run(raw, func(t *testing.T) {
			requireTeamContextError(t, validateTeamRoleTools([]byte(raw), []string{"read_file", "exec_command", "apply_patch"}, ""), "team_tool_denied")
		})
	}
	require.NoError(t, validateTeamRoleTools([]byte(`[{"type":"function","name":"read_file"},{"type":"custom","name":"apply_patch"},{"type":"namespace","name":"functions","tools":[{"type":"function","name":"exec"}]}]`), []string{"read_file", "apply_patch", "functions.exec"}, ""))
}

func TestTeamRoleFixedAliasesPassRealGrantAndPreserveImageHistory(t *testing.T) {
	ctx := context.Background()
	s, contexts, owner, e, receipt := teamRunFixture(t)
	e.ProjectID = receipt.ProjectID
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "fixed-tool-capabilities"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	e.ToolsCapabilities = json.RawMessage(`{"tools":["read_file","inspect_image","crop_image","exec"],"cancel":true}`)
	var err error
	e.CapabilitiesDigest, err = TeamJSONDigest(e.ToolsCapabilities)
	require.NoError(t, err)
	receipt, err = contexts.Submit(ctx, owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	run, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	plan.Tasks[0].AllowedTools = []string{"read_file", "inspect_image", "crop_image"}
	candidate, err := s.ProposePlan(ctx, owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "fixed-tool-plan"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	e.Handoff = dto.TeamContextHandoff{Epoch: e.Handoff.Epoch, Revision: e.Handoff.Revision + 1, Content: string(candidate.Content), PayloadDigest: candidate.PayloadDigest, FileDigest: candidate.FileDigest}
	committed, err := contexts.Submit(ctx, owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	require.NoError(t, s.AcceptPlan(ctx, owner, run.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID))
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
	freezeTeamTestBundle(t, s, owner, task)
	grant, err := s.IssueGrant(ctx, owner, run.RunID, task.ID, "client1")
	require.NoError(t, err)
	meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: run.RunID, TaskID: task.ID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepIdempotencyKey: "fixed-tool-step", BundleDigest: grant.BundleDigest}
	input := json.RawMessage(`[{"type":"function_call","id":"fc_image","call_id":"call_image","name":"team_inspect_image","arguments":"{\"path\":\"src/icon.png\"}","status":"completed"},{"type":"function_call_output","call_id":"call_image","output":[{"type":"input_text","text":"verified fixture"},{"type":"input_image","image_url":"data:image/png;base64,aGVsbG8="}]}]`)
	tools := json.RawMessage(`[{"type":"function","name":"team_read_file","parameters":{"type":"object"}},{"type":"function","name":"team_inspect_image","parameters":{"type":"object"}},{"type":"function","name":"team_crop_image","parameters":{"type":"object"}}]`)
	body, err := common.Marshal(map[string]any{"model": task.Model, "input": input, "tools": tools})
	require.NoError(t, err)
	auth, err := s.AuthorizeRoleRelay(ctx, owner, meta, body)
	require.NoError(t, err)
	var got map[string]json.RawMessage
	require.NoError(t, common.Unmarshal(auth.Request, &got))
	require.JSONEq(t, string(input), string(got["input"]))
	require.JSONEq(t, string(tools), string(got["tools"]))
	observer := &TeamRoleRelay{Service: s, Authorization: auth}
	info := &relaycommon.RelayInfo{UserId: owner.UserID, AnswerUserID: owner.AnswerUserID, OriginModelName: task.Model, ReasoningEffort: task.ReasoningEffort, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
	_, err = observer.Reserve(ctx, info)
	require.NoError(t, err)
	require.NoError(t, observer.BeginWireSend(ctx, "responses", auth.Request))
	var stored model.TeamModelStep
	require.NoError(t, s.DB.First(&stored, "id = ?", observer.Step.ID).Error)
	require.Contains(t, string(stored.RequestJSON), "team_inspect_image")
	require.Contains(t, string(stored.RequestJSON), "call_image")
	require.Contains(t, string(stored.RequestJSON), "data:image/png;base64,aGVsbG8=")
	require.NotContains(t, string(stored.RequestJSON), grant.Token)
}
