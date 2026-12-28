package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// A client ACK proves that it downloaded and durably stored a manifest item;
// it never uploads image bytes to New API and is idempotent for the same local
// identity.
func AcknowledgeTeamImageArtifact(c *gin.Context) {
	var request dto.TeamImageArtifactAck
	if !decodeTeamControl(c, &request) {
		return
	}
	if request.RunID != "" && request.RunID != c.Param("run_id") || request.ArtifactID != "" && request.ArtifactID != c.Param("artifact_id") {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_image_ack_conflict", Message: "image artifact identity does not match the route", HTTPStatus: 409})
		return
	}
	request.RunID, request.ArtifactID = c.Param("run_id"), c.Param("artifact_id")
	artifact, err := (service.TeamRunService{DB: model.DB}).AcknowledgeImageArtifact(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), service.TeamImageArtifactACK{ArtifactID: request.ArtifactID, GrantID: request.GrantID, GrantToken: request.GrantToken, ClientInstanceID: request.ClientInstanceID, LocalCommitID: request.LocalCommitID, LocalPath: request.LocalPath, SHA256: request.SHA256, Size: request.SizeBytes, MimeType: request.MimeType})
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"id": artifact.ID, "run_id": artifact.RunID, "task_id": artifact.TaskID, "step_id": artifact.StepID, "ordinal": artifact.Ordinal, "state": artifact.State, "local_commit_id": artifact.LocalCommitID, "local_path": artifact.LocalPath, "sha256": artifact.LocalSHA256, "size_bytes": artifact.LocalSize, "mime_type": artifact.LocalMimeType}})
}
