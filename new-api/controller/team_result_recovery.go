package controller

import (
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
)

// GetTeamResultRecoveryCapabilities uses only identity established by the
// authenticated-owner middleware. Recovery does not require new-work gates.
func GetTeamResultRecoveryCapabilities(c *gin.Context) {
	owner := common.GetContextKeyString(c, constant.ContextKeyAnswerUserID)
	if c.GetInt("id") <= 0 || owner == "" {
		teamFailure(c, http.StatusUnauthorized, "authenticated team owner is required")
		return
	}
	teamOK(c, gin.H{
		"protocol":                "team-result-recovery/v1",
		"result_recovery_enabled": true,
		"owner_scope":             teamBridgeOwnerScope{AnswerUserID: owner, RelayUserID: strconv.Itoa(c.GetInt("id"))},
	})
}
