package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/upstreamerror"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/egress"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/nativehistory"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolcatalog"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/serverassistant"
	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	"github.com/tidwall/gjson"
)

const poolManagedHeader = "X-Aiopentool-Pool-Managed"

func (m *Manager) poolExecution(ctx context.Context, req ce.Request) (*poolIngress, poolrouting.Plan, bool, error) {
	ingress, _ := ctx.Value(poolIngressKey{}).(*poolIngress)
	if ingress == nil {
		if route := requestImageRoute(ctx); route != nil && poolrouting.IsClaudeImageSourceModel(route.responseModel) {
			return nil, poolrouting.Plan{}, true, &Error{Code: "pool_billing_context_required", Message: "Claude image generation requires a signed image entitlement", HTTPStatus: 409}
		}
		if m.poolManagedExact(req.Model) {
			return nil, poolrouting.Plan{}, true, &Error{Code: "pool_billing_context_required", Message: "Pool routing requires a current New API billing context", HTTPStatus: 409}
		}
		return nil, poolrouting.Plan{}, false, nil
	}
	if route := requestImageRoute(ctx); route != nil && route.responseModel != "" && !ingress.imageEntry {
		return nil, poolrouting.Plan{}, true, &Error{Code: "pool_image_entitlement_required", Message: "The request requires a signed image entitlement", HTTPStatus: 409}
	}
	if !ingress.started.CompareAndSwap(false, true) {
		return nil, poolrouting.Plan{}, true, &Error{Code: "pool_request_already_started", Message: "Pool request cannot be replayed", HTTPStatus: 409}
	}
	if req.Model != ingress.claims.RequestedModel {
		return nil, poolrouting.Plan{}, true, &Error{Code: "pool_entry_changed", Message: "Pool entry cannot be rewritten by another router", HTTPStatus: 409}
	}
	plan, ok := ingress.snapshot.plan.Lookup(ingress.claims.RequestedPool, ingress.claims.RequestedProvider, req.Model)
	if !ok {
		return nil, poolrouting.Plan{}, true, poolrouting.ErrInvalidPlan
	}
	plan.Revision = ingress.snapshot.revision
	var targetErr error
	plan, targetErr = ingress.exactTargetPlan(plan)
	if targetErr != nil {
		return nil, poolrouting.Plan{}, true, &Error{Code: "pool_exact_target_unavailable", Message: targetErr.Error(), HTTPStatus: 409}
	}
	// The signed per-user permission controls virtual-to-virtual fallback too.
	// Preserve all stage indexes: unavailable entries can still be skipped,
	// but a disabled user gets only one available virtual attempt.
	if !ingress.claims.AllowCrossPool && plan.RequestedPool == poolrouting.Virtual {
		plan.Ordered = false
	}
	return ingress, plan, true, nil
}

func (m *Manager) poolManagedExact(model string) bool {
	if f := m.poolFence.Load(); f != nil && f.managed[model] {
		return true
	}
	s := m.poolRuntime.Load()
	if s == nil {
		return false
	}
	// A precompiled index keeps the ordinary request path independent of the
	// number of configured providers, cards, or virtual rules.
	return s.managed[model]
}

