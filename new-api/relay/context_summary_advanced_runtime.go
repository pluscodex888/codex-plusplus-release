package relay

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

var errContextSummaryPlatformRouteUnavailable = errors.New("context_summary_platform_route_unavailable")

// contextSummaryCPAChannelReady is a no-send configuration check. It calls
// the same strict route/key validator as the eventual transport, with an
// un-dispatchable synthetic capability used only to validate server config.
func contextSummaryCPAChannelReady(parent *gin.Context, channelID int, modelName, effort, originalModel, originalProvider string, fallback bool) bool {
	_, ready := contextSummaryCPAConfiguredPlan(parent, channelID, modelName, effort, originalModel, originalProvider, fallback)
	return ready
}

// contextSummaryCPAConfiguredPlan returns a validated server-owned route
// description for measurement only. The real transport repeats validation
// before the single-send boundary; this result never authorizes dispatch.
func contextSummaryCPAConfiguredPlan(parent *gin.Context, channelID int, modelName, effort, originalModel, originalProvider string, fallback bool) (contextSummaryCPAPlan, bool) {
	var empty contextSummaryCPAPlan
	if parent == nil || parent.Request == nil || channelID <= 0 || originalProvider == "" {
		return empty, false
	}
	channel, err := model.GetChannelById(channelID, true)
	if err != nil || channel == nil || channel.Status != common.ChannelStatusEnabled {
		return empty, false
	}
	available := false
	for _, item := range channel.GetModels() {
		if item == modelName {
			available = true
			break
		}
	}
	if !available {
		return empty, false
	}
	ownerID := common.GetContextKeyInt(parent, constant.ContextKeyUserId)
	if ownerID <= 0 {
		return empty, false
	}
	request := ContextSummaryModelRequest{
		ChannelID: channelID, Model: modelName, ReasoningEffort: effort,
		Instructions: "configuration preflight", Input: `{}`, MaxOutputTokens: 1,
		Deadline: time.Now().Add(time.Minute), BeforeSend: func() error { return errors.New("configuration preflight cannot dispatch") },
		InternalCapability: &ContextSummaryCapability{
			JobID: "configuration-preflight", InvocationID: "configuration-preflight",
			Scope:        model.ContextSummaryScope{OwnerUserID: ownerID, SessionID: "configuration-preflight"},
			SourceDigest: strings.Repeat("0", 64), Purpose: model.ContextSummaryAdvanced,
			IsFallback: fallback, OriginalModel: originalModel,
		},
	}
	plan, configured, err := prepareContextSummaryCPA(parent, channel, request)
	return plan, err == nil && configured
}

