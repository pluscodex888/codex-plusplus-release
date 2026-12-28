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

func compositionRegistrationCapabilities(t *testing.T, tool string) json.RawMessage {
	t.Helper()
	return mustImageEvidenceJSON(t, map[string]any{
		"tools":                                  []string{tool, "read_file", "exec"},
		"context_document_registry":              map[string]any{"schema": "document_registry/v1", "write_evidence": "fixed-context-write/v1"},
		"visual_composition_recipe_registration": compositionWireExample(t)["registration_capability"],
	})
}

// This real service fixture starts without a preloaded recipe. Its draft
// reference IDs do not confer source authority or permission to compose.
func newVisualCompositionRegistrationFixture(t *testing.T, tool string) contextOutputFixture {
	t.Helper()
	ctx := context.Background()
	s, contexts, owner, e, initial := teamRunFixture(t)
	e.ToolsCapabilities = compositionRegistrationCapabilities(t, tool)
	e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = initial.SnapshotID, initial.Digest, "composition-registration-input"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: initial.SnapshotID}
	receipt, err := contexts.Submit(ctx, owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	run, _ := startTeamRun(t, s, owner, receipt)
	plan := contextOutputPlan(t, receipt.SnapshotID, tool)
	plan.Tasks[0].ContextOutputs[0].Kind = "visual_composition_recipe"
	candidate, err := s.ProposePlan(ctx, owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
	bundle, err := s.PrepareRoleBundleFromPlan(ctx, owner, run.RunID, task.ID, "composition-recipe-draft", time.Now().Unix()+600)
	require.NoError(t, err)
	grant, err := s.IssueGrant(ctx, owner, run.RunID, task.ID, "client1")
	require.NoError(t, err)
	body := []byte(compositionWireExample(t)["recipe_raw"].(string))
	request := mustImageEvidenceJSON(t, map[string]any{"path": "docs/image-spec.json", "content": string(body)})
	return contextOutputFixture{s, contexts, owner, task, bundle, grant, body, request, tool}
}

func compositionRegistrationCandidate(t *testing.T, f contextOutputFixture, op *model.TeamToolOperation) *model.TeamHandoffCandidate {
	t.Helper()
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.task.ID, RoleKey: f.task.RoleKey, ContractVersion: f.bundle.Contract.ContractVersion,
		InputSnapshotID: f.bundle.InputSnapshotID, ActivityKind: f.bundle.ActivityKind, Outcome: "delivered",
		Summary:      "Registered a composition recipe draft; no source approval, image output or acceptance",
		Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":docs/image-spec.json", Digest: TeamBytesDigest(f.body), Status: "draft", AcceptanceIDs: []string{"spec-draft"}}},
		Evidence:     []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, NextRecipient: model.TeamRoleRegressionTesting}
	raw := mustImageEvidenceJSON(t, result)
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "composition-recipe-result", raw)
	candidate, err := f.s.SubmitRoleResult(context.Background(), f.owner, f.task.RunID, TeamRoleSubmitRequest{
		GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	return candidate
}

func TestTeamVisualCompositionRegistrationWriteACKContinuation(t *testing.T) {
	for _, tool := range []string{"write_file", "create_file"} {
		t.Run(tool, func(t *testing.T) {
			f := newVisualCompositionRegistrationFixture(t, tool)
			ctx := context.Background()
			op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "composition-recipe-write", tool, f.request)
			require.NoError(t, err)
			require.NotNil(t, op.RequestJSON)
			require.Equal(t, string(f.request), string(*op.RequestJSON))
			// The service test injects the fixed writer's boundary result. A native
			// joint must separately prove disk write/read; this is not that claim.
			require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", contextOutputResult(t, f), "completed"))
			candidate := compositionRegistrationCandidate(t, f, op)
			_, registry, err := teamDocumentRegistryFromHandoff([]byte(candidate.Content))
			require.NoError(t, err)
			require.Len(t, registry.Entries, 1)
			entry := registry.Entries[0]
			assert.Equal(t, "visual_composition_recipe", entry.Kind)
			assert.Equal(t, TeamBytesDigest(f.body), entry.SHA256)
			assert.Equal(t, op.ID, entry.Source.OperationID)
			assert.Equal(t, op.ResultDigest, entry.Source.OperationResultDigest)
			assert.Equal(t, f.bundle.Digest, entry.Source.BundleDigest)
			facts, err := teamRoleFacts(f.s.DB, f.task, *f.bundle)
			require.NoError(t, err)
			for _, fact := range facts {
				assert.Empty(t, fact.TestOutcome, "registration is not a rendered composition or acceptance")
			}
			e := registryCandidateEnvelope(t, f, candidate)
			receipt, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, e))
			require.NoError(t, err)
			for i := 0; i < 2; i++ {
				require.NoError(t, f.s.AcceptHandoff(ctx, f.owner, f.task.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
			}
			var row model.TeamContextContinuation
			require.NoError(t, f.s.DB.Where("run_id = ? AND trigger_candidate_id = ?", f.task.RunID, candidate.ID).First(&row).Error)
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamContextContinuation{}).Where("run_id = ?", f.task.RunID).Count(&count).Error)
			assert.EqualValues(t, 1, count)
			require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, f.task.RunID, "client1"))
			next, err := f.s.ProposePlan(ctx, f.owner, f.task.RunID, row.TargetPlanVersion, continuationTestPlan(t, f, row))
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
			bundle, err := f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.task.RunID, reviewer.ID, "composition-recipe-review", time.Now().Unix()+600)
			require.NoError(t, err)
			require.Len(t, bundle.ReviewTargets, 1)
			assert.Equal(t, f.task.ID, bundle.ReviewTargets[0].TaskID)
			require.NoError(t, f.s.DB.First(&source, "id = ?", f.task.ID).Error)
			assert.Equal(t, "handed_off", source.State)
			_, err = f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "old-recipe-write", tool, f.request)
			require.Error(t, err, "the old writer grant cannot follow the new continuation")
		})
	}
}

