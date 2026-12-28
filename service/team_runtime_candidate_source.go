package service

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// A current authenticated document supplies bytes, while the original fixed
// write and acknowledged submission supply provenance. Neither alone suffices.
func readTeamRuntimeCandidateSource(tx *gorm.DB, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, reviews []TeamRoleReviewTarget, declared dto.TeamPlannedInputBinding, key string, file teamVisualPixelSpecFile, admission bool) (*teamRuntimeCandidateSource, error) {
	invalid := teamRuntimeCandidateError("source_unavailable")
	// Restrict resolution to the designated source input, not an unrelated
	// same-key dependency elsewhere in the accepted plan.
	selection := plan
	selection.InputBindings = []dto.TeamPlannedInputBinding{declared}
	source, err := teamVisualCompositionSourceTask(tx, run, task, selection, key)
	if err != nil {
		return nil, err
	}
	source, submission, bundle, err := readTeamVisualPixelSource(tx, run, source.ID)
	if err != nil {
		return nil, err
	}
	if _, err = teamVisualExecutionEnvelope(tx, run, bundle.InputSnapshotID); err != nil {
		return nil, err
	}
	access := "accepted_dependency"
	matched := false
	for _, review := range reviews {
		if review.TaskID != source.ID {
			continue
		}
		if matched || review.SubmissionID != submission.ID || review.ResultDigest != submission.ResultDigest || review.RoleKey != source.RoleKey || string(review.Result) != string(submission.ResultJSON) {
			return nil, invalid
		}
		matched = true
	}
	if matched {
		access = "assigned_review"
		if source.AcceptanceOwner != task.RoleKey || admission && (source.State != "handed_off" || submission.State != "locally_committed") {
			return nil, invalid
		}
		if source.PlanVersion != task.PlanVersion {
			if _, _, err = readTeamReviewSourceBundle(tx, run, task, *source); err != nil {
				return nil, err
			}
		}
	} else {
		if source.State != "succeeded" || submission.State != "accepted" {
			return nil, invalid
		}
		if _, _, _, err = readTeamAcceptedSourceProof(tx, run, source.ID); err != nil {
			return nil, err
		}
	}
	var report dto.TeamRoleResult
	if common.DecodeJsonStrict([]byte(submission.ResultJSON), &report) != nil || report.TaskID != source.ID || report.InputSnapshotID != bundle.InputSnapshotID {
		return nil, invalid
	}
	var selected *teamRuntimeCandidateProducer
	for _, delivery := range report.Deliverables {
		parts := strings.SplitN(delivery.ArtifactRef, ":", 3)
		if len(parts) != 3 || parts[0] != "artifact" || parts[2] != file.Path {
			continue
		}
		if selected != nil || delivery.Digest != file.SHA256 {
			return nil, invalid
		}
		var op model.TeamToolOperation
		if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", parts[1], run.ID, source.ID).First(&op).Error; err != nil {
			return nil, err
		}
		if op.State != "completed" || !isTeamContextOutputTool(op.ToolName) || !teamStringContains(bundle.AllowedTools, op.ToolName) || !teamContextOutputWriteAllowed(file.Path, bundle.WritePaths) {
			return nil, invalid
		}
		var grant model.TeamGrant
		if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", op.GrantID, run.ID, source.ID).First(&grant).Error; err != nil {
			return nil, err
		}
		if grant.RunVersion != source.PlanVersion || grant.WorkerEpoch != source.WorkerEpoch {
			return nil, invalid
		}
		digest, e := TeamJSONDigest([]byte(op.ResultJSON))
		if e != nil || digest != op.ResultDigest {
			return nil, invalid
		}
		cited := false
		for _, evidence := range report.Evidence {
			if evidence.ActualResultRef == "operation:"+op.ID {
				if evidence.Source != "tool_journal" || evidence.Version != digest {
					return nil, invalid
				}
				cited = true
			}
		}
		if !cited || !teamVisualPixelSHA(op.RequestDigest) {
			return nil, invalid
		}
		if op.RequestJSON != nil {
			d, e := TeamJSONDigest([]byte(*op.RequestJSON))
			if e != nil || d != op.RequestDigest {
				return nil, invalid
			}
			var request teamContextOutputWrite
			if common.DecodeJsonStrict([]byte(*op.RequestJSON), &request) != nil || request.Path != file.Path || request.Content == nil || *request.Content != file.Body {
				return nil, invalid
			}
		}
		if err = validateTeamRuntimeCandidateFixedWrite(op, file); err != nil {
			return nil, err
		}
		selected = &teamRuntimeCandidateProducer{Kind: "fixed_file_write", OperationID: op.ID, ToolName: op.ToolName, GrantID: op.GrantID, RequestDigest: op.RequestDigest, ResultDigest: op.ResultDigest, ArtifactRef: delivery.ArtifactRef, SHA256: file.SHA256, SizeBytes: int64(len(file.Body))}
	}
	if selected == nil {
		return nil, invalid
	}
	return &teamRuntimeCandidateSource{InputKey: teamRuntimeCandidateSourceKey, InputRef: declared.Ref, RunID: run.ID, TaskID: source.ID, TaskKey: source.TaskKey, RoleKey: source.RoleKey, PlanVersion: source.PlanVersion, WorkerEpoch: source.WorkerEpoch, InputSnapshotID: bundle.InputSnapshotID, SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, SourceBundleDigest: bundle.Digest, AcceptanceOwner: source.AcceptanceOwner, Access: access, ManifestProducer: *selected}, nil
}

