package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func recordTypedImageVerification(t *testing.T, f imageVerificationFixture, reason string) *model.TeamToolOperation {
	t.Helper()
	ctx := context.Background()
	op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "typed-image-verification", teamImageVerificationTool, f.request)
	require.NoError(t, err)
	raw := f.result
	if reason != "" {
		var result map[string]any
		require.NoError(t, common.Unmarshal(raw, &result))
		facts := result["facts"].(map[string]any)
		file := facts["files"].([]any)[0].(map[string]any)
		checks := facts["checks"].([]any)
		if reason == "rule_mismatch" {
			file["observed"].(map[string]any)["width"] = 5
			check := checks[0].(map[string]any)
			check["actual"].(map[string]any)["width"] = 5
			check["status"], check["reason_code"], facts["status"] = "fail", reason, "fail"
		} else {
			status := teamVerificationReasonStatus(reason)
			file["status"], file["reason_code"], file["observed"], facts["status"] = status, reason, nil, status
			for _, c := range checks {
				check := c.(map[string]any)
				check["status"], check["reason_code"], check["actual"] = status, reason, nil
			}
		}
		raw = mustImageEvidenceJSON(t, result)
	}
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", raw, "completed"))
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	return op
}

func typedImageReviewDecision(t *testing.T, f imageVerificationFixture, op *model.TeamToolOperation, decision string) ([]byte, *model.TeamModelStep) {
	t.Helper()
	var submission model.TeamRoleSubmission
	require.NoError(t, f.s.DB.Where("task_id = ?", f.source.ID).First(&submission).Error)
	raw := mustImageEvidenceJSON(t, TeamReviewDecision{SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, Decision: decision, EvidenceRefs: []string{"operation:" + op.ID}, Reason: "Use only this independent operation and the explicitly authorized machine acceptance IDs"})
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "typed-review-"+decision, raw)
	return raw, step
}

func TestTeamImageVerificationTypedPlanPermitsOnlyMatchingMachineAcceptance(t *testing.T) {
	f := newImageVerificationFixtureConfigured(t, true, false, true, false)
	op := recordTypedImageVerification(t, f, "")
	var specification map[string]any
	require.NoError(t, common.Unmarshal([]byte(f.source.Specification), &specification))
	require.Contains(t, specification, "image_acceptance_rules", "authority was submitted in the initial accepted plan, never added through a database mutation")
	facts, err := teamRoleFacts(f.s.DB, f.review, *f.bundle)
	require.NoError(t, err)
	require.Len(t, facts, 1)
	require.Equal(t, "pass", facts[0].TestOutcome)
	require.Equal(t, []string{"accept1"}, facts[0].AcceptanceIDs)
	require.NotEmpty(t, facts[0].ImageVerification)
	raw, step := typedImageReviewDecision(t, f, op, "accept")
	foreign := f.owner
	foreign.AnswerUserID = "foreign"
	require.Error(t, f.s.AcceptRoleReview(context.Background(), foreign, f.review.RunID, f.review.ID, step.ID, raw))
	require.NoError(t, f.s.AcceptRoleReview(context.Background(), f.owner, f.review.RunID, f.review.ID, step.ID, raw))
	require.NoError(t, f.s.AcceptRoleReview(context.Background(), f.owner, f.review.RunID, f.review.ID, step.ID, raw))
	var source model.TeamTask
	require.NoError(t, f.s.DB.First(&source, "id = ?", f.source.ID).Error)
	require.Equal(t, "succeeded", source.State)
	var run model.TeamRun
	require.NoError(t, f.s.DB.First(&run, "id = ?", f.review.RunID).Error)
	require.NotEqual(t, "completed", run.State)
}

