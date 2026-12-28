package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func objectiveBootstrapPlan(receiptID string) dto.TeamPlan {
	p := simpleTeamPlan(receiptID)
	p.ObjectivesUpdate = &dto.TeamObjectivesUpdate{Mode: "initialize", LongTerm: "Ship the requested workspace product", MidTerm: "Deliver the first verified integration", ShortTerm: "Implement and independently test the bounded change"}
	p.Tasks = append(p.Tasks, dto.TeamPlannedTask{TaskKey: "final", RoleKey: model.TeamRoleAssistant, Goal: "accept independent verification", ActivityKind: "handoff", InputRefs: []string{"task:test"}, Dependencies: []string{"test"}, AcceptanceCriteria: []string{"all work independently accepted"}, MaxModelSteps: 1})
	return p
}

// Mirrors both clients: write the exact candidate, project its objective
// schema, and read the named local files (including honest missing results).
func objectiveCandidateEnvelope(t *testing.T, contexts TeamContextService, owner TeamOwner, c *model.TeamHandoffCandidate) dto.TeamContextEnvelope {
	t.Helper()
	base, err := contexts.Read(context.Background(), owner, c.BaseReceiptID)
	require.NoError(t, err)
	var e dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &e))
	e.BaseContextReceiptID, e.BaseDigest = base.ID, base.Digest
	e.IdempotencyKey = "objective-commit:" + c.ID
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: base.ID}
	e.Handoff = dto.TeamContextHandoff{Epoch: e.Handoff.Epoch, Revision: e.Handoff.Revision + 1, Content: string(c.Content), PayloadDigest: c.PayloadDigest, FileDigest: c.FileDigest}
	var h struct {
		Objectives dto.TeamObjectiveContext `json:"objectives"`
	}
	require.NoError(t, common.Unmarshal([]byte(c.Content), &h))
	e.Objectives = h.Objectives
	seen := map[string]bool{}
	for _, f := range append(append([]dto.TeamContextFile{}, e.FileContext...), e.Constraints...) {
		seen[f.Path] = true
	}
	for _, ref := range append(append(append([]string{}, e.Objectives.DocumentRefs...), e.Objectives.BusinessDesignRefs...), e.Objectives.TechnicalDesignRefs...) {
		if !seen[ref] {
			e.FileContext = append(e.FileContext, dto.TeamContextFile{Path: ref, Scope: "project", State: "not_loaded"})
			seen[ref] = true
		}
	}
	return e
}

