package controller

import (
	"net/http"
	"net/url"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func RecordTeamVisualUserDecision(c *gin.Context) {
	source, raw, ok := readTeamVisualConfirmationRequest(c)
	if !ok {
		return
	}
	result, err := (service.TeamVisualConfirmationService{DB: model.DB}).RecordUserDecision(c.Request.Context(), teamRuntimeOwner(c), source, c.Param("run_id"), c.Param("candidate_id"), raw)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

func RevokeTeamVisualDecision(c *gin.Context) {
	source, raw, ok := readTeamVisualConfirmationRequest(c)
	if !ok {
		return
	}
	result, err := (service.TeamVisualConfirmationService{DB: model.DB}).RevokeDecision(c.Request.Context(), teamRuntimeOwner(c), source, c.Param("project_id"), c.Param("decision_id"), raw)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

func GetTeamVisualDecision(c *gin.Context) {
	if c.Request.URL.RawQuery != "" {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_visual_decision_invalid", Message: "unexpected query parameters", HTTPStatus: 400})
		return
	}
	result, err := (service.TeamVisualConfirmationService{DB: model.DB}).ReadDecision(c.Request.Context(), teamRuntimeOwner(c), c.Param("project_id"), c.Param("decision_id"))
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

// Fixed exact-key recovery, not an unbounded decision directory. The first
// response may be lost before the caller learns a server decision ID.
func LookupTeamVisualDecision(c *gin.Context) {
	q, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil || len(q) != 1 || len(q["idempotency_key"]) != 1 || q.Get("idempotency_key") == "" {
		err = &dto.TeamProtocolError{Code: "team_visual_decision_invalid", Message: "one idempotency_key is required", HTTPStatus: 400}
	}
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	result, err := (service.TeamVisualConfirmationService{DB: model.DB}).ReadDecisionByIdempotency(c.Request.Context(), teamRuntimeOwner(c), c.Param("project_id"), q.Get("idempotency_key"))
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}
