package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/nativehistory"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/requesttrace"
	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	"github.com/tidwall/sjson"
)

type directCallPlan struct {
	kind        string
	steps       []config.DirectCallStep
	providers   []config.DirectCallProvider
	private     bool
	provisional bool
	entryOnly   bool
}

type directCallEvent struct {
	At       int64  `json:"at"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Kind     string `json:"kind"`
	Outcome  string `json:"outcome"`
	Step     int    `json:"step"`
}

func (m *Manager) prepareDirectStep(ctx context.Context, plan *directCallPlan, step config.DirectCallStep, original ce.Request, opts ce.Options) (glmRouteAttempt, error) {
	var provider *config.DirectCallProvider
	for i := range plan.providers {
		p := &plan.providers[i]
		if p.ID == step.Provider && !p.Disabled {
			// A cross-category step must name its category explicitly in newly
			// saved config. Runtime still accepts a legacy omitted kind because
			// the persistent provider ID is authoritative and old configs must
			// remain readable during rollout.
			if step.Kind != "" && !strings.EqualFold(strings.TrimSpace(step.Kind), p.Kind) {
				continue
			}
			for _, model := range p.Models {
				if model.Name == step.Model {
					provider = p
					break
				}
			}
		}
	}
	if provider == nil {
		return glmRouteAttempt{}, &Error{Code: "direct_call_step_unavailable", Message: "configured direct-call channel/model unavailable", HTTPStatus: 503}
	}
	a := glmRouteAttempt{provider: provider.Executor, request: original, options: opts}
	a.request.Model = step.Model
	a.request.Payload = bytes.Clone(original.Payload)
	a.options.OriginalRequest = bytes.Clone(opts.OriginalRequest)
	a.options.Headers = opts.Headers.Clone()
	a.options.Metadata = make(map[string]any, len(opts.Metadata))
	for k, v := range opts.Metadata {
		a.options.Metadata[k] = v
	}
	// Mark the immutable chain boundary so each OpenAI-compatible step can
	// canonicalize Responses input before choosing its own Chat/Responses wire
	// profile.  This is metadata only; it does not select a provider or create
	// a vendor-specific fallback path.
	a.options.Metadata["codexpp.canonical_chain"] = "v1"
	if provider.AuthID != "" {
		a.options.Metadata[ce.PinnedAuthMetadataKey] = provider.AuthID
	}
	// The selected upstream may use an alias; selection must check the public
	// registration while the executor's existing mapping picks its real model.
	for _, model := range provider.Models {
		if model.Name == step.Model {
			a.request.Model = config.DirectCallPublicModelID(model)
			if provider.Prefix != "" {
				a.request.Model = provider.Prefix + "/" + a.request.Model
			}
			break
		}
	}
	var err error
	if len(a.request.Payload) > 0 {
		a.request.Payload, err = sjson.SetBytes(a.request.Payload, "model", step.Model)
		if err != nil {
			return a, err
		}
	}
	if len(a.options.OriginalRequest) > 0 {
		a.options.OriginalRequest, err = sjson.SetBytes(a.options.OriginalRequest, "model", step.Model)
		if err != nil {
			return a, err
		}
	}
	executor, ok := m.Executor(a.provider)
	if !ok {
		return a, fmt.Errorf("direct-call executor unavailable")
	}
	if strings.EqualFold(strings.TrimSpace(provider.Kind), "glm") {
		preparer, ok := executor.(GLMRoutePreparer)
		if !ok {
			return a, fmt.Errorf("direct-call GLM route conversion unavailable")
		}
		a.request, a.options, err = applyRequestAfterAuthInterceptor(ctx, executor, a.provider, a.request, a.options, original.Model)
		if err != nil {
			return a, err
		}
		a.options.RequestAfterAuthInterceptor = nil
		a.request, a.options, err = preparer.PrepareGLMRoute(a.request, a.options, provider.EndpointType == "custom")
	}
	return a, err
}

func (m *Manager) recordDirectCall(ctx context.Context, plan *directCallPlan, index int, outcome string) {
	step := plan.steps[index]
	if ctx.Err() != nil {
		return
	}
	if outcome == "success" || outcome == "failed" || outcome == "late_failure" {
		m.RecordDirectCallHealth(step.Provider, outcome == "success")
	}
	if trace := requesttrace.Get(ctx); trace != nil {
		trace.Event("direct_call_chain", map[string]any{"provider": step.Provider, "model": step.Model, "step": index + 1, "outcome": outcome, "kind": plan.kind})
	}
	m.directStats.record(directCallEvent{At: time.Now().Unix(), Provider: step.Provider, Model: step.Model, Kind: plan.kind, Outcome: outcome, Step: index + 1})
}

func nativeHistoryProjectionRejected(err error) bool {
	return errors.Is(err, nativehistory.ErrUnavailable) || errors.Is(err, nativehistory.ErrContractMismatch)
}

func (m *Manager) recordDirectCallFailure(ctx context.Context, plan *directCallPlan, index int, err error) {
	if nativeHistoryProjectionRejected(err) {
		// No provider request was made. Retain the local outcome without
		// lowering channel health or suspending an otherwise healthy provider.
		m.recordDirectCall(ctx, plan, index, "history_rejected")
		return
	}
	m.recordDirectCall(ctx, plan, index, "failed")
}

func (m *Manager) executeDirectCall(ctx context.Context, plan *directCallPlan, req ce.Request, opts ce.Options) (ce.Response, error) {
	var last error = &Error{Code: "direct_call_chain_empty", Message: "direct-call chain has no available step", HTTPStatus: 503}
	for i, step := range plan.steps {
		if !m.DirectCallProviderAvailable(step.Provider) {
			m.recordDirectCall(ctx, plan, i, "skipped")
			continue
		}
		if ctx.Err() != nil {
			return ce.Response{}, ctx.Err()
		}
		m.recordDirectCall(ctx, plan, i, "attempt")
		a, err := m.prepareDirectStep(ctx, plan, step, req, opts)
		var response ce.Response
		if err == nil {
			response, err = m.executeMixedOnce(ctx, []string{a.provider}, a.request, a.options, 1)
		}
		if err == nil && !directCallResponseCompleted(response.Payload) {
			err = &Error{Code: "direct_call_incomplete_response", Message: "model response did not complete", HTTPStatus: 502}
		}
		if err == nil {
			m.recordDirectCall(ctx, plan, i, "success")
			return response, nil
		}
		last = err
		m.recordDirectCallFailure(ctx, plan, i, err)
		if plan.entryOnly || nativeHistoryStopsConfiguredChain(err) {
			break
		}
	}
	return ce.Response{}, last
}

// Every step starts from the immutable input. A visible output commits its route.
func (m *Manager) executeDirectCallStream(ctx context.Context, plan *directCallPlan, req ce.Request, opts ce.Options) (*ce.StreamResult, error) {
	if plan.private {
		return m.executeDirectPrivateRound(ctx, plan, req, opts), nil
	}
	var last error = &Error{Code: "direct_call_chain_empty", Message: "direct-call chain has no available step", HTTPStatus: 503}
	for i, step := range plan.steps {
		if !m.DirectCallProviderAvailable(step.Provider) {
			m.recordDirectCall(ctx, plan, i, "skipped")
			continue
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		m.recordDirectCall(ctx, plan, i, "attempt")
		a, err := m.prepareDirectStep(ctx, plan, step, req, opts)
		if err != nil {
			last = err
			m.recordDirectCallFailure(ctx, plan, i, err)
			if plan.entryOnly || nativeHistoryStopsConfiguredChain(err) {
				break
			}
			continue
		}
		child, cancel := context.WithCancel(ctx)
		result, err := m.executeStreamMixedOnce(child, []string{a.provider}, a.request, a.options, 1)
		var buffered []ce.StreamChunk
		size := 0
		if err == nil && result == nil {
			err = io.ErrUnexpectedEOF
		}
		if err == nil {
			for err == nil {
				select {
				case <-ctx.Done():
					err = ctx.Err()
				case chunk, open := <-result.Chunks:
					if !open {
						err = io.ErrUnexpectedEOF
						break
					}
					if chunk.Err != nil {
						err = chunk.Err
						break
					}
					bootstrap, failed, _ := directCallFrame(chunk.Payload)
					if failed != nil && bootstrap {
						err = failed
						break
					}
					buffered = append(buffered, chunk)
					size += len(chunk.Payload)
					if !bootstrap || size >= 2*1024*1024 {
						return m.forwardDirectCall(ctx, plan, i, result, buffered, cancel), nil
					}
				}
			}
		}
		cancel()
		if result != nil {
			// Wait for admission release before trying another provider. Bound only cleanup.
			timer := time.NewTimer(10 * time.Second)
			released := false
			for !released {
				select {
				case <-ctx.Done():
					timer.Stop()
					discardStreamChunks(result.Chunks)
					return nil, ctx.Err()
				case <-timer.C:
					discardStreamChunks(result.Chunks)
					return nil, &Error{Code: "direct_call_release_timeout", Message: "previous attempt did not release", HTTPStatus: 502}
				case _, open := <-result.Chunks:
					released = !open
				}
			}
			timer.Stop()
		}
		last = err
		m.recordDirectCallFailure(ctx, plan, i, err)
		if plan.entryOnly || nativeHistoryStopsConfiguredChain(err) {
			break
		}
	}
	return nil, last
}

// Private server-owned rounds stage the complete response with bounded memory.
func (m *Manager) executeDirectPrivateRound(ctx context.Context, plan *directCallPlan, req ce.Request, opts ce.Options) *ce.StreamResult {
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
			if plan.provisional {
				return send(ce.StreamChunk{Payload: []byte("data: {\"type\":\"codexpp.smart_stream.activity\",\"phase\":\"upstream_chunk\"}\n\n")})
			}
			return send(ce.StreamChunk{Payload: []byte(": direct model progress\n\n")})
		}
		var last error = &Error{Code: "direct_call_chain_empty", Message: "direct-call chain has no available step", HTTPStatus: 503}
		for i, step := range plan.steps {
			if !m.DirectCallProviderAvailable(step.Provider) {
				m.recordDirectCall(ctx, plan, i, "skipped")
				continue
			}
			if ctx.Err() != nil {
				return
			}
			m.recordDirectCall(ctx, plan, i, "attempt")
			a, err := m.prepareDirectStep(ctx, plan, step, req, opts)
			var chunks *privateRoundBuffer
			if err == nil {
				chunks, err = collectModelPrivateRound(ctx, a, glmPrivateRoundIdle, directCallFrame, func(child context.Context, a glmRouteAttempt) (*ce.StreamResult, error) {
					return m.executeStreamMixedOnce(child, []string{a.provider}, a.request, a.options, 1)
				}, progress)
				if chunks != nil {
					defer closePrivateRound(ctx, chunks)
				}
			}
			if ctx.Err() != nil {
				return
			}
			if err == nil {
				if errReplay := chunks.replay(send); errReplay != nil {
					if ctx.Err() == nil {
						logPrivateRoundStorageFailure(ctx, "replay", errReplay)
						send(ce.StreamChunk{Err: privateRoundStorageError()})
					}
					return
				}
				m.recordDirectCall(ctx, plan, i, "success")
				return
			}
			if errors.Is(err, errPrivateRoundStorage) {
				// Local staging failures cannot be repaired by another provider.
				send(ce.StreamChunk{Err: err})
				return
			}
			last = err
			m.recordDirectCallFailure(ctx, plan, i, err)
			if plan.entryOnly || nativeHistoryStopsConfiguredChain(err) {
				break
			}
			var detail *Error
			if errors.As(err, &detail) && (detail.Code == "glm_private_round_release_timeout" || detail.Code == "private_round_tool_execution_committed") {
				break
			}
		}
		send(ce.StreamChunk{Err: last})
	}()
	return &ce.StreamResult{Chunks: out}
}

func (m *Manager) forwardDirectCall(ctx context.Context, plan *directCallPlan, index int, result *ce.StreamResult, buffered []ce.StreamChunk, cancel context.CancelFunc) *ce.StreamResult {
	out := make(chan ce.StreamChunk)
	go func() {
		defer close(out)
		defer cancel()
		complete, failed := false, false
		send := func(chunk ce.StreamChunk) bool {
			_, e, done := directCallFrame(chunk.Payload)
			complete = complete || done
			failed = failed || e != nil || chunk.Err != nil
			select {
			case <-ctx.Done():
				return false
			case out <- chunk:
				return true
			}
		}
		for _, chunk := range buffered {
			if !send(chunk) {
				discardStreamChunks(result.Chunks)
				return
			}
		}
		for chunk := range result.Chunks {
			if !send(chunk) {
				discardStreamChunks(result.Chunks)
				return
			}
		}
		if ctx.Err() != nil {
			return
		}
		if !complete && !failed {
			failed = true
			send(ce.StreamChunk{Err: io.ErrUnexpectedEOF})
		}
		if failed {
			m.recordDirectCall(ctx, plan, index, "late_failure")
		} else {
			m.recordDirectCall(ctx, plan, index, "success")
		}
	}()
	return &ce.StreamResult{Headers: result.Headers, Chunks: out}
}
