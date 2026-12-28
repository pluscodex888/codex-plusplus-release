package service

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func visualProtectionGolden(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("../docs/team-visual-protection-v2-20261002/" + name)
	require.NoError(t, err)
	return raw
}

func prepareVisualProtectionFixture(t *testing.T, s TeamRunService, e *dto.TeamContextEnvelope) {
	t.Helper()
	var snapshot model.TeamExecutionSnapshot
	require.NoError(t, s.DB.First(&snapshot, 1).Error)
	var config model.TeamExecutionConfig
	require.NoError(t, common.Unmarshal([]byte(snapshot.ConfigJSON), &config))
	config.TemplateKey, config.ExecutionConfigRevision = model.TeamTemplateHeavy, 2
	raw, err := common.Marshal(config)
	require.NoError(t, err)
	snapshot.ID, snapshot.ExecutionConfigRevision = 0, 2
	snapshot.ConfigJSON, snapshot.Digest = string(raw), TeamBytesDigest(raw)
	require.NoError(t, s.DB.Create(&snapshot).Error)
	require.NoError(t, s.DB.Model(&model.Team{}).Where("id = ?", snapshot.TeamID).Update("execution_config_revision", 2).Error)
	var caps map[string]any
	require.NoError(t, common.Unmarshal(e.ToolsCapabilities, &caps))
	caps["image_verification_spec_versions"] = []string{"team-image-verification-spec/v1", teamImageVerificationSpecV2}
	e.ToolsCapabilities = mustImageEvidenceJSON(t, caps)
	body := visualProtectionGolden(t, "requirements.txt")
	e.FileContext = append(e.FileContext, dto.TeamContextFile{Path: "docs/business.md", Scope: "project", State: "loaded", Body: string(body), Digest: TeamBytesDigest(body)})
}

func TestTeamVisualProtectionSharedV2Contract(t *testing.T) {
	parsed, err := parseTeamImageVerificationSpec(visualProtectionGolden(t, "spec-v2.json"))
	require.NoError(t, err)
	require.NotNil(t, parsed.VisualScope)
	require.Equal(t, "checkout-ui", parsed.VisualScope.BaselineID)
	require.Len(t, parsed.VisualScope.States, 2)
	legacy, err := parseTeamImageVerificationSpec(verificationGolden(t, "spec"))
	require.NoError(t, err)
	require.Nil(t, legacy.VisualScope)
	var negatives []struct {
		Name string `json:"name"`
		Raw  string `json:"raw"`
	}
	require.NoError(t, common.Unmarshal(visualProtectionGolden(t, "invalid-wire.json"), &negatives))
	for _, negative := range negatives {
		t.Run(negative.Name, func(t *testing.T) {
			_, err := parseTeamImageVerificationSpec([]byte(negative.Raw))
			require.Error(t, err)
		})
	}
	for _, kind := range []string{"missing", "empty", "state_duplicate", "state_unsorted", "state_null", "requirement_null", "requirement_alias", "path_empty", "path_null", "path_duplicate", "path_case_duplicate", "path_unsorted", "path_backslash", "path_ads", "path_device", "revision_zero", "revision_unsafe", "too_many_states", "too_many_paths", "unknown_version"} {
		t.Run(kind, func(t *testing.T) {
			var spec map[string]any
			require.NoError(t, common.Unmarshal(visualProtectionGolden(t, "spec-v2.json"), &spec))
			scope := spec["visual_scope"].(map[string]any)
			states := scope["states"].([]any)
			first := states[0].(map[string]any)
			switch kind {
			case "missing":
				delete(spec, "visual_scope")
			case "empty":
				scope["states"] = []any{}
			case "state_duplicate":
				states[1] = states[0]
			case "state_unsorted":
				states[0], states[1] = states[1], states[0]
			case "state_null":
				states[0] = nil
			case "requirement_null":
				first["requirement_documents"] = []any{nil}
			case "requirement_alias":
				item := first["requirement_documents"].([]any)[0].(map[string]any)
				item["Ref"] = item["ref"]
				delete(item, "ref")
			case "path_empty":
				first["implementation_paths"] = []string{}
			case "path_null":
				first["implementation_paths"] = []any{nil}
			case "path_duplicate":
				first["implementation_paths"] = []string{"web", "web"}
			case "path_case_duplicate":
				first["implementation_paths"] = []string{"Web", "web"}
			case "path_unsorted":
				first["implementation_paths"] = []string{"z", "a"}
			case "path_backslash":
				first["implementation_paths"] = []string{`web\checkout`}
			case "path_ads":
				first["implementation_paths"] = []string{"web:stream"}
			case "path_device":
				first["implementation_paths"] = []string{"web/CON.txt"}
			case "revision_zero":
				scope["revision"] = 0
			case "revision_unsafe":
				scope["revision"] = int64(9007199254740992)
			case "too_many_states":
				list := []any{}
				for i := 0; i < 33; i++ {
					copy := map[string]any{}
					for k, v := range first {
						copy[k] = v
					}
					copy["state_id"] = fmt.Sprintf("state-%02d", i)
					list = append(list, copy)
				}
				scope["states"] = list
			case "too_many_paths":
				list := []string{}
				for i := 0; i < 33; i++ {
					list = append(list, fmt.Sprintf("path-%02d", i))
				}
				first["implementation_paths"] = list
			case "unknown_version":
				spec["schema"] = "team-image-verification-spec/v3"
			}
			_, err := parseTeamImageVerificationSpec(mustImageEvidenceJSON(t, spec))
			require.Error(t, err)
		})
	}
}

