package service

import (
	"context"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

// Image RoleResults deliberately contain artifact references, not provider
// payloads. Add the authenticated local-delivery history as a separate input;
// never replace the original result or infer paths from a model's prose.
func (s TeamRunService) prepareImageDeliveryInput(ctx context.Context, run model.TeamRun, source model.TeamTask, envelope dto.TeamContextEnvelope) (*TeamRoleInput, error) {
	invalid := teamProtocolError("team_image_evidence_invalid", 409, "image dependency does not match its committed delivery")
	tx := s.DB.WithContext(ctx)
	var submission model.TeamRoleSubmission
	if err := tx.Where("run_id = ? AND task_id = ?", run.ID, source.ID).First(&submission).Error; err != nil {
		return nil, err
	}
	state := "locally_committed"
	if source.State == "succeeded" {
		state = "accepted"
	}
	digest, err := TeamJSONDigest([]byte(submission.ResultJSON))
	if source.RunID != run.ID || source.RoleKey != model.TeamRoleArt || submission.State != state || err != nil || digest != source.ResultDigest || digest != submission.ResultDigest {
		return nil, invalid
	}
	var step model.TeamModelStep
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ?", submission.ModelStepID, run.ID, source.ID).First(&step).Error; err != nil {
		return nil, err
	}
	bundle, row, err := readTeamBundle(tx, run, source)
	if err != nil {
		return nil, err
	}
	if row.ID != submission.BundleID {
		return nil, invalid
	}
	view, err := teamImageRoleResult(tx, run, source, *bundle, step)
	if err != nil {
		return nil, err
	}
	if view == nil {
		return nil, invalid
	}
	raw, err := common.Marshal(view.Result)
	if err != nil {
		return nil, err
	}
	projectedDigest, err := TeamJSONDigest(raw)
	if err != nil || projectedDigest != submission.ResultDigest {
		return nil, invalid
	}
	historyDigest, err := TeamJSONDigest(view.HistoryItem)
	if err != nil {
		return nil, err
	}
	for _, item := range envelope.History.Items {
		digest, e := TeamJSONDigest(item)
		if e == nil && digest == historyDigest {
			return &TeamRoleInput{Key: "image_delivery_" + source.TaskKey, Source: "task:" + source.TaskKey, Version: step.ResponseDigest, State: "loaded", Body: string(view.HistoryItem), Digest: TeamBytesDigest(view.HistoryItem)}, nil
		}
	}
	return nil, teamProtocolError("team_history_incomplete", 409, "image dependency is missing its acknowledged local history")
}
