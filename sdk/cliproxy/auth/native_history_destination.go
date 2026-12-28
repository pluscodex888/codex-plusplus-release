package auth

import (
	"errors"
	"net/http"
)

// Created only after a physical destination cannot consume unchanged native
// history and before its executor is called. Another credential on that same
// destination cannot help; a later configured native destination can. This is
// not permission to discard history, add a route, or replay committed output.
type nativeHistoryDestinationUnavailable struct{ cause error }

func (e *nativeHistoryDestinationUnavailable) Error() string { return e.cause.Error() }
func (e *nativeHistoryDestinationUnavailable) Unwrap() error { return e.cause }
func (*nativeHistoryDestinationUnavailable) StatusCode() int { return http.StatusBadRequest }
func (*nativeHistoryDestinationUnavailable) NoReplay() bool  { return true }
func (e *nativeHistoryDestinationUnavailable) Headers() http.Header {
	if h, ok := e.cause.(interface{ Headers() http.Header }); ok {
		return h.Headers()
	}
	return nil
}

func nextConfiguredNativeHistoryTarget(err error) bool {
	for err != nil {
		if _, ok := err.(*nativeHistoryDestinationUnavailable); ok {
			return true
		}
		// A later accepted/ambiguous handoff wrapper must remain terminal even
		// if it retains a historical local failure as its cause.
		if boundary, ok := err.(interface{ NoReplay() bool }); ok && boundary.NoReplay() {
			return false
		}
		err = errors.Unwrap(err)
	}
	return false
}

func nativeHistoryStopsConfiguredChain(err error) bool {
	return nativeHistoryProjectionRejected(err) && !nextConfiguredNativeHistoryTarget(err)
}
