package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func runtimeCaptureRegistrationCapabilities(t *testing.T, tool string) json.RawMessage {
	t.Helper()
	return mustImageEvidenceJSON(t, map[string]any{
		"tools":                             []string{tool, "read_file", "exec"},
		"context_document_registry":         map[string]any{"schema": "document_registry/v1", "write_evidence": "fixed-context-write/v1"},
		"runtime_capture_spec_registration": map[string]any{"schema": "team-runtime-capture-spec-registration/v1", "kind": "runtime_capture_spec", "spec_schema": "team-runtime-capture-spec/v1", "max_spec_bytes": 16384},
	})
}

func newRuntimeCaptureRegistrationFixture(t *testing.T, tool string) contextOutputFixture {
	t.Helper()
	ctx := t.Context()
	s, contexts, owner, e, initial := teamRunFixture(t)
	e.ToolsCapabilities = runtimeCaptureRegistrationCapabilities(t, tool)
	e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = initial.SnapshotID, initial.Digest, "runtime-capture-document-input"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: initial.SnapshotID}
	receipt, err := contexts.Submit(ctx, owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	run, _ := startTeamRun(t, s, owner, receipt)
	plan := contextOutputPlan(t, receipt.SnapshotID, tool)
	plan.Tasks[0].ContextOutputs[0].Kind = "runtime_capture_spec"
	candidate, err := s.ProposePlan(ctx, owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
	bundle, err := s.PrepareRoleBundleFromPlan(ctx, owner, run.RunID, task.ID, "capture-spec-draft", time.Now().Unix()+600)
	require.NoError(t, err)
	grant, err := s.IssueGrant(ctx, owner, run.RunID, task.ID, "client1")
	require.NoError(t, err)
	body := runtimeCaptureSpecExample(t)
	request := mustImageEvidenceJSON(t, map[string]any{"path": "docs/image-spec.json", "content": string(body)})
	return contextOutputFixture{s, contexts, owner, task, bundle, grant, body, request, tool}
}

func runtimeCaptureRegistrationCandidate(t *testing.T, f contextOutputFixture, op *model.TeamToolOperation) *model.TeamHandoffCandidate {
	t.Helper()
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.task.ID, RoleKey: f.task.RoleKey, ContractVersion: f.bundle.Contract.ContractVersion,
		InputSnapshotID: f.bundle.InputSnapshotID, ActivityKind: f.bundle.ActivityKind, Outcome: "delivered",
		Summary:      "Saved a runtime capture specification; browser execution and all independent acceptance remain unverified",
		Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":docs/image-spec.json", Digest: TeamBytesDigest(f.body), Status: "draft", AcceptanceIDs: []string{"spec-draft"}}},
		Evidence:     []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, NextRecipient: model.TeamRoleRegressionTesting}
	raw := mustImageEvidenceJSON(t, result)
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "capture-spec-result", raw)
	candidate, err := f.s.SubmitRoleResult(t.Context(), f.owner, f.task.RunID, TeamRoleSubmitRequest{GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	return candidate
}

func TestTeamRuntimeCaptureRegistrationWriteACKContinuation(t *testing.T) {
	for _, tool := range []string{"write_file", "create_file"} {
		t.Run(tool, func(t *testing.T) {
			f := newRuntimeCaptureRegistrationFixture(t, tool)
			ctx := t.Context()
			op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "capture-spec-write", tool, f.request)
			require.NoError(t, err)
			// Actual fixed native writes are separately exercised in client suites.
			require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", contextOutputResult(t, f), "completed"))
			candidate := runtimeCaptureRegistrationCandidate(t, f, op)
			_, registry, err := teamDocumentRegistryFromHandoff([]byte(candidate.Content))
			require.NoError(t, err)
			require.Len(t, registry.Entries, 1)
			entry := registry.Entries[0]
			require.Equal(t, "runtime_capture_spec", entry.Kind)
			require.Equal(t, TeamBytesDigest(f.body), entry.SHA256)
			require.Equal(t, op.ID, entry.Source.OperationID)
			require.Equal(t, op.ResultDigest, entry.Source.OperationResultDigest)
			facts, err := teamRoleFacts(f.s.DB, f.task, *f.bundle)
			require.NoError(t, err)
			for _, fact := range facts {
				require.Empty(t, fact.TestOutcome, "a specification is not a browser or acceptance result")
			}
			e := registryCandidateEnvelope(t, f, candidate)
			receipt, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, e))
			require.NoError(t, err)
			for i := 0; i < 2; i++ {
				require.NoError(t, f.s.AcceptHandoff(ctx, f.owner, f.task.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
			}
			var continuation model.TeamContextContinuation
			require.NoError(t, f.s.DB.Where("run_id = ? AND trigger_candidate_id = ?", f.task.RunID, candidate.ID).First(&continuation).Error)
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamContextContinuation{}).Where("run_id = ?", f.task.RunID).Count(&count).Error)
			require.EqualValues(t, 1, count)
			require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, f.task.RunID, "client1"))
			next, err := f.s.ProposePlan(ctx, f.owner, f.task.RunID, continuation.TargetPlanVersion, continuationTestPlan(t, f, continuation))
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
					require.Equal(t, string(f.body), file.Body)
					require.Equal(t, entry.SHA256, file.Digest)
				}
			}
			require.True(t, found)
			var source model.TeamTask
			require.NoError(t, f.s.DB.First(&source, "id = ?", f.task.ID).Error)
			require.Equal(t, "handed_off", source.State)
			_, err = f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "invented-capture", "capture_runtime_page", []byte(`{"binding_digest":"fake"}`))
			require.Error(t, err, "document registration cannot grant a browser tool")
		})
	}
}

