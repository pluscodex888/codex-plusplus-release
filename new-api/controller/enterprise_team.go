package controller

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const enterpriseTeamBodyLimit = 8 * 1024
const enterpriseTeamClientVersion = "new-api-web/enterprise-v1"

type enterpriseTeamApplyRequest struct {
	EnterpriseCode  string `json:"enterprise_code"`
	EmployeeName    string `json:"employee_name"`
	Description     string `json:"description"`
	ClientRequestID string `json:"client_request_id"`
}

type enterpriseTeamWithdrawRequest struct {
	ClientRequestID            string `json:"client_request_id"`
	ExpectedApplicationVersion int64  `json:"expected_application_version"`
}

func GetEnterpriseTeamAssociation(c *gin.Context) {
	forwardEnterpriseTeam(c, "/api/internal/v1/relay/team-association/query", "", nil)
}

func ApplyEnterpriseTeamAssociation(c *gin.Context) {
	idempotencyKey, ok := enterpriseTeamIdempotencyKey(c)
	if !ok {
		enterpriseTeamError(c, http.StatusBadRequest, "INVALID_ARGUMENT", nil)
		return
	}
	var input enterpriseTeamApplyRequest
	if !decodeEnterpriseTeamBody(c, &input) || !validEnterpriseTeamApply(input) {
		enterpriseTeamError(c, http.StatusBadRequest, "INVALID_ARGUMENT", nil)
		return
	}
	forwardEnterpriseTeam(c, "/api/internal/v1/relay/team-association/applications", idempotencyKey,
		map[string]any{"enterprise_code": input.EnterpriseCode, "employee_name": input.EmployeeName,
			"description": input.Description, "client_request_id": input.ClientRequestID,
			"client_version": enterpriseTeamClientVersion})
}

func validEnterpriseTeamApply(input enterpriseTeamApplyRequest) bool {
	if len(input.EnterpriseCode) != 64 {
		return false
	}
	for _, character := range input.EnterpriseCode {
		if !((character >= '0' && character <= '9') || (character >= 'a' && character <= 'f')) {
			return false
		}
	}
	return boundedTrimmed(input.EmployeeName, 1, 64) &&
		boundedTrimmed(input.Description, 1, 500) &&
		canonicalUUID(input.ClientRequestID)
}

func WithdrawEnterpriseTeamAssociation(c *gin.Context) {
	idempotencyKey, ok := enterpriseTeamIdempotencyKey(c)
	if !ok || !boundedToken(c.Param("application_id"), 8, 128) {
		enterpriseTeamError(c, http.StatusBadRequest, "INVALID_ARGUMENT", nil)
		return
	}
	var input enterpriseTeamWithdrawRequest
	if !decodeEnterpriseTeamBody(c, &input) || !canonicalUUID(input.ClientRequestID) ||
		input.ExpectedApplicationVersion <= 0 {
		enterpriseTeamError(c, http.StatusBadRequest, "INVALID_ARGUMENT", nil)
		return
	}
	path := "/api/internal/v1/relay/team-association/applications/" + c.Param("application_id") + "/withdraw"
	forwardEnterpriseTeam(c, path, idempotencyKey, map[string]any{
		"client_request_id":            input.ClientRequestID,
		"expected_application_version": input.ExpectedApplicationVersion,
		"client_version":               enterpriseTeamClientVersion,
	})
}

func forwardEnterpriseTeam(c *gin.Context, path, idempotencyKey string, payload map[string]any) {
	identity, err := model.GetAnswerEnterpriseIdentityContext(c.GetInt("id"))
	if err != nil {
		enterpriseTeamError(c, http.StatusForbidden, "ANSWER_ACCOUNT_REQUIRED", nil)
		return
	}
	requestID := "relay_" + uuid.NewString()
	snapshot, err := service.ForwardEnterpriseAssociation(c.Request.Context(), path, idempotencyKey,
		service.EnterpriseAssociationContext{AnswerAccountID: identity.AccountID,
			AnswerAuthVersion: identity.AuthVersion, AnswerSecurityRevision: identity.SecurityRevision,
			ClientIP: strings.TrimSpace(c.ClientIP()), RequestID: requestID}, payload)
	if err == nil {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": snapshot})
		return
	}
	var upstream *service.EnterpriseAssociationUpstreamError
	if errors.As(err, &upstream) {
		status := upstream.Status
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		var data any
		if upstream.CurrentAssociation != nil {
			data = gin.H{"current_association": upstream.CurrentAssociation}
		}
		enterpriseTeamError(c, status, upstream.Code, data)
		return
	}
	enterpriseTeamError(c, http.StatusServiceUnavailable, "DEPENDENCY_UNAVAILABLE", nil)
}

func decodeEnterpriseTeamBody(c *gin.Context, target any) bool {
	if c.ContentType() != "application/json" || c.Request.Body == nil {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, enterpriseTeamBodyLimit+1))
	return err == nil && len(body) > 0 && len(body) <= enterpriseTeamBodyLimit && common.DecodeJsonStrict(body, target) == nil
}

func enterpriseTeamIdempotencyKey(c *gin.Context) (string, bool) {
	values := c.Request.Header.Values("Idempotency-Key")
	if len(values) != 1 || !boundedToken(values[0], 8, 128) {
		return "", false
	}
	return values[0], true
}

func boundedToken(value string, minimum, maximum int) bool {
	if len(value) < minimum || len(value) > maximum || strings.TrimSpace(value) != value {
		return false
	}
	for _, character := range value {
		if (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') || character == '-' || character == '_' || character == '.' {
			continue
		}
		return false
	}
	return true
}

func boundedTrimmed(value string, minimum, maximum int) bool {
	return len(value) >= minimum && len(value) <= maximum && strings.TrimSpace(value) == value
}

func canonicalUUID(value string) bool {
	parsed, err := uuid.Parse(value)
	return err == nil && parsed.String() == strings.ToLower(value)
}

func enterpriseTeamError(c *gin.Context, status int, code string, data any) {
	c.Header("Cache-Control", "no-store")
	c.JSON(status, gin.H{"success": false, "message": code, "data": data})
}