func TestTeamObjectivesPlannerBootstrapAndRefineCommit(t *testing.T) {
	ctx := context.Background()
	runs, contexts, owner, _, receipt := teamRunFixture(t, func(e *dto.TeamContextEnvelope) {
		for _, file := range []dto.TeamContextFile{
			{Path: "baseline-design.md", Body: "Accepted baseline: implement the bounded change and independently verify it."},
			{Path: "src/baseline.txt", Body: "Current implementation awaiting the bounded change."},
			{Path: "verification-environment.md", Body: "Run the existing project regression command in the current workspace."},
		} {
			file.Scope, file.State = "project", "loaded"
			file.Digest = TeamBytesDigest([]byte(file.Body))
			e.FileContext = append(e.FileContext, file)
		}
	})
	accepted, firstRequest := startTeamRun(t, runs, owner, receipt)
	require.NoError(t, runs.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	planner := TeamPlannerService{DB: runs.DB}
	attempt, _, err := planner.Prepare(ctx, owner, accepted.RunID, "bootstrap-planner")
	require.NoError(t, err)
	// This is the legacy bootstrap/gap-registration compatibility baseline.
	// Freeze its pre-design-policy request before Claim; new-policy admission
	// is exercised separately, without weakening any assertions below.
	freezeTeamDesignAdmissionLegacyRequest(t, planner, attempt)
	var request struct {
		Instructions string `json:"instructions"`
		Input        []struct {
			Content string `json:"content"`
		} `json:"input"`
	}
	require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
	assert.Contains(t, request.Instructions, "objectives_update")
	var view struct {
		Origin teamObjectiveOrigin `json:"objective_origin"`
	}
	require.NoError(t, common.Unmarshal([]byte(request.Input[0].Content), &view))
	assert.Equal(t, string(firstRequest.Input), view.Origin.InputJSON)
	assert.Equal(t, receipt.SnapshotID, view.Origin.ReceiptID)
	plan := objectiveBootstrapPlan(receipt.SnapshotID)
	// New planner requests require explicit sources, even while objectives are
	// being bootstrapped. The future self-test belongs to the code delivery;
	// this plan does not claim that its result already exists or was accepted.
	plan.Tasks[0].InputRefs = append(plan.Tasks[0].InputRefs, "file:baseline-design.md", "file:src/baseline.txt")
	plan.Tasks[0].InputBindings = []dto.TeamPlannedInputBinding{{Key: "accepted_design", Ref: "file:baseline-design.md"}, {Key: "source_code", Ref: "file:src/baseline.txt"}}
	plan.Tasks[0].MaxModelSteps = 3
	plan.Tasks[1].InputRefs = append(plan.Tasks[1].InputRefs, "context:"+receipt.SnapshotID, "file:verification-environment.md")
	plan.Tasks[1].InputBindings = []dto.TeamPlannedInputBinding{
		{Key: "requirements", Ref: "context:" + receipt.SnapshotID},
		{Key: "candidate_artifacts", Ref: "task:code"},
		{Key: "self_test_results", Ref: "task:code"},
		{Key: "verification_environment", Ref: "file:verification-environment.md"},
	}
	plan.Tasks[2].MaxModelSteps = 2 // Independent review and final RoleResult.
	planRaw, err := common.Marshal(plan)
	require.NoError(t, err)
	response, err := common.Marshal(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": string(planRaw)}}}}, "usage": map[string]int{"input_tokens": 20, "output_tokens": 10, "total_tokens": 30}})
	require.NoError(t, err)
	claimed, err := planner.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, planner.Reserve(ctx, *attempt, 0))
	require.NoError(t, planner.BeginSend(ctx, *attempt))
	require.NoError(t, planner.Finish(ctx, *attempt, response, true, true, 0))
	require.NoError(t, planner.ProposeStored(ctx, owner, *attempt))
	var candidate model.TeamHandoffCandidate
	require.NoError(t, runs.DB.Where("run_id = ? AND kind = ?", accepted.RunID, "plan").First(&candidate).Error)
	before, err := runs.Read(ctx, owner, accepted.RunID)
	require.NoError(t, err)
	assert.Equal(t, receipt.SnapshotID, before.InputSnapshotID)
	local := objectiveCandidateEnvelope(t, contexts, owner, &candidate)
	assert.EqualValues(t, 1, local.Objectives.Revision)
	assert.Equal(t, []string{"business-design.md"}, local.Objectives.BusinessDesignRefs)
	assert.Equal(t, []string{"technical-design.md"}, local.Objectives.TechnicalDesignRefs)
	require.NoError(t, validateTeamObjectiveContext(local.Objectives))
	committed, err := contexts.Submit(ctx, owner, encodeTeamContext(t, local))
	require.NoError(t, err)
	require.NoError(t, runs.AcceptPlan(ctx, owner, accepted.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID))
	require.NoError(t, runs.AcceptPlan(ctx, owner, accepted.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID))
	current, err := runs.Read(ctx, owner, accepted.RunID)
	require.NoError(t, err)
	expectedAnchor, err := teamGoalAnchorDigest(local)
	require.NoError(t, err)
	assert.Equal(t, expectedAnchor, current.GoalAnchorDigest)
	assert.NotEqual(t, before.GoalAnchorDigest, current.GoalAnchorDigest)
	var tasks []model.TeamTask
	require.NoError(t, runs.DB.Where("run_id = ?", current.ID).Find(&tasks).Error)
	require.Len(t, tasks, 3)
	for _, task := range tasks {
		assert.Equal(t, current.GoalAnchorDigest, task.GoalAnchorDigest)
	}
	var gaps []model.TeamGap
	require.NoError(t, runs.DB.Where("run_id = ? AND state = ?", current.ID, "open").Find(&gaps).Error)
	require.Len(t, gaps, 2)
	for _, gap := range gaps {
		assert.Equal(t, model.TeamRoleAssistant, gap.ResolutionOwner)
		assert.Equal(t, model.TeamRoleAssistant, gap.CoordinatorRole)
	}
	assert.Equal(t, "running", current.State) // Missing designs do not reject intake.
	var initialHandoff map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(candidate.Content), &initialHandoff))
	var initialOrigin teamObjectiveOrigin
	require.NoError(t, common.DecodeJsonStrict(initialHandoff["objective_origin"], &initialOrigin))
	assert.Equal(t, receipt.SnapshotID, initialOrigin.ReceiptID)
	assert.Equal(t, string(firstRequest.Input), initialOrigin.InputJSON)
	assert.Equal(t, plan.ObjectivesUpdate.LongTerm, initialOrigin.LongTerm)

	// A later user turn uses the actual amendment/quiescence API. It may refine
	// the work ahead but cannot replace the stored original project request.
	second := firstRequest
	turnContext := local
	turnContext.ClientTurnID, turnContext.IdempotencyKey = "turn2", "turn2-context"
	turnContext.BaseContextReceiptID, turnContext.BaseDigest = committed.SnapshotID, committed.Digest
	turnContext.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: committed.SnapshotID}
	turnReceipt, err := contexts.Submit(ctx, owner, encodeTeamContext(t, turnContext))
	require.NoError(t, err)
	second.ClientTurnID, second.IdempotencyKey, second.ContextReceiptID = "turn2", "start2", turnReceipt.SnapshotID
	second.Input = json.RawMessage(`"Refine the next milestone without replacing the original goal"`)
	amended, err := runs.Start(ctx, owner, second)
	require.NoError(t, err)
	require.True(t, amended.Amendment)
	require.NoError(t, runs.ReconcileQuiescence(ctx, owner, current.ID, current.ClientInstanceID))
	refine := simpleTeamPlan(turnReceipt.SnapshotID)
	refine.Action = "replan"
	refine.ObjectivesUpdate = &dto.TeamObjectivesUpdate{Mode: "refine", BaseRevision: local.Objectives.Revision, BaseDigest: local.Objectives.Digest, MidTerm: "Complete the next verified milestone", ShortTerm: "Draft the missing design documents"}
	for _, gap := range gaps {
		refine.DeferredGapIDs = append(refine.DeferredGapIDs, gap.ID)
	}
	refined, err := runs.ProposePlan(ctx, owner, current.ID, amended.Version, refine)
	require.NoError(t, err)
	refinedLocal := objectiveCandidateEnvelope(t, contexts, owner, refined)
	assert.EqualValues(t, 2, refinedLocal.Objectives.Revision)
	assert.Equal(t, local.Objectives.LongTerm, refinedLocal.Objectives.LongTerm)
	var refinedHandoff map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(refined.Content), &refinedHandoff))
	assert.JSONEq(t, string(initialHandoff["objective_origin"]), string(refinedHandoff["objective_origin"]))
	for i := range refinedLocal.FileContext {
		f := &refinedLocal.FileContext[i]
		if !teamStringContains(refinedLocal.Objectives.BusinessDesignRefs, f.Path) && !teamStringContains(refinedLocal.Objectives.TechnicalDesignRefs, f.Path) {
			continue
		}
		f.State, f.Body = "loaded", "actual local design content for "+f.Path
		f.Digest = TeamBytesDigest([]byte(f.Body))
	}
	refinedReceipt, err := contexts.Submit(ctx, owner, encodeTeamContext(t, refinedLocal))
	require.NoError(t, err)
	require.NoError(t, runs.AcceptPlan(ctx, owner, current.ID, refined.ID, refined.CommitID, refinedReceipt.SnapshotID))
	refinedRun, err := runs.Read(ctx, owner, current.ID)
	require.NoError(t, err)
	refinedAnchor, err := teamGoalAnchorDigest(refinedLocal)
	require.NoError(t, err)
	assert.Equal(t, refinedAnchor, refinedRun.GoalAnchorDigest)
	assert.NotEqual(t, current.GoalAnchorDigest, refinedRun.GoalAnchorDigest)
	// Loading a file is not independent acceptance of an earlier repair gap.
	var open int64
	require.NoError(t, runs.DB.Model(&model.TeamGap{}).Where("run_id = ? AND state = ?", current.ID, "open").Count(&open).Error)
	assert.EqualValues(t, 2, open)
}

