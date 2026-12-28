package controller

import (
	"net/http"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func GetRelayPoolModels(c *gin.Context) {
	metadata := model.RelayPoolMetadata()
	catalog, err := model.GetEnabledModelPoolCatalog()
	if err != nil {
		writeRelayPoolError(c, err)
		return
	}
	poolDefinitions := relayPoolsForCatalog(catalog)
	pools := make([]gin.H, 0, len(poolDefinitions))
	for _, pool := range poolDefinitions {
		models := make([]gin.H, 0)
		for _, entry := range catalog {
			if !slices.Contains(entry.Pools, pool.Group) {
				continue
			}
			models = append(models, gin.H{
				"model":   entry.Model,
				"enabled": entry.PoolEnabled[pool.Group],
				"ratio":   entry.PoolRatios[pool.Group],
			})
		}
		name := metadata[pool.Group].Name
		if name == "" {
			name = pool.Name
		}
		pools = append(pools, gin.H{"group": pool.Group, "name": name, "models": models})
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": pools})
}

func UpdateRelayPoolModel(c *gin.Context) {
	group := c.Param("group")
	catalog, catalogErr := model.GetEnabledModelPoolCatalog()
	if catalogErr != nil {
		writeRelayPoolError(c, catalogErr)
		return
	}
	if !slices.ContainsFunc(relayPoolsForCatalog(catalog), func(pool relayPoolDefinition) bool { return pool.Group == group }) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "unsupported relay pool"})
		return
	}
	var request struct {
		Model   string `json:"model"`
		Enabled *bool  `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.Enabled == nil || request.Model == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "model and enabled are required"})
		return
	}
	names, err := model.GetRelayPoolConfiguredModels(group)
	if err != nil {
		writeRelayPoolError(c, err)
		return
	}
	if !slices.Contains(names, request.Model) || !model.RelayPoolModelBelongsToDisplayPool(group, request.Model) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "model is not configured in this pool"})
		return
	}
	if err := model.UpdateOptionsBulk(map[string]string{
		model.RelayPoolModelOptionKey(group, request.Model): strconv.FormatBool(!*request.Enabled),
	}); err != nil {
		writeRelayPoolError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": request})
}
