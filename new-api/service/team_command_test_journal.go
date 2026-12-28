package service

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const TeamCommandTestTool = "command_test_v1"

// Historical receipts are immutable complete mirrors. Equality of an input SHA
// or owner key alone cannot authenticate a different session/workspace mirror.
func readTeamCommandTestContext(tx *gorm.DB, run model.TeamRun, receiptID string) (*model.TeamContextReceipt, *dto.TeamContextEnvelope, error) {
	var receipt model.TeamContextReceipt
	if err := tx.Where("id = ? AND owner_key = ?", receiptID, run.OwnerKey).First(&receipt).Error; err != nil {
		return nil, nil, err
	}
	var envelope dto.TeamContextEnvelope
	if verifyTeamContextMirror(receipt) != nil || receipt.UserID != run.UserID || receipt.AnswerUserID != run.AnswerUserID ||
		receipt.TeamID != run.TeamID || receipt.ProjectID != run.ProjectID || receipt.BindingID != run.BindingID || receipt.SessionID != run.SessionID || receipt.WorkspaceEpoch != run.WorkspaceEpoch ||
		common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) != nil || envelope.ProjectID != run.ProjectID || envelope.TeamID != strconv.FormatInt(run.TeamID, 10) ||
		envelope.SessionID != run.SessionID || envelope.ClientInstanceID != run.ClientInstanceID || envelope.WorkspaceID != run.WorkspaceID || envelope.WorkspaceEpoch != run.WorkspaceEpoch {
		return nil, nil, teamCommandTestInvalid()
	}
	return &receipt, &envelope, nil
}

