package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamDesignDocumentPurpose = "design_document_maintenance"

const teamDesignDocumentInstruction = `In a frozen small_elite team, assistant drafts the actual objective business_design_refs/technical_design_refs with purpose="design_document_maintenance", explicitly emitted activity_kind="draft", exact file write_paths and only available fixed write_file/create_file/read_file tools. Never infer activity_kind from purpose. If an existing objective document has missing design references, the same plan must propose objectives_update mode="refine" with its exact base_revision/base_digest and preserved long-term goal; supply mid_term and short_term. The ordinary server update registers missing business-design.md/technical-design.md references. With plan_design_admission_policy, initialize/refine that adds or retains unavailable design bodies must include their qualified draft task and direct consumer in the same executable plan; registering references alone does not write documents. Already loaded design bodies need no duplicate draft. An existing objective revision must not use initialize, and merely listing write_paths does not register those references. Do not invent alternate paths, context_outputs, product outputs or test success. Bind one existing main_program direct consumer's accepted_design to that task. That consumer first receives the actual ACKed document bodies and emits a TeamReviewDecision before implementation side effects. This document intake needs no extra regression task; main_program product delivery still requires independent regression_testing and final assistant acceptance with activity_kind="handoff". Preserve the existing call budget; other assistant work keeps normal independent acceptance.`

func teamDesignInvalid() error {
	return teamProtocolError("team_design_document_invalid", 422, "design document must match the frozen small-team assignment and actual committed write")
}

// Missing evidence is an invalid assignment; unavailable storage is not a
// model-format error and must not trigger planner correction.
func teamDesignQueryError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return teamDesignInvalid()
	}
	return err
}

func readTeamDesignReceipt(run model.TeamRun, receipt model.TeamContextReceipt) (dto.TeamContextEnvelope, error) {
	var envelope dto.TeamContextEnvelope
	if verifyTeamContextMirror(receipt) != nil || receipt.OwnerKey != run.OwnerKey || receipt.UserID != run.UserID || receipt.AnswerUserID != run.AnswerUserID || receipt.TeamID != run.TeamID || receipt.ProjectID != run.ProjectID || receipt.BindingID != run.BindingID || receipt.SessionID != run.SessionID || receipt.WorkspaceEpoch != run.WorkspaceEpoch || common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) != nil || envelope.ClientInstanceID != run.ClientInstanceID || envelope.WorkspaceID != run.WorkspaceID {
		return envelope, teamDesignInvalid()
	}
	return envelope, nil
}

// The purpose is an opt-in declaration, not authority. All paths and tools are
// checked against the original execution snapshot and accepted objectives.
func teamDesignDocumentTask(config model.TeamExecutionConfig, envelope dto.TeamContextEnvelope, spec dto.TeamPlannedTask) (bool, error) {
	if spec.Purpose != teamDesignDocumentPurpose {
		return false, nil
	}
	if config.TemplateKey != model.TeamTemplateSmallElite || spec.RoleKey != model.TeamRoleAssistant || spec.ActivityKind != "draft" || len(spec.WritePaths) == 0 || len(spec.ContextOutputs) != 0 || len(spec.VisualDesignRefs) != 0 || len(spec.ImageAcceptanceRules) != 0 || len(spec.FileAcceptanceRules) != 0 {
		return false, teamDesignInvalid()
	}
	if err := validateTeamObjectiveContext(envelope.Objectives); err != nil || envelope.Objectives.Revision < 1 {
		return false, teamDesignInvalid()
	}
	refs := map[string]bool{}
	for _, p := range append(append([]string{}, envelope.Objectives.BusinessDesignRefs...), envelope.Objectives.TechnicalDesignRefs...) {
		refs[p] = true
	}
	seen := map[string]bool{}
	for _, p := range spec.WritePaths {
		if !refs[p] || !validTeamVerificationPath(p) || !strings.HasSuffix(p, ".md") || seen[strings.ToLower(p)] || strings.EqualFold(p, "HANDOFF.json") || strings.EqualFold(p, "HANDOFF.md") {
			return false, teamDesignInvalid()
		}
		for _, constraint := range envelope.Constraints {
			if strings.EqualFold(p, constraint.Path) {
				return false, teamDesignInvalid()
			}
		}
		seen[strings.ToLower(p)] = true
	}
	var caps struct {
		Tools []string `json:"tools"`
	}
	if common.Unmarshal(envelope.ToolsCapabilities, &caps) != nil {
		return false, teamDesignInvalid()
	}
	writable := false
	for _, tool := range spec.AllowedTools {
		if !teamStringContains(caps.Tools, tool) || tool != "read_file" && !isTeamContextOutputTool(tool) {
			return false, teamDesignInvalid()
		}
		writable = writable || isTeamContextOutputTool(tool)
	}
	if !writable {
		return false, teamDesignInvalid()
	}
	return true, nil
}

