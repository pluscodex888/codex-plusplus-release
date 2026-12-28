package service

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// This sub-contract lives in the existing role-result/v1 decisions field.
// Other roles continue to use their original decisions unchanged.
type teamPatrolRoleEvaluation struct {
	LoopFollowupReviews []teamLoopExpertFollowup          `json:"loop_followup_reviews,omitempty"`
	LoopReviews         []teamLoopExpertDecision          `json:"loop_reviews,omitempty"`
	TaskResultReviews   []teamTaskResultReviewDecision    `json:"task_result_reviews,omitempty"`
	Schema              string                            `json:"schema"`
	ReportID            string                            `json:"report_id"`
	InputDigest         string                            `json:"input_digest"`
	Quality             string                            `json:"quality"`
	Findings            []string                          `json:"findings"`
	NextActions         []string                          `json:"next_actions"`
	EvidenceRefs        []string                          `json:"evidence_refs"`
	RequirementsDigest  string                            `json:"requirements_digest,omitempty"`
	RequirementReviews  []dto.TeamPatrolRequirementReview `json:"requirement_reviews,omitempty"`
}

type teamPatrolHandoffAudit struct {
	Evaluation     teamPatrolRoleEvaluation `json:"evaluation"`
	Summary        string                   `json:"summary"`
	TaskID         string                   `json:"task_id"`
	Model          string                   `json:"model"`
	ModelStepID    string                   `json:"model_step_id"`
	ResponseDigest string                   `json:"response_digest"`
	ResultDigest   string                   `json:"role_result_digest"`
}

func decodeTeamPatrolRoleEvaluation(task model.TeamTask, result dto.TeamRoleResult) (teamPatrolRoleEvaluation, error) {
	var evaluation teamPatrolRoleEvaluation
	invalid := teamProtocolError("team_patrol_result_invalid", 422, "patrol requires a complete typed evaluation for the frozen input")
	if task.Purpose != teamGoalPatrolTask || task.RoleKey != model.TeamRoleTechnicalExpert || result.RoleKey != task.RoleKey || result.TaskID != task.ID || result.Outcome != "delivered" || result.NextRecipient != model.TeamRoleAssistant || len(result.Decisions) != 1 || len(result.Deliverables) != 0 || result.DecompositionBaseline != nil || strings.TrimSpace(result.Summary) == "" || len(result.Summary) > 8192 {
		return evaluation, invalid
	}
	raw := []byte(result.Decisions[0])
	if len(raw) > dto.TeamContextByteBudget || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.DecodeJsonStrict(raw, &evaluation) != nil || evaluation.Schema != "team-goal-patrol-evaluation/v1" && evaluation.Schema != teamPatrolEvaluationV2 || !validTeamIdentifier(evaluation.ReportID) || !teamSHA256Digest(evaluation.InputDigest) || evaluation.Quality != "good" && evaluation.Quality != "needs_attention" && evaluation.Quality != "blocked" || len(evaluation.EvidenceRefs) == 0 || evaluation.Quality != "good" && len(evaluation.NextActions) == 0 {
		return evaluation, invalid
	}
	for _, values := range [][]string{evaluation.Findings, evaluation.NextActions, evaluation.EvidenceRefs} {
		if len(values) > 128 {
			return evaluation, invalid
		}
		for _, value := range values {
			if strings.TrimSpace(value) == "" || len(value) > 8192 {
				return evaluation, invalid
			}
		}
	}
	return evaluation, nil
}

func makeTeamPatrolHandoffAudit(task model.TeamTask, step model.TeamModelStep, result dto.TeamRoleResult, digest string) (*teamPatrolHandoffAudit, error) {
	if task.Purpose != teamGoalPatrolTask {
		return nil, nil
	}
	evaluation, err := decodeTeamPatrolRoleEvaluation(task, result)
	if err != nil {
		return nil, err
	}
	return &teamPatrolHandoffAudit{Evaluation: evaluation, Summary: result.Summary, TaskID: task.ID, Model: task.Model, ModelStepID: step.ID, ResponseDigest: step.ResponseDigest, ResultDigest: digest}, nil
}

