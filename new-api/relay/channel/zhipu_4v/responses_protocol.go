package zhipu_4v

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Both endpoints are derived from one administrator-configured authority. A
// custom prefix is kept; the known domestic Responses endpoint is not under
// the older /api/paas/v4 Chat prefix.
func responsesEndpoints(base string) (string, string, error) {
	u, err := url.Parse(base)
	if err != nil || u == nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", "", errors.New("GLM base URL must be an absolute URL without credentials, query, or fragment")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || (u.Hostname() != "localhost" && !net.ParseIP(u.Hostname()).IsLoopback())) {
		return "", "", errors.New("GLM base URL requires HTTPS except on loopback")
	}
	prefix := strings.TrimRight(u.Path, "/")
	if strings.ContainsAny(prefix, "\\\r\n\t ") || strings.Contains(prefix, "//") {
		return "", "", errors.New("invalid GLM endpoint path")
	}
	for _, segment := range strings.Split(prefix, "/") {
		if segment == "." || segment == ".." {
			return "", "", errors.New("invalid GLM endpoint path segment")
		}
	}
	prefix = strings.TrimSuffix(prefix, "/responses")
	prefix = strings.TrimSuffix(prefix, "/chat/completions")
	responsesPath, chatPath := prefix+"/responses", prefix+"/chat/completions"
	if strings.EqualFold(u.Hostname(), "open.bigmodel.cn") && (prefix == "" || prefix == "/api/paas/v4" || prefix == "/api/v1") {
		responsesPath, chatPath = "/api/v1/responses", "/api/paas/v4/chat/completions"
	} else if strings.EqualFold(u.Hostname(), "api.z.ai") && prefix == "" {
		responsesPath, chatPath = "/api/paas/v4/responses", "/api/paas/v4/chat/completions"
	}
	u.Path, u.RawPath = responsesPath, ""
	responsesURL := u.String()
	u.Path = chatPath
	return responsesURL, u.String(), nil
}

// Deliberately requires an explicit protocol/route error code. Bare HTTP status,
// HTML error pages, model errors, policy errors, and authentication failures must
// never cause the request to be resent using another protocol.
func responsesEndpointUnsupported(status int, body []byte) bool {
	if status != 400 && status != 404 && status != 405 && status != 501 {
		return false
	}
	var root map[string]json.RawMessage
	if common.Unmarshal(body, &root) != nil || root == nil {
		return false
	}
	var detail map[string]json.RawMessage
	_ = common.Unmarshal(root["error"], &detail)
	for _, obj := range []map[string]json.RawMessage{root, detail} {
		if rawPresent(obj["param"]) && rawString(obj["param"]) != "" {
			return false
		}
		if rawPresent(obj["param"]) && common.GetJsonType(obj["param"]) != "string" {
			return false
		}
	}
	var parts []string
	for _, obj := range []map[string]json.RawMessage{detail, root} {
		for _, field := range []string{"code", "type", "message", "error"} {
			parts = append(parts, strings.ToLower(rawString(obj[field])))
		}
	}
	combined := strings.Join(parts, " ")
	for _, excluded := range []string{"auth", "permission", "policy", "safety", "cyber", "billing", "quota", "model", "api_key", "api key", "api-key", "access_denied", "access denied", "rate_limit"} {
		if strings.Contains(combined, excluded) {
			return false
		}
	}
	code := rawString(detail["code"])
	if code == "" {
		code = rawString(root["code"])
	}
	switch strings.ToLower(code) {
	case "unsupported_endpoint", "unsupported_protocol", "responses_not_supported":
		return true
	case "not_found", "route_not_found", "endpoint_not_found", "not_implemented":
		return status != 400
	default:
		return false
	}
}