func teamPlanAcceptanceOwners(plan dto.TeamPlan, config model.TeamExecutionConfig, envelope dto.TeamContextEnvelope) (map[string]string, error) {
	owners := map[string]string{}
	paths := map[string]bool{}
	for _, source := range plan.Tasks {
		design, err := teamDesignDocumentTask(config, envelope, source)
		if err != nil {
			return nil, err
		}
		if !design {
			continue
		}
		for _, p := range source.WritePaths {
			if paths[strings.ToLower(p)] {
				return nil, teamDesignInvalid()
			}
			paths[strings.ToLower(p)] = true
		}
		receivers := 0
		for _, target := range plan.Tasks {
			if target.RoleKey != model.TeamRoleMainProgram || !teamStringContains(target.Dependencies, source.TaskKey) {
				continue
			}
			for _, binding := range target.InputBindings {
				if binding.Key == "accepted_design" && binding.Ref == "task:"+source.TaskKey && teamStringContains(target.InputRefs, binding.Ref) {
					receivers++
				}
			}
		}
		if receivers != 1 {
			return nil, teamDesignInvalid()
		}
		owners[source.TaskKey] = model.TeamRoleMainProgram
	}
	return owners, nil
}

func teamTaskAcceptanceOwner(task dto.TeamPlannedTask, owners map[string]string) string {
	if owner := owners[task.TaskKey]; owner != "" {
		return owner
	}
	if task.RoleKey == model.TeamRoleRegressionTesting {
		return model.TeamRoleAssistant
	}
	return model.TeamRoleRegressionTesting
}

func teamPlanCanReview(source, receiver dto.TeamPlannedTask, owners map[string]string) bool {
	if receiver.RoleKey != teamTaskAcceptanceOwner(source, owners) {
		return false
	}
	if source.Purpose != teamDesignDocumentPurpose {
		return true
	}
	for _, binding := range receiver.InputBindings {
		if binding.Key == "accepted_design" && binding.Ref == "task:"+source.TaskKey && teamStringContains(receiver.InputRefs, binding.Ref) && teamStringContains(receiver.Dependencies, source.TaskKey) {
			return true
		}
	}
	return false
}

func teamTaskCanReview(source, receiver model.TeamTask) bool {
	if source.AcceptanceOwner != receiver.RoleKey {
		return false
	}
	if source.Purpose == teamInitialDecomposition && source.PlanVersion != receiver.PlanVersion {
		// Blueprint implementation can include the same role as its reviewer.
		// Only the explicit continuation reviewer may read an unaccepted source.
		var spec dto.TeamPlannedTask
		return common.DecodeJsonStrict([]byte(receiver.Specification), &spec) == nil && teamStringContains(spec.InputRefs, "continuation:"+source.ID)
	}
	if source.Purpose != teamDesignDocumentPurpose {
		return true
	}
	var a, b dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(source.Specification), &a) != nil || common.DecodeJsonStrict([]byte(receiver.Specification), &b) != nil {
		return false
	}
	return teamPlanCanReview(a, b, map[string]string{a.TaskKey: source.AcceptanceOwner})
}

// The old pure validator remains strict. Only this authenticated entry reads
// the real run's immutable snapshot and projects a validated objective update.
func (s TeamRunService) ValidatePlanClosure(ctx context.Context, owner TeamOwner, runID string, plan dto.TeamPlan) error {
	return s.validatePlanClosure(ctx, owner, runID, plan, false)
}

