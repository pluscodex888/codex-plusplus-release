package controller

import (
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/dto"
	"github.com/gin-gonic/gin"
)

// RecoverTeamHandoffAck intentionally has no coordinator/dispatch continuation.
// TokenAuthReadOnly lets an authenticated owner deliver saved facts after quota
// exhaustion; the required current gateway proof does not restore execution.
func RecoverTeamHandoffAck(c *gin.Context) {
	var request struct {
		CommitID         string `json:"commit_id"`
		ContextReceiptID string `json:"context_receipt_id"`
	}
	if !decodeTeamControl(c, &request) {
		return
	}
	runID, candidateID := c.Param("run_id"), c.Param("candidate_id")
	if err := (teamRuntimeRunService(c.Request.Context())).RecoverHandoffAck(c.Request.Context(), teamRuntimeOwner(c), runID, candidateID, request.CommitID, request.ContextReceiptID); err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": dto.TeamHandoffAckRecoveryResponse{
		AckOnly: true, CoordinationDeferred: true, RunID: runID, CandidateID: candidateID,
		CommitID: request.CommitID, ContextReceiptID: request.ContextReceiptID, SemanticAccepted: false,
	}})
}

// The proof is based on the same original request bytes and live delivery
// scope. This handler never accepts the candidate or advances coordination.
func ValidateTeamHandoffAck(c *gin.Context) {
	reader := http.MaxBytesReader(c.Writer, c.Request.Body, 32*1024)
	defer reader.Close()
	body, err := io.ReadAll(reader)
	if err != nil {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_control_invalid", Message: "invalid team control request", HTTPStatus: 400})
		return
	}
	response, err := (teamRuntimeRunService(c.Request.Context())).ValidateHandoffAck(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), c.Param("candidate_id"), body)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": response})
}