func validateTeamRuntimeCandidateFixedWrite(op model.TeamToolOperation, file teamVisualPixelSpecFile) error {
	invalid := teamRuntimeCandidateError("source_unavailable")
	raw := []byte(op.ResultJSON)
	if !teamRuntimeCaptureIntegerTokens(raw) || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil {
		return invalid
	}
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
		if common.DecodeJsonStrict(raw, &result) != nil || !result.Success || result.ExitCode == nil || *result.ExitCode != 0 || common.GetJsonType(result.ContentItems) != "array" || len(result.Artifacts) != 1 {
			return invalid
		}
		a := result.Artifacts[0]
		if a.Path != file.Path || a.Digest != file.SHA256 || a.State != "completed" {
			return invalid
		}
	} else if op.ToolName == "create_file" {
		var result struct {
			Creation struct {
				Path    string `json:"path"`
				Kind    string `json:"kind"`
				Created bool   `json:"created"`
				SHA256  string `json:"sha256"`
				Bytes   *int64 `json:"bytes"`
			} `json:"creation"`
		}
		if common.DecodeJsonStrict(raw, &result) != nil || result.Creation.Path != file.Path || result.Creation.Kind != "file" || !result.Creation.Created || result.Creation.SHA256 != file.SHA256 || result.Creation.Bytes == nil || *result.Creation.Bytes != int64(len(file.Body)) {
			return invalid
		}
	} else {
		return invalid
	}
	return nil
}

// Ordinary fixed create_file returns creation, not an artifacts array. Expose
// that actual immutable fact for role delivery without registering a document.
func teamFixedCreatedArtifact(tx *gorm.DB, op model.TeamToolOperation, task model.TeamTask, bundle TeamRoleBundle) (*teamContextOutputArtifact, error) {
	if op.ToolName != "create_file" || op.State != "completed" {
		return nil, nil
	}
	var fields map[string]json.RawMessage
	if common.Unmarshal([]byte(op.ResultJSON), &fields) != nil {
		return nil, teamRuntimeCandidateError("source_unavailable")
	}
	if _, exists := fields["creation"]; !exists {
		return nil, nil
	}
	invalid := teamRuntimeCandidateError("source_unavailable")
	// Legacy create operations may describe a directory or a refused creation.
	// They are still journal facts, but cannot become a delivered file artifact.
	var summary struct {
		Kind    string `json:"kind"`
		Created *bool  `json:"created"`
	}
	if common.Unmarshal(fields["creation"], &summary) != nil {
		return nil, invalid
	}
	if summary.Kind == "directory" || summary.Created != nil && !*summary.Created {
		return nil, nil
	}
	var result struct {
		Creation struct {
			Path    string `json:"path"`
			Kind    string `json:"kind"`
			Created bool   `json:"created"`
			SHA256  string `json:"sha256"`
			Bytes   *int64 `json:"bytes"`
		} `json:"creation"`
	}
	raw := []byte(op.ResultJSON)
	if !teamRuntimeCaptureIntegerTokens(raw) || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.DecodeJsonStrict(raw, &result) != nil {
		return nil, invalid
	}
	c := result.Creation
	if c.Kind != "file" || !c.Created || !validTeamVerificationPath(c.Path) || !teamVisualPixelSHA(c.SHA256) || c.Bytes == nil || *c.Bytes < 0 || *c.Bytes > teamVisualSafeInteger || !teamStringContains(bundle.AllowedTools, op.ToolName) || !teamContextOutputWriteAllowed(c.Path, bundle.WritePaths) {
		return nil, invalid
	}
	var grant model.TeamGrant
	var row model.TeamRoleBundleRecord
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ?", op.GrantID, task.RunID, task.ID).First(&grant).Error; err != nil {
		return nil, err
	}
	if err := tx.Where("run_id = ? AND task_id = ?", task.RunID, task.ID).First(&row).Error; err != nil {
		return nil, err
	}
	if op.TaskID != task.ID || op.RunID != task.RunID || grant.RunVersion != task.PlanVersion || grant.WorkerEpoch != task.WorkerEpoch || row.RunVersion != task.PlanVersion || row.WorkerEpoch != task.WorkerEpoch || row.Digest != bundle.Digest {
		return nil, invalid
	}
	if op.RequestJSON != nil {
		var request teamContextOutputWrite
		d, e := TeamJSONDigest([]byte(*op.RequestJSON))
		if e != nil || d != op.RequestDigest || common.DecodeJsonStrict([]byte(*op.RequestJSON), &request) != nil || request.Path != c.Path || request.Content == nil || TeamBytesDigest([]byte(*request.Content)) != c.SHA256 || int64(len(*request.Content)) != *c.Bytes {
			return nil, invalid
		}
	}
	return &teamContextOutputArtifact{Path: c.Path, Digest: c.SHA256, Bytes: int(*c.Bytes)}, nil
}
