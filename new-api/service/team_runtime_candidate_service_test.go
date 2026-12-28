package service

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type runtimeCandidateServiceFixture struct {
	f              *visualCompositionServiceFixture
	source         model.TeamTask
	write          *model.TeamToolOperation
	bundle         *TeamRoleBundle
	grant          *dto.TeamExecutionGrant
	input          TeamRoleInput
	binding        *teamRuntimeCandidateBinding
	spec, manifest []byte
}

type runtimeCandidateServiceOptions struct {
	manifest    []byte
	writeKey    string
	writeResult func(*testing.T, *TeamRoleBundle, *dto.TeamExecutionGrant, *model.TeamToolOperation, []byte) []byte
}

// Real plan/operation/delivery/ACK/binding authority; fixed writer and collector
// byte observations are explicit fixtures. No browser or model is executed.
func newRuntimeCandidateServiceFixture(t *testing.T, tool string) runtimeCandidateServiceFixture {
	t.Helper()
	return newRuntimeCandidateServiceFixtureWithOptions(t, tool, runtimeCandidateServiceOptions{})
}

func newRuntimeCandidateServiceFixtureWithOptions(t *testing.T, tool string, options runtimeCandidateServiceOptions) runtimeCandidateServiceFixture {
	t.Helper()
	s, contexts, owner, envelope, initial := teamRunFixture(t)
	var old model.TeamExecutionSnapshot
	require.NoError(t, s.DB.First(&old, 1).Error)
	var config model.TeamExecutionConfig
	require.NoError(t, common.Unmarshal([]byte(old.ConfigJSON), &config))
	config.TemplateKey, config.ExecutionConfigRevision = model.TeamTemplateHeavy, 2
	config.Roles = append(config.Roles, model.TeamExecutionRole{RoleKey: model.TeamRoleLeadArt, EffectiveModel: "gpt-5.6-sol", ContractVersion: model.TeamLeadArtContractVersion})
	body := mustImageEvidenceJSON(t, config)
	old.ID, old.ExecutionConfigRevision, old.ConfigJSON, old.Digest = 0, 2, string(body), TeamBytesDigest(body)
	require.NoError(t, s.DB.Create(&old).Error)
	require.NoError(t, s.DB.Model(&model.Team{}).Where("id = ?", 11).Update("execution_config_revision", 2).Error)
	corpus := runtimeCandidateCorpus(t)
	if options.manifest != nil {
		_, err := parseTeamRuntimeCaptureManifest(options.manifest)
		require.NoError(t, err)
		corpus.ManifestRaw = string(options.manifest)
	}
	var spec teamRuntimeCaptureSpec
	require.NoError(t, common.Unmarshal([]byte(corpus.SpecRaw), &spec))
	spec.Candidate.SourceTaskKey = "code"
	specRaw := mustImageEvidenceJSON(t, spec)
	var capability json.RawMessage
	for _, test := range corpus.Cases {
		if test.Kind == "capability" && test.Valid {
			capability = json.RawMessage(test.Raw)
			break
		}
	}
	require.NotEmpty(t, capability)
	envelope.ToolsCapabilities = mustImageEvidenceJSON(t, map[string]any{"tools": []string{tool, "read_file", "exec", teamRuntimeCandidateTool}, "runtime_candidate_collection": capability})
	envelope.CapabilitiesDigest, _ = TeamJSONDigest(envelope.ToolsCapabilities)
	envelope.FileContext = append(envelope.FileContext, dto.TeamContextFile{Path: "docs/capture.json", Scope: "project", State: "loaded", Body: string(specRaw), Digest: TeamBytesDigest(specRaw)}, dto.TeamContextFile{Path: spec.Candidate.ManifestPath, Scope: "project", State: "loaded", Body: corpus.ManifestRaw, Digest: TeamBytesDigest([]byte(corpus.ManifestRaw))})
	envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = initial.SnapshotID, initial.Digest, "candidate-service-inputs"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: initial.SnapshotID}
	receipt, err := contexts.Submit(t.Context(), owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	accepted, err := s.Start(t.Context(), owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: envelope.ClientTurnID, IdempotencyKey: "candidate-service-start", Input: []byte(`"Deliver and independently observe a static candidate"`), MaxModelSteps: 32, MaxCostQuota: 10000})
	require.NoError(t, err)
	plan := contextOutputPlan(t, receipt.SnapshotID, tool)
	plan.Tasks[0].ContextOutputs = nil
	plan.Tasks[0].AllowedTools = []string{tool}
	plan.Tasks[0].WritePaths = []string{strings.Split(spec.Candidate.ManifestPath, "/")[0]}
	plan.Tasks[0].AcceptanceIDs = []string{"accept1"}
	plan.Tasks[0].MaxModelSteps = 2
	plan.Tasks[1].AllowedTools = []string{teamRuntimeCandidateTool, "exec"}
	plan.Tasks[1].InputRefs = []string{"task:code", "file:docs/capture.json", "file:" + spec.Candidate.ManifestPath}
	plan.Tasks[1].InputBindings = []dto.TeamPlannedInputBinding{{Key: teamRuntimeCandidateSourceKey, Ref: "task:code"}, {Key: teamRuntimeCandidateSpecKey, Ref: "file:docs/capture.json"}, {Key: teamRuntimeCandidateManifestKey, Ref: "file:" + spec.Candidate.ManifestPath}}
	plan.Tasks[1].MaxModelSteps = 3
	plan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
	plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + receipt.SnapshotID}
	proposal, err := s.ProposePlan(t.Context(), owner, accepted.RunID, accepted.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, proposal)
	f := &visualCompositionServiceFixture{visualPixelServiceFixture: visualPixelServiceFixture{s: s, contexts: contexts, owner: owner, runID: accepted.RunID}}
	bundle, grant := f.prepare(t, "code")
	request := mustImageEvidenceJSON(t, map[string]any{"path": spec.Candidate.ManifestPath, "content": corpus.ManifestRaw})
	writeKey := options.writeKey
	if writeKey == "" {
		writeKey = "write-candidate-manifest"
	}
	op, err := s.AdmitToolOperation(t.Context(), owner, grant.GrantID, grant.Token, "client1", writeKey, tool, request)
	require.NoError(t, err)
	var result []byte
	if tool == "write_file" {
		result = mustImageEvidenceJSON(t, map[string]any{"success": true, "exit_code": 0, "contentItems": []any{}, "artifacts": []any{map[string]any{"path": spec.Candidate.ManifestPath, "digest": TeamBytesDigest([]byte(corpus.ManifestRaw)), "state": "completed"}}})
	} else {
		result = mustImageEvidenceJSON(t, map[string]any{"creation": map[string]any{"path": spec.Candidate.ManifestPath, "kind": "file", "created": true, "sha256": TeamBytesDigest([]byte(corpus.ManifestRaw)), "bytes": len(corpus.ManifestRaw)}})
	}
	if options.writeResult != nil {
		result = options.writeResult(t, bundle, grant, op, request)
	}
	require.NoError(t, s.RecordToolResult(t.Context(), owner, op.ID, "client1", result, "completed"))
	require.NoError(t, s.DB.First(op, "id = ?", op.ID).Error)
	f.deliver(t, bundle, grant, op, []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":" + spec.Candidate.ManifestPath, Digest: TeamBytesDigest([]byte(corpus.ManifestRaw)), Status: "draft", AcceptanceIDs: []string{"accept1"}}})
	bundle, grant = f.prepare(t, "test")
	var selected TeamRoleInput
	for _, input := range bundle.Inputs {
		if teamRuntimeCandidateBindingReserved(input.Key) {
			require.Empty(t, selected.Key)
			selected = input
		}
	}
	require.NotEmpty(t, selected.Key)
	binding, err := parseTeamRuntimeCandidateBinding([]byte(selected.Body))
	require.NoError(t, err)
	return runtimeCandidateServiceFixture{f: f, source: f.task(t, "code"), write: op, bundle: bundle, grant: grant, input: selected, binding: binding, spec: specRaw, manifest: []byte(corpus.ManifestRaw)}
}

