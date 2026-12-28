package auth

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/requesttrace"
	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	"github.com/tidwall/gjson"
)

// This endpoint is only for a server-owned, uncommitted tool round. Ordinary
// client streams retain their no-replay-after-output contract. Each attempt
// gets an inactivity budget shorter than New API's 180-second watchdog; real
// upstream chunks renew it. The user's cancellation always cancels both routes.
const glmPrivateRoundIdle = 120 * time.Second

var errGLMPrivateRoundIdle = errors.New("glm_gateway_upstream_idle_timeout")

type glmPrivateRoundStart func(context.Context, glmRouteAttempt) (*ce.StreamResult, error)

func glmPrivateRoundContext(parent context.Context, budget time.Duration) (context.Context, func(), context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)
	var mu sync.Mutex
	last, stopped := time.Now(), false
	var timer *time.Timer
	mu.Lock()
	timer = time.AfterFunc(budget, func() {
		mu.Lock()
		defer mu.Unlock()
		if stopped {
			return
		}
		if remaining := budget - time.Since(last); remaining > 0 {
			timer.Reset(remaining)
			return
		}
		stopped = true
		cancel(errGLMPrivateRoundIdle)
	})
	mu.Unlock()
	return ctx, func() {
			mu.Lock()
			defer mu.Unlock()
			if !stopped && ctx.Err() == nil {
				last = time.Now()
				timer.Reset(budget)
			}
		}, func() {
			mu.Lock()
			stopped = true
			timer.Stop()
			mu.Unlock()
			cancel(context.Canceled)
		}
}

func collectGLMPrivateRound(parent context.Context, attempt glmRouteAttempt, idle time.Duration, start glmPrivateRoundStart, progress func() bool) (*privateRoundBuffer, error) {
	return collectModelPrivateRound(parent, attempt, idle, gatewayFrame, start, progress)
}

func collectModelPrivateRound(parent context.Context, attempt glmRouteAttempt, idle time.Duration, classify func([]byte) (bool, error, bool), start glmPrivateRoundStart, progress func() bool) (*privateRoundBuffer, error) {
	ctx, active, cancel := glmPrivateRoundContext(parent, idle)
	defer cancel()
	result, err := start(ctx, attempt)
	chunks := newPrivateRoundBuffer()
	completed, retained := false, false
	var observedBytes int64
	observedChunks, maxObservedChunk := 0, 0
	defer func() {
		cause := ""
		if !retained {
			var detail *Error
			switch {
			case errors.As(err, &detail):
				switch detail.Code {
				case "private_round_storage_failed", "private_round_tool_execution_committed", "glm_private_round_release_timeout", "glm_gateway_upstream_idle_timeout", "glm_gateway_stream_failure", "glm_gateway_stream_incomplete", "direct_call_incomplete_response":
					cause = detail.Code
				default:
					cause = "upstream_failure"
				}
			case errors.Is(err, context.Canceled):
				cause = "canceled"
			case errors.Is(err, io.ErrUnexpectedEOF):
				cause = "unexpected_eof"
			default:
				cause = "upstream_failure"
			}
		}
		logEntryWithRequestID(parent).
			WithField("event", "private_round_buffer_summary").
			WithField("wire_bytes", observedBytes).
			WithField("chunks", observedChunks).
			WithField("max_chunk_bytes", maxObservedChunk).
			WithField("staged_bytes", chunks.totalBytes).
			WithField("memory_limit_bytes", chunks.memoryLimit).
			WithField("spilled", chunks.file != nil).
			WithField("terminal_seen", completed).
			WithField("completed", retained).
			WithField("cause_code", cause).
			Info("private_round_buffer_summary")
		if !retained {
			closePrivateRound(parent, chunks)
		}
	}()
	serverTool := false
	if err == nil && result == nil {
		err = io.ErrUnexpectedEOF
	}
	if err == nil {
	read:
		for {
			select {
			case <-ctx.Done():
				err = context.Cause(ctx)
				break read
			case chunk, open := <-result.Chunks:
				if !open {
					if completed {
						if errSeal := chunks.seal(); errSeal != nil {
							logPrivateRoundStorageFailure(parent, "seal", errSeal)
							err = privateRoundStorageError()
							break read
						}
						retained = true
						return chunks, nil
					}
					err = io.ErrUnexpectedEOF
					break read
				}
				if chunk.Err != nil {
					err = chunk.Err
					break read
				}
				if len(chunk.Payload) == 0 {
					continue
				}
				active()
				observedBytes += int64(len(chunk.Payload))
				observedChunks++
				if len(chunk.Payload) > maxObservedChunk {
					maxObservedChunk = len(chunk.Payload)
				}
				serverTool = serverTool || privateRoundServerTool(chunk.Payload)
				_, failure, terminal := classify(chunk.Payload)
				if failure != nil {
					err = failure
					break read
				}
				completed = completed || terminal
				if errAppend := chunks.append(chunk.Payload); errAppend != nil {
					logPrivateRoundStorageFailure(parent, "append", errAppend)
					err = privateRoundStorageError()
					break read
				}
				if !progress() {
					err = context.Canceled
					break read
				}
			}
		}
	}
	if cause := context.Cause(ctx); cause != nil {
		err = cause
	}
	cancel()
	if result != nil {
		// The Manager closes this channel only after releasing the admission
		// lease. Never race a new official attempt against the failed lease.
		releaseDeadline := time.NewTimer(10 * time.Second)
		defer releaseDeadline.Stop()
	awaitRelease:
		for {
			select {
			case <-parent.Done():
				discardStreamChunks(result.Chunks)
				err = parent.Err()
				return nil, err
			case <-releaseDeadline.C:
				discardStreamChunks(result.Chunks)
				err = &Error{Code: "glm_private_round_release_timeout", Message: "failed model attempt did not release its admission lease", HTTPStatus: 502}
				return nil, err
			case _, open := <-result.Chunks:
				if !open {
					break awaitRelease
				}
			}
		}
	}
	if errors.Is(err, errGLMPrivateRoundIdle) {
		err = &Error{Code: "glm_gateway_upstream_idle_timeout", Message: err.Error(), HTTPStatus: 504}
	}
	if serverTool {
		err = &privateRoundCommittedFailure{detail: &Error{Code: "private_round_tool_execution_committed", Message: "upstream tool execution may have started; round cannot be replayed: " + err.Error(), HTTPStatus: 409}, cause: err}
	}
	return nil, err
}

