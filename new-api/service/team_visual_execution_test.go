package service

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func visualExecutionRefs() dto.TeamVisualDesignRefs {
	return dto.TeamVisualDesignRefs{{SourceRunID: strings.Repeat("a", 32), CandidateID: strings.Repeat("b", 32), StateIDs: []string{"desktop", "mobile"}}}
}

func TestTeamVisualExecutionRefIdentityAndBounds(t *testing.T) {
	require.NoError(t, validateTeamVisualExecutionRefs(nil, model.TeamTemplateSmallElite))
	require.NoError(t, validateTeamVisualExecutionRefs(visualExecutionRefs(), model.TeamTemplateHeavy))
	for _, name := range []string{"non_heavy", "run_id", "candidate_id", "duplicate_candidate", "unordered_candidate", "duplicate_state", "unordered_state", "empty_state", "invalid_state", "too_many_refs", "total_states"} {
		t.Run(name, func(t *testing.T) {
			refs, template := visualExecutionRefs(), model.TeamTemplateHeavy
			switch name {
			case "non_heavy":
				template = model.TeamTemplateMedium
			case "run_id":
				refs[0].SourceRunID = "run"
			case "candidate_id":
				refs[0].CandidateID = strings.Repeat("B", 32)
			case "duplicate_candidate":
				refs = append(refs, refs[0])
			case "unordered_candidate":
				refs = append(refs, dto.TeamVisualDesignRef{SourceRunID: refs[0].SourceRunID, CandidateID: strings.Repeat("a", 32), StateIDs: []string{"x"}})
			case "duplicate_state":
				refs[0].StateIDs = []string{"x", "x"}
			case "unordered_state":
				refs[0].StateIDs = []string{"z", "a"}
			case "empty_state":
				refs[0].StateIDs = nil
			case "invalid_state":
				refs[0].StateIDs = []string{"../outside"}
			case "too_many_refs":
				refs = nil
				for i := 0; i < 9; i++ {
					refs = append(refs, dto.TeamVisualDesignRef{SourceRunID: strings.Repeat("a", 32), CandidateID: fmt.Sprintf("%032x", i+1), StateIDs: []string{"x"}})
				}
			case "total_states":
				refs[0].StateIDs = nil
				for i := 0; i < 32; i++ {
					refs[0].StateIDs = append(refs[0].StateIDs, fmt.Sprintf("state-%02d", i))
				}
				refs = append(refs, dto.TeamVisualDesignRef{SourceRunID: refs[0].SourceRunID, CandidateID: strings.Repeat("c", 32), StateIDs: []string{"x"}})
			}
			requireTeamContextError(t, validateTeamVisualExecutionRefs(refs, template), "team_visual_execution_refs_invalid")
		})
	}
}

func TestTeamVisualExecutionBundleFreezesRefsWithoutApproving(t *testing.T) {
	input := roleBundleFixture(t)
	legacy, err := BuildRoleBundle(input)
	require.NoError(t, err)
	legacyRaw, err := common.Marshal(legacy)
	require.NoError(t, err)
	require.NotContains(t, string(legacyRaw), "visual_design_refs")
	// Re-decoding old bundle bytes reproduces its exact bytes and original digest.
	var old TeamRoleBundle
	require.NoError(t, common.DecodeJsonStrict(legacyRaw, &old))
	again, err := common.Marshal(old)
	require.NoError(t, err)
	require.Equal(t, legacyRaw, again)
	var config model.TeamExecutionConfig
	require.NoError(t, common.Unmarshal([]byte(input.Snapshot.ConfigJSON), &config))
	config.TemplateKey = model.TeamTemplateHeavy
	configRaw, err := common.Marshal(config)
	require.NoError(t, err)
	input.Snapshot.ConfigJSON, input.Snapshot.Digest = string(configRaw), TeamBytesDigest(configRaw)
	input.Run.ConfigSnapshotDigest = input.Snapshot.Digest
	var spec dto.TeamPlannedTask
	require.NoError(t, common.Unmarshal([]byte(input.Task.Specification), &spec))
	spec.VisualDesignRefs = visualExecutionRefs()
	specRaw, err := common.Marshal(spec)
	require.NoError(t, err)
	input.Task.Specification = model.TeamDocument(specRaw)
	bundle, err := BuildRoleBundle(input)
	require.NoError(t, err)
	require.Equal(t, spec.VisualDesignRefs, bundle.VisualDesignRefs)
	require.NotEqual(t, legacy.Digest, bundle.Digest)
	requireTeamContextError(t, validateTeamVisualExecutionAvailability(input.Task), "team_visual_execution_unavailable")
	// New refs must not make the old grant fence validate unrelated legacy keys.
	require.NoError(t, validateTeamVisualExecutionAvailability(model.TeamTask{Specification: `{"task_key":"legacy","legacy_extension":{"v":1}}`}))
}

