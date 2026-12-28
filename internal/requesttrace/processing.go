package requesttrace

import (
	"context"
	"sync"
	"time"
)

// ProcessingStage is a closed set: no payload, URL, model, or error text is logged.
type ProcessingStage uint8

const (
	AuditResponse ProcessingStage = iota + 1
	PublishUsage
	TranslateResponse
	CloseUpstreamBody
	FinishEvaluation
	RecordAuthResult
	ResponseInterceptors
	WriteDownstream
	ReleaseAuthLease
	SelectAuth
	RecordGatewayStatistics
	GLMOfficialFallback
)

func (s ProcessingStage) name() string {
	switch s {
	case AuditResponse:
		return "audit_response"
	case PublishUsage:
		return "publish_usage"
	case TranslateResponse:
		return "translate_response"
	case CloseUpstreamBody:
		return "close_upstream_body"
	case FinishEvaluation:
		return "finish_evaluation"
	case RecordAuthResult:
		return "record_auth_result"
	case ResponseInterceptors:
		return "response_interceptors"
	case WriteDownstream:
		return "write_downstream"
	case ReleaseAuthLease:
		return "release_auth_lease"
	case SelectAuth:
		return "select_auth"
	case RecordGatewayStatistics:
		return "record_gateway_statistics"
	case GLMOfficialFallback:
		return "glm_official_fallback"
	default:
		return ""
	}
}

// Inherit carries diagnostics only. The destination keeps its cancellation,
// deadline, values, and any trace it already owns.
func Inherit(ctx, parent context.Context) context.Context {
	if ctx == nil || Get(ctx) != nil || Get(parent) == nil {
		return ctx
	}
	return context.WithValue(ctx, key{}, Get(parent))
}

// BeginStage distinguishes response processing from transport EOF. Completion
// here is not a business-success signal. Start-emission overhead is measured
// separately so a slow diagnostic sink is not charged to the operation.
func BeginStage(ctx context.Context, stage ProcessingStage) func(error) {
	t := Get(ctx)
	name := stage.name()
	if t == nil || name == "" {
		return func(error) {}
	}
	emitStarted := time.Now()
	t.Event("processing_start", map[string]any{"phase": name})
	started := time.Now()
	emitMicros := started.Sub(emitStarted).Microseconds()
	var once sync.Once
	return func(err error) {
		once.Do(func() {
			ended := time.Now()
			reason := "none"
			if err != nil {
				reason = "operation_error"
			}
			if ctx.Err() != nil {
				reason = Reason(ctx, ctx.Err())
			}
			t.Event("processing_end", map[string]any{
				"phase": name, "operation_error": err != nil, "reason": reason,
				"operation_us":  ended.Sub(started).Microseconds(),
				"start_emit_us": emitMicros, "operation_ended_at": ended.UTC().Format(time.RFC3339Nano),
			})
		})
	}
}
