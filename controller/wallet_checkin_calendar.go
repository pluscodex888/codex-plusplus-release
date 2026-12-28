package controller

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"time"
)

func GetWalletCheckinCalendar(c *gin.Context) {
	if c.GetInt("id") <= 0 {
		c.AbortWithStatus(401)
		return
	}
	calendar, err := model.GetWalletMemberCheckinCalendar(c.GetInt("id"), time.Now())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, calendar)
}
func ClaimWalletCheckin(c *gin.Context) {
	userID := c.GetInt("id")
	if userID <= 0 {
		c.AbortWithStatus(401)
		return
	}
	var request struct {
		Day           int   `json:"day"`
		CycleID       int64 `json:"cycle_id"`
		ConfirmMakeup bool  `json:"confirm_makeup"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.Day < 1 || request.Day > 30 {
		common.ApiErrorMsg(c, "签到参数错误")
		return
	}
	// The cycle is revalidated under the same user lock as the actual claim.
	result, err := model.ClaimWalletMemberCheckinForCycle(userID, request.Day, request.CycleID, request.ConfirmMakeup, time.Now())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	model.RecordLog(userID, model.LogTypeSystem, fmt.Sprintf("会员签到：第%d天，领取%d点券，消耗%d积分", result.MembershipDay, result.VouchersAwarded, result.PointsSpent))
	common.ApiSuccess(c, result)
}
