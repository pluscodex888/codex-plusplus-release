package controller

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/channel/ai360"
	"github.com/QuantumNous/new-api/relay/channel/lingyiwanwu"
	"github.com/QuantumNous/new-api/relay/channel/minimax"
	"github.com/QuantumNous/new-api/relay/channel/moonshot"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

// https://platform.openai.com/docs/api-reference/models/list

var openAIModels []dto.OpenAIModels
var openAIModelsMap map[string]dto.OpenAIModels
var channelId2Models map[int][]string

func init() {
	// https://platform.openai.com/docs/models/model-endpoint-compatibility
	for i := 0; i < constant.APITypeDummy; i++ {
		if i == constant.APITypeAIProxyLibrary {
			continue
		}
		adaptor := relay.GetAdaptor(i)
		channelName := adaptor.GetChannelName()
		modelNames := adaptor.GetModelList()
		for _, modelName := range modelNames {
			openAIModels = append(openAIModels, dto.OpenAIModels{
				Id:      modelName,
				Object:  "model",
				Created: 1626777600,
				OwnedBy: channelName,
			})
		}
	}
	for _, modelName := range ai360.ModelList {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: ai360.ChannelName,
		})
	}
	for _, modelName := range moonshot.ModelList {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: moonshot.ChannelName,
		})
	}
	for _, modelName := range lingyiwanwu.ModelList {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: lingyiwanwu.ChannelName,
		})
	}
	for _, modelName := range minimax.ModelList {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: minimax.ChannelName,
		})
	}
	for modelName, _ := range constant.MidjourneyModel2Action {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: "midjourney",
		})
	}
	openAIModelsMap = make(map[string]dto.OpenAIModels)
	for _, aiModel := range openAIModels {
		openAIModelsMap[aiModel.Id] = aiModel
	}
	channelId2Models = make(map[int][]string)
	for i := 1; i <= constant.ChannelTypeDummy; i++ {
		apiType, success := common.ChannelType2APIType(i)
		if !success || apiType == constant.APITypeAIProxyLibrary {
			continue
		}
		meta := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: i,
		}}
		adaptor := relay.GetAdaptor(apiType)
		adaptor.Init(meta)
		channelId2Models[i] = adaptor.GetModelList()
	}
	openAIModels = lo.UniqBy(openAIModels, func(m dto.OpenAIModels) string {
		return m.Id
	})
}

func channelOwnerName(channelType int) string {
	apiType, success := common.ChannelType2APIType(channelType)
	if !success {
		return strings.ToLower(constant.GetChannelTypeName(channelType))
	}
	adaptor := relay.GetAdaptor(apiType)
	if adaptor == nil {
		return strings.ToLower(constant.GetChannelTypeName(channelType))
	}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType: channelType,
	}})
	if name := strings.TrimSpace(adaptor.GetChannelName()); name != "" {
		return name
	}
	return strings.ToLower(constant.GetChannelTypeName(channelType))
}

func getPreferredModelOwners(modelNames []string, groups []string) map[string]string {
	channelTypes, err := model.GetPreferredModelOwnerChannelTypes(modelNames, groups)
	if err != nil {
		common.SysLog(fmt.Sprintf("GetPreferredModelOwnerChannelTypes error: %v", err))
		return map[string]string{}
	}

	ownerByChannelType := make(map[int]string)
	owners := make(map[string]string, len(channelTypes))
	for modelName, channelType := range channelTypes {
		owner, ok := ownerByChannelType[channelType]
		if !ok {
			owner = channelOwnerName(channelType)
			ownerByChannelType[channelType] = owner
		}
		if owner != "" {
			owners[modelName] = owner
		}
	}
	return owners
}

func buildOpenAIModel(modelName string, ownerByModel map[string]string) dto.OpenAIModels {
	return buildOpenAIModelWithCatalog(modelName, ownerByModel, nil)
}

func buildOpenAIModelWithCatalog(modelName string, ownerByModel map[string]string, catalog *model.ModelPoolCatalogEntry) dto.OpenAIModels {
	var oaiModel dto.OpenAIModels
	if staticModel, ok := openAIModelsMap[modelName]; ok {
		oaiModel = staticModel
	} else {
		oaiModel = dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: "custom",
		}
	}
	if owner, ok := ownerByModel[modelName]; ok && owner != "" {
		oaiModel.OwnedBy = owner
	} else if catalog != nil && len(catalog.ChannelTypes) > 0 {
		// Unpooled channel models have no ability group to query for an owner.
		// Use the channel type captured by the same server-owned catalog instead
		// of degrading them to the generic custom owner.
		if owner := channelOwnerName(catalog.ChannelTypes[0]); owner != "" {
			oaiModel.OwnedBy = owner
		}
	}
	if catalog != nil {
		oaiModel.Pools = append([]string(nil), catalog.Pools...)
		oaiModel.PoolRatios = make(map[string]float64, len(catalog.PoolRatios))
		for pool, ratio := range catalog.PoolRatios {
			oaiModel.PoolRatios[pool] = ratio
		}
		oaiModel.PoolEnabled = make(map[string]bool, len(catalog.PoolEnabled))
		for pool, enabled := range catalog.PoolEnabled {
			oaiModel.PoolEnabled[pool] = enabled
		}
	}
	oaiModel.SupportedEndpointTypes = model.GetModelSupportEndpointTypes(modelName)
	return oaiModel
}

