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

func visualCandidateDraftFixture(t *testing.T) dto.TeamVisualDesignCandidateDraft {
	t.Helper()
	manifest, _, _ := visualDesignFixture(t)
	return dto.TeamVisualDesignCandidateDraft{Schema: dto.TeamVisualDesignCandidateDraftSchema, BaselineID: manifest.BaselineID, Revision: manifest.Revision, RequirementIDs: manifest.RequirementIDs, Images: manifest.Images, States: manifest.States}
}

func visualCandidateDraftCapabilities(t *testing.T, tool string) json.RawMessage {
	t.Helper()
	return mustImageEvidenceJSON(t, map[string]any{"tools": []string{tool, "read_file", "exec"}, "context_document_registry": map[string]any{"schema": "document_registry/v1", "write_evidence": "fixed-context-write/v1"}, "visual_design_candidate_registration": map[string]any{"schema": "team-visual-design-candidate-registration/v1", "kind": teamVisualDesignDraftKind, "draft_schema": dto.TeamVisualDesignCandidateDraftSchema, "max_spec_bytes": 65536}})
}

func TestTeamVisualDesignDraftClosedContentContract(t *testing.T) {
	for _, name := range []string{"valid", "scope", "receipt", "goal", "approval", "null-states", "unknown-image", "uncovered-requirement", "document-conflict", "oversize", "duplicate-key", "invalid-utf8"} {
		t.Run(name, func(t *testing.T) {
			draft := visualCandidateDraftFixture(t)
			var fields map[string]any
			require.NoError(t, common.Unmarshal(visualDesignJSON(t, draft), &fields))
			switch name {
			case "scope":
				fields["scope"] = map[string]any{"user_id": 1}
			case "receipt":
				fields["input_snapshot_id"] = strings.Repeat("1", 32)
			case "goal":
				fields["goal_anchor_digest"] = strings.Repeat("1", 64)
			case "approval":
				fields["approved"] = true
			case "null-states":
				fields["states"] = nil
			case "unknown-image":
				fields["states"].([]any)[0].(map[string]any)["reference_image_id"] = "missing"
			case "uncovered-requirement":
				fields["requirement_ids"] = []string{"extra"}
			case "document-conflict":
				fields["states"].([]any)[1].(map[string]any)["data_layout_contract"].(map[string]any)["sha256"] = strings.Repeat("a", 64)
			}
			raw := visualDesignJSON(t, fields)
			if name == "oversize" {
				raw = append(raw, []byte(strings.Repeat(" ", 65536))...)
			}
			if name == "duplicate-key" {
				raw = append([]byte(`{"schema":"wrong",`), raw[1:]...)
			}
			if name == "invalid-utf8" {
				raw = append(raw, 0xff)
			}
			got, err := ValidateTeamVisualDesignCandidateDraft(raw)
			if name == "valid" {
				require.NoError(t, err)
				require.Equal(t, draft, *got)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestTeamVisualDesignDraftNegotiationAndRoles(t *testing.T) {
	for _, name := range []string{"valid", "missing", "extra", "wrong-limit", "no-writer", "small-team", "image-role", "implementation", "legacy-output"} {
		t.Run(name, func(t *testing.T) {
			plan := contextOutputPlan(t, "receipt", "write_file")
			plan.Tasks[0].ActivityKind = "draft"
			plan.Tasks[0].ContextOutputs[0].Kind = teamVisualDesignDraftKind
			var caps map[string]any
			require.NoError(t, common.Unmarshal(visualCandidateDraftCapabilities(t, "write_file"), &caps))
			template := model.TeamTemplateHeavy
			switch name {
			case "missing":
				delete(caps, "visual_design_candidate_registration")
			case "extra":
				caps["visual_design_candidate_registration"].(map[string]any)["approved"] = true
			case "wrong-limit":
				caps["visual_design_candidate_registration"].(map[string]any)["max_spec_bytes"] = 65537
			case "no-writer":
				caps["tools"] = []string{"read_file"}
			case "small-team":
				template = model.TeamTemplateSmallElite
			case "image-role":
				plan.Tasks[0].RoleKey = model.TeamRoleArt
			case "implementation":
				plan.Tasks[0].ActivityKind = "implementation"
			case "legacy-output":
				plan.Tasks[0].ContextOutputs[0].Kind = teamImageSpecContextOutput
				template = model.TeamTemplateSmallElite
				delete(caps, "visual_design_candidate_registration")
			}
			err := validateTeamContextOutputsPlan(plan, mustImageEvidenceJSON(t, caps))
			if err == nil {
				err = validateTeamVisualDesignDraftTasks(plan, template)
			}
			if name == "valid" || name == "legacy-output" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func newVisualCandidateDraftWriteFixture(t *testing.T, tool string) contextOutputFixture {
	t.Helper()
	s, contexts, owner, e, initial := teamRunFixture(t)
	var original model.TeamExecutionSnapshot
	require.NoError(t, s.DB.First(&original, 1).Error)
	var config model.TeamExecutionConfig
	require.NoError(t, common.Unmarshal([]byte(original.ConfigJSON), &config))
	config.TemplateKey, config.ExecutionConfigRevision = model.TeamTemplateHeavy, 2
	config.Roles = append(config.Roles, model.TeamExecutionRole{RoleKey: model.TeamRoleLeadArt, DefaultName: "主美", EffectiveModel: "gpt-6-sol", ReasoningEffort: "high", ActivationMode: "on_assignment", ContractVersion: model.TeamLeadArtContractVersion})
	raw := mustImageEvidenceJSON(t, config)
	original.ID, original.ExecutionConfigRevision, original.ConfigJSON, original.Digest = 0, 2, string(raw), TeamBytesDigest(raw)
	require.NoError(t, s.DB.Create(&original).Error)
	require.NoError(t, s.DB.Model(&model.Team{}).Where("id = ?", 11).Update("execution_config_revision", 2).Error)
	require.NoError(t, s.DB.Create(&model.TeamRole{TeamID: 11, RoleKey: model.TeamRoleLeadArt, Name: "主美"}).Error)
	e.ToolsCapabilities = visualCandidateDraftCapabilities(t, tool)
	seen := map[string]bool{}
	for _, state := range visualCandidateDraftFixture(t).States {
		for _, doc := range []dto.TeamVisualDesignDocumentRef{state.Environment.Document, state.DataFixture, state.DataLayoutContract, state.LayerSpecification} {
			path := strings.TrimPrefix(doc.Ref, "file:")
			if !seen[path] {
				// Contract fixture documents are explicitly supplied through the
				// real context path; images remain unverified synthetic claims.
				e.FileContext = append(e.FileContext, dto.TeamContextFile{Path: path, Scope: "project", State: "loaded", Body: path, Digest: doc.SHA256})
				seen[path] = true
			}
		}
	}
	e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = initial.SnapshotID, initial.Digest, "visual-draft-input"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: initial.SnapshotID}
	receipt, err := contexts.Submit(t.Context(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	run, _ := startTeamRun(t, s, owner, receipt)
	plan := contextOutputPlan(t, receipt.SnapshotID, tool)
	plan.Tasks[0].ActivityKind = "draft"
	plan.Tasks[0].ContextOutputs[0].Kind = teamVisualDesignDraftKind
	plan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
	plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + receipt.SnapshotID}
	candidate, err := s.ProposePlan(t.Context(), owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
	bundle, err := s.PrepareRoleBundleFromPlan(t.Context(), owner, run.RunID, task.ID, "visual-draft", time.Now().Unix()+600)
	require.NoError(t, err)
	grant, err := s.IssueGrant(t.Context(), owner, run.RunID, task.ID, "client1")
	require.NoError(t, err)
	body := mustImageEvidenceJSON(t, visualCandidateDraftFixture(t))
	request := mustImageEvidenceJSON(t, map[string]any{"path": "docs/image-spec.json", "content": string(body)})
	return contextOutputFixture{s, contexts, owner, task, bundle, grant, body, request, tool}
}

func TestTeamVisualDesignDraftActualWriteACKAndSourceProjection(t *testing.T) {
	for _, tool := range []string{"write_file", "create_file"} {
		t.Run(tool, func(t *testing.T) {
			f := newVisualCandidateDraftWriteFixture(t, tool)
			meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: f.task.RunID, TaskID: f.task.ID, GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepIdempotencyKey: "draft-instructions", BundleDigest: f.bundle.Digest}
			authorized, err := f.s.AuthorizeRoleRelay(t.Context(), f.owner, meta, mustImageEvidenceJSON(t, map[string]any{"model": f.task.Model, "input": "Prepare the assigned draft"}))
			require.NoError(t, err)
			var request struct {
				Instructions string `json:"instructions"`
			}
			require.NoError(t, common.Unmarshal(authorized.Request, &request))
			require.Contains(t, request.Instructions, "team-visual-design-candidate-draft/v1")
			require.Contains(t, request.Instructions, "docs/image-spec.json")
			require.Contains(t, request.Instructions, "layer_specification")
			require.NotContains(t, request.Instructions, f.grant.Token)
			op, err := f.s.AdmitToolOperation(t.Context(), f.owner, f.grant.GrantID, f.grant.Token, "client1", "visual-draft-write", tool, f.request)
			require.NoError(t, err)
			require.NoError(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", contextOutputResult(t, f), "completed"))
			candidate := runtimeCaptureRegistrationCandidate(t, f, op)
			_, registry, err := teamDocumentRegistryFromHandoff([]byte(candidate.Content))
			require.NoError(t, err)
			require.Len(t, registry.Entries, 1)
			require.Equal(t, teamVisualDesignDraftKind, registry.Entries[0].Kind)
			require.Equal(t, TeamBytesDigest(f.body), registry.Entries[0].SHA256)
			e := registryCandidateEnvelope(t, f, candidate)
			receipt, err := f.contexts.Submit(t.Context(), f.owner, encodeTeamContext(t, e))
			require.NoError(t, err)
			require.NoError(t, f.s.AcceptHandoff(t.Context(), f.owner, f.task.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
			run, err := f.s.Read(t.Context(), f.owner, f.task.RunID)
			require.NoError(t, err)
			source, err := (TeamVisualDesignCandidateService{DB: f.s.DB}).RegistrationSource(t.Context(), *run)
			require.NoError(t, err)
			require.Equal(t, "awaiting_quiescence", run.State)
			require.Nil(t, source, "the Host must let original continuation reconcile before registration")
			require.NoError(t, f.s.ReconcileQuiescence(t.Context(), f.owner, f.task.RunID, "client1"))
			var continuation model.TeamContextContinuation
			require.NoError(t, f.s.DB.Where("run_id = ? AND trigger_candidate_id = ?", run.ID, candidate.ID).First(&continuation).Error)
			nextPlan := continuationTestPlan(t, f, continuation)
			nextPlan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
			nextPlan.ComplexityAssessment.EvidenceRefs = []string{"context:" + receipt.SnapshotID}
			next, err := f.s.ProposePlan(t.Context(), f.owner, run.ID, continuation.TargetPlanVersion, nextPlan)
			require.NoError(t, err)
			current := commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, next)
			run, err = f.s.Read(t.Context(), f.owner, f.task.RunID)
			require.NoError(t, err)
			source, err = (TeamVisualDesignCandidateService{DB: f.s.DB}).RegistrationSource(t.Context(), *run)
			require.NoError(t, err)
			require.NotNil(t, source)
			require.Equal(t, current.SnapshotID, source.InputSnapshotID)
			require.Equal(t, run.ConfigSnapshotDigest, source.ConfigSnapshotDigest)
			require.NotEqual(t, f.bundle.InputSnapshotID, source.InputSnapshotID, "host must use actual ACK receipt, not the model's old input")
			require.Contains(t, []string{"running", "awaiting_user"}, run.State)
			require.NoError(t, f.s.DB.AutoMigrate(&model.TeamVisualDesignCandidate{}))
			draft := visualCandidateDraftFixture(t)
			manifest := dto.TeamVisualDesignManifest{Schema: dto.TeamVisualDesignManifestSchema, Scope: teamVisualCandidateScope(*run), BaselineID: draft.BaselineID, Revision: draft.Revision, InputSnapshotID: source.InputSnapshotID, GoalAnchorDigest: source.GoalAnchorDigest, RequirementIDs: draft.RequirementIDs, Images: draft.Images, States: draft.States}
			registered, err := (TeamVisualDesignCandidateService{DB: f.s.DB}).Register(t.Context(), f.owner, run.ID, "acknowledged-design-candidate", mustImageEvidenceJSON(t, manifest))
			require.NoError(t, err)
			require.Equal(t, "requires_trusted_source", registered.ProofState, "registration is not image-source or user-approval evidence")
			run.GoalAnchorDigest = strings.Repeat("a", 64)
			_, err = (TeamVisualDesignCandidateService{DB: f.s.DB}).RegistrationSource(t.Context(), *run)
			require.Error(t, err)
		})
	}
}