// Historical result collection only. New execution remains unavailable until
// the fixed runtime, admission policy and native launch journal are connected.
// An old operation never gains a renewed deadline or a second execution claim.
func readTeamCommandTestOperation(tx *gorm.DB, op model.TeamToolOperation) (*dto.TeamCommandTestBinding, error) {
	if op.ToolName != TeamCommandTestTool || op.RequestJSON == nil || op.VerificationBindingJSON == nil || op.VisualBindingDigest != "" ||
		!teamSHA256Digest(op.VerificationBindingDigest) || TeamBytesDigest([]byte(*op.VerificationBindingJSON)) != op.VerificationBindingDigest {
		return nil, teamCommandTestInvalid()
	}
	b, spec, err := ParseTeamCommandTestBinding([]byte(*op.VerificationBindingJSON))
	if err != nil {
		return nil, err
	}
	args, err := ParseTeamCommandTestArgs([]byte(*op.RequestJSON))
	if err != nil {
		return nil, err
	}
	digest, err := TeamJSONDigest([]byte(*op.RequestJSON))
	if err != nil || digest != op.RequestDigest || args.PolicyDigest != b.PolicyDigest || args.SpecPath != b.Spec.Path || args.SpecSHA256 != b.Spec.SHA256 || args.SubmissionID != b.Source.SubmissionID ||
		b.OperationID != op.ID || b.OperationKey != op.OperationKey || b.RunID != op.RunID || b.TaskID != op.TaskID || b.GrantID != op.GrantID || b.AdmittedAtMS/1000 != op.CreatedAt {
		return nil, teamCommandTestInvalid()
	}
	var run model.TeamRun
	var task model.TeamTask
	var grant model.TeamGrant
	var row model.TeamRoleBundleRecord
	for _, read := range []func() error{
		func() error { return tx.Where("id = ?", op.RunID).First(&run).Error },
		func() error { return tx.Where("id = ? AND run_id = ?", op.TaskID, op.RunID).First(&task).Error },
		func() error {
			return tx.Where("id = ? AND run_id = ? AND task_id = ?", op.GrantID, op.RunID, op.TaskID).First(&grant).Error
		},
		func() error { return tx.Where("run_id = ? AND task_id = ?", op.RunID, op.TaskID).First(&row).Error },
	} {
		if err = read(); err != nil {
			return nil, err
		}
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil {
		return nil, err
	}
	if run.OwnerKey != b.OwnerKey || run.ProjectID != b.ProjectID || run.ClientInstanceID != b.ClientInstanceID || run.WorkspaceID != b.WorkspaceID || run.WorkspaceEpoch != b.WorkspaceEpoch ||
		task.RoleKey != b.ReviewerRoleKey || task.PlanVersion != b.PlanVersion || task.WorkerEpoch != b.WorkerEpoch || grant.RunVersion != b.PlanVersion || grant.WorkerEpoch != b.WorkerEpoch ||
		row.RunVersion != b.PlanVersion || row.WorkerEpoch != b.WorkerEpoch || bundle.Digest != b.BundleDigest || bundle.InputSnapshotID != b.InputSnapshotID || bundle.Deadline*1000 != b.TaskDeadlineMS ||
		bundle.ProjectID != b.ProjectID || bundle.WorkspaceEpoch != b.WorkspaceEpoch || !teamStringContains(bundle.AllowedTools, TeamCommandTestTool) {
		return nil, teamCommandTestInvalid()
	}
	// Revalidate the independent specification against the original receipt and
	// accepted task binding, not a later project snapshot or the model request.
	plan, err := teamTaskFileTaskAuthority(tx, run, task, *bundle)
	if err != nil {
		return nil, err
	}
	if plan.RoleKey != task.RoleKey || bundle.RoleSnapshot.RoleKey != task.RoleKey || !sameTeamImageCheckSet(bundle.AllowedTools, plan.AllowedTools) ||
		!teamStringContains(plan.AllowedTools, TeamCommandTestTool) || !teamStringContains(plan.InputRefs, b.Spec.InputRef) || b.Spec.ContextReceiptID != b.InputSnapshotID {
		return nil, teamCommandTestInvalid()
	}
	bound := false
	for _, item := range plan.InputBindings {
		if item.Key == b.Spec.InputKey && item.Ref == b.Spec.InputRef {
			bound = true
		}
	}
	if !bound {
		return nil, teamCommandTestInvalid()
	}
	receipt, envelope, err := readTeamCommandTestContext(tx, run, b.Spec.ContextReceiptID)
	if err != nil {
		return nil, err
	}
	if receipt.Digest != bundle.InputDigest {
		return nil, teamCommandTestInvalid()
	}
	found := 0
	for _, file := range append(append([]dto.TeamContextFile{}, envelope.Constraints...), envelope.FileContext...) {
		if file.Path == b.Spec.Path {
			found++
			if file.State != "loaded" || file.Digest != b.Spec.SHA256 || file.Body != b.Spec.Body {
				return nil, teamCommandTestInvalid()
			}
		}
	}
	if found != 1 {
		return nil, teamCommandTestInvalid()
	}
	found = 0
	for _, input := range bundle.Inputs {
		if input.Key == b.Spec.InputKey && input.Source == b.Spec.InputRef {
			found++
			if input.State != "loaded" || input.Version != receipt.Digest || input.Digest != b.Spec.SHA256 || input.Body != b.Spec.Body {
				return nil, teamCommandTestInvalid()
			}
		}
	}
	if found != 1 {
		return nil, teamCommandTestInvalid()
	}
	var source model.TeamTask
	var submitted model.TeamRoleSubmission
	var candidate model.TeamHandoffCandidate
	if err = tx.Where("id = ? AND run_id = ?", b.Source.TaskID, run.ID).First(&source).Error; err != nil {
		return nil, err
	}
	if source.RoleKey != b.Source.RoleKey || source.AcceptanceOwner != task.RoleKey {
		return nil, teamCommandTestInvalid()
	}
	var edges int64
	if err = tx.Model(&model.TeamTaskDependency{}).Where("run_id = ? AND task_id = ? AND depends_on_id = ?", run.ID, task.ID, source.ID).Count(&edges).Error; err != nil {
		return nil, err
	}
	if edges != 1 {
		return nil, teamCommandTestInvalid()
	}
	if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", b.Source.SubmissionID, run.ID, source.ID).First(&submitted).Error; err != nil {
		return nil, err
	}
	digest, err = TeamJSONDigest([]byte(submitted.ResultJSON))
	if err != nil || submitted.State != "locally_committed" && submitted.State != "accepted" || digest != submitted.ResultDigest || digest != b.Source.ResultDigest || digest != source.ResultDigest {
		return nil, teamCommandTestInvalid()
	}
	if err = tx.Where("id = ? AND run_id = ? AND task_id = ? AND kind = ? AND state = ?", submitted.CandidateID, run.ID, source.ID, "role_result", "accepted").First(&candidate).Error; err != nil {
		return nil, err
	}
	if candidate.CommittedReceiptID != b.Source.ReceiptID {
		return nil, teamCommandTestInvalid()
	}
	_, committedEnvelope, err := readTeamCommandTestContext(tx, run, b.Source.ReceiptID)
	if err != nil {
		return nil, err
	}
	if committedEnvelope.Handoff.Content != string(candidate.Content) || committedEnvelope.Handoff.FileDigest != candidate.FileDigest || committedEnvelope.Handoff.PayloadDigest != candidate.PayloadDigest || TeamBytesDigest([]byte(candidate.Content)) != candidate.FileDigest {
		return nil, teamCommandTestInvalid()
	}
	historical := run
	historical.Version, historical.WorkerEpoch = task.PlanVersion, task.WorkerEpoch
	sourceBundle, sourceRow, err := readTeamReviewSourceBundle(tx, historical, task, source)
	if err != nil {
		return nil, err
	}
	if sourceBundle.Digest != b.Source.BundleDigest || submitted.BundleID != sourceRow.ID || sourceBundle.RoleSnapshot.RoleKey != source.RoleKey {
		return nil, teamCommandTestInvalid()
	}
	original, _, err := readTeamCommandTestContext(tx, run, sourceRow.InputSnapshotID)
	if err != nil {
		return nil, err
	}
	if original.Digest != sourceBundle.InputDigest {
		return nil, teamCommandTestInvalid()
	}
	found = 0
	for _, target := range bundle.ReviewTargets {
		if target.TaskID == source.ID && target.SubmissionID == submitted.ID && target.ResultDigest == submitted.ResultDigest {
			found++
		}
	}
	if found != 1 {
		return nil, teamCommandTestInvalid()
	}
	coverage := make([]string, 0, len(spec.Coverage))
	for _, item := range spec.Coverage {
		coverage = append(coverage, item.AcceptanceID)
	}
	if !sameTeamImageCheckSet(coverage, sourceBundle.AcceptanceIDs) {
		return nil, teamCommandTestInvalid()
	}
	var result dto.TeamRoleResult
	if common.DecodeJsonStrict([]byte(submitted.ResultJSON), &result) != nil || result.TaskID != source.ID || result.RoleKey != source.RoleKey {
		return nil, teamCommandTestInvalid()
	}
	delivered := false
	for _, item := range result.Deliverables {
		if item.ArtifactRef == b.Source.ArtifactRef && item.Digest == b.Source.SHA256 {
			delivered = true
		}
	}
	if !delivered {
		return nil, teamCommandTestInvalid()
	}
	// Command-test results cannot themselves supply source artifacts. This also
	// prevents corrupt dependency rows from recursively reading command receipts.
	var sourceOperation model.TeamToolOperation
	if err = tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ?", b.Source.OperationID, run.ID, source.ID, "completed").First(&sourceOperation).Error; err != nil {
		return nil, err
	}
	if sourceOperation.ToolName == TeamCommandTestTool || sourceOperation.VerificationBindingJSON != nil || sourceOperation.VerificationBindingDigest != "" {
		return nil, teamCommandTestInvalid()
	}
	var sourceGrant model.TeamGrant
	if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", sourceOperation.GrantID, run.ID, source.ID).First(&sourceGrant).Error; err != nil {
		return nil, err
	}
	if sourceGrant.RunVersion != source.PlanVersion || sourceGrant.WorkerEpoch != source.WorkerEpoch {
		return nil, teamCommandTestInvalid()
	}
	sourceFacts, err := teamRoleFacts(tx, source, *sourceBundle)
	if err != nil {
		return nil, err
	}
	for _, fact := range sourceFacts {
		if fact.TaskID == source.ID && fact.Ref == b.Source.ArtifactRef && fact.Digest == b.Source.SHA256 && fact.Source == "tool_journal" && fact.Kind == "artifact" && fact.State == "completed" {
			return b, nil
		}
	}
	return nil, teamCommandTestInvalid()
}

