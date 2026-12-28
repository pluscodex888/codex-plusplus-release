package middleware

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// RelayPoolUserAuth preserves panel sessions and explicitly accepts the
// desktop's Answer identity only on the pool options/switch routes. It does
// not turn an Answer credential into a New API administrator access token.
func RelayPoolUserAuth() gin.HandlerFunc {
	return relayPoolUserAuth(model.AuthenticateWithAnswerToken, UserAuth())
}

func relayPoolUserAuth(authenticate func(context.Context, string) (*model.User, error), panelAuth gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		token, supplied := c.Request.Header[http.CanonicalHeaderKey("X-Answer-Access-Token")]
		if !supplied {
			panelAuth(c)
			return
		}
		if len(token) != 1 || strings.TrimSpace(token[0]) == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "message": "Answer login required"})
			return
		}
		user, err := authenticate(c.Request.Context(), strings.TrimSpace(token[0]))
		if errors.Is(err, model.ErrDatabase) {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "identity service unavailable"})
			return
		}
		if err != nil || user == nil || !model.IsAnswerIdentityUser(user) ||
			user.Id <= 0 || user.Status != common.UserStatusEnabled ||
			!validUserInfo(user.Username, user.Role) || user.Role < common.RoleCommonUser {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "message": "Answer login invalid or expired"})
			return
		}
		// Use the verified identity, never a client-supplied New-Api-User ID.
		c.Set("id", user.Id)
		c.Set("username", user.Username)
		c.Set("role", user.Role)
		c.Set("group", user.Group)
		c.Set("user_group", user.Group)
		c.Set("use_access_token", true)
		c.Header("Cache-Control", "no-store")
		c.Next()
	}
}
