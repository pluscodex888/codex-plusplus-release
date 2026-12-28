package operation_setting

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

type GLMFallbackRoute struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

type SmartSchedulingSetting struct {
	GLMGatewayEnabled bool `json:"glm_gateway_enabled"`
	// Enabled is the administrator-controlled master switch for automatic GPT
	// rate-limit fallback. It is deliberately independent from the GLM default
	// pool switch so manual GLM requests keep their existing behavior.
	Enabled               bool                        `json:"enabled"`
	GLMDefaultPoolEnabled bool                        `json:"glm_default_pool_enabled"`
	Routes                map[string]GLMFallbackRoute `json:"routes"`
}

var smartSchedulingSetting = SmartSchedulingSetting{
	// Keep automatic fallback opt-in until an administrator explicitly opens it.
	Enabled: false,
	// Keep the pool opt-in until an administrator has configured and tested a
	// Zhipu channel. Individual users still default to smart scheduling enabled.
	GLMDefaultPoolEnabled: false,
	Routes: map[string]GLMFallbackRoute{
		"xhigh":   {Model: "glm-5.3", Effort: "max"},
		"high":    {Model: "glm-5.3", Effort: "high"},
		"medium":  {Model: "glm-5.3-flash", Effort: "high"},
		"low":     {Model: "glm-5.3-flash", Effort: "high"},
		"default": {Model: "glm-5.3-flash", Effort: "high"},
	},
}

func init() { config.GlobalConfig.Register("smart_scheduling", &smartSchedulingSetting) }

// Updates are serialized by OptionMapRWMutex. Return a snapshot, not a mutable map.
func GetSmartSchedulingSetting() SmartSchedulingSetting {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	result := SmartSchedulingSetting{GLMGatewayEnabled: smartSchedulingSetting.GLMGatewayEnabled, Enabled: smartSchedulingSetting.Enabled, GLMDefaultPoolEnabled: smartSchedulingSetting.GLMDefaultPoolEnabled, Routes: make(map[string]GLMFallbackRoute)}
	for key, route := range smartSchedulingSetting.Routes {
		result.Routes[key] = route
	}
	return result
}

func IsGLM53(model string) bool { return model == "glm-5.3" || model == "glm-5.3-flash" }

// Flash remains on the existing official route when the gateway is disabled.
// GLM 5.3 is currently supplied only by the opt-in self-hosted gateway.
func IsGLMUserModelVisible(model string) bool {
	return model != "glm-5.3" || GetSmartSchedulingSetting().GLMGatewayEnabled
}

func ValidateGLMRoutes(raw string) error {
	var routes map[string]GLMFallbackRoute
	if err := common.UnmarshalJsonStr(raw, &routes); err != nil {
		return fmt.Errorf("invalid GLM routes JSON")
	}
	if len(routes) != 5 {
		return fmt.Errorf("GLM routes require xhigh, high, medium, low and default")
	}
	for _, key := range []string{"xhigh", "high", "medium", "low", "default"} {
		route, ok := routes[key]
		if !ok || !IsGLM53(route.Model) {
			return fmt.Errorf("invalid GLM model for %s", key)
		}
		if route.Effort != "low" && route.Effort != "high" && route.Effort != "max" {
			return fmt.Errorf("invalid GLM effort for %s", key)
		}
	}
	return nil
}

func (s SmartSchedulingSetting) Route(effort string) (GLMFallbackRoute, bool) {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "xhigh", "max":
		effort = "xhigh"
	case "high", "medium", "low":
		effort = strings.ToLower(strings.TrimSpace(effort))
	case "none", "minimal":
		effort = "low"
	default:
		effort = "default"
	}
	route, ok := s.Routes[effort]
	return route, ok && IsGLM53(route.Model) && (route.Effort == "low" || route.Effort == "high" || route.Effort == "max")
}
