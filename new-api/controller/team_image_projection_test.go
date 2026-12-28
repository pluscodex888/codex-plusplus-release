package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

// The service tests produce these records through real authorization/relay/
// ACK. This HTTP regression checks their public projection, not execution.
func TestTeamImageRunProjectionSeparatesDeliveryFromAcceptance(t *testing.T) {
	router, run := teamRunProjectionFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamModelStep{}, &model.TeamRoleRelayAttempt{}, &model.TeamImageArtifact{}))
	require.NoError(t, model.DB.Create(&run).Error)
	task := model.TeamTask{ID: "art-task", RunID: run.ID, TaskKey: "art", RoleKey: model.TeamRoleArt, Model: "gpt-image-2", State: "running", Specification: `{}`}
	require.NoError(t, model.DB.Create(&task).Error)
	bundle := service.TeamRoleBundle{SchemaVersion: 1, RunID: run.ID, TaskID: task.ID, InputSnapshotID: run.InputSnapshotID, Ready: true, ActivityKind: "implementation", AcceptanceIDs: []string{"asset-1"}, Responsibility: service.TeamRoleResponsibility{AcceptanceOwner: model.TeamRoleRegressionTesting}}
	body, err := common.Marshal(bundle)
	require.NoError(t, err)
	bundle.Digest, err = service.TeamJSONDigest(body)
	require.NoError(t, err)
	body, err = common.Marshal(bundle)
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.TeamRoleBundleRecord{ID: "image-bundle", RunID: run.ID, TaskID: task.ID, InputSnapshotID: run.InputSnapshotID, Digest: bundle.Digest, Content: model.TeamDocument(body)}).Error)
	request := `{"model":"gpt-image-2","prompt":"icon"}`
	response := `{"created":1,"data":[{"url":"https://example.com/private?signature=do-not-project"}]}`
	reqdigest, err := service.TeamJSONDigest([]byte(request))
	require.NoError(t, err)
	resdigest, err := service.TeamJSONDigest([]byte(response))
	require.NoError(t, err)
	step := model.TeamModelStep{ID: "image-step", RunID: run.ID, TaskID: task.ID, GrantID: "image-grant", State: "completed", RequestJSON: model.TeamDocument(request), RequestDigest: reqdigest, ResponseJSON: model.TeamDocument(response), ResponseDigest: resdigest, StoredResponseDigest: resdigest}
	require.NoError(t, model.DB.Create(&step).Error)
	require.NoError(t, model.DB.Create(&model.TeamRoleRelayAttempt{ID: step.ID, RunID: run.ID, ClaimID: "private-claim", WireProtocol: "images", WireDigest: reqdigest}).Error)
	asset := model.TeamImageArtifact{ID: "image-asset", OwnerKey: run.OwnerKey, RunID: run.ID, TaskID: task.ID, GrantID: step.GrantID, StepID: step.ID, ResponseDigest: resdigest, SourceKind: "url", SourceURL: "https://example.com/private?signature=do-not-project", SourceDigest: service.TeamBytesDigest([]byte("https://example.com/private?signature=do-not-project")), State: "terminal_pending"}
	require.NoError(t, model.DB.Create(&asset).Error)
	data := readTeamRunProjection(t, router, run.ID)
	require.Contains(t, data, "image_artifacts")
	require.NotContains(t, data, "image_role_results")
	var views []dto.TeamImageArtifactView
	require.NoError(t, common.Unmarshal(data["image_artifacts"], &views))
	require.Len(t, views, 1)
	require.Equal(t, asset.ID, views[0].ID)
	require.NotContains(t, string(data["image_artifacts"]), "signature")
	require.NoError(t, model.DB.Model(&asset).Updates(map[string]any{"state": "staged", "local_commit_id": "local-commit", "local_path": "assets/image.png", "local_size": 15, "local_sha256": service.TeamBytesDigest([]byte("local-image")), "local_mime_type": "image/png"}).Error)
	data = readTeamRunProjection(t, router, run.ID)
	var results []dto.TeamImageRoleResultView
	require.NoError(t, common.Unmarshal(data["image_role_results"], &results))
	require.Len(t, results, 1)
	require.Equal(t, step.ID, results[0].ModelStepID)
	require.Equal(t, "draft", results[0].Result.Deliverables[0].Status)
	require.Contains(t, string(results[0].HistoryItem), "team-image-delivery/v1")
	require.NotContains(t, string(data["image_role_results"]), "signature")
	require.NoError(t, model.DB.First(&task, "id = ?", task.ID).Error)
	require.Equal(t, "running", task.State, "GET must not accept or mutate the task")
}
