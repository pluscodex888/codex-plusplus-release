package auth

import (
	"bytes"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/modelidentity"
	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
)

// applyPhysicalModelIdentity runs only once the physical model is final, after
// alias resolution and evaluation. Each attempt passes its own unprojected
// request; early protocol/history preparation must not call this helper.
func applyPhysicalModelIdentity(req ce.Request, opts ce.Options) (ce.Request, ce.Options) {
	if opts.Alt != "" {
		return req, opts
	}
	negotiated := modelidentity.FromMetadata(opts.Metadata)
	if negotiated == nil {
		return req, opts
	}
	projected, err := modelidentity.ProjectForFormat(req.Payload, negotiated, req.Model, opts.SourceFormat.String())
	if err != nil || bytes.Equal(projected, req.Payload) {
		// This is an optional presentation hint, never an admission gate.
		return req, opts
	}
	req.Payload = projected
	opts.OriginalRequest = bytes.Clone(projected)
	return req, opts
}
