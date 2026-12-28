package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/nativehistory"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolproof"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
)

// PoolLeafResult withholds final bytes until the billing owner accepts its
// receipt. A native upstream terminal, not translated payload, proves success.
type PoolLeafResult struct {
	Outcome            poolrouting.Outcome
	Completion         poolproof.Completion
	SelectedAuthID     string
	SelectionExhausted bool
	Headers            http.Header
	Usage              *poolrouting.Usage
	Terminal           [][]byte
	ClientDual         *nativehistory.ClientDualAttempt
}

// PoolExecuteLeaf preserves the ordinary owned-card retry budget without
// turning a physical leaf into an unbounded model retry. Each credential gets
// a fresh single-generation proof budget; once business output is observed,
// the wrapper returns immediately and the routing plan cannot replay it.
func (m *Manager) PoolExecuteLeaf(ctx context.Context, stage poolrouting.Stage, req ce.Request, opts ce.Options, emit func(poolrouting.Output) error) PoolLeafResult {
	if stage.Pool != poolrouting.Owned {
		return m.poolExecuteLeafOnce(ctx, stage, req, opts, emit, nil)
	}
	maxAttempts := poolOwnedRetryBudget(m, stage.ProviderID, stage.UpstreamModel)
	tried := make(map[string]struct{}, maxAttempts)
	var last PoolLeafResult
	for attempt := 0; attempt < maxAttempts; attempt++ {
		result := m.poolExecuteLeafOnce(ctx, stage, req, opts, emit, tried)
		if result.SelectedAuthID != "" {
			tried[result.SelectedAuthID] = struct{}{}
		} else {
			// No physical credential was leased, so repeating selection cannot
			// make progress and would only spin on the same scheduler error.
			// A preceding real attempt still owns its mode and usage boundary.
			// Later selection exhaustion must not erase that assignment/proof.
			if last.SelectedAuthID != "" {
				return last
			}
			return result
		}
		last = result
		// A local native-history incompatibility is retryable only by the
		// configured outer chain.  It must not rotate physical credentials
		// inside this owned leaf: the next card has the same incompatible
		// destination and would repeat the failure while consuming a lease.
		if nextConfiguredNativeHistoryTarget(result.Outcome.Err) {
			return result
		}
		if result.Outcome.Err == nil || result.Outcome.Committed || !poolRetryable(result.Outcome.Err) {
			return result
		}
		if ctx.Err() != nil {
			return result
		}
	}
	return last
}

// poolOwnedRetryBudget follows max-retry-credentials. A zero setting means
// the legacy unlimited policy, bounded here by currently registered cards so
// a corrupt scheduler cannot create an infinite loop.
func poolOwnedRetryBudget(m *Manager, provider, model string) int {
	if m == nil {
		return 1
	}
	_, configured, _ := m.retrySettings()
	if configured > 0 {
		return configured
	}
	m.mu.RLock()
	count := 0
	for _, auth := range m.auths {
		if auth == nil || auth.Disabled || auth.Status == StatusDisabled || !poolAdmissionOwnedSource(auth) || executorKeyFromAuth(auth) != strings.ToLower(strings.TrimSpace(provider)) {
			continue
		}
		if model == "" || len(auth.ModelStates) == 0 || m.selectionModelForAuth(auth, model) != "" {
			count++
		}
	}
	m.mu.RUnlock()
	if count < 1 {
		return 1
	}
	if count > 64 {
		return 64
	}
	return count
}

