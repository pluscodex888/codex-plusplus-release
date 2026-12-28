package nativehistory

import (
	"context"
	"crypto/hmac"
	"net/http"
)

// ErrClientDualRequiredDomain is local, before provider dispatch. It must not
// be reported as an upstream account failure or as a completed compact call.
var ErrClientDualRequiredDomain = &ClientDualRequiredDomainError{}

type ClientDualRequiredDomainError struct{}

func (*ClientDualRequiredDomainError) Error() string {
	return `{"error":{"type":"invalid_request_error","code":"client_native_required_domain_unavailable","message":"The final credential cannot prove the required native-compaction domain; no provider request was sent."}}`
}
func (*ClientDualRequiredDomainError) StatusCode() int { return http.StatusBadRequest }

func ClientDualRequiresDomain(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	a, _ := ctx.Value(clientDualAttemptKey{}).(*ClientDualAttempt)
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.verified != nil && a.verified.claims.RequireDomain != ""
}

// CheckClientDualRequiredDomain follows ApplyClientDualAttempt at the final
// send boundary. Failed preparation cannot degrade a mandatory rebind into an
// ordinary common request. Empty requirements preserve the old optional path.
func CheckClientDualRequiredDomain(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	a, _ := ctx.Value(clientDualAttemptKey{}).(*ClientDualAttempt)
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.verified == nil || a.verified.claims.RequireDomain == "" {
		return nil
	}
	if a.final == nil || !hmac.Equal([]byte(a.verified.claims.RequireDomain), []byte(a.final.meta.Domain)) {
		return ErrClientDualRequiredDomain
	}
	return nil
}
