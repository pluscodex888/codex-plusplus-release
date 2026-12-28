package service

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"image/png"
	"os"
	"testing"
	"time"
)

func newResizeOperationFixture(t *testing.T) imageOperationEvidenceFixture {
	t.Helper()
	s, contexts, owner, e, receipt := teamRunFixture(t)
	e.ToolsCapabilities = json.RawMessage(`{"tools":["exec","apply_patch","inspect_image","crop_image","resize_image"],"cancel":true}`)
	e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "image-tool-capabilities"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	var err error
	receipt, err = contexts.Submit(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	run, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	plan.Tasks[0].AllowedTools, plan.Tasks[0].WritePaths = []string{"exec", "inspect_image", "crop_image", "resize_image"}, []string{"assets"}
	// Discovery can prepare an independent review bundle before implementation
	// prerequisites are supplied; no model is invoked by this fixture.
	plan.Tasks[1].ActivityKind = "discovery"
	plan.Tasks[1].AcceptanceIDs = []string{"accept1"}
	plan.Tasks[1].AllowedTools = []string{"inspect_image"}
	candidate, err := s.ProposePlan(context.Background(), owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	var code, reviewer model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&code).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "test").First(&reviewer).Error)
	bundle := freezeTeamTestBundle(t, s, owner, code)
	grant, err := s.IssueGrant(context.Background(), owner, run.RunID, code.ID, "client1")
	require.NoError(t, err)
	return imageOperationEvidenceFixture{s, contexts, owner, grant, bundle, reviewer}
}

func resizeWireFixture(t *testing.T) (json.RawMessage, json.RawMessage) {
	t.Helper()
	raw, err := os.ReadFile("testdata/team-image-resize/server-wire.json")
	require.NoError(t, err)
	var wire struct {
		Request json.RawMessage `json:"request"`
		Result  json.RawMessage `json:"result"`
	}
	require.NoError(t, common.DecodeJsonStrict(raw, &wire))
	return wire.Request, wire.Result
}

func TestTeamImageResizeRealAdapterFactsAndReviewHandoff(t *testing.T) {
	request, result := resizeWireFixture(t)
	var reply struct {
		Facts teamImageOperationFacts `json:"facts"`
	}
	require.NoError(t, common.Unmarshal(result, &reply))
	for _, entry := range []struct {
		name string
		fact teamImageOperationFile
	}{{"source.png", reply.Facts.Source}, {"actual.png", *reply.Facts.Output}} {
		data, err := os.ReadFile("testdata/team-image-resize/" + entry.name)
		require.NoError(t, err)
		im, err := png.Decode(bytes.NewReader(data))
		require.NoError(t, err)
		require.Equal(t, entry.fact.SHA256, TeamBytesDigest(data))
		require.EqualValues(t, entry.fact.SizeBytes, len(data))
		require.Equal(t, entry.fact.Width, im.Bounds().Dx())
		require.Equal(t, entry.fact.Height, im.Bounds().Dy())
	}
	f := newResizeOperationFixture(t)
	ctx := context.Background()
	op := f.admit(t, "resize_image", "actual-resize", request)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", result, "completed"))
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", result, "completed"))
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	delivered := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.grant.TaskID, RoleKey: f.grant.RoleKey, ContractVersion: f.bundle.Contract.ContractVersion, InputSnapshotID: f.bundle.InputSnapshotID, ActivityKind: f.bundle.ActivityKind, Outcome: "delivered", Summary: "Actual native resize and production adapter fixture; review still required", NextRecipient: model.TeamRoleRegressionTesting,
		Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":" + reply.Facts.Output.Path, Digest: reply.Facts.Output.SHA256, Status: "draft", AcceptanceIDs: []string{"accept1"}}},
		Evidence:     []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}}
	raw := mustImageEvidenceJSON(t, delivered)
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "resize-report", raw)
	candidate, err := f.s.SubmitRoleResult(ctx, f.owner, f.grant.RunID, TeamRoleSubmitRequest{GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, candidate)
	bundle, err := f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.grant.RunID, f.reviewer.ID, "fixture-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	require.Len(t, bundle.ReviewTargets, 1)
	found := 0
	for _, fact := range bundle.ReviewTargets[0].Evidence {
		if fact.Ref == "operation:"+op.ID || fact.Ref == delivered.Deliverables[0].ArtifactRef {
			require.JSONEq(t, string(mustImageEvidenceJSON(t, reply.Facts)), string(fact.ImageFacts))
			require.Empty(t, fact.TestOutcome)
			require.Empty(t, fact.AcceptanceIDs)
			found++
		}
	}
	require.Equal(t, 2, found)
	var task model.TeamTask
	require.NoError(t, f.s.DB.First(&task, "id = ?", f.grant.TaskID).Error)
	require.Equal(t, "handed_off", task.State)
}