func (f runtimeCandidateServiceFixture) admit(t *testing.T, key string) *model.TeamToolOperation {
	t.Helper()
	op, err := f.f.s.AdmitToolOperation(t.Context(), f.f.owner, f.grant.GrantID, f.grant.Token, "client1", key, teamRuntimeCandidateTool, mustImageEvidenceJSON(t, teamRuntimeCandidateArgs{BindingDigest: f.input.Digest}))
	require.NoError(t, err)
	return op
}

func (f runtimeCandidateServiceFixture) result(t *testing.T, op *model.TeamToolOperation) []byte {
	t.Helper()
	manifest, err := parseTeamRuntimeCaptureManifest(f.manifest)
	require.NoError(t, err)
	c := teamRuntimeCandidateCollection{SpecSHA256: f.binding.Spec.SHA256, ManifestSHA256: f.binding.Manifest.SHA256, ManifestSizeBytes: int64(len(f.manifest)), ResourceSetDigest: f.binding.ResourceSetDigest, Resources: []teamRuntimeCandidateResourceObservation{}}
	for i, r := range manifest.Resources {
		c.Resources = append(c.Resources, teamRuntimeCandidateResourceObservation{Index: int64(i), ResourceID: r.ID, Path: r.Path, SHA256: r.SHA256, SizeBytes: r.SizeBytes})
		c.TotalSizeBytes += r.SizeBytes
	}
	digest, err := teamRuntimeCandidateCollectionDigest(c)
	require.NoError(t, err)
	return mustImageEvidenceJSON(t, teamRuntimeCandidateResult{Success: true, Facts: teamRuntimeCandidateFacts{Schema: "team-runtime-candidate-collection/v1", OperationID: op.ID, GrantID: op.GrantID, BindingDigest: f.input.Digest, OriginKind: "static_delivery", BuildStatus: "not_proven", Status: "collected", ReasonCode: "ok", Collection: &c, CollectionDigest: &digest}, Artifacts: []struct{}{}})
}

