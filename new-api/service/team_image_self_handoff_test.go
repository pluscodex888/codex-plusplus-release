package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

// Real plan/context/operation/report ACK transitions; measured image facts are
// synthetic fixtures, not evidence of a client decoder or paid image request.
func TestTeamImageSelfHandoffRetainsFactsAndRequiresIndependentReview(t *testing.T) {
	f := newTeamImageSelfResultFixture(t, func(plan *dto.TeamPlan) {
		plan.Tasks[0].AcceptanceIDs = []string{"accept1"}
		plan.Tasks[0].AcceptanceCriteria = []string{"Complete declared machine image checks"}
		plan.Tasks[1].ActivityKind = "discovery"
		plan.Tasks[1].AllowedTools = []string{teamImageVerificationTool}
		plan.Tasks[1].InputRefs = append(plan.Tasks[1].InputRefs, "file:docs/image-checks.json")
		plan.Tasks[1].InputBindings = []dto.TeamPlannedInputBinding{{Key: "candidate_assets", Ref: "task:code"}, {Key: "asset_specification", Ref: "file:docs/image-checks.json"}}
		// Deliberately equal IDs: the reviewer's own self checks still cannot
		// be misinterpreted as independent acceptance of its predecessor.
		plan.Tasks[1].AcceptanceIDs = []string{"accept1"}
		plan.Tasks[1].ImageAcceptanceRules = append([]dto.TeamImageAcceptanceRule(nil), plan.Tasks[0].ImageAcceptanceRules...)
	})
	ctx := context.Background()
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", f.result, "completed"))
	require.NoError(t, f.s.DB.First(f.op, "id = ?", f.op.ID).Error)
	result := dto.TeamRoleResult{
		SchemaVersion: 1, TaskID: f.task.ID, RoleKey: f.task.RoleKey,
		ContractVersion: f.bundle.Contract.ContractVersion, InputSnapshotID: f.bundle.InputSnapshotID,
		ActivityKind: f.bundle.ActivityKind, Outcome: "delivered", Summary: "Synthetic crop and full machine self checks; independent review pending",
		NextRecipient: model.TeamRoleRegressionTesting,
		Deliverables:  []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + f.sourceCrop.ID + ":assets/crop.png", Digest: f.binding.Artifacts[0].SHA256, Status: "draft", AcceptanceIDs: []string{"accept1"}}},
		Evidence: []dto.TeamRoleEvidence{
			{Source: "tool_journal", Version: f.sourceCrop.ResultDigest, ActualResultRef: "operation:" + f.sourceCrop.ID},
			{Source: "tool_journal", Version: f.op.ResultDigest, ActualResultRef: "operation:" + f.op.ID},
		},
		TestResults: []dto.TeamRoleTestResult{{AcceptanceID: "accept1", Status: "pass", EvidenceRef: "operation:" + f.op.ID}},
	}
	raw := mustImageEvidenceJSON(t, result)
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "source-self-report", raw)
	candidate, err := f.s.SubmitRoleResult(ctx, f.owner, f.run.ID, TeamRoleSubmitRequest{GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, candidate)
	require.NoError(t, f.s.DB.First(&f.task, "id = ?", f.task.ID).Error)
	require.Equal(t, "handed_off", f.task.State)
	var review model.TeamTask
	require.NoError(t, f.s.DB.Where("run_id = ? AND task_key = ?", f.run.ID, "test").First(&review).Error)
	bundle, err := f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.run.ID, review.ID, "self-handoff-review", time.Now().Unix()+600)
	require.NoError(t, err)
	var selfInput, reviewInput, evidenceInput TeamRoleInput
	for _, input := range bundle.Inputs {
		switch {
		case strings.HasPrefix(input.Key, "image_self_policy_"):
			selfInput = input
		case input.Key == "image_verification_evidence_code":
			evidenceInput = input
		case strings.HasPrefix(input.Key, "image_verification_"):
			reviewInput = input
		}
	}
	require.NotEmpty(t, selfInput.Body)
	require.NotEmpty(t, reviewInput.Body)
	require.Contains(t, evidenceInput.Body, "team-image-self-verification/v1")
	require.Contains(t, evidenceInput.Body, f.op.ResultDigest)
	require.Contains(t, evidenceInput.Body, f.op.ID)
	grant, err := f.s.IssueGrant(ctx, f.owner, f.run.ID, review.ID, "client1")
	require.NoError(t, err)
	policy, _, err := parseTeamImageSelfPolicy([]byte(selfInput.Body))
	require.NoError(t, err)
	selfArgs := mustImageEvidenceJSON(t, teamImageSelfArgs{Mode: "self", SpecPath: policy.Spec.Path, SpecSHA256: policy.Spec.SHA256, PolicyDigest: selfInput.Digest})
	selfOp, err := f.s.AdmitToolOperation(ctx, f.owner, grant.GrantID, grant.Token, "client1", TeamBytesDigest([]byte("reviewer-own-self-check")), teamImageVerificationTool, selfArgs)
	require.NoError(t, err)
	var selfResult struct {
		Success bool               `json:"success"`
		Facts   teamImageSelfFacts `json:"facts"`
	}
	require.NoError(t, common.DecodeJsonStrict(f.result, &selfResult))
	selfResult.Facts.OperationID = selfOp.ID
	selfResult.Facts.BindingDigest = selfOp.VerificationBindingDigest
	selfResult.Facts.PolicyDigest = selfInput.Digest
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, selfOp.ID, "client1", mustImageEvidenceJSON(t, selfResult), "completed"))
	var submission model.TeamRoleSubmission
	require.NoError(t, f.s.DB.Where("task_id = ?", f.task.ID).First(&submission).Error)
	decision := TeamReviewDecision{SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, Decision: "accept", EvidenceRefs: []string{"operation:" + selfOp.ID}, Reason: "Own self result must not count as independent acceptance"}
	decisionRaw := mustImageEvidenceJSON(t, decision)
	reviewStep := teamCompletedJSONStep(t, f.s, f.owner, grant, "self-is-not-review", decisionRaw)
	requireTeamContextError(t, f.s.AcceptRoleReview(ctx, f.owner, f.run.ID, review.ID, reviewStep.ID, decisionRaw), "team_role_evidence_required")
	require.NoError(t, f.s.DB.First(&f.task, "id = ?", f.task.ID).Error)
	require.Equal(t, "handed_off", f.task.State)
	// Re-measure under the original independent review contract, bound to the
	// actual acknowledged submission rather than a manufactured target.
	bound, _, err := parseTeamImageVerificationBinding([]byte(reviewInput.Body))
	require.NoError(t, err)
	args := mustImageEvidenceJSON(t, teamImageVerificationArgs{SpecPath: bound.Spec.Path, SpecSHA256: bound.Spec.SHA256, SubmissionID: bound.Target.SubmissionID})
	independent, err := f.s.AdmitToolOperation(ctx, f.owner, grant.GrantID, grant.Token, "client1", "independent-after-self", teamImageVerificationTool, args)
	require.NoError(t, err)
	require.Nil(t, independent.VerificationBindingJSON)
	independentFacts := teamImageVerificationFacts{Schema: "team-image-verification/v1", BindingDigest: reviewInput.Digest, SpecPath: bound.Spec.Path, SpecSHA256: bound.Spec.SHA256, SubmissionID: bound.Target.SubmissionID, CoverageIDs: bound.CoverageIDs, Files: selfResult.Facts.Files, Checks: selfResult.Facts.Checks, Status: "pass"}
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, independent.ID, "client1", mustImageEvidenceJSON(t, map[string]any{"success": true, "facts": independentFacts}), "completed"))
	decision.EvidenceRefs = []string{"operation:" + independent.ID}
	decision.Reason = "Complete independent machine review of the original submitted artifacts"
	decisionRaw = mustImageEvidenceJSON(t, decision)
	reviewStep = teamCompletedJSONStep(t, f.s, f.owner, grant, "independent-review-pass", decisionRaw)
	require.NoError(t, f.s.AcceptRoleReview(ctx, f.owner, f.run.ID, review.ID, reviewStep.ID, decisionRaw))
	require.NoError(t, f.s.DB.First(&f.task, "id = ?", f.task.ID).Error)
	require.Equal(t, "succeeded", f.task.State)
	run, err := f.s.Read(ctx, f.owner, f.run.ID)
	require.NoError(t, err)
	require.NotEqual(t, "completed", run.State)
}

