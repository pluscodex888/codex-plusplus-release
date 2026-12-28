package service

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func isTeamVisualControlledWrite(tool string) bool {
	return isTeamContextOutputTool(tool) || tool == teamVisualCompositionTool || tool == teamRuntimePageCaptureTool
}

func selectTeamVisualCompositionBinding(bundle TeamRoleBundle, raw []byte) (*TeamRoleInput, *teamVisualCompositionBinding, error) {
	var args teamVisualCompositionArgs
	if decodeTeamVisualCompositionJSON(raw, 256, &args) != nil || !teamVisualPixelSHA(args.BindingDigest) {
		return nil, nil, teamVisualCompositionError("request_invalid")
	}
	var selected *TeamRoleInput
	var binding *teamVisualCompositionBinding
	for _, input := range bundle.Inputs {
		if input.Key != teamVisualCompositionInputPrefix+args.BindingDigest {
			continue
		}
		if selected != nil || input.State != "loaded" || input.Digest != args.BindingDigest || input.Version != args.BindingDigest || input.Digest != TeamBytesDigest([]byte(input.Body)) {
			return nil, nil, teamVisualCompositionError("binding_invalid")
		}
		b, err := parseTeamVisualCompositionBinding([]byte(input.Body))
		if err != nil {
			return nil, nil, err
		}
		if input.Source != b.RecipeOrigin.InputRef || b.Scope.RunID != bundle.RunID || b.Scope.TaskID != bundle.TaskID || b.Scope.ProjectID != bundle.ProjectID || b.Scope.InputSnapshotID != bundle.InputSnapshotID || b.RecipeOrigin.ContextDigest != bundle.InputDigest || b.Scope.WorkspaceEpoch != bundle.WorkspaceEpoch || b.Scope.RoleKey != bundle.RoleSnapshot.RoleKey {
			return nil, nil, teamVisualCompositionError("binding_invalid")
		}
		copy := input
		selected = &copy
		binding = b
	}
	if selected == nil {
		return nil, nil, teamVisualCompositionError("request_invalid")
	}
	return selected, binding, nil
}

// This extra check binds the recipe's A and output to the original approved
// state's acknowledged implementation paths, not another state in the grant.
func validateTeamVisualCompositionGrant(tx *gorm.DB, run model.TeamRun, task model.TeamTask, grant model.TeamGrant, b teamVisualCompositionBinding) error {
	if grant.VisualBindingDigest == "" {
		return teamVisualProtectionClosed()
	}
	var bindings []model.TeamVisualGrantBinding
	if err := tx.Where("grant_id = ? AND run_id = ? AND task_id = ? AND binding_digest = ? AND candidate_id = ? AND state_id = ?", grant.ID, run.ID, task.ID, grant.VisualBindingDigest, b.Reference.CandidateID, b.Reference.StateID).Find(&bindings).Error; err != nil {
		return err
	}
	if len(bindings) != 1 || bindings[0].ManifestDigest != b.Reference.ManifestDigest {
		return teamVisualProtectionClosed()
	}
	var revision model.TeamVisualProtectionRevision
	if err := tx.Where("id = ? AND owner_key = ? AND project_id = ?", bindings[0].ProtectionRevisionID, run.OwnerKey, run.ProjectID).First(&revision).Error; err != nil {
		return err
	}
	var scope dto.TeamVisualProtectionScope
	digest, err := TeamJSONDigest([]byte(revision.ScopeJSON))
	if err != nil || digest != revision.ScopeDigest || common.Unmarshal([]byte(revision.ScopeJSON), &scope) != nil {
		return teamVisualProtectionInvalid()
	}
	for _, state := range scope.States {
		if state.StateID == b.Reference.StateID {
			for _, path := range state.ImplementationPaths {
				if teamVisualPathCovers(path, b.OutputPath) {
					return nil
				}
			}
		}
	}
	return teamVisualProtectionClosed()
}

