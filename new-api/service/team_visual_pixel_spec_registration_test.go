package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func visualPixelSpecRegistrationCapabilities(t *testing.T, tool string) json.RawMessage {
	t.Helper()
	return mustImageEvidenceJSON(t, map[string]any{
		"tools":                               []string{tool, "read_file", "exec"},
		"context_document_registry":           map[string]any{"schema": "document_registry/v1", "write_evidence": "fixed-context-write/v1"},
		"visual_comparison_spec_registration": map[string]any{"schema": "team-visual-comparison-spec-registration/v1", "kind": "visual_comparison_spec", "spec_schema": "team-visual-pixel-spec/v1", "max_spec_bytes": 16384},
	})
}

// This fixture creates a real accepted draft task, bundle and fixed-write grant.
// No file body is preloaded in FileContext. Reference IDs describe a draft;
// registration never certifies that the proposed pair is eligible to compare.
// Native joint tests replace the fixed-writer and local readback boundary inputs.
func newVisualPixelSpecRegistrationFixture(t *testing.T, tool string) contextOutputFixture {
	t.Helper()
	ctx := context.Background()
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	envelope.ToolsCapabilities = visualPixelSpecRegistrationCapabilities(t, tool)
	envelope.CapabilitiesDigest, _ = TeamJSONDigest(envelope.ToolsCapabilities)
	envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "pixel-spec-draft-input"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	current, err := contexts.Submit(ctx, owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	run, _ := startTeamRun(t, s, owner, current)
	plan := contextOutputPlan(t, current.SnapshotID, tool)
	plan.Tasks[0].ContextOutputs[0].Kind = teamVisualPixelSpecContextOutput
	candidate, err := s.ProposePlan(ctx, owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
	bundle, err := s.PrepareRoleBundleFromPlan(ctx, owner, run.RunID, task.ID, "pixel-spec-draft", time.Now().Unix()+600)
	require.NoError(t, err)
	grant, err := s.IssueGrant(ctx, owner, run.RunID, task.ID, "client1")
	require.NoError(t, err)
	body := mustImageEvidenceJSON(t, teamVisualPixelSpec{Schema: "team-visual-pixel-spec/v1", Reference: teamVisualPixelSpecReference{SourceRunID: strings.Repeat("1", 32), CandidateID: strings.Repeat("2", 32), StateID: "main"}, Actual: teamVisualPixelSpecActual{SourceTaskKey: "art", Path: "assets/actual.png"}, DecoderProfile: teamVisualPixelProfile})
	request := mustImageEvidenceJSON(t, map[string]any{"path": "docs/image-spec.json", "content": string(body)})
	return contextOutputFixture{s, contexts, owner, task, bundle, grant, body, request, tool}
}

func visualPixelSpecRegistrationCandidate(t *testing.T, f contextOutputFixture, op *model.TeamToolOperation) *model.TeamHandoffCandidate {
	t.Helper()
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.task.ID, RoleKey: f.task.RoleKey, ContractVersion: f.bundle.Contract.ContractVersion, InputSnapshotID: f.bundle.InputSnapshotID, ActivityKind: f.bundle.ActivityKind, Outcome: "delivered", Summary: "Comparison specification draft; no pixel or visual acceptance", Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":docs/image-spec.json", Digest: TeamBytesDigest(f.body), Status: "draft", AcceptanceIDs: []string{"spec-draft"}}}, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, NextRecipient: model.TeamRoleRegressionTesting}
	raw := mustImageEvidenceJSON(t, result)
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "pixel-spec-draft-result", raw)
	candidate, err := f.s.SubmitRoleResult(context.Background(), f.owner, f.task.RunID, TeamRoleSubmitRequest{GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	return candidate
}

func TestTeamVisualPixelSpecRegistrationWriteACKContinuation(t *testing.T) {
	for _, tool := range []string{"write_file", "create_file"} {
		t.Run(tool, func(t *testing.T) {
			f := newVisualPixelSpecRegistrationFixture(t, tool)
			ctx := context.Background()
			op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "pixel-spec-write", tool, f.request)
			require.NoError(t, err)
			require.NotNil(t, op.RequestJSON)
			assert.Equal(t, f.request, []byte(*op.RequestJSON))
			require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", contextOutputResult(t, f), "completed"))
			candidate := visualPixelSpecRegistrationCandidate(t, f, op)
			_, registry, err := teamDocumentRegistryFromHandoff([]byte(candidate.Content))
			require.NoError(t, err)
			require.Len(t, registry.Entries, 1)
			entry := registry.Entries[0]
			assert.Equal(t, teamVisualPixelSpecContextOutput, entry.Kind)
			assert.Equal(t, TeamBytesDigest(f.body), entry.SHA256)
			assert.Equal(t, op.ID, entry.Source.OperationID)
			assert.Equal(t, op.ResultDigest, entry.Source.OperationResultDigest)
			assert.Equal(t, f.bundle.Digest, entry.Source.BundleDigest)
			facts, err := teamRoleFacts(f.s.DB, f.task, *f.bundle)
			require.NoError(t, err)
			for _, fact := range facts {
				assert.Empty(t, fact.TestOutcome, "a registered specification cannot claim a comparison result")
			}
			e := registryCandidateEnvelope(t, f, candidate)
			receipt, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, e))
			require.NoError(t, err)
			require.NoError(t, f.s.AcceptHandoff(ctx, f.owner, f.task.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
			require.NoError(t, f.s.AcceptHandoff(ctx, f.owner, f.task.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
			var row model.TeamContextContinuation
			require.NoError(t, f.s.DB.Where("run_id = ? AND trigger_candidate_id = ?", f.task.RunID, candidate.ID).First(&row).Error)
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamContextContinuation{}).Where("run_id = ?", f.task.RunID).Count(&count).Error)
			assert.EqualValues(t, 1, count)
			assert.Equal(t, "pending_quiescence", row.State)
			require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, f.task.RunID, "client1"))
			plan := continuationTestPlan(t, f, row)
			next, err := f.s.ProposePlan(ctx, f.owner, f.task.RunID, row.TargetPlanVersion, plan)
			require.NoError(t, err)
			committed := commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, next)
			stored, err := f.contexts.Read(ctx, f.owner, committed.SnapshotID)
			require.NoError(t, err)
			var current dto.TeamContextEnvelope
			require.NoError(t, common.Unmarshal([]byte(stored.EnvelopeJSON), &current))
			found := false
			for _, file := range current.FileContext {
				if file.Path == entry.Path {
					found = true
					assert.Equal(t, string(f.body), file.Body)
					assert.Equal(t, entry.SHA256, file.Digest)
				}
			}
			require.True(t, found)
			var reviewer, source model.TeamTask
			require.NoError(t, f.s.DB.Where("run_id = ? AND plan_version = ? AND task_key = ?", f.task.RunID, row.TargetPlanVersion, "test").First(&reviewer).Error)
			bundle, err := f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.task.RunID, reviewer.ID, "registered-pixel-spec-review", time.Now().Unix()+600)
			require.NoError(t, err)
			require.Len(t, bundle.ReviewTargets, 1)
			assert.Equal(t, f.task.ID, bundle.ReviewTargets[0].TaskID)
			require.NoError(t, f.s.DB.First(&source, "id = ?", f.task.ID).Error)
			assert.Equal(t, "handed_off", source.State, "registration preserves independent acceptance")
			_, err = f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "stale-write", tool, f.request)
			require.Error(t, err)
		})
	}
}

