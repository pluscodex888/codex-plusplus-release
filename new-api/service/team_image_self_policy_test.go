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

type teamImageSelfPolicyFixture struct {
	s        TeamRunService
	owner    TeamOwner
	run      model.TeamRun
	task     model.TeamTask
	plan     dto.TeamPlannedTask
	envelope dto.TeamContextEnvelope
	inputs   []TeamRoleInput
}

func newTeamImageSelfPolicyFixture(t *testing.T, capability bool, decimalContext ...bool) teamImageSelfPolicyFixture {
	t.Helper()
	s, contexts, owner, e, receipt := teamRunFixture(t)
	p := teamImageSelfTestPolicy(t)
	e.ToolsCapabilities = json.RawMessage(teamImageSelfTestCapability)
	if !capability {
		e.ToolsCapabilities = json.RawMessage(`{"tools":["exec","apply_patch","crop_image","verify_image_assets"],"cancel":true}`)
	}
	e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
	e.FileContext = append(e.FileContext, dto.TeamContextFile{Path: p.Spec.Path, State: "loaded", Body: p.Spec.Body, Digest: p.Spec.SHA256})
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "self-policy-context"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	if len(decimalContext) > 0 && decimalContext[0] {
		e.WorkspaceManifest = json.RawMessage(`{"files":[],"fixture_scale":1.25}`)
		e.History = dto.TeamContextHistory{Mode: "delta", BaseSnapshotID: receipt.SnapshotID, Items: []json.RawMessage{json.RawMessage(`{"role":"assistant","content":"Frozen image scale is 1.25","fixture_scale":1.25}`)}}
	}
	receipt, err := contexts.Submit(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	started, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	plan.Tasks[0].ActivityKind = "discovery"
	plan.Tasks[0].AllowedTools = []string{"crop_image", teamImageVerificationTool}
	plan.Tasks[0].WritePaths = []string{"assets"}
	plan.Tasks[0].InputRefs = append(plan.Tasks[0].InputRefs, p.SpecOrigin.InputRef)
	plan.Tasks[0].InputBindings = []dto.TeamPlannedInputBinding{{Key: p.SpecOrigin.InputKey, Ref: p.SpecOrigin.InputRef}}
	plan.Tasks[0].AcceptanceIDs = append([]string{}, p.CoverageIDs...)
	plan.Tasks[0].ImageAcceptanceRules = p.MachineRules
	candidate, err := s.ProposePlan(context.Background(), owner, started.RunID, started.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	f := teamImageSelfPolicyFixture{s: s, owner: owner}
	require.NoError(t, s.DB.First(&f.run, "id = ?", started.RunID).Error)
	require.NoError(t, s.DB.First(&f.task, "run_id = ? AND task_key = ?", started.RunID, "code").Error)
	require.NoError(t, common.Unmarshal([]byte(f.task.Specification), &f.plan))
	currentReceipt, err := contexts.Read(context.Background(), owner, f.run.InputSnapshotID)
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal([]byte(currentReceipt.EnvelopeJSON), &f.envelope))
	f.inputs = []TeamRoleInput{{Key: p.SpecOrigin.InputKey, Source: p.SpecOrigin.InputRef, Version: currentReceipt.Digest, State: "loaded", Body: p.Spec.Body, Digest: p.Spec.SHA256}}
	return f
}

func TestTeamImageSelfPolicyFreezesBeforeAnySubmission(t *testing.T) {
	f := newTeamImageSelfPolicyFixture(t, true)
	bundle, err := f.s.PrepareRoleBundleFromPlan(context.Background(), f.owner, f.run.ID, f.task.ID, "self-policy-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	var selected TeamRoleInput
	for _, input := range bundle.Inputs {
		if strings.HasPrefix(input.Key, "image_self_policy_") {
			selected = input
		}
	}
	require.NotEmpty(t, selected.Body)
	p, _, err := parseTeamImageSelfPolicy([]byte(selected.Body))
	require.NoError(t, err)
	assert.Equal(t, TeamBytesDigest([]byte(selected.Body)), selected.Digest)
	assert.Equal(t, selected.Digest, selected.Version)
	assert.NotContains(t, selected.Body, "bundle_digest")
	request := mustImageEvidenceJSON(t, teamImageSelfArgs{Mode: "self", SpecPath: p.Spec.Path, SpecSHA256: p.Spec.SHA256, PolicyDigest: selected.Digest})
	_, _, err = selectTeamImageSelfPolicy(*bundle, request)
	require.NoError(t, err)
	require.NoError(t, validateTeamImageSelfPolicyAuthority(f.s.DB, f.run, f.task, *bundle, *p))
	future := f.run
	future.Version++
	require.NoError(t, validateTeamImageSelfPolicyAuthority(f.s.DB, future, f.task, *bundle, *p), "history uses the task's accepted version")
	grant, err := f.s.IssueGrant(context.Background(), f.owner, f.run.ID, f.task.ID, "client1")
	require.NoError(t, err)
	assert.NotEmpty(t, grant.GrantID)
	var submissions int64
	require.NoError(t, f.s.DB.Model(&model.TeamRoleSubmission{}).Where("task_id = ?", f.task.ID).Count(&submissions).Error)
	assert.Zero(t, submissions)
	for name, mutation := range map[string]func(*TeamRoleBundle){
		"duplicate_policy":   func(b *TeamRoleBundle) { b.Inputs = append(b.Inputs, selected) },
		"task_retarget":      func(b *TeamRoleBundle) { b.TaskID = strings.Repeat("f", 32) },
		"missing_acceptance": func(b *TeamRoleBundle) { b.AcceptanceIDs = nil },
	} {
		t.Run(name, func(t *testing.T) {
			copy := *bundle
			copy.Inputs = append([]TeamRoleInput{}, bundle.Inputs...)
			mutation(&copy)
			_, _, err := selectTeamImageSelfPolicy(copy, request)
			assert.Error(t, err)
		})
	}
	changedTask := f.task
	changed := f.plan
	changed.ImageAcceptanceRules = nil
	changedTask.Specification = model.TeamDocument(mustImageEvidenceJSON(t, changed))
	assert.Error(t, validateTeamImageSelfPolicyAuthority(f.s.DB, f.run, changedTask, *bundle, *p), "a spec cannot grant its own machine coverage")
}

func TestTeamImageSelfPolicyMissingCapabilityIsOwnedAndReviewCompatible(t *testing.T) {
	f := newTeamImageSelfPolicyFixture(t, false)
	added, err := f.s.prepareImageSelfVerificationInputs(context.Background(), f.owner, f.run, f.task, f.plan, f.envelope, f.inputs, []TeamRoleReviewTarget{{TaskID: "legacy-source"}})
	require.NoError(t, err)
	assert.Empty(t, added)
	_, err = f.s.PrepareRoleBundleFromPlan(context.Background(), f.owner, f.run.ID, f.task.ID, "missing-self-capability", time.Now().Unix()+600)
	requireTeamContextError(t, err, "team_image_self_capability_missing")
	var gap model.TeamGap
	require.NoError(t, f.s.DB.First(&gap, "task_id = ? AND kind = ?", f.task.ID, "asset_self_check").Error)
	assert.Equal(t, model.TeamRoleMainProgram, gap.ResolutionOwner, "small team uses the actual fallback for lead art")
	assert.Equal(t, model.TeamRoleAssistant, gap.CoordinatorRole)
	assert.NotEmpty(t, gap.NextAction)
	assert.NotEmpty(t, gap.ResumeCondition)
	var bundleCount int64
	require.NoError(t, f.s.DB.Model(&model.TeamRoleBundleRecord{}).Where("task_id = ?", f.task.ID).Count(&bundleCount).Error)
	assert.Zero(t, bundleCount)
}

func TestTeamImageSelfPolicyRejectsUnfrozenFileAndPartialCoverage(t *testing.T) {
	f := newTeamImageSelfPolicyFixture(t, true)
	for name, mutate := range map[string]func(*teamImageSelfPolicyFixture){
		"file_bytes":      func(f *teamImageSelfPolicyFixture) { f.inputs[0].Body += " " },
		"receipt_version": func(f *teamImageSelfPolicyFixture) { f.inputs[0].Version = "latest" },
		"caller_rules":    func(f *teamImageSelfPolicyFixture) { f.plan.ImageAcceptanceRules[0].CheckIDs = []string{"invented"} },
	} {
		t.Run(name, func(t *testing.T) {
			copy := f
			copy.inputs = append([]TeamRoleInput{}, f.inputs...)
			copy.plan.ImageAcceptanceRules = append([]dto.TeamImageAcceptanceRule{}, f.plan.ImageAcceptanceRules...)
			mutate(&copy)
			_, err := f.s.prepareImageSelfVerificationInputs(context.Background(), f.owner, copy.run, copy.task, copy.plan, copy.envelope, copy.inputs, nil)
			assert.Error(t, err)
		})
	}
}

func TestTeamImageSelfPolicyPreservesDecimalContext(t *testing.T) {
	f := newTeamImageSelfPolicyFixture(t, true, true)
	assert.Contains(t, string(f.envelope.WorkspaceManifest), "1.25")
	require.NotEmpty(t, f.envelope.History.Items)
	assert.Contains(t, string(f.envelope.History.Items[len(f.envelope.History.Items)-1]), "1.25")
	bundle, err := f.s.PrepareRoleBundleFromPlan(context.Background(), f.owner, f.run.ID, f.task.ID, "decimal-context-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	assert.NotEmpty(t, bundle.Digest)
}
