package middleware

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"net/http"
)

// Independent from discovery and execution: installing context transport must
// never advertise or activate model scheduling by itself.
func TeamContextGate() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !common.GetEnvOrDefaultBool("TEAM_CONTEXT_ENABLED", false) {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "team_context_disabled", "message": "team context is disabled", "retryable": false}})
			return
		}
		if c.GetHeader("X-AiOpenTool-Team-Protocol") != "team-context/v1" {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "team_client_upgrade_required", "message": "team context protocol is required", "retryable": false}})
			return
		}
		c.Next()
	}
}

func TeamExecutionGate() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !common.GetEnvOrDefaultBool("TEAM_EXECUTION_ENABLED", false) {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "team_execution_disabled", "message": "team execution is disabled", "retryable": false}})
			return
		}
		if !common.GetEnvOrDefaultBool("TEAM_PLANNER_ENABLED", false) {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "team_planner_disabled", "message": "team planner is disabled", "retryable": false}})
			return
		}
		if !common.GetEnvOrDefaultBool("TEAM_ROLE_RELAY_ENABLED", false) {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "team_role_relay_disabled", "message": "team role relay is disabled", "retryable": false}})
			return
		}
		if c.GetHeader("X-AiOpenTool-Team-Protocol") != "team-context/v1" {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "team_client_upgrade_required", "message": "team context protocol is required", "retryable": false}})
			return
		}
		c.Next()
	}
}

// TokenAuthReadOnly intentionally omits UserBase.WriteContext. Control reads
// and stop must still use the database-linked Answer owner, never client headers.
func TeamAuthenticatedOwner() gin.HandlerFunc {
	return func(c *gin.Context) {
		userID := c.GetInt("id")
		if userID <= 0 {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		user, err := model.GetUserCache(userID)
		if err != nil || user == nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "team_owner_unavailable", "message": "team owner is temporarily unavailable", "retryable": true}})
			return
		}
		if user.AnswerUserID == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "team_auth_required", "message": "linked team owner is required", "retryable": false}})
			return
		}
		common.SetContextKey(c, constant.ContextKeyAnswerUserID, user.AnswerUserID)
		c.Next()
	}
}

// Turning off new execution must not remove an authenticated user's stop or
// recovery channel for work that was already admitted.
func TeamControlProtocolGate() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetHeader("X-AiOpenTool-Team-Protocol") != "team-context/v1" {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "team_client_upgrade_required", "message": "team context protocol is required", "retryable": false}})
			return
		}
		c.Next()
	}
}
