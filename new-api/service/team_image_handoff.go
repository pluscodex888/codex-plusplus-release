package service

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func imageArtifactView(row model.TeamImageArtifact, task model.TeamTask, bundle TeamRoleBundle) dto.TeamImageArtifactView {
	return dto.TeamImageArtifactView{ID: row.ID, RunID: row.RunID, TaskID: row.TaskID, ModelStepID: row.StepID, GrantID: row.GrantID, Model: task.Model, Ordinal: row.Ordinal, ResponseDigest: row.ResponseDigest, SourceKind: row.SourceKind, SourceDigest: row.SourceDigest, State: row.State, LocalCommitID: row.LocalCommitID, LocalPath: row.LocalPath, SHA256: row.LocalSHA256, SizeBytes: row.LocalSize, MimeType: row.LocalMimeType, AcceptanceIDs: bundle.AcceptanceIDs}
}

// Verify both representations: the original terminal identity belongs to the
// manifest, while its metadata-only storage has an independent integrity hash.
func readTeamImageStepArtifacts(tx *gorm.DB, run model.TeamRun, task model.TeamTask, step model.TeamModelStep) ([]model.TeamImageArtifact, error) {
	invalid := teamProtocolError("team_image_evidence_invalid", 409, "complete image delivery evidence is inconsistent")
	digest, err := TeamJSONDigest([]byte(step.ResponseJSON))
	if task.RoleKey != model.TeamRoleArt || step.State != "completed" || step.RunID != run.ID || step.TaskID != task.ID || step.GrantID == "" || !teamSHA256Digest(step.ResponseDigest) || err != nil || digest != step.StoredResponseDigest {
		return nil, invalid
	}
	var attempt model.TeamRoleRelayAttempt
	if err := tx.Where("id = ? AND run_id = ?", step.ID, run.ID).First(&attempt).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, invalid
		}
		return nil, err
	}
	if attempt.ClaimID == "" || attempt.WireProtocol != "images" || !teamSHA256Digest(attempt.WireDigest) {
		return nil, invalid
	}
	requestDigest, err := TeamJSONDigest([]byte(step.RequestJSON))
	if err != nil || requestDigest != step.RequestDigest {
		return nil, invalid
	}
	var request dto.ImageRequest
	if common.Unmarshal([]byte(step.RequestJSON), &request) != nil {
		return nil, invalid
	}
	expectedCount := uint(1)
	if request.N != nil {
		expectedCount = *request.N
	}
	if expectedCount < 1 || expectedCount > dto.MaxImageN {
		return nil, invalid
	}
	var metadata struct {
		Data []struct {
			URL string `json:"url"`
			SHA string `json:"b64_json_sha256"`
		} `json:"data"`
		URL string `json:"url"`
	}
	if common.Unmarshal([]byte(step.ResponseJSON), &metadata) != nil {
		return nil, invalid
	}
	if len(metadata.Data) == 0 && metadata.URL != "" {
		metadata.Data = append(metadata.Data, struct {
			URL string `json:"url"`
			SHA string `json:"b64_json_sha256"`
		}{URL: metadata.URL})
	}
	var rows []model.TeamImageArtifact
	if err := tx.Where("step_id = ?", step.ID).Order("ordinal asc, id asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 || len(rows) != len(metadata.Data) || uint(len(rows)) != expectedCount {
		return nil, invalid
	}
	for i, row := range rows {
		if row.OwnerKey != run.OwnerKey || row.RunID != run.ID || row.TaskID != task.ID || row.GrantID != step.GrantID || row.Ordinal != i || row.ResponseDigest != step.ResponseDigest {
			return nil, invalid
		}
		source := metadata.Data[i]
		if row.SourceKind == "base64" {
			if source.SHA != row.SourceDigest || !teamSHA256Digest(source.SHA) {
				return nil, invalid
			}
		} else if row.SourceKind == "url" {
			if source.URL != row.SourceURL || row.SourceDigest != TeamBytesDigest([]byte(source.URL)) || source.URL == "" {
				return nil, invalid
			}
		} else {
			return nil, invalid
		}
		if row.State != "terminal_pending" && row.State != "staged" {
			return nil, invalid
		}
		if row.State == "staged" && (row.LocalCommitID == "" || row.LocalPath == "" || row.LocalSize <= 0 || !teamSHA256Digest(row.LocalSHA256) || row.LocalMimeType == "" || row.SourceKind == "base64" && row.LocalSHA256 != row.SourceDigest) {
			return nil, invalid
		}
	}
	return rows, nil
}

