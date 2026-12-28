package service

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func selectTeamVisualPixelBinding(bundle TeamRoleBundle, raw []byte) (*TeamRoleInput, *teamVisualPixelBinding, error) {
	var args teamVisualPixelArgs
	if decodeTeamVisualPixelJSON(raw, 256, &args) != nil || !teamVisualPixelSHA(args.BindingDigest) {
		return nil, nil, teamVisualPixelError("request_invalid")
	}
	var selected *TeamRoleInput
	var binding *teamVisualPixelBinding
	for _, input := range bundle.Inputs {
		if input.Key != teamVisualPixelInputPrefix+args.BindingDigest {
			continue
		}
		if selected != nil || input.State != "loaded" || input.Digest != args.BindingDigest || input.Version != args.BindingDigest || input.Digest != TeamBytesDigest([]byte(input.Body)) {
			return nil, nil, teamVisualPixelError("binding_invalid")
		}
		b, err := parseTeamVisualPixelBinding([]byte(input.Body))
		if err != nil {
			return nil, nil, err
		}
		if input.Source != b.SpecOrigin.InputRef || b.Scope.RunID != bundle.RunID || b.Scope.TaskID != bundle.TaskID || b.Scope.ProjectID != bundle.ProjectID || b.Scope.InputSnapshotID != bundle.InputSnapshotID || b.Scope.WorkspaceEpoch != bundle.WorkspaceEpoch || b.Scope.RoleKey != bundle.RoleSnapshot.RoleKey {
			return nil, nil, teamVisualPixelError("binding_invalid")
		}
		copy := input
		selected = &copy
		binding = b
	}
	if selected == nil {
		return nil, nil, teamVisualPixelError("request_invalid")
	}
	return selected, binding, nil
}

func readTeamVisualPixelOperationBinding(tx *gorm.DB, op model.TeamToolOperation, admission bool) (*TeamRoleInput, *teamVisualPixelBinding, error) {
	invalid := teamVisualPixelError("binding_invalid")
	if op.ToolName != teamVisualPixelTool || op.RequestJSON == nil {
		return nil, nil, invalid
	}
	digest, err := TeamJSONDigest([]byte(*op.RequestJSON))
	if err != nil || digest != op.RequestDigest {
		return nil, nil, invalid
	}
	if op.ResultDigest != "" {
		resultDigest, e := TeamJSONDigest([]byte(op.ResultJSON))
		if e != nil || resultDigest != op.ResultDigest {
			return nil, nil, invalid
		}
	}
	var row model.TeamRoleBundleRecord
	var grant model.TeamGrant
	var task model.TeamTask
	var run model.TeamRun
	for _, q := range []struct {
		dest  any
		where string
		args  []any
	}{
		{&row, "task_id = ? AND run_id = ?", []any{op.TaskID, op.RunID}},
		{&grant, "id = ? AND task_id = ? AND run_id = ?", []any{op.GrantID, op.TaskID, op.RunID}},
		{&task, "id = ? AND run_id = ?", []any{op.TaskID, op.RunID}},
		{&run, "id = ?", []any{op.RunID}},
	} {
		if err = tx.Where(q.where, q.args...).First(q.dest).Error; err != nil {
			return nil, nil, teamVisualPixelSourceError(err)
		}
	}
	if row.RunVersion != task.PlanVersion || row.WorkerEpoch != task.WorkerEpoch || row.RunVersion != grant.RunVersion || row.WorkerEpoch != grant.WorkerEpoch {
		return nil, nil, invalid
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil {
		return nil, nil, err
	}
	input, b, err := selectTeamVisualPixelBinding(*bundle, []byte(*op.RequestJSON))
	if err != nil {
		return nil, nil, err
	}
	if admission && (run.Version != task.PlanVersion || run.WorkerEpoch != task.WorkerEpoch || run.InputSnapshotID != bundle.InputSnapshotID) {
		return nil, nil, invalid
	}
	// Historical results authenticate the original bundle; no current lease is
	// manufactured by assigning these local comparison coordinates.
	run.Version, run.WorkerEpoch, run.InputSnapshotID = task.PlanVersion, task.WorkerEpoch, bundle.InputSnapshotID
	if b.Scope != teamVisualPixelScopeFor(run, task) || !teamStringContains(bundle.AllowedTools, teamVisualPixelTool) {
		return nil, nil, invalid
	}
	if err = validateTeamVisualPixelTeam(tx, run); err != nil {
		return nil, nil, err
	}
	if err = validateTeamVisualPixelBindingSources(tx, run, task, *bundle, *b, admission); err != nil {
		return nil, nil, err
	}
	return input, b, nil
}

func validateTeamVisualPixelBindingSources(tx *gorm.DB, run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle, b teamVisualPixelBinding, admission bool) error {
	invalid := teamVisualPixelError("source_unavailable")
	source, submission, original, err := readTeamVisualPixelSource(tx, run, b.Actual.TaskID)
	if err != nil {
		return err
	}
	if original.Digest != b.SpecOrigin.SourceBundleDigest || original.InputSnapshotID != b.SpecOrigin.ContextReceiptID {
		return invalid
	}
	file, err := teamVisualPixelOriginalSpec(tx, run, *source, *original, teamPixelPlannedInput(b.SpecOrigin.InputRef))
	if err != nil {
		return err
	}
	if *file != b.Spec {
		return invalid
	}
	spec, err := parseTeamVisualPixelSpec([]byte(file.Body))
	if err != nil {
		return err
	}
	actual, err := readTeamVisualPixelActual(tx, run, *source, *submission, *original, *spec, b.Actual.Access)
	if err != nil {
		return err
	}
	if *actual != b.Actual {
		return invalid
	}
	reference, err := readTeamVisualPixelReference(tx, run, *spec)
	if err != nil {
		return err
	}
	if *reference != b.Reference {
		return invalid
	}
	dependency := source.ID
	if b.ReviewTarget != nil {
		dependency = b.ReviewTarget.TaskID
		target, targetSubmission, targetBundle, err := readTeamVisualPixelSource(tx, run, dependency)
		if err != nil {
			return err
		}
		if *teamVisualPixelReviewTargetFor(*target, *targetSubmission, *targetBundle) != *b.ReviewTarget || target.AcceptanceOwner != task.RoleKey {
			return invalid
		}
		matched := false
		for _, r := range bundle.ReviewTargets {
			if r.TaskID == target.ID && r.SubmissionID == targetSubmission.ID && r.ResultDigest == targetSubmission.ResultDigest {
				matched = true
			}
		}
		if !matched {
			return invalid
		}
		if target.PlanVersion != task.PlanVersion {
			if _, _, err = readTeamReviewSourceBundle(tx, run, task, *target); err != nil {
				return teamVisualPixelSourceError(err)
			}
		}
		if admission && (target.State != "handed_off" || targetSubmission.State != "locally_committed") {
			return invalid
		}
		rules, err := teamVisualPixelAcceptanceRules(*target, *targetBundle, b.Spec)
		if err != nil {
			return err
		}
		if !sameTeamVisualPixelValue(rules, b.AcceptanceRules) {
			return invalid
		}
		if b.ReplayOrigin != nil {
			var op model.TeamToolOperation
			if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", b.ReplayOrigin.OperationID, run.ID, target.ID).First(&op).Error; err != nil {
				return teamVisualPixelSourceError(err)
			}
			if op.ToolName != teamVisualPixelTool || op.State != "completed" || op.ResultDigest != b.ReplayOrigin.ResultDigest || op.RequestJSON == nil {
				return invalid
			}
			// Inspect the original frozen discriminator before recursion; only a
			// non-replayed lead-art operation may ever enter this one level.
			oldInput, old, err := selectTeamVisualPixelBinding(*targetBundle, []byte(*op.RequestJSON))
			if err != nil {
				return err
			}
			if old.ReplayOrigin != nil || old.ReviewTarget != nil || old.Scope.RoleKey != model.TeamRoleLeadArt || old.Actual.Access != "accepted_dependency" {
				return invalid
			}
			if _, _, err = readTeamVisualPixelOperationBinding(tx, op, false); err != nil {
				return err
			}
			facts, err := parseTeamVisualPixelResult([]byte(op.ResultJSON), *old, oldInput.Digest)
			if err != nil || facts.Status != "equal" && facts.Status != "different" || oldInput.Digest != b.ReplayOrigin.BindingDigest {
				return invalid
			}
			oldActual := old.Actual
			oldActual.Access = "assigned_review"
			if oldActual != b.Actual || old.Reference != b.Reference || old.Spec != b.Spec || old.SpecOrigin != b.SpecOrigin {
				return invalid
			}
			// Revalidate the original submitted citation and its uniqueness.
			rebuilt, err := (TeamRunService{DB: tx}).replayTeamVisualPixelBinding(tx.Statement.Context, run, task, *target, *targetSubmission, *targetBundle)
			if err != nil || !sameTeamVisualPixelValue(rebuilt, &b) {
				if err != nil {
					return err
				}
				return invalid
			}
		}
	} else if admission && (source.State != "succeeded" || submission.State != "accepted") {
		return invalid
	}
	var edges int64
	if err = tx.Model(&model.TeamTaskDependency{}).Where("run_id = ? AND task_id = ? AND depends_on_id = ?", run.ID, task.ID, dependency).Count(&edges).Error; err != nil {
		return err
	}
	if edges != 1 {
		return invalid
	}
	return nil
}