func (s TeamRunService) validatePlanClosure(ctx context.Context, owner TeamOwner, runID string, plan dto.TeamPlan, requireDesignCoverage bool, completeAdmission ...bool) error {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return err
	}
	var snapshot model.TeamExecutionSnapshot
	if err = s.DB.WithContext(ctx).Where("id = ? AND team_id = ? AND user_id = ?", run.ConfigSnapshotID, run.TeamID, owner.UserID).First(&snapshot).Error; err != nil {
		return err
	}
	var config model.TeamExecutionConfig
	if snapshot.Digest != run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest || common.DecodeJsonStrict([]byte(snapshot.ConfigJSON), &config) != nil {
		return model.ErrTeamSnapshotInvalid
	}
	receipt, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, run.InputSnapshotID)
	if err != nil {
		return err
	}
	var envelope dto.TeamContextEnvelope
	if common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) != nil {
		return teamDesignInvalid()
	}
	var handoff map[string]json.RawMessage
	if common.Unmarshal([]byte(envelope.Handoff.Content), &handoff) != nil {
		return teamDesignInvalid()
	}
	if err = applyTeamObjectiveUpdate(ctx, s.DB, owner, *run, envelope, plan, handoff); err != nil {
		return err
	}
	if raw, ok := handoff["objectives"]; ok {
		if common.DecodeJsonStrict(raw, &envelope.Objectives) != nil {
			return teamDesignInvalid()
		}
	}
	owners, err := teamPlanAcceptanceOwners(plan, config, envelope)
	if err != nil {
		return err
	}
	// The v2 design-admission policy must not hide an ordinary plan error.
	// Plans that do not declare a design-document task still go through the
	// normal schema, purpose, source and budget validator first. This keeps
	// acceptance deadlocks and planner corrections diagnosable while retaining
	// the stricter design coverage gate for plans that actually claim document
	// intake. The validation is read-only and uses the frozen input snapshot.
	if requireDesignCoverage && len(completeAdmission) > 0 && completeAdmission[0] {
		hasDesignTask := false
		for _, task := range plan.Tasks {
			hasDesignTask = hasDesignTask || task.Purpose == teamDesignDocumentPurpose
		}
		if !hasDesignTask {
			// A graph-level acceptance deadlock is an ordinary planner error and
			// must remain observable even when the same plan also lacks design
			// coverage. Run this pure check before the design obligation so the
			// caller can route the correction to the right owner.
			if err = ValidateTeamPlanClosure(plan); err != nil {
				return err
			}
			if err = validateTeamPlanWithOptions(plan, config, envelope, receipt.ID, run.MaxModelSteps-run.StartedModelSteps, nil, false, true); err != nil {
				return err
			}
		}
	}
	if requireDesignCoverage {
		if err = validateTeamPlanDesignCoverage(plan, config, envelope, completeAdmission...); err != nil {
			return err
		}
	}
	return validateTeamPlanClosure(plan, owners)
}

func readTeamDesignTask(tx *gorm.DB, run model.TeamRun, task model.TeamTask) (*dto.TeamPlannedTask, *TeamRoleBundle, error) {
	var spec dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(task.Specification), &spec) != nil {
		return nil, nil, teamDesignInvalid()
	}
	if spec.Purpose != teamDesignDocumentPurpose {
		return nil, nil, nil
	}
	bundle, _, err := readTeamBundle(tx, run, task)
	if err != nil {
		return nil, nil, err
	}
	var snapshot model.TeamExecutionSnapshot
	if err = tx.Where("id = ? AND team_id = ? AND user_id = ?", run.ConfigSnapshotID, run.TeamID, run.UserID).First(&snapshot).Error; err != nil {
		return nil, nil, err
	}
	var config model.TeamExecutionConfig
	var receipt model.TeamContextReceipt
	if snapshot.Digest != run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest || common.DecodeJsonStrict([]byte(snapshot.ConfigJSON), &config) != nil {
		return nil, nil, teamDesignInvalid()
	}
	if err = tx.Where("id = ? AND owner_key = ? AND binding_id = ?", bundle.InputSnapshotID, run.OwnerKey, run.BindingID).First(&receipt).Error; err != nil {
		return nil, nil, teamDesignQueryError(err)
	}
	envelope, err := readTeamDesignReceipt(run, receipt)
	if err != nil || receipt.Digest != bundle.InputDigest || task.AcceptanceOwner != model.TeamRoleMainProgram || bundle.Responsibility.AcceptanceOwner != task.AcceptanceOwner || task.RunID != run.ID || task.PlanVersion != run.Version || task.WorkerEpoch != run.WorkerEpoch {
		return nil, nil, teamDesignInvalid()
	}
	if _, err = teamDesignDocumentTask(config, envelope, spec); err != nil {
		return nil, nil, err
	}
	return &spec, bundle, nil
}

