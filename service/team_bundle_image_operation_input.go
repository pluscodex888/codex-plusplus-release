package service

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

type teamImageOperationInputFact struct {
	OperationID   string          `json:"operation_id"`
	ToolName      string          `json:"tool_name"`
	GrantID       string          `json:"grant_id"`
	RequestDigest string          `json:"request_digest"`
	ResultDigest  string          `json:"result_digest"`
	Facts         json.RawMessage `json:"facts"`
}

// Called only for a dependency the consumer may already read. Original role
// results remain independent; measured metadata comes solely from the actual
// completed operation journal, never a summary written by the model.
func (s TeamRunService) prepareImageOperationInput(ctx context.Context, run model.TeamRun, source model.TeamTask) (*TeamRoleInput, error) {
	invalid := teamProtocolError("team_image_operation_evidence_invalid", 409, "image operation dependency has inconsistent provenance")
	if source.RunID != run.ID || source.PlanVersion != run.Version || source.State != "succeeded" && source.State != "handed_off" {
		return nil, invalid
	}
	var result dto.TeamRoleResult
	if common.Unmarshal([]byte(source.ResultJSON), &result) != nil {
		return nil, invalid
	}
	// Inspect referenced IDs as well as task-owned rows. A corrupted operation
	// moved to another task/run must not disappear silently from this input.
	referenced := []string{}
	for _, evidence := range result.Evidence {
		if strings.HasPrefix(evidence.ActualResultRef, "operation:") {
			referenced = append(referenced, strings.TrimPrefix(evidence.ActualResultRef, "operation:"))
		}
	}
	for _, artifact := range result.Deliverables {
		if strings.HasPrefix(artifact.ArtifactRef, "artifact:") {
			parts := strings.SplitN(artifact.ArtifactRef, ":", 3)
			if len(parts) == 3 {
				referenced = append(referenced, parts[1])
			}
		}
	}
	tx := s.DB.WithContext(ctx)
	var operations []model.TeamToolOperation
	if err := tx.Where("task_id = ? OR id IN ?", source.ID, referenced).Order("created_at, id").Find(&operations).Error; err != nil {
		return nil, err
	}
	images := []model.TeamToolOperation{}
	found := map[string]bool{}
	for _, op := range operations {
		found[op.ID] = true
		if !isTeamImageOperation(op.ToolName) {
			if op.ToolName == teamRuntimePageCaptureTool {
				if op.RunID != run.ID || op.TaskID != source.ID {
					return nil, invalid
				}
				if _, err := validateTeamRuntimePageCaptureOperation(tx, op, []byte(op.ResultJSON), op.State); err != nil {
					return nil, err
				}
				continue
			}
			if op.ToolName == teamRuntimeCandidateTool {
				if op.RunID != run.ID || op.TaskID != source.ID {
					return nil, invalid
				}
				if _, err := validateTeamRuntimeCandidateOperation(tx, op, []byte(op.ResultJSON), op.State); err != nil {
					return nil, err
				}
				continue
			}
			if op.ToolName == teamVisualCompositionTool {
				if op.RunID != run.ID || op.TaskID != source.ID {
					return nil, invalid
				}
				if _, err := validateTeamVisualCompositionOperation(tx, op, []byte(op.ResultJSON), op.State); err != nil {
					return nil, err
				}
				continue
			}
			if op.ToolName == teamVisualPixelTool {
				if op.RunID != run.ID || op.TaskID != source.ID {
					return nil, invalid
				}
				if _, err := validateTeamVisualPixelOperation(tx, op, []byte(op.ResultJSON), op.State); err != nil {
					return nil, err
				}
				continue
			}
			if op.ToolName == teamTaskFileTool {
				if op.RunID != run.ID || op.TaskID != source.ID {
					return nil, invalid
				}
				if _, err := validateTeamTaskFileOperation(tx, op, []byte(op.ResultJSON), op.State); err != nil {
					return nil, err
				}
				continue
			}
			if op.ToolName == TeamCommandTestTool {
				if op.RunID != run.ID || op.TaskID != source.ID {
					return nil, invalid
				}
				if _, _, err := deriveTeamCommandTestAcceptance(tx, op, source.ID); err != nil {
					return nil, err
				}
				continue
			}
			if op.ToolName == teamImageVerificationTool {
				if op.RunID != run.ID || op.TaskID != source.ID {
					return nil, invalid
				}
				if _, err := validateTeamImageVerificationJournal(tx, op, []byte(op.ResultJSON), op.State); err != nil {
					return nil, err
				}
				continue
			}
			if op.RequestJSON != nil {
				if isTeamContextOutputTool(op.ToolName) && op.RunID == run.ID && op.TaskID == source.ID {
					if _, err := validateTeamContextOutputOperation(tx, op, []byte(op.ResultJSON), op.State); err != nil {
						return nil, err
					}
					continue
				}
				return nil, invalid
			}
			continue
		}
		if op.RunID != run.ID || op.TaskID != source.ID {
			return nil, invalid
		}
		images = append(images, op)
	}
	for _, id := range referenced {
		if !found[id] {
			return nil, invalid
		}
	}
	if len(images) == 0 {
		return nil, nil
	} // No new input or bundle bytes for ordinary tools.
	bundle, row, err := readTeamBundle(tx, run, source)
	if err != nil {
		return nil, err
	}
	var submission model.TeamRoleSubmission
	if err = tx.Where("run_id = ? AND task_id = ?", run.ID, source.ID).First(&submission).Error; err != nil {
		return nil, err
	}
	state := "locally_committed"
	if source.State == "succeeded" {
		state = "accepted"
	}
	digest, err := TeamJSONDigest([]byte(submission.ResultJSON))
	if err != nil || submission.State != state || submission.BundleID != row.ID || digest != submission.ResultDigest || digest != source.ResultDigest {
		return nil, invalid
	}
	facts, err := teamRoleFacts(tx, source, *bundle)
	if err != nil {
		return nil, err
	}
	byOperation := map[string]TeamRoleEvidenceFact{}
	for _, fact := range facts {
		if fact.Kind == "tool_result" && len(fact.ImageFacts) > 0 {
			byOperation[fact.Ref] = fact
		}
	}
	items := []teamImageOperationInputFact{}
	for _, op := range images {
		var grant model.TeamGrant
		if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", op.GrantID, run.ID, source.ID).First(&grant).Error; err != nil {
			return nil, invalid
		}
		if grant.RunVersion != row.RunVersion || grant.WorkerEpoch != row.WorkerEpoch {
			return nil, invalid
		}
		if op.State != "completed" {
			continue
		} // Failed/canceled facts cannot become outputs.
		fact, ok := byOperation["operation:"+op.ID]
		if !ok || fact.Version != op.ResultDigest || fact.TaskID != source.ID || fact.InputSnapshotID != bundle.InputSnapshotID {
			return nil, invalid
		}
		items = append(items, teamImageOperationInputFact{OperationID: op.ID, ToolName: op.ToolName, GrantID: op.GrantID, RequestDigest: op.RequestDigest, ResultDigest: op.ResultDigest, Facts: fact.ImageFacts})
	}
	if len(items) == 0 {
		return nil, nil
	}
	body, err := common.Marshal(struct {
		Schema             string                        `json:"schema"`
		RunID              string                        `json:"run_id"`
		SourceTaskID       string                        `json:"source_task_id"`
		SourceResultDigest string                        `json:"source_result_digest"`
		InputSnapshotID    string                        `json:"input_snapshot_id"`
		Operations         []teamImageOperationInputFact `json:"operations"`
	}{"team-image-operation-input/v1", run.ID, source.ID, source.ResultDigest, bundle.InputSnapshotID, items})
	if err != nil {
		return nil, err
	}
	inputDigest := TeamBytesDigest(body)
	return &TeamRoleInput{Key: "image_operations_" + source.TaskKey, Source: "task:" + source.TaskKey, Version: inputDigest, State: "loaded", Body: string(body), Digest: inputDigest}, nil
}
