package requesttrace

import (
	"context"
	"net/http"
)

type beforeAttemptKey struct{}
type beforeAttemptObserver func(*http.Request, string)

// WithBeforeAttempt installs an in-process observation for this request. It is
// not an HTTP capability or permission. The existing transport invokes it with
// its freshly allocated attempt ID and actual request immediately before the
// original RoundTrip. Redirects therefore cannot inherit a prior body's proof.
// No observer runs when this request has no trace/attempt ledger.
func WithBeforeAttempt(ctx context.Context, observe func(*http.Request, string)) context.Context {
	return context.WithValue(ctx, beforeAttemptKey{}, beforeAttemptObserver(observe))
}

func observeBeforeAttempt(req *http.Request, attemptID string) {
	// An observation cannot turn a valid model dispatch into an application
	// failure. Record only a fixed reason; panic payloads may contain secrets.
	defer func() {
		if recover() != nil {
			Get(req.Context()).Event("request_observer_unproven", map[string]any{"attempt_id": attemptID, "reason": "observer_panicked"})
		}
	}()
	if observer, ok := req.Context().Value(beforeAttemptKey{}).(beforeAttemptObserver); ok && observer != nil {
		observer(req, attemptID)
	}
}
