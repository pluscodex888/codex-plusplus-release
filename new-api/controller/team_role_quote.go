package controller

import (
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// PrepareTeamRoleBundle uses only the current TokenAuth identity and frozen
// task model. No HTTP field can supply a price, quote identity or expiry.
func PrepareTeamRoleBundle(c *gin.Context, runID, taskID string) error {
	owner := teamRuntimeOwner(c)
	s := teamRuntimeRunService(c.Request.Context())
	run, err := s.Read(c.Request.Context(), owner, runID)
	if err != nil {
		return err
	}
	var task model.TeamTask
	if err = model.DB.WithContext(c.Request.Context()).Where("id = ? AND run_id = ?", taskID, runID).First(&task).Error; err != nil {
		return err
	}
	if task.State != "ready" {
		return nil
	} // IssueGrant returns the existing precise state error.
	var count int64
	if err = model.DB.WithContext(c.Request.Context()).Model(&model.TeamRoleBundleRecord{}).Where("run_id = ? AND task_id = ?", runID, taskID).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return nil
	}
	if err = service.ValidateTeamModelToken(c, task.Model); err != nil {
		return err
	}
	receipt, err := (service.TeamContextService{DB: model.DB}).Read(c.Request.Context(), owner, run.InputSnapshotID)
	if err != nil {
		return err
	}
	var snapshot model.TeamExecutionSnapshot
	if err = model.DB.WithContext(c.Request.Context()).Where("id = ? AND user_id = ? AND team_id = ?", run.ConfigSnapshotID, owner.UserID, run.TeamID).First(&snapshot).Error; err != nil {
		return err
	}
	if snapshot.Digest != run.ConfigSnapshotDigest || service.TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest {
		return model.ErrTeamSnapshotInvalid
	}
	var config model.TeamExecutionConfig
	if err = common.Unmarshal([]byte(snapshot.ConfigJSON), &config); err != nil {
		return err
	}
	contractVersion := ""
	for _, role := range config.Roles {
		if role.RoleKey == task.RoleKey && role.EffectiveModel == task.Model && role.ReasoningEffort == task.ReasoningEffort {
			contractVersion = role.ContractVersion
			break
		}
	}
	contract, err := service.GetTeamRoleContract(task.RoleKey, contractVersion)
	if err != nil {
		return err
	}
	contractJSON, err := common.Marshal(contract)
	if err != nil {
		return err
	}
	inputBytes := len(receipt.EnvelopeJSON) + len(task.Specification) + len(contractJSON) + 4096
	if task.Purpose == "goal_patrol" {
		patrolInput, e := s.ReadTeamPatrolRoleInput(c.Request.Context(), owner, runID, taskID)
		if e != nil {
			return e
		}
		inputBytes += len(patrolInput.Body)
	}
	if inputBytes > dto.TeamContextByteBudget {
		inputBytes = dto.TeamContextByteBudget
	} // Estimate only; no request or history bytes are changed.
	quote, err := quoteTeamRoleTask(c, run, task, inputBytes)
	if err != nil {
		return err
	}
	if err = model.DB.WithContext(c.Request.Context()).Create(&quote).Error; err != nil {
		return err
	}
	_, err = s.PrepareRoleBundleFromPlan(c.Request.Context(), owner, runID, taskID, quote.ID, quote.ExpiresAt)
	return err
}

