package handlers

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/interfaces"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/summarywire"
	coreauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v7/sdk/translator"
)

// Verified summary work bypasses client plugins, public aliases and model
// routing. The manager still enforces the signed exact model and physical pool.
func (h *BaseAPIHandler) executeContextSummary(ctx context.Context, protocol, model string, body []byte) ([]byte, http.Header, *interfaces.ErrorMessage) {
	response, err := h.AuthManager.Execute(ctx, nil, coreexecutor.Request{Model: model, Payload: body}, coreexecutor.Options{SourceFormat: sdktranslator.FromString(protocol), ResponseFormat: sdktranslator.FromString(protocol)})
	if err != nil {
		status := http.StatusBadGateway
		if e, ok := err.(interface{ StatusCode() int }); ok && e.StatusCode() > 0 {
			status = e.StatusCode()
		}
		var headers http.Header
		if e, ok := err.(interface{ Headers() http.Header }); ok {
			headers = e.Headers()
		}
		return nil, nil, &interfaces.ErrorMessage{StatusCode: status, Error: err, Addon: headers}
	}
	return response.Payload, response.Headers, nil
}

func writeContextSummaryErrorReceipt(c *gin.Context, msg *interfaces.ErrorMessage) {
	if c != nil && c.Request != nil && coreauth.IsContextSummaryRequest(c.Request.Context()) && msg != nil {
		if receipt := msg.Addon.Get(summarywire.ReceiptHeader); receipt != "" {
			c.Header(summarywire.ReceiptHeader, receipt)
		}
	}
}
