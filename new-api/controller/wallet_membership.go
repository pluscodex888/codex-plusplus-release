package controller

import (
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/walletpoints"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// GetWalletMembership exposes product results and entitlement dates, never
// conversion factors, quota exchange rates, or upstream accounting details.
func GetWalletMembership(c *gin.Context) {
	userID := c.GetInt("id")
	if userID <= 0 {
		c.JSON(401, gin.H{"success": false, "message": "unauthorized"})
		return
	}
	now := time.Now().Unix()
	var active *model.WalletMembership
	var cycle model.WalletMembership
	err := model.DB.Where("user_id = ? AND status = ? AND starts_at <= ? AND ends_at > ?", userID, "active", now, now).Order("id DESC").First(&cycle).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		common.ApiError(c, err)
		return
	}
	if err == nil {
		active = &cycle
	}
	var slot model.WalletMembershipSlot
	err = model.DB.Where("user_id = ? AND reserved_until > ?", userID, now).First(&slot).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		common.ApiError(c, err)
		return
	}
	var pending any
	if err == nil {
		pending = gin.H{"plan_code": slot.PlanCode, "expires_at": slot.ReservedUntil}
	}
	promotion, err := model.GetWalletPointsPromotion(userID, time.Unix(now, 0))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	type publicPlan struct {
		walletpoints.Plan
		FreeRequestsPerMinute int `json:"free_requests_per_minute"`
	}
	plans := []publicPlan{}
	for _, plan := range walletpoints.Plans() {
		plans = append(plans, publicPlan{plan, model.WalletMembershipFreeLimit(plan.Code)})
	}
	common.ApiSuccess(c, gin.H{
		"enabled":       model.WalletPointsEnabled(),
		"sales_enabled": model.WalletPurchasesEnabled(),
		"plans":         plans, "products": walletpoints.Products(),
		"active": active, "pending": pending, "can_purchase": model.WalletPurchasesEnabled() && active == nil && pending == nil,
		"duration_days": 30, "voucher_validity_days": 30, "grant_days": []int{1, 7, 14, 21},
		"checkin_calendar": model.WalletVoucherStoreEnabled(),
		"promotion":        promotion,
	})
}

func AdminWalletMembershipPermissions(c *gin.Context) {
	if c.Request.Method == "GET" {
		rows := []model.WalletMembershipModelPermission{}
		if err := model.DB.Order("plan_code, model_id").Find(&rows).Error; err != nil {
			common.ApiError(c, err)
			return
		}
		common.ApiSuccess(c, rows)
		return
	}
	var req model.WalletMembershipModelPermission
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorMsg(c, "invalid model permission")
		return
	}
	// The unique plan/model pair identifies the permission, never a client ID.
	req.ID = 0
	if err := model.SaveWalletMembershipModelPermission(&req); err != nil {
		common.ApiError(c, err)
		return
	}
	model.RecordLog(c.GetInt("id"), model.LogTypeManage, fmt.Sprintf("会员模型权限：plan=%s model=%s capability=%s enabled=%t starts_at=%d ends_at=%d", req.PlanCode, req.ModelID, req.Capability, req.Enabled, req.StartsAt, req.EndsAt))
	common.ApiSuccess(c, nil)
}