// quoteTeamRoleTask is the shared server pricing calculation. The caller owns
// persistence: ordinary roles preserve their existing insert; flow-check claims
// insert and reserve this exact quote in the same transaction as their grant.
func quoteTeamRoleTask(c *gin.Context, run *model.TeamRun, task model.TeamTask, inputBytes int) (model.TeamRoleQuote, error) {
	catalog, err := model.GetEnabledModelPoolCatalog()
	if err != nil {
		return model.TeamRoleQuote{}, err
	}
	groups := []string{}
	specificChannel := ""
	if value, ok := common.GetContextKey(c, constant.ContextKeyTokenSpecificChannelId); ok {
		specificChannel, _ = value.(string)
	}
	for _, entry := range catalog {
		if entry.Model == task.Model && len(entry.ChannelIDs) > 0 {
			// Ordinary distribution selects across enabled channels, then takes
			// that channel's actual billing group. Token group is not permission
			// in this repository, but an explicit token channel remains binding.
			for _, id := range entry.ChannelIDs {
				if specificChannel != "" && specificChannel != strconv.Itoa(id) {
					continue
				}
				var channel model.Channel
				if e := model.DB.WithContext(c.Request.Context()).Select("id, status").Where("id = ? AND status = ?", id, common.ChannelStatusEnabled).First(&channel).Error; e != nil {
					if errors.Is(e, gorm.ErrRecordNotFound) {
						continue
					}
					return model.TeamRoleQuote{}, e
				}
				group := model.GetBillingGroupForChannel(id, task.Model)
				if group != "" && !slices.Contains(groups, group) {
					groups = append(groups, group)
				}
			}
			break
		}
	}
	if len(groups) == 0 {
		return model.TeamRoleQuote{}, &dto.TeamProtocolError{Code: "team_model_unavailable", Message: "the assigned model has no enabled billing route", HTTPStatus: 503}
	}
	maxOutput := 8192
	prices := map[string]types.PriceData{}
	maximum := 0
	for _, group := range groups {
		pricingContext := c.Copy()
		common.SetContextKey(pricingContext, constant.ContextKeyOriginalModel, task.Model)
		common.SetContextKey(pricingContext, constant.ContextKeyUsingGroup, group)
		common.SetContextKey(pricingContext, constant.ContextKeyAutoGroup, group)
		info := relaycommon.GenRelayInfoResponses(pricingContext, &dto.OpenAIResponsesRequest{Model: task.Model})
		info.ReasoningEffort = task.ReasoningEffort
		info.UserSetting.AcceptUnsetRatioModel = false
		info.SetEstimatePromptTokens(inputBytes + 1024)
		price, e := helper.ModelPriceHelper(pricingContext, info, inputBytes+1024, &types.TokenCountMeta{MaxTokens: maxOutput})
		if e != nil {
			var apiError *types.NewAPIError
			if errors.As(e, &apiError) {
				return model.TeamRoleQuote{}, &dto.TeamProtocolError{Code: string(apiError.GetErrorCode()), Message: apiError.Error(), HTTPStatus: apiError.StatusCode}
			}
			return model.TeamRoleQuote{}, e
		}
		quota, e := service.TeamModelQuotaBound(info, inputBytes, maxOutput)
		if e != nil {
			return model.TeamRoleQuote{}, e
		}
		maximum = max(maximum, quota)
		prices[group] = price
	}
	if int64(maximum) > run.MaxCostQuota-run.SettledQuota-run.ReservedQuota {
		return model.TeamRoleQuote{}, &dto.TeamProtocolError{Code: "team_budget_exhausted", Message: "current budget cannot cover the initial role estimate", HTTPStatus: 409}
	}
	priceJSON, err := common.Marshal(prices)
	if err != nil {
		return model.TeamRoleQuote{}, err
	}
	digest, err := service.TeamJSONDigest(priceJSON)
	if err != nil {
		return model.TeamRoleQuote{}, err
	}
	now := time.Now().Unix()
	quote := model.TeamRoleQuote{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, OwnerKey: run.OwnerKey, Model: task.Model, ReasoningEffort: task.ReasoningEffort, InputSnapshotID: run.InputSnapshotID, PriceDigest: digest, PricesJSON: model.TeamDocument(priceJSON), EstimatedInputBytes: inputBytes, MaxOutputTokens: maxOutput, EstimatedQuota: int64(maximum), CreatedAt: now, ExpiresAt: now + 3600}
	return quote, nil
}
