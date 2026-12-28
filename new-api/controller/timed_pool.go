package controller

import (
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetTimedPoolToday(c *gin.Context) {
	now := time.Now()
	day, pass, err := model.TodayTimedPool(c.GetInt("id"), now)
	if err != nil {
		c.JSON(503, gin.H{"success": false, "message": "包时活动暂不可用"})
		return
	}
	var order *model.TimedPoolOrder
	if day != nil {
		order, err = model.LatestTimedPoolOrder(c.GetInt("id"), day.Date)
		if err != nil {
			c.JSON(503, gin.H{"success": false, "message": "支付记录读取失败"})
			return
		}
	}
	nextPurchaseAt, err := model.NextTimedPoolPurchaseAt(now)
	if err != nil {
		c.JSON(503, gin.H{"success": false, "message": "包时排期读取失败"})
		return
	}
	c.JSON(200, gin.H{"success": true, "data": gin.H{"day": day, "pass": pass, "order": order, "payment_methods": timedPoolPaymentMethods(), "now": now.Unix(), "next_purchase_at": nextPurchaseAt, "timezone": "Asia/Shanghai", "quota_per_unit": common.QuotaPerUnit}})
}

// Old clients must refresh; this endpoint can never debit the wallet again.
func BuyTimedPool(c *gin.Context) {
	c.JSON(http.StatusGone, gin.H{"success": false, "message": "Online payment is required. Refresh to purchase; wallet balance will not be used."})
}

func GetTimedPoolAdmin(c *gin.Context) {
	config, err := model.GetTimedPoolConfig()
	if err != nil {
		c.JSON(503, gin.H{"success": false, "message": "包时配置读取失败"})
		return
	}
	var days []model.TimedPoolDay
	if err := model.DB.Where("(cancelled = ? OR cancelled IS NULL) AND date >= ?", false, time.Now().In(time.FixedZone("Asia/Shanghai", 8*3600)).Format("2006-01-02")).Order("date ASC").Limit(400).Find(&days).Error; err != nil {
		c.JSON(503, gin.H{"success": false, "message": "日场读取失败"})
		return
	}
	var candidates []*model.Channel
	if err := model.DB.Select("id", "name", "base_url", "type", "status").Where("status = ?", common.ChannelStatusEnabled).Find(&candidates).Error; err != nil {
		c.JSON(503, gin.H{"success": false, "message": "渠道读取失败"})
		return
	}
	choices := []gin.H{}
	for _, channel := range candidates {
		if service.ValidateTimedPoolChannel(channel) == nil {
			choices = append(choices, gin.H{"id": channel.Id, "name": channel.Name})
		}
	}
	var refunds []model.TimedPoolOrder
	if err := model.DB.Where("status = ?", "refund_required").Order("id DESC").Find(&refunds).Error; err != nil {
		c.JSON(503, gin.H{"success": false, "message": "支付异常记录读取失败"})
		return
	}
	c.JSON(200, gin.H{"success": true, "data": gin.H{"config": config, "days": days, "channels": choices, "refund_orders": refunds, "quota_per_unit": common.QuotaPerUnit}})
}

func PutTimedPoolDay(c *gin.Context) {
	var day model.TimedPoolDay
	if c.ShouldBindJSON(&day) != nil {
		c.JSON(400, gin.H{"success": false, "message": "无效的场次"})
		return
	}
	if err := service.ValidateTimedPoolSigning(); err != nil {
		c.JSON(400, gin.H{"success": false, "message": err.Error()})
		return
	}
	channel, err := model.GetChannelById(day.ChannelID, true)
	if err != nil || channel.Status != common.ChannelStatusEnabled || service.ValidateTimedPoolChannel(channel) != nil {
		c.JSON(400, gin.H{"success": false, "message": "请选择已配置的内部 CLI 渠道"})
		return
	}
	if err := model.UpdateTimedPoolDay(c.Param("date"), &day, time.Now()); err != nil {
		c.JSON(409, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(200, gin.H{"success": true})
}

func DeleteTimedPoolDay(c *gin.Context) {
	if err := model.UpdateTimedPoolDay(c.Param("date"), nil, time.Now()); err != nil {
		c.JSON(409, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(200, gin.H{"success": true})
}

func DeleteTimedPoolDays(c *gin.Context) {
	var request struct {
		Dates []string `json:"dates"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || len(request.Dates) == 0 || len(request.Dates) > 400 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请选择 1 至 400 个场次"})
		return
	}
	if err := model.DeleteTimedPoolDays(request.Dates, time.Now()); err != nil {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func PutTimedPoolAdmin(c *gin.Context) {
	var config model.TimedPoolConfig
	if c.ShouldBindJSON(&config) != nil {
		c.JSON(400, gin.H{"success": false, "message": "无效的包时配置"})
		return
	}
	if config.Enabled {
		if err := service.ValidateTimedPoolSigning(); err != nil {
			c.JSON(400, gin.H{"success": false, "message": err.Error()})
			return
		}
		channel, err := model.GetChannelById(config.ChannelID, true)
		if err != nil || channel.Status != common.ChannelStatusEnabled || service.ValidateTimedPoolChannel(channel) != nil {
			c.JSON(400, gin.H{"success": false, "message": "请选择已配置的内部 CLI 渠道"})
			return
		}
	}
	if err := model.SaveTimedPoolConfig(config, time.Now()); err != nil {
		c.JSON(400, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(200, gin.H{"success": true, "message": "已保存；已售日场保留购买时条款"})
}