func TestTeamImageSelfReceiptRequiresDurableResultAndOwner(t *testing.T) {
	f := newTeamImageSelfResultFixture(t)
	ctx := context.Background()
	_, err := f.s.ImageSelfToolReceipt(ctx, f.owner, f.op.ID, "client1")
	require.Error(t, err, "admission alone is not a result receipt")
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", f.result, "completed"))
	receipt, err := f.s.ImageSelfToolReceipt(ctx, f.owner, f.op.ID, "client1")
	require.NoError(t, err)
	wantDigest, err := TeamJSONDigest(f.result)
	require.NoError(t, err)
	require.Equal(t, wantDigest, receipt.ResultDigest)
	require.Equal(t, f.op.VerificationBindingDigest, receipt.BindingDigest)
	require.Equal(t, "completed", receipt.State)
	foreign := f.owner
	foreign.AnswerUserID = "foreign-answer"
	_, err = f.s.ImageSelfToolReceipt(ctx, foreign, f.op.ID, "client1")
	require.Error(t, err)
	_, err = f.s.ImageSelfToolReceipt(ctx, f.owner, f.op.ID, "another-client")
	require.Error(t, err)
	require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.op.ID).Update("result_json", model.TeamDocument(`{"success":false}`)).Error)
	_, err = f.s.ImageSelfToolReceipt(ctx, f.owner, f.op.ID, "client1")
	requireTeamContextError(t, err, "team_image_self_binding_conflict")
}