func (m *Manager) runPool(ctx context.Context, ingress *poolIngress, plan poolrouting.Plan, req ce.Request, opts ce.Options, emit func(poolrouting.Output) error, headers func(http.Header)) (poolrouting.Result, string, error) {
	ctx = WithPoolCrossPoolPermission(ctx, ingress.claims.AllowCrossPool)
	services := ingress.snapshot.services
	// New API owns the session window. Legacy leases remain only for older
	// signed callers; never combine two independent session route authorities.
	sessionFallback := ingress.claims.SessionFallback
	sessionFallbackEligible := sessionFallback != nil && ingress.claims.AllowCrossPool && ingress.claims.SessionKey != "" && ingress.claims.ExactTarget == nil &&
		((plan.RequestedPool == poolrouting.Owned && plan.Mode == "fallback") || (plan.RequestedPool == poolrouting.Virtual && plan.Ordered))
	serverFallbackUntil := int64(0)
	if sessionFallbackEligible && sessionFallback.RetryAt > time.Now().Unix() {
		serverFallbackUntil = sessionFallback.RetryAt
	}
	leaseEligible := sessionFallback == nil && ingress.claims.AllowCrossPool && ingress.claims.SessionKey != "" && plan.Mode == "fallback" && plan.RequestedPool == poolrouting.Owned
	leaseKey := services.fallbackLeases.key(ingress.claims.SessionKey, plan)
	lease, hasLease := services.fallbackLeases.get(leaseKey, time.Now().Unix())
	hasLease = hasLease && leaseEligible && lease.Stage > 0 && lease.Stage < len(plan.Stages)
	if hasLease {
		decision := m.PoolAdmissionSnapshot(ctx, plan.RequestedProvider, plan.RequestedModel, opts, "")
		hasLease = decision.Allowed
	}
	notice := poolRouteNotice{Version: 1, RequestID: ingress.claims.RequestID, RequestedModel: plan.RequestedModel}
	failureReason := ""
	if hasLease {
		failureReason = lease.Reason
	}
	if serverFallbackUntil > 0 {
		failureReason = "upstream_failure"
	}
	var selected string
	var selectionExhausted bool
	var previousAdmission PoolAdmissionDecision
	var havePreviousAdmission bool
	var leaf PoolLeafResult
	var granted poolrouting.Claims
	var receiptToken string
	var clientDualAttestation string
	var ticket poolrouting.HealthAttempt
	var ticketActive bool
	options := opts
	options.Metadata = make(map[string]any, len(opts.Metadata)+1)
	for key, value := range opts.Metadata {
		options.Metadata[key] = value
	}
	var leafHeaders http.Header
	var noticePublished bool
	options.Metadata["__pool_leaf_headers"] = func(h http.Header) {
		leafHeaders = h.Clone()
		headers(poolNoticeHeaders(leafHeaders, notice))
		noticePublished = true
	}
	options.Headers = opts.Headers.Clone()
	options.Headers.Del(poolrouting.RequestHeader)
	options.Headers.Del(poolrouting.ReceiptHeader)
	admission := func() (bool, string) {
		if selectionExhausted && selected == "" {
			decision := m.poolCapacityAdmission(ctx, plan.RequestedProvider, plan.RequestedModel, options)
			return decision.Allowed, decision.Reason
		}
		// Reuse the immutable card decision only while it still describes the
		// selected owned auth. Recheck refreshes WAL/card revisions immediately
		// before every virtual attempt without carrying a denied, view-less
		// decision across permission or scheduler publication changes.
		if havePreviousAdmission && previousAdmission.input.cardID != selected {
			havePreviousAdmission = false
		}
		decision := PoolAdmissionDecision{}
		if havePreviousAdmission {
			decision = m.RecheckPoolAdmission(ctx, previousAdmission)
		} else {
			decision = m.PoolAdmissionSnapshot(ctx, plan.RequestedProvider, plan.RequestedModel, options, selected)
		}
		if decision.view != nil {
			previousAdmission, havePreviousAdmission = decision, true
		} else {
			havePreviousAdmission = false
		}
		return decision.Allowed, decision.Reason
	}
	heldOwned := sessionFallbackEligible && serverFallbackUntil > time.Now().Unix() && plan.RequestedPool == poolrouting.Owned
	image := requestImageRoute(ctx)
	imageCrossPool := image != nil && ingress.claims.AllowCrossPool && plan.RequestedPool == poolrouting.Owned && (plan.Mode == "fallback" || plan.Mode == "prepend")
	if heldOwned || imageCrossPool {
		initial := m.PoolAdmissionSnapshot(ctx, plan.RequestedProvider, plan.RequestedModel, options, "")
		admissionCtx := ctx
		admissionPlan := plan
		if image != nil {
			// Inspect the owned card's signed cross-pool entitlement without sending it the request.
			admissionCtx = context.WithValue(ctx, imageRouteContextKey{}, (*imageRoute)(nil))
			if plan.Mode == "prepend" && len(plan.Stages) > 0 {
				admissionPlan.Stages = plan.Stages[len(plan.Stages)-1:]
			}
		}
		decision, err := m.poolSessionAdmission(admissionCtx, admissionPlan, options, initial)
		if poolOwnedSelectionExhausted(err) {
			selectionExhausted = true
			decision = m.poolCapacityAdmission(ctx, plan.RequestedProvider, plan.RequestedModel, options)
			if decision.Allowed {
				err = nil
			}
		}
		if heldOwned {
			logPoolSessionAdmission(ingress, initial, decision, err != nil)
		}
		if err != nil {
			return poolrouting.Result{}, "", err
		}
		if decision.view != nil {
			selected = decision.CardID
			previousAdmission, havePreviousAdmission = decision, true
		}
	}
	options.Metadata["__pool_leaf_admission"] = func() bool {
		if plan.RequestedPool != poolrouting.Owned {
			return true
		}
		allowed, _ := admission()
		return allowed
	}
	// A denied cross-pool admission keeps the original owned selector. Tell
	// billing explicitly: its session cursor must not force a virtual escape
	// or reject that protected original entry before selection can run.
	sessionFallbackOwnedOnly := false
	hooks := poolrouting.Hooks{
		Available: func(stage poolrouting.Stage) bool {
			if image != nil && (stage.Pool != poolrouting.Virtual || !image.permitsModel(stage.ProviderID, stage.UpstreamModel) || !image.permitsModel(stage.ProviderID, stage.BillingModel)) {
				return false
			}
			useServerFallback := sessionFallbackEligible && serverFallbackUntil > time.Now().Unix()
			if useServerFallback && plan.RequestedPool == poolrouting.Owned {
				useServerFallback, _ = admission()
				if stage.Pool == poolrouting.Owned {
					sessionFallbackOwnedOnly = !useServerFallback
				}
			}
			if useServerFallback {
				// A failed final layer remains the next request's entry. Also
				// recover cursors written past the end by the previous release.
				nextStage := min(sessionFallback.NextStage, len(plan.Stages)-1)
				for i, candidate := range plan.Stages {
					if i < nextStage && candidate.Pool == stage.Pool && candidate.ProviderID == stage.ProviderID && candidate.UpstreamModel == stage.UpstreamModel {
						return false
					}
				}
			}
			if hasLease && stage.Pool == poolrouting.Owned {
				decision := m.PoolAdmissionSnapshot(ctx, plan.RequestedProvider, plan.RequestedModel, opts, "")
				hasLease = decision.Allowed
			}
			if hasLease {
				for i, candidate := range plan.Stages {
					if candidate.ProviderID == stage.ProviderID && candidate.UpstreamModel == stage.UpstreamModel && i < lease.Stage {
						return false
					}
				}
			}
			if !m.PoolRuntimeCurrent(ctx) {
				return false
			}
			if stage.Pool == poolrouting.Owned {
				return true
			}
			// A degraded proof is removed from this immutable physical view.
			// Skip it before reserving quota, then try the next configured leaf.
			target, ok := ingress.snapshot.physical[[2]string{stage.ProviderID, stage.UpstreamModel}]
			return ok && target.Executor != "" && target.SelectionModel != "" && len(target.AuthIDs) > 0 && services.health.AvailableFor(stage.ProviderID, stage.UpstreamModel)
		},
		Admission: admission,
		Authorize: func(callCtx context.Context, p poolrouting.Plan, index int, stage poolrouting.Stage) error {
			leaf = PoolLeafResult{}
			clientDualAttestation = ""
			leafHeaders = nil
			noticePublished = false
			notice.ActualModel, notice.StageIndex = stage.ActualModel, index
			notice.Kind, notice.Reason, notice.RetryAt = "original", "", 0
			if stage.ActualModel != p.RequestedModel || index > 0 {
				notice.Kind, notice.Reason = "fallback", failureReason
				if failureReason == "" {
					notice.Reason = "channel_unavailable"
				}
				if index == 0 && failureReason == "" {
					notice.Kind, notice.Reason = "configured_entry", "configured_order"
				}
				if p.Mode == "prepend" && index == 0 {
					notice.Kind, notice.Reason = "configured_prepend", "configured_order"
				}
				if leaseEligible && stage.Pool == poolrouting.Virtual && failureReason != "" {
					notice.RetryAt = time.Now().Add(5 * time.Minute).Unix()
					if hasLease {
						notice.RetryAt = lease.Until
					}
				}
				if sessionFallbackEligible && failureReason != "" && serverFallbackUntil > time.Now().Unix() {
					notice.RetryAt = serverFallbackUntil
				}
			}
			ticketActive = false
			nonce := make([]byte, 24)
			if _, err := rand.Read(nonce); err != nil {
				return err
			}
			now := time.Now()
			proposal := poolrouting.Claims{Version: 1, Kind: "proposal", KeyID: services.settings.KeyID, RequestID: ingress.claims.RequestID, RequestDigest: ingress.claims.RequestDigest, PlanRevision: p.Revision, RequestedPool: p.RequestedPool, RequestedProvider: p.RequestedProvider, RequestedModel: p.RequestedModel, StageIndex: index, ActualPool: stage.Pool, ProviderID: stage.ProviderID, ActualModel: stage.ActualModel, UpstreamModel: stage.UpstreamModel, BillingModel: stage.BillingModel, BillingReference: poolrouting.BillingReference(ingress.claims.RequestID, p.Revision, index), PriceRevision: stage.PriceRevision, AllowCrossPool: ingress.claims.AllowCrossPool, Nonce: hex.EncodeToString(nonce), IssuedAt: now.Unix(), ExpiresAt: now.Add(time.Minute).Unix()}
			var err error
			proposal.SessionFallbackLastStage = sessionFallbackEligible && index == len(p.Stages)-1
			proposal.SessionFallbackOwnedOnly = sessionFallbackOwnedOnly && index == 0 && stage.Pool == poolrouting.Owned
			granted, err = services.billing.Authorize(callCtx, proposal)
			return err
		},
		Execute: func(callCtx context.Context, stage poolrouting.Stage, write func(poolrouting.Output) error) poolrouting.Outcome {
			if stage.Pool == poolrouting.Virtual {
				var ok bool
				ticket, ok = services.health.BeginFor(stage.ProviderID, stage.UpstreamModel)
				if !ok {
					return poolrouting.Outcome{Err: poolrouting.ErrNoStage}
				}
				ticketActive = true
			}
			callCtx = nativehistory.WithAssistantNativePool(callCtx, nativehistory.ClientDualPoolBinding{RequestDigest: granted.RequestDigest, PlanRevision: granted.PlanRevision, StageIndex: granted.StageIndex, Nonce: granted.Nonce})
			leaf = m.PoolExecuteLeaf(callCtx, stage, req, options, func(out poolrouting.Output) error {
				if !noticePublished {
					headers(poolNoticeHeaders(leafHeaders, notice))
					noticePublished = true
				}
				return write(out)
			})
			if stage.Pool == poolrouting.Owned && leaf.SelectedAuthID != "" {
				selected = leaf.SelectedAuthID
			}
			if stage.Pool == poolrouting.Owned {
				selectionExhausted = leaf.SelectionExhausted
			}
			return leaf.Outcome
		},
		Finish: func(callCtx context.Context, p poolrouting.Plan, index int, stage poolrouting.Stage, outcome poolrouting.Outcome) error {
			if ticketActive {
				status := poolrouting.HealthNeutral
				if leaf.Completion.RequestSequence != 0 {
					if outcome.Complete {
						status = poolrouting.HealthSuccess
					} else if !errors.Is(outcome.Err, context.Canceled) {
						status = poolrouting.HealthFailure
					}
				}
				services.health.Record(ticket, status)
				ticketActive = false
			}
			if outcome.Err != nil && !outcome.Committed && !errors.Is(outcome.Err, context.Canceled) {
				failureReason = poolFailureReason(outcome.Err)
			}
			receipt := granted
			receipt.Kind = "receipt"
			receipt.IssuedAt = time.Now().Unix()
			receipt.ExpiresAt = receipt.IssuedAt + 60
			receipt.OutputCommitted = outcome.Committed
			receipt.SessionFallbackEligible = sessionFallbackEligible && !granted.SessionFallbackOwnedOnly
			var handoff *Error
			if errors.As(outcome.Err, &handoff) && handoff.Code == "context_compaction_common_required" {
				receipt.SessionFallbackEligible = false // Protocol handoff is not a failed provider.
			}
			receipt.Outcome = "failure"
			if outcome.Complete {
				receipt.Outcome = "success"
			} else if outcome.Committed {
				receipt.Outcome = "late_failure"
			} else if errors.Is(outcome.Err, context.Canceled) {
				receipt.Outcome = "canceled"
			}
			receipt.Usage = leaf.Usage
			if receipt.Usage != nil {
				raw, _ := json.Marshal(receipt.Usage)
				sum := sha256.Sum256(raw)
				receipt.UsageDigest = hex.EncodeToString(sum[:])
			}
			// A canceled client still needs bounded settlement. A lost response
			// permits one identical receipt confirmation, never another model call.
			// Unconfirmed failure remains pending in the authority's ledger.
			finishCtx, cancel := context.WithTimeout(context.WithoutCancel(callCtx), poolrouting.BillingReceiptFinishTimeout)
			defer cancel()
			var err error
			receiptToken, err = services.billing.Finish(finishCtx, receipt)
			if err == nil && sessionFallbackEligible &&
				(receipt.Outcome == "failure" || receipt.Outcome == "late_failure") &&
				(receipt.Outcome != "failure" || !receipt.OutputCommitted) && serverFallbackUntil == 0 {
				// Display the same deadline as the accepted failure receipt in
				// New API. No CPA session lease is created or renewed here.
				serverFallbackUntil = receipt.IssuedAt + 600
			}
			if err == nil && outcome.Complete {
				clientDualAttestation = attestPaidClientDual(&leaf, receipt, receiptToken, opts.Stream, time.Now())
			}
			if err == nil && outcome.Complete && notice.RetryAt > time.Now().Unix() && leaseEligible {
				services.fallbackLeases.put(leaseKey, poolFallbackLease{Stage: index, Until: notice.RetryAt, Reason: notice.Reason}, time.Now().Unix())
			}
			services.stats.Record(poolrouting.Event{At: time.Now(), RequestID: ingress.claims.RequestID, PlanRevision: p.Revision, AttemptIndex: index, Mode: p.Mode, RequestedModel: p.RequestedModel, ActualModel: stage.ActualModel, BillingModel: stage.BillingModel, Pool: stage.Pool, ProviderID: stage.ProviderID, Outcome: receipt.Outcome, SuspensionReason: p.SuspensionReason, Usage: leaf.Usage})
			if err == nil && outcome.Complete && services.recoverySink != nil && leaf.Completion.Complete {
				// The response is already committed to the billing authority. The
				// recovery journal is best-effort and asynchronous; it cannot alter
				// the result or hold the request's admission lease.
				services.recoverySink.enqueueSuccess(stage, leaf.Completion)
			} else if services.recoverySink != nil && stage.Pool == poolrouting.Virtual && leaf.Completion.RequestSequence != 0 {
				// Persist native revocations and unknown failures too. A later
				// restart must not revive the success which preceded this attempt.
				services.recoverySink.enqueueEvent(poolcatalog.ModelEvidence{})
			}
			return err
		},
		Retryable: poolRetryable,
		Observe: func(attempt poolrouting.Attempt) {
			if attempt.Skipped != "" {
				services.stats.Record(poolrouting.Event{At: time.Now(), RequestID: ingress.claims.RequestID, PlanRevision: plan.Revision, AttemptIndex: attempt.Index, Mode: plan.Mode, RequestedModel: plan.RequestedModel, ActualModel: attempt.Stage.ActualModel, BillingModel: attempt.Stage.BillingModel, Pool: attempt.Stage.Pool, ProviderID: attempt.Stage.ProviderID, Outcome: "skipped", Reason: attempt.Skipped, SuspensionReason: plan.SuspensionReason, CrossPoolBypass: attempt.CrossPoolBypass, BypassReason: attempt.BypassReason})
			}
		},
	}
	result, err := poolrouting.Run(ctx, plan, 17, hooks, emit)
	if err == nil && result.Complete {
		if clientDualAttestation != "" && !opts.Stream {
			settledHeaders := poolNoticeHeaders(leafHeaders, notice)
			if settledHeaders == nil {
				settledHeaders = make(http.Header)
			}
			settledHeaders.Set(poolManagedHeader, "v1")
			settledHeaders.Set(poolrouting.ReceiptHeader, receiptToken)
			settledHeaders.Set(nativehistory.ClientDualAttestationHeader, clientDualAttestation)
			headers(settledHeaders)
		}
		for _, terminal := range leaf.Terminal {
			if err = emit(poolrouting.Output{Data: terminal, Committed: true}); err != nil {
				break
			}
		}
	}
	return result, receiptToken, err
}

