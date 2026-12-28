package controller

import (
	"errors"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func GetWalletVoucherStore(c *gin.Context) {
	if !model.WalletVoucherStoreEnabled() {
		common.ApiErrorMsg(c, "点券商城暂未开放")
		return
	}
	userID := c.GetInt("id")
	if userID <= 0 {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	wallet, err := model.GetUserWalletDetails(userID, 1, 20)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	cards := []model.WalletDoubleCard{}
	if err := model.DB.Where("user_id = ? AND status <> ? AND expires_at > ?", userID, "used", time.Now().Unix()).Order("expires_at, id").Find(&cards).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	for i := range cards {
		if cards[i].Status == "reserved" && cards[i].ReservedUntil <= time.Now().Unix() {
			cards[i].Status = "available"
		}
	}
	history := []model.WalletDoubleCard{}
	if err := model.DB.Where("user_id = ? AND (status = ? OR expires_at <= ?)", userID, "used", time.Now().Unix()).Order("id DESC").Limit(50).Find(&history).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	for i := range history {
		if history[i].Status != "used" {
			history[i].Status = "expired"
		}
	}
	common.ApiSuccess(c, gin.H{"enabled": true, "voucher_balance": wallet.VoucherBalance, "products": model.VoucherDoubleCardProducts(), "validity_days": 7, "cards": cards, "history": history})
}

func ExchangeWalletVoucherCard(c *gin.Context) {
	userID := c.GetInt("id")
	if userID <= 0 {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	var request struct {
		Points    int64  `json:"points"`
		RequestID string `json:"request_id"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiErrorMsg(c, "兑换参数错误")
		return
	}
	card, err := model.ExchangeVoucherDoubleCard(userID, request.Points, request.RequestID, time.Now())
	if err != nil {
		if errors.Is(err, model.ErrVoucherBalance) {
			common.ApiErrorMsg(c, "点券不足")
			return
		}
		if errors.Is(err, model.ErrDoubleCardConflict) {
			common.ApiErrorMsg(c, "兑换请求冲突，请刷新后重试")
			return
		}
		common.ApiErrorMsg(c, "兑换失败，请刷新商城后重试")
		return
	}
	common.ApiSuccess(c, card)
}
