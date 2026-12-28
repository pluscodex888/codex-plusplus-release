package relay

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

type ContextSummaryNativeDualRoundSpec struct {
	// RequestID is the durable native-cycle invocation, never the outer ID.
	RequestID string
	// These values describe material provenance, not a model quality claim.
	// Legacy "full" remains accepted alongside the v5 source-quality names.
	SourceQuality string
	// BeforeSend is the legacy reservation callback before relay admission.
	// V5 instead supplies BeforeDispatch, at the final prepared HTTP boundary.
	// Exactly one mode is allowed; a final callback never calls BeforeSend.
	BeforeSend       func() error
	BeforeDispatch   func(context.Context, string) error
	DispatchMaxBytes int64
	Observer         func([]byte, bool)
	// Optional request-local capture of the actual final credential domain.
	// This is not permission to reuse an older opaque window.
	NativeCredentials *service.ClientHistoryNativeCredentialSpec
	PoolNative        *service.ClientHistoryPoolNativeSpec
	// Observe the actual child offer only inside its final dispatch guard.
	// This is a signed remote requirement, not an observed final account.
	PoolDispatchObserver func(service.ClientHistoryPoolNativeDispatchEvidence)
}

type ContextSummaryNativeDualRoundResult struct {
	RawResponse, Input []byte
	Usage              *dto.Usage
	Producer           service.ContextSummaryProducerIdentity
	Info               *relaycommon.RelayInfo
	SourceQuality      string
	// Dispatched means the durable claim was consumed. Attempted additionally
	// records a crossed adaptor boundary or an uncertain durable mark; neither
	// proves that the provider executed successfully.
	Dispatched, Attempted, BillingConfirmed bool
	NativeCredentials                       *service.ClientHistoryNativeEvidence
	PoolNative                              *service.ClientHistoryPoolNativeEvidence
}

type nativeDualRoundDependencies struct {
	round      func(*gin.Context, *relaycommon.RelayInfo) *types.NewAPIError
	estimate   func(*gin.Context, *types.TokenCountMeta, *relaycommon.RelayInfo) (int, error)
	beginPool  func(*relaycommon.RelayInfo, *relaycommon.RelayInfo) (bool, error)
	price      func(*gin.Context, *relaycommon.RelayInfo, int, *types.TokenCountMeta) (types.PriceData, error)
	preconsume func(*gin.Context, int, *relaycommon.RelayInfo) *types.NewAPIError
	settle     func(*gin.Context, *relaycommon.RelayInfo, *dto.Usage) error
	producer   func(*relaycommon.RelayInfo) (service.ContextSummaryProducerIdentity, error)
}

// RunContextSummaryNativeDualRound performs only the independently authorized
// user-paid native call. The caller owns cycle deduplication, archive publication
// and selection of the generic fallback. It never writes a client response.
func RunContextSummaryNativeDualRound(c *gin.Context, parent *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, spec ContextSummaryNativeDualRoundSpec) (ContextSummaryNativeDualRoundResult, *types.NewAPIError) {
	return runContextSummaryNativeDualRoundUsing(c, parent, request, spec, nativeDualRoundDependencies{
		round: ResponsesHelper, estimate: service.EstimateRequestToken,
		beginPool: service.BeginPoolNativeCompactRound, price: helper.ModelPriceHelper,
		preconsume: service.PreConsumeBilling, settle: settleNativeDualUsage,
		producer: service.ContextSummaryProducerIdentityForRelay,
	})
}

