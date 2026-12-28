package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

var resolveCodexMobileAndroidDownload = model.ResolveAnswerAndroidInstallerDownload

// DownloadCodexMobileAndroid redirects an authenticated wallet user to the
// current Android package URL stored in Answer's download recommendation row.
func DownloadCodexMobileAndroid(c *gin.Context) {
	downloadURL, err := resolveCodexMobileAndroidDownload(c.Request.Context())
	if err != nil {
		common.SysLog("Codex mobile Android download resolution failed")
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"success": false,
			"message": "Android download is temporarily unavailable",
		})
		return
	}

	c.Header("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
	c.Header("CDN-Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Redirect(http.StatusFound, downloadURL)
}
