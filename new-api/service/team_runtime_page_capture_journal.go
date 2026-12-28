package service

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func selectTeamRuntimePageCaptureBinding(bundle TeamRoleBundle, raw []byte) (*TeamRoleInput, *teamRuntimePageCaptureBinding, error) {
	args, err := parseTeamRuntimePageCaptureArgs(raw)
	if err != nil {
		return nil, nil, err
	}
	invalid := teamRuntimePageCaptureError("binding_invalid")
	var selected *TeamRoleInput
	var binding *teamRuntimePageCaptureBinding
	for _, input := range bundle.Inputs {
		if !strings.HasPrefix(strings.ToLower(input.Key), teamRuntimePageCaptureInputPrefix) {
			continue
		}
		if selected != nil || input.Key != teamRuntimePageCaptureInputPrefix+args.BindingDigest || input.State != "loaded" || input.Digest != args.BindingDigest || input.Version != args.BindingDigest || TeamBytesDigest([]byte(input.Body)) != args.BindingDigest {
			return nil, nil, invalid
		}
		binding, err = parseTeamRuntimePageCaptureBinding([]byte(input.Body))
		if err != nil {
			return nil, nil, err
		}
		copy := input
		selected = &copy
	}
	if selected == nil {
		return nil, nil, invalid
	}
	candidateArgs, _ := common.Marshal(teamRuntimeCandidateArgs{BindingDigest: binding.CandidateBindingSHA256})
	_, candidate, err := selectTeamRuntimeCandidateBinding(bundle, candidateArgs)
	if err != nil || candidate.Scope != binding.Scope || candidate.Spec != binding.Spec || candidate.Manifest != binding.Manifest || selected.Source != candidate.SpecOrigin.InputRef {
		return nil, nil, invalid
	}
	return selected, binding, nil
}

func validateTeamRuntimePageCaptureGrant(tx *gorm.DB, run model.TeamRun, task model.TeamTask, grant model.TeamGrant, b teamRuntimePageCaptureBinding) error {
	spec, err := parseTeamRuntimeCaptureSpec([]byte(b.Spec.Body))
	if err != nil {
		return err
	}
	pixelSpec := teamVisualPixelSpec{}
	pixelSpec.Reference.SourceRunID, pixelSpec.Reference.CandidateID, pixelSpec.Reference.StateID = spec.Reference.SourceRunID, spec.Reference.CandidateID, spec.Reference.StateID
	reference, err := readTeamVisualPixelReference(tx, run, pixelSpec)
	if err != nil {
		return err
	}
	// The existing protected scope must cover both outputs for this exact A.
	for _, path := range []string{spec.Output.PNGPath, spec.Output.EvidencePath} {
		if err = validateTeamVisualCompositionGrant(tx, run, task, grant, teamVisualCompositionBinding{Reference: *reference, OutputPath: path}); err != nil {
			return err
		}
	}
	return nil
}

func readTeamRuntimePageCaptureOperationBinding(tx *gorm.DB, op model.TeamToolOperation, admission bool) (*TeamRoleInput, *teamRuntimePageCaptureBinding, error) {
	invalid := teamRuntimePageCaptureError("binding_invalid")
	if op.ToolName != teamRuntimePageCaptureTool || op.RequestJSON == nil {
		return nil, nil, invalid
	}
	digest, err := TeamJSONDigest([]byte(*op.RequestJSON))
	if err != nil || digest != op.RequestDigest {
		return nil, nil, invalid
	}
	if op.ResultDigest != "" {
		digest, err = TeamJSONDigest([]byte(op.ResultJSON))
		if err != nil || digest != op.ResultDigest {
			return nil, nil, invalid
		}
	}
	var run model.TeamRun
	var task model.TeamTask
	var grant model.TeamGrant
	var row model.TeamRoleBundleRecord
	for _, query := range []struct {
		dest  any
		where string
		args  []any
	}{
		{&run, "id = ?", []any{op.RunID}},
		{&task, "id = ? AND run_id = ?", []any{op.TaskID, op.RunID}},
		{&grant, "id = ? AND task_id = ? AND run_id = ?", []any{op.GrantID, op.TaskID, op.RunID}},
		{&row, "task_id = ? AND run_id = ?", []any{op.TaskID, op.RunID}},
	} {
		if err = tx.Where(query.where, query.args...).First(query.dest).Error; err != nil {
			return nil, nil, err
		}
	}
	if row.RunVersion != task.PlanVersion || row.WorkerEpoch != task.WorkerEpoch || grant.RunVersion != task.PlanVersion || grant.WorkerEpoch != task.WorkerEpoch || grant.VisualBindingDigest == "" || op.VisualBindingDigest != grant.VisualBindingDigest {
		return nil, nil, invalid
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil {
		return nil, nil, err
	}
	input, b, err := selectTeamRuntimePageCaptureBinding(*bundle, []byte(*op.RequestJSON))
	if err != nil {
		return nil, nil, err
	}
	if admission && (run.Version != task.PlanVersion || run.WorkerEpoch != task.WorkerEpoch || run.InputSnapshotID != bundle.InputSnapshotID) {
		return nil, nil, invalid
	}
	// Preserve historical outbox facts after retirement; never renew authority.
	run.Version, run.WorkerEpoch, run.InputSnapshotID = task.PlanVersion, task.WorkerEpoch, bundle.InputSnapshotID
	if b.Scope != teamVisualPixelScopeFor(run, task) || !teamStringContains(bundle.AllowedTools, teamRuntimePageCaptureTool) {
		return nil, nil, invalid
	}
	envelope, err := teamVisualExecutionEnvelope(tx, run, bundle.InputSnapshotID)
	if err != nil {
		return nil, nil, err
	}
	var plan dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(task.Specification), &plan) != nil {
		return nil, nil, invalid
	}
	inputs, err := buildTeamRuntimePageCaptureInputs(tx, run, task, plan, *envelope, bundle.ReviewTargets, admission)
	if err != nil {
		return nil, nil, err
	}
	if len(inputs) != 2 || inputs[1] != *input {
		return nil, nil, invalid
	}
	if err = validateTeamRuntimePageCaptureGrant(tx, run, task, grant, *b); err != nil {
		return nil, nil, err
	}
	return input, b, nil
}

