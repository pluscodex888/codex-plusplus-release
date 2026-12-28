package service

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type teamFlowResultSource struct {
	Check    model.TeamGoalPatrolCheck
	Contract teamFlowExecutionContract
	Task     model.TeamTask
	Grant    model.TeamGrant
	Step     model.TeamModelStep
	Bundle   TeamRoleBundle
	Report   model.TeamGoalPatrolReport
}

// A flow marker only selects strict validation; it never bypasses that validation.
func (s TeamRunService) trySubmitTeamFlowResult(ctx context.Context, owner TeamOwner, run model.TeamRun, request TeamRoleSubmitRequest, result dto.TeamRoleResult) (*model.TeamHandoffCandidate, bool, error) {
	var grant model.TeamGrant
	err := s.DB.WithContext(ctx).Select("id,flow_check_id").Where("id = ? AND run_id = ? AND task_id = ?", request.GrantID, run.ID, result.TaskID).First(&grant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && grant.FlowCheckID == "" {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	digest, err := TeamJSONDigest(request.Result)
	if err != nil {
		return nil, true, err
	}
	err = teamLifecycleTransaction(ctx, s.DB, run.ID, func(tx *gorm.DB) error {
		current, e := lockTeamExecutionRun(tx, run.OwnerKey, run.ID)
		if e != nil {
			return e
		}
		source, e := readTeamFlowResultSource(tx, *current, owner, grant.FlowCheckID, request.ClientInstanceID)
		if e != nil {
			return e
		}
		hash := TeamBytesDigest([]byte(request.GrantToken))
		if source.Grant.ID != request.GrantID || source.Step.ID != request.ModelStepID || subtle.ConstantTimeCompare([]byte(hash), []byte(source.Grant.TokenHash)) != 1 {
			return teamFlowExecutionError("result_identity_conflict")
		}
		if e = validateTeamFlowRoleResult(source, result, request.Result); e != nil {
			return e
		}
		var prior model.TeamRoleSubmission
		e = tx.Where("task_id = ? AND run_id = ?", source.Task.ID, run.ID).First(&prior).Error
		if e == nil {
			if prior.ID != source.Check.ResultSubmissionID || prior.ModelStepID != source.Step.ID || prior.ResultDigest != digest || TeamBytesDigest([]byte(prior.ResultJSON)) != TeamBytesDigest(request.Result) {
				return teamFlowExecutionError("result_conflict")
			}
			return nil
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		now := time.Now().Unix()
		validation, _ := common.Marshal(map[string]any{"schema": "team-flow-result-validation/v1", "check_id": source.Check.ID, "kind": source.Check.Kind, "response_digest": source.Step.ResponseDigest, "result_digest": digest, "business_work_resolved": false})
		submission := model.TeamRoleSubmission{ID: common.GetUUID(), RunID: run.ID, TaskID: source.Task.ID, BundleID: source.Check.ExecutionBundleID, ModelStepID: source.Step.ID, ResultDigest: digest, ResultJSON: model.TeamDocument(request.Result), ValidationJSON: model.TeamDocument(validation), State: "flow_validated", CreatedAt: now, UpdatedAt: now}
		if e = tx.Create(&submission).Error; e != nil {
			return e
		}
		if e = recordTeamTaskReviewFlowResult(tx, source, result, submission, now); e != nil {
			return e
		}
		return tx.Model(&model.TeamGoalPatrolCheck{}).Where("id = ? AND result_submission_id = ?", source.Check.ID, "").Updates(map[string]any{"result_submission_id": submission.ID, "result_json": submission.ResultJSON, "result_digest": digest, "result_validated_at": now, "state": "awaiting_document_commit", "reason_code": "result_validated", "revision": gorm.Expr("revision + 1")}).Error
	})
	if err != nil {
		return nil, true, err
	}
	// Document CAS is a separate bounded operation. A conflict never rolls back
	// the immutable result or causes another model invocation.
	candidate, err := s.prepareTeamFlowHandoff(ctx, owner, run.ID, grant.FlowCheckID, request.ClientInstanceID)
	return candidate, true, err
}

func readTeamFlowResultSource(tx *gorm.DB, run model.TeamRun, owner TeamOwner, checkID, clientID string) (*teamFlowResultSource, error) {
	source := &teamFlowResultSource{}
	denied := teamFlowExecutionError("result_identity_conflict")
	if run.OwnerKey != teamScopeKey(owner.UserID, owner.AnswerUserID) || run.UserID != owner.UserID || run.AnswerUserID != owner.AnswerUserID {
		return nil, denied
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ? AND canonical_root_id = ?", checkID, run.OwnerKey, owner.UserID, owner.AnswerUserID, run.ID).First(&source.Check).Error; err != nil {
		return nil, err
	}
	c := source.Check
	if c.ExecutionSchema != teamFlowExecutionSchema || c.ExecutionClientID != clientID || run.ClientInstanceID != clientID || c.ProjectID != run.ProjectID || c.SessionID != run.SessionID || c.WorkspaceEpoch != run.WorkspaceEpoch || TeamBytesDigest([]byte(c.ExecutionContractJSON)) != c.ExecutionContractDigest || common.DecodeJsonStrict([]byte(c.ExecutionContractJSON), &source.Contract) != nil {
		return nil, denied
	}
	contract := source.Contract
	if contract.Schema != teamFlowExecutionSchema || contract.CheckID != c.ID || contract.Kind != c.Kind || contract.ReportID != c.ReportID || contract.AttemptID != c.AttemptID || contract.WorkspaceID != run.WorkspaceID || contract.TaskID != c.OriginalTaskID || contract.BundleDigest != c.ExecutionBundleDigest || contract.InputSnapshotID != c.InputSnapshotID || contract.InputDigest != c.FrozenInputDigest || contract.CoverageDigest != c.CoverageDigest || contract.MaxModelSteps != 1 || len(contract.AllowedTools)+len(contract.WritePaths)+len(contract.Dependencies) != 0 {
		return nil, denied
	}
	var receipt model.TeamContextReceipt
	if err := tx.Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ? AND binding_id = ? AND session_id = ? AND workspace_epoch = ?", c.InputSnapshotID, run.OwnerKey, owner.UserID, owner.AnswerUserID, run.BindingID, c.SessionID, c.WorkspaceEpoch).First(&receipt).Error; err != nil {
		return nil, err
	}
	if verifyTeamContextMirror(receipt) != nil {
		return nil, denied
	}
	if err := tx.Where("id = ? AND run_id = ?", c.OriginalTaskID, run.ID).First(&source.Task).Error; err != nil {
		return nil, err
	}
	task := source.Task
	if task.Version != contract.TaskRevision || task.PlanVersion != c.RunVersion || task.WorkerEpoch != c.WorkerEpoch || task.RoleKey != contract.RoleKey || task.Model != contract.Model || task.ReasoningEffort != contract.ReasoningEffort || TeamBytesDigest([]byte(task.Specification)) != contract.TaskSpecDigest || task.MaxModelSteps != 1 || task.StartedModelSteps != 1 {
		return nil, denied
	}
	if c.Kind == TeamAssistantFlowCheck {
		if task.RoleKey != model.TeamRoleAssistant || task.Purpose != teamFlowAssistantPurpose {
			return nil, denied
		}
	} else if c.Kind == TeamExpertFlowCheck {
		if task.RoleKey != model.TeamRoleTechnicalExpert || task.Purpose != teamGoalPatrolTask {
			return nil, denied
		}
	} else {
		return nil, denied
	}
	if err := tx.Where("id = ? AND flow_check_id = ? AND run_id = ? AND task_id = ? AND dispatch_id = ? AND run_version = ? AND worker_epoch = ?", c.OriginalGrantID, c.ID, run.ID, task.ID, c.OriginalDispatchID, c.RunVersion, c.WorkerEpoch).First(&source.Grant).Error; err != nil {
		return nil, err
	}
	if err := tx.Where("id = ? AND flow_check_id = ? AND run_id = ? AND task_id = ? AND grant_id = ? AND idempotency_key = ?", c.OriginalModelStepID, c.ID, run.ID, task.ID, source.Grant.ID, c.ExecutionStepKey).First(&source.Step).Error; err != nil {
		return nil, err
	}
	step := source.Step
	if step.State != "completed" && step.State != "discarded" || step.BillingConfirmed == nil || !*step.BillingConfirmed || c.TerminalEvidenceState != "complete_original_scope" || c.TerminalEvidenceDigest != step.ResponseDigest || c.OriginalResultDigest != step.ResponseDigest || !teamSHA256Digest(step.ResponseDigest) {
		return nil, teamFlowExecutionError("complete_terminal_required")
	}
	digest, e := TeamJSONDigest([]byte(step.ResponseJSON))
	if e != nil || digest != step.ResponseDigest {
		return nil, denied
	}
	var attempt model.TeamRoleRelayAttempt
	if err := tx.Where("id = ? AND run_id = ?", step.ID, run.ID).First(&attempt).Error; err != nil {
		return nil, err
	}
	if attempt.ClaimID == "" || !teamSHA256Digest(attempt.WireDigest) || attempt.WireProtocol == "" {
		return nil, denied
	}
	var record model.TeamRoleBundleRecord
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ? AND digest = ? AND run_version = ? AND worker_epoch = ?", c.ExecutionBundleID, run.ID, task.ID, c.ExecutionBundleDigest, c.RunVersion, c.WorkerEpoch).First(&record).Error; err != nil {
		return nil, err
	}
	bundle, e := decodeTeamRoleBundle(record)
	if e != nil {
		return nil, e
	}
	source.Bundle = *bundle
	if bundle.InputSnapshotID != c.InputSnapshotID || bundle.WorkspaceEpoch != c.WorkspaceEpoch || bundle.RoleSnapshot.EffectiveModel != task.Model || bundle.RoleSnapshot.ReasoningEffort != task.ReasoningEffort || len(bundle.AllowedTools)+len(bundle.WritePaths) != 0 {
		return nil, denied
	}
	var root model.TeamGoalPatrolReport
	if err := tx.Where("id = ? AND owner_key = ? AND run_id = ? AND project_id = ?", c.ReportID, run.OwnerKey, run.ID, run.ProjectID).First(&root).Error; err != nil {
		return nil, err
	}
	// Resolve the immutable original attempt, never the report's current pointer.
	root.ActiveAttemptID = c.AttemptID
	report, e := effectiveTeamPatrolReport(tx, root)
	if e != nil {
		return nil, e
	}
	source.Report = report
	if report.ExpertInputDigest != c.FrozenInputDigest || TeamBytesDigest([]byte(report.ExpertInputJSON)) != c.FrozenInputDigest || report.ExpertCoverageDigest != c.CoverageDigest || report.InputSnapshotID != c.InputSnapshotID {
		return nil, denied
	}
	return source, nil
}

func validateTeamFlowRoleResult(source *teamFlowResultSource, result dto.TeamRoleResult, raw []byte) error {
	denied := teamFlowExecutionError("result_invalid")
	c, task := source.Check, source.Task
	if result.SchemaVersion != 1 || result.TaskID != task.ID || result.RoleKey != task.RoleKey || result.ContractVersion != source.Bundle.Contract.ContractVersion || result.InputSnapshotID != c.InputSnapshotID || result.ActivityKind != "discovery" || result.Outcome != "delivered" || result.NextRecipient != model.TeamRoleAssistant || strings.TrimSpace(result.Summary) == "" || len(result.Summary) > 8192 || len(result.Deliverables)+len(result.TestResults)+len(result.Gaps)+len(result.RemainingWork) != 0 || result.DecompositionBaseline != nil || len(result.Decisions) != 1 {
		return denied
	}
	proof := source.Step
	proof.State = "completed" // Only after trusted terminal disposition was independently checked.
	if !teamStepContainsJSON(proof, raw) {
		return teamFlowExecutionError("complete_terminal_required")
	}
	refs := map[string]bool{}
	for _, input := range source.Bundle.Inputs {
		if input.State == "loaded" && input.Digest == TeamBytesDigest([]byte(input.Body)) {
			refs[input.Source] = true
		}
	}
	if len(result.Evidence) == 0 || len(result.Evidence) > 128 {
		return denied
	}
	for _, e := range result.Evidence {
		if !refs[e.ActualResultRef] || e.Version != c.FrozenInputDigest {
			return denied
		}
	}
	if c.Kind == TeamExpertFlowCheck {
		evaluation, e := decodeTeamPatrolRoleEvaluation(task, result)
		if e != nil {
			return e
		}
		if evaluation.ReportID != c.ReportID || evaluation.InputDigest != c.FrozenInputDigest {
			return denied
		}
		for _, ref := range evaluation.EvidenceRefs {
			if !refs[ref] {
				return denied
			}
		}
		var input teamPatrolCompleteInput
		if common.DecodeJsonStrict([]byte(source.Report.ExpertInputJSON), &input) != nil {
			return denied
		}
		if e = validateTeamPatrolCoverageRecord(source.Report, input); e != nil {
			return e
		}
		if e = validateTeamPatrolRequirementReviews(input, evaluation.Schema, evaluation.RequirementsDigest, evaluation.RequirementReviews, evaluation.Quality); e != nil {
			return e
		}
		if input.LoopReview != nil && input.LoopReview.Omitted > 0 && evaluation.Quality == "good" {
			return denied
		}
		if e = validateTeamTaskResultReviewDecisions(input, evaluation.TaskResultReviews); e != nil {
			return e
		}
		if e = validateTeamLoopExpertFollowups(input, evaluation.LoopFollowupReviews, evaluation.Quality); e != nil {
			return e
		}
		return validateTeamLoopPatrolResults(input, evaluation.LoopReviews, nil, true)
	}
	var evaluation teamAssistantTaskReviewEvaluation
	if common.DecodeJsonStrict([]byte(result.Decisions[0]), &evaluation) != nil || evaluation.Schema != "team-assistant-flow-evaluation/v1" || evaluation.CheckID != c.ID || evaluation.ReportID != c.ReportID || evaluation.InputDigest != c.FrozenInputDigest || evaluation.Quality != "good" && evaluation.Quality != "needs_attention" && evaluation.Quality != "blocked" || len(evaluation.EvidenceRefs) == 0 || len(evaluation.EvidenceRefs) > 128 || len(evaluation.Findings) > 128 || evaluation.Quality != "good" && len(evaluation.Findings) == 0 {
		return denied
	}
	var input teamPatrolCompleteInput
	if common.DecodeJsonStrict([]byte(source.Report.ExpertInputJSON), &input) != nil || validateTeamPatrolProgress(input) != nil || input.ProgressSnapshot != nil && input.ProgressSnapshot.Coverage != "complete" && evaluation.Quality == "good" {
		return denied
	}
	for _, ref := range evaluation.EvidenceRefs {
		if !refs[ref] {
			return denied
		}
	}
	for _, finding := range evaluation.Findings {
		if !refs[finding.FactRef] || finding.Status != "unresolved" && finding.Status != "unknown" && finding.Status != "observed" || finding.Owner != model.TeamRoleAssistant || strings.TrimSpace(finding.NextAction) == "" || strings.TrimSpace(finding.ResumeCondition) == "" || len(finding.NextAction) > 8192 || len(finding.ResumeCondition) > 8192 {
			return denied
		}
	}
	if input.LoopReview != nil && input.LoopReview.Omitted > 0 && evaluation.Quality == "good" {
		return denied
	}
	if err := validateTeamTaskResultDispositions(input, evaluation.TaskResultDispositions); err != nil {
		return err
	}
	if err := validateTeamLoopPatrolResults(input, nil, evaluation.LoopDispositions, false); err != nil {
		return err
	}
	return validateTeamLoopFollowups(input, evaluation.LoopFollowups)
}

func teamFlowAuditBody(source *teamFlowResultSource, submission model.TeamRoleSubmission) (json.RawMessage, error) {
	return common.Marshal(map[string]any{"schema": "team-flow-audit/v1", "check_id": source.Check.ID, "kind": source.Check.Kind, "report_id": source.Check.ReportID, "attempt_id": source.Check.AttemptID, "original_run_version": source.Check.RunVersion, "original_worker_epoch": source.Check.WorkerEpoch, "input_snapshot_id": source.Check.InputSnapshotID, "input_digest": source.Check.FrozenInputDigest, "model_step_id": source.Step.ID, "response_digest": source.Step.ResponseDigest, "role_result_digest": submission.ResultDigest, "role_result": json.RawMessage(submission.ResultJSON), "business_work_resolved": false})
}