func TestTeamRuntimeCandidateServiceActualWriteACKCollection(t *testing.T) {
	for _, tool := range []string{"write_file", "create_file"} {
		t.Run(tool, func(t *testing.T) {
			f := newRuntimeCandidateServiceFixture(t, tool)
			require.Equal(t, "assigned_review", f.binding.Source.Access)
			require.Equal(t, f.write.ID, f.binding.Source.ManifestProducer.OperationID)
			require.Equal(t, tool, f.binding.Source.ManifestProducer.ToolName)
			require.EqualValues(t, len(f.manifest), f.binding.Source.ManifestProducer.SizeBytes)
			op := f.admit(t, "collect-current-delivery")
			require.NotNil(t, op.RequestJSON)
			require.Empty(t, op.VisualBindingDigest, "read-only collection does not create visual write authorization")
			require.Equal(t, op.ID, f.admit(t, "collect-current-delivery").ID)
			raw := f.result(t, op)
			require.NoError(t, f.f.s.RecordToolResult(t.Context(), f.f.owner, op.ID, "client1", raw, "completed"))
			require.NoError(t, f.f.s.RecordToolResult(t.Context(), f.f.owner, op.ID, "client1", raw, "completed"))
			facts, err := teamRoleFacts(f.f.s.DB, f.f.task(t, "test"), *f.bundle)
			require.NoError(t, err)
			var found bool
			for _, fact := range facts {
				if fact.Ref == "operation:"+op.ID {
					found = true
					require.NotEmpty(t, fact.RuntimeCandidateCollection)
					require.Empty(t, fact.TestOutcome)
					require.Empty(t, fact.AcceptanceIDs)
					require.Equal(t, "tool_result", fact.Kind)
				}
			}
			require.True(t, found)
			require.Equal(t, "handed_off", f.f.task(t, "code").State)
			require.Error(t, f.f.review(t, f.grant, "code", "cannot-accept-from-collection", []string{"operation:" + op.ID}))
			require.Equal(t, "handed_off", f.f.task(t, "code").State)
		})
	}
}

