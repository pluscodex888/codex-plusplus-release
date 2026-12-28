package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolproof"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/serverassistant"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	"github.com/tidwall/gjson"
)

// Only signed pool traffic is read here. Ordinary model requests retain their
// original body/latency path. Bind before a router or translator changes bytes.
func (s *Server) poolRoutingMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		token := c.GetHeader(poolrouting.RequestHeader)
		if token == "" {
			c.Next()
			return
		}
		if s.handlers == nil || s.handlers.AuthManager == nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "pool_runtime_unavailable", "message": "Pool routing is not ready"}})
			return
		}
		var modelBody []byte
		var digest string
		if c.Request.URL.Path == "/v1/server-assistant/responses" || c.Request.URL.Path == "/v1/server-assistant/chat/completions" {
			// Hash each incoming fragment as the envelope parser reads its two
			// parts. Never allocate an additional complete multipart wire body.
			wire := c.Request.Body
			defer wire.Close()
			length := c.Request.ContentLength
			limited := &io.LimitedReader{R: wire, N: serverassistant.MaxMultipartBytes + 1}
			hash := sha256.New()
			stream := io.TeeReader(limited, hash)
			c.Request.Body = io.NopCloser(stream)
			unwrapped := false
			serverassistant.ResponsesMiddleware(func(c *gin.Context) {
				modelBody = serverassistant.FromContext(c.Request.Context()).RequestBody()
				unwrapped = modelBody != nil
			})(c)
			if c.IsAborted() {
				return
			}
			if !unwrapped {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "pool_body_invalid"}})
				return
			}
			// Also drain here when an earlier trusted middleware supplied the
			// typed envelope. A closing MIME boundary is not the HTTP body EOF.
			_, err := io.Copy(io.Discard, stream)
			if limited.N == 0 {
				c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"error": gin.H{"code": "pool_body_invalid"}})
				return
			}
			if err != nil || length > 0 && serverassistant.MaxMultipartBytes+1-limited.N != length {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "pool_body_invalid"}})
				return
			}
			digest = hex.EncodeToString(hash.Sum(nil))
		} else {
			// Ordinary JSON needs one execution buffer. Its budget matches the
			// existing New API request/assistant-part admission budget.
			if c.Request.ContentLength > serverassistant.MaxPartBytes {
				c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"error": gin.H{"code": "pool_body_invalid"}})
				return
			}
			body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, serverassistant.MaxPartBytes))
			if err != nil {
				c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"error": gin.H{"code": "pool_body_invalid"}})
				return
			}
			// A positive length is authoritative. Zero with a non-nil Body can
			// also mean unknown for requests constructed inside the process.
			if c.Request.ContentLength > 0 && int64(len(body)) != c.Request.ContentLength {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "pool_body_invalid"}})
				return
			}
			c.Request.Body = io.NopCloser(bytes.NewReader(body))
			modelBody = body
			sum := sha256.Sum256(body)
			digest = hex.EncodeToString(sum[:])
		}
		if manager := s.handlers.AuthManager; manager != nil {
			if ready, _ := manager.PoolRuntimeStatus(); !ready {
				s.tryRecoverPoolRuntime(c.Request.Context())
			}
		}
		// Identity binds the complete authenticated wire envelope, while model
		// selection uses its ordinary JSON part. Keep raw history in the context.
		entryModel := signedPoolEntryModel(c.Request, modelBody)
		ctx := c.Request.Context()
		var err error
		if poolrouting.IsImageIngress(c.Request.URL.Path, entryModel, modelBody) {
			ctx, err = s.handlers.AuthManager.VerifyImagePoolIngressDigest(c.Request.Context(), token, c.Request.Method, c.Request.URL.Path, entryModel, digest, modelBody)
		} else {
			ctx, err = s.handlers.AuthManager.VerifyPoolIngressDigest(ctx, token, c.Request.Method, c.Request.URL.Path, entryModel, digest)
		}
		if err != nil {
			if errors.Is(err, auth.ErrPoolRuntimeUnavailable) {
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "pool_runtime_unavailable", "message": err.Error()}})
				return
			}
			if errors.Is(err, auth.ErrPoolRuntimeRevisionChanged) {
				c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": gin.H{"code": "pool_runtime_revision_changed", "message": err.Error()}})
				return
			}
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": gin.H{"code": "pool_request_rejected", "message": err.Error()}})
			return
		}
		c.Request = c.Request.WithContext(ctx)
		if err := serverassistant.VerifyNativeEnvelope(c); err != nil {
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": gin.H{"code": "pool_assistant_native_rejected", "message": "Assistant native history binding is invalid"}})
			return
		}
		c.Request.Header.Del(poolrouting.RequestHeader)
		// An original upstream SSE error may finish before a StreamResult is
		// returned. It still belongs to this verified billing request. Publish
		// ownership here so HTTP 200 error streams retain their real error instead
		// of being replaced by New API's missing-managed-response guard.
		// This marker is not a success receipt; settlement remains independent.
		c.Header("X-Aiopentool-Pool-Managed", "v1")
		c.Next()
	}
}

func signedPoolEntryModel(request *http.Request, modelBody []byte) string {
	if request.URL.Path == "/v1/images/edits" {
		if typ, _, _ := mime.ParseMediaType(request.Header.Get("Content-Type")); typ == "multipart/form-data" {
			// Preserve the signed bytes and the original edit attachment for the handler.
			wire := request.Clone(request.Context())
			wire.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(modelBody)), nil }
			return poolproof.ImageRequestModel(wire)
		}
	}
	return gjson.GetBytes(modelBody, "model").Str
}

// tryRecoverPoolRuntime gives a signed request one bounded chance to repair a
// startup/publication race from the local saved configuration. It never does
// discovery, model calls, or retries a request after admission; VerifyPool...
// still remains the only admission gate.
func (s *Server) tryRecoverPoolRuntime(ctx context.Context) {
	if s == nil || s.mgmt == nil {
		return
	}
	s.recoverPoolRuntime(ctx, s.mgmt.PreparePoolRuntime)
}

// Requests arriving during the same local publication share its completion.
// This wait is limited to unavailable runtimes, honors caller cancellation and
// never resends an admitted request or holds a lock while publishing.
func (s *Server) recoverPoolRuntime(ctx context.Context, prepare func() error) {
	if ctx.Err() != nil {
		return
	}
	s.poolRuntimeRecoveryMu.Lock()
	if done := s.poolRuntimeRecoveryDone; done != nil {
		s.poolRuntimeRecoveryMu.Unlock()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-done:
		case <-ctx.Done():
		case <-timer.C:
		}
		return
	}
	if !s.poolRuntimeRecoveryAt.IsZero() && time.Since(s.poolRuntimeRecoveryAt) < 5*time.Second {
		s.poolRuntimeRecoveryMu.Unlock()
		return
	}
	done := make(chan struct{})
	s.poolRuntimeRecoveryDone = done
	s.poolRuntimeRecoveryAt = time.Now()
	s.poolRuntimeRecoveryMu.Unlock()
	defer func() {
		s.poolRuntimeRecoveryMu.Lock()
		s.poolRuntimeRecoveryAt = time.Now()
		s.poolRuntimeRecoveryDone = nil
		close(done)
		s.poolRuntimeRecoveryMu.Unlock()
	}()
	_ = prepare()
}
