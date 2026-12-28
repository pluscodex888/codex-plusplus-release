package controller

import (
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetTeamVisualHandoffRecovery(c *gin.Context) {
	if c.Request.URL.RawQuery != "" || c.Request.ContentLength > 0 {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_handoff_recovery_invalid", Message: "unexpected recovery read input", HTTPStatus: 400})
		return
	}
	result, err := (service.TeamRunService{DB: model.DB}).ReadVisualHandoffRecovery(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), c.Param("candidate_id"))
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

func RecoverTeamVisualHandoff(c *gin.Context) {
	reader := http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	defer reader.Close()
	raw, err := io.ReadAll(reader)
	var request dto.TeamVisualHandoffRecoveryRequest
	if err != nil || c.Request.URL.RawQuery != "" || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.DecodeJsonStrict(raw, &request) != nil {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_handoff_recovery_invalid", Message: "invalid handoff recovery request", HTTPStatus: 400})
		return
	}
	result, err := (service.TeamRunService{DB: model.DB}).RecoverVisualHandoff(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), c.Param("candidate_id"), request)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	var coordinator *service.TeamCoordinatorResult
	var coordErr error
	if !result.QuiescencePending && !result.ReconciliationDeferred {
		coordinator, coordErr = advanceTeamGapCoordinator(c, c.Param("run_id"))
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result, "coordinator": coordinator, "coordination_deferred": coordErr != nil})
}
