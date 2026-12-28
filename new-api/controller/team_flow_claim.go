package controller

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// ClaimTeamFlowCheck accepts a fixed identity only. Model selection, price,
// role, tools, budget and expiry are always read or computed by the server.
func ClaimTeamFlowCheck(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	body := c.Request.Body
	if body == nil {
		body = http.NoBody
	}
	reader := http.MaxBytesReader(c.Writer, body, 4096)
	defer reader.Close()
	raw, err := io.ReadAll(reader)
	var request dto.TeamFlowCheckClaimRequest
	if err != nil || common.DecodeJsonStrict(raw, &request) != nil {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_flow_claim_invalid", Message: "invalid flow check claim", HTTPStatus: 400})
		return
	}
	if err = service.ValidateTeamFlowCheckClaimRequest(request); err != nil {
		teamRuntimeError(c, err)
		return
	}
	authorizationExpiry, err := teamFlowClaimAuthorizationExpiry(c, time.Now().Unix())
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	s := teamRuntimeRunService(ctx)
	owner := teamRuntimeOwner(c)
	prepared, err := s.PrepareFlowCheckExecution(ctx, owner, c.Param("run_id"), c.Param("check_id"), request.ClientInstanceID)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	var quote model.TeamRoleQuote
	if prepared.OriginalQuote != nil {
		// An uncertain original execution keeps its original price and expiry.
		// Reconciliation does not estimate or purchase another model invocation.
		quote = *prepared.OriginalQuote
	} else {
		if err = service.ValidateTeamModelToken(c, prepared.Task.Model); err != nil {
			teamRuntimeError(c, err)
			return
		}
		quote, err = quoteTeamRoleTask(c, &prepared.Run, prepared.Task, prepared.InputBytes)
		if err != nil {
			teamRuntimeError(c, err)
			return
		}
	}
	result, err := s.ClaimFlowCheckExecution(ctx, owner, c.Param("run_id"), c.Param("check_id"), request, quote, authorizationExpiry)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

func teamFlowClaimAuthorizationExpiry(c *gin.Context, now int64) (int64, error) {
	invalid := &dto.TeamProtocolError{Code: "team_flow_authorization_expired", Message: "flow check requires current authenticated authorization", HTTPStatus: 403}
	value, ok := c.Get("token_expired_time")
	if !ok {
		return 0, invalid
	}
	expiry, ok := value.(int64)
	if !ok || expiry != -1 && expiry <= now {
		return 0, invalid
	}
	// Unlimited API tokens still cannot authorize an unbounded check. The
	// service applies the shorter role-specific and original-claim deadlines.
	deadline := now + 600
	if expiry > 0 {
		deadline = min(deadline, expiry)
	}
	if source, present := service.GetTeamCommandGatewaySource(c.Request.Context()); present && source.Device.AuthorizationExpiresAtMS > 0 {
		deadline = min(deadline, source.Device.AuthorizationExpiresAtMS/1000)
	}
	if deadline <= now {
		return 0, invalid
	}
	return deadline, nil
}
