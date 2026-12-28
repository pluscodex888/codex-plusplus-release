package controller

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetPro20ProfitReport(c *gin.Context) {
	startAt, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endAt, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	report, err := service.BuildPro20ProfitReport(c.Request.Context(), startAt, endAt, c.Query("granularity"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, report)
}

func RunPro20QuotaScan(c *gin.Context) {
	summary, err := service.ScanPro20Quota(c.Request.Context())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": summary})
}

type updatePro20CardWeightRequest struct {
	Weight *int `json:"weight"`
}

func UpdatePro20CardWeight(c *gin.Context) {
	cardID := strings.TrimSpace(c.Param("card_id"))
	if cardID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid Pro20 card id"})
		return
	}
	request := updatePro20CardWeightRequest{}
	if err := c.ShouldBindJSON(&request); err != nil || request.Weight == nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "weight is required"})
		return
	}
	if err := service.UpdatePro20CardWeight(c.Request.Context(), cardID, *request.Weight); err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    gin.H{"card_id": cardID, "weight": *request.Weight},
	})
}