func validateTeamVisualPixelOperation(tx *gorm.DB, op model.TeamToolOperation, raw []byte, state string) (json.RawMessage, error) {
	input, b, err := readTeamVisualPixelOperationBinding(tx, op, state == "admitted")
	if err != nil {
		return nil, err
	}
	if state == "admitted" {
		return nil, nil
	}
	if state != "completed" {
		var fields map[string]json.RawMessage
		if len(raw) > teamVisualPixelResultLimit || common.DecodeJsonStrict(raw, &fields) != nil || fields == nil {
			return nil, teamVisualPixelError("result_invalid")
		}
		// A post-read cancellation may retain its actual complete measurement
		// in unknown history; it remains non-authoritative for acceptance.
		if state == "unknown" && fields["facts"] != nil {
			facts, err := parseTeamVisualPixelResult(raw, *b, input.Digest)
			if err != nil {
				return nil, err
			}
			return teamVisualPixelFactsRaw(facts)
		}
		for _, key := range []string{"facts", "artifacts", "test_outcome", "acceptance_ids"} {
			if _, ok := fields[key]; ok {
				return nil, teamVisualPixelError("result_invalid")
			}
		}
		if value, ok := fields["success"]; ok {
			var success bool
			if common.Unmarshal(value, &success) != nil || success {
				return nil, teamVisualPixelError("result_invalid")
			}
		}
		return nil, nil
	}
	facts, err := parseTeamVisualPixelResult(raw, *b, input.Digest)
	if err != nil {
		return nil, err
	}
	return teamVisualPixelFactsRaw(facts)
}

func teamVisualPixelBindingReserved(key string) bool {
	return strings.HasPrefix(key, teamVisualPixelInputPrefix)
}

func teamPixelPlannedInput(ref string) dto.TeamPlannedInputBinding {
	return dto.TeamPlannedInputBinding{Key: teamVisualPixelSpecKey, Ref: ref}
}
