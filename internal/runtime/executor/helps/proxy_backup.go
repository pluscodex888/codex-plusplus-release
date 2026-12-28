package helps

import (
	"context"
	"net/http"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/egress"
	coreauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
)

type proxyBackupContextKey struct{}
type proxyBackupHTTP struct {
	auth   *coreauth.Auth
	global string
	build  func(context.Context, *coreauth.Auth) *http.Client
}

// ProxyBackupHTTPClient preserves each provider's transport/fingerprint. The
// wrapper selects a route once per RoundTrip and never retries a sent request.
func ProxyBackupHTTPClient(ctx context.Context, cfg *config.Config, auth *coreauth.Auth, build func(context.Context, *coreauth.Auth) *http.Client) *http.Client {
	global := ""
	if cfg != nil {
		global = cfg.ProxyURL
	}
	if ctx != nil && ctx.Value(proxyBackupContextKey{}) != nil {
		return nil
	}
	if !coreauth.ProxyBackupEnabled(auth, global) {
		return nil
	}
	return &http.Client{Transport: &proxyBackupHTTP{auth: auth.Clone(), global: global, build: build}, CheckRedirect: egress.RedirectPolicy}
}

func (t *proxyBackupHTTP) RoundTrip(req *http.Request) (*http.Response, error) {
	auth, attempt := coreauth.SelectProxyBackup(t.auth, t.global)
	client := t.build(context.WithValue(req.Context(), proxyBackupContextKey{}, true), auth)
	response, err := client.Transport.RoundTrip(req)
	attempt.Observe(req.Context(), response != nil, err)
	return response, err
}