func TestTeamVisualExecutionAcceptedHeavyPlanCannotIssue(t *testing.T) {
	s, contexts, owner, e, receipt := teamRunFixture(t)
	ctx := context.Background()
	var snapshot model.TeamExecutionSnapshot
	require.NoError(t, s.DB.First(&snapshot, 1).Error)
	var config model.TeamExecutionConfig
	require.NoError(t, common.Unmarshal([]byte(snapshot.ConfigJSON), &config))
	config.TemplateKey = model.TeamTemplateHeavy
	config.ExecutionConfigRevision = 2
	body, err := common.Marshal(config)
	require.NoError(t, err)
	snapshot.ID, snapshot.ExecutionConfigRevision = 0, 2
	snapshot.ConfigJSON, snapshot.Digest = string(body), TeamBytesDigest(body)
	require.NoError(t, s.DB.Create(&snapshot).Error)
	require.NoError(t, s.DB.Model(&model.Team{}).Where("id = ?", snapshot.TeamID).Update("execution_config_revision", 2).Error)
	run, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	plan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
	plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + receipt.SnapshotID}
	plan.Tasks[0].VisualDesignRefs = visualExecutionRefs()
	candidate, err := s.ProposePlan(ctx, owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "visual-plan-commit"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	e.Handoff = dto.TeamContextHandoff{Epoch: e.Handoff.Epoch, Revision: e.Handoff.Revision + 1, Content: string(candidate.Content), PayloadDigest: candidate.PayloadDigest, FileDigest: candidate.FileDigest}
	committed, err := contexts.Submit(ctx, owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	require.NoError(t, s.AcceptPlan(ctx, owner, run.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID))
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
	bundle := freezeTeamTestBundle(t, s, owner, task)
	require.Equal(t, plan.Tasks[0].VisualDesignRefs, bundle.VisualDesignRefs)
	_, err = s.IssueGrant(ctx, owner, run.RunID, task.ID, "client1")
	requireTeamContextError(t, err, "team_visual_execution_unavailable")
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("run_id = ?", run.RunID).Count(&count).Error)
	require.Zero(t, count)
}

// The guard mutation deliberately injects fake heavy-only refs into a small
// team's real legacy assignment. Revalidate the persisted incompatible task
// before every entry point; no fabricated authorization is issued.
func injectVisualExecutionRefs(t *testing.T, o *TeamRoleRelay) {
	t.Helper()
	var task model.TeamTask
	require.NoError(t, o.Service.DB.First(&task, "id = ?", o.Authorization.Task.ID).Error)
	var spec dto.TeamPlannedTask
	require.NoError(t, common.Unmarshal([]byte(task.Specification), &spec))
	spec.VisualDesignRefs = visualExecutionRefs()
	raw, err := common.Marshal(spec)
	require.NoError(t, err)
	require.NoError(t, o.Service.DB.Model(&task).Update("specification", string(raw)).Error)
}