func (m *Manager) poolExecuteLeafOnce(ctx context.Context, stage poolrouting.Stage, req ce.Request, opts ce.Options, emit func(poolrouting.Output) error, tried map[string]struct{}) (result PoolLeafResult) {
	fail := func(err error) PoolLeafResult { result.Outcome.Err = err; return result }
	if m == nil || ctx == nil || emit == nil || stage.ProviderID == "" || stage.UpstreamModel == "" {
		return fail(poolrouting.ErrInvalidPlan)
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ctx, collector := poolproof.WithCollector(ctx)
	ctx, result.ClientDual = nativehistory.WithClientDualAttempt(ctx, opts.Metadata)
	scope := &poolLeafScope{stage: stage, executor: stage.ProviderID}
	selectionModel := stage.UpstreamModel
	if stage.Pool == poolrouting.Virtual {
		if !stage.Configured && (stage.ExpiresAt.IsZero() || !stage.ExpiresAt.After(time.Now())) {
			return fail(&Error{Code: "pool_evidence_expired", Message: "channel evidence expired"})
		}
		target, ok := m.PoolPhysicalCandidatesFor(ctx, stage.ProviderID, stage.UpstreamModel)
		if !ok || target.Executor == "" || target.SelectionModel == "" || len(target.AuthIDs) == 0 {
			return fail(&Error{Code: "pool_physical_target_missing", Message: "no current exact physical target"})
		}
		scope.executor, selectionModel = target.Executor, target.SelectionModel
		scope.fingerprint = target.Fingerprint
		scope.recoveryOnly = target.RecoveryOnly
		scope.authIDs = make(map[string]bool, len(target.AuthIDs))
		for _, id := range target.AuthIDs {
			scope.authIDs[id] = true
		}
	} else if stage.Pool != poolrouting.Owned {
		return fail(poolrouting.ErrInvalidPlan)
	}
	ctx = context.WithValue(ctx, poolLeafScopeKey{}, scope)
	opts = poolLeafOptions(opts, stage)
	var selected *Auth
	var executor ProviderExecutor
	var provider string
	var err error
	if stage.Pool == poolrouting.Virtual {
		// The virtual pool owns its provider concurrency, never owned VIP/user
		// admission quotas or the user's original owned-card session binding.
		if m.scheduler == nil {
			return fail(&Error{Code: "auth_not_found", Message: "scheduler unavailable"})
		}
		selected, err = m.scheduler.pickSingleRawWithStrategy(ctx, scope.executor, selectionModel, opts, nil, schedulerStrategyCurrent)
		if err == nil && selected != nil {
			selected = markSchedulerLease(selected.Clone())
			provider = scope.executor
			executor, _ = m.Executor(provider)
		}
	} else {
		selected, executor, provider, err = m.pickNextMixed(ctx, []string{scope.executor}, selectionModel, opts, tried)
	}
	if err != nil {
		if stage.Pool == poolrouting.Owned && poolOwnedSelectionExhausted(err) {
			result.SelectionExhausted = true
			result.Usage = &poolrouting.Usage{} // No provider was invoked.
		}
		return fail(err)
	}
	if selected == nil {
		return fail(&Error{Code: "auth_not_found", Message: "no authorized physical credential"})
	}
	release := m.schedulerLeaseReleaser(selected)
	defer release()
	result.SelectedAuthID = selected.ID
	if executor == nil || !poolLeafCandidateAllowed(ctx, selected) {
		return fail(&Error{Code: "pool_scope_mismatch", Message: "selected credential does not match authorized pool"})
	}
	attemptCtx := poolproof.WithSingleAttempt(ctx)
	if rt := m.roundTripperFor(selected); rt != nil {
		attemptCtx = context.WithValue(attemptCtx, roundTripperContextKey{}, rt)
		attemptCtx = context.WithValue(attemptCtx, "cliproxy.roundtripper", rt)
	}
	attemptCtx = contextWithRequestedModelAlias(attemptCtx, opts, req.Model)
	selected, err = m.prepareRequestAuth(attemptCtx, executor, selected)
	if err != nil {
		return fail(err)
	}
	if !poolLeafCandidateAllowed(ctx, selected) || selected.ID != result.SelectedAuthID {
		return fail(&Error{Code: "pool_scope_mismatch", Message: "prepared credential changed authorized pool"})
	}
	if err = attemptCtx.Err(); err != nil {
		return fail(err)
	}
	// No alias pool, Home model rewrite, provider fallback, or public Execute
	// recursion can change the exact physical model after authorization.
	if homeModel := strings.TrimSpace(selected.Attributes[homeUpstreamModelAttributeKey]); homeModel != "" && homeModel != stage.UpstreamModel {
		return fail(&Error{Code: "pool_model_mismatch", Message: "home returned a different physical model"})
	}
	execReq := req
	execReq.Model = stage.UpstreamModel
	execReq, opts, err = applyRequestAfterAuthInterceptor(attemptCtx, executor, provider, execReq, opts, requestedModelAliasFromOptions(opts, req.Model))
	if err != nil {
		return fail(err)
	}
	if execReq.Model != stage.UpstreamModel {
		return fail(&Error{Code: "pool_model_mismatch", Message: "interceptor changed authorized model"})
	}
	evalCtx, evalReq, evalOpts, evaluationDone, evalErr := m.prepareEvaluation(attemptCtx, selected, execReq, opts)
	if evalErr != nil {
		return fail(evalErr)
	}
	defer evaluationDone()
	if evalReq.Model != stage.UpstreamModel {
		return fail(&Error{Code: "pool_model_mismatch", Message: "evaluation changed authorized model"})
	}
	if !m.PoolRuntimeCurrent(attemptCtx) {
		return fail(&Error{Code: "pool_runtime_changed", Message: "pool routing publication changed before physical send"})
	}
	// Chat-completions routes have no Responses compaction operation. Hand
	// the authorized destination back to the common-summary owner, before any
	// provider request or tool delivery. This is operation dispatch, not a
	// capability probe or a reason to skip this configured layer.
	if opts.Alt == "responses/compact" && selected.Attributes["pool_wire_protocol"] == "openai-chat" {
		return fail(&Error{Code: "context_compaction_common_required", Message: "context_compaction_common_required", HTTPStatus: http.StatusUnprocessableEntity})
	}
	if nativehistory.ClientDualRequiresDomain(evalCtx) {
		guarded, ok := executor.(interface {
			SupportsClientDualRequiredDomain(context.Context, *Auth, ce.Options) bool
		})
		if !ok || !guarded.SupportsClientDualRequiredDomain(evalCtx, selected, evalOpts) {
			return fail(nativehistory.ErrClientDualRequiredDomain)
		}
	}
	if stage.Pool == poolrouting.Virtual {
		if gate, ok := opts.Metadata["__pool_leaf_admission"].(func() bool); ok && !gate() {
			return fail(poolrouting.ErrNoStage)
		}
	}
	if scope.recoveryOnly {
		binding := poolproof.Binding{ProviderID: stage.ProviderID, Fingerprint: scope.fingerprint, CredentialID: selected.ID, Protocol: selected.Attributes["pool_wire_protocol"]}
		if _, fresh := poolproof.Default.Lookup(binding, stage.UpstreamModel, time.Now()); !fresh {
			if _, reason := poolproof.Default.RecoveryCandidate(binding, stage.UpstreamModel, time.Now()); reason != "" {
				return fail(&Error{Code: "pool_recovery_rejected", Message: reason})
			}
			var services *poolRuntimeServices
			if ingress, ok := ctx.Value(poolIngressKey{}).(*poolIngress); ok {
				services = ingress.snapshot.services
			} else if snapshot := m.poolRuntime.Load(); snapshot != nil {
				services = snapshot.services
			}
			if services == nil {
				return fail(poolrouting.ErrNoStage)
			}
			releaseRecovery, acquired := services.recoveryAttempts.acquire(stage.ProviderID, stage.UpstreamModel)
			if !acquired {
				return fail(&Error{Code: "pool_recovery_busy", Message: "recovery attempt active or cooling down"})
			}
			defer func() {
				releaseRecovery(result.Outcome.Err == nil && result.Completion.Complete && !result.Completion.Failed)
			}()
		}
	}
	started := time.Now()
	defer func() {
		result.Completion = collector.Snapshot()
		if requestImageRoute(ctx) != nil && result.Outcome.Err == nil && len(result.Completion.Images) > 0 {
			if result.Usage == nil {
				result.Usage = &poolrouting.Usage{}
			}
			result.Usage.Images = make([]poolrouting.ImageUsage, 0, len(result.Completion.Images))
			for _, image := range result.Completion.Images {
				result.Usage.Images = append(result.Usage.Images, poolrouting.ImageUsage{Size: image.Size, Quality: image.Quality})
			}
		}
		// Native capability observers are diagnostics, not a second admission
		// or success gate. The executor and stream terminal retain real errors.
		m.logPoolObservation(ctx, stage, req.Model, selected, scope, result)
		if err := ctx.Err(); err != nil && result.Outcome.Err == nil {
			result.Outcome.Err = err
		}
		result.Outcome.Complete = result.Outcome.Err == nil
		mark := Result{credentialSHA256: authRefreshCredentialDigest(selected), AuthID: selected.ID, Provider: provider, Model: stage.UpstreamModel, Success: result.Outcome.Complete, Latency: time.Since(started)}
		if result.Outcome.Err != nil {
			mark.Error = &Error{Message: result.Outcome.Err.Error()}
			var status ce.StatusError
			if errors.As(result.Outcome.Err, &status) {
				mark.Error.HTTPStatus = status.StatusCode()
			}
			mark.RetryAfter = retryAfterFromError(result.Outcome.Err)
		}
		m.MarkResult(ctx, mark)
	}()
	notifyHeaders := func(headers http.Header) {
		result.Headers = headers.Clone()
		result.Headers.Del(nativehistory.ClientDualAttestationHeader) // Only locally settled evidence may escape.
		if notify, ok := opts.Metadata["__pool_leaf_headers"].(func(http.Header)); ok {
			notify(result.Headers.Clone())
		}
	}
	evalReq, evalOpts = applyPhysicalModelIdentity(evalReq, evalOpts)
	evalReq, evalOpts = applySelectedWaitIntegerRequest(evalCtx, selected, evalReq, evalOpts)
	if !opts.Stream {
		response, err := executor.Execute(evalCtx, selected, evalReq, evalOpts)
		notifyHeaders(response.Headers)
		if len(response.Payload) > 0 {
			result.Terminal = [][]byte{append([]byte(nil), response.Payload...)}
			var usage poolLeafUsageAccumulator
			usage.imageBilling = requestImageRoute(ctx) != nil
			usage.observeImageRequest(evalReq.Payload)
			for _, raw := range poolLeafJSONPackets(response.Payload) {
				usage.observe(raw)
			}
			result.Usage = usage.result()
		}
		result.Outcome.Err = err
		if err == nil && len(response.Payload) == 0 {
			result.Outcome.Err = poolrouting.ErrIncomplete
		}
		return result
	}
	stream, err := executor.ExecuteStream(evalCtx, selected, evalReq, evalOpts)
	if err != nil {
		return fail(err)
	}
	if stream == nil || stream.Chunks == nil {
		return fail(&Error{Code: "empty_stream", Message: "physical executor returned no stream"})
	}
	notifyHeaders(stream.Headers)
	output := poolLeafOutput{emit: emit, nativeImages: IsNativeImageRoute(ctx)}
	output.usageState.imageBilling = requestImageRoute(ctx) != nil
	output.usageState.observeImageRequest(evalReq.Payload)
	defer func() {
		result.Terminal = output.finish()
		result.Usage = output.usage
		result.Outcome.Committed = output.committed
		if result.Outcome.Err == nil {
			result.Outcome.Err = output.err
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return fail(ctx.Err())
		case chunk, open := <-stream.Chunks:
			if !open {
				return result
			}
			if len(chunk.Payload) > 0 {
				if err = output.push(chunk.Payload); err != nil {
					cancel()
					return fail(err)
				}
			}
			if chunk.Err != nil {
				cancel()
				return fail(chunk.Err)
			}
		}
	}
}

func poolLeafOptions(opts ce.Options, stage poolrouting.Stage) ce.Options {
	copyOpts := opts
	copyOpts.Headers = opts.Headers.Clone()
	copyOpts.Metadata = make(map[string]any, len(opts.Metadata)+1)
	for k, v := range opts.Metadata {
		copyOpts.Metadata[k] = v
	}
	if stage.Pool == poolrouting.Virtual {
		for _, key := range []string{ce.PinnedAuthMetadataKey, ce.SelectedAuthMetadataKey, ce.SelectedAuthCallbackMetadataKey, ce.ExecutionSessionMetadataKey, ce.ExcludedAuthIDsMetadataKey, ce.CredentialGroupMetadataKey, admissionChannelKey, admissionAvoidCardsKey, admissionPriorityOnlyKey, admissionEvaluationOnlyKey} {
			delete(copyOpts.Metadata, key)
		}
		copyOpts.Headers.Del("Session_id")
	}
	return copyOpts
}
