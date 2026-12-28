package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// TeamAssistantOfficialGLM selects the ordinary official-provider route only
// from server-created planner or authorized role observers. Request metadata,
// headers and client role labels are never authority for this decision.
func TeamAssistantOfficialGLM(ctx context.Context, modelName string) bool {
	if ctx == nil || modelName != "glm-5.3-flash" {
		return false
	}
	if TeamAssistantRelayProofAllowsOfficial(ctx, modelName) {
		return true
	}
	if planner := TeamPlannerRelayFromContext(ctx); planner != nil {
		// TeamPlannerService.Prepare verifies the frozen base assistant role;
		// expert decomposition is a separate grant-backed TeamRoleRelay task.
		return planner.Attempt.Model == modelName && planner.Attempt.ReasoningEffort == "high"
	}
	role := TeamRoleRelayFromContext(ctx)
	return role != nil && role.Authorization != nil &&
		role.Authorization.Task.RoleKey == model.TeamRoleAssistant &&
		role.Authorization.Task.Model == modelName && role.Authorization.Task.ReasoningEffort == "high"
}

// Only server-authenticated assistant execution can bypass the gateway.
// Public metadata is consumed for compatibility, never promoted to authority.
func GLMOfficialRouteRequested(ctx context.Context) bool {
	return TeamAssistantOfficialGLM(ctx, "glm-5.3-flash")
}

// ConsumeGLMOfficialRoutePreference leaves every byte alone when absent. The
// control key and its empty container are removed; history and other metadata
// stay intact. The returned bool means consumed, not authorized.
func ConsumeGLMOfficialRoutePreference(raw []byte) ([]byte, bool, error) {
	const key = "aiopentool_provider_route"
	var route, metadata, modelName gjson.Result
	var models, metadataObjects, routes int
	gjson.ParseBytes(raw).ForEach(func(k, v gjson.Result) bool {
		switch k.String() {
		case "model":
			models++
			modelName = v
		case "metadata":
			metadataObjects++
			metadata = v
			if v.IsObject() {
				v.ForEach(func(mk, mv gjson.Result) bool {
					if mk.String() == key {
						routes++
						route = mv
					}
					return true
				})
			}
		}
		return true
	})
	if routes == 0 {
		return raw, false, nil
	}
	invalid := errors.New("metadata.aiopentool_provider_route requires one glm_official value and canonical model glm-5.3-flash without duplicate keys")
	if !gjson.ValidBytes(raw) || models != 1 || metadataObjects != 1 || routes != 1 ||
		modelName.Type != gjson.String || modelName.String() != "glm-5.3-flash" ||
		route.Type != gjson.String || route.String() != "glm_official" ||
		common.ValidateJSONNoDuplicateObjectKeys([]byte(metadata.Raw)) != nil {
		return raw, false, invalid
	}
	cleaned, err := sjson.DeleteBytes(raw, "metadata."+key)
	if err == nil && len(gjson.GetBytes(cleaned, "metadata").Map()) == 0 {
		// Do not send a control-only empty object into the ordinary Chat bridge,
		// which intentionally rejects unsupported non-control metadata.
		cleaned, err = sjson.DeleteBytes(cleaned, "metadata")
	}
	return cleaned, err == nil, err
}