func validateTeamCommandTestOperation(tx *gorm.DB, op model.TeamToolOperation, raw []byte, state string) (*dto.TeamCommandTestFacts, error) {
	binding, err := readTeamCommandTestOperation(tx, op)
	if err != nil {
		return nil, err
	}
	var result struct {
		Success bool            `json:"success"`
		Facts   json.RawMessage `json:"facts"`
	}
	if decodeTeamCommandTestJSON(raw, &result, teamCommandTestFactsLimit+256) != nil {
		return nil, teamCommandTestInvalid()
	}
	facts, err := ValidateTeamCommandTestResult([]byte(*op.VerificationBindingJSON), result.Facts)
	if err != nil {
		return nil, err
	}
	known := facts.Status == "pass" || facts.Status == "fail"
	if state == "completed" {
		if !known || !result.Success {
			return nil, teamCommandTestInvalid()
		}
	} else if !teamStringContains([]string{"failed", "canceled", "unknown"}, state) || known || result.Success {
		return nil, teamCommandTestInvalid()
	}
	if err = validateTeamCommandTestResultStart(tx, op, *binding, *facts, state); err != nil {
		return nil, err
	}
	return facts, nil
}

type TeamCommandTestReceipt struct {
	Schema           string `json:"schema"`
	OperationID      string `json:"operation_id"`
	OperationKey     string `json:"operation_key"`
	RunID            string `json:"run_id"`
	TaskID           string `json:"task_id"`
	GrantID          string `json:"grant_id"`
	ClientInstanceID string `json:"client_instance_id"`
	BindingDigest    string `json:"binding_digest"`
	ResultDigest     string `json:"result_digest"`
	State            string `json:"state"`
	Status           string `json:"status"`
}

