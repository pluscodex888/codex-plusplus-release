package model

import (
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/constant"
)

// ChannelSelectionOptions describes request-local failover, never API-key
// permissions. An attempted channel is not selected again in the same request.
type ChannelSelectionOptions struct {
	AttemptedIDs   map[int]bool
	CandidateCount *int
}

func IsGLMChannelFailoverModel(modelName string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(modelName)), "glm-")
}

// GLM uses self-hosted channels, then the international endpoint, then the
// domestic endpoint. Configured priority/weight still order each source tier.
// Resolve Coding Plan aliases exactly as the provider adaptor does.
func glmChannelSourceTier(channel *Channel) int {
	base := channel.GetBaseURL()
	if base == "" && channel.Type >= 0 && channel.Type < len(constant.ChannelBaseURLs) {
		base = constant.ChannelBaseURLs[channel.Type]
	}
	if plan, ok := constant.ChannelSpecialBases[base]; ok {
		base = plan.OpenAIBaseURL
	}
	endpoint, err := url.Parse(base)
	if err == nil {
		switch strings.ToLower(endpoint.Hostname()) {
		case "api.z.ai":
			return 1
		case "open.bigmodel.cn":
			return 2
		}
	}
	return 0
}