func TestTeamVisualPixelSpecRegistrationCapabilityAndLegacyPlan(t *testing.T) {
	old := contextOutputPlan(t, "receipt", "write_file")
	plan := contextOutputPlan(t, "receipt", "write_file")
	plan.Tasks[0].ContextOutputs[0].Kind = teamVisualPixelSpecContextOutput
	for _, name := range []string{"valid", "absent", "null", "extra", "wrong-schema", "wrong-kind", "wrong-spec-schema", "wrong-limit", "no-registry", "wrong-registry", "no-writer", "pixel-only"} {
		t.Run(name, func(t *testing.T) {
			var caps map[string]any
			require.NoError(t, common.Unmarshal(visualPixelSpecRegistrationCapabilities(t, "write_file"), &caps))
			d := caps["visual_comparison_spec_registration"].(map[string]any)
			switch name {
			case "absent", "pixel-only":
				delete(caps, "visual_comparison_spec_registration")
				if name == "pixel-only" {
					caps["visual_pixel_comparison"] = map[string]any{"schema": "team-visual-pixel-comparison/v1"}
				}
			case "null":
				caps["visual_comparison_spec_registration"] = nil
			case "extra":
				d["trusted"] = true
			case "wrong-schema":
				d["schema"] = "other"
			case "wrong-kind":
				d["kind"] = "image_verification_spec"
			case "wrong-spec-schema":
				d["spec_schema"] = "other"
			case "wrong-limit":
				d["max_spec_bytes"] = 65536
			case "no-registry":
				delete(caps, "context_document_registry")
			case "wrong-registry":
				caps["context_document_registry"].(map[string]any)["extra"] = true
			case "no-writer":
				caps["tools"] = []string{"exec"}
			}
			raw := mustImageEvidenceJSON(t, caps)
			if name == "valid" {
				require.NoError(t, validateTeamContextOutputsPlan(plan, raw))
			} else {
				require.Error(t, validateTeamContextOutputsPlan(plan, raw))
			}
			if name != "no-registry" && name != "wrong-registry" && name != "no-writer" {
				require.NoError(t, validateTeamContextOutputsPlan(old, raw), "old kind does not require the new descriptor")
			}
		})
	}
	for _, path := range []string{"docs/a\u0085.json", "docs/" + strings.Repeat("a", 503) + ".json", "docs/CON.json"} {
		plan.Tasks[0].ContextOutputs[0].Path = path
		require.Error(t, validateTeamContextOutputsPlan(plan, visualPixelSpecRegistrationCapabilities(t, "write_file")))
	}
	old.Tasks[0].ContextOutputs[0].Path = "docs/" + strings.Repeat("a", 503) + ".json"
	require.NoError(t, validateTeamContextOutputsPlan(old, visualPixelSpecRegistrationCapabilities(t, "write_file")))
	plan.Tasks[0].ContextOutputs[0].Path = "docs/image-spec.json"
	for _, role := range []string{model.TeamRoleArt, model.TeamRoleMainProgram, model.TeamRoleRegressionTesting} {
		plan.Tasks[0].RoleKey = role
		require.Error(t, validateTeamContextOutputsPlan(plan, visualPixelSpecRegistrationCapabilities(t, "write_file")), "new kind does not expand writer role permissions")
	}
}

