package service

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func selectTeamRuntimeCandidateBinding(bundle TeamRoleBundle, raw []byte) (*TeamRoleInput, *teamRuntimeCandidateBinding, error) {
	args, err := parseTeamRuntimeCandidateArgs(raw)
	if err != nil {
		return nil, nil, err
	}
	invalid := teamRuntimeCandidateError("binding_invalid")
	var selected *TeamRoleInput
	var binding *teamRuntimeCandidateBinding
	for _, input := range bundle.Inputs {
		if !teamRuntimeCandidateBindingReserved(input.Key) {
			continue
		}
		if selected != nil || input.Key != teamRuntimeCandidateInputPrefix+args.BindingDigest || input.State != "loaded" || input.Digest != args.BindingDigest || input.Version != args.BindingDigest || input.Digest != TeamBytesDigest([]byte(input.Body)) {
			return nil, nil, invalid
		}
		b, e := parseTeamRuntimeCandidateBinding([]byte(input.Body))
		if e != nil {
			return nil, nil, e
		}
		if input.Source != b.SpecOrigin.InputRef || b.Scope.RunID != bundle.RunID || b.Scope.TaskID != bundle.TaskID || b.Scope.ProjectID != bundle.ProjectID || b.Scope.InputSnapshotID != bundle.InputSnapshotID || b.Scope.WorkspaceEpoch != bundle.WorkspaceEpoch || b.Scope.RoleKey != bundle.RoleSnapshot.RoleKey || b.SpecOrigin.ContextDigest != bundle.InputDigest || b.ManifestOrigin.ContextDigest != bundle.InputDigest {
			return nil, nil, invalid
		}
		copy := input
		selected = &copy
		binding = b
	}
	if selected == nil {
		return nil, nil, invalid
	}
	return selected, binding, nil
}

func readTeamRuntimeCandidateOperationBinding(tx *gorm.DB, op model.TeamToolOperation, admission bool) (*TeamRoleInput, *teamRuntimeCandidateBinding, error) {
	invalid := teamRuntimeCandidateError("binding_invalid")
	if op.ToolName != teamRuntimeCandidateTool || op.RequestJSON == nil {
		return nil, nil, invalid
	}
	digest, err := TeamJSONDigest([]byte(*op.RequestJSON))
	if err != nil || digest != op.RequestDigest {
		return nil, nil, invalid
	}
	if op.ResultDigest != "" {
		d, e := TeamJSONDigest([]byte(op.ResultJSON))
		if e != nil || d != op.ResultDigest {
			return nil, nil, invalid
		}
	}
	var run model.TeamRun
	var task model.TeamTask
	var grant model.TeamGrant
	var row model.TeamRoleBundleRecord
	for _, q := range []struct {
		dest  any
		where string
		args  []any
	}{
		{&run, "id = ?", []any{op.RunID}},
		{&task, "id = ? AND run_id = ?", []any{op.TaskID, op.RunID}},
		{&grant, "id = ? AND task_id = ? AND run_id = ?", []any{op.GrantID, op.TaskID, op.RunID}},
		{&row, "task_id = ? AND run_id = ?", []any{op.TaskID, op.RunID}},
	} {
		if err = tx.Where(q.where, q.args...).First(q.dest).Error; err != nil {
			return nil, nil, err
		}
	}
	if row.RunVersion != task.PlanVersion || row.WorkerEpoch != task.WorkerEpoch || grant.RunVersion != task.PlanVersion || grant.WorkerEpoch != task.WorkerEpoch {
		return nil, nil, invalid
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil {
		return nil, nil, err
	}
	input, b, err := selectTeamRuntimeCandidateBinding(*bundle, []byte(*op.RequestJSON))
	if err != nil {
		return nil, nil, err
	}
	if admission && (run.Version != task.PlanVersion || run.WorkerEpoch != task.WorkerEpoch || run.InputSnapshotID != bundle.InputSnapshotID) {
		return nil, nil, invalid
	}
	// Original coordinates authenticate a durable result after retirement; they
	// never renew the old grant or authorize another collection.
	run.Version, run.WorkerEpoch, run.InputSnapshotID = task.PlanVersion, task.WorkerEpoch, bundle.InputSnapshotID
	if b.Scope != teamVisualPixelScopeFor(run, task) || !teamStringContains(bundle.AllowedTools, teamRuntimeCandidateTool) {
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
	rebuilt, err := buildTeamRuntimeCandidateBinding(tx, run, task, plan, *envelope, bundle.ReviewTargets, admission)
	if err != nil {
		return nil, nil, err
	}
	raw, err := teamRuntimeCandidateCanonical(rebuilt)
	if err != nil || string(raw) != input.Body {
		return nil, nil, invalid
	}
	return input, b, nil
}

func validateTeamRuntimeCandidateOperation(tx *gorm.DB, op model.TeamToolOperation, raw []byte, state string) (json.RawMessage, error) {
	input, b, err := readTeamRuntimeCandidateOperationBinding(tx, op, state == "admitted")
	if err != nil {
		return nil, err
	}
	if state == "admitted" {
		return nil, nil
	}
	invalid := teamRuntimeCandidateError("result_invalid")
	var fields map[string]json.RawMessage
	if len(raw) > teamRuntimeCandidateResultLimit || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.DecodeJsonStrict(raw, &fields) != nil || fields == nil {
		return nil, invalid
	}
	if fields["facts"] == nil {
		if state != "unknown" && state != "canceled" && state != "failed" {
			return nil, invalid
		}
		for _, key := range []string{"artifacts", "acceptance_ids", "test_outcome", "collection", "collection_digest"} {
			if _, ok := fields[key]; ok {
				return nil, invalid
			}
		}
		if value, ok := fields["success"]; ok {
			var success bool
			if common.Unmarshal(value, &success) != nil || success {
				return nil, invalid
			}
		}
		return nil, nil
	}
	facts, err := parseTeamRuntimeCandidateResult(raw, *b, input.Digest)
	if err != nil {
		return nil, err
	}
	if facts.OperationID != op.ID || facts.GrantID != op.GrantID {
		return nil, invalid
	}
	if state != "unknown" && (state != "completed" || facts.Status != "collected") && (state != "failed" || facts.Status != "blocked") {
		return nil, invalid
	}
	// A complete observation retained with unknown remains an unknown operation;
	// it supplies neither an artifact nor automatic acceptance after authority loss.
	return common.Marshal(facts)
}