func TestTeamRuntimeCandidateServiceResultBindingAndUnknown(t *testing.T) {
	f := newRuntimeCandidateServiceFixture(t, "write_file")
	op := f.admit(t, "collector-result-boundaries")
	for _, change := range []string{"operation", "grant", "resource-order", "resource-sha", "partial", "acceptance", "artifact", "build"} {
		t.Run(change, func(t *testing.T) {
			var value map[string]any
			require.NoError(t, common.Unmarshal(f.result(t, op), &value))
			facts := value["facts"].(map[string]any)
			switch change {
			case "operation":
				facts["operation_id"] = strings.Repeat("a", 32)
			case "grant":
				facts["grant_id"] = strings.Repeat("b", 32)
			case "resource-order":
				facts["collection"].(map[string]any)["resources"].([]any)[0].(map[string]any)["index"] = 1
			case "resource-sha":
				facts["collection"].(map[string]any)["resources"].([]any)[0].(map[string]any)["sha256"] = strings.Repeat("c", 64)
			case "partial":
				facts["collection"].(map[string]any)["resources"] = []any{}
			case "acceptance":
				value["test_outcome"] = "pass"
			case "artifact":
				value["artifacts"] = []any{map[string]any{"path": "web/fake", "digest": strings.Repeat("d", 64), "state": "completed"}}
			case "build":
				facts["build_status"] = "proved"
			}
			require.Error(t, f.f.s.RecordToolResult(t.Context(), f.f.owner, op.ID, "client1", mustImageEvidenceJSON(t, value), "completed"))
		})
	}
	raw := f.result(t, op)
	require.NoError(t, f.f.s.RecordToolResult(t.Context(), f.f.owner, op.ID, "client1", raw, "unknown"))
	_, err := teamRoleFacts(f.f.s.DB, f.f.task(t, "test"), *f.bundle)
	requireTeamContextError(t, err, "team_operations_pending")
	require.NoError(t, f.f.s.Cancel(t.Context(), f.f.owner, f.f.runID))
	require.NoError(t, f.f.s.RecordToolResult(t.Context(), f.f.owner, op.ID, "client1", raw, "unknown"), "durable original facts survive authority retirement")
	_, err = f.f.s.AdmitToolOperation(t.Context(), f.f.owner, f.grant.GrantID, f.grant.Token, "client1", "no-new-collection", teamRuntimeCandidateTool, mustImageEvidenceJSON(t, teamRuntimeCandidateArgs{BindingDigest: f.input.Digest}))
	require.Error(t, err)
}

func TestTeamRuntimeCandidateServiceBindingSelectionAndOwnedGap(t *testing.T) {
	f := newRuntimeCandidateServiceFixture(t, "write_file")
	args := mustImageEvidenceJSON(t, teamRuntimeCandidateArgs{BindingDigest: f.input.Digest})
	for _, change := range []string{"duplicate", "other-digest", "case-prefix", "wrong-context", "wrong-source"} {
		t.Run(change, func(t *testing.T) {
			bundle := *f.bundle
			bundle.Inputs = append([]TeamRoleInput(nil), f.bundle.Inputs...)
			bad := f.input
			switch change {
			case "duplicate":
				bundle.Inputs = append(bundle.Inputs, bad)
			case "other-digest":
				bad.Key = teamRuntimeCandidateInputPrefix + strings.Repeat("a", 64)
				bundle.Inputs = append(bundle.Inputs, bad)
			case "case-prefix":
				bad.Key = strings.ToUpper(bad.Key)
				bundle.Inputs = append(bundle.Inputs, bad)
			case "wrong-context":
				bundle.InputDigest = strings.Repeat("a", 64)
			case "wrong-source":
				for i := range bundle.Inputs {
					if bundle.Inputs[i].Key == f.input.Key {
						bundle.Inputs[i].Source = "file:docs/other.json"
					}
				}
			}
			_, _, err := selectTeamRuntimeCandidateBinding(bundle, args)
			require.Error(t, err)
		})
	}
	run, err := f.f.s.Read(t.Context(), f.f.owner, f.f.runID)
	require.NoError(t, err)
	task := f.f.task(t, "test")
	var plan dto.TeamPlannedTask
	require.NoError(t, common.Unmarshal([]byte(task.Specification), &plan))
	envelope, err := teamVisualExecutionEnvelope(f.f.s.DB, *run, f.bundle.InputSnapshotID)
	require.NoError(t, err)
	envelope.ToolsCapabilities = []byte(`{"tools":["collect_runtime_candidate"]}`)
	_, err = f.f.s.prepareTeamRuntimeCandidateInputs(t.Context(), f.f.owner, *run, task, plan, *envelope, f.bundle.ReviewTargets)
	requireTeamContextError(t, err, "team_runtime_candidate_capability_missing")
	var gap model.TeamGap
	require.NoError(t, f.f.s.DB.First(&gap, "task_id = ? AND gap_key = ?", task.ID, "runtime_candidate:"+task.ID).Error)
	require.NotEmpty(t, gap.NextAction)
	require.NotEmpty(t, gap.ResolutionOwner)
	plan.AllowedTools = []string{"read_file"}
	inputs, err := f.f.s.prepareTeamRuntimeCandidateInputs(t.Context(), f.f.owner, *run, task, plan, *envelope, nil)
	require.NoError(t, err)
	require.Empty(t, inputs, "ordinary tasks retain their no-collection path")
	alias := []byte(`[{"type":"function","name":"team_collect_runtime_candidate","parameters":{"type":"object"}}]`)
	require.NoError(t, validateTeamRoleTools(alias, []string{teamRuntimeCandidateTool}, ""))
	require.Error(t, validateTeamRoleTools(alias, []string{"read_file"}, ""))
}

