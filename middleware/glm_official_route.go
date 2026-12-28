package middleware

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Both callers run after TokenAuth. TeamRoleRelay consumes before its immutable
// authorization snapshot; Distribute also covers internal authenticated routes.
func consumeGLMOfficialRoute(c *gin.Context, raw []byte) ([]byte, error) {
	owner := service.TeamAssistantRelayOwner{UserID: c.GetInt("id"), TokenID: c.GetInt("token_id"),
		AnswerUserID: common.GetContextKeyString(c, constant.ContextKeyAnswerUserID)}
	cleanedProof, proof, present, proofErr := (service.TeamAssistantRelayProofVerifier{DB: model.DB}).Verify(c.Request.Context(), owner, c.Request, raw)
	if present {
		// Remove the bearer-like proof from every request-body cache even on a
		// rejected request, before any audit/conversion/upstream handler can run.
		if len(cleanedProof) == 0 {
			cleanedProof = []byte(`{}`)
		}
		if err := replaceTeamRoleBody(c, cleanedProof); err != nil {
			return nil, err
		}
		if proofErr != nil {
			return cleanedProof, proofErr
		}
		if err := service.ValidateTeamModelToken(c, "glm-5.3-flash"); err != nil {
			return cleanedProof, err
		}
		c.Request = c.Request.WithContext(service.WithTeamAssistantRelayProof(c.Request.Context(), proof))
		raw = cleanedProof
	} else if proofErr != nil {
		return raw, proofErr
	}
	cleaned, requested, err := service.ConsumeGLMOfficialRoutePreference(raw)
	if err != nil || !requested {
		return raw, err
	}
	if c.GetInt("token_id") <= 0 {
		return raw, errors.New("metadata.aiopentool_provider_route requires token authentication")
	}
	if c.Request.Method != http.MethodPost || (c.Request.URL.Path != "/v1/responses" && c.Request.URL.Path != "/v1/chat/completions") {
		return raw, errors.New("metadata.aiopentool_provider_route requires Responses or Chat Completions")
	}
	if err := replaceTeamRoleBody(c, cleaned); err != nil {
		return raw, err
	}
	// A legacy client hint is not an assistant grant. The role middleware or
	// server planner establishes trusted scope independently after TokenAuth.
	return cleaned, nil
}

func rejectGLMOfficialRouteError(c *gin.Context, err error) {
	var protocol *dto.TeamProtocolError
	if errors.As(err, &protocol) {
		c.Header("X-Should-Retry", "false")
		teamRoleRelayError(c, err)
		return
	}
	rejectUnreadTeamModelBody(c, err)
}
