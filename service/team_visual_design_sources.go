package service

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func teamVisualSourceUnavailable() error {
	return teamProtocolError("team_visual_design_source_unavailable", 409, "complete visual design source evidence is unavailable")
}

// Do not expose whether a source ID belongs to another owner, is absent, or
// has incomplete facts. Storage errors remain retryable infrastructure errors.
func teamVisualSourceReadError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return teamVisualSourceUnavailable()
	}
	return err
}

// ReadSources resolves only the exact references of a stored immutable
// candidate. It does not stage/download files, create facts, reauthorize an old
// grant, or claim a design was displayed/approved. Historical facts survive
// normal grant retirement, task completion and subsequent run versions.
func (s TeamVisualDesignCandidateService) ReadSources(ctx context.Context, owner TeamOwner, runID, candidateID string) (*dto.TeamVisualDesignSources, error) {
	var result *dto.TeamVisualDesignSources
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		reader := TeamVisualDesignCandidateService{DB: tx}
		candidate, err := reader.Read(ctx, owner, runID, candidateID)
		if err != nil {
			return err
		}
		run, err := reader.readOwnedRun(tx, owner, runID)
		if err != nil {
			return err
		}
		manifest, _, err := ValidateTeamVisualDesignManifest([]byte(candidate.ManifestRaw), teamVisualCandidateScope(*run))
		if err != nil {
			return err
		}
		view := &dto.TeamVisualDesignSources{Schema: "team-visual-design-sources/v1", CandidateID: candidate.CandidateID, ManifestRawSHA256: candidate.RawSHA256, ManifestDigest: candidate.Digest, InputSnapshotID: candidate.InputSnapshotID, GoalAnchorDigest: manifest.GoalAnchorDigest, Scope: manifest.Scope, Images: make([]dto.TeamVisualDesignSource, 0, len(manifest.Images))}
		for _, image := range manifest.Images {
			var source *dto.TeamVisualDesignSource
			if strings.HasPrefix(image.ArtifactRef, "image-artifact:") {
				source, err = resolveTeamVisualImageArtifact(tx, *run, image)
			} else {
				source, err = resolveTeamVisualImageOperation(tx, *run, image)
			}
			if err != nil {
				return err // No partial list or silent omission.
			}
			view.Images = append(view.Images, *source)
		}
		result = view
		return nil
	})
	return result, err
}

// A reference may come from an older run in this same owned project and
// physical workspace epoch. Its original snapshot/bundle/grant tuple is used,
// never the current run version or latest client connection as a substitute.
func readTeamVisualSourceAuthority(tx *gorm.DB, candidateRun model.TeamRun, runID, taskID, grantID string) (*model.TeamRun, *model.TeamTask, *TeamRoleBundle, *dto.TeamVisualDesignSourceProducer, error) {
	invalid := teamVisualSourceUnavailable()
	var run model.TeamRun
	err := tx.Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ? AND project_id = ? AND team_id = ? AND workspace_id = ? AND workspace_epoch = ?", runID, candidateRun.OwnerKey, candidateRun.UserID, candidateRun.AnswerUserID, candidateRun.ProjectID, candidateRun.TeamID, candidateRun.WorkspaceID, candidateRun.WorkspaceEpoch).First(&run).Error
	if err != nil {
		return nil, nil, nil, nil, teamVisualSourceReadError(err)
	}
	var task model.TeamTask
	var grant model.TeamGrant
	var row model.TeamRoleBundleRecord
	for _, query := range []struct {
		target any
		where  string
		args   []any
	}{
		{&task, "id = ? AND run_id = ?", []any{taskID, run.ID}},
		{&grant, "id = ? AND run_id = ? AND task_id = ?", []any{grantID, run.ID, taskID}},
		{&row, "run_id = ? AND task_id = ?", []any{run.ID, taskID}},
	} {
		if err = tx.Where(query.where, query.args...).First(query.target).Error; err != nil {
			return nil, nil, nil, nil, teamVisualSourceReadError(err)
		}
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil || row.RunVersion != task.PlanVersion || grant.RunVersion != row.RunVersion || grant.WorkerEpoch != row.WorkerEpoch || row.RunVersion < 1 || row.WorkerEpoch < 1 || row.RunVersion > teamVisualSafeInteger || row.WorkerEpoch > teamVisualSafeInteger {
		return nil, nil, nil, nil, invalid
	}
	if bundle.ProjectID != run.ProjectID || bundle.WorkspaceEpoch != run.WorkspaceEpoch || bundle.RoleSnapshot.RoleKey != task.RoleKey {
		return nil, nil, nil, nil, invalid
	}
	var receipt model.TeamContextReceipt
	if err = tx.Where("id = ? AND owner_key = ?", row.InputSnapshotID, run.OwnerKey).First(&receipt).Error; err != nil {
		return nil, nil, nil, nil, teamVisualSourceReadError(err)
	}
	var envelope dto.TeamContextEnvelope
	if receipt.UserID != run.UserID || receipt.AnswerUserID != run.AnswerUserID || receipt.TeamID != run.TeamID || receipt.ProjectID != run.ProjectID || receipt.BindingID != run.BindingID || receipt.SessionID != run.SessionID || receipt.WorkspaceEpoch != run.WorkspaceEpoch || receipt.Digest != bundle.InputDigest || verifyTeamContextMirror(receipt) != nil || common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope) != nil || envelope.WorkspaceID != run.WorkspaceID || envelope.WorkspaceEpoch != run.WorkspaceEpoch || envelope.ClientInstanceID != run.ClientInstanceID {
		return nil, nil, nil, nil, invalid
	}
	producer := &dto.TeamVisualDesignSourceProducer{RunID: run.ID, TaskID: task.ID, GrantID: grant.ID, ClientInstanceID: envelope.ClientInstanceID, PlanVersion: grant.RunVersion, WorkerEpoch: grant.WorkerEpoch, InputSnapshotID: row.InputSnapshotID, BundleDigest: row.Digest}
	return &run, &task, bundle, producer, nil
}

