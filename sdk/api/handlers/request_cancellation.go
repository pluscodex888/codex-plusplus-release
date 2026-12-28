package handlers

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/errorregression"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/interfaces"
)

// A disconnected caller and a typed local cancellation are both required.
// This records transport state, not an explicit user cancellation or permission
// to replay the request. A live caller or an independent provider failure keeps
// the original response path.
func writeRequestCancellation(c *gin.Context, msg *interfaces.ErrorMessage) bool {
	if c.Request == nil || msg == nil ||
		(msg.StatusCode > 0 && msg.StatusCode != http.StatusInternalServerError) ||
		!errors.Is(c.Request.Context().Err(), context.Canceled) ||
		!errors.Is(msg.Error, context.Canceled) {
		return false
	}
	var upstreamStatus interface{ StatusCode() int }
	if errors.As(msg.Error, &upstreamStatus) && upstreamStatus.StatusCode() > 0 {
		return false
	}
	const clientClosedRequest = 499
	errorregression.FailureError(c.Request.Context(), "downstream_write", clientClosedRequest, "context_canceled", msg.Error)
	c.Status(clientClosedRequest)
	return true
}