func TestTeamRuntimeCaptureRegistrationCapability(t *testing.T) {
	plan := contextOutputPlan(t, "receipt", "write_file")
	plan.Tasks[0].ContextOutputs[0].Kind = "runtime_capture_spec"
	for _, name := range []string{"valid", "missing", "null", "extra", "wrong-budget", "wrong-kind", "missing-writer", "registry-extra", "decimal-budget"} {
		t.Run(name, func(t *testing.T) {
			var caps map[string]any
			require.NoError(t, common.Unmarshal(runtimeCaptureRegistrationCapabilities(t, "write_file"), &caps))
			switch name {
			case "missing":
				delete(caps, "runtime_capture_spec_registration")
			case "null":
				caps["runtime_capture_spec_registration"] = nil
			case "extra":
				caps["runtime_capture_spec_registration"].(map[string]any)["browser_ready"] = true
			case "wrong-budget":
				caps["runtime_capture_spec_registration"].(map[string]any)["max_spec_bytes"] = 65536
			case "wrong-kind":
				caps["runtime_capture_spec_registration"].(map[string]any)["kind"] = "image_verification_spec"
			case "missing-writer":
				caps["tools"] = []string{"read_file", "exec"}
			case "registry-extra":
				caps["context_document_registry"].(map[string]any)["browser_ready"] = true
			}
			raw := mustImageEvidenceJSON(t, caps)
			if name == "decimal-budget" {
				raw = []byte(strings.Replace(string(raw), `"max_spec_bytes":16384`, `"max_spec_bytes":16384.0`, 1))
			}
			err := validateTeamContextOutputsPlan(plan, raw)
			if name == "valid" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			if name != "missing-writer" && name != "registry-extra" {
				require.NoError(t, validateTeamContextOutputsPlan(contextOutputPlan(t, "receipt", "write_file"), raw), "legacy image registration does not require the new capability")
			}
		})
	}
}

func TestTeamRuntimeCaptureRegistrationFreshEditsAndReadback(t *testing.T) {
	f := newRuntimeCaptureRegistrationFixture(t, "write_file")
	ctx := t.Context()
	_, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "oversize", f.tool, mustImageEvidenceJSON(t, map[string]any{"path": "docs/image-spec.json", "content": string(f.body) + strings.Repeat(" ", 16385-len(f.body))}))
	require.Error(t, err)
	f.body = append(f.body, []byte(strings.Repeat(" ", 16384-len(f.body)))...)
	f.request = mustImageEvidenceJSON(t, map[string]any{"path": "docs/image-spec.json", "content": string(f.body)})
	op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "capture-byte-boundary", f.tool, f.request)
	require.NoError(t, err)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", contextOutputResult(t, f), "completed"))
	candidate := runtimeCaptureRegistrationCandidate(t, f, op)
	for _, mode := range []string{"missing", "changed", "not_loaded"} {
		t.Run("addition-"+mode, func(t *testing.T) {
			e := registryCandidateEnvelope(t, f, candidate)
			last := len(e.FileContext) - 1
			switch mode {
			case "missing":
				e.FileContext = e.FileContext[:last]
			case "changed":
				e.FileContext[last].Body, e.FileContext[last].Digest = "{}", TeamBytesDigest([]byte("{}"))
			case "not_loaded":
				e.FileContext[last].State, e.FileContext[last].Body, e.FileContext[last].Digest = "not_loaded", "", ""
			}
			_, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, e))
			require.Error(t, err)
		})
	}
	e := registryCandidateEnvelope(t, f, candidate)
	receipt, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	require.NoError(t, f.s.AcceptHandoff(ctx, f.owner, f.task.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
	for _, mode := range []string{"invalid-json", "deleted"} {
		t.Run("historical-"+mode, func(t *testing.T) {
			fresh := e
			fresh.FileContext = append([]dto.TeamContextFile(nil), e.FileContext...)
			fresh.BaseContextReceiptID, fresh.BaseDigest, fresh.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "fresh-capture-"+mode
			fresh.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
			last := len(fresh.FileContext) - 1
			fresh.FileContext[last].Body = "user is editing the capture specification"
			fresh.FileContext[last].Digest = TeamBytesDigest([]byte(fresh.FileContext[last].Body))
			if mode == "deleted" {
				fresh.FileContext[last].State, fresh.FileContext[last].Body, fresh.FileContext[last].Digest = "not_loaded", "", ""
			}
			updated, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, fresh))
			require.NoError(t, err)
			stored, err := f.contexts.Read(ctx, f.owner, updated.SnapshotID)
			require.NoError(t, err)
			var current dto.TeamContextEnvelope
			require.NoError(t, common.Unmarshal([]byte(stored.EnvelopeJSON), &current))
			require.Equal(t, fresh.FileContext[last], current.FileContext[last])
			receipt, e = updated, current
		})
	}
}