func TestTeamImageResizeAdmissionAndAliasBoundaries(t *testing.T) {
	request, _ := resizeWireFixture(t)
	require.NoError(t, validateTeamImageOperationAdmission("resize_image", request, []string{"assets"}))
	require.Error(t, validateTeamImageOperationAdmission("resize_image", request, []string{"other"}))
	require.NoError(t, validateTeamRoleTools([]byte(`[{"type":"function","name":"team_resize_image"}]`), []string{"resize_image"}, ""))
	require.Error(t, validateTeamRoleTools([]byte(`[{"type":"function","name":"team_resize_image"}]`), []string{"crop_image"}, ""))
	for _, name := range []string{"zero", "limit", "fraction", "filter", "mixed", "same path", "extra", "missing filter"} {
		t.Run(name, func(t *testing.T) {
			var args map[string]any
			require.NoError(t, common.Unmarshal(request, &args))
			r := args["resize"].(map[string]any)
			switch name {
			case "zero":
				r["width"] = 0
			case "limit":
				r["width"] = 16384
				r["height"] = 16384
			case "fraction":
				r["width"] = 1.5
			case "filter":
				r["filter"] = "auto"
			case "mixed":
				args["rect"] = map[string]any{"x": 0, "y": 0, "width": 1, "height": 1}
			case "same path":
				args["output_path"] = "SOURCE.png"
			case "extra":
				r["shell"] = "command"
			case "missing filter":
				delete(r, "filter")
			}
			_, err := parseTeamImageOperationArgs("resize_image", mustImageEvidenceJSON(t, args))
			require.Error(t, err)
		})
	}
}

func TestTeamImageResizeRejectsForgedFactsWithoutRecording(t *testing.T) {
	f := newResizeOperationFixture(t)
	request, result := resizeWireFixture(t)
	for _, name := range []string{"width", "filter", "source", "preview", "rect", "artifact", "ungranted"} {
		t.Run(name, func(t *testing.T) {
			op := f.admit(t, "resize_image", name, request)
			var r map[string]any
			require.NoError(t, common.Unmarshal(result, &r))
			facts := r["facts"].(map[string]any)
			out := facts["output"].(map[string]any)
			switch name {
			case "width":
				out["width"] = 99
			case "filter":
				out["resize"].(map[string]any)["filter"] = "nearest"
			case "source":
				out["source_sha256"] = TeamBytesDigest([]byte("other"))
			case "preview":
				facts["preview"].(map[string]any)["source_sha256"] = facts["source"].(map[string]any)["sha256"]
			case "rect":
				out["rect"] = map[string]any{"x": 0, "y": 0, "width": 3, "height": 2}
			case "artifact":
				r["artifacts"].([]any)[0].(map[string]any)["digest"] = TeamBytesDigest([]byte("other"))
			case "ungranted":
				out["path"] = "other/asset.png"
			}
			require.Error(t, f.s.RecordToolResult(context.Background(), f.owner, op.ID, "client1", mustImageEvidenceJSON(t, r), "completed"))
			require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
			require.Equal(t, "admitted", op.State)
			require.Empty(t, op.ResultJSON)
		})
	}
}
