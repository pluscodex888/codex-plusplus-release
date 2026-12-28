package auth

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolproof"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/summarywire"
	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/usage"
)

type contextSummaryKey struct{}
type contextSummaryIngress struct {
	claims   summarywire.Claims
	gate     *summarywire.Gate
	body     []byte
	started  atomic.Bool
	snapshot *poolRuntimeSnapshot
}

// VerifyContextSummaryIngress is the only constructor for the typed capability.
// Client flags and the ordinary pool/assistant proofs cannot create it.
func VerifyContextSummaryIngress(ctx context.Context, gate *summarywire.Gate, token, method, path string, body []byte) (context.Context, error) {
	claims, err := gate.Verify(ctx, token, method, path, body, time.Now())
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, contextSummaryKey{}, &contextSummaryIngress{claims: claims, gate: gate, body: append([]byte(nil), body...)}), nil
}

func contextSummaryFrom(ctx context.Context) *contextSummaryIngress {
	if ctx == nil {
		return nil
	}
	ingress, _ := ctx.Value(contextSummaryKey{}).(*contextSummaryIngress)
	return ingress
}
func IsContextSummaryRequest(ctx context.Context) bool { return contextSummaryFrom(ctx) != nil }
func InheritContextSummaryRequest(dst, src context.Context) context.Context {
	if ingress := contextSummaryFrom(src); ingress != nil {
		return context.WithValue(dst, contextSummaryKey{}, ingress)
	}
	return dst
}

type contextSummaryError struct {
	err     error
	headers http.Header
}

func (e *contextSummaryError) Error() string        { return e.err.Error() }
func (e *contextSummaryError) Unwrap() error        { return e.err }
func (e *contextSummaryError) Headers() http.Header { return e.headers.Clone() }
func (e *contextSummaryError) StatusCode() int {
	var status ce.StatusError
	if errors.As(e.err, &status) && status.StatusCode() > 0 {
		return status.StatusCode()
	}
	return http.StatusBadGateway
}