func readTeamVisualCompositionOperationBinding(tx *gorm.DB, op model.TeamToolOperation, admission bool) (*TeamRoleInput, *teamVisualCompositionBinding, error) {
	invalid := teamVisualCompositionError("binding_invalid")
	if op.ToolName != teamVisualCompositionTool || op.RequestJSON == nil {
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
	if row.RunVersion != task.PlanVersion || row.WorkerEpoch != task.WorkerEpoch || grant.RunVersion != task.PlanVersion || grant.WorkerEpoch != task.WorkerEpoch || grant.VisualBindingDigest == "" || op.VisualBindingDigest != grant.VisualBindingDigest {
		return nil, nil, invalid
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil {
		return nil, nil, err
	}
	input, b, err := selectTeamVisualCompositionBinding(*bundle, []byte(*op.RequestJSON))
	if err != nil {
		return nil, nil, err
	}
	if admission && (run.Version != task.PlanVersion || run.WorkerEpoch != task.WorkerEpoch || run.InputSnapshotID != bundle.InputSnapshotID) {
		return nil, nil, invalid
	}
	// Historical outbox facts authenticate the original execution, not a new
	// permission. Current-state authorization remains in admit/Begin/handoff.
	run.Version, run.WorkerEpoch, run.InputSnapshotID = task.PlanVersion, task.WorkerEpoch, bundle.InputSnapshotID
	if b.Scope != teamVisualPixelScopeFor(run, task) || !teamStringContains(bundle.AllowedTools, teamVisualCompositionTool) {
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
	rebuilt, err := buildTeamVisualCompositionBinding(tx, run, task, plan, *envelope, bundle.ReviewTargets, admission)
	if err != nil {
		return nil, nil, err
	}
	canonical, err := teamVisualCompositionCanonical(rebuilt)
	if err != nil || string(canonical) != input.Body {
		return nil, nil, invalid
	}
	if err = validateTeamVisualCompositionGrant(tx, run, task, grant, *b); err != nil {
		return nil, nil, err
	}
	return input, b, nil
}

func validateTeamVisualCompositionOperation(tx *gorm.DB, op model.TeamToolOperation, raw []byte, state string) (json.RawMessage, error) {
	input, b, err := readTeamVisualCompositionOperationBinding(tx, op, state == "admitted")
	if err != nil {
		return nil, err
	}
	if state == "admitted" {
		return nil, nil
	}
	var fields map[string]json.RawMessage
	if len(raw) > teamVisualCompositionResultLimit || common.DecodeJsonStrict(raw, &fields) != nil || fields == nil {
		return nil, teamVisualCompositionError("result_invalid")
	}
	if fields["facts"] == nil {
		if state != "unknown" && state != "canceled" && state != "failed" {
			return nil, teamVisualCompositionError("result_invalid")
		}
		for _, key := range []string{"artifacts", "test_outcome", "acceptance_ids"} {
			if _, exists := fields[key]; exists {
				return nil, teamVisualCompositionError("result_invalid")
			}
		}
		if v, ok := fields["success"]; ok {
			var success bool
			if common.Unmarshal(v, &success) != nil || success {
				return nil, teamVisualCompositionError("result_invalid")
			}
		}
		return nil, nil
	}
	facts, err := parseTeamVisualCompositionResult(raw, *b, input.Digest)
	if err != nil {
		return nil, err
	}
	if (state != "completed" || facts.Status != "completed") && (state != "failed" || facts.Status != "blocked") {
		return nil, teamVisualCompositionError("result_invalid")
	}
	e := facts.Execution
	var start model.TeamToolOperationStart
	if err = tx.Where("operation_id = ?", op.ID).First(&start).Error; err != nil {
		return nil, teamVisualCompositionError("result_invalid")
	}
	if e.OperationID != op.ID || e.GrantID != op.GrantID || e.VisualBindingDigest != op.VisualBindingDigest || e.StartID != start.ID || start.RunID != op.RunID || start.TaskID != op.TaskID || start.GrantID != op.GrantID || start.RequestDigest != op.RequestDigest || start.BindingDigest != op.VisualBindingDigest || start.OwnerKey != b.Scope.OwnerKey || start.ClientInstanceID != b.Scope.ClientInstanceID {
		return nil, teamVisualCompositionError("result_invalid")
	}
	return common.Marshal(facts)
}

func teamVisualCompositionArtifactOperation(tx *gorm.DB, run model.TeamRun, task model.TeamTask, fact TeamRoleEvidenceFact) (*teamVisualCompositionFacts, error) {
	parts := strings.SplitN(fact.Ref, ":", 3)
	if len(parts) != 3 || parts[0] != "artifact" {
		return nil, teamVisualCompositionError("source_unavailable")
	}
	var op model.TeamToolOperation
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ?", parts[1], run.ID, task.ID, "completed").First(&op).Error; err != nil {
		return nil, err
	}
	if op.ToolName != teamVisualCompositionTool {
		return nil, teamVisualCompositionError("source_unavailable")
	}
	raw, err := validateTeamVisualCompositionOperation(tx, op, []byte(op.ResultJSON), op.State)
	if err != nil {
		return nil, err
	}
	var f teamVisualCompositionFacts
	if common.Unmarshal(raw, &f) != nil || f.Composition == nil || f.Status != "completed" || f.Composition.PNGSHA256 != fact.Digest {
		return nil, teamVisualCompositionError("source_unavailable")
	}
	_, b, err := readTeamVisualCompositionOperationBinding(tx, op, false)
	if err != nil {
		return nil, err
	}
	if parts[2] != b.OutputPath {
		return nil, teamVisualCompositionError("source_unavailable")
	}
	return &f, nil
}