// Called within the role submission transaction, before its HANDOFF candidate
// is committed. The complete outer model result is verified, not its derived
// legacy view. Any failure rolls back report, candidate, submission and events.
func commitTeamPatrolRoleResultTx(tx *gorm.DB, run *model.TeamRun, task model.TeamTask, request TeamRoleSubmitRequest, result dto.TeamRoleResult) error {
	if task.Purpose != teamGoalPatrolTask {
		return nil
	}
	evaluation, err := decodeTeamPatrolRoleEvaluation(task, result)
	if err != nil {
		return err
	}
	conflict := teamProtocolError("team_patrol_result_conflict", 409, "patrol result does not match its server-bound input")
	var report model.TeamGoalPatrolReport
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND run_id = ?", evaluation.ReportID, run.OwnerKey, run.ID).First(&report).Error; err != nil {
		return conflict
	}
	report, err = effectiveTeamPatrolReport(tx, report)
	if err != nil || report.ExpertTaskID != task.ID {
		return conflict
	}
	if report.ExpertState != "pending" || report.ExpertInputDigest == "" || report.ExpertInputDigest != evaluation.InputDigest || TeamBytesDigest([]byte(report.ExpertInputJSON)) != report.ExpertInputDigest {
		return conflict
	}
	var frozen teamPatrolCompleteInput
	if common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &frozen) != nil {
		return conflict
	}
	if err := validateTeamPatrolCoverageRecord(report, frozen); err != nil {
		return err
	}
	if err := validateTeamPatrolRequirementReviews(frozen, evaluation.Schema, evaluation.RequirementsDigest, evaluation.RequirementReviews, evaluation.Quality); err != nil {
		return err
	}
	if frozen.LoopReview != nil && frozen.LoopReview.Omitted > 0 && evaluation.Quality == "good" {
		return conflict
	}
	if err := validateTeamLoopExpertFollowups(frozen, evaluation.LoopFollowupReviews, evaluation.Quality); err != nil {
		return err
	}
	bound, bundle, row, err := readTeamPatrolAssignment(tx, *run, report, task.ID)
	if err != nil {
		return err
	}
	if row.ID != report.ExpertBundleID || row.Digest != report.ExpertBundleDigest || bound.Model != report.ExpertModel {
		return conflict
	}
	// Citations identify actual frozen bundle inputs, never arbitrary paths
	// or an invented tool execution. Fine-grained details remain in findings.
	refs := map[string]bool{}
	for _, input := range bundle.Inputs {
		if input.State == "loaded" && input.Source != "" && input.Digest == TeamBytesDigest([]byte(input.Body)) {
			refs[input.Source] = true
		}
	}
	for _, ref := range evaluation.EvidenceRefs {
		if !refs[ref] {
			return conflict
		}
	}
	step, err := readTeamPatrolCompletedStep(tx, *run, task, bundle, request.Result)
	if err != nil {
		return err
	}
	if step.ID != request.ModelStepID || step.GrantID != request.GrantID {
		return conflict
	}
	resultDigest, digestErr := TeamJSONDigest(request.Result)
	if digestErr != nil {
		return digestErr
	}
	if err = recordTeamTaskResultReviewDecisions(tx, *run, report, task.ID, step.ID, resultDigest, evaluation.TaskResultReviews, time.Now().Unix()); err != nil {
		return err
	}
	if err = recordTeamLoopPatrolResults(tx, *run, report, "role-result:"+step.ID+":"+resultDigest, evaluation.LoopReviews, nil, true, time.Now().Unix()); err != nil {
		return err
	}
	mapped := TeamGoalPatrolExpertResult{RunID: run.ID, ReportID: report.ID, Model: task.Model, Quality: evaluation.Quality, Summary: result.Summary, Findings: evaluation.Findings, NextActions: evaluation.NextActions, EvidenceRefs: evaluation.EvidenceRefs, LoopFollowupReviews: evaluation.LoopFollowupReviews}
	if evaluation.Schema == teamPatrolEvaluationV2 {
		mapped.EvaluationSchema, mapped.RequirementsDigest, mapped.RequirementReviews = evaluation.Schema, evaluation.RequirementsDigest, evaluation.RequirementReviews
	}
	body, err := common.Marshal(mapped)
	if err != nil {
		return err
	}
	digest, err := TeamJSONDigest(body)
	if err != nil {
		return err
	}
	var audit map[string]json.RawMessage
	if common.Unmarshal([]byte(report.ObjectiveAuditJSON), &audit) != nil || audit == nil {
		return conflict
	}
	audit["expert_result"] = body
	audit["expert_result_digest"], _ = common.Marshal(digest)
	audit["expert_model"], _ = common.Marshal(task.Model)
	audit["expert_state"], _ = common.Marshal("completed")
	auditBody, err := common.Marshal(audit)
	if err != nil {
		return err
	}
	report.ExpertState, report.Quality = "completed", evaluation.Quality
	report.ExpertModelStepID, report.ExpertResponseDigest = step.ID, step.ResponseDigest
	report.ExpertResultJSON, report.ExpertResultDigest = model.TeamDocument(body), digest
	report.ObjectiveAuditJSON, report.UpdatedAt = model.TeamDocument(auditBody), time.Now().Unix()
	if err := updateTeamPatrolExecution(tx, report, map[string]any{"expert_state": report.ExpertState, "quality": report.Quality, "expert_model_step_id": report.ExpertModelStepID, "expert_response_digest": report.ExpertResponseDigest, "expert_result_json": report.ExpertResultJSON, "expert_result_digest": report.ExpertResultDigest, "objective_audit_json": report.ObjectiveAuditJSON, "updated_at": report.UpdatedAt}); err != nil {
		return err
	}
	if evaluation.Quality != "good" {
		gap := TeamRegisteredGap{GapKey: "patrol-result:" + report.ID, Kind: "goal_patrol_finding", MissingItem: result.Summary, Impact: "expert evaluation requires assistant follow-up", ResolutionOwner: model.TeamRoleAssistant, Coordinator: model.TeamRoleAssistant, NextAction: strings.Join(evaluation.NextActions, "\n"), ResumeCondition: "assistant has resolved the recorded evaluation findings with evidence", State: "open", Evidence: evaluation.EvidenceRefs}
		if err := registerTeamGap(tx, *run, task, gap, time.Now().Unix()); err != nil {
			return err
		}
	}
	for _, review := range evaluation.RequirementReviews {
		if review.AssistantJudgment == "correct" && review.Resolution != "failed" && review.Resolution != "unknown" {
			continue
		}
		gap := TeamRegisteredGap{GapKey: "patrol-item:" + report.ID + ":" + TeamBytesDigest([]byte(review.RequirementID))[:16], Kind: "goal_patrol_requirement", MissingItem: review.RequirementID + ": " + review.Reason, Impact: "expert found an unresolved user requirement handling problem", ResolutionOwner: model.TeamRoleAssistant, Coordinator: model.TeamRoleAssistant, NextAction: review.CorrectionAction, ResumeCondition: "the assistant records the correction and the next patrol verifies this requirement with actual evidence", State: "open", Evidence: append([]string{"goal-patrol:" + report.ID}, review.EvidenceRefs...)}
		if err := registerTeamGap(tx, *run, task, gap, time.Now().Unix()); err != nil {
			return err
		}
	}
	return appendTeamRunEvent(tx, run, "goal.patrol_expert_result", map[string]any{"report_id": report.ID, "quality": report.Quality, "model_step_id": step.ID, "response_digest": step.ResponseDigest, "result_digest": digest, "objective_audit_ref": "goal-patrol:" + report.ID, "local_document_committed": false})
}