func validateTeamRuntimePageCaptureOperation(tx *gorm.DB, op model.TeamToolOperation, raw []byte, state string) (json.RawMessage, error) {
	input, b, err := readTeamRuntimePageCaptureOperationBinding(tx, op, state == "admitted")
	if err != nil {
		return nil, err
	}
	if state == "admitted" {
		return nil, nil
	}
	invalid := teamRuntimePageCaptureError("result_invalid")
	var fields map[string]json.RawMessage
	if decodeTeamPageJSON(raw, teamRuntimePageCaptureResultLimit, &fields) != nil || fields == nil {
		return nil, invalid
	}
	if fields["facts"] == nil {
		if state != "unknown" && state != "canceled" && state != "failed" {
			return nil, invalid
		}
		for _, key := range []string{"artifacts", "test_outcome", "acceptance_ids", "screenshot", "evidence"} {
			if _, exists := fields[key]; exists {
				return nil, invalid
			}
		}
		if value, exists := fields["success"]; exists {
			var success bool
			if common.Unmarshal(value, &success) != nil || success {
				return nil, invalid
			}
		}
		return nil, nil
	}
	var start model.TeamToolOperationStart
	if err = tx.Where("operation_id = ?", op.ID).First(&start).Error; err != nil {
		return nil, invalid
	}
	if start.RunID != op.RunID || start.TaskID != op.TaskID || start.GrantID != op.GrantID || start.RequestDigest != op.RequestDigest || start.BindingDigest != op.VisualBindingDigest || start.OwnerKey != b.Scope.OwnerKey || start.ClientInstanceID != b.Scope.ClientInstanceID {
		return nil, invalid
	}
	dispatch, err := newTeamRuntimePageCaptureDispatch([]byte(input.Body), []byte(*op.RequestJSON), teamRuntimePageCaptureExecution{OperationID: op.ID, GrantID: op.GrantID, VisualBindingDigest: op.VisualBindingDigest, StartID: start.ID})
	if err != nil {
		return nil, err
	}
	facts, err := dispatch.record(raw)
	if err != nil {
		return nil, err
	}
	if state != "unknown" && (state != "completed" || facts.Status != "captured") && (state != "failed" || facts.Status != "blocked") {
		return nil, invalid
	}
	return common.Marshal(facts)
}

func teamRuntimePageCaptureArtifactOperation(tx *gorm.DB, run model.TeamRun, task model.TeamTask, fact TeamRoleEvidenceFact) (*teamRuntimePageCaptureFacts, error) {
	invalid := teamRuntimePageCaptureError("source_unavailable")
	parts := strings.SplitN(fact.Ref, ":", 3)
	if len(parts) != 3 || parts[0] != "artifact" {
		return nil, invalid
	}
	var op model.TeamToolOperation
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ?", parts[1], run.ID, task.ID, "completed").First(&op).Error; err != nil {
		return nil, err
	}
	if op.ToolName != teamRuntimePageCaptureTool {
		return nil, invalid
	}
	raw, err := validateTeamRuntimePageCaptureOperation(tx, op, []byte(op.ResultJSON), op.State)
	if err != nil {
		return nil, err
	}
	var facts teamRuntimePageCaptureFacts
	if common.Unmarshal(raw, &facts) != nil || facts.Status != "captured" || facts.Screenshot == nil || facts.Screenshot.Path != parts[2] || facts.Screenshot.RawSHA256 != fact.Digest {
		return nil, invalid
	}
	return &facts, nil
}
