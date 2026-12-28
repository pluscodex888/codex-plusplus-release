package controller

import (
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"time"
)

func FishingBuyBait(c *gin.Context) {
	if c.GetInt("id") <= 0 {
		c.AbortWithStatus(401)
		return
	}
	var req struct {
		RequestID string `json:"request_id"`
		Quantity  int64  `json:"quantity"`
	}
	if !fishingBody(c, &req) {
		return
	}
	r, err := model.BuyFishingBait(c.GetInt("id"), req.RequestID, req.Quantity, time.Now())
	if err != nil {
		fishingError(c, err)
		return
	}
	c.JSON(200, gin.H{"success": true, "code": 0, "status": "purchased", "data": r})
}

func FishingPurchaseQuery(c *gin.Context) {
	if c.GetInt("id") <= 0 {
		c.AbortWithStatus(401)
		return
	}
	var req struct {
		RequestID string `json:"request_id"`
	}
	if !fishingBody(c, &req) {
		return
	}
	r, err := model.GetFishingPurchase(c.GetInt("id"), req.RequestID)
	if err != nil {
		fishingError(c, err)
		return
	}
	c.JSON(200, gin.H{"success": true, "code": 0, "status": "purchased", "data": r})
}
