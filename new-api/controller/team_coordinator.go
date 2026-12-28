package controller

import (
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Mutating control requests carry the original authenticated request context.
// Status polling is read-only and never launches a model call.
func advanceTeamGapCoordinator(c *gin.Context, runID string) (*service.TeamCoordinatorResult, error) {
	s := teamRuntimeRunService(c.Request.Context())
	if _, err := s.ReconcileExpertClaimsForRun(c.Request.Context(), teamRuntimeOwner(c), runID); err != nil {
		return nil, err
	}
	result, err := s.ReplanForOpenGaps(c.Request.Context(), teamRuntimeOwner(c), runID)
	if err != nil {
		return nil, err
	}
	if result.State != "awaiting_quiescence" {
		return result, nil
	}
	CancelTeamPlannerRequests(runID)
	service.CancelTeamRoleRelayRequests(runID)
	run, err := s.Read(c.Request.Context(), teamRuntimeOwner(c), runID)
	if err != nil {
		return nil, err
	}
	if err = s.ReconcileQuiescence(c.Request.Context(), teamRuntimeOwner(c), runID, run.ClientInstanceID); err != nil {
		return result, err
	}
	result.State = "planning"
	if err = EnqueueTeamPlanner(c, runID); err != nil {
		return result, err
	}
	return result, nil
}