// executeContextSummary executes one physical generation, without the normal
// pool settlement callback, fallback graph, client plugins or credential retry.
func (m *Manager) executeContextSummary(ctx context.Context, req ce.Request, opts ce.Options) (ce.Response, bool, error) {
	ingress := contextSummaryFrom(ctx)
	if ingress == nil {
		return ce.Response{}, false, nil
	}
	// Consume before any zero-dispatch receipt. Otherwise a concurrent valid
	// execution could be falsely released by another invocation's preflight.
	if !ingress.started.CompareAndSwap(false, true) {
		return ce.Response{}, true, &Error{Code: "context_summary_attempt_replayed", Message: "context_summary_attempt_replayed", HTTPStatus: http.StatusConflict}
	}
	fail := func(code string) (ce.Response, bool, error) {
		dispatched := false
		proof, err := ingress.gate.SignReceipt(ingress.claims, summarywire.Receipt{Outcome: "failed", UpstreamDispatched: &dispatched, UsageKnown: true})
		if err != nil {
			return ce.Response{}, true, err
		}
		headers := make(http.Header)
		headers.Set(summarywire.ReceiptHeader, proof)
		return ce.Response{}, true, &contextSummaryError{err: &Error{Code: code, Message: code, HTTPStatus: http.StatusConflict}, headers: headers}
	}
	claims := ingress.claims
	if m == nil || ctx.Err() != nil || opts.Stream || req.Model != claims.Model || !bytes.Equal(req.Payload, ingress.body) || time.Now().Unix() >= claims.ExpiresAt {
		return fail("context_summary_execution_mismatch")
	}
	if claims.Pool == "virtual" {
		ingress.snapshot = m.poolRuntime.Load()
		if !m.contextSummaryRuntimeCurrent(ingress) {
			return fail("context_summary_catalog_unavailable")
		}
	}
	// The caller's user tier, session card pins, evaluation flags, assistant
	// identity and billing callbacks must not influence platform-funded work.
	leafCtx, cancel := context.WithDeadline(context.Background(), time.Unix(claims.ExpiresAt, 0))
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	leafCtx = context.WithValue(leafCtx, contextSummaryKey{}, ingress)
	leafCtx = usage.WithContextSummary(leafCtx, claims.JobID, claims.AttemptID)
	leafCtx = usage.WithReasoningEffort(leafCtx, claims.ReasoningEffort)
	leafCtx = poolproof.WithSummaryPolicy(leafCtx, claims.Model, claims.ReasoningEffort)
	stage := poolrouting.Stage{Pool: poolrouting.Pool(claims.Pool), ProviderID: claims.ProviderID, UpstreamModel: claims.Model, ActualModel: claims.Model, BillingModel: claims.Model, ExpiresAt: time.Unix(claims.ExpiresAt, 0)}
	cleanOpts := ce.Options{SourceFormat: opts.SourceFormat, ResponseFormat: opts.ResponseFormat, OriginalRequest: append([]byte(nil), ingress.body...), Headers: make(http.Header), Metadata: map[string]any{ce.RequestedModelMetadataKey: claims.Model}}
	result := m.poolExecuteLeafOnce(leafCtx, stage, ce.Request{Model: claims.Model, Payload: append([]byte(nil), ingress.body...)}, cleanOpts, func(poolrouting.Output) error { return errors.New("context summary must not stream") }, nil)
	receipt := summarywire.Receipt{Outcome: "failed", UpstreamDispatched: poolproof.SummaryUpstreamDispatched(leafCtx)}
	if result.Outcome.Err == nil && result.Completion.Complete {
		receipt.Outcome = "completed"
	}
	if result.Outcome.Err != nil && (result.Completion.RequestSequence > 0 || receipt.UpstreamDispatched != nil && *receipt.UpstreamDispatched) {
		var status ce.StatusError
		if !errors.As(result.Outcome.Err, &status) || status.StatusCode() <= 0 {
			receipt.Outcome = "unknown"
		}
	}
	if result.Usage != nil {
		receipt.UsageKnown = true
		receipt.InputTokens = result.Usage.Input
		receipt.OutputTokens = result.Usage.Output
		receipt.CacheReadTokens = result.Usage.CacheRead
		receipt.CacheWriteTokens = result.Usage.CacheWrite
	}
	if receipt.UpstreamDispatched != nil && !*receipt.UpstreamDispatched {
		// Only a final-boundary rejection with no earlier send is refundable.
		// Inconsistent completion/usage remains unknown, never zero dispatch.
		if result.Outcome.Err == nil || receipt.InputTokens != 0 || receipt.OutputTokens != 0 || receipt.CacheReadTokens != 0 || receipt.CacheWriteTokens != 0 {
			receipt.UpstreamDispatched = nil
		} else {
			receipt.Outcome, receipt.UsageKnown = "failed", true
		}
	}
	proof, err := ingress.gate.SignReceipt(claims, receipt)
	if err != nil {
		return ce.Response{}, true, err
	}
	headers := make(http.Header)
	headers.Set(summarywire.ReceiptHeader, proof)
	if result.Outcome.Err != nil {
		return ce.Response{}, true, &contextSummaryError{err: result.Outcome.Err, headers: headers}
	}
	if len(result.Terminal) != 1 {
		return ce.Response{}, true, &contextSummaryError{err: poolrouting.ErrIncomplete, headers: headers}
	}
	return ce.Response{Payload: result.Terminal[0], Headers: headers}, true, nil
}

func (m *Manager) contextSummaryRuntimeCurrent(ingress *contextSummaryIngress) bool {
	if ingress == nil || ingress.claims.Pool != "virtual" {
		return true
	}
	saved, current, fence := ingress.snapshot, m.poolRuntime.Load(), m.poolFence.Load()
	return saved != nil && current != nil && fence != nil && current.expires.After(time.Now()) && saved.expires.After(time.Now()) && saved.executionDigest == current.executionDigest && saved.fenceDigest == fence.digest
}
