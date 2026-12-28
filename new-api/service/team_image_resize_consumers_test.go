package service

import (
	"context"
	"encoding/json"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestTeamImageResizeSelfCollectionAndReviewBinding(t *testing.T) {
	f := newResizeOperationFixture(t)
	request, result := resizeWireFixture(t)
	op := f.admit(t, "resize_image", "resize-consumers", request)
	require.NoError(t, f.s.RecordToolResult(context.Background(), f.owner, op.ID, "client1", result, "completed"))
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	var run model.TeamRun
	var task model.TeamTask
	require.NoError(t, f.s.DB.First(&run, "id = ?", op.RunID).Error)
	require.NoError(t, f.s.DB.First(&task, "id = ?", op.TaskID).Error)
	raw, err := validateTeamImageOperationResult(*op, []byte(op.ResultJSON), "completed")
	require.NoError(t, err)
	var facts teamImageOperationFacts
	require.NoError(t, common.Unmarshal(raw, &facts))
	asset := teamImageVerificationAsset{AssetID: "scaled", Path: facts.Output.Path}
	spec := teamImageVerificationSpec{AssetList: []teamImageVerificationAsset{asset}}
	artifacts, err := collectTeamImageSelfArtifacts(f.s.DB, run, task, *f.bundle, spec, op.GrantID)
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	require.Equal(t, "resize_operation", artifacts[0].Producer.Kind)
	require.Equal(t, facts.Output.SHA256, artifacts[0].SHA256)
	require.Equal(t, op.ResultDigest, artifacts[0].Producer.ResultDigest)
	claim := teamImageSelfBinding{GrantID: op.GrantID, PlanVersion: task.PlanVersion, WorkerEpoch: task.WorkerEpoch, Artifacts: artifacts}
	require.NoError(t, validateTeamImageSelfBindingSources(f.s.DB, run, task, *f.bundle, claim))
	for _, mutation := range []string{"grant", "kind", "digest", "epoch"} {
		t.Run("terminal_"+mutation, func(t *testing.T) {
			changed := claim
			changed.Artifacts = append([]teamImageSelfArtifact(nil), claim.Artifacts...)
			switch mutation {
			case "grant":
				changed.GrantID = "other-grant"
			case "kind":
				changed.Artifacts[0].Producer.Kind = "crop_operation"
			case "digest":
				changed.Artifacts[0].Producer.ResultDigest = TeamBytesDigest([]byte("fake"))
			case "epoch":
				changed.WorkerEpoch++
			}
			requireTeamContextError(t, validateTeamImageSelfBindingSources(f.s.DB, run, task, *f.bundle, changed), "team_image_self_assets_not_ready")
		})
	}
	_, err = collectTeamImageSelfArtifacts(f.s.DB, run, task, *f.bundle, spec, "other-grant")
	requireTeamContextError(t, err, "team_image_self_assets_not_ready")
	other := task
	other.ID = "other-task"
	_, err = teamImageSelfCropArtifact(f.s.DB, run, other, *op)
	require.Error(t, err)
	stale := *op
	stale.State = "unknown"
	_, err = teamImageSelfCropArtifact(f.s.DB, run, task, stale)
	require.Error(t, err)

	ref := "artifact:" + op.ID + ":" + facts.Output.Path
	report := dto.TeamRoleResult{TaskID: task.ID, Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: ref, Digest: facts.Output.SHA256}}}
	target := TeamRoleReviewTarget{Result: mustImageEvidenceJSON(t, report), Evidence: []TeamRoleEvidenceFact{{Ref: ref, Digest: facts.Output.SHA256, TaskID: task.ID, Kind: "artifact", State: "completed", ImageFacts: raw}}}
	selected, err := imageVerificationTargetArtifact(f.s.DB, run, task, target, asset)
	require.NoError(t, err)
	require.Equal(t, facts.Output.SHA256, selected.SHA256)
	for _, mode := range []string{"forged_pixels", "forged_path", "forged_tool", "forged_digest"} {
		t.Run(mode, func(t *testing.T) {
			changed := target
			changed.Evidence = append([]TeamRoleEvidenceFact(nil), target.Evidence...)
			altered := facts
			output := *facts.Output
			altered.Output = &output
			switch mode {
			case "forged_pixels":
				output.Width++
			case "forged_path":
				output.Path = "assets/forged.png"
			case "forged_tool":
				altered.Operation = "crop_image"
			case "forged_digest":
				output.SHA256 = TeamBytesDigest([]byte("fake"))
			}
			changed.Evidence[0].ImageFacts = mustImageEvidenceJSON(t, altered)
			_, err := imageVerificationTargetArtifact(f.s.DB, run, task, changed, asset)
			require.Error(t, err)
		})
	}
	// Strict binding schema keeps resize provenance rather than renaming crop.
	binding, _, _, _, _ := imageSelfMeasurementFixture(t)
	binding.Artifacts[0].Producer.Kind = "resize_operation"
	parsed, err := parseTeamImageSelfBinding(mustImageEvidenceJSON(t, binding))
	require.NoError(t, err)
	require.Equal(t, "resize_operation", parsed.Artifacts[0].Producer.Kind)
	var wire map[string]any
	require.NoError(t, json.Unmarshal(mustImageEvidenceJSON(t, binding), &wire))
	producer := wire["artifacts"].([]any)[0].(map[string]any)["producer"].(map[string]any)
	producer["artifact_id"] = "unexpected"
	_, err = parseTeamImageSelfBinding(mustImageEvidenceJSON(t, wire))
	require.Error(t, err)
}
