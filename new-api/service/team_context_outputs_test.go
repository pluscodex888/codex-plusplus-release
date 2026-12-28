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
	"github.com/stretchr/testify/require"
)

type contextOutputFixture struct {
	s             TeamRunService
	contexts      TeamContextService
	owner         TeamOwner
	task          model.TeamTask
	bundle        *TeamRoleBundle
	grant         *dto.TeamExecutionGrant
	body, request []byte
	tool          string
}

func contextOutputPlan(t *testing.T, receiptID, tool string) dto.TeamPlan {
	t.Helper()
	plan := simpleTeamPlan(receiptID)
	plan.Tasks[0].RoleKey, plan.Tasks[0].ActivityKind = model.TeamRoleAssistant, "discovery"
	plan.Tasks[0].AllowedTools = []string{tool, "read_file", "exec"}
	plan.Tasks[0].WritePaths = []string{"docs"}
	plan.Tasks[0].AcceptanceIDs = []string{"spec-draft"}
	plan.Tasks[0].InputBindings = []dto.TeamPlannedInputBinding{{Key: "requirements", Ref: "context:" + receiptID}}
	plan.Tasks[1].ActivityKind = "discovery"
	plan.Tasks[1].InputBindings = []dto.TeamPlannedInputBinding{{Key: "candidate_artifacts", Ref: "task:code"}}
	plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "close", RoleKey: model.TeamRoleAssistant, ActivityKind: "discovery", Goal: "Coordinate remaining work", InputRefs: []string{"task:test"}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "project_state", Ref: "task:test"}}, Dependencies: []string{"test"}, AcceptanceCriteria: []string{"Retain remaining obligations"}, MaxModelSteps: 1})
	var fields map[string]any
	require.NoError(t, common.Unmarshal(mustImageEvidenceJSON(t, plan), &fields))
	fields["tasks"].([]any)[0].(map[string]any)["context_outputs"] = []any{map[string]any{"path": "docs/image-spec.json", "kind": "image_verification_spec"}}
	require.NoError(t, common.DecodeJsonStrict(mustImageEvidenceJSON(t, fields), &plan))
	return plan
}

func newContextOutputFixture(t *testing.T, tool string) contextOutputFixture {
	return newContextOutputFixtureWithVisualScope(t, tool, false)
}