func TestTeamRuntimeCandidateServiceHistoricalAcceptedDelivery(t *testing.T) {
	f := newRuntimeCandidateServiceFixture(t, "write_file")
	audit := teamRecordedTestOperation(t, f.f.s, f.f.owner, f.grant, "audit-static-delivery")
	require.NoError(t, f.f.review(t, f.grant, "code", "accept-original-static-delivery", []string{"operation:" + audit.ID}))
	f.f.deliver(t, f.bundle, f.grant, audit, nil)
	var original model.TeamSemanticAcceptance
	require.NoError(t, f.f.s.DB.First(&original, "review_task_id = ?", f.grant.TaskID).Error)
	run := f.f.startCompositionTurn(t, "collect-accepted-static-delivery")
	ref := "accepted:" + f.source.ID
	task := dto.TeamPlannedTask{TaskKey: "historical-collector", RoleKey: model.TeamRoleLeadArt, ActivityKind: "discovery", Goal: "Observe original static bytes without rebuilding or reaccepting them", InputRefs: []string{ref, f.binding.SpecOrigin.InputRef, f.binding.ManifestOrigin.InputRef}, InputBindings: []dto.TeamPlannedInputBinding{{Key: teamRuntimeCandidateSourceKey, Ref: ref}, {Key: teamRuntimeCandidateSpecKey, Ref: f.binding.SpecOrigin.InputRef}, {Key: teamRuntimeCandidateManifestKey, Ref: f.binding.ManifestOrigin.InputRef}}, AllowedTools: []string{teamRuntimeCandidateTool}, AcceptanceCriteria: []string{"Keep build and capture obligations separate"}, MaxModelSteps: 2}
	plan := dto.TeamPlan{Version: 1, Action: "continue", Summary: "Collect accepted original", Tasks: []dto.TeamPlannedTask{task}, ComplexityAssessment: complexityAssessment(teamComplexityRoutine)}
	plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + run.InputSnapshotID}
	proposal, err := f.f.s.ProposePlan(t.Context(), f.f.owner, run.ID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.f.s, f.f.contexts, f.f.owner, proposal)
	f.bundle, f.grant = f.f.prepare(t, task.TaskKey)
	for _, input := range f.bundle.Inputs {
		if teamRuntimeCandidateBindingReserved(input.Key) {
			f.input = input
		}
	}
	f.binding, err = parseTeamRuntimeCandidateBinding([]byte(f.input.Body))
	require.NoError(t, err)
	require.Equal(t, "accepted_dependency", f.binding.Source.Access)
	require.Equal(t, f.write.ID, f.binding.Source.ManifestProducer.OperationID)
	require.Less(t, f.binding.Source.PlanVersion, f.binding.Scope.PlanVersion)
	op := f.admit(t, "collect-historical-original")
	raw := f.result(t, op)
	require.NoError(t, f.f.s.RecordToolResult(t.Context(), f.f.owner, op.ID, "client1", raw, "completed"))
	var after model.TeamSemanticAcceptance
	require.NoError(t, f.f.s.DB.First(&after, "id = ?", original.ID).Error)
	require.Equal(t, original, after)
}

