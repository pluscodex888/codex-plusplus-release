package controller

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

func GetImageGenerationQueueStatus(c *gin.Context) {
	userID := common.GetContextKeyInt(c, constant.ContextKeyUserId)
	queueID := strings.TrimSpace(c.Param("queue_id"))
	serviceOnline := imageGenerationServiceOnline(common.GetContextKeyString(c, constant.ContextKeyUsingGroup))
	status, ok := defaultImageQueue.status(userID, queueID, serviceOnline)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "image_queue_not_found", "message": "image generation queue item not found"}})
		return
	}
	c.JSON(http.StatusOK, status)
}

func GetImageGenerationServiceStatus(c *gin.Context) {
	userID := common.GetContextKeyInt(c, constant.ContextKeyUserId)
	serviceOnline := imageGenerationServiceOnline(common.GetContextKeyString(c, constant.ContextKeyUsingGroup))
	c.JSON(http.StatusOK, defaultImageQueue.userSummary(userID, serviceOnline))
}

func imageGenerationServiceOnline(group string) bool {
	return poolImageGenerationAvailable(group, model.GetAllEnableAbilities())
}

// A chat-capable model can also serve the image endpoint. Keep this availability
// check separate from the image-only model classification used for routing.
func poolImageGenerationAvailable(group string, abilities []model.Ability) bool {
	if group == "" {
		group = "default"
	}
	for _, ability := range abilities {
		if !ability.Enabled || ability.Group != group {
			continue
		}
		if common.IsImageGenerationModel(ability.Model) || strings.EqualFold(ability.Model, "grok-4.6") {
			return true
		}
	}
	return false
}