func admitTeamDesignWrite(spec dto.TeamPlannedTask, tool string, raw []byte) (*teamContextOutputWrite, error) {
	if spec.Purpose != teamDesignDocumentPurpose || tool == "read_file" {
		return nil, nil
	}
	var request teamContextOutputWrite
	if !isTeamContextOutputTool(tool) || !teamStringContains(spec.AllowedTools, tool) || len(raw) > dto.TeamContextByteBudget || !utf8.Valid(raw) || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.DecodeJsonStrict(raw, &request) != nil || request.Content == nil || !teamStringContains(spec.WritePaths, request.Path) || strings.TrimSpace(*request.Content) == "" || !utf8.ValidString(*request.Content) {
		return nil, teamDesignInvalid()
	}
	return &request, nil
}

func validateTeamDesignWriteOperation(tx *gorm.DB, op model.TeamToolOperation, raw []byte, state string) (*teamContextOutputArtifact, error) {
	var task model.TeamTask
	var run model.TeamRun
	if err := tx.Where("id = ? AND run_id = ?", op.TaskID, op.RunID).First(&task).Error; err != nil {
		return nil, teamDesignQueryError(err)
	}
	if err := tx.Where("id = ?", op.RunID).First(&run).Error; err != nil {
		return nil, teamDesignQueryError(err)
	}
	// Recording an already admitted outcome is not permission to execute in a
	// new epoch. Validate its original immutable assignment even after fencing.
	run.Version, run.WorkerEpoch = task.PlanVersion, task.WorkerEpoch
	spec, _, err := readTeamDesignTask(tx, run, task)
	if err != nil || spec == nil {
		return nil, err
	}
	if op.RequestJSON == nil {
		return nil, teamDesignInvalid()
	}
	request, err := admitTeamDesignWrite(*spec, op.ToolName, []byte(*op.RequestJSON))
	digest, digestErr := TeamJSONDigest([]byte(*op.RequestJSON))
	if err != nil || request == nil || digestErr != nil || digest != op.RequestDigest {
		return nil, teamDesignInvalid()
	}
	var grant model.TeamGrant
	if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", op.GrantID, run.ID, task.ID).First(&grant).Error; err != nil {
		return nil, teamDesignQueryError(err)
	}
	if grant.RunVersion != task.PlanVersion || grant.WorkerEpoch != task.WorkerEpoch {
		return nil, teamDesignInvalid()
	}
	if common.ValidateJSONNoDuplicateObjectKeys(raw) != nil {
		return nil, teamDesignInvalid()
	}
	if state != "completed" {
		var fields map[string]json.RawMessage
		if common.Unmarshal(raw, &fields) != nil || fields == nil {
			return nil, teamDesignInvalid()
		}
		for _, key := range []string{"artifacts", "facts", "test_outcome", "acceptance_ids"} {
			if _, ok := fields[key]; ok {
				return nil, teamDesignInvalid()
			}
		}
		return nil, nil
	}
	artifact := &teamContextOutputArtifact{Path: request.Path, Content: *request.Content, Digest: TeamBytesDigest([]byte(*request.Content)), Bytes: len(*request.Content)}
	if op.ToolName == "write_file" {
		var result struct {
			Success      bool            `json:"success"`
			ExitCode     *int            `json:"exit_code"`
			ContentItems json.RawMessage `json:"contentItems"`
			Artifacts    []struct {
				Path   string `json:"path"`
				Digest string `json:"digest"`
				State  string `json:"state"`
			} `json:"artifacts"`
		}
		if common.DecodeJsonStrict(raw, &result) != nil || !result.Success || result.ExitCode == nil || *result.ExitCode != 0 || common.GetJsonType(result.ContentItems) != "array" || len(result.Artifacts) != 1 || result.Artifacts[0].Path != artifact.Path || result.Artifacts[0].Digest != artifact.Digest || result.Artifacts[0].State != "completed" {
			return nil, teamDesignInvalid()
		}
	} else {
		var result struct {
			Creation struct {
				Path    string `json:"path"`
				Kind    string `json:"kind"`
				Created bool   `json:"created"`
				SHA256  string `json:"sha256"`
				Bytes   *int   `json:"bytes"`
			} `json:"creation"`
		}
		if common.DecodeJsonStrict(raw, &result) != nil || result.Creation.Path != artifact.Path || result.Creation.Kind != "file" || !result.Creation.Created || result.Creation.SHA256 != artifact.Digest || result.Creation.Bytes == nil || *result.Creation.Bytes != artifact.Bytes {
			return nil, teamDesignInvalid()
		}
	}
	return artifact, nil
}

