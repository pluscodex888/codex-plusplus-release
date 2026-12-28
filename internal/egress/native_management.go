package egress

import "net/http"

// NewNativeTransport exposes the pinned native transport to management paths
// that must present the same identity as production egress.
//
// The caller owns the decision of which requests require the native stack. A
// returned error means the pinned asset is unavailable or invalid; callers must
// fail closed rather than silently downgrade to the Go TLS stack.
func NewNativeTransport(opts Options) (http.RoundTripper, error) {
	if opts.NativeLibrary == "" {
		opts.NativeLibrary = ReleaseCronetLibrary()
	}
	if opts.Profile == "" {
		opts.Profile = Cronet150
	}
	return newCronetTransport(opts)
}