func TestTeamVisualProtectionWindowsSharedReaderCases(t *testing.T) {
	var cases []struct {
		Name string `json:"name"`
		OK   bool   `json:"ok"`
		Raw  string `json:"raw"`
	}
	require.NoError(t, common.Unmarshal(visualProtectionGolden(t, "reader-cases.json"), &cases))
	require.NotEmpty(t, cases)
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			_, err := parseTeamImageVerificationSpec([]byte(tc.Raw))
			if tc.Name == "old-asset-budget-stays-512" {
				// Explicit pre-existing platform difference: NA's ordinary asset
				// path budget is 4096, Windows is 512. Scope paths are 1024 on both.
				// Do not silently change the old NA asset contract to fit this case.
				require.NoError(t, err)
			} else if tc.OK {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func visualProtectionCandidate(t *testing.T, f contextOutputFixture) *model.TeamHandoffCandidate {
	t.Helper()
	ctx := context.Background()
	op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "v2-write", f.tool, f.request)
	require.NoError(t, err)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", contextOutputResult(t, f), "completed"))
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.task.ID, RoleKey: f.task.RoleKey, ContractVersion: f.bundle.Contract.ContractVersion, InputSnapshotID: f.bundle.InputSnapshotID, ActivityKind: f.bundle.ActivityKind, Outcome: "delivered", Summary: "Visual specification draft, not a user approval", Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":docs/image-spec.json", Digest: TeamBytesDigest(f.body), Status: "draft", AcceptanceIDs: []string{"spec-draft"}}}, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, NextRecipient: model.TeamRoleRegressionTesting}
	raw := mustImageEvidenceJSON(t, result)
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "v2-role-result", raw)
	candidate, err := f.s.SubmitRoleResult(ctx, f.owner, f.task.RunID, TeamRoleSubmitRequest{GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	return candidate
}

func TestTeamVisualProtectionActualWriteACKInstallsRestriction(t *testing.T) {
	for _, tool := range []string{"write_file", "create_file"} {
		t.Run(tool, func(t *testing.T) {
			f := newContextOutputFixtureWithVisualScope(t, tool, true)
			candidate := visualProtectionCandidate(t, f)
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamVisualProtectionPath{}).Count(&count).Error)
			require.Zero(t, count)
			e := registryCandidateEnvelope(t, f, candidate)
			receipt, err := f.contexts.Submit(context.Background(), f.owner, encodeTeamContext(t, e))
			require.NoError(t, err)
			require.NoError(t, f.s.DB.Model(&model.TeamVisualProtectionPath{}).Count(&count).Error)
			require.Zero(t, count, "receipt upload alone is not the role ACK")
			require.NoError(t, f.s.AcceptHandoff(context.Background(), f.owner, f.task.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
			require.NoError(t, f.s.AcceptHandoff(context.Background(), f.owner, f.task.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
			var rows []model.TeamVisualProtectionRevision
			require.NoError(t, f.s.DB.Find(&rows).Error)
			require.Len(t, rows, 1)
			assert.Equal(t, receipt.SnapshotID, rows[0].CommittedReceiptID)
			assert.Equal(t, TeamBytesDigest(f.body), rows[0].SpecSHA256)
			require.NoError(t, f.s.DB.Model(&model.TeamVisualProtectionPath{}).Count(&count).Error)
			require.EqualValues(t, 2, count)
			require.Error(t, f.s.DB.Model(&rows[0]).Update("spec_sha256", strings.Repeat("a", 64)).Error)
			require.Error(t, f.s.DB.Delete(&rows[0]).Error)
			var path model.TeamVisualProtectionPath
			require.NoError(t, f.s.DB.First(&path).Error)
			require.Error(t, f.s.DB.Delete(&path).Error)
			// New plan/context epochs do not remove project restrictions. No design
			// approval or tool-start authorization is created by this registration.
			run, err := f.s.Read(context.Background(), f.owner, f.task.RunID)
			require.NoError(t, err)
			run.WorkspaceEpoch = "new-workspace-epoch"
			hit, err := teamVisualProtectionExists(f.s.DB, *run, "web/checkout/button.tsx")
			require.NoError(t, err)
			require.True(t, hit)
		})
	}
}

func TestTeamVisualProtectionChangedRequirementACKCannotInstall(t *testing.T) {
	f := newContextOutputFixtureWithVisualScope(t, "write_file", true)
	candidate := visualProtectionCandidate(t, f)
	e := registryCandidateEnvelope(t, f, candidate)
	for i := range e.FileContext {
		if e.FileContext[i].Path == "docs/business.md" {
			e.FileContext[i].Body += " modified"
			e.FileContext[i].Digest = TeamBytesDigest([]byte(e.FileContext[i].Body))
		}
	}
	receipt, err := f.contexts.Submit(context.Background(), f.owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	requireTeamContextError(t, f.s.AcceptHandoff(context.Background(), f.owner, f.task.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID), "team_visual_protection_invalid")
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamVisualProtectionRevision{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, f.s.DB.Model(&model.TeamVisualProtectionPath{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestTeamVisualProtectionV2WriteRequiresNegotiatedHeavyAndLoadedRequirements(t *testing.T) {
	for _, kind := range []string{"legacy_client", "wrong_requirement", "non_heavy"} {
		t.Run(kind, func(t *testing.T) {
			var f contextOutputFixture
			if kind == "non_heavy" {
				f = newContextOutputFixture(t, "write_file")
				f.body = visualProtectionGolden(t, "spec-v2.json")
			} else {
				f = newContextOutputFixtureWithVisualScope(t, "write_file", true)
			}
			if kind == "legacy_client" {
				// A real old-client fixture cannot write the v2 body; its accepted
				// capabilities are not upgraded from a later caller's claimed flag.
				f = newContextOutputFixtureWithVisualScope(t, "write_file", true, true)
			}
			if kind == "wrong_requirement" {
				f.body = []byte(strings.Replace(string(f.body), "c03251a4214eae1703bd5f2cad3b1b7c86e8cdab9ded5ec47cdeab890d674d21", strings.Repeat("a", 64), -1))
			}
			f.request = mustImageEvidenceJSON(t, map[string]any{"path": "docs/image-spec.json", "content": string(f.body)})
			_, err := f.s.AdmitToolOperation(context.Background(), f.owner, f.grant.GrantID, f.grant.Token, "client1", "bad-v2", f.tool, f.request)
			requireTeamContextError(t, err, "team_visual_protection_invalid")
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}

// This is deliberately the persistence primitive's fixture, not 65 client
// HANDOFFs. Actual fixed-write/ACK provenance is exercised separately above.
// Existing document_registry/v1's 64-entry working set remains a separate
// protocol migration concern and is not claimed solved by this test.
func persistVisualProtectionFixture(t *testing.T, s TeamRunService, run model.TeamRun, revision int64, paths []string) {
	t.Helper()
	scope := dto.TeamVisualProtectionScope{BaselineID: "test-baseline", Revision: revision, States: []dto.TeamVisualProtectionState{{StateID: "state", PageID: "page", RequirementDocuments: []dto.TeamVisualRequirementDocument{{RequirementID: "requirement", Ref: "file:docs/business.md", SHA256: TeamBytesDigest([]byte("fixture requirement"))}}, ImplementationPaths: paths}}}
	raw := mustImageEvidenceJSON(t, scope)
	_, err := parseTeamVisualProtectionScope(raw)
	require.NoError(t, err)
	key := mustImageEvidenceJSON(t, []any{run.OwnerKey, run.ProjectID, scope.BaselineID, revision})
	digest, err := TeamJSONDigest(raw)
	require.NoError(t, err)
	row := model.TeamVisualProtectionRevision{ID: TeamBytesDigest(key), OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, BaselineID: scope.BaselineID, Revision: revision, SourceRunID: run.ID, SourceTaskID: "fixture-task", SourceCandidateID: "fixture-ack", CommittedReceiptID: "fixture-receipt", ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, SpecPath: fmt.Sprintf("docs/visual-%d.json", revision), SpecSHA256: TeamBytesDigest(raw), ScopeJSON: model.TeamDocument(raw), ScopeDigest: digest}
	require.NoError(t, s.DB.Transaction(func(tx *gorm.DB) error {
		if err := lockTeamVisualProtectionProject(tx, run); err != nil {
			return err
		}
		return persistTeamVisualProtectionRevisionTx(tx, row, scope)
	}))
}

func TestTeamVisualProtectionProjectionHasNoLifetimeRevisionLimit(t *testing.T) {
	o, _ := roleRelayFixture(t)
	for revision := int64(1); revision <= 65; revision++ {
		persistVisualProtectionFixture(t, o.Service, o.Authorization.Run, revision, []string{"web/checkout"})
	}
	var revisions, paths int64
	require.NoError(t, o.Service.DB.Model(&model.TeamVisualProtectionRevision{}).Count(&revisions).Error)
	require.EqualValues(t, 65, revisions)
	require.NoError(t, o.Service.DB.Model(&model.TeamVisualProtectionPath{}).Count(&paths).Error)
	require.EqualValues(t, 1, paths)
	persistVisualProtectionFixture(t, o.Service, o.Authorization.Run, 66, []string{"web/checkout/button"})
	persistVisualProtectionFixture(t, o.Service, o.Authorization.Run, 66, []string{"web/checkout/button"})
	hit, err := teamVisualProtectionExists(o.Service.DB, o.Authorization.Run, "web/checkout/other")
	require.NoError(t, err)
	require.True(t, hit, "a later narrow mapping cannot delete the previous scope")
	require.NoError(t, o.Service.DB.Model(&model.TeamVisualProtectionRevision{}).Count(&revisions).Error)
	require.EqualValues(t, 66, revisions)
}

func TestTeamVisualProtectionPathBoundaryAndOwnerIsolation(t *testing.T) {
	o, _ := roleRelayFixture(t)
	persistVisualProtectionFixture(t, o.Service, o.Authorization.Run, 1, []string{"web/checkout", "web/literal_!%"})
	for _, tc := range []struct {
		path string
		want bool
	}{{"web", true}, {"web/checkout", true}, {"WEB/Checkout/a.ts", true}, {"web/checkout-other", false}, {"web-checkout", false}, {"web/literal", false}, {"web/literal_!%", true}, {"web/literalZxY", false}, {"backend", false}, {".", true}} {
		t.Run(tc.path, func(t *testing.T) {
			got, err := teamVisualProtectionExists(o.Service.DB, o.Authorization.Run, tc.path)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
	for _, field := range []string{"owner", "project"} {
		t.Run(field, func(t *testing.T) {
			other := o.Authorization.Run
			if field == "owner" {
				other.OwnerKey = "different-owner"
			} else {
				other.ProjectID = "different-project"
			}
			hit, err := teamVisualProtectionExists(o.Service.DB, other, "web")
			require.NoError(t, err)
			require.False(t, hit)
		})
	}
}

func TestTeamVisualProtectionOmittedRefsFenceActualEntrypoints(t *testing.T) {
	for _, stage := range []string{"renew", "reserve", "relay_reserve", "begin_model", "begin_wire", "admit"} {
		t.Run(stage, func(t *testing.T) {
			o, info := roleRelayFixture(t)
			a, ctx := o.Authorization, context.Background()
			request := []byte(`{"model":"gemini-3.1-pro","reasoning":{"effort":"high"}}`)
			var step *model.TeamModelStep
			var err error
			if stage == "begin_model" {
				step, err = o.Service.ReserveModelStep(ctx, a.Owner, a.Metadata.GrantID, a.Metadata.GrantToken, a.Metadata.ClientInstanceID, "before-protection", request, 19)
				require.NoError(t, err)
			}
			if stage == "begin_wire" {
				_, err = o.Reserve(ctx, info)
				require.NoError(t, err)
			}
			before, err := o.Service.Read(ctx, a.Owner, a.Run.ID)
			require.NoError(t, err)
			persistVisualProtectionFixture(t, o.Service, a.Run, 1, []string{"src"})
			var task model.TeamTask
			require.NoError(t, o.Service.DB.First(&task, "id = ?", a.Task.ID).Error)
			require.NotContains(t, string(task.Specification), "visual_design_refs")
			switch stage {
			case "renew":
				_, err = o.Service.RenewGrant(ctx, a.Owner, a.Run.ID, a.Metadata.GrantID, a.Metadata.GrantToken, a.Metadata.ClientInstanceID)
			case "reserve":
				_, err = o.Service.ReserveModelStep(ctx, a.Owner, a.Metadata.GrantID, a.Metadata.GrantToken, a.Metadata.ClientInstanceID, "blocked", request, 19)
			case "relay_reserve":
				_, err = o.Reserve(ctx, info)
			case "begin_model":
				err = o.Service.BeginModelSend(ctx, a.Owner, a.Metadata.GrantID, a.Metadata.GrantToken, a.Metadata.ClientInstanceID, step.ID)
			case "begin_wire":
				err = o.BeginWireSend(ctx, "responses", a.Request)
			case "admit":
				_, err = o.Service.AdmitToolOperation(ctx, a.Owner, a.Metadata.GrantID, a.Metadata.GrantToken, a.Metadata.ClientInstanceID, "blocked", "exec", []byte(`{"command":"true"}`))
			}
			requireTeamContextError(t, err, "team_visual_execution_unavailable")
			after, err := o.Service.Read(ctx, a.Owner, a.Run.ID)
			require.NoError(t, err)
			assert.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
			assert.Equal(t, before.ReservedQuota, after.ReservedQuota)
			assert.Equal(t, before.SettledQuota, after.SettledQuota)
			var count int64
			require.NoError(t, o.Service.DB.Model(&model.TeamToolOperation{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestTeamVisualProtectionOmittedRefsIssueAndUnrelatedFixedTools(t *testing.T) {
	for _, kind := range []string{"overlap", "parent", "outside", "readonly", "unknown_exec"} {
		t.Run(kind, func(t *testing.T) {
			s, contexts, owner, e, receipt := teamRunFixture(t)
			ctx := context.Background()
			e.ToolsCapabilities = []byte(`{"tools":["exec","write_file","read_file"]}`)
			e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
			e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "scoped-write-caps"
			e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
			receipt, err := contexts.Submit(ctx, owner, encodeTeamContext(t, e))
			require.NoError(t, err)
			accepted, _ := startTeamRun(t, s, owner, receipt)
			plan := simpleTeamPlan(receipt.SnapshotID)
			spec := &plan.Tasks[0]
			spec.AllowedTools = []string{"write_file"}
			spec.WritePaths = []string{"src/ui/checkout"}
			switch kind {
			case "parent":
				spec.WritePaths = []string{"src"}
			case "outside":
				spec.WritePaths = []string{"src/backend"}
			case "readonly":
				spec.AllowedTools = []string{"read_file"}
			case "unknown_exec":
				spec.AllowedTools = []string{"exec"}
				spec.WritePaths = []string{"src/backend"}
			}
			candidate, err := s.ProposePlan(ctx, owner, accepted.RunID, accepted.Version, plan)
			require.NoError(t, err)
			commitTeamRoleCandidate(t, s, contexts, owner, candidate)
			run, err := s.Read(ctx, owner, accepted.RunID)
			require.NoError(t, err)
			persistVisualProtectionFixture(t, s, *run, 1, []string{"src/ui"})
			var task model.TeamTask
			require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.ID, "code").First(&task).Error)
			freezeTeamTestBundle(t, s, owner, task)
			require.NotContains(t, string(task.Specification), "visual_design_refs")
			grant, err := s.IssueGrant(ctx, owner, run.ID, task.ID, "client1")
			if kind != "outside" && kind != "readonly" {
				requireTeamContextError(t, err, "team_visual_execution_unavailable")
				return
			}
			require.NoError(t, err)
			if kind == "readonly" {
				return
			}
			_, err = s.AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, "client1", "outside", "write_file", []byte(`{"path":"src/backend/handler.go","content":"ordinary backend"}`))
			require.NoError(t, err)
			_, err = s.AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, "client1", "actual-inside", "write_file", []byte(`{"path":"src/ui/button.tsx","content":"must not write"}`))
			requireTeamContextError(t, err, "team_visual_execution_unavailable")
		})
	}
}
