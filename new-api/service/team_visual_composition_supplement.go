package service

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// A supplemental measurement is an explicitly assigned, independently accepted
// report. It never replaces the original delivery or its acceptance, and is not
// found by searching for the latest operation on the same path.
func readTeamVisualCompositionSupplement(tx *gorm.DB, run model.TeamRun, consumer model.TeamTask, plan dto.TeamPlannedTask, source model.TeamTask, artifact teamImageVerificationArtifact) (*teamImageOperationFile, *teamVisualCompositionImageManifestProducer, error) {
	missing := teamVisualCompositionError("source_dimensions_missing")
	invalid := teamVisualCompositionError("source_unavailable")
	var selected *dto.TeamPlannedInputBinding
	for _, input := range plan.InputBindings {
		if input.Key != "asset_measurements" {
			continue
		}
		if selected != nil || !teamStringContains(plan.InputRefs, input.Ref) {
			return nil, nil, invalid
		}
		copy := input
		selected = &copy
	}
	if selected == nil {
		return nil, nil, missing
	}
	if _, _, _, err := readTeamAcceptedSourceProof(tx, run, source.ID); err != nil {
		return nil, nil, err
	}
	var measurement model.TeamTask
	query := tx.Where("run_id = ?", run.ID)
	switch {
	case strings.HasPrefix(selected.Ref, "task:"):
		query = query.Where("task_key = ? AND plan_version = ?", strings.TrimPrefix(selected.Ref, "task:"), consumer.PlanVersion)
	case teamAcceptedSourceID(selected.Ref) != "":
		query = query.Where("id = ?", teamAcceptedSourceID(selected.Ref))
	default:
		return nil, nil, invalid
	}
	if err := query.First(&measurement).Error; err != nil {
		return nil, nil, teamVisualPixelSourceError(err)
	}
	resolved, err := teamVisualCompositionSourceTask(tx, run, consumer, plan, measurement.TaskKey)
	if err != nil {
		return nil, nil, err
	}
	if resolved.ID != measurement.ID || measurement.ID == source.ID || measurement.ID == consumer.ID {
		return nil, nil, invalid
	}
	_, _, _, err = readTeamAcceptedSourceProof(tx, run, measurement.ID)
	if err != nil {
		return nil, nil, err
	}
	var submission model.TeamRoleSubmission
	if err = tx.Where("task_id = ? AND run_id = ? AND state = ?", measurement.ID, run.ID, "accepted").First(&submission).Error; err != nil {
		return nil, nil, teamVisualPixelSourceError(err)
	}
	var report dto.TeamRoleResult
	if common.DecodeJsonStrict([]byte(submission.ResultJSON), &report) != nil {
		return nil, nil, invalid
	}
	var image model.TeamImageArtifact
	if err = tx.Where("id = ? AND owner_key = ? AND run_id = ? AND task_id = ? AND state = ?", strings.TrimPrefix(artifact.EvidenceRef, "image-artifact:"), run.OwnerKey, run.ID, source.ID, "staged").First(&image).Error; err != nil {
		return nil, nil, teamVisualPixelSourceError(err)
	}
	if image.LocalPath != artifact.Path || image.LocalSHA256 != artifact.SHA256 || image.LocalSize <= 0 || image.LocalMimeType != "image/png" || image.LocalCommitID == "" {
		return nil, nil, invalid
	}
	var observed *teamImageOperationFile
	for _, evidence := range report.Evidence {
		if evidence.Source != "tool_journal" || !strings.HasPrefix(evidence.ActualResultRef, "operation:") {
			continue
		}
		var op model.TeamToolOperation
		if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", strings.TrimPrefix(evidence.ActualResultRef, "operation:"), run.ID, measurement.ID).First(&op).Error; err != nil {
			return nil, nil, teamVisualPixelSourceError(err)
		}
		if op.ToolName != teamImageVerificationTool || op.RequestJSON == nil || !isTeamImageSelfRequest([]byte(*op.RequestJSON)) {
			continue
		}
		digest, e := TeamJSONDigest([]byte(op.ResultJSON))
		if e != nil || digest != op.ResultDigest || evidence.Version != digest || op.State != "completed" {
			return nil, nil, invalid
		}
		binding, policy, spec, _, e := readTeamImageSelfOperation(tx, op)
		if e != nil {
			return nil, nil, e
		}
		raw, e := validateTeamImageSelfFacts(binding, policy, spec, op.VerificationBindingDigest, []byte(op.ResultJSON))
		if e != nil {
			return nil, nil, e
		}
		var facts teamImageSelfFacts
		if common.Unmarshal(raw, &facts) != nil {
			return nil, nil, invalid
		}
		for i, bound := range binding.Artifacts {
			producer := bound.Producer
			if producer.Kind != "image_artifact" || producer.TaskID != source.ID || producer.ArtifactID != image.ID || bound.EvidenceRef != artifact.EvidenceRef || bound.Path != artifact.Path || bound.SHA256 != artifact.SHA256 {
				continue
			}
			if producer.ModelStepID != image.StepID || producer.SourceDigest != image.SourceDigest || producer.LocalCommitID != image.LocalCommitID {
				return nil, nil, invalid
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
	return observed, &teamVisualCompositionImageManifestProducer{Kind: "image_manifest", ImageArtifactID: image.ID, GrantID: image.GrantID, ModelStepID: image.StepID, ResponseDigest: image.ResponseDigest, LocalCommitID: image.LocalCommitID}, nil
}