func ListModels(c *gin.Context, modelType int) {
	requestURI := "<unknown>"
	if c.Request != nil && c.Request.URL != nil {
		requestURI = c.Request.URL.RequestURI()
	}
	catalog, err := model.GetEnabledModelPoolCatalog()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false, "message": "get model catalog failed",
		})
		return
	}
	userModelNames := make([]string, 0, len(catalog))
	catalogByModel := make(map[string]model.ModelPoolCatalogEntry, len(catalog))
	allPools := make([]string, 0)
	seenPools := make(map[string]struct{})
	for _, entry := range catalog {
		if !entry.PubliclyAvailable() {
			continue
		}
		userModelNames = append(userModelNames, entry.Model)
		catalogByModel[entry.Model] = entry
		for _, pool := range entry.Pools {
			if _, seen := seenPools[pool]; seen {
				continue
			}
			seenPools[pool] = struct{}{}
			allPools = append(allPools, pool)
		}
	}
	common.SysLog(fmt.Sprintf("model list trace request=%s user_id=%d source=enabled_channel_catalog pools=%q models=%q count=%d", requestURI, c.GetInt("id"), allPools, userModelNames, len(userModelNames)))
	ownerByModel := getPreferredModelOwners(userModelNames, allPools)
	userOpenAiModels := make([]dto.OpenAIModels, 0, len(userModelNames))
	for _, modelName := range userModelNames {
		entry := catalogByModel[modelName]
		userOpenAiModels = append(userOpenAiModels, buildOpenAIModelWithCatalog(modelName, ownerByModel, &entry))
	}

	if err := service.AttachModelPriceMultipliers(userOpenAiModels); err != nil {
		// Optional discovery metadata must never remove usable models.
		common.SysLog(fmt.Sprintf("model catalog price multipliers unavailable: %v", err))
	}

	switch modelType {
	case constant.ChannelTypeAnthropic:
		useranthropicModels := make([]dto.AnthropicModel, len(userOpenAiModels))
		for i, model := range userOpenAiModels {
			useranthropicModels[i] = dto.AnthropicModel{
				ID:          model.Id,
				CreatedAt:   time.Unix(int64(model.Created), 0).UTC().Format(time.RFC3339),
				DisplayName: model.Id,
				Type:        "model",
			}
		}
		response := gin.H{
			"data":     useranthropicModels,
			"has_more": false,
		}
		if len(useranthropicModels) > 0 {
			response["first_id"] = useranthropicModels[0].ID
			response["last_id"] = useranthropicModels[len(useranthropicModels)-1].ID
		}
		c.JSON(200, response)
	case constant.ChannelTypeGemini:
		userGeminiModels := make([]dto.GeminiModel, len(userOpenAiModels))
		for i, model := range userOpenAiModels {
			userGeminiModels[i] = dto.GeminiModel{
				Name:        model.Id,
				DisplayName: model.Id,
			}
		}
		c.JSON(200, gin.H{
			"models":        userGeminiModels,
			"nextPageToken": nil,
		})
	default:
		if modelType == constant.ChannelTypeOpenAI {
			userOpenAiModels, err = appendTeamCatalogModels(c, userOpenAiModels)
			if err != nil {
				c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "team catalog unavailable"})
				return
			}
		}
		c.JSON(200, gin.H{
			"success": true,
			"data":    userOpenAiModels,
			"object":  "list",
		})
	}
}

func ChannelListModels(c *gin.Context) {
	c.JSON(200, gin.H{
		"success": true,
		"data":    openAIModels,
	})
}

func DashboardListModels(c *gin.Context) {
	c.JSON(200, gin.H{
		"success": true,
		"data":    channelId2Models,
	})
}

func EnabledListModels(c *gin.Context) {
	c.JSON(200, gin.H{
		"success": true,
		"data":    model.GetEnabledModels(),
	})
}

func RetrieveModel(c *gin.Context, modelType int) {
	modelId := c.Param("model")
	if ratio_setting.IsCompactDerivedModel(modelId) {
		respondModelNotFound(c, modelId)
		return
	}
	catalog, err := model.GetEnabledModelPoolCatalog()
	if err != nil {
		respondModelNotFound(c, modelId)
		return
	}
	var catalogEntry *model.ModelPoolCatalogEntry
	for i := range catalog {
		if catalog[i].Model == modelId && catalog[i].PubliclyAvailable() {
			catalogEntry = &catalog[i]
			break
		}
	}
	if catalogEntry == nil {
		respondModelNotFound(c, modelId)
		return
	}
	ownerByModel := getPreferredModelOwners([]string{modelId}, catalogEntry.Pools)
	aiModel := buildOpenAIModelWithCatalog(modelId, ownerByModel, catalogEntry)
	switch modelType {
	case constant.ChannelTypeAnthropic:
		c.JSON(200, dto.AnthropicModel{
			ID:          aiModel.Id,
			CreatedAt:   time.Unix(int64(aiModel.Created), 0).UTC().Format(time.RFC3339),
			DisplayName: aiModel.Id,
			Type:        "model",
		})
	default:
		c.JSON(200, aiModel)
	}
}

func respondModelNotFound(c *gin.Context, modelID string) {
	openAIError := types.OpenAIError{
		Message: fmt.Sprintf("The model '%s' does not exist", modelID),
		Type:    "invalid_request_error",
		Param:   "model",
		Code:    "model_not_found",
	}
	c.JSON(200, gin.H{
		"error": openAIError,
	})
}
