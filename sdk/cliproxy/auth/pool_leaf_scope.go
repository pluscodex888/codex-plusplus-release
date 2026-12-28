package auth

import (
	"context"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
)

type poolLeafScopeKey struct{}
type poolLeafScope struct {
	stage        poolrouting.Stage
	executor     string
	authIDs      map[string]bool
	fingerprint  string
	recoveryOnly bool
}

func poolLeafScopeFromContext(ctx context.Context) *poolLeafScope {
	if ctx == nil {
		return nil
	}
	scope, _ := ctx.Value(poolLeafScopeKey{}).(*poolLeafScope)
	return scope
}

func poolLeafVirtual(ctx context.Context) bool {
	scope := poolLeafScopeFromContext(ctx)
	return scope != nil && scope.stage.Pool == poolrouting.Virtual
}

// This filter runs before either scheduler concurrency or admission leases.
// Only an internal typed context can select a pool; JSON/header pins cannot.
func poolLeafCandidateAllowed(ctx context.Context, a *Auth) bool {
	if route := requestImageRoute(ctx); route != nil && !route.permitsAuth(a) {
		return false
	}
	if IsContextSummaryRequest(ctx) && (a == nil || EvaluationEnabled(a) || SchedulingLocked(a) || TimedPoolMember(a)) {
		return false
	}
	scope := poolLeafScopeFromContext(ctx)
	if scope == nil {
		return true
	}
	if a == nil {
		return false
	}
	if executorKeyFromAuth(a) != scope.executor {
		return false
	}
	switch scope.stage.Pool {
	case poolrouting.Owned:
		return poolAdmissionOwnedSource(a)
	case poolrouting.Virtual:
		return IsConfigAPIKeyAuth(a) && a.Attributes["pool_provider_id"] == scope.stage.ProviderID && scope.authIDs[a.ID] && scope.fingerprint != "" && a.Attributes["pool_provider_fingerprint"] == scope.fingerprint
	default:
		return false
	}
}