// A concrete RoleResult plus the ACK's actual file bytes, not model path text,
// establishes the document that a downstream role will receive.
func teamDesignDelivery(tx *gorm.DB, run model.TeamRun, task model.TeamTask, result dto.TeamRoleResult, envelope dto.TeamContextEnvelope) ([]TeamRoleInput, []string, error) {
	spec, bundle, err := readTeamDesignTask(tx, run, task)
	if err != nil || spec == nil {
		return nil, nil, err
	}
	if len(result.Deliverables) != len(spec.WritePaths) || len(result.TestResults) != 0 || envelope.ProjectID != run.ProjectID || envelope.WorkspaceEpoch != run.WorkspaceEpoch || envelope.SessionID != run.SessionID || envelope.ClientInstanceID != run.ClientInstanceID || envelope.Objectives.Digest != bundle.Objectives.Digest {
		return nil, nil, teamDesignInvalid()
	}
	inputs, refs := []TeamRoleInput{}, []string{}
	seen := map[string]bool{}
	covered := map[string]bool{}
	for _, delivery := range result.Deliverables {
		parts := strings.SplitN(delivery.ArtifactRef, ":", 3)
		if len(parts) != 3 || parts[0] != "artifact" || !teamStringContains(spec.WritePaths, parts[2]) || seen[parts[2]] {
			return nil, nil, teamDesignInvalid()
		}
		seen[parts[2]] = true
		for _, id := range delivery.AcceptanceIDs {
			covered[id] = true
		}
		var op model.TeamToolOperation
		if err = tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ?", parts[1], run.ID, task.ID, "completed").First(&op).Error; err != nil {
			return nil, nil, teamDesignQueryError(err)
		}
		artifact, err := validateTeamDesignWriteOperation(tx, op, []byte(op.ResultJSON), op.State)
		if err != nil {
			return nil, nil, err
		}
		digest, digestErr := TeamJSONDigest([]byte(op.ResultJSON))
		if artifact == nil || digestErr != nil || digest != op.ResultDigest || artifact.Path != parts[2] || artifact.Digest != delivery.Digest {
			return nil, nil, teamDesignInvalid()
		}
		evidenced := false
		for _, evidence := range result.Evidence {
			evidenced = evidenced || evidence.Source == "tool_journal" && evidence.Version == op.ResultDigest && evidence.ActualResultRef == "operation:"+op.ID
		}
		if !evidenced {
			return nil, nil, teamDesignInvalid()
		}
		found := false
		for _, file := range envelope.FileContext {
			if file.Path != artifact.Path {
				continue
			}
			if found || file.Scope != "project" || file.State != "loaded" || file.Body != artifact.Content || file.Digest != artifact.Digest || TeamBytesDigest([]byte(file.Body)) != artifact.Digest {
				return nil, nil, teamDesignInvalid()
			}
			found = true
			inputs = append(inputs, TeamRoleInput{Key: "design_document_" + task.ID + "_" + string(rune('a'+len(inputs))), Source: "file:" + file.Path, Version: op.ResultDigest, State: "loaded", Body: file.Body, Digest: file.Digest})
		}
		if !found {
			return nil, nil, teamDesignInvalid()
		}
		refs = append(refs, "operation:"+op.ID)
	}
	for _, id := range bundle.AcceptanceIDs {
		if !covered[id] {
			return nil, nil, teamDesignInvalid()
		}
	}
	return inputs, refs, nil
}