func TestTeamRuntimeCandidateServiceFixedCreateArtifactAuthority(t *testing.T) {
	f := newRuntimeCandidateServiceFixture(t, "create_file")
	var sourceBundleRow model.TeamRoleBundleRecord
	require.NoError(t, f.f.s.DB.First(&sourceBundleRow, "task_id = ?", f.source.ID).Error)
	sourceBundle, err := decodeTeamRoleBundle(sourceBundleRow)
	require.NoError(t, err)
	for _, change := range []string{"failed", "directory", "not-created", "bad-sha", "outside-write", "wrong-grant", "missing-bytes", "wrong-bytes", "fractional-bytes"} {
		t.Run(change, func(t *testing.T) {
			op := *f.write
			var value map[string]any
			require.NoError(t, common.Unmarshal([]byte(op.ResultJSON), &value))
			creation := value["creation"].(map[string]any)
			switch change {
			case "failed":
				op.State = "failed"
			case "directory":
				creation["kind"] = "directory"
				delete(creation, "sha256")
				delete(creation, "bytes")
			case "not-created":
				creation["created"] = false
				delete(creation, "sha256")
				delete(creation, "bytes")
				value["error"] = "file_conflict"
			case "bad-sha":
				creation["sha256"] = "not-a-sha"
			case "outside-write":
				creation["path"] = "outside/manifest.json"
			case "wrong-grant":
				op.GrantID = f.grant.GrantID
			case "missing-bytes":
				delete(creation, "bytes")
			case "wrong-bytes":
				creation["bytes"] = 1
			case "fractional-bytes":
				creation["bytes"] = 1.5
			}
			raw := mustImageEvidenceJSON(t, value)
			op.ResultJSON = model.TeamDocument(raw)
			if change == "wrong-bytes" {
				require.Error(t, validateTeamRuntimeCandidateFixedWrite(op, f.binding.Manifest))
				return
			}
			artifact, e := teamFixedCreatedArtifact(f.f.s.DB, op, f.source, *sourceBundle)
			if change == "failed" || change == "directory" || change == "not-created" {
				require.NoError(t, e)
				require.Nil(t, artifact)
				rollback := errors.New("rollback ordinary create result")
				require.ErrorIs(t, f.f.s.DB.Transaction(func(tx *gorm.DB) error {
					digest, digestErr := TeamJSONDigest(raw)
					require.NoError(t, digestErr)
					require.NoError(t, tx.Model(&model.TeamToolOperation{}).Where("id = ?", op.ID).Updates(map[string]any{"state": op.State, "result_json": op.ResultJSON, "result_digest": digest}).Error)
					facts, factErr := teamRoleFacts(tx, f.source, *sourceBundle)
					require.NoError(t, factErr)
					for _, fact := range facts {
						require.NotEqual(t, "artifact:"+op.ID+":"+f.binding.Manifest.Path, fact.Ref)
					}
					return rollback
				}), rollback)
			} else {
				require.Error(t, e)
				require.Nil(t, artifact)
			}
		})
	}
	t.Run("role-facts-reject-altered-result-digest", func(t *testing.T) {
		rollback := errors.New("rollback digest mutation")
		require.ErrorIs(t, f.f.s.DB.Transaction(func(tx *gorm.DB) error {
			require.NoError(t, tx.Model(&model.TeamToolOperation{}).Where("id = ?", f.write.ID).Update("result_digest", strings.Repeat("e", 64)).Error)
			_, err := teamRoleFacts(tx, f.source, *sourceBundle)
			requireTeamContextError(t, err, "team_evidence_invalid")
			return rollback
		}), rollback)
	})
}

