package poolrouting

import (
	"errors"
	"net/http"
)

// Only exact fixed authority codes cross this boundary. Never use prefixes,
// account fields, arbitrary response text or a status alone to infer balance.
func knownBillingAuthorizationCode(code string) bool {
	switch code {
	case "insufficient_user_quota", "pool_stage_funding_unavailable",
		"pool_stage_original_token_model_forbidden", "pool_stage_token_model_forbidden",
		"pool_stage_fallback_disabled", "pool_stage_cross_pool_suspended",
		"pool_stage_price_revision_changed", "pool_stage_billing_model_mapping_unproven",
		"pool_stage_user_unavailable", "pool_stage_token_unavailable",
		"pool_stage_pricing_mode_not_supported", "pool_stage_invalid_group_ratio":
		return true
	}
	return false
}

func billingAuthorizationFailureCode(err error) string {
	var rpc *BillingRPCError
	if !errors.As(err, &rpc) || rpc == nil || rpc.Operation != "authorization" || !knownBillingAuthorizationCode(rpc.Code) {
		return "authorization_failed"
	}
	// Only the authority's explicit, pre-dispatch user-wallet rejection uses
	// this capacity code. A mismatched status remains an investigable failure.
	if rpc.Code == "insufficient_user_quota" && rpc.HTTPStatus != http.StatusForbidden {
		return "authorization_failed"
	}
	return rpc.Code
}
