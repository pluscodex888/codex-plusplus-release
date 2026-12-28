package helps

import (
	"context"
	"net/http"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/nativehistory"
)

func PrepareClientDual(ctx context.Context, req *http.Request, auditBody []byte) ([]byte, bool, error) {
	wire, prepared := nativehistory.ApplyClientDualAttempt(ctx, req, true)
	if err := nativehistory.CheckClientDualRequiredDomain(ctx); err != nil {
		return auditBody, false, err
	}
	if !prepared {
		return auditBody, false, nil
	}
	return wire, true, nil
}

func ClientDualHTTPClient(client *http.Client, prepared bool) *http.Client {
	if !prepared || client == nil {
		return client
	}
	copy := *client
	copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &copy
}
