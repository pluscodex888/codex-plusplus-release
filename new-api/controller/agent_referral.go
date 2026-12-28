package controller

import (
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"net/http"
)

func GetAgentReferral(c *gin.Context) {
	profile, err := service.GetAgentReferralProfile(c.Request.Context(), c.GetInt("id"))
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "代理系统分享链接暂不可用，请稍后重试"})
		return
	}
	// Permanent parent identity is server-only, never exposed by the wallet API.
	var gifts []model.GiftCredit
	if err := model.DB.Select("id", "original_quota").Where("user_id = ? AND source_type = ?", c.GetInt("id"), model.ReferralGiftSource).Find(&gifts).Error; err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "邀请奖励记录暂不可用"})
		return
	}
	var earned int64
	for _, gift := range gifts {
		earned += int64(gift.OriginalQuota)
	}
	vouchers, err := model.ReferralGiftVoucherTotal(gifts)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Referral reward totals unavailable"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"agent_code": profile.AgentCode, "share_url": profile.ShareURL, "invite_count": profile.InviteCount, "gift_enabled": operation_setting.GetPaymentSetting().ReferralGiftEnabled, "gift_total_quota": earned, "gift_total_vouchers": vouchers}})
}
