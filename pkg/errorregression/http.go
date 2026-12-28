package errorregression

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

func Metadata(ctx context.Context, model, channel string) {
	if r := Get(ctx); r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.closed {
			return
		}
		if model != "" {
			r.attemptModel = bounded(model, 256)
			if !r.failed || (r.failureAttempt == r.attempt && r.entry.Model == "") {
				r.entry.Model = r.attemptModel
			}
		}
		if channel != "" {
			r.attemptChannel = bounded(channel, 256)
			if !r.failed || (r.failureAttempt == r.attempt && r.entry.Channel == "") {
				r.entry.Channel = r.attemptChannel
			}
		}
	}
}
func bounded(value string, n int) string {
	if len(value) > n {
		return value[:n]
	}
	return value
}

func Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		p := c.Request.URL.Path
		if Default == nil || c.Request.Method != http.MethodPost || !(strings.HasSuffix(p, "/responses") || strings.HasSuffix(p, "/responses/compact") || strings.HasSuffix(p, "/chat/completions") || strings.HasSuffix(p, "/messages") || strings.HasSuffix(p, "/completions") || strings.HasSuffix(p, ":generateContent") || strings.HasSuffix(p, ":streamGenerateContent")) {
			c.Next()
			return
		}
		requestID := c.GetString("__request_id__")
		if requestID == "" {
			requestID = c.GetString("X-Oneapi-Request-Id")
		}
		if requestID == "" {
			requestID = c.GetHeader("X-Request-ID")
		}
		ctx, r := Begin(c.Request.Context(), Default, bounded(requestID, 128))
		if r == nil {
			c.Next()
			return
		}
		c.Request = c.Request.WithContext(ctx)
		Stage(ctx, "request_identity", map[string]any{"user_id": c.GetInt("id"), "token_id": c.GetInt("token_id"), "path": p})
		c.Request.Body = Body(ctx, c.Request.Body, "ingress", false)
		w := &captureWriter{ResponseWriter: c.Writer, ctx: ctx}
		c.Writer = w
		defer func() {
			// Authentication runs after this capture middleware. Never derive
			// the registered owner from caller-controlled request headers.
			if id := c.GetInt("id"); id > 0 {
				Identity(ctx, strconv.Itoa(id), "new_api", c.GetString("answer_user_id"), c.GetString("user_email"))
			}
			if v := recover(); v != nil {
				Failure(ctx, "handler", 500, "handler_panic")
				r.Finish(500)
				panic(v)
			}
			channel := ""
			if id := c.GetInt("channel_id"); id > 0 {
				channel = strconv.Itoa(id)
			}
			Metadata(ctx, c.GetString("original_model"), channel)
			r.mu.Lock()
			r.writeFinalMetadata("authenticated_identity", map[string]any{"user_id": c.GetInt("id"), "relay_user_id": c.GetInt("user_id"), "token_id": c.GetInt("token_id"),
				"registered_email": r.entry.RegisteredEmail, "registered_user_id": r.entry.RegisteredUserID, "user_id_source": r.entry.UserIDSource, "answer_user_id": r.entry.AnswerUserID})
			r.mu.Unlock()
			w.muFinish()
			r.Finish(w.Status())
		}()
		c.Next()
	}
}

type captureWriter struct {
	gin.ResponseWriter
	ctx context.Context
}

func (w *captureWriter) Write(p []byte) (int, error) {
	HTTPStatus(w.ctx, "downstream_response", w.Status())
	Chunk(w.ctx, "downstream_response", p)
	n, err := w.ResponseWriter.Write(p)
	recordDegradationDownstreamWrite(w.ctx, p, n, err)
	if err != nil {
		FailureError(w.ctx, "downstream_write", 0, "network_error", err)
	}
	return n, err
}
func (w *captureWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }
func (w *captureWriter) muFinish()                         { HTTPStatus(w.ctx, "downstream_response", w.Status()) }

// Register must only be called on an authenticated administrator group. It
// intentionally exposes no execute/replay endpoint; archives are inert data.
func Register(group *gin.RouterGroup, actor func(*gin.Context) string) {
	group.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		if Default == nil {
			c.AbortWithStatusJSON(503, gin.H{"error": "regression_archive_unavailable"})
			return
		}
		c.Next()
	})
	group.GET("", func(c *gin.Context) {
		before, _ := strconv.ParseInt(c.Query("before"), 10, 64)
		limit, _ := strconv.Atoi(c.Query("limit"))
		if limit < 1 || limit > 50 {
			limit = 50
		}
		rows, err := Default.List(c.Query("status"), limit, before, c.Query("cursor_id"))
		if err != nil {
			c.JSON(500, gin.H{"error": "regression_list_failed"})
			return
		}
		total, err := Default.Count(c.Query("status"))
		if err != nil {
			c.JSON(500, gin.H{"error": "regression_count_failed"})
			return
		}
		c.JSON(200, gin.H{
			"items":             rows,
			"total":             total,
			"limit":             limit,
			"has_more":          len(rows) == limit,
			"retention_seconds": int(Retention.Seconds()),
		})
	})
	group.GET("/:id", func(c *gin.Context) {
		item, err := Default.Get(c.Param("id"))
		if err != nil {
			c.JSON(404, gin.H{"error": "regression_not_found_or_expired"})
			return
		}
		c.JSON(200, item)
	})
	group.POST("/:id/claim", func(c *gin.Context) {
		owner := strings.TrimSpace(c.GetHeader("X-Regression-Worker"))
		if owner == "" {
			owner = actor(c)
		}
		item, err := Default.Claim(c.Param("id"), owner, 15*time.Minute)
		if err != nil {
			c.JSON(409, gin.H{"error": "regression_claim_conflict_or_expired"})
			return
		}
		c.JSON(200, item)
	})
	group.GET("/:id/context", func(c *gin.Context) {
		body, err := Default.Read(c.Param("id"))
		if err != nil {
			c.JSON(404, gin.H{"error": "regression_context_unavailable"})
			return
		}
		defer body.Close()
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.jsonl.gz"`, c.Param("id")))
		c.Header("Content-Type", "application/gzip")
		c.Status(200)
		_, _ = io.Copy(c.Writer, body)
	})
	group.PATCH("/:id", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 12<<10)
		var input struct {
			Status   string `json:"status"`
			Notes    string `json:"notes"`
			Revision int64  `json:"revision"`
		}
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(400, gin.H{"error": "invalid_regression_update"})
			return
		}
		row, err := Default.Update(c.Param("id"), input.Status, actor(c), input.Notes, input.Revision)
		if err != nil {
			c.JSON(409, gin.H{"error": "invalid_state_revision_conflict_or_expired"})
			return
		}
		c.JSON(200, row)
	})
}