func newContextOutputFixtureWithVisualScope(t *testing.T, tool string, visual bool, legacyVisualClient ...bool) contextOutputFixture {
	t.Helper()
	ctx := context.Background()
	s, contexts, owner, e, receipt := teamRunFixture(t)
	e.ToolsCapabilities = mustImageEvidenceJSON(t, map[string]any{"tools": []string{tool, "read_file", "exec"}, "context_document_registry": map[string]any{"schema": "document_registry/v1", "write_evidence": "fixed-context-write/v1"}})
	if visual {
		prepareVisualProtectionFixture(t, s, &e)
	}
	if len(legacyVisualClient) > 0 && legacyVisualClient[0] {
		var caps map[string]any
		require.NoError(t, common.Unmarshal(e.ToolsCapabilities, &caps))
		delete(caps, "image_verification_spec_versions")
		e.ToolsCapabilities = mustImageEvidenceJSON(t, caps)
	}
	e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "context-output-input"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	r, err := contexts.Submit(ctx, owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	run, _ := startTeamRun(t, s, owner, r)
	plan := contextOutputPlan(t, r.SnapshotID, tool)
	if visual {
		plan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
		plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + r.SnapshotID}
	}
	candidate, err := s.ProposePlan(ctx, owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
	bundle, err := s.PrepareRoleBundleFromPlan(ctx, owner, run.RunID, task.ID, "context-output-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	grant, err := s.IssueGrant(ctx, owner, run.RunID, task.ID, "client1")
	require.NoError(t, err)
	body := verificationGolden(t, "spec")
	if visual {
		body = visualProtectionGolden(t, "spec-v2.json")
	}
	request := mustImageEvidenceJSON(t, map[string]any{"path": "docs/image-spec.json", "content": string(body)})
	return contextOutputFixture{s, contexts, owner, task, bundle, grant, body, request, tool}
}

func contextOutputResult(t *testing.T, f contextOutputFixture) []byte {
	t.Helper()
	if f.tool == "create_file" {
		return mustImageEvidenceJSON(t, map[string]any{"creation": map[string]any{"path": "docs/image-spec.json", "kind": "file", "created": true, "sha256": TeamBytesDigest(f.body), "bytes": len(f.body)}})
	}
	return mustImageEvidenceJSON(t, map[string]any{"success": true, "exit_code": 0, "contentItems": []any{map[string]any{"type": "inputText", "text": "actual fixed-write process result"}}, "artifacts": []any{map[string]any{"path": "docs/image-spec.json", "digest": TeamBytesDigest(f.body), "state": "completed"}}})
}

func TestTeamContextOutputsActualPlanWriteAndRoleHandoff(t *testing.T) {
	for _, tool := range []string{"write_file", "create_file"} {
		t.Run(tool, func(t *testing.T) {
			f := newContextOutputFixture(t, tool)
			ctx := context.Background()
			op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "write-spec", tool, f.request)
			require.NoError(t, err)
			require.NotNil(t, op.RequestJSON)
			require.Equal(t, string(f.request), string(*op.RequestJSON))
			require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", contextOutputResult(t, f), "completed"))
			require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
			facts, err := teamRoleFacts(f.s.DB, f.task, *f.bundle)
			require.NoError(t, err)
			artifactRef := "artifact:" + op.ID + ":docs/image-spec.json"
			found := false
			for _, fact := range facts {
				if fact.Ref == artifactRef {
					found = true
					require.Equal(t, TeamBytesDigest(f.body), fact.Digest)
					require.Empty(t, fact.TestOutcome)
				}
			}
			require.True(t, found)
			result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.task.ID, RoleKey: f.task.RoleKey, ContractVersion: f.bundle.Contract.ContractVersion, InputSnapshotID: f.bundle.InputSnapshotID, ActivityKind: f.bundle.ActivityKind, Outcome: "delivered", Summary: "Created a draft specification; no image or semantic acceptance claimed", Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: artifactRef, Digest: TeamBytesDigest(f.body), Status: "draft", AcceptanceIDs: []string{"spec-draft"}}}, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, NextRecipient: model.TeamRoleRegressionTesting}
			raw := mustImageEvidenceJSON(t, result)
			step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "spec-role-result", raw)
			candidate, err := f.s.SubmitRoleResult(ctx, f.owner, f.task.RunID, TeamRoleSubmitRequest{GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
			require.NoError(t, err)
			_, registry, err := teamDocumentRegistryFromHandoff([]byte(candidate.Content))
			require.NoError(t, err)
			require.NotNil(t, registry)
			require.Len(t, registry.Entries, 1)
			require.Equal(t, op.ID, registry.Entries[0].Source.OperationID)
			require.Equal(t, op.ResultDigest, registry.Entries[0].Source.OperationResultDigest)
			commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, candidate, dto.TeamContextFile{Path: "docs/image-spec.json", Scope: "project", State: "loaded", Body: string(f.body), Digest: TeamBytesDigest(f.body)})
			var source, review model.TeamTask
			require.NoError(t, f.s.DB.First(&source, "id = ?", f.task.ID).Error)
			require.Equal(t, "handed_off", source.State)
			require.NoError(t, f.s.DB.Where("run_id = ? AND task_key = ?", f.task.RunID, "test").First(&review).Error)
			_, err = f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.task.RunID, review.ID, "context-output-review", time.Now().Unix()+600)
			requireTeamContextError(t, err, "team_run_conflict")
			var continuation model.TeamContextContinuation
			require.NoError(t, f.s.DB.Where("run_id = ? AND trigger_candidate_id = ?", f.task.RunID, candidate.ID).First(&continuation).Error)
			require.Equal(t, "pending_quiescence", continuation.State)
			require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, f.task.RunID, "client1"))
			plan := continuationTestPlan(t, f, continuation)
			next, err := f.s.ProposePlan(ctx, f.owner, f.task.RunID, continuation.TargetPlanVersion, plan)
			require.NoError(t, err)
			commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, next)
			review = model.TeamTask{}
			require.NoError(t, f.s.DB.Where("run_id = ? AND task_key = ? AND plan_version = ?", f.task.RunID, "test", continuation.TargetPlanVersion).First(&review).Error)
			bundle, err := f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.task.RunID, review.ID, "context-output-continuation-review", time.Now().Unix()+600)
			require.NoError(t, err)
			require.Len(t, bundle.ReviewTargets, 1)
			require.Equal(t, source.ID, bundle.ReviewTargets[0].TaskID)
			require.Equal(t, source.ResultDigest, bundle.ReviewTargets[0].ResultDigest)
			var sourceBundle model.TeamRoleBundleRecord
			require.NoError(t, f.s.DB.Where("run_id = ? AND task_id = ?", f.task.RunID, source.ID).First(&sourceBundle).Error)
			require.Equal(t, f.bundle.Digest, sourceBundle.Digest)
			grant, err := f.s.IssueGrant(ctx, f.owner, f.task.RunID, review.ID, "client1")
			require.NoError(t, err)
			require.Equal(t, continuation.TargetPlanVersion, grant.RunVersion)
			require.NoError(t, f.s.DB.First(&source, "id = ?", f.task.ID).Error)
			require.Equal(t, "handed_off", source.State, "registry and the next review grant do not accept the source")
			require.Equal(t, continuation.SourcePlanVersion, source.PlanVersion)
		})
	}
}