func TestTeamObjectivesCommitRejectsUnrelatedWorkspaceChanges(t *testing.T) {
	for _, kind := range []string{"history", "constraint", "manifest", "other_file", "missing_design_readback", "wrong_scope", "current_goal", "objective_projection"} {
		t.Run(kind, func(t *testing.T) {
			runs, contexts, owner, _, receipt := teamRunFixture(t)
			run, _ := startTeamRun(t, runs, owner, receipt)
			candidate, err := runs.ProposePlan(context.Background(), owner, run.RunID, run.Version, objectiveBootstrapPlan(receipt.SnapshotID))
			require.NoError(t, err)
			e := objectiveCandidateEnvelope(t, contexts, owner, candidate)
			switch kind {
			case "history":
				e.History = dto.TeamContextHistory{Mode: "delta", BaseSnapshotID: receipt.SnapshotID, Items: []json.RawMessage{json.RawMessage(`{"role":"user","content":"unrelated"}`)}}
			case "constraint":
				e.Constraints = []dto.TeamContextFile{{Path: "rules.md", State: "not_loaded"}}
			case "manifest":
				e.WorkspaceManifest = json.RawMessage(`{"files":["unexpected"]}`)
			case "other_file":
				e.FileContext = append(e.FileContext, dto.TeamContextFile{Path: "unrelated.md", State: "not_loaded"})
			case "missing_design_readback":
				e.FileContext = e.FileContext[:1]
			case "wrong_scope":
				e.FileContext[0].Scope = "outside"
			case "current_goal":
				e.CurrentGoal = "replace the project"
			case "objective_projection":
				e.Objectives.ShortTerm = "silently different"
				e.Objectives.Digest = ""
				raw, marshalErr := common.Marshal(e.Objectives)
				require.NoError(t, marshalErr)
				e.Objectives.Digest, marshalErr = TeamJSONDigest(raw)
				require.NoError(t, marshalErr)
			}
			committed, err := contexts.Submit(context.Background(), owner, encodeTeamContext(t, e))
			if kind == "objective_projection" {
				requireTeamContextError(t, err, "team_objectives_conflict")
				return
			}
			require.NoError(t, err)
			requireTeamContextError(t, runs.AcceptPlan(context.Background(), owner, run.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID), "team_handoff_conflict")
			stored, err := runs.Read(context.Background(), owner, run.RunID)
			require.NoError(t, err)
			assert.Equal(t, receipt.SnapshotID, stored.InputSnapshotID)
			assert.Equal(t, "awaiting_client_commit", stored.State)
			var count int64
			require.NoError(t, runs.DB.Model(&model.TeamTask{}).Where("run_id = ?", run.RunID).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestTeamObjectivesUpdateRejectsStaleCASAndUnrelatedPlan(t *testing.T) {
	for _, kind := range []string{"stale_revision", "stale_digest", "change_goal", "respond", "side", "new_project", "empty_mid", "unbounded"} {
		t.Run(kind, func(t *testing.T) {
			runs, _, owner, _, receipt := teamRunFixture(t)
			run, _ := startTeamRun(t, runs, owner, receipt)
			p := objectiveBootstrapPlan(receipt.SnapshotID)
			switch kind {
			case "stale_revision":
				p.ObjectivesUpdate.BaseRevision = 1
			case "stale_digest":
				p.ObjectivesUpdate.BaseDigest = strings.Repeat("a", 64)
			case "change_goal":
				p.ObjectivesUpdate.Mode = "change_goal"
			case "respond":
				p.Action, p.Tasks = "respond", nil
			case "side":
				p.Intent = &dto.TeamPlanIntent{Kind: "side_task", Confidence: "high", Summary: "unrelated"}
			case "new_project":
				p.Intent = &dto.TeamPlanIntent{Kind: "new_project", Confidence: "high", Summary: "unrelated"}
			case "empty_mid":
				p.ObjectivesUpdate.MidTerm = "  "
			case "unbounded":
				p.ObjectivesUpdate.LongTerm = strings.Repeat("x", dto.TeamContextByteBudget+1)
			}
			candidate, err := runs.ProposePlan(context.Background(), owner, run.RunID, run.Version, p)
			require.Error(t, err)
			assert.Nil(t, candidate)
			stored, err := runs.Read(context.Background(), owner, run.RunID)
			require.NoError(t, err)
			assert.Equal(t, "planning", stored.State)
		})
	}
}

func TestTeamObjectivesLegacyPlanAndOmittedEnvelopeRemainCompatible(t *testing.T) {
	runs, contexts, owner, e, receipt := teamRunFixture(t)
	run, _ := startTeamRun(t, runs, owner, receipt)
	legacy := acceptTeamPlan(t, runs, contexts, owner, e, receipt, run)
	assert.NotContains(t, string(legacy.Content), "objective_origin")
	assert.NotContains(t, string(legacy.Content), "objectives_update")

	runs2, contexts2, owner2, _, receipt2 := teamRunFixture(t)
	run2, _ := startTeamRun(t, runs2, owner2, receipt2)
	candidate, err := runs2.ProposePlan(context.Background(), owner2, run2.RunID, run2.Version, objectiveBootstrapPlan(receipt2.SnapshotID))
	require.NoError(t, err)
	local := objectiveCandidateEnvelope(t, contexts2, owner2, candidate)
	expected := local.Objectives
	local.Objectives = dto.TeamObjectiveContext{}
	committed, err := contexts2.Submit(context.Background(), owner2, encodeTeamContext(t, local))
	require.NoError(t, err)
	stored, err := contexts2.Read(context.Background(), owner2, committed.SnapshotID)
	require.NoError(t, err)
	var actual dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(stored.EnvelopeJSON), &actual))
	assert.Equal(t, expected, actual.Objectives)
	require.NoError(t, runs2.AcceptPlan(context.Background(), owner2, run2.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID))
}

func TestTeamObjectivesRefinePreservesAdoptedGoalAndDesignRefs(t *testing.T) {
	ctx := context.Background()
	runs, contexts, owner, e, receipt := teamRunFixture(t)
	e.Objectives = dto.TeamObjectiveContext{SchemaVersion: 1, Revision: 4, LongTerm: "Existing project's original goal", MidTerm: "Existing milestone", ShortTerm: "Existing next action", DocumentRefs: []string{"goals.md"}, BusinessDesignRefs: []string{"business-existing.md"}, TechnicalDesignRefs: []string{"technical-existing.md"}}
	raw, err := common.Marshal(e.Objectives)
	require.NoError(t, err)
	e.Objectives.Digest, err = TeamJSONDigest(raw)
	require.NoError(t, err)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "legacy-goals"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	acceptedDocument, err := contexts.Submit(ctx, owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	run, _ := startTeamRun(t, runs, owner, acceptedDocument)
	p := simpleTeamPlan(acceptedDocument.SnapshotID)
	p.ObjectivesUpdate = &dto.TeamObjectivesUpdate{Mode: "refine", BaseRevision: 4, BaseDigest: e.Objectives.Digest, LongTerm: "A different project", MidTerm: "next milestone", ShortTerm: "next bounded action"}
	_, err = runs.ProposePlan(ctx, owner, run.RunID, run.Version, p)
	requireTeamContextError(t, err, "team_objectives_update_invalid")
	p.ObjectivesUpdate.LongTerm = ""
	candidate, err := runs.ProposePlan(ctx, owner, run.RunID, run.Version, p)
	require.NoError(t, err)
	local := objectiveCandidateEnvelope(t, contexts, owner, candidate)
	assert.EqualValues(t, 5, local.Objectives.Revision)
	assert.Equal(t, e.Objectives.LongTerm, local.Objectives.LongTerm)
	assert.Equal(t, e.Objectives.DocumentRefs, local.Objectives.DocumentRefs)
	assert.Equal(t, e.Objectives.BusinessDesignRefs, local.Objectives.BusinessDesignRefs)
	assert.Equal(t, e.Objectives.TechnicalDesignRefs, local.Objectives.TechnicalDesignRefs)
	var handoff struct {
		Origin teamObjectiveOrigin `json:"objective_origin"`
	}
	require.NoError(t, common.Unmarshal([]byte(candidate.Content), &handoff))
	assert.Equal(t, "accepted_document", handoff.Origin.Kind)
	assert.Equal(t, acceptedDocument.SnapshotID, handoff.Origin.ReceiptID)
	assert.Equal(t, acceptedDocument.Digest, handoff.Origin.ReceiptDigest)
	assert.Equal(t, e.Objectives.LongTerm, handoff.Origin.LongTerm)
}

func TestTeamObjectivesFirstPlannerKeepsAcceptedBaseline(t *testing.T) {
	ctx := context.Background()
	runs, contexts, owner, e, receipt := teamRunFixture(t, func(e *dto.TeamContextEnvelope) {
		var handoff map[string]any
		require.NoError(t, common.Unmarshal([]byte(e.Handoff.Content), &handoff))
		handoff["revision"] = 0
		delete(handoff, "payload_digest")
		body, err := common.Marshal(handoff)
		require.NoError(t, err)
		digest, err := TeamHandoffDigest(body)
		require.NoError(t, err)
		handoff["payload_digest"] = digest
		body, err = common.Marshal(handoff)
		require.NoError(t, err)
		e.Handoff.Revision, e.Handoff.Content = 0, string(body)
		e.Handoff.PayloadDigest, e.Handoff.FileDigest = digest, TeamBytesDigest(body)
	})
	e.Objectives = dto.TeamObjectiveContext{SchemaVersion: 1, Revision: 1, LongTerm: "Keep the accepted original project", MidTerm: "Deliver the accepted milestone", ShortTerm: "Complete the accepted bounded task", DocumentRefs: []string{"goals.md"}}
	raw, err := common.Marshal(e.Objectives)
	require.NoError(t, err)
	e.Objectives.Digest, err = TeamJSONDigest(raw)
	require.NoError(t, err)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "first-plan-existing-objective"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	acceptedDocument, err := contexts.Submit(ctx, owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	run, _ := startTeamRun(t, runs, owner, acceptedDocument)
	require.NoError(t, runs.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	planner := TeamPlannerService{DB: runs.DB}
	attempt, _, err := planner.Prepare(ctx, owner, run.RunID, "first-plan-existing-objective")
	require.NoError(t, err)
	frozenRequest := attempt.RequestJSON
	var request struct {
		Instructions string `json:"instructions"`
		Input        []struct {
			Content string `json:"content"`
		} `json:"input"`
	}
	require.NoError(t, common.Unmarshal([]byte(frozenRequest), &request))
	require.Len(t, request.Input, 1)
	var view struct {
		Context dto.TeamContextEnvelope `json:"context"`
		Origin  teamObjectiveOrigin     `json:"objective_origin"`
	}
	require.NoError(t, common.Unmarshal([]byte(request.Input[0].Content), &view))
	assert.Zero(t, view.Context.Handoff.Revision)
	assert.Equal(t, e.Objectives, view.Context.Objectives)
	assert.Equal(t, "accepted_document", view.Origin.Kind)
	// Assert the actual model-facing contract, not an unused prompt constant.
	assert.Contains(t, request.Instructions, "The first actionable plan is not necessarily the first objective document")
	assert.Contains(t, request.Instructions, "never from context.handoff.revision")
	assert.Contains(t, request.Instructions, "Preserve all its goals by default")
	assert.Contains(t, request.Instructions, "copy its accepted value exactly, never paraphrase it")
	assert.NotContains(t, request.Instructions, "On the first actionable main-project plan, recommend")

	// The r29 proposal remains an error; prompt correction never rewrites it.
	plan := simpleTeamPlan(acceptedDocument.SnapshotID)
	plan.ObjectivesUpdate = &dto.TeamObjectivesUpdate{Mode: "initialize", LongTerm: e.Objectives.LongTerm, MidTerm: e.Objectives.MidTerm, ShortTerm: e.Objectives.ShortTerm}
	originalProposal, err := common.Marshal(plan)
	require.NoError(t, err)
	_, err = runs.ProposePlan(ctx, owner, run.RunID, run.Version, plan)
	requireTeamContextError(t, err, "team_objectives_conflict")
	unchangedProposal, err := common.Marshal(plan)
	require.NoError(t, err)
	assert.Equal(t, originalProposal, unchangedProposal)
	// A design-reference-only refinement preserves all accepted goal text.
	plan.ObjectivesUpdate.Mode = "refine"
	plan.ObjectivesUpdate.BaseRevision, plan.ObjectivesUpdate.BaseDigest = e.Objectives.Revision, e.Objectives.Digest
	candidate, err := runs.ProposePlan(ctx, owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	local := objectiveCandidateEnvelope(t, contexts, owner, candidate)
	assert.Equal(t, e.Objectives.LongTerm, local.Objectives.LongTerm)
	assert.Equal(t, e.Objectives.MidTerm, local.Objectives.MidTerm)
	assert.Equal(t, e.Objectives.ShortTerm, local.Objectives.ShortTerm)
	assert.EqualValues(t, 2, local.Objectives.Revision)
	replayed, _, err := planner.Prepare(ctx, owner, run.RunID, "first-plan-existing-objective")
	require.NoError(t, err)
	assert.Equal(t, frozenRequest, replayed.RequestJSON)
}

func TestTeamObjectivesOriginRejectsChangedOwnerScopeAndRawInput(t *testing.T) {
	runs, contexts, owner, _, receipt := teamRunFixture(t)
	accepted, _ := startTeamRun(t, runs, owner, receipt)
	candidate, err := runs.ProposePlan(context.Background(), owner, accepted.RunID, accepted.Version, objectiveBootstrapPlan(receipt.SnapshotID))
	require.NoError(t, err)
	e := objectiveCandidateEnvelope(t, contexts, owner, candidate)
	run, err := runs.Read(context.Background(), owner, accepted.RunID)
	require.NoError(t, err)
	for _, kind := range []string{"owner", "project", "raw_input", "receipt_digest"} {
		t.Run(kind, func(t *testing.T) {
			input := e
			requestedOwner := owner
			var h map[string]json.RawMessage
			require.NoError(t, common.Unmarshal([]byte(input.Handoff.Content), &h))
			var origin teamObjectiveOrigin
			require.NoError(t, common.Unmarshal(h["objective_origin"], &origin))
			switch kind {
			case "owner":
				requestedOwner.UserID++
			case "project":
				origin.ProjectID = "another-project"
			case "raw_input":
				origin.InputJSON = `"unrelated latest chat"`
			case "receipt_digest":
				origin.ReceiptDigest = strings.Repeat("a", 64)
			}
			h["objective_origin"], err = common.Marshal(origin)
			require.NoError(t, err)
			raw, marshalErr := common.Marshal(h)
			require.NoError(t, marshalErr)
			input.Handoff.Content = string(raw)
			_, err := readTeamObjectiveOrigin(context.Background(), runs.DB, requestedOwner, *run, input)
			require.Error(t, err)
		})
	}
}

func TestTeamObjectivesLegacyACKCannotReplaceEnvelopeOnlyGoal(t *testing.T) {
	runs, contexts, owner, _, receipt := teamRunFixture(t)
	run, _ := startTeamRun(t, runs, owner, receipt)
	candidate, err := runs.ProposePlan(context.Background(), owner, run.RunID, run.Version, simpleTeamPlan(receipt.SnapshotID))
	require.NoError(t, err)
	local := objectiveCandidateEnvelope(t, contexts, owner, candidate)
	local.Objectives = dto.TeamObjectiveContext{SchemaVersion: 1, Revision: 1, LongTerm: "unproposed replacement", MidTerm: "other milestone", ShortTerm: "other task"}
	raw, err := common.Marshal(local.Objectives)
	require.NoError(t, err)
	local.Objectives.Digest, err = TeamJSONDigest(raw)
	require.NoError(t, err)
	committed, err := contexts.Submit(context.Background(), owner, encodeTeamContext(t, local))
	require.NoError(t, err) // The legacy context protocol still accepts its field.
	requireTeamContextError(t, runs.AcceptPlan(context.Background(), owner, run.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID), "team_handoff_conflict")
	stored, err := runs.Read(context.Background(), owner, run.RunID)
	require.NoError(t, err)
	assert.Equal(t, receipt.SnapshotID, stored.InputSnapshotID)
}
