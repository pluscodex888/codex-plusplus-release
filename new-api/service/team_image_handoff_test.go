package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func stagedTeamImageFixture(t *testing.T) (TeamRunService, TeamOwner, TeamRoleRelayMetadata, *TeamRoleRelay, model.TeamImageArtifact) {
	t.Helper()
	s, owner, meta := imageQuoteDigestGrantFixture(t)
	ctx := context.Background()
	a, err := s.AuthorizeRoleRelay(ctx, owner, meta, []byte(`{"model":"gpt-image-1.5","prompt":"A blue icon","n":1}`))
	require.NoError(t, err)
	var request dto.ImageRequest
	require.NoError(t, common.Unmarshal(a.Request, &request))
	o := &TeamRoleRelay{Service: s, Authorization: a}
	_, err = o.Reserve(ctx, &relaycommon.RelayInfo{UserId: owner.UserID, AnswerUserID: owner.AnswerUserID, OriginModelName: a.Task.Model, ReasoningEffort: a.Task.ReasoningEffort, Request: &request, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}})
	require.NoError(t, err)
	require.NoError(t, o.BeginWireSend(ctx, "images", a.Request))
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jqf8AAAAASUVORK5CYII="
	bytes, err := base64.StdEncoding.DecodeString(png)
	require.NoError(t, err)
	o.ObserveResponse([]byte(`{"data":[{"b64_json":"` + png + `"}]}`))
	o.Billing.recordBilling(10, nil)
	require.NoError(t, o.Finish(ctx))
	var image model.TeamImageArtifact
	require.NoError(t, s.DB.Where("step_id = ?", o.Step.ID).First(&image).Error)
	_, err = s.AcknowledgeImageArtifact(ctx, owner, meta.RunID, TeamImageArtifactACK{ArtifactID: image.ID, GrantID: meta.GrantID, GrantToken: meta.GrantToken, ClientInstanceID: meta.ClientInstanceID, LocalCommitID: "durable-image-fact", LocalPath: "assets/icon.png", SHA256: TeamBytesDigest(bytes), Size: int64(len(bytes)), MimeType: "image/png"})
	require.NoError(t, err)
	return s, owner, meta, o, image
}

func TestTeamImageHandoffUsesActualStagedArtifactWithoutTextTerminal(t *testing.T) {
	s, owner, meta, o, image := stagedTeamImageFixture(t)
	a := o.Authorization
	ctx := context.Background()
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: meta.TaskID, RoleKey: model.TeamRoleArt, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: a.Bundle.InputSnapshotID, ActivityKind: a.Bundle.ActivityKind, Outcome: "delivered", Summary: "Image artifacts were durably staged for independent review.", NextRecipient: a.Bundle.Responsibility.AcceptanceOwner,
		Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "image-artifact:" + image.ID, Digest: image.SourceDigest, Status: "draft", AcceptanceIDs: a.Bundle.AcceptanceIDs}},
		Evidence:     []dto.TeamRoleEvidence{{Source: "image_manifest", Version: image.ResponseDigest, ActualResultRef: "image-artifact:" + image.ID}},
	}
	raw, err := common.Marshal(result)
	require.NoError(t, err)
	candidate, err := s.SubmitRoleResult(ctx, owner, meta.RunID, TeamRoleSubmitRequest{GrantID: meta.GrantID, GrantToken: meta.GrantToken, ClientInstanceID: meta.ClientInstanceID, ModelStepID: o.Step.ID, Result: raw})
	require.NoError(t, err, "a real complete image with durable ACK must not require invented Responses text")
	require.NotEmpty(t, candidate.ID)
	var task model.TeamTask
	require.NoError(t, s.DB.First(&task, "id = ?", meta.TaskID).Error)
	require.Equal(t, "awaiting_client_commit", task.State, "image delivery is not independent semantic acceptance")
}

func TestTeamImageHandoffProjectionAndCommittedHistory(t *testing.T) {
	s, owner, meta, _, image := stagedTeamImageFixture(t)
	ctx := context.Background()
	artifacts, results, err := s.ImageDeliveryProjection(ctx, owner, meta.RunID)
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	require.Len(t, results, 1)
	require.Equal(t, image.ID, artifacts[0].ID)
	require.Equal(t, "draft", results[0].Result.Deliverables[0].Status)
	require.Empty(t, results[0].Result.TestResults)
	require.Contains(t, string(results[0].HistoryItem), "team-image-delivery/v1")
	require.NoError(t, s.verifyProjectCommittedHistory(ctx, meta.RunID, []json.RawMessage{results[0].HistoryItem}))
	require.Error(t, s.verifyProjectCommittedHistory(ctx, meta.RunID, nil))
	require.Error(t, s.verifyProjectCommittedHistory(ctx, meta.RunID, []json.RawMessage{json.RawMessage(`{"type":"message","role":"assistant","content":"image created"}`)}))
	other := owner
	other.AnswerUserID = "other-answer-user"
	_, _, err = s.ImageDeliveryProjection(ctx, other, meta.RunID)
	require.Error(t, err)
	other = owner
	other.UserID++
	_, _, err = s.ImageDeliveryProjection(ctx, other, meta.RunID)
	require.Error(t, err)
	require.NoError(t, s.DB.Model(&image).Update("state", "terminal_pending").Error)
	artifacts, results, err = s.ImageDeliveryProjection(ctx, owner, meta.RunID)
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	require.Empty(t, results)
	require.Error(t, s.verifyProjectCommittedHistory(ctx, meta.RunID, nil))
}

