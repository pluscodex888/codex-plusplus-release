package nativewss

// NativeProfileID and NativeChromiumVersion identify the pinned Chromium
// profile used by the native WebSocket helper.
//
// This is the only place this package states a browser version. Everything the
// helper presents on the wire — the engine profile id and the request
// User-Agent — is derived from NativeChromiumVersion through deriveNativeProfile,
// and ResolveNativeProfile refuses to start the dialer when the verified helper
// artifact does not actually carry this version:
//
//	declaration      -> wire identity (derived, one source)
//	artifact version -> must equal the declaration, checked before the engine starts
//
// The HTTP/Cronet profile declares its own version in the parent package,
// because native HTTP and native WSS are independently updated assets.
const (
	NativeProfileID                 = "chromium-third-party-v143"
	NativeChromiumVersion           = "143.0.7499.109"
	NativeCodexCLIFallbackUserAgent = "codex-tui/0.135.0 (Mac OS 26.5.0; arm64) iTerm.app/3.6.10 (codex-tui; 0.135.0)"
)

// NativeUserAgent is the application/browser identity paired with the native
// WSS profile. It is platform-specific because the helper is built per platform,
// and it never claims the newer Cronet HTTP version.
func NativeUserAgent() string {
	return deriveNativeProfile(NativeChromiumVersion).UserAgent
}

// NativeProfileIDFor returns the engine profile id for a declared Chromium
// version. Callers that already hold a resolved profile should use that instead
// of re-deriving one from a bare constant.
func NativeProfileIDFor(version string) string {
	return deriveNativeProfile(version).ID
}