func TestTeamVisualPixelSpecRegistrationAdmissionAndReadback(t *testing.T) {
	f := newVisualPixelSpecRegistrationFixture(t, "write_file")
	ctx := context.Background()
	for _, name := range []string{"oversize", "wrong-schema", "extra-field", "invalid-actual-path"} {
		t.Run(name, func(t *testing.T) {
			body := string(f.body)
			switch name {
			case "oversize":
				body += strings.Repeat(" ", 16385-len(body))
			case "wrong-schema":
				body = strings.Replace(body, "team-visual-pixel-spec/v1", "other", 1)
			case "extra-field":
				body = strings.TrimSuffix(body, "}") + `,"approved":true}`
			case "invalid-actual-path":
				body = strings.Replace(body, "assets/actual.png", "../actual.png", 1)
			}
			_, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", name, f.tool, mustImageEvidenceJSON(t, map[string]any{"path": "docs/image-spec.json", "content": body}))
			require.Error(t, err)
		})
	}
	// The bound is exact raw bytes including whitespace, preserved in the journal.
	f.body = append(f.body, []byte(strings.Repeat(" ", 16384-len(f.body)))...)
	f.request = mustImageEvidenceJSON(t, map[string]any{"path": "docs/image-spec.json", "content": string(f.body)})
	op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "boundary", f.tool, f.request)
	require.NoError(t, err)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", contextOutputResult(t, f), "completed"))
	candidate := visualPixelSpecRegistrationCandidate(t, f, op)
	for _, name := range []string{"missing", "changed", "not_loaded"} {
		t.Run(name, func(t *testing.T) {
			e := registryCandidateEnvelope(t, f, candidate)
			last := len(e.FileContext) - 1
			switch name {
			case "missing":
				e.FileContext = e.FileContext[:last]
			case "changed":
				e.FileContext[last].Body = "{}"
				e.FileContext[last].Digest = TeamBytesDigest([]byte("{}"))
			case "not_loaded":
				e.FileContext[last].State = "not_loaded"
				e.FileContext[last].Body = ""
				e.FileContext[last].Digest = ""
			}
			_, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, e))
			require.Error(t, err)
		})
	}
	e := registryCandidateEnvelope(t, f, candidate)
	r, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	require.NoError(t, f.s.AcceptHandoff(ctx, f.owner, f.task.RunID, candidate.ID, candidate.CommitID, r.SnapshotID))
	for _, name := range []string{"invalid-json-edit", "deleted"} {
		t.Run(name, func(t *testing.T) {
			fresh := e
			fresh.FileContext = append([]dto.TeamContextFile{}, e.FileContext...)
			fresh.BaseContextReceiptID, fresh.BaseDigest, fresh.IdempotencyKey = r.SnapshotID, r.Digest, "historical-"+name
			fresh.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: r.SnapshotID}
			last := len(fresh.FileContext) - 1
			fresh.FileContext[last].Body = "user changed draft before repairing it"
			fresh.FileContext[last].Digest = TeamBytesDigest([]byte(fresh.FileContext[last].Body))
			if name == "deleted" {
				fresh.FileContext[last].State = "not_loaded"
				fresh.FileContext[last].Body = ""
				fresh.FileContext[last].Digest = ""
			}
			updated, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, fresh))
			require.NoError(t, err)
			stored, err := f.contexts.Read(ctx, f.owner, updated.SnapshotID)
			require.NoError(t, err)
			var actual dto.TeamContextEnvelope
			require.NoError(t, common.Unmarshal([]byte(stored.EnvelopeJSON), &actual))
			assert.Equal(t, fresh.FileContext, actual.FileContext, "historical registry is provenance, not a frozen-body cache")
			assert.Equal(t, e.Handoff.Content, actual.Handoff.Content)
			r, e = updated, fresh
		})
	}
}