// Only a known terminal capacity or usage-limit rejection may advance an accepted assistant
// generation to another configured pool. Original-card retries stay forbidden;
// Run still owns output/tool commitment, cancellation and user consent fences.
func poolAssistantTerminalCapacity(err error) bool {
	var reply *serverassistant.ReplyError
	if !errors.As(err, &reply) || reply == nil || reply.Code != "server_assistant_generation_failed" || reply.Stage != "generation" || reply.Outcome != "accepted" {
		return false
	}
	event := reply.ProviderEvent
	if !gjson.ValidBytes(event) || gjson.GetBytes(event, "type").String() != "response.failed" || gjson.GetBytes(event, "response.status").String() != "failed" {
		return false
	}
	switch gjson.GetBytes(event, "response.error.code").String() {
	case "server_overloaded", "server_is_overloaded", "model_at_capacity":
		return true
	case "":
		switch gjson.GetBytes(event, "response.error.codexErrorInfo").String() {
		case "serverOverloaded", "usageLimitExceeded":
			return true
		default:
			return false
		}
	default:
		return false
	}
}

// Capacity failures may arrive as HTTP 200 SSE. Classify the structured
// upstream code without changing or discarding the original error payload.
func poolRetryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var handoff *Error
	if errors.As(err, &handoff) && handoff.Code == "context_compaction_common_required" {
		return false // Continue this same destination through common generation.
	}
	if nextConfiguredNativeHistoryTarget(err) {
		// This boundary rejects the current physical destination before any
		// provider work. Its NoReplay marker forbids retrying that destination,
		// while the immutable request may still advance to the next configured
		// target. Run still enforces the finite plan, current user preference,
		// signed billing, cancellation and committed/tool-output boundaries.
		return true
	}
	// Use the same typed acceptance boundary as credential rotation. The
	// wrapper code alone must not block a known pre-admission 5xx, and a
	// transient provider code must not replay an accepted or uncertain turn.
	if serverassistant.IsNoReplay(err) {
		return serverassistant.IsAdmissionRetryable(err) || poolAssistantTerminalCapacity(err)
	}
	if errors.Is(err, poolrouting.ErrNoStage) || errors.Is(err, poolrouting.ErrIncomplete) {
		return true
	}
	if accountModelAdmissionRejected(err) {
		return true
	}
	if poolGoogleEntityUnavailable(err) {
		return true
	}
	var ae *Error
	code := ""
	if errors.As(err, &ae) {
		code = ae.Code
		// A scheduler can fail before any provider request when the current
		// stage has no usable card. That is still a retryable stage failure
		// when the admission reason is an exhausted ordinary channel. Keep
		// the in-flight session binding fence terminal: moving that request
		// would violate the single-card/no-replay contract.
		if code == "NO_ROUTING_CAPACITY" {
			switch ae.Message {
			case "short_unavailable", "vip1_unavailable", "vip2_unavailable", "no_available_card":
				return true
			case "existing_binding_in_flight":
				return false
			default:
				return false
			}
		}
		// Local selection can have registered candidates but none currently
		// available. Advance only through the configured chain; Run still
		// enforces permission, receipts, cancellation and committed output.
		// Do not reinterpret an upstream HTTP permission rejection.
		if code == "auth_unavailable" && ae.HTTPStatus == 0 {
			return true
		}
	}
	transient := func(c string) bool {
		switch c {
		case "upstream_tool_choice_violation":
			// A valid request was rejected at the response boundary before any
			// prohibited tool was released. Run still fences user opt-out,
			// committed output, cancellation, billing and the finite chain.
			return true
		case "model_at_capacity", "model_capacity_exhausted", "capacity_exhausted", "server_is_overloaded", "server_overloaded", "server_error", "internal_server_error", "rate_limit_exceeded", "rate_limit_error", "overloaded_error", "service_unavailable_error", "gateway_timeout", "upstream_timeout", "timeout", "auth_not_found", "pool_physical_target_missing", "pool_evidence_expired":
			return true
		}
		return false
	}
	// Explicit upstream channel rejection is retryable only through the finite
	// configured chain. Run still fences opt-out, tools, cancellation and billing.
	if upstreamerror.ChannelAdmission(err.Error()) {
		return true
	}
	if transient(code) {
		return true
	}
	if gjson.Valid(err.Error()) {
		// A generic upstream failure event must keep the same finite-chain
		// eligibility as the EOF it previously degraded into. An explicit
		// provider code remains authoritative; do not turn validation or
		// permission errors into retries because of a generic wrapper type.
		if gjson.Get(err.Error(), "error.type").String() == "upstream_error" &&
			gjson.Get(err.Error(), "error.code").String() == "" {
			return true
		}
		structuredCode := ""
		for _, path := range []string{"error.code", "error.type", "response.error.code", "response.error.type"} {
			structured := gjson.Get(err.Error(), path).String()
			if transient(structured) {
				return true
			}
			if structured != "" {
				structuredCode = structured
			}
		}
		if structuredCode != "" {
			// A structured provider code is authoritative. Unknown or
			// client/model validation codes must not be retried merely
			// because their transport status happened to be 5xx/429.
			return false
		}
	}
	var se ce.StatusError
	if errors.As(err, &se) {
		s := se.StatusCode()
		// Authentication, permission and route/model errors are terminal for
		// this exact physical stage. Retrying them here would charge another
		// stage for a deterministic client/configuration failure. Only
		// transport-capacity classes can move to the next explicitly compiled
		// stage; structured SSE capacity codes above cover HTTP 200 envelopes.
		if s == 408 || s == 425 || s == 429 || s >= 500 && s <= 599 {
			return true
		}
	}
	// A native connection failure has no HTTP status. Preserve its typed cause
	// and use the same finite configured chain as HTTP/SSE failures. Run/leaf
	// still forbid replay after committed output, tools or cancellation.
	var transport *egress.Failure
	if errors.As(err, &transport) {
		switch transport.Category {
		case egress.FailureDNS, egress.FailureTCP, egress.FailureReset, egress.FailureTLS, egress.FailureProxy, egress.FailureTimeout, egress.FailureOffline, egress.FailureQUIC, egress.FailureHTTP2:
			return true
		default:
			return false
		}
	}
	// Native ABI and local socket deadlines expose net.Error without an
	// OpError wrapper. Request cancellation/deadlines and no-replay fences
	// above remain authoritative; Run gates the configured next stage.
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return true
	}
	var network *net.OpError
	var dns *net.DNSError
	if errors.As(err, &network) || errors.As(err, &dns) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	return false
}