// A receipt acknowledges exact persisted observations, not successful tests,
// acceptance of a task, permission to launch, or a renewed lease.
func (s TeamRunService) CommandTestToolReceipt(ctx context.Context, owner TeamOwner, runID, operationID, clientID string, result []byte, state string) (*TeamCommandTestReceipt, error) {
	var run model.TeamRun
	if err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND client_instance_id = ?", runID, teamScopeKey(owner.UserID, owner.AnswerUserID), clientID).First(&run).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_grant_denied", 409, "operation does not belong to this client")
		}
		return nil, err
	}
	var op model.TeamToolOperation
	if err := s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", operationID, runID).First(&op).Error; err != nil {
		return nil, err
	}
	want, err := TeamJSONDigest(result)
	stored, storedErr := TeamJSONDigest([]byte(op.ResultJSON))
	if err != nil || storedErr != nil || want != op.ResultDigest || stored != op.ResultDigest || state != op.State {
		return nil, teamCommandTestInvalid()
	}
	facts, err := validateTeamCommandTestOperation(s.DB.WithContext(ctx), op, []byte(op.ResultJSON), op.State)
	if err != nil {
		return nil, err
	}
	return &TeamCommandTestReceipt{Schema: "team-command-test-receipt/v1", OperationID: op.ID, OperationKey: op.OperationKey, RunID: op.RunID, TaskID: op.TaskID, GrantID: op.GrantID, ClientInstanceID: clientID, BindingDigest: op.VerificationBindingDigest, ResultDigest: op.ResultDigest, State: op.State, Status: facts.Status}, nil
}