func TestTeamVisualCompositionRegistrationCapability(t *testing.T) {
	plan := contextOutputPlan(t, "receipt", "write_file")
	plan.Tasks[0].ContextOutputs[0].Kind = "visual_composition_recipe"
	old := contextOutputPlan(t, "receipt", "write_file")
	for _, name := range []string{"valid", "missing", "null", "extra", "wrong-budget", "old-spec-only", "missing-writer", "registry-extra"} {
		t.Run(name, func(t *testing.T) {
			var caps map[string]any
			require.NoError(t, common.Unmarshal(compositionRegistrationCapabilities(t, "write_file"), &caps))
			switch name {
			case "missing":
				delete(caps, "visual_composition_recipe_registration")
			case "null":
				caps["visual_composition_recipe_registration"] = nil
			case "extra":
				caps["visual_composition_recipe_registration"].(map[string]any)["trusted"] = true
			case "wrong-budget":
				caps["visual_composition_recipe_registration"].(map[string]any)["max_spec_bytes"] = 65536
			case "old-spec-only":
				delete(caps, "visual_composition_recipe_registration")
				caps["visual_comparison_spec_registration"] = map[string]any{"schema": "team-visual-comparison-spec-registration/v1", "kind": "visual_comparison_spec", "spec_schema": "team-visual-pixel-spec/v1", "max_spec_bytes": 16384}
			case "missing-writer":
				caps["tools"] = []string{"exec"}
			case "registry-extra":
				caps["context_document_registry"].(map[string]any)["trusted"] = true
			}
			raw := mustImageEvidenceJSON(t, caps)
			err := validateTeamContextOutputsPlan(plan, raw)
			if name == "valid" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			if name != "missing-writer" && name != "registry-extra" {
				require.NoError(t, validateTeamContextOutputsPlan(old, raw))
			}
		})
	}
}

func TestTeamVisualCompositionRegistrationAdmissionAndFreshHistory(t *testing.T) {
	f := newVisualCompositionRegistrationFixture(t, "write_file")
	ctx := context.Background()
	for _, name := range []string{"oversize", "wrong-schema", "extra-approval"} {
		t.Run(name, func(t *testing.T) {
			body := string(f.body)
			switch name {
			case "oversize":
				body += strings.Repeat(" ", 32769-len(body))
			case "wrong-schema":
				body = strings.Replace(body, "team-visual-asset-composition-spec/v1", "other", 1)
			case "extra-approval":
				body = strings.TrimSuffix(body, "}") + `,"approved":true}`
			}
			_, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", name, f.tool, mustImageEvidenceJSON(t, map[string]any{"path": "docs/image-spec.json", "content": body}))
			require.Error(t, err)
		})
	}
	f.body = append(f.body, []byte(strings.Repeat(" ", 32768-len(f.body)))...)
	f.request = mustImageEvidenceJSON(t, map[string]any{"path": "docs/image-spec.json", "content": string(f.body)})
	op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "recipe-byte-boundary", f.tool, f.request)
	require.NoError(t, err)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", contextOutputResult(t, f), "completed"))
	candidate := compositionRegistrationCandidate(t, f, op)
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
	receipt, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	require.NoError(t, f.s.AcceptHandoff(ctx, f.owner, f.task.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
	for _, name := range []string{"user-edited-invalid-json", "deleted"} {
		t.Run(name, func(t *testing.T) {
			fresh := e
			fresh.FileContext = append([]dto.TeamContextFile(nil), e.FileContext...)
			fresh.BaseContextReceiptID, fresh.BaseDigest, fresh.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "fresh-recipe-"+name
			fresh.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
			last := len(fresh.FileContext) - 1
			fresh.FileContext[last].Body = "user is revising this recipe"
			fresh.FileContext[last].Digest = TeamBytesDigest([]byte(fresh.FileContext[last].Body))
			if name == "deleted" {
				fresh.FileContext[last].State = "not_loaded"
				fresh.FileContext[last].Body = ""
				fresh.FileContext[last].Digest = ""
			}
			updated, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, fresh))
			require.NoError(t, err, "fresh local edits must not be replaced with a stale recipe")
			stored, err := f.contexts.Read(ctx, f.owner, updated.SnapshotID)
			require.NoError(t, err)
			var current dto.TeamContextEnvelope
			require.NoError(t, common.Unmarshal([]byte(stored.EnvelopeJSON), &current))
			require.Equal(t, fresh.FileContext[last], current.FileContext[last])
			receipt = updated
			e = current
		})
	}
}
