package channel

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/pkg/levelwire"
	"github.com/QuantumNous/new-api/pkg/modelidentity"
	"github.com/QuantumNous/new-api/pkg/requesttrace"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func modelIdentityRequested(c *gin.Context) bool {
	return c != nil && c.Request != nil && modelidentity.Requested(c.Request.Context())
}

func modelIdentityEligible(c *gin.Context, info *relaycommon.RelayInfo) bool {
	return modelIdentityRequested(c) && info != nil &&
		modelidentity.Matches(c.Request.Context(), info.UserId) &&
		c.Request.Method == http.MethodPost && c.Request.URL.Path == "/v1/responses" &&
		info.RelayMode == constant.RelayModeResponses &&
		!c.GetBool("context_compaction_private_round") && !c.GetBool("context_compaction_native_round")
}

// withNegotiatedModelIdentity runs after provider conversion, parameter
// overrides and final URL/model resolution. Internal CPA bodies stay unchanged:
// only its authenticated, physical-attempt resolver knows the destination.
func withNegotiatedModelIdentity(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader, targetURL string, applicationChat bool) (io.Reader, error) {
	if !modelIdentityEligible(c, info) || isInternalCLIProxyTarget(targetURL) {
		return body, nil
	}
	raw, err := io.ReadAll(io.LimitReader(body, responsescompat.ModelIdentityMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > responsescompat.ModelIdentityMaxBytes {
		modelIdentityDecision(c, "document_too_large")
		return io.MultiReader(bytes.NewReader(raw), body), nil
	}
	format, actualModel := "", ""
	root := gjson.ParseBytes(raw)
	switch {
	case root.Get("input").Exists() || root.Get("previous_response_id").Exists():
		format, actualModel = "responses", root.Get("model").String()
	case root.Get("messages").IsArray():
		format, actualModel = "chat", root.Get("model").String()
		if applicationChat {
			format = "chat_application"
		}
	case root.Get("contents").IsArray():
		// Gemini has no model in its JSON. Its URL is built after the native
		// adapter strips reasoning suffixes; use that exact path, not the
		// selected/mapped model cached before GetRequestURL.
		if target, parseErr := url.Parse(targetURL); parseErr == nil {
			for _, action := range []string{":generateContent", ":streamGenerateContent"} {
				if strings.HasSuffix(target.Path, action) {
					parts := strings.Split(strings.TrimSuffix(target.Path, action), "/models/")
					if len(parts) == 2 && !strings.Contains(parts[1], "/") {
						format, actualModel = "gemini", parts[1]
					}
				}
			}
		}
	}
	projected, reason := responsescompat.ProjectModelIdentityWire(raw, actualModel, format)
	modelIdentityDecision(c, reason)
	info.UpstreamRequestBodySize = int64(len(projected))
	return bytes.NewReader(projected), nil
}

func modelIdentityDecision(c *gin.Context, reason string) {
	// Reasons are a fixed local vocabulary. Never log a private wire alias,
	// identity proof, user instruction or body.
	requesttrace.Get(c.Request.Context()).Event("model_identity_projection", map[string]any{"reason": reason})
}

// applyModelIdentityTransport is invoked at every existing send boundary,
// after all caller/channel headers and levelwire signing. In particular, the
// bounded unstarted-pool recovery refreshes the level nonce and needs a new MAC.
func applyModelIdentityTransport(c *gin.Context, info *relaycommon.RelayInfo, req *http.Request) error {
	modelidentity.Clear(req.Header)
	if !modelIdentityEligible(c, info) || req.URL == nil || !isInternalCLIProxyTarget(req.URL.String()) {
		return nil
	}
	if req.Method != http.MethodPost || (req.URL.Path != "/v1/responses" && req.URL.Path != "/v1/server-assistant/responses" &&
		req.URL.Path != "/v1/chat/completions" && req.URL.Path != "/v1/server-assistant/chat/completions") {
		// Public opt-in remains Responses-only. A native adaptor may convert
		// that authenticated request to Chat; carry the feature only to these
		// exact internal APIs with their independently signed target path.
		modelIdentityDecision(c, "unsupported_internal_endpoint")
		return nil
	}
	if req.Header.Get("X-Answer-Level-Method") != req.Method || req.Header.Get("X-Answer-Level-Path") != req.URL.EscapedPath() {
		return errors.New("model_identity_identity_target_invalid")
	}
	key, err := levelwire.LoadKey()
	if err != nil {
		return err
	}
	return modelidentity.Sign(req.Header, key, info.UserId, time.Now())
}
