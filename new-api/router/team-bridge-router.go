package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

func registerTeamBridgeReadRoutes(apiRouter *gin.RouterGroup) {
	bridge := apiRouter.Group("/team/bridge/v1")
	bridge.Use(middleware.TeamBridgeReadGate(), middleware.TokenAuthReadOnly())
	bridge.GET("/capabilities", controller.GetTeamBridgeCapabilities)
	bridge.GET("/instances", controller.ListTeamBridgeInstances)
	bridge.GET("/instances/:id", controller.GetTeamBridgeInstance)
}