func teamDesignCommittedInputs(tx *gorm.DB, run model.TeamRun, source model.TeamTask) ([]TeamRoleInput, []string, error) {
	if source.Purpose != teamDesignDocumentPurpose {
		return nil, nil, nil
	}
	var submission model.TeamRoleSubmission
	var candidate model.TeamHandoffCandidate
	var receipt model.TeamContextReceipt
	if err := tx.Where("run_id = ? AND task_id = ?", run.ID, source.ID).First(&submission).Error; err != nil {
		return nil, nil, teamDesignQueryError(err)
	}
	if submission.State != "locally_committed" && submission.State != "accepted" {
		return nil, nil, teamDesignInvalid()
	}
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ?", submission.CandidateID, run.ID, source.ID, "accepted").First(&candidate).Error; err != nil {
		return nil, nil, teamDesignQueryError(err)
	}
	if err := tx.Where("id = ? AND owner_key = ? AND binding_id = ?", candidate.CommittedReceiptID, run.OwnerKey, run.BindingID).First(&receipt).Error; err != nil {
		return nil, nil, teamDesignQueryError(err)
	}
	var result dto.TeamRoleResult
	digest, err := TeamJSONDigest([]byte(submission.ResultJSON))
	if err != nil || digest != source.ResultDigest || digest != submission.ResultDigest || common.DecodeJsonStrict([]byte(submission.ResultJSON), &result) != nil {
		return nil, nil, teamDesignInvalid()
	}
	envelope, err := readTeamDesignReceipt(run, receipt)
	if err != nil || candidate.Kind != "role_result" || candidate.RunVersion != source.PlanVersion || envelope.BaseContextReceiptID != candidate.BaseReceiptID || envelope.Handoff.Content != string(candidate.Content) || envelope.Handoff.FileDigest != candidate.FileDigest || envelope.Handoff.PayloadDigest != candidate.PayloadDigest || TeamBytesDigest([]byte(candidate.Content)) != candidate.FileDigest {
		return nil, nil, teamDesignInvalid()
	}
	return teamDesignDelivery(tx, run, source, result, envelope)
}

// Semantic intake uses real document evidence, never synthesized test results.
// Called again under the run lock before committing the acceptance record.
func validateTeamDesignReview(tx *gorm.DB, run model.TeamRun, review, source model.TeamTask, bundle TeamRoleBundle, decision TeamReviewDecision) error {
	if source.Purpose != teamDesignDocumentPurpose || review.RoleKey != model.TeamRoleMainProgram || source.AcceptanceOwner != review.RoleKey || source.PlanVersion != run.Version || source.WorkerEpoch != run.WorkerEpoch {
		return teamDesignInvalid()
	}
	var spec dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(review.Specification), &spec) != nil {
		return teamDesignInvalid()
	}
	bound := false
	for _, binding := range spec.InputBindings {
		bound = bound || binding.Key == "accepted_design" && binding.Ref == "task:"+source.TaskKey
	}
	if !bound {
		return teamDesignInvalid()
	}
	documents, refs, err := teamDesignCommittedInputs(tx, run, source)
	if err != nil {
		return err
	}
	if len(refs) != len(decision.EvidenceRefs) {
		return teamDesignInvalid()
	}
	seen := map[string]bool{}
	for _, ref := range decision.EvidenceRefs {
		if seen[ref] || !teamStringContains(refs, ref) {
			return teamDesignInvalid()
		}
		seen[ref] = true
	}
	var receipt model.TeamContextReceipt
	if err = tx.Where("id = ? AND owner_key = ? AND binding_id = ?", run.InputSnapshotID, run.OwnerKey, run.BindingID).First(&receipt).Error; err != nil {
		return teamDesignQueryError(err)
	}
	current, err := readTeamDesignReceipt(run, receipt)
	if err != nil {
		return err
	}
	for _, document := range documents {
		foundInput, foundCurrent := false, false
		for _, input := range bundle.Inputs {
			if input.Key == document.Key {
				if foundInput || input != document {
					return teamDesignInvalid()
				}
				foundInput = true
			}
		}
		for _, file := range current.FileContext {
			if "file:"+file.Path == document.Source {
				if foundCurrent || file.State != "loaded" || file.Scope != "project" || file.Body != document.Body || file.Digest != document.Digest {
					return teamDesignInvalid()
				}
				foundCurrent = true
			}
		}
		if !foundInput || !foundCurrent {
			return teamDesignInvalid()
		}
	}
	return nil
}