func TestTeamRuntimeCandidateServiceContinuationDelivery(t *testing.T) {
	f := newRuntimeCandidateServiceFixture(t, "create_file")
	run, err := f.f.s.Read(t.Context(), f.f.owner, f.f.runID)
	require.NoError(t, err)
	require.NoError(t, registerTeamGap(f.f.s.DB, *run, f.f.task(t, "test"), TeamRegisteredGap{
		GapKey: "candidate-inspection-followup", Kind: "goal_patrol_requirement", MissingItem: "inspect original static resources in the continued review",
		Impact: "the original delivered manifest still needs independent acceptance", ResolutionOwner: model.TeamRoleRegressionTesting,
		NextAction: "retain the exact original manifest and continue inspection", ResumeCondition: "original source reviewed with actual observations",
	}, time.Now().Unix()))
	var gap model.TeamGap
	require.NoError(t, f.f.s.DB.First(&gap, "run_id = ? AND gap_key = ?", run.ID, "candidate-inspection-followup").Error)
	_, err = f.f.s.ReplanForOpenGaps(t.Context(), f.f.owner, run.ID)
	require.NoError(t, err)
	require.NoError(t, f.f.s.ReconcileQuiescence(t.Context(), f.f.owner, run.ID, "client1"))
	run, err = f.f.s.Read(t.Context(), f.f.owner, run.ID)
	require.NoError(t, err)
	var continuation model.TeamContextContinuation
	require.NoError(t, f.f.s.DB.First(&continuation, "id = ?", run.ContextContinuationID).Error)
	plan := continuationTestPlan(t, contextOutputFixture{s: f.f.s, contexts: f.f.contexts, owner: f.f.owner, task: f.source}, continuation)
	plan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
	plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + run.InputSnapshotID}
	for i := range plan.Tasks {
		if plan.Tasks[i].RoleKey == model.TeamRoleRegressionTesting {
			plan.Tasks[i].ResolvesGapIDs = []string{gap.ID}
			ref := "continuation:" + f.source.ID
			plan.Tasks[i].InputRefs = []string{ref, f.binding.SpecOrigin.InputRef, f.binding.ManifestOrigin.InputRef}
			plan.Tasks[i].InputBindings = []dto.TeamPlannedInputBinding{{Key: teamRuntimeCandidateSourceKey, Ref: ref}, {Key: teamRuntimeCandidateSpecKey, Ref: f.binding.SpecOrigin.InputRef}, {Key: teamRuntimeCandidateManifestKey, Ref: f.binding.ManifestOrigin.InputRef}}
		}
	}
	proposal, err := f.f.s.ProposePlan(t.Context(), f.f.owner, run.ID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.f.s, f.f.contexts, f.f.owner, proposal)
	var reviewer model.TeamTask
	require.NoError(t, f.f.s.DB.First(&reviewer, "run_id = ? AND task_key = ? AND plan_version = ?", run.ID, "test", run.Version).Error)
	f.bundle, err = f.f.s.PrepareRoleBundleFromPlan(t.Context(), f.f.owner, run.ID, reviewer.ID, "continued-candidate-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	require.True(t, f.bundle.Ready)
	f.grant, err = f.f.s.IssueGrant(t.Context(), f.f.owner, run.ID, reviewer.ID, "client1")
	require.NoError(t, err)
	for _, input := range f.bundle.Inputs {
		if teamRuntimeCandidateBindingReserved(input.Key) {
			f.input = input
		}
	}
	f.binding, err = parseTeamRuntimeCandidateBinding([]byte(f.input.Body))
	require.NoError(t, err)
	require.Equal(t, "assigned_review", f.binding.Source.Access)
	require.Equal(t, "continuation:"+f.source.ID, f.binding.Source.InputRef)
	require.Less(t, f.binding.Source.PlanVersion, f.binding.Scope.PlanVersion)
	require.Equal(t, f.write.ID, f.binding.Source.ManifestProducer.OperationID)
	op := f.admit(t, "collect-continued-delivery")
	require.NoError(t, f.f.s.RecordToolResult(t.Context(), f.f.owner, op.ID, "client1", f.result(t, op), "completed"))
	rollback := errors.New("rollback authorization negative")
	require.ErrorIs(t, f.f.s.DB.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Model(&model.TeamContextContinuation{}).Where("id = ?", continuation.ID).Update("review_bindings_json", "[]").Error)
		_, _, e := readTeamRuntimeCandidateOperationBinding(tx, *op, true)
		require.Error(t, e, "a historical dependency edge alone cannot replace the accepted continuation mapping")
		return rollback
	}), rollback)
	require.Equal(t, "handed_off", f.f.task(t, "code").State)
}