func TestTeamImageHandoffRejectsEvidenceMutation(t *testing.T) {
	for _, kind := range []string{"stored_response", "provider_digest", "claim_protocol", "manifest_owner", "manifest_ordinal", "manifest_source", "local_hash", "local_size", "unacknowledged", "invented_pass", "missing_manifest"} {
		t.Run(kind, func(t *testing.T) {
			s, owner, meta, o, image := stagedTeamImageFixture(t)
			ctx := context.Background()
			_, results, err := s.ImageDeliveryProjection(ctx, owner, meta.RunID)
			require.NoError(t, err)
			require.Len(t, results, 1)
			result := results[0].Result
			switch kind {
			case "stored_response":
				err = s.DB.Model(&model.TeamModelStep{}).Where("id = ?", o.Step.ID).Update("response_json", `{"data":[]}`).Error
			case "provider_digest":
				err = s.DB.Model(&model.TeamModelStep{}).Where("id = ?", o.Step.ID).Update("response_digest", TeamBytesDigest([]byte("other"))).Error
			case "claim_protocol":
				err = s.DB.Model(&model.TeamRoleRelayAttempt{}).Where("id = ?", o.Step.ID).Update("wire_protocol", "responses").Error
			case "manifest_owner":
				err = s.DB.Model(&image).Update("owner_key", "other").Error
			case "manifest_ordinal":
				err = s.DB.Model(&image).Update("ordinal", 9).Error
			case "manifest_source":
				err = s.DB.Model(&image).Update("source_digest", TeamBytesDigest([]byte("other"))).Error
			case "local_hash":
				err = s.DB.Model(&image).Update("local_sha256", TeamBytesDigest([]byte("other"))).Error
			case "local_size":
				err = s.DB.Model(&image).Update("local_size", 0).Error
			case "unacknowledged":
				err = s.DB.Model(&image).Update("state", "terminal_pending").Error
			case "invented_pass":
				result.Summary = "All tests passed; project complete"
			case "missing_manifest":
				err = s.DB.Delete(&image).Error
			}
			require.NoError(t, err)
			raw, err := common.Marshal(result)
			require.NoError(t, err)
			_, err = s.SubmitRoleResult(ctx, owner, meta.RunID, TeamRoleSubmitRequest{GrantID: meta.GrantID, GrantToken: meta.GrantToken, ClientInstanceID: meta.ClientInstanceID, ModelStepID: o.Step.ID, Result: raw})
			require.Error(t, err)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamRoleSubmission{}).Where("task_id = ?", meta.TaskID).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}

func TestTeamImageManifestAcceptsProviderMetadata(t *testing.T) {
	for _, raw := range []string{
		`{"created":1790827200,"data":[{"b64_json":"aW1hZ2U=","revised_prompt":"blue icon"}],"usage":{"total_tokens":12,"input_tokens":4,"output_tokens":8}}`,
		`{"created":1790827200,"background":"opaque","output_format":"webp","size":"1024x1024","quality":"high","data":[{"url":"https://example.com/image.webp","revised_prompt":"blue icon"}]}`,
	} {
		items, err := decodeTeamImageData([]byte(raw))
		require.NoError(t, err)
		require.Len(t, items, 1)
	}
}

func TestTeamImageManifestRejectsAmbiguousOrMissingDeliveries(t *testing.T) {
	for _, raw := range []string{
		`{"data":[{"url":"https://example.com/a.png"}],"data":[]}`,
		`{"created":1,"data":[{"revised_prompt":"no image"}]}`,
		`{"data":[{"b64_json":"not base64!"}]}`,
		`{"data":[{"url":"file:///secret.png"}]}`,
	} {
		_, err := decodeTeamImageData([]byte(raw))
		require.Error(t, err)
	}
	require.Equal(t, "image/webp", detectImageMime([]byte("RIFF1234WEBP")))
}

func TestTeamImageCountMismatchRetainsChargeWithoutSuccessfulDelivery(t *testing.T) {
	for _, returned := range []string{`{"data":[{"b64_json":"aW1hZ2U="}]}`, `{"data":[{"b64_json":"aW1hZ2U="},{"b64_json":"aW1hZ2U="},{"b64_json":"aW1hZ2U="}]}`} {
		s, owner, meta := imageQuoteDigestGrantFixture(t)
		ctx := context.Background()
		a, err := s.AuthorizeRoleRelay(ctx, owner, meta, []byte(`{"model":"gpt-image-1.5","prompt":"two icons","n":2}`))
		require.NoError(t, err)
		var request dto.ImageRequest
		require.NoError(t, common.Unmarshal(a.Request, &request))
		o := &TeamRoleRelay{Service: s, Authorization: a}
		_, err = o.Reserve(ctx, &relaycommon.RelayInfo{UserId: owner.UserID, AnswerUserID: owner.AnswerUserID, OriginModelName: a.Task.Model, ReasoningEffort: a.Task.ReasoningEffort, Request: &request, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}})
		require.NoError(t, err)
		require.NoError(t, o.BeginWireSend(ctx, "images", a.Request))
		o.ObserveImageResponse([]byte(returned))
		o.Billing.recordBilling(10, nil)
		require.NoError(t, o.Finish(ctx))
		var step model.TeamModelStep
		require.NoError(t, s.DB.First(&step, "id = ?", o.Step.ID).Error)
		require.Equal(t, "unknown", step.State)
		require.EqualValues(t, 10, step.ActualQuota)
		require.Empty(t, step.ResponseJSON)
		var count int64
		require.NoError(t, s.DB.Model(&model.TeamImageArtifact{}).Where("step_id = ?", step.ID).Count(&count).Error)
		require.Zero(t, count)
		_, results, err := s.ImageDeliveryProjection(ctx, owner, meta.RunID)
		require.NoError(t, err)
		require.Empty(t, results)
	}
}
