package helps

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/egress"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/egress/nativewss"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
)

// NewGoogleHTTPClient keeps Google provider traffic on its existing client by
// default. A card-level native_wss=true opt-in selects a Chrome 133 uTLS
// transport and the caller must pair it with egress.GoogleBrowserUserAgent.
// The global Codex native-wss-default is intentionally not consulted here.
// OAuth refresh callers do not use this helper.
func NewGoogleHTTPClient(ctx context.Context, cfg *config.Config, auth *cliproxyauth.Auth, timeout time.Duration) *http.Client {
	if client := ProxyBackupHTTPClient(ctx, cfg, auth, func(next context.Context, selected *cliproxyauth.Auth) *http.Client {
		return NewGoogleHTTPClient(next, cfg, selected, timeout)
	}); client != nil {
		return client
	}
	client := NewProxyAwareHTTPClient(ctx, cfg, auth, timeout)
	if !GoogleNativeCardEnabled(auth) {
		return client
	}

	proxyURL := ""
	proxySource := "direct"
	if p := strings.TrimSpace(auth.ProxyURL); p != "" {
		proxyURL, proxySource = p, "auth"
	} else if cfg != nil && strings.TrimSpace(cfg.ProxyURL) != "" {
		proxyURL, proxySource = strings.TrimSpace(cfg.ProxyURL), "global"
	}
	transport, errTransport := egress.New(egress.Options{
		Profile:     egress.Chrome133,
		ProxyURL:    proxyURL,
		ProxySource: proxySource,
		Scope:       auth.ID,
	})
	if errTransport != nil {
		// A card-level native request must not silently fall back to Go TLS.
		client.Transport = failedRoundTripper{err: fmt.Errorf("google native egress: %w", errTransport)}
		return client
	}
	client.Transport = googleIdentityRoundTripper{base: transport, userAgent: egress.GoogleBrowserUserAgent}
	return ObservePoolHTTPClient(ctx, client, auth)
}

// GoogleNativeCardEnabled is deliberately card-scoped. The global
// native-wss-default is a Codex policy and must not silently change Google
// OAuth/API traffic.
func GoogleNativeCardEnabled(auth *cliproxyauth.Auth) bool {
	return auth != nil && nativewss.NativeWSSCardEnabledWithMetadata(auth.Attributes, auth.Metadata)
}

// GoogleCardUserAgent returns the UA that belongs to the Google native profile.
// An empty result keeps the provider's existing application identity.
func GoogleCardUserAgent(auth *cliproxyauth.Auth) string {
	if GoogleNativeCardEnabled(auth) {
		return egress.GoogleBrowserUserAgent
	}
	return ""
}

type failedRoundTripper struct{ err error }

func (t failedRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, t.err
}

type googleIdentityRoundTripper struct {
	base      http.RoundTripper
	userAgent string
}

func (t googleIdentityRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, fmt.Errorf("google native egress: nil request")
	}
	clone := req.Clone(req.Context())
	clone.Header = req.Header.Clone()
	clone.Header.Set("User-Agent", t.userAgent)
	return t.base.RoundTrip(clone)
}