func TestTeamVisualExecutionFencesActualGrantEntrypoints(t *testing.T) {
	for _, stage := range []string{"renew", "reserve", "relay_reserve", "begin_model", "begin_wire", "admit"} {
		t.Run(stage, func(t *testing.T) {
			o, info := roleRelayFixture(t)
			ctx := context.Background()
			a := o.Authorization
			request := []byte(`{"model":"gemini-3.1-pro","reasoning":{"effort":"high"}}`)
			var step *model.TeamModelStep
			var err error
			if stage == "begin_model" {
				step, err = o.Service.ReserveModelStep(ctx, a.Owner, a.Metadata.GrantID, a.Metadata.GrantToken, a.Metadata.ClientInstanceID, "before-fence", request, 37)
				require.NoError(t, err)
			}
			if stage == "begin_wire" {
				_, err = o.Reserve(ctx, info)
				require.NoError(t, err)
			}
			before, err := o.Service.Read(ctx, a.Owner, a.Run.ID)
			require.NoError(t, err)
			injectVisualExecutionRefs(t, o)
			switch stage {
			case "renew":
				_, err = o.Service.RenewGrant(ctx, a.Owner, a.Run.ID, a.Metadata.GrantID, a.Metadata.GrantToken, a.Metadata.ClientInstanceID)
			case "reserve":
				_, err = o.Service.ReserveModelStep(ctx, a.Owner, a.Metadata.GrantID, a.Metadata.GrantToken, a.Metadata.ClientInstanceID, "blocked", request, 37)
			case "relay_reserve":
				_, err = o.Reserve(ctx, info)
			case "begin_model":
				err = o.Service.BeginModelSend(ctx, a.Owner, a.Metadata.GrantID, a.Metadata.GrantToken, a.Metadata.ClientInstanceID, step.ID)
			case "begin_wire":
				err = o.BeginWireSend(ctx, "responses", a.Request)
			case "admit":
				_, err = o.Service.AdmitToolOperation(ctx, a.Owner, a.Metadata.GrantID, a.Metadata.GrantToken, a.Metadata.ClientInstanceID, "blocked", "exec", []byte(`{"command":"true"}`))
			}
			// This fixture deliberately corrupts a small-team task with heavy-only
			// refs; the shared authorizer rejects its template before considering
			// visual approval. Real heavy-team withdrawal is covered separately.
			requireTeamContextError(t, err, "team_visual_protection_invalid")
			after, err := o.Service.Read(ctx, a.Owner, a.Run.ID)
			require.NoError(t, err)
			assert.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
			assert.Equal(t, before.ReservedQuota, after.ReservedQuota)
			assert.Equal(t, before.SettledQuota, after.SettledQuota)
			var count int64
			require.NoError(t, o.Service.DB.Model(&model.TeamToolOperation{}).Where("run_id = ?", a.Run.ID).Count(&count).Error)
			assert.Zero(t, count)
			if step != nil {
				require.NoError(t, o.Service.DB.First(step, "id = ?", step.ID).Error)
				assert.Equal(t, "reserved", step.State)
			}
			if stage == "begin_wire" {
				var attempt model.TeamRoleRelayAttempt
				require.NoError(t, o.Service.DB.First(&attempt, "id = ?", o.Attempt.ID).Error)
				assert.Empty(t, attempt.WireDigest)
			}
		})
	}
}

func TestTeamVisualExecutionFenceKeepsAlreadyPerformedFacts(t *testing.T) {
	o, _ := roleRelayFixture(t)
	a, ctx := o.Authorization, context.Background()
	request := []byte(`{"model":"gemini-3.1-pro","reasoning":{"effort":"high"}}`)
	step, err := o.Service.ReserveModelStep(ctx, a.Owner, a.Metadata.GrantID, a.Metadata.GrantToken, a.Metadata.ClientInstanceID, "before-fence", request, 37)
	require.NoError(t, err)
	require.NoError(t, o.Service.BeginModelSend(ctx, a.Owner, a.Metadata.GrantID, a.Metadata.GrantToken, a.Metadata.ClientInstanceID, step.ID))
	op, err := o.Service.AdmitToolOperation(ctx, a.Owner, a.Metadata.GrantID, a.Metadata.GrantToken, a.Metadata.ClientInstanceID, "before-fence", "exec", []byte(`{"command":"true"}`))
	require.NoError(t, err)
	injectVisualExecutionRefs(t, o)
	require.NoError(t, o.Service.RecordToolResult(ctx, a.Owner, op.ID, a.Metadata.ClientInstanceID, []byte(`{"exit_code":0}`), "completed"))
	require.NoError(t, o.Service.FinishModelStep(ctx, a.Owner, step.ID, []byte(`{"status":"completed","output":[]}`), true, "completed", 23))
	var stored model.TeamToolOperation
	require.NoError(t, o.Service.DB.First(&stored, "id = ?", op.ID).Error)
	assert.Equal(t, "completed", stored.State)
	assert.JSONEq(t, `{"exit_code":0}`, string(stored.ResultJSON))
	run, err := o.Service.Read(ctx, a.Owner, a.Run.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 23, run.SettledQuota)
	assert.Zero(t, run.ReservedQuota)
}
