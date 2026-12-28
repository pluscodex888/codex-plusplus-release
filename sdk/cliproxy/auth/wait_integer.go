package auth

import (
	"bytes"
	"context"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/serverassistant"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/summarywire"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/waitcompat"
	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
)

// applyPhysicalWaitIntegerRequest runs after history/evaluation preparation but before namespace
// flattening or provider translation, with that attempt's unprojected input.
// The returned receipt is local request-schema evidence, not a response ACK.
func applyPhysicalWaitIntegerRequest(req ce.Request, opts ce.Options) (ce.Request, ce.Options, waitcompat.RequestReceipt) {
	negotiated := waitcompat.FromMetadata(opts.Metadata)
	if opts.Alt != "" || opts.Headers.Get(summarywire.RequestHeader) != "" {
		negotiated = nil
	}
	// Private feature headers must not escape even on an unsupported format.
	if opts.Headers != nil {
		opts.Headers = opts.Headers.Clone()
		waitcompat.Clear(opts.Headers)
	}
	if negotiated != nil && opts.SourceFormat.String() == "openai" {
		if receipt, ok := waitcompat.PreparedChatReceipt(opts.Metadata, req.Payload); ok {
			return req, opts, receipt
		}
	}
	body, receipt := waitcompat.ProjectRequest(req.Payload, negotiated, opts.SourceFormat.String())
	opts.Metadata = waitcompat.WithFinalRequestPlan(opts.Metadata, req.Payload, body, negotiated)
	if receipt.Changed {
		req.Payload = body
		// Executors use this derived copy for this attempt's translation. The
		// caller's immutable ingress and any other attempt remain untouched.
		opts.OriginalRequest = bytes.Clone(body)
	}
	return req, opts, receipt
}

// The selected assistant card consumes Envelope.raw independently. Its raw
// handoff is the only projection owner; merely carrying an envelope does not
// authorize skipping ordinary cards in the same configured chain.
func applySelectedWaitIntegerRequest(ctx context.Context, selected *Auth, req ce.Request, opts ce.Options) (ce.Request, ce.Options) {
	if selected != nil && serverassistant.CardConfigFromMetadata(selected.Metadata, selected.Attributes).Enabled {
		if opts.Headers != nil {
			opts.Headers = opts.Headers.Clone()
			waitcompat.Clear(opts.Headers)
		}
		return req, opts
	}
	projected, next, receipt := applyPhysicalWaitIntegerRequest(req, opts)
	if waitcompat.FromMetadata(opts.Metadata) != nil {
		waitcompat.Observe(ctx, receipt, "ordinary_attempt")
	}
	return projected, next
}