func TestTeamImageVerificationTypedMachinePassDoesNotCoverVisualCriterion(t *testing.T) {
	f := newImageVerificationFixtureConfigured(t, true, false, true, true)
	op := recordTypedImageVerification(t, f, "")
	facts, err := teamRoleFacts(f.s.DB, f.review, *f.bundle)
	require.NoError(t, err)
	require.Equal(t, "pass", facts[0].TestOutcome)
	require.Equal(t, []string{"accept1"}, facts[0].AcceptanceIDs)
	require.NotContains(t, facts[0].AcceptanceIDs, "visual-quality")
	raw, step := typedImageReviewDecision(t, f, op, "accept")
	err = f.s.AcceptRoleReview(context.Background(), f.owner, f.review.RunID, f.review.ID, step.ID, raw)
	requireTeamContextError(t, err, "team_role_evidence_required")
	var source model.TeamTask
	require.NoError(t, f.s.DB.First(&source, "id = ?", f.source.ID).Error)
	require.Equal(t, "handed_off", source.State)
}

func TestTeamImageVerificationTypedNegativeOutcomesCannotAccept(t *testing.T) {
	for _, reason := range []string{"rule_mismatch", "asset_missing", "source_changed"} {
		t.Run(reason, func(t *testing.T) {
			f := newImageVerificationFixtureConfigured(t, true, false, true, false)
			op := recordTypedImageVerification(t, f, reason)
			facts, err := teamRoleFacts(f.s.DB, f.review, *f.bundle)
			require.NoError(t, err)
			if reason == "rule_mismatch" {
				require.Equal(t, "fail", facts[0].TestOutcome)
				require.Equal(t, []string{"accept1"}, facts[0].AcceptanceIDs)
			} else {
				require.Empty(t, facts[0].TestOutcome)
				require.Empty(t, facts[0].AcceptanceIDs)
			}
			raw, step := typedImageReviewDecision(t, f, op, "accept")
			err = f.s.AcceptRoleReview(context.Background(), f.owner, f.review.RunID, f.review.ID, step.ID, raw)
			requireTeamContextError(t, err, "team_role_evidence_required")
		})
	}
}

func TestTeamImageVerificationTypedFailedOrUnknownCannotManufactureAcceptance(t *testing.T) {
	for _, state := range []string{"failed", "unknown"} {
		t.Run(state, func(t *testing.T) {
			f := newImageVerificationFixtureConfigured(t, true, false, true, false)
			ctx := context.Background()
			op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "typed-not-completed", teamImageVerificationTool, f.request)
			require.NoError(t, err)
			require.Error(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", f.result, state))
			result := []byte(`{"success":false,"contentItems":[{"type":"inputText","text":"{\"error_code\":\"team_image_source_changed\",\"state\":\"failed\",\"may_have_written\":false}"}]}`)
			if state == "unknown" {
				result = []byte(`{"dispatch":"may_have_started"}`)
			}
			require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", result, state))
			facts, err := teamRoleFacts(f.s.DB, f.review, *f.bundle)
			if state == "unknown" {
				requireTeamContextError(t, err, "team_operations_pending")
				require.Empty(t, facts)
			} else {
				require.NoError(t, err)
				require.Len(t, facts, 1)
				require.Empty(t, facts[0].TestOutcome)
				require.Empty(t, facts[0].AcceptanceIDs)
				require.Empty(t, facts[0].ImageVerification)
			}
			var source model.TeamTask
			require.NoError(t, f.s.DB.First(&source, "id = ?", f.source.ID).Error)
			require.Equal(t, "handed_off", source.State)
		})
	}
}

func TestTeamImageVerificationPlannerCarriesExplicitMachineRuleInstructions(t *testing.T) {
	_, _, _, attempt := plannerFixture(t)
	var request struct {
		Instructions string          `json:"instructions"`
		Input        json.RawMessage `json:"input"`
	}
	require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
	for _, required := range []string{"image_acceptance_rules", "machine_image_v1", "spec_sha256", "check_ids", "verify_image_assets", "visual", "integration", "omit"} {
		require.Contains(t, request.Instructions, required)
	}
}
