package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"strconv"
)

type RetryParam struct {
	Ctx          *gin.Context
	TokenGroup   string
	ModelName    string
	RequestPath  string
	Retry        *int
	resetNextTry bool
}

func (p *RetryParam) GetRetry() int {
	if p.Retry == nil {
		return 0
	}
	return *p.Retry
}

func (p *RetryParam) SetRetry(retry int) {
	p.Retry = &retry
}

func (p *RetryParam) IncreaseRetry() {
	if p.resetNextTry {
		p.resetNextTry = false
		return
	}
	if p.Retry == nil {
		p.Retry = new(int)
	}
	*p.Retry++
}

func (p *RetryParam) ResetRetryNextTry() {
	p.resetNextTry = true
}

// CacheGetRandomSatisfiedChannel tries to get a random channel that satisfies the requirements.
// Pool selection is server-owned: every enabled pool is eligible and the
// returned group is used only as billing metadata for the selected channel.
func CacheGetRandomSatisfiedChannel(param *RetryParam) (*model.Channel, string, error) {
	if param.Ctx != nil {
		if channel, handled, err := TimedPoolChannel(param.Ctx, param.ModelName); handled {
			return channel, "timed", err
		}
	}
	if param.Ctx != nil && param.Ctx.GetBool("glm_gateway_requested") {
		channel, err := GLMGatewayChannel(param)
		return channel, "", err
	}
	selection := model.ChannelSelectionOptions{}
	candidateCount := 0
	if model.IsGLMChannelFailoverModel(param.ModelName) {
		selection.AttemptedIDs = make(map[int]bool)
		selection.CandidateCount = &candidateCount
		if param.Ctx != nil {
			for _, value := range param.Ctx.GetStringSlice("use_channel") {
				if id, err := strconv.Atoi(value); err == nil {
					selection.AttemptedIDs[id] = true
				}
			}
		}
	}
	channel, selectedGroup, err := model.GetRandomSatisfiedChannelAcrossGroups(
		param.ModelName,
		param.GetRetry(),
		param.RequestPath,
		selection,
	)
	if selection.CandidateCount != nil && param.Ctx != nil {
		// Automatic disabling of a failed source must not shrink the current
		// request's budget and prevent its remaining sources from being tried.
		if previous := param.Ctx.GetInt("glm_channel_attempt_limit"); previous > candidateCount {
			candidateCount = previous
		}
		param.Ctx.Set("glm_channel_attempt_limit", candidateCount)
	}
	if err != nil {
		return nil, selectedGroup, err
	}
	if selectedGroup != "" && param.Ctx != nil {
		common.SetContextKey(param.Ctx, constant.ContextKeyUsingGroup, selectedGroup)
		common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroup, selectedGroup)
	}
	return channel, selectedGroup, nil
}
