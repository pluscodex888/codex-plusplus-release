package service

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Reuse the original image authority, not a new manifest-only proof. Only one
// explicitly frozen, accepted dependency hop is allowed for inherited assets.
func validateTeamRuntimePageCaptureImageSource(tx *gorm.DB, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, reviews []TeamRoleReviewTarget, b teamRuntimeCandidateBinding, report dto.TeamRoleResult, resource teamRuntimeCaptureResource, admission bool) error {
	invalid := teamRuntimePageCaptureError("candidate_build_provenance_missing")
	if resource.MimeType != "image/png" {
		return invalid
	}
	layer := teamVisualCompositionLayer{LayerID: resource.ID, SourceTaskKey: b.Source.TaskKey, Path: resource.Path}
	var proof *teamVisualCompositionSource
	for _, delivery := range report.Deliverables {
		parts := strings.SplitN(delivery.ArtifactRef, ":", 3)
		if len(parts) != 3 || parts[0] != "artifact" || parts[2] != resource.Path {
			continue
		}
		if proof != nil || delivery.Digest != resource.SHA256 {
			return invalid
		}
		selection := plan
		selection.InputBindings = []dto.TeamPlannedInputBinding{{Key: b.Source.InputKey, Ref: b.Source.InputRef}}
		var err error
		proof, err = readTeamVisualCompositionSource(tx, run, task, selection, reviews, layer, admission)
		if err != nil || proof.Origin.TaskID != b.Source.TaskID || proof.Origin.SubmissionID != b.Source.SubmissionID || proof.Origin.ResultDigest != b.Source.ResultDigest || proof.Origin.SourceBundleDigest != b.Source.SourceBundleDigest {
			return invalid
		}
	}
	if proof == nil {
		author, submission, frozen, err := readTeamVisualPixelSource(tx, run, b.Source.TaskID)
		if err != nil || submission.ID != b.Source.SubmissionID || submission.ResultDigest != b.Source.ResultDigest || frozen.Digest != b.Source.SourceBundleDigest {
			return invalid
		}
		var originalPlan dto.TeamPlannedTask
		if common.DecodeJsonStrict([]byte(author.Specification), &originalPlan) != nil {
			return invalid
		}
		for _, binding := range originalPlan.InputBindings {
			if !teamStringContains(originalPlan.InputRefs, binding.Ref) {
				continue
			}
			for _, input := range frozen.Inputs {
				if input.Key != binding.Key || input.Source != binding.Ref || input.State != "loaded" {
					continue
				}
				var inherited dto.TeamRoleResult
				if common.DecodeJsonStrict([]byte(input.Body), &inherited) != nil || inherited.TaskID == "" {
					continue
				}
				matching := 0
				for _, delivery := range inherited.Deliverables {
					parts := strings.SplitN(delivery.ArtifactRef, ":", 3)
					if len(parts) == 3 && parts[0] == "artifact" && parts[2] == resource.Path {
						if delivery.Digest != resource.SHA256 {
							return invalid
						}
						matching++
					}
				}
				if matching == 0 {
					continue
				}
				if matching != 1 || input.Digest != TeamBytesDigest([]byte(input.Body)) {
					return invalid
				}
				var dependency model.TeamTask
				if tx.Where("id = ? AND run_id = ?", inherited.TaskID, run.ID).First(&dependency).Error != nil || dependency.State != "succeeded" || input.Version != dependency.ResultDigest {
					return invalid
				}
				digest, err := TeamJSONDigest([]byte(input.Body))
				if err != nil || digest != dependency.ResultDigest {
					return invalid
				}
				selection := originalPlan
				selection.InputBindings = []dto.TeamPlannedInputBinding{binding}
				layer.SourceTaskKey = dependency.TaskKey
				inheritedProof, err := readTeamVisualCompositionSource(tx, run, *author, selection, nil, layer, true)
				if err != nil || inheritedProof.Origin.TaskID != dependency.ID {
					return invalid
				}
				if _, _, _, err = readTeamAcceptedSourceProof(tx, run, dependency.ID); err != nil {
					return invalid
				}
				if proof != nil && proof.Origin.TaskID != inheritedProof.Origin.TaskID {
					return invalid
				}
				proof = inheritedProof
			}
		}
	}
	if proof == nil || proof.Path != resource.Path || proof.SHA256 != resource.SHA256 || proof.SizeBytes != resource.SizeBytes || proof.MimeType != resource.MimeType {
		return invalid
	}
	var producer teamVisualCompositionImageOperationProducer
	if common.DecodeJsonStrict(proof.Origin.Producer, &producer) != nil || producer.Kind != "image_operation" || !isTeamImageTransform(producer.ToolName) {
		return invalid
	}
	return nil
}
