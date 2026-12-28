package service

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"strings"
)

// GLMGatewayChannel is a fixed internal hop, not a competing official channel.
// The CLI owns the single same-model official fallback for this request.
func GLMGatewayChannel(param *RetryParam) (*model.Channel, error) {
	if !operation_setting.IsGLM53(param.ModelName) || !operation_setting.GetSmartSchedulingSetting().GLMGatewayEnabled {
		return nil, errors.New("GLM gateway is not enabled")
	}
	if param.GetRetry() > 0 {
		return nil, errors.New("GLM gateway route has already been attempted")
	}
	channels, err := model.GetAllChannels(0, 0, true, true)
	if err != nil {
		return nil, err
	}
	var selected *model.Channel
	for _, ch := range channels {
		if ch.Status != common.ChannelStatusEnabled || ValidateTimedPoolChannel(ch) != nil {
			continue
		}
		for _, name := range ch.GetModels() {
			if strings.TrimSpace(name) != param.ModelName {
				continue
			}
			if selected != nil {
				return nil, errors.New("multiple CLI channels expose this GLM gateway model; configure one authoritative channel")
			}
			selected = ch
			break
		}
	}
	if selected == nil {
		return nil, errors.New("no configured internal CLI channel exposes this GLM gateway model")
	}
	if param.Ctx != nil {
		param.Ctx.Set("glm_channel_attempt_limit", 1)
	}
	return selected, nil
}