func resolveTeamVisualImageOperation(tx *gorm.DB, run model.TeamRun, image dto.TeamVisualDesignImage) (*dto.TeamVisualDesignSource, error) {
	invalid := teamVisualSourceUnavailable()
	parts := strings.SplitN(strings.TrimPrefix(image.ArtifactRef, "artifact:"), ":", 2)
	if len(parts) != 2 {
		return nil, invalid
	}
	var op model.TeamToolOperation
	if err := tx.Where("id = ?", parts[0]).First(&op).Error; err != nil {
		return nil, teamVisualSourceReadError(err)
	}
	_, _, bundle, producer, err := readTeamVisualSourceAuthority(tx, run, op.RunID, op.TaskID, op.GrantID)
	if err != nil {
		return nil, err
	}
	if !isTeamImageOperation(op.ToolName) || op.State != "completed" || !teamStringContains(bundle.AllowedTools, op.ToolName) || op.RequestJSON == nil || validateTeamImageOperationAdmission(op.ToolName, []byte(*op.RequestJSON), bundle.WritePaths) != nil {
		return nil, invalid
	}
	digest, err := TeamJSONDigest([]byte(op.ResultJSON))
	if err != nil || digest != op.ResultDigest {
		return nil, invalid
	}
	raw, err := validateTeamImageOperationResult(op, []byte(op.ResultJSON), "completed")
	if err != nil {
		return nil, invalid
	}
	var facts teamImageOperationFacts
	if common.Unmarshal(raw, &facts) != nil {
		return nil, invalid
	}
	file := facts.Source
	producer.Kind = "local_inspection"
	if isTeamImageTransform(op.ToolName) {
		if facts.Output == nil {
			return nil, invalid
		}
		file, producer.Kind = *facts.Output, "crop"
		if op.ToolName == "resize_image" {
			producer.Kind = "resize"
		}
	}
	if file.Path != parts[1] || file.SHA256 != image.SHA256 || int64(file.Width) != image.WidthPX || int64(file.Height) != image.HeightPX {
		return nil, invalid
	}
	producer.OperationID, producer.RequestDigest, producer.ResultDigest = op.ID, op.RequestDigest, op.ResultDigest
	return &dto.TeamVisualDesignSource{ImageID: image.ImageID, ArtifactRef: image.ArtifactRef, Path: file.Path, SHA256: file.SHA256, SizeBytes: file.SizeBytes, MimeType: file.MimeType, ExpectedWidthPX: image.WidthPX, ExpectedHeightPX: image.HeightPX, Producer: *producer}, nil
}

func resolveTeamVisualImageArtifact(tx *gorm.DB, run model.TeamRun, image dto.TeamVisualDesignImage) (*dto.TeamVisualDesignSource, error) {
	invalid := teamVisualSourceUnavailable()
	var artifact model.TeamImageArtifact
	if err := tx.Where("id = ? AND owner_key = ?", strings.TrimPrefix(image.ArtifactRef, "image-artifact:"), run.OwnerKey).First(&artifact).Error; err != nil {
		return nil, teamVisualSourceReadError(err)
	}
	sourceRun, task, _, producer, err := readTeamVisualSourceAuthority(tx, run, artifact.RunID, artifact.TaskID, artifact.GrantID)
	if err != nil {
		return nil, err
	}
	var step model.TeamModelStep
	if err = tx.Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ?", artifact.StepID, sourceRun.ID, task.ID, artifact.GrantID).First(&step).Error; err != nil {
		return nil, teamVisualSourceReadError(err)
	}
	rows, err := readTeamImageStepArtifacts(tx, *sourceRun, *task, step)
	if err != nil {
		var protocol *dto.TeamProtocolError
		if errors.As(err, &protocol) {
			return nil, invalid
		}
		return nil, err
	}
	found := false
	for _, row := range rows {
		if row.ID == artifact.ID {
			found = true
		}
	}
	if !found || artifact.State != "staged" || artifact.LocalSHA256 != image.SHA256 || !validTeamIdentifier(artifact.LocalCommitID) || !validTeamImageOperationPath(artifact.LocalPath) || artifact.LocalSize < 1 || artifact.LocalSize > 64*1024*1024 || artifact.LocalMimeType != "image/png" && artifact.LocalMimeType != "image/jpeg" {
		return nil, invalid
	}
	producer.Kind, producer.ModelStepID, producer.ResponseDigest = "images", step.ID, step.ResponseDigest
	producer.SourceKind, producer.SourceDigest, producer.LocalCommitID = artifact.SourceKind, artifact.SourceDigest, artifact.LocalCommitID
	return &dto.TeamVisualDesignSource{ImageID: image.ImageID, ArtifactRef: image.ArtifactRef, Path: artifact.LocalPath, SHA256: artifact.LocalSHA256, SizeBytes: artifact.LocalSize, MimeType: artifact.LocalMimeType, ExpectedWidthPX: image.WidthPX, ExpectedHeightPX: image.HeightPX, Producer: *producer}, nil
}