func TestTeamContextOutputsRequireExactCapabilityRoleAndPaths(t *testing.T) {
	plan := contextOutputPlan(t, "receipt", "write_file")
	caps := json.RawMessage(`{"tools":["write_file"],"context_document_registry":{"schema":"document_registry/v1","write_evidence":"fixed-context-write/v1"}}`)
	require.NoError(t, validateTeamContextOutputsPlan(plan, caps))
	for _, name := range []string{"legacy-client", "wrong-schema", "wrong-evidence", "extra-descriptor", "unsupported-writer", "image-role", "main-program", "wrong-kind", "outside-grant", "traversal", "reserved", "case-collision", "too-many"} {
		t.Run(name, func(t *testing.T) {
			var changed dto.TeamPlan
			require.NoError(t, common.Unmarshal(mustImageEvidenceJSON(t, plan), &changed))
			input := caps
			switch name {
			case "legacy-client":
				input = json.RawMessage(`{"tools":["write_file"]}`)
			case "wrong-schema":
				input = json.RawMessage(`{"tools":["write_file"],"context_document_registry":{"schema":"document_registry/v2","write_evidence":"fixed-context-write/v1"}}`)
			case "wrong-evidence":
				input = json.RawMessage(`{"tools":["write_file"],"context_document_registry":{"schema":"document_registry/v1","write_evidence":"unchecked"}}`)
			case "extra-descriptor":
				input = json.RawMessage(`{"tools":["write_file"],"context_document_registry":{"schema":"document_registry/v1","write_evidence":"fixed-context-write/v1","trust_all":true}}`)
			case "unsupported-writer":
				input = json.RawMessage(`{"tools":["exec"],"context_document_registry":{"schema":"document_registry/v1","write_evidence":"fixed-context-write/v1"}}`)
			case "image-role":
				changed.Tasks[0].RoleKey = model.TeamRoleArt
			case "main-program":
				changed.Tasks[0].RoleKey = model.TeamRoleMainProgram
			case "wrong-kind":
				changed.Tasks[0].ContextOutputs[0].Kind = "arbitrary_file"
			case "outside-grant":
				changed.Tasks[0].ContextOutputs[0].Path = "other/spec.json"
			case "traversal":
				changed.Tasks[0].ContextOutputs[0].Path = "docs/../secret.json"
			case "reserved":
				changed.Tasks[0].ContextOutputs[0].Path = "docs/CON.json"
			case "case-collision":
				changed.Tasks[0].ContextOutputs = append(changed.Tasks[0].ContextOutputs, dto.TeamContextOutput{Path: "docs/IMAGE-SPEC.json", Kind: teamImageSpecContextOutput})
			case "too-many":
				changed.Tasks[0].ContextOutputs = make([]dto.TeamContextOutput, 9)
			}
			require.Error(t, validateTeamContextOutputsPlan(changed, input))
		})
	}
	plan.Tasks[0].ContextOutputs = nil
	require.NoError(t, validateTeamContextOutputsPlan(plan, json.RawMessage(`{"tools":[]}`)))
	require.NotContains(t, string(mustImageEvidenceJSON(t, plan)), "context_outputs")
}

