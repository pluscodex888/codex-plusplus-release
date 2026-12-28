package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/levelwire"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/logging"
	log "github.com/sirupsen/logrus"
)

func (s *Server) getUserRoutingStatus(c *gin.Context) {
	if !levelwire.Authenticate(c) {
		return
	}
	if !c.GetBool(levelwire.VerifiedContextKey) {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "USER_LEVEL_SIGNATURE_REQUIRED"})
		return
	}
	if s.handlers == nil || s.handlers.AuthManager == nil {
		writeUserRoutingStatusFailure(c, errors.New("routing manager unavailable"), "manager_unavailable")
		return
	}
	result, err := s.handlers.AuthManager.UserRoutingStatusContext(c.Request.Context(), c.GetHeader("X-Answer-User-ID"), c.GetHeader("X-Answer-User-Level"), c.GetBool("routing_level_expired"), c.GetHeader("X-AIO-Credential-Group"))
	if err != nil {
		writeUserRoutingStatusFailure(c, err, "admission_read_failed")
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, result)
}

// Only cancellation of the incoming request means the caller has gone away.
// A cancelled internal operation with a live caller remains a service failure.
func writeUserRoutingStatusFailure(c *gin.Context, err error, reason string) {
	status := http.StatusServiceUnavailable
	switch {
	case errors.Is(c.Request.Context().Err(), context.Canceled):
		status, reason = 499, "request_cancelled"
	case errors.Is(c.Request.Context().Err(), context.DeadlineExceeded):
		status, reason = http.StatusGatewayTimeout, "request_deadline_exceeded"
	case errors.Is(err, context.Canceled):
		reason = "admission_operation_cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		reason = "admission_deadline_exceeded"
	}
	requestID := logging.GetRequestID(c.Request.Context())
	if requestID == "" {
		requestID = logging.GenerateRequestID()
	}
	fields := log.Fields{"event": "user_routing_status_failure", "reason": reason, "status": status, "request_id": requestID, "error_type": fmt.Sprintf("%T", err)}
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		fields["storage_error_code"] = coded.Code()
	}
	entry := log.WithFields(fields)
	if status == 499 {
		entry.Info("routing status request cancelled")
	} else {
		entry.Warn("routing status unavailable")
	}
	c.Header("Cache-Control", "no-store")
	c.Header("X-Request-Id", requestID)
	if status == 499 {
		c.Status(status)
		return
	}
	c.JSON(status, gin.H{"error": "ADMISSION_STORE_UNAVAILABLE"})
}
