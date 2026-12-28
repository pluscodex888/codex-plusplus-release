package service

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Dimensions are observations from the exact independent acceptance, not the
// source specification or a search for a recent file with the same path.
func readTeamVisualCompositionManifest(tx *gorm.DB, run model.TeamRun, source model.TeamTask, submission model.TeamRoleSubmission, sourceBundle TeamRoleBundle, artifact teamImageVerificationArtifact) (*teamImageOperationFile, *teamVisualCompositionImageManifestProducer, error) {
	invalid := teamVisualCompositionError("source_unavailable")
	missing := teamVisualCompositionError("source_dimensions_missing")
	var image model.TeamImageArtifact
	if err := tx.Where("id = ? AND owner_key = ? AND run_id = ? AND task_id = ? AND state = ?", strings.TrimPrefix(artifact.EvidenceRef, "image-artifact:"), run.OwnerKey, run.ID, source.ID, "staged").First(&image).Error; err != nil {
		return nil, nil, teamVisualPixelSourceError(err)
	}
	if image.LocalPath != artifact.Path || image.LocalSHA256 != artifact.SHA256 || image.LocalSize <= 0 || image.LocalMimeType != "image/png" || image.LocalCommitID == "" {
		return nil, nil, invalid
	}
	var producerStep model.TeamModelStep
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ?", image.StepID, run.ID, source.ID, image.GrantID).First(&producerStep).Error; err != nil {
		return nil, nil, teamVisualPixelSourceError(err)
	}
	if image.ResponseDigest != producerStep.ResponseDigest || validateTeamCompletedStep(tx, producerStep) != nil {
		return nil, nil, invalid
	}
	if source.State != "succeeded" || submission.State != "accepted" {
		return nil, nil, missing
	}
	var acceptance model.TeamSemanticAcceptance
	if err := tx.Where("submission_id = ? AND run_id = ? AND decision = ?", submission.ID, run.ID, "accept").First(&acceptance).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, missing
		}
		return nil, nil, err
	}
	var decision TeamReviewDecision
	digest, err := TeamJSONDigest([]byte(acceptance.EvidenceJSON))
	if err != nil || digest != acceptance.DecisionDigest || common.DecodeJsonStrict([]byte(acceptance.EvidenceJSON), &decision) != nil || decision.Decision != "accept" || decision.SubmissionID != submission.ID || decision.ResultDigest != submission.ResultDigest {
		return nil, nil, invalid
	}
	var reviewer model.TeamTask
	var step model.TeamModelStep
	if err = tx.Where("id = ? AND run_id = ? AND role_key = ?", acceptance.ReviewTaskID, run.ID, source.AcceptanceOwner).First(&reviewer).Error; err != nil {
		return nil, nil, teamVisualPixelSourceError(err)
	}
	if reviewer.ID == source.ID {
		return nil, nil, invalid
	}
	if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", acceptance.ModelStepID, run.ID, reviewer.ID).First(&step).Error; err != nil {
		return nil, nil, teamVisualPixelSourceError(err)
	}
	if validateTeamCompletedStep(tx, step) != nil || !teamStepContainsJSON(step, []byte(acceptance.EvidenceJSON)) {
		return nil, nil, invalid
	}
	var edges int64
	if err = tx.Model(&model.TeamTaskDependency{}).Where("run_id = ? AND task_id = ? AND depends_on_id = ?", run.ID, reviewer.ID, source.ID).Count(&edges).Error; err != nil {
		return nil, nil, err
	}
	if edges != 1 {
		return nil, nil, invalid
	}
	var observed *teamImageOperationFile
	for _, ref := range decision.EvidenceRefs {
		if !strings.HasPrefix(ref, "operation:") {
			continue
		}
		var op model.TeamToolOperation
		if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", strings.TrimPrefix(ref, "operation:"), run.ID, reviewer.ID).First(&op).Error; err != nil {
			return nil, nil, teamVisualPixelSourceError(err)
		}
		if op.ToolName != teamImageVerificationTool {
			continue
		}
		// Self checks and unknown/failed operations cannot become independent
		// measurements merely because an acceptance record mentions them.
		if op.State != "completed" || op.RequestJSON == nil || isTeamImageSelfRequest([]byte(*op.RequestJSON)) || op.VerificationBindingJSON != nil || op.VerificationBindingDigest != "" {
			return nil, nil, invalid
		}
		resultDigest, e := TeamJSONDigest([]byte(op.ResultJSON))
		if e != nil || resultDigest != op.ResultDigest {
			return nil, nil, invalid
		}
		raw, e := validateTeamImageVerificationJournal(tx, op, []byte(op.ResultJSON), op.State)
		if e != nil {
			return nil, nil, e
		}
		var row model.TeamRoleBundleRecord
		if err = tx.Where("run_id = ? AND task_id = ?", run.ID, reviewer.ID).First(&row).Error; err != nil {
			return nil, nil, err
		}
		bundle, e := decodeTeamRoleBundle(row)
		if e != nil || row.RunVersion != reviewer.PlanVersion || row.WorkerEpoch != reviewer.WorkerEpoch || bundle.ProjectID != run.ProjectID || bundle.WorkspaceEpoch != run.WorkspaceEpoch {
			return nil, nil, invalid
		}
		input, e := selectTeamImageVerificationBinding(*bundle, []byte(*op.RequestJSON))
		if e != nil {
			return nil, nil, e
		}
		binding, _, e := parseTeamImageVerificationBinding([]byte(input.Body))
		if e != nil || binding.Target.TaskID != source.ID || binding.Target.SubmissionID != submission.ID || binding.Target.ResultDigest != submission.ResultDigest || binding.Target.SourceBundleDigest != sourceBundle.Digest {
			return nil, nil, invalid
		}
		var facts teamImageVerificationFacts
		if common.Unmarshal(raw, &facts) != nil {
			return nil, nil, invalid
		}
		for i, bound := range binding.Artifacts {
			if bound.EvidenceRef != artifact.EvidenceRef || bound.Path != artifact.Path || bound.SHA256 != artifact.SHA256 {
				continue
			}
			file := facts.Files[i]
			if file.Status != "pass" {
				continue
			}
			var current teamImageOperationFile
			if common.DecodeJsonStrict(file.Observed, &current) != nil || current.Path != image.LocalPath || current.SHA256 != image.LocalSHA256 || current.SizeBytes != image.LocalSize || current.MimeType != image.LocalMimeType {
				return nil, nil, invalid
			}
			if observed != nil && (observed.Width != current.Width || observed.Height != current.Height) {
				return nil, nil, invalid
			}
			copy := current
			observed = &copy
		}
	}
	if observed == nil {
		return nil, nil, missing
	}
	producer := &teamVisualCompositionImageManifestProducer{Kind: "image_manifest", ImageArtifactID: image.ID, GrantID: image.GrantID, ModelStepID: image.StepID, ResponseDigest: image.ResponseDigest, LocalCommitID: image.LocalCommitID}
	return observed, producer, nil
}