func runContextSummaryNativeDualRoundUsing(c *gin.Context, parent *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, spec ContextSummaryNativeDualRoundSpec, deps nativeDualRoundDependencies) (result ContextSummaryNativeDualRoundResult, failure *types.NewAPIError) {
	result.SourceQuality = spec.SourceQuality
	fail := func(err error, code string) *types.NewAPIError {
		return types.NewErrorWithStatusCode(err, types.ErrorCode(code), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	finalDispatch := spec.BeforeDispatch != nil
	validQuality := spec.SourceQuality == "full" || spec.SourceQuality == "full_source" || spec.SourceQuality == "mixed" || spec.SourceQuality == "native_plus_delta" || spec.SourceQuality == "summary_only"
	if c == nil || c.Request == nil || parent == nil || request == nil || parent.UserId <= 0 ||
		spec.RequestID == "" || spec.RequestID == parent.RequestId || strings.TrimSpace(spec.RequestID) != spec.RequestID || len(spec.RequestID) > 128 ||
		(spec.BeforeSend != nil) == finalDispatch || (finalDispatch && (spec.DispatchMaxBytes <= 0 || spec.DispatchMaxBytes > 64<<20)) || (!finalDispatch && spec.DispatchMaxBytes != 0) ||
		(spec.PoolDispatchObserver != nil && (!finalDispatch || spec.PoolNative == nil)) ||
		!validQuality || c.GetBool(contextCompactionNativeRound) {
		return result, fail(errors.New("invalid native child invocation"), "context_summary_native_child_invalid")
	}
	if err := c.Request.Context().Err(); err != nil {
		return result, fail(err, "context_compaction_interrupted")
	}
	child, next, state := newContextSummaryPaidChild(c, parent, spec.RequestID)
	child.Request.URL.Path = "/v1/responses/compact"
	child.Set(contextCompactionNativeRound, true)
	next.ContextSummaryResponseObserver = spec.Observer
	next.RelayMode, next.RelayFormat, next.RequestURLPath = relayconstant.RelayModeResponsesCompact, types.RelayFormatOpenAIResponsesCompaction, "/v1/responses/compact"
	// The compact derivative preserves the existing price override semantics;
	// the request model itself remains the exact selected upstream model.
	next.OriginModelName = ratio_setting.WithCompactModelSuffix(parent.OriginModelName)
	next.Request = &dto.OpenAIResponsesCompactionRequest{Model: request.Model, Input: append([]byte(nil), request.Input...), Instructions: append([]byte(nil), request.Instructions...), PreviousResponseID: request.PreviousResponseID}
	meta := next.Request.GetTokenCountMeta()
	tokens, err := deps.estimate(child, meta, next)
	if err != nil {
		return result, fail(err, "context_summary_native_estimate_failed")
	}
	next.SetEstimatePromptTokens(tokens)
	pooled, err := deps.beginPool(parent, next)
	if err != nil {
		return result, fail(err, "context_summary_native_billing_admission_failed")
	}
	if !pooled {
		price, priceErr := deps.price(child, next, tokens, meta)
		if priceErr != nil {
			return result, fail(priceErr, "context_summary_native_price_failed")
		}
		if !price.FreeModel {
			if preErr := deps.preconsume(child, price.QuotaToPreConsume, next); preErr != nil {
				return result, preErr
			}
		}
	}
	result.Info = next
	var actualContext *gin.Context
	roundEntered := false
	round, roundErr := runNativeCompactionRoundUsing(child, next, request, contextCompactionDependencies{
		round: func(roundContext *gin.Context, actual *relaycommon.RelayInfo) *types.NewAPIError {
			actualContext = roundContext
			if spec.PoolNative != nil {
				poolSpec := *spec.PoolNative
				poolSpec.RequestID = spec.RequestID
				poolSpec.ProjectNative = nil
				_ = service.InstallClientHistoryPoolNative(roundContext, poolSpec)
			}
			if spec.NativeCredentials != nil {
				credentials := *spec.NativeCredentials
				credentials.RequestID = spec.RequestID
				credentials.Project = nil // Capture this child's own physical call.
				_ = service.InstallClientHistoryNativeCredentials(roundContext, credentials)
			}
			if finalDispatch {
				// The pure round has already cleared inherited private state. Only
				// its exact child may spend this independently reserved invocation.
				if dispatchErr := service.InstallClientHistoryDispatchGuard(roundContext, spec.RequestID, spec.DispatchMaxBytes, func(ctx context.Context, digest string) error {
					if spec.PoolDispatchObserver != nil {
						if proof, ok := service.ClientHistoryPoolNativeDispatch(roundContext, actual); ok {
							spec.PoolDispatchObserver(proof)
						}
					}
					if err := spec.BeforeDispatch(ctx, digest); err != nil {
						return err
					}
					result.Dispatched = true
					return nil
				}); dispatchErr != nil {
					return fail(dispatchErr, "context_summary_native_dispatch_rejected")
				}
			} else {
				if dispatchErr := spec.BeforeSend(); dispatchErr != nil {
					return fail(dispatchErr, "context_summary_native_dispatch_rejected")
				}
				result.Dispatched = true
			}
			roundEntered = true
			return deps.round(roundContext, actual)
		},
	})
	result.RawResponse, result.Input, result.Usage = round.RawResponse, round.Input, round.Usage
	if round.Info != nil {
		result.Info = round.Info
	}
	// A mark may have committed despite an error. It must not become an
	// automatic refund/retry merely because no HTTP response was observed.
	result.Attempted = state.attempted || (roundEntered && !state.entered)
	if finalDispatch && actualContext != nil {
		result.Attempted = result.Attempted || service.ClientHistoryDispatchMarkStarted(actualContext)
	}
	if actualContext != nil {
		if evidence, ok := service.ClientHistoryNativeCredentialEvidence(actualContext, spec.RequestID); ok {
			result.NativeCredentials = &evidence
		}
	}
	// Pay measured work even when the returned native window is unusable. Only
	// proven pre-dispatch rejection refunds a fresh reservation; unknown is not
	// treated as a free retry and never touches the outer transaction.
	if result.Usage != nil {
		if err = deps.settle(child, result.Info, result.Usage); err != nil {
			return result, fail(err, "context_summary_native_settlement_failed")
		}
		result.BillingConfirmed = true
	} else if !result.Attempted && result.Info.Billing != nil {
		result.Info.Billing.Refund(child)
	}
	if roundErr != nil {
		return result, roundErr
	}
	if finalDispatch && !result.Dispatched {
		return result, fail(errors.New("native child final dispatch was not authorized"), "context_summary_native_dispatch_unconfirmed")
	}
	result.Producer, err = deps.producer(result.Info)
	if err != nil || !result.BillingConfirmed {
		if err == nil {
			err = errors.New("native billing confirmation missing")
		}
		return result, fail(err, "context_summary_native_producer_unconfirmed")
	}
	if result.Producer.Kind == "newapi_route" && result.Producer.ProviderID == "" {
		// A configured route identity is useful provenance but is not a claim
		// that different credentials behind that route share opaque state.
		result.Producer.ProviderID = strconv.Itoa(result.Info.ChannelId)
	}
	if actualContext != nil {
		if proof, ok := service.ClientHistoryPoolNativeReceipt(actualContext, result.Info, result.RawResponse); ok {
			result.PoolNative = &proof
		}
	}
	return result, nil
}

func settleNativeDualUsage(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) error {
	return settleContextSummaryChildUsage(c, info, usage, "native")
}