func TestTeamVisualPixelSpecRegistrationPlannerRequiresFullSupport(t *testing.T) {
	for _, name := range []string{"supported", "no-registry", "no-writer", "no-new-cap"} {
		t.Run(name, func(t *testing.T) {
			s, contexts, owner, e, r := teamRunFixture(t)
			require.NoError(t, s.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
			var caps map[string]any
			require.NoError(t, common.Unmarshal(visualPixelSpecRegistrationCapabilities(t, "write_file"), &caps))
			switch name {
			case "no-registry":
				delete(caps, "context_document_registry")
			case "no-writer":
				caps["tools"] = []string{"exec"}
			case "no-new-cap":
				delete(caps, "visual_comparison_spec_registration")
			}
			e.ToolsCapabilities = mustImageEvidenceJSON(t, caps)
			e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
			e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = r.SnapshotID, r.Digest, "planner-registration"
			e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: r.SnapshotID}
			receipt, err := contexts.Submit(context.Background(), owner, encodeTeamContext(t, e))
			require.NoError(t, err)
			run, _ := startTeamRun(t, s, owner, receipt)
			planner := TeamPlannerService{DB: s.DB}
			attempt, _, err := planner.Prepare(context.Background(), owner, run.RunID, "planner-spec")
			require.NoError(t, err)
			var request struct {
				Instructions string `json:"instructions"`
			}
			require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
			if name == "supported" {
				assert.Contains(t, request.Instructions, teamVisualPixelSpecRegistrationPlannerInstruction)
			} else {
				assert.NotContains(t, request.Instructions, teamVisualPixelSpecRegistrationPlannerInstruction)
			}
			assert.Contains(t, request.Instructions, teamContextOutputPlannerInstruction)
		})
	}
}
