package egress

import "net/http"

// The normal server binary intentionally has no native ABI dependency. An
// explicit cronet route fails closed instead of silently selecting Go TLS.
func newCronetTransport(Options) (http.RoundTripper, error) {
	return nil, &stageError{stage: "cronet_build_required"}
}
