package executor

import (
	"bytes"
	"context"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/serverassistant"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/thinking"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v7/sdk/translator"
	"github.com/tidwall/sjson"
)

func (e *CodexExecutor) executeServerAssistantCompact(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (resp cliproxyexecutor.Response, handled bool, err error) {
	if auth == nil {
		return resp, false, nil
	}
	card := serverassistant.CardConfigFromMetadata(auth.Metadata, auth.Attributes)
	if !card.Enabled {
		return resp, false, nil
	}
	// The selected assistant remains the sole model identity. Native compact is
	// a separate non-stream operation; it must never fall through to card egress.
	if opts.Stream || opts.SourceFormat != sdktranslator.FormatOpenAIResponse {
		return resp, true, &serverassistant.ReplyError{Code: "server_assistant_compact_input_invalid", Stage: "input", Outcome: "not_started"}
	}
	model := thinking.ParseSuffix(req.Model).ModelName
	reporter := helps.NewExecutorUsageReporter(ctx, e, model, auth)
	defer reporter.TrackFailure(ctx, &err)
	body := bytes.Clone(req.Payload)
	body, err = sjson.SetBytes(body, "model", model)
	if err != nil {
		return resp, true, &serverassistant.ReplyError{Code: "server_assistant_compact_input_invalid", Stage: "input", Outcome: "not_started", Cause: err}
	}
	body, _ = sjson.DeleteBytes(body, "stream")
	body = normalizeCodexInstructions(body)
	reporter.ObserveUpstreamSession(opts.Headers, body)
	reply, err := serverassistant.OpenCompact(ctx, card, body)
	if err != nil {
		return resp, true, err
	}
	helps.RecordAPIResponseMetadata(ctx, e.cfg, reply.StatusCode, reply.Headers)
	// Native checkpoints can contain protected history. This dedicated path logs
	// metadata only; the original reply bytes still reach the caller and billing.
	reporter.Publish(ctx, helps.ParseOpenAIUsage(reply.Body))
	reporter.EnsurePublished(ctx)
	return cliproxyexecutor.Response{Payload: reply.Body, Headers: reply.Headers}, true, nil
}
