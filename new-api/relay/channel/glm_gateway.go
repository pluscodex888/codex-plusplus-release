package channel

import (
	"fmt"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"net/url"
)

func glmGatewayRequestURL(raw string, info *relaycommon.RelayInfo) (string, error) {
	if info == nil || !info.GLMGatewayRequested || !operation_setting.IsGLM53(info.OriginModelName) {
		return raw, nil
	}
	if !isInternalCLIProxyTarget(raw) {
		return "", fmt.Errorf("GLM gateway requires the configured internal CLI channel")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	prefix := "/v1/glm-gateway/"
	if info.GLMGatewayPrivateRound {
		prefix += "private-round/"
	}
	switch u.Path {
	case "/v1/responses":
		u.Path = prefix + "responses"
	case "/v1/chat/completions":
		u.Path = prefix + "chat/completions"
	default:
		return "", fmt.Errorf("unsupported GLM gateway request path")
	}
	return u.String(), nil
}
