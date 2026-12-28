package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// Preserve the real HTTP error (including headers and extension fields) while
// still returning an internal failure for billing. Policy messages are the one
// deliberate exception: the existing counted warning replaces message only.
func forwardGLMHTTPError(c *gin.Context, resp *http.Response) *types.NewAPIError {
	defer service.CloseResponseBodyGracefully(resp)
	filtered := *resp
	filtered.Header = relaycommon.GLMResponseHeaders(resp.Header)
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024*1024+1))
	if err != nil {
		return types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	if len(body) > 32*1024*1024 {
		return types.NewOpenAIError(fmt.Errorf("GLM error body exceeds size limit"), types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	parsedResponse := *resp
	parsedResponse.Body = io.NopCloser(bytes.NewReader(body))
	apiErr := service.RelayErrorHandler(c.Request.Context(), &parsedResponse, false)
	if service.CanFailoverGLMChannel(c, apiErr) {
		// Keep the response uncommitted so the request can try the next source.
		// The final failed provider still uses the original-byte path below.
		return apiErr
	}
	apiErr = types.NewError(apiErr, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
	if service.IsCyberPolicyAPIError(apiErr) {
		var root map[string]json.RawMessage
		if common.Unmarshal(body, &root) == nil && root != nil {
			var detail map[string]json.RawMessage
			if common.Unmarshal(root["error"], &detail) == nil && detail != nil {
				detail["message"], _ = common.Marshal(apiErr.ToOpenAIError().Message)
				root["error"], _ = common.Marshal(detail)
			} else {
				root["message"], _ = common.Marshal(apiErr.ToOpenAIError().Message)
			}
			body, _ = common.Marshal(root)
		}
	}
	service.IOCopyBytesGracefully(c, &filtered, body)
	c.Set("glm_upstream_response_forwarded", true)
	return apiErr
}
