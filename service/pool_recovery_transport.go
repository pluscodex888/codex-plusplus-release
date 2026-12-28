package service

import (
	"context"
	"net/http"
)

// Pool recovery may mint a fresh transport identity before it retries an
// unstarted request. Private provider-history sidecars can be bound to that
// identity as well; the channel owns the bytes and registers this callback
// after assembling the final physical request. The callback is deliberately
// request-scoped and never creates a new model or tool attempt.
type poolRecoveryTransportRefreshKey struct{}

type PoolRecoveryTransportRefresh func(*http.Request) error

func BindPoolRecoveryTransportRefresh(req *http.Request, refresh PoolRecoveryTransportRefresh) {
	if req == nil {
		return
	}
	*req = *req.WithContext(context.WithValue(req.Context(), poolRecoveryTransportRefreshKey{}, refresh))
}

func RefreshPoolRecoveryTransport(req *http.Request) error {
	if req == nil {
		return nil
	}
	refresh, _ := req.Context().Value(poolRecoveryTransportRefreshKey{}).(PoolRecoveryTransportRefresh)
	if refresh == nil {
		return nil
	}
	return refresh(req)
}