func (m *Manager) executePool(ctx context.Context, ingress *poolIngress, plan poolrouting.Plan, req ce.Request, opts ce.Options) (ce.Response, error) {
	var body bytes.Buffer
	headers := make(http.Header)
	_, receipt, err := m.runPool(ctx, ingress, plan, req, opts, func(out poolrouting.Output) error { _, err := body.Write(out.Data); return err }, func(h http.Header) { headers = h.Clone() })
	if err != nil {
		return ce.Response{}, err
	}
	if headers == nil {
		headers = make(http.Header)
	}
	headers.Set(poolManagedHeader, "v1")
	headers.Set(poolrouting.ReceiptHeader, receipt)
	return ce.Response{Payload: body.Bytes(), Headers: headers}, nil
}

func (m *Manager) executePoolStream(ctx context.Context, ingress *poolIngress, plan poolrouting.Plan, req ce.Request, opts ce.Options) (*ce.StreamResult, error) {
	chunks := make(chan ce.StreamChunk)
	ready := make(chan struct{})
	var once sync.Once
	var selectedHeaders http.Header
	var publishedHeaders http.Header
	var startErr error
	publish := func() {
		once.Do(func() {
			publishedHeaders = selectedHeaders.Clone()
			if publishedHeaders == nil {
				publishedHeaders = make(http.Header)
			}
			publishedHeaders.Set(poolManagedHeader, "v1")
			close(ready)
		})
	}
	go func() {
		defer close(chunks)
		_, _, err := m.runPool(ctx, ingress, plan, req, opts, func(out poolrouting.Output) error {
			publish()
			select {
			case chunks <- ce.StreamChunk{Payload: bytes.Clone(out.Data)}:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}, func(h http.Header) { selectedHeaders = h.Clone() })
		select {
		case <-ready:
			if err != nil {
				select {
				case chunks <- ce.StreamChunk{Err: err}:
				case <-ctx.Done():
				}
			}
		default:
			startErr = err
			publish()
		}
	}()
	select {
	case <-ready:
		if startErr != nil {
			return nil, startErr
		}
		return &ce.StreamResult{Headers: publishedHeaders, Chunks: chunks}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
