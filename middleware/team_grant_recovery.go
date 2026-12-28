package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/gin-gonic/gin"
)

var teamGrantRecoveryIdentifier = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,128}$`)
var teamGrantRecoveryDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// TeamGrantExecutionGate preserves the execution gate for issuance and renewal.
// Only a complete, read-only recovery request can remain observable after a
// runtime consumer is disabled. Authentication and owner checks still follow.
func TeamGrantExecutionGate() gin.HandlerFunc {
	execution, control := TeamExecutionGate(), TeamControlProtocolGate()
	return func(c *gin.Context) {
		if common.GetEnvOrDefaultBool("TEAM_EXECUTION_ENABLED", false) && common.GetEnvOrDefaultBool("TEAM_PLANNER_ENABLED", false) && common.GetEnvOrDefaultBool("TEAM_ROLE_RELAY_ENABLED", false) {
			execution(c)
			return
		}
		// Never re-encode a secret-bearing body. Restore the exact bytes for the
		// controller's existing strict decoder, without logging request content.
		reader := http.MaxBytesReader(c.Writer, c.Request.Body, dto.TeamContextByteBudget)
		body, err := io.ReadAll(reader)
		_ = reader.Close()
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		if err == nil && isTeamGrantRecoveryRequest(body) {
			control(c)
			return
		}
		execution(c)
	}
}

// Classification is deliberately narrower than the controller's grant DTO:
// mutation fields, case aliases, missing/null fences and duplicate keys cannot
// turn an issue/renew request into a gate-off observation.
func isTeamGrantRecoveryRequest(body []byte) bool {
	var fields map[string]json.RawMessage
	if common.DecodeJsonStrict(body, &fields) != nil || len(fields) < 4 || len(fields) > 5 {
		return false
	}
	for key, value := range fields {
		switch key {
		case "task_id", "client_instance_id", "grant_token", "dispatch_id", "recover_grant":
		default:
			return false
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return false
		}
	}
	var request struct {
		TaskID           string                        `json:"task_id"`
		ClientInstanceID string                        `json:"client_instance_id"`
		GrantToken       string                        `json:"grant_token"`
		DispatchID       string                        `json:"dispatch_id"`
		RecoverGrant     *dto.TeamGrantRecoveryBinding `json:"recover_grant"`
	}
	if common.DecodeJsonStrict(body, &request) != nil || request.RecoverGrant == nil || !teamGrantRecoveryIdentifier.MatchString(request.TaskID) || !teamGrantRecoveryIdentifier.MatchString(request.ClientInstanceID) || !teamGrantRecoveryDigest.MatchString(request.GrantToken) || request.DispatchID != "" && !teamGrantRecoveryIdentifier.MatchString(request.DispatchID) {
		return false
	}
	var bindingFields map[string]json.RawMessage
	if common.Unmarshal(fields["recover_grant"], &bindingFields) != nil || len(bindingFields) != 6 {
		return false
	}
	for key, value := range bindingFields {
		switch key {
		case "session_id", "workspace_epoch", "run_version", "worker_epoch", "task_revision", "bundle_digest":
		default:
			return false
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return false
		}
	}
	binding := request.RecoverGrant
	return teamGrantRecoveryIdentifier.MatchString(binding.SessionID) && teamGrantRecoveryIdentifier.MatchString(binding.WorkspaceEpoch) && binding.RunVersion >= 0 && binding.WorkerEpoch >= 0 && binding.TaskRevision > 0 && teamGrantRecoveryDigest.MatchString(binding.BundleDigest)
}