func TestTeamContextOutputsRealPlanRejectsLegacyClient(t *testing.T) {
	s, _, owner, _, receipt := teamRunFixture(t)
	run, _ := startTeamRun(t, s, owner, receipt)
	_, err := s.ProposePlan(context.Background(), owner, run.RunID, run.Version, contextOutputPlan(t, receipt.SnapshotID, "write_file"))
	requireTeamContextError(t, err, "team_context_outputs_plan_invalid")
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamHandoffCandidate{}).Where("run_id = ?", run.RunID).Count(&count).Error)
	require.Zero(t, count)
}

func TestTeamContextOutputsAdmissionKeepsOriginalRequestAndBounds(t *testing.T) {
	f := newContextOutputFixture(t, "write_file")
	ctx := context.Background()
	for _, name := range []string{"null-content", "invalid-json", "wrong-schema", "oversize", "case-path", "extra-key"} {
		t.Run(name, func(t *testing.T) {
			request := map[string]any{"path": "docs/image-spec.json", "content": string(f.body)}
			switch name {
			case "null-content":
				request["content"] = nil
			case "invalid-json":
				request["content"] = "{"
			case "wrong-schema":
				request["content"] = `{"schema":"other"}`
			case "oversize":
				request["content"] = strings.Repeat(" ", 64*1024) + string(f.body)
			case "case-path":
				request["path"] = "docs/IMAGE-spec.json"
			case "extra-key":
				request["overwrite_anything"] = true
			}
			_, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", name, "write_file", mustImageEvidenceJSON(t, request))
			require.Error(t, err)
		})
	}
	op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "frozen", "write_file", f.request)
	require.NoError(t, err)
	require.Equal(t, string(f.request), string(*op.RequestJSON))
	expected, _ := TeamJSONDigest(f.request)
	require.Equal(t, expected, op.RequestDigest)
	retry, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "frozen", "write_file", f.request)
	require.NoError(t, err)
	require.Equal(t, op.ID, retry.ID)
	// Simulate an old admitted NULL row, never backfill its provenance on retry.
	require.NoError(t, f.s.DB.Model(op).Update("request_json", nil).Error)
	retry, err = f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "frozen", "write_file", f.request)
	require.NoError(t, err)
	require.Nil(t, retry.RequestJSON)
	require.Error(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", contextOutputResult(t, f), "completed"))
	other := mustImageEvidenceJSON(t, map[string]any{"path": "docs/ordinary.txt", "content": "unchanged ordinary tool"})
	ordinary, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "ordinary", "write_file", other)
	require.NoError(t, err)
	require.Nil(t, ordinary.RequestJSON)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, ordinary.ID, "client1", []byte(`{"stdout":"ordinary result"}`), "completed"))
}

func TestTeamContextOutputsRejectMismatchedCompletion(t *testing.T) {
	for _, tool := range []string{"write_file", "create_file"} {
		t.Run(tool, func(t *testing.T) {
			f := newContextOutputFixture(t, tool)
			ctx := context.Background()
			op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "result-check", tool, f.request)
			require.NoError(t, err)
			for _, name := range []string{"path", "sha", "state-or-created", "directory-or-extra", "size-or-exit", "self-pass"} {
				t.Run(name, func(t *testing.T) {
					var result map[string]any
					require.NoError(t, common.Unmarshal(contextOutputResult(t, f), &result))
					if tool == "write_file" {
						a := result["artifacts"].([]any)[0].(map[string]any)
						switch name {
						case "path":
							a["path"] = "docs/other.json"
						case "sha":
							a["digest"] = strings.Repeat("a", 64)
						case "state-or-created":
							a["state"] = "failed"
						case "directory-or-extra":
							result["artifacts"] = append(result["artifacts"].([]any), a)
						case "size-or-exit":
							result["exit_code"] = 1
						case "self-pass":
							result["test_outcome"] = "pass"
						}
					} else {
						a := result["creation"].(map[string]any)
						switch name {
						case "path":
							a["path"] = "docs/other.json"
						case "sha":
							a["sha256"] = strings.Repeat("a", 64)
						case "state-or-created":
							a["created"] = false
						case "directory-or-extra":
							a["kind"] = "directory"
						case "size-or-exit":
							a["bytes"] = float64(len(f.body) + 1)
						case "self-pass":
							result["test_outcome"] = "pass"
						}
					}
					require.Error(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", mustImageEvidenceJSON(t, result), "completed"))
				})
			}
			foreign := f.owner
			foreign.AnswerUserID = "foreign"
			require.Error(t, f.s.RecordToolResult(ctx, foreign, op.ID, "client1", contextOutputResult(t, f), "completed"))
			require.Error(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "other-client", contextOutputResult(t, f), "completed"))
			require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", contextOutputResult(t, f), "completed"))
			require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", contextOutputResult(t, f), "completed"))
		})
	}
}