func requireTeamDesignIntakeBeforeTool(tx *gorm.DB, run model.TeamRun, task model.TeamTask, tool string) error {
	if task.RoleKey != model.TeamRoleMainProgram || tool == "read_file" {
		return nil
	}
	var deps []model.TeamTaskDependency
	if err := tx.Where("run_id = ? AND task_id = ?", run.ID, task.ID).Find(&deps).Error; err != nil {
		return err
	}
	for _, dep := range deps {
		var source model.TeamTask
		if err := tx.Where("id = ? AND run_id = ?", dep.DependsOnID, run.ID).First(&source).Error; err != nil {
			return err
		}
		if source.Purpose == teamDesignDocumentPurpose && source.State != "succeeded" {
			return teamProtocolError("team_design_acceptance_required", 409, "receive the committed design before implementation side effects")
		}
	}
	return nil
}

// Initialization creates these gaps after the model's plan was accepted, so
// that plan cannot name their IDs. Bind only the server-owned exact path gaps
// to its already validated writer, without scheduling another planner call.
func assignTeamDesignDocumentGaps(tx *gorm.DB, run model.TeamRun, tasks []model.TeamTask) error {
	for _, task := range tasks {
		if task.Purpose != teamDesignDocumentPurpose {
			continue
		}
		var spec dto.TeamPlannedTask
		if common.DecodeJsonStrict([]byte(task.Specification), &spec) != nil {
			return teamDesignInvalid()
		}
		for _, p := range spec.WritePaths {
			if err := tx.Model(&model.TeamGap{}).Where("run_id = ? AND gap_key = ? AND state = ? AND resolution_owner = ? AND (resolution_task_id = ? OR resolution_task_id IS NULL)", run.ID, "objective-design:"+teamScopeKey(run.ID, p), "open", model.TeamRoleAssistant, "").Updates(map[string]any{"resolution_task_id": task.ID, "next_action": "execute_assigned_resolution"}).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func resolveTeamDesignDocumentGaps(tx *gorm.DB, run model.TeamRun, task model.TeamTask, acceptance model.TeamSemanticAcceptance) error {
	if task.Purpose != teamDesignDocumentPurpose {
		return nil
	}
	var spec dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(task.Specification), &spec) != nil {
		return teamDesignInvalid()
	}
	for _, p := range spec.WritePaths {
		if err := tx.Model(&model.TeamGap{}).Where("run_id = ? AND gap_key = ? AND state = ? AND resolution_owner = ? AND resolution_task_id = ?", run.ID, "objective-design:"+teamScopeKey(run.ID, p), "open", model.TeamRoleAssistant, task.ID).Updates(map[string]any{"state": "resolved", "resolution_acceptance_id": acceptance.ID, "resolved_at": acceptance.CreatedAt, "updated_at": acceptance.CreatedAt, "next_action": "none", "next_check_at": 0}).Error; err != nil {
			return err
		}
	}
	return nil
}
