package controller

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/QuantumNous/new-api/pkg/errorregression"
)

var regressionID = regexp.MustCompile(`^[a-f0-9]{32}$`)

// CPA evidence is fetched with a purpose-bound service signature. No service
// credential reaches the browser; this endpoint must remain behind RootAuth.
func ProxyCPAErrorRegressions(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	base := strings.TrimRight(os.Getenv("CLI_PROXY_API_INTERNAL_URL"), "/")
	if base == "" {
		base = "http://cli-proxy-api:8317"
	}
	endpoint := base + "/v0/internal/error-regressions"
	if id := c.Param("id"); id != "" {
		if !regressionID.MatchString(id) {
			c.JSON(400, gin.H{"error": "invalid_regression_id"})
			return
		}
		endpoint += "/" + id
	}
	archive := strings.HasSuffix(c.FullPath(), "/context")
	if archive {
		endpoint += "/context"
	}
	query := url.Values{}
	for _, name := range []string{"status", "before", "cursor_id", "limit"} {
		if v := c.Query(name); v != "" {
			query.Set(name, v)
		}
	}
	endpoint += "?" + query.Encode()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	var body []byte
	if c.Request.Method == http.MethodPatch {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 12<<10)
		var err error
		body, err = io.ReadAll(c.Request.Body)
		if err != nil {
			c.JSON(413, gin.H{"error": "regression_update_too_large"})
			return
		}
	}
	req, err := http.NewRequestWithContext(ctx, c.Request.Method, endpoint, bytes.NewReader(body))
	if err != nil {
		c.JSON(500, gin.H{"error": "cpa_regression_request_failed"})
		return
	}
	if err = errorregression.SignInternal(req, body, fmt.Sprintf("newapi-admin:%d", c.GetInt("id"))); err != nil {
		c.JSON(503, gin.H{"error": "regression_service_authority_unavailable"})
		return
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		c.JSON(502, gin.H{"error": "cpa_regression_service_unavailable"})
		return
	}
	defer resp.Body.Close()
	if archive && resp.StatusCode == 200 {
		c.Header("Content-Type", "application/gzip")
		c.Header("Content-Disposition", `attachment; filename="`+c.Param("id")+`.jsonl.gz"`)
	} else {
		c.Header("Content-Type", "application/json")
	}
	c.Status(resp.StatusCode)
	_, _ = io.Copy(c.Writer, io.LimitReader(resp.Body, 140<<20))
}
