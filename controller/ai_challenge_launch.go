package controller

import (
	"bytes"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
)

// The launch URL is opened in a new tab. The authenticated panel cookie travels
// only over the internal backchannel, never in a browser URL or response.
func AIChallengeLaunch(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	if c.GetHeader("Sec-Fetch-Site") == "cross-site" {
		c.Status(http.StatusForbidden)
		return
	}
	cookie, err := c.Cookie("session")
	if err != nil || cookie == "" {
		c.Status(http.StatusUnauthorized)
		return
	}
	request, client, err := service.AIChallengeRequest(c.Request.Context(), "POST", "/admin/panel-session", nil)
	if err != nil {
		c.String(503, "游戏连接暂时不可用，请返回商城重试。")
		return
	}
	raw, err := common.Marshal(map[string]interface{}{"cookie": cookie, "user_id": c.GetInt("id")})
	if err != nil {
		c.Status(500)
		return
	}
	request.Body = io.NopCloser(bytes.NewReader(raw))
	request.ContentLength = int64(len(raw))
	response, err := client.Do(request)
	if err != nil {
		c.String(503, "游戏连接暂时不可用，请返回商城重试。")
		return
	}
	defer response.Body.Close()
	var result struct {
		Ticket string `json:"ticket"`
	}
	if response.StatusCode != 200 || common.DecodeJson(io.LimitReader(response.Body, 1024), &result) != nil || len(result.Ticket) != 64 {
		c.String(503, "游戏登录同步失败，请返回商城重试。")
		return
	}
	c.Redirect(303, "/game/aijisu/#ticket="+result.Ticket)
}