func contextSummaryAdvancedDurableGenerator(parent *gin.Context, runtime ContextSummaryDurableRuntime) (contextSummaryV2Generator, bool, error) {
	if runtime.PreparationError != nil {
		return nil, true, errors.Join(errContextSummaryPlatformRouteUnavailable, runtime.PreparationError)
	}
	if runtime.Request.Purpose != model.ContextSummaryAdvanced || runtime.Request.AstraProvider == "" || runtime.Engine == nil || runtime.Engine.Store == nil || runtime.Engine.Cipher == nil {
		return nil, true, model.ErrContextSummaryInvalid
	}
	generate := func(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, sources []contextsummary.PromptSource) (contextSummaryV2GenerationResult, error) {
		fail := func(err error) (contextSummaryV2GenerationResult, error) {
			return contextSummaryV2GenerationResult{}, err
		}
		if c == nil || info == nil || runtime.Request.Scope.OwnerUserID != info.UserId || info.UserId != common.GetContextKeyInt(c, constant.ContextKeyUserId) {
			return fail(model.ErrContextSummaryInvalid)
		}
		bundle, err := service.LoadContextSummarySource(runtime.Engine.Cipher, runtime.Request.Scope, runtime.Request.Branch, runtime.Request.Snapshot)
		if err != nil {
			return fail(err)
		}
		stored, err := service.ContextSummaryGenerationSources(bundle.Sources)
		if err != nil || !contextSummarySourcesEqual(stored, sources) {
			if err == nil {
				err = model.ErrContextSummaryConflict
			}
			return fail(err)
		}
		engine := *runtime.Engine
		if engine.ResolveGenerationBudget == nil {
			engine.ResolveGenerationBudget = contextSummaryAdvancedRouteBudgetResolver(c, runtime.Request)
		}
		platformGenerator := ContextSummaryGenerator(c)
		generatedThisRun := false
		engine.Generate = func(ctx context.Context, generation service.ContextSummaryGeneration) (service.ContextSummaryGenerationResult, error) {
			var generated service.ContextSummaryGenerationResult
			modelRequest, requestErr := contextSummaryModelRequestFromGeneration(generation)
			if requestErr != nil {
				return generated, requestErr
			}
			if !contextSummaryCPAChannelReady(c, modelRequest.ChannelID, modelRequest.Model, modelRequest.ReasoningEffort, generation.Original.Model, generation.Original.Provider, generation.IsFallback) {
				return generated, errors.New("context_summary_platform_route_unavailable")
			}
			generatedThisRun = true
			return platformGenerator(ctx, generation)
		}
		result, err := engine.Run(c.Request.Context(), runtime.Request)
		if result.JobID != "" {
			c.Header("X-AiOpenTool-Summary-Job", result.JobID)
		}
		if result.State != "" {
			c.Header("X-AiOpenTool-Summary-State", result.State)
		}
		if err != nil {
			return fail(err)
		}
		if result.Body == nil || result.Snapshot == nil {
			return fail(contextSummaryUnpublishedStateError(result.State))
		}
		snapshot := result.Snapshot
		if len(snapshot.SummaryCoverageCiphertext) == 0 {
			current, readErr := engine.Store.Current(c.Request.Context(), runtime.Request.Scope, runtime.Request.Branch)
			if readErr != nil {
				return fail(readErr)
			}
			if current.LifecycleEpoch != snapshot.LifecycleEpoch || current.Revision != snapshot.Revision || current.SourceDigest != snapshot.SourceDigest || current.SummaryRevision != snapshot.SummaryRevision || current.PublishedInvocationID != snapshot.PublishedInvocationID {
				return fail(model.ErrContextSummaryConflict)
			}
			snapshot = current
		}
		binding, err := service.ContextSummaryCheckpointBinding(engine.Cipher, runtime.Request.Scope, runtime.Request.Branch, snapshot)
		if err != nil {
			return fail(err)
		}
		c.Set(contextSummaryCheckpointBindingKey, binding)
		encoded, err := common.Marshal(result.Body)
		if err != nil {
			return fail(err)
		}
		out := contextSummaryV2GenerationResult{Raw: encoded, CoveredSourceFingerprints: result.CoveredSourceFingerprints, PendingSources: result.PendingSources}
		if generatedThisRun {
			if result.JobID == "" || snapshot.PublishedInvocationID == "" {
				return fail(model.ErrContextSummaryConflict)
			}
			invocation, readErr := engine.Store.Invocation(c.Request.Context(), runtime.Request.Scope, snapshot.PublishedInvocationID)
			if readErr != nil {
				return fail(readErr)
			}
			if invocation.JobID != result.JobID || invocation.Purpose != model.ContextSummaryAdvanced || invocation.BillingOwner != "platform" || invocation.State != "succeeded" || invocation.Producer.Kind != "signed_summary_receipt" || len(invocation.Producer.ReceiptDigest) != 64 || invocation.Producer.ActualModel != invocation.ActualModel || invocation.ActualModel != invocation.Model {
				return fail(model.ErrContextSummaryConflict)
			}
			out.PlatformFundingProof = &service.ContextSummaryPlatformFundingProof{
				Store: engine.Store, Scope: runtime.Request.Scope, Branch: runtime.Request.Branch, JobID: result.JobID,
				InvocationID: invocation.ID, LifecycleEpoch: snapshot.LifecycleEpoch,
				SnapshotID:     snapshot.ID,
				SourceRevision: snapshot.Revision, SourceDigest: snapshot.SourceDigest,
				SummaryRevision: snapshot.SummaryRevision,
			}
		} else if len(result.Invocations) == 0 {
			// A completed same-source Advanced result is reuse, never another
			// platform charge. The ordinary reuse settler will verify the durable
			// published job and release only this fresh outer reservation.
			c.Set(contextSummaryReuseKey, contextSummaryReuse{JobID: result.JobID, UserID: info.UserId})
			out.Usage = &dto.Usage{}
		} else {
			return fail(model.ErrContextSummaryConflict)
		}
		return out, nil
	}
	return generate, true, nil
}