func teamImageRoleResult(tx *gorm.DB, run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle, step model.TeamModelStep) (*dto.TeamImageRoleResultView, error) {
	rows, err := readTeamImageStepArtifacts(tx, run, task, step)
	if err != nil {
		return nil, err
	}
	view := &dto.TeamImageRoleResultView{TaskID: task.ID, ModelStepID: step.ID, GrantID: step.GrantID, Result: dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: model.TeamRoleArt, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "Image artifacts were durably staged for independent review.", NextRecipient: bundle.Responsibility.AcceptanceOwner}}
	artifacts := make([]dto.TeamImageArtifactView, 0, len(rows))
	for _, row := range rows {
		if row.State != "staged" {
			return nil, nil
		}
		ref := "image-artifact:" + row.ID
		view.Result.Deliverables = append(view.Result.Deliverables, dto.TeamRoleDeliverable{ArtifactRef: ref, Digest: row.LocalSHA256, Status: "draft", AcceptanceIDs: bundle.AcceptanceIDs})
		view.Result.Evidence = append(view.Result.Evidence, dto.TeamRoleEvidence{Source: "image_manifest", Version: row.ResponseDigest, ActualResultRef: ref})
		artifacts = append(artifacts, imageArtifactView(row, task, bundle))
	}
	body, err := common.Marshal(map[string]any{"schema": "team-image-delivery/v1", "task_id": task.ID, "model_step_id": step.ID, "artifacts": artifacts})
	if err != nil {
		return nil, err
	}
	view.HistoryItem, err = common.Marshal(map[string]any{"id": "image_delivery_" + step.ID, "type": "message", "role": "assistant", "content": []map[string]string{{"type": "output_text", "text": string(body)}}})
	return view, err
}

func validateTeamRoleTerminal(tx *gorm.DB, run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle, step model.TeamModelStep, raw []byte) error {
	denied := teamProtocolError("team_role_terminal_required", 409, "role result requires the matching complete model response")
	if task.RoleKey != model.TeamRoleArt {
		if teamStepContainsJSON(step, raw) {
			return nil
		}
		return denied
	}
	view, err := teamImageRoleResult(tx, run, task, bundle, step)
	if err != nil {
		return err
	}
	if view == nil {
		return denied
	}
	want, err := common.Marshal(view.Result)
	if err != nil {
		return err
	}
	a, e1 := TeamJSONDigest(want)
	b, e2 := TeamJSONDigest(raw)
	if e1 != nil || e2 != nil || a != b {
		return denied
	}
	return nil
}

// Only art tasks query image journals; ordinary runs retain their original
// read path and do not acquire any new image dependency.
func (s TeamRunService) ImageDeliveryProjection(ctx context.Context, owner TeamOwner, runID string) ([]dto.TeamImageArtifactView, []dto.TeamImageRoleResultView, error) {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, nil, err
	}
	var tasks []model.TeamTask
	if err = s.DB.WithContext(ctx).Where("run_id = ? AND role_key = ?", runID, model.TeamRoleArt).Order("created_at, id").Find(&tasks).Error; err != nil {
		return nil, nil, err
	}
	artifacts := []dto.TeamImageArtifactView{}
	results := []dto.TeamImageRoleResultView{}
	for _, task := range tasks {
		var steps []model.TeamModelStep
		if err = s.DB.WithContext(ctx).Where("run_id = ? AND task_id = ? AND state = ?", runID, task.ID, "completed").Order("sequence").Find(&steps).Error; err != nil {
			return nil, nil, err
		}
		if len(steps) == 0 {
			continue
		}
		var bundleRow model.TeamRoleBundleRecord
		if err = s.DB.WithContext(ctx).Where("task_id = ? AND run_id = ?", task.ID, runID).First(&bundleRow).Error; err != nil {
			return nil, nil, err
		}
		bundle, e := decodeTeamRoleBundle(bundleRow)
		if e != nil {
			return nil, nil, e
		}
		for _, step := range steps {
			rows, e := readTeamImageStepArtifacts(s.DB.WithContext(ctx), *run, task, step)
			if e != nil {
				return nil, nil, e
			}
			for _, row := range rows {
				artifacts = append(artifacts, imageArtifactView(row, task, *bundle))
			}
			view, e := teamImageRoleResult(s.DB.WithContext(ctx), *run, task, *bundle, step)
			if e != nil {
				return nil, nil, e
			}
			if view != nil {
				results = append(results, *view)
			}
		}
	}
	return artifacts, results, nil
}

func teamImageHistoryItem(tx *gorm.DB, step model.TeamModelStep) (json.RawMessage, error) {
	var run model.TeamRun
	var task model.TeamTask
	var row model.TeamRoleBundleRecord
	for _, q := range []struct {
		target any
		where  string
		args   []any
	}{{&run, "id = ?", []any{step.RunID}}, {&task, "id = ? AND run_id = ?", []any{step.TaskID, step.RunID}}, {&row, "task_id = ? AND run_id = ?", []any{step.TaskID, step.RunID}}} {
		if err := tx.Where(q.where, q.args...).First(q.target).Error; err != nil {
			return nil, err
		}
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil {
		return nil, err
	}
	view, err := teamImageRoleResult(tx, run, task, *bundle, step)
	if err != nil {
		return nil, err
	}
	if view == nil {
		return nil, teamProtocolError("team_history_incomplete", 409, "image files have not been durably acknowledged")
	}
	return view.HistoryItem, nil
}
