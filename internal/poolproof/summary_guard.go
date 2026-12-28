package poolproof

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/thinking"
	"github.com/tidwall/gjson"
)

var ErrSummaryEgress = errors.New("context_summary_native_policy_mismatch")
var ErrSummaryResponseTooLarge = errors.New("context_summary_native_response_too_large")

const summaryResponseLimit = 2 << 20

type summaryPolicyKey struct{}
type summaryPolicy struct {
	model, effort     string
	bufferedResponses bool
	dispatch          *atomic.Uint32
}

// WithSummaryPolicy is called only after the server verifies the signed summary
// capability. It is not an authorization mechanism or a client request option.
func WithSummaryPolicy(ctx context.Context, model, effort string) context.Context {
	return context.WithValue(ctx, summaryPolicyKey{}, summaryPolicy{model: model, effort: effort, dispatch: &atomic.Uint32{}})
}

// SummaryUpstreamDispatched is tri-state: nil means that no supported final
// boundary proved the outcome. A rejected request never clears an earlier send.
func SummaryUpstreamDispatched(ctx context.Context) *bool {
	if ctx == nil {
		return nil
	}
	policy, ok := ctx.Value(summaryPolicyKey{}).(summaryPolicy)
	if !ok || policy.dispatch == nil {
		return nil
	}
	state := policy.dispatch.Load()
	if state == 0 {
		return nil
	}
	dispatched := state == 2
	return &dispatched
}

func SummaryPolicyActive(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	_, ok := ctx.Value(summaryPolicyKey{}).(summaryPolicy)
	return ok
}

// WithBufferedSummaryResponses is used by a non-stream executor which consumes
// native SSE itself and returns exactly one completed response to its caller.
func WithBufferedSummaryResponses(ctx context.Context) context.Context {
	if ctx == nil {
		return ctx
	}
	policy, ok := ctx.Value(summaryPolicyKey{}).(summaryPolicy)
	if !ok {
		return ctx
	}
	policy.bufferedResponses = true
	return context.WithValue(ctx, summaryPolicyKey{}, policy)
}

type summaryTransport struct {
	base     http.RoundTripper
	identity httpObserver
	policy   summaryPolicy
}

// WrapSummaryTransport checks the final bytes after all executor configuration,
// translation and header handling. Ordinary requests return their original RT.
func WrapSummaryTransport(ctx context.Context, base http.RoundTripper, binding Binding, key, baseURL string) http.RoundTripper {
	if !SummaryPolicyActive(ctx) {
		return base
	}
	policy := ctx.Value(summaryPolicyKey{}).(summaryPolicy)
	if base == nil {
		base = http.DefaultTransport
	}
	return &summaryTransport{base: base, identity: httpObserver{binding: binding, key: key, baseURL: baseURL}, policy: policy}
}

func (t *summaryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	forwarded := false
	defer func() {
		if !forwarded && t.policy.dispatch != nil {
			t.policy.dispatch.CompareAndSwap(0, 1)
		}
	}()
	if t.identity.key == "" || t.identity.baseURL == "" || t.identity.binding.CredentialID == "" {
		return nil, ErrSummaryEgress
	}
	model, protocol := t.identity.requestIdentity(req)
	if model == "" || model != t.policy.model || req.GetBody == nil || req.ContentLength > 2<<20 {
		return nil, ErrSummaryEgress
	}
	body, err := req.GetBody()
	if err != nil {
		return nil, ErrSummaryEgress
	}
	raw, err := io.ReadAll(io.LimitReader(body, (2<<20)+1))
	_ = body.Close()
	if err != nil || len(raw) > 2<<20 || !gjson.ValidBytes(raw) {
		return nil, ErrSummaryEgress
	}
	var payload any
	if json.Unmarshal(raw, &payload) != nil || summaryHasTools(payload) {
		return nil, ErrSummaryEgress
	}
	for _, field := range []string{"store", "background"} {
		if value := gjson.GetBytes(raw, field); value.Exists() && (value.Type != gjson.False) {
			return nil, ErrSummaryEgress
		}
	}
	if value := gjson.GetBytes(raw, "previous_response_id"); value.Exists() && value.Type != gjson.Null && value.String() != "" {
		return nil, ErrSummaryEgress
	}
	stream := gjson.GetBytes(raw, "stream")
	if stream.Exists() && stream.Type != gjson.False && !(stream.Type == gjson.True && protocol == "openai-responses" && t.policy.bufferedResponses) {
		return nil, ErrSummaryEgress
	}
	if strings.Contains(req.URL.Path, ":streamGenerateContent") {
		return nil, ErrSummaryEgress
	}
	provider := ""
	switch protocol {
	case "openai-responses":
		provider = "codex"
	case "openai-chat":
		provider = "openai"
	case "anthropic":
		provider = "claude"
	case "gemini":
		provider = "gemini"
	default:
		return nil, ErrSummaryEgress
	}
	// Reuse the executor's native schema interpretation, including adaptive and
	// token-budget thinking. Unsupported/clamped effort fails closed.
	if t.policy.effort != "" && thinking.ExtractTranslatedReasoningEffort(raw, provider) != t.policy.effort {
		return nil, ErrSummaryEgress
	}
	// From this boundary onwards even a network error can be an uncertain send.
	// Retain the claim rather than infer zero dispatch from an error string.
	if t.policy.dispatch == nil || !t.policy.dispatch.CompareAndSwap(0, 2) {
		return nil, ErrSummaryEgress
	}
	forwarded = true
	response, err := t.base.RoundTrip(req)
	if err != nil || response == nil || response.Body == nil {
		return response, err
	}
	if response.ContentLength > summaryResponseLimit {
		_ = response.Body.Close()
		return nil, ErrSummaryResponseTooLarge
	}
	response.Body = &summaryResponseBody{ReadCloser: response.Body, remaining: summaryResponseLimit}
	return response, nil
}

// Executors may buffer a native SSE response to implement a non-stream call.
// Limit that buffer before io.ReadAll, and never make truncation look like EOF.
type summaryResponseBody struct {
	io.ReadCloser
	remaining int64
	exceeded  bool
	closeOnce sync.Once
	closeErr  error
}

func (b *summaryResponseBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if b.exceeded {
		return 0, ErrSummaryResponseTooLarge
	}
	if int64(len(p)) > b.remaining+1 {
		p = p[:b.remaining+1]
	}
	n, err := b.ReadCloser.Read(p)
	if int64(n) > b.remaining {
		n = int(b.remaining)
		b.remaining = 0
		b.exceeded = true
		_ = b.Close()
		return n, ErrSummaryResponseTooLarge
	}
	b.remaining -= int64(n)
	return n, err
}
func (b *summaryResponseBody) Close() error {
	b.closeOnce.Do(func() { b.closeErr = b.ReadCloser.Close() })
	return b.closeErr
}

func summaryHasTools(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			switch key {
			case "tools", "functions", "tool_calls", "function_call", "functionCall", "functionResponse", "tool_use", "tool_result":
				if child != nil {
					if list, ok := child.([]any); !ok || len(list) != 0 {
						return true
					}
				}
			case "type":
				if name, ok := child.(string); ok && (strings.HasPrefix(name, "function_call") || name == "tool_use" || name == "tool_result") {
					return true
				}
			}
			if summaryHasTools(child) {
				return true
			}
		}
	case []any:
		for _, child := range v {
			if summaryHasTools(child) {
				return true
			}
		}
	}
	return false
}