func TestTeamRuntimeCandidateServiceRejectsSourceChanges(t *testing.T) {
	f := newRuntimeCandidateServiceFixture(t, "write_file")
	for _, change := range []string{"source-state", "submission", "result-digest", "write-tool", "write-grant", "write-sha", "uncited", "write-path", "source-ref", "missing-file", "changed-raw", "capability", "owner"} {
		t.Run(change, func(t *testing.T) {
			rollback := errors.New("rollback source mutation")
			err := f.f.s.DB.Transaction(func(tx *gorm.DB) error {
				var run model.TeamRun
				require.NoError(t, tx.First(&run, "id = ?", f.f.runID).Error)
				var task model.TeamTask
				require.NoError(t, tx.First(&task, "id = ?", f.grant.TaskID).Error)
				var plan dto.TeamPlannedTask
				require.NoError(t, common.Unmarshal([]byte(task.Specification), &plan))
				envelope, e := teamVisualExecutionEnvelope(tx, run, f.bundle.InputSnapshotID)
				require.NoError(t, e)
				switch change {
				case "source-state":
					require.NoError(t, tx.Model(&model.TeamTask{}).Where("id = ?", f.source.ID).Update("state", "canceled").Error)
				case "submission":
					require.NoError(t, tx.Model(&model.TeamRoleSubmission{}).Where("task_id = ?", f.source.ID).Update("state", "proposed").Error)
				case "result-digest":
					require.NoError(t, tx.Model(&model.TeamToolOperation{}).Where("id = ?", f.write.ID).Update("result_digest", strings.Repeat("e", 64)).Error)
				case "write-tool":
					require.NoError(t, tx.Model(&model.TeamToolOperation{}).Where("id = ?", f.write.ID).Update("tool_name", "exec").Error)
				case "write-grant":
					require.NoError(t, tx.Model(&model.TeamToolOperation{}).Where("id = ?", f.write.ID).Update("grant_id", f.grant.GrantID).Error)
				case "write-sha", "write-path":
					var value map[string]any
					require.NoError(t, common.Unmarshal([]byte(f.write.ResultJSON), &value))
					a := value["artifacts"].([]any)[0].(map[string]any)
					if change == "write-sha" {
						a["digest"] = strings.Repeat("e", 64)
					} else {
						a["path"] = "web/other.json"
					}
					raw := mustImageEvidenceJSON(t, value)
					digest, e := TeamJSONDigest(raw)
					require.NoError(t, e)
					require.NoError(t, tx.Model(&model.TeamToolOperation{}).Where("id = ?", f.write.ID).Updates(map[string]any{"result_json": model.TeamDocument(raw), "result_digest": digest}).Error)
				case "uncited":
					var submission model.TeamRoleSubmission
					require.NoError(t, tx.First(&submission, "task_id = ?", f.source.ID).Error)
					var result dto.TeamRoleResult
					require.NoError(t, common.Unmarshal([]byte(submission.ResultJSON), &result))
					result.Evidence = nil
					raw := mustImageEvidenceJSON(t, result)
					digest, e := TeamJSONDigest(raw)
					require.NoError(t, e)
					require.NoError(t, tx.Model(&submission).Updates(map[string]any{"result_json": model.TeamDocument(raw), "result_digest": digest}).Error)
					require.NoError(t, tx.Model(&model.TeamTask{}).Where("id = ?", f.source.ID).Update("result_digest", digest).Error)
				case "source-ref":
					plan.InputBindings[0].Ref = "task:missing"
				case "missing-file", "changed-raw":
					for i := range envelope.FileContext {
						if envelope.FileContext[i].Path == f.binding.Manifest.Path {
							if change == "missing-file" {
								envelope.FileContext[i].State = "not_loaded"
							} else {
								envelope.FileContext[i].Body += "\n"
								envelope.FileContext[i].Digest = TeamBytesDigest([]byte(envelope.FileContext[i].Body))
							}
						}
					}
				case "capability":
					envelope.ToolsCapabilities = []byte(`{"tools":["collect_runtime_candidate"]}`)
				case "owner":
					run.OwnerKey = strings.Repeat("f", 64)
				}
				_, e = buildTeamRuntimeCandidateBinding(tx, run, task, plan, *envelope, f.bundle.ReviewTargets, true)
				require.Error(t, e)
				return rollback
			})
			require.ErrorIs(t, err, rollback)
		})
	}
}