func TestTeamContextOutputsFailedUnknownAndReadExecAreNotWriteProof(t *testing.T) {
	for _, kind := range []string{"failed", "unknown", "read_file", "exec"} {
		t.Run(kind, func(t *testing.T) {
			f := newContextOutputFixture(t, "create_file")
			ctx := context.Background()
			tool, request := "create_file", f.request
			if kind == "read_file" {
				tool = kind
				request = []byte(`{"path":"docs/image-spec.json"}`)
			}
			if kind == "exec" {
				tool = kind
				request = []byte(`{"cmd":"model-authored stdout is not file provenance"}`)
			}
			op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "not-proof", tool, request)
			require.NoError(t, err)
			state := "completed"
			result := mustImageEvidenceJSON(t, map[string]any{"artifacts": []any{map[string]any{"path": "docs/image-spec.json", "digest": TeamBytesDigest(f.body), "state": "completed"}}})
			if kind == "failed" || kind == "unknown" {
				state = kind
				result = []byte(`{"creation":{"path":"docs/image-spec.json","kind":"file","created":false},"error":"file_conflict"}`)
				require.Error(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", contextOutputResult(t, f), state))
			}
			require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", result, state))
			facts, err := teamRoleFacts(f.s.DB, f.task, *f.bundle)
			if kind == "unknown" {
				requireTeamContextError(t, err, "team_operations_pending")
				return
			}
			require.NoError(t, err)
			for _, fact := range facts {
				require.NotEqual(t, "artifact", fact.Kind)
			}
		})
	}
}

func TestTeamContextOutputsPersistentProvenanceIsRevalidated(t *testing.T) {
	for _, change := range []string{"request", "grant-epoch", "source-role", "declaration"} {
		t.Run(change, func(t *testing.T) {
			f := newContextOutputFixture(t, "create_file")
			ctx := context.Background()
			op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "persisted", f.tool, f.request)
			require.NoError(t, err)
			require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", contextOutputResult(t, f), "completed"))
			switch change {
			case "request":
				require.NoError(t, f.s.DB.Model(op).Update("request_json", `{"path":"docs/image-spec.json","content":"different"}`).Error)
			case "grant-epoch":
				require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", op.GrantID).Update("worker_epoch", 999).Error)
			default:
				var spec dto.TeamPlannedTask
				require.NoError(t, common.Unmarshal([]byte(f.task.Specification), &spec))
				if change == "source-role" {
					spec.RoleKey = model.TeamRoleArt
				} else {
					spec.ContextOutputs = nil
				}
				require.NoError(t, f.s.DB.Model(&f.task).Update("specification", string(mustImageEvidenceJSON(t, spec))).Error)
			}
			_, err = teamRoleFacts(f.s.DB, f.task, *f.bundle)
			require.Error(t, err)
		})
	}
}

func TestTeamContextOutputsWindowsFailureDoesNotPublishArtifact(t *testing.T) {
	f := newContextOutputFixture(t, "write_file")
	ctx := context.Background()
	op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "windows-failure", f.tool, f.request)
	require.NoError(t, err)
	result := []byte(`{"success":false,"exit_code":1,"contentItems":[{"type":"inputText","text":"{\"exitCode\":1,\"stdout\":\"\",\"stderr\":\"write failed\"}"}]}`)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", result, "failed"))
	facts, err := teamRoleFacts(f.s.DB, f.task, *f.bundle)
	require.NoError(t, err)
	require.Len(t, facts, 1)
	require.Equal(t, "tool_result", facts[0].Kind)
	require.Empty(t, facts[0].TestOutcome)
}
