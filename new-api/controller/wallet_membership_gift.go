package controller

import (
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"time"
)

func AdminGiftWalletMembership(c *gin.Context) {
	if c.GetInt("role") < common.RoleAdminUser {
		c.JSON(403, gin.H{"success": false, "message": "仅管理员可赠送会员"})
		return
	}
	var req struct {
		Email     string `json:"email"`
		PlanCode  string `json:"plan_code"`
		RequestID string `json:"request_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorMsg(c, "请输入有效邮箱")
		return
	}
	// Existing clients without a selection retain their gold-only behavior.
	if req.PlanCode == "" {
		req.PlanCode = "gold"
	}
	if req.PlanCode != "gold" && req.PlanCode != "platinum" && req.PlanCode != "diamond" {
		common.ApiErrorMsg(c, "请选择黄金、白金或钻石会员")
		return
	}
	cycle, err := model.GiftMembershipByEmail(c.GetInt("id"), req.Email, req.PlanCode, req.RequestID, time.Now())
	if err != nil {
		if errors.Is(err, model.ErrWalletMembershipActive) {
			common.ApiErrorMsg(c, "该账户已有有效会员，请到期后再赠送")
			return
		}
		if errors.Is(err, model.ErrWalletMembershipPending) {
			common.ApiErrorMsg(c, "该账户有待支付会员订单，请先处理订单")
			return
		}
		common.ApiError(c, err)
		return
	}
	model.RecordLog(c.GetInt("id"), model.LogTypeManage, fmt.Sprintf("赠送7日会员：plan_code=%s recipient_id=%d membership_id=%d ends_at=%d", cycle.PlanCode, cycle.UserID, cycle.ID, cycle.EndsAt))
	common.ApiSuccess(c, cycle)
}