func (a *Adaptor) doResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, reader io.Reader) (resp *http.Response, err error) {
	a.responsesChatFallback = false
	c.Set("glm_responses_chat_fallback", false)
	// A keepalive emitted while probing the native endpoint would commit a
	// downstream success before we know whether a safe fallback is possible.
	disablePing := info.DisablePing
	info.DisablePing = true
	defer func() { info.DisablePing = disablePing }()
	// Both protocol attempts, including consumption of the final stream, share
	// one budget. The shared request helper propagates this incoming context.
	if common.RelayTimeout > 0 {
		originalRequest := c.Request
		ctx, cancel := context.WithTimeout(c.Request.Context(), time.Duration(common.RelayTimeout)*time.Second)
		c.Request = c.Request.WithContext(ctx)
		defer func() {
			// The provider attempt owns this deadline. A failed attempt must not
			// leave the caller canceled before the next configured provider runs.
			c.Request = originalRequest
			if err != nil || resp == nil || resp.Body == nil {
				cancel()
				return
			}
			resp.Body = &cancelReadCloser{ReadCloser: resp.Body, cancel: cancel}
		}()
	}
	body, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("read GLM Responses request: %w", err)
	}
	if teamRelay := service.TeamModelRelayFromContext(c.Request.Context()); teamRelay != nil {
		// The server-owned planner uses one deterministic GLM Chat conversion.
		// A protocol probe would create another unjournaled upstream attempt.
		if err := teamRelay.ValidateOutbound(body); err != nil {
			return nil, err
		}
		if role := service.TeamRoleRelayFromContext(c.Request.Context()); role != nil && len(role.Authorization.ClientMetadata) > 0 {
			// The correlation metadata remains in the audited role request and
			// is restored by the Chat response bridge; it is not model input.
			var request map[string]json.RawMessage
			if err := common.Unmarshal(body, &request); err != nil {
				return nil, err
			}
			delete(request, "metadata")
			body, err = common.Marshal(request)
			if err != nil {
				return nil, err
			}
		}
		chatBody, err := responsesToZhipuChat(body)
		if err != nil {
			return nil, err
		}
		var wire struct {
			Model     string `json:"model"`
			Effort    string `json:"reasoning_effort"`
			MaxTokens int    `json:"max_tokens"`
			Stream    bool   `json:"stream"`
			Thinking  struct {
				Type  string `json:"type"`
				Clear bool   `json:"clear_thinking"`
			} `json:"thinking"`
		}
		modelName, effort, maxTokens, stream := "", "", service.TeamPlannerMaxOutputTokens, false
		if planner := service.TeamPlannerRelayFromContext(c.Request.Context()); planner != nil {
			modelName, effort = planner.Attempt.Model, planner.Attempt.ReasoningEffort
		}
		if role := service.TeamRoleRelayFromContext(c.Request.Context()); role != nil {
			modelName, effort, maxTokens, stream = role.Authorization.Task.Model, role.Authorization.Task.ReasoningEffort, role.Authorization.MaxOutputTokens, role.Authorization.Stream
		}
		if common.Unmarshal(chatBody, &wire) != nil || wire.Model != modelName || wire.Effort != effort || wire.MaxTokens != maxTokens || wire.Stream != stream || wire.Thinking.Type != "enabled" || wire.Thinking.Clear {
			return nil, errors.New("planner GLM conversion changed frozen execution settings")
		}
		if err := teamRelay.BeginWireSend(c.Request.Context(), "glm_chat", chatBody); err != nil {
			return nil, err
		}
		a.responsesChatFallback = true
		c.Set("glm_responses_chat_fallback", true)
		return channel.DoApiRequest(a, c, info, bytes.NewReader(chatBody))
	}
	resp, err = channel.DoApiRequest(a, c, info, bytes.NewReader(body))
	if err != nil || resp == nil || (resp.StatusCode != 400 && resp.StatusCode != 404 && resp.StatusCode != 405 && resp.StatusCode != 501) {
		return resp, err
	}
	// Do not consume streaming output or arbitrarily large error bodies. Restore
	// every byte for the normal upstream-error handler when no retry is allowed.
	const maxErrorBytes = 1 << 20
	errorBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes+1))
	upstreamBody := resp.Body
	resp.Body = &prefixReadCloser{Reader: io.MultiReader(bytes.NewReader(errorBody), upstreamBody), closer: upstreamBody}
	if readErr != nil || len(errorBody) > maxErrorBytes || !responsesEndpointUnsupported(resp.StatusCode, errorBody) {
		return resp, nil
	}
	chatBody, conversionErr := responsesToZhipuChat(body)
	if conversionErr != nil {
		// Keep the actual native provider failure; refusing an unsafe conversion
		// must not mask it or make a second request with missing instructions.
		c.Set("glm_chat_fallback_unavailable", conversionErr.Error())
		return resp, nil
	}
	if c.Request.Context().Err() != nil || c.Writer.Written() {
		return resp, nil
	}
	_ = resp.Body.Close()
	a.responsesChatFallback = true
	c.Set("glm_responses_chat_fallback", true)
	return channel.DoApiRequest(a, c, info, bytes.NewReader(chatBody))
}

type prefixReadCloser struct {
	io.Reader
	closer io.Closer
}

func (r *prefixReadCloser) Close() error { return r.closer.Close() }

type cancelReadCloser struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (r *cancelReadCloser) Close() error {
	r.cancel()
	return r.ReadCloser.Close()
}

func rawPresent(raw json.RawMessage) bool {
	return len(raw) != 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func rawString(raw json.RawMessage) string {
	var value string
	_ = common.Unmarshal(raw, &value)
	return value
}

func glmReasoningEffort(effort string) (string, error) {
	switch effort {
	case "", "medium", "high":
		return "high", nil
	case "low":
		return "low", nil
	case "xhigh", "max":
		return "max", nil
	default:
		return "", errors.New("GLM reasoning effort must be low, medium, high, xhigh or max")
	}
}