// An ACK acknowledges an evaluation document, not implementation quality or
// project completion. It does not need a second model to review the patrol.
func acceptTeamPatrolDocumentTx(tx *gorm.DB, run model.TeamRun, task model.TeamTask, candidate model.TeamHandoffCandidate, receiptID string) error {
	conflict := teamProtocolError("team_patrol_result_conflict", 409, "patrol document does not match its verified evaluation")
	report, err := readTeamPatrolReportForTask(tx, run, task.ID)
	if err != nil || report.ExpertTaskID != task.ID {
		return conflict
	}
	var submission model.TeamRoleSubmission
	if err := tx.Where("candidate_id = ? AND task_id = ? AND run_id = ?", candidate.ID, task.ID, run.ID).First(&submission).Error; err != nil {
		return conflict
	}
	var document struct {
		Audits map[string]teamPatrolHandoffAudit `json:"goal_patrol_audits"`
	}
	if report.ExpertState != "completed" || report.ExpertModelStepID != submission.ModelStepID || common.Unmarshal([]byte(candidate.Content), &document) != nil {
		return conflict
	}
	audit, exists := document.Audits[report.ID]
	if !exists || audit.Evaluation.Schema != "team-goal-patrol-evaluation/v1" && audit.Evaluation.Schema != teamPatrolEvaluationV2 || audit.Evaluation.ReportID != report.ID || audit.TaskID != task.ID || audit.Model != task.Model || audit.ModelStepID != report.ExpertModelStepID || audit.ResponseDigest != report.ExpertResponseDigest || audit.ResultDigest != submission.ResultDigest || audit.Evaluation.InputDigest != report.ExpertInputDigest {
		return conflict
	}
	var frozen teamPatrolCompleteInput
	if common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &frozen) != nil {
		return conflict
	}
	if err := validateTeamPatrolCoverageRecord(report, frozen); err != nil {
		return err
	}
	if err := validateTeamPatrolRequirementReviews(frozen, audit.Evaluation.Schema, audit.Evaluation.RequirementsDigest, audit.Evaluation.RequirementReviews, audit.Evaluation.Quality); err != nil {
		return err
	}
	mapped := TeamGoalPatrolExpertResult{RunID: run.ID, ReportID: report.ID, Model: audit.Model, Quality: audit.Evaluation.Quality, Summary: audit.Summary, Findings: audit.Evaluation.Findings, NextActions: audit.Evaluation.NextActions, EvidenceRefs: audit.Evaluation.EvidenceRefs}
	if audit.Evaluation.Schema == teamPatrolEvaluationV2 {
		mapped.EvaluationSchema, mapped.RequirementsDigest, mapped.RequirementReviews = audit.Evaluation.Schema, audit.Evaluation.RequirementsDigest, audit.Evaluation.RequirementReviews
	}
	body, err := common.Marshal(mapped)
	if err != nil {
		return err
	}
	digest, err := TeamJSONDigest(body)
	stored, storedErr := TeamJSONDigest([]byte(report.ExpertResultJSON))
	if err != nil || storedErr != nil || digest != report.ExpertResultDigest || stored != digest {
		return conflict
	}
	return updateTeamPatrolExecution(tx, report, map[string]any{"goal_commit_id": candidate.CommitID, "goal_receipt_id": receiptID, "updated_at": time.Now().Unix()})
}