// Client function calls remain staged. Provider-executed tools cannot be undone
// by discarding that staging buffer; retain their execution fence on failure.
func privateRoundServerTool(payload []byte) bool {
	var visit func(gjson.Result) bool
	visit = func(value gjson.Result) bool {
		kind := value.Get("type").String()
		for _, tool := range []string{"web_search_call", "code_interpreter_call", "image_generation_call", "mcp_call", "computer_tool_call", "server_tool_use"} {
			if kind == tool || strings.HasPrefix(kind, "response."+tool+".") {
				return true
			}
		}
		found := false
		if value.IsObject() || value.IsArray() {
			value.ForEach(func(_, child gjson.Result) bool { found = visit(child); return !found })
		}
		return found
	}
	for _, line := range bytes.Split(payload, []byte("\n")) {
		line = bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		if gjson.ValidBytes(line) && visit(gjson.ParseBytes(line)) {
			return true
		}
	}
	return false
}

func (m *Manager) executeGLMPrivateRound(ctx context.Context, plan *glmGatewayPlan) *ce.StreamResult {
	return m.executeGLMPrivateRoundUsing(ctx, plan, glmPrivateRoundIdle, func(ctx context.Context, a glmRouteAttempt) (*ce.StreamResult, error) {
		return m.executeStreamMixedOnce(ctx, []string{a.provider}, a.request, a.options, 1)
	})
}

func (m *Manager) executeGLMPrivateRoundUsing(ctx context.Context, plan *glmGatewayPlan, idle time.Duration, start glmPrivateRoundStart) *ce.StreamResult {
	out := make(chan ce.StreamChunk)
	go func() {
		defer close(out)
		send := func(chunk ce.StreamChunk) bool {
			select {
			case <-ctx.Done():
				return false
			case out <- chunk:
				return true
			}
		}
		lastNotice := time.Time{}
		progress := func() bool {
			if time.Since(lastNotice) < time.Second {
				return ctx.Err() == nil
			}
			lastNotice = time.Now()
			return send(ce.StreamChunk{Payload: []byte(": glm upstream progress\n\n")})
		}
		cooling := !m.glmGatewayCooldownUntil(plan.name, plan.local.request.Model, time.Now()).IsZero()
		err := plan.localPreparationError
		var chunks *privateRoundBuffer
		if cooling {
			err = &Error{Code: "glm_gateway_cooldown", Message: "GLM gateway cooling down", HTTPStatus: 503}
			glmFallbackDecision(ctx, "gateway_cooldown")
			m.recordGLMGateway(plan.name, plan.local.request.Model, "cooldown_skips")
		} else if err == nil {
			chunks, err = collectGLMPrivateRound(ctx, plan.local, idle, start, progress)
			if chunks != nil {
				defer closePrivateRound(ctx, chunks)
			}
			if ctx.Err() == nil && !errors.Is(err, errPrivateRoundStorage) {
				m.recordGLMGatewayOutcome(plan.name, plan.local.request.Model, err == nil, time.Now())
			}
		}
		if ctx.Err() != nil {
			glmFallbackDecision(ctx, "request_canceled")
			return
		}
		if err != nil {
			if errors.Is(err, errPrivateRoundStorage) {
				send(ce.StreamChunk{Err: err})
				return
			}
			if !cooling {
				m.recordGLMGateway(plan.name, plan.local.request.Model, "gateway_failures")
			}
			var protocol *Error
			leaseFailure := errors.As(err, &protocol) && protocol.Code == "glm_private_round_release_timeout"
			toolCommitted := protocol != nil && protocol.Code == "private_round_tool_execution_committed"
			if plan.official == nil || leaseFailure || toolCommitted {
				reason := plan.fallbackUnavailableReason()
				if toolCommitted {
					reason = "upstream_tool_execution_committed"
				}
				if leaseFailure {
					reason = "local_lease_release_timeout"
				}
				glmFallbackDecision(ctx, reason)
				send(ce.StreamChunk{Err: err})
				return
			}
			// This is an actual route transition, not a timer-generated keepalive.
			// Notify the outer watchdog so the official receives a fresh budget.
			if !send(ce.StreamChunk{Payload: []byte(": glm official fallback\n\n")}) {
				return
			}
			glmFallbackDecision(ctx, "attempt_official_same_model")
			finish := requesttrace.BeginStage(ctx, requesttrace.GLMOfficialFallback)
			chunks, err = collectGLMPrivateRound(ctx, *plan.official, idle, start, progress)
			if chunks != nil {
				defer closePrivateRound(ctx, chunks)
			}
			finish(err)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				send(ce.StreamChunk{Err: err})
				return
			}
			m.recordGLMGateway(plan.name, plan.local.request.Model, "fallback_successes")
		}
		if errReplay := chunks.replay(send); errReplay != nil && ctx.Err() == nil {
			logPrivateRoundStorageFailure(ctx, "replay", errReplay)
			send(ce.StreamChunk{Err: privateRoundStorageError()})
		}
	}()
	return &ce.StreamResult{Chunks: out}
}
