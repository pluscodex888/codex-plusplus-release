package controller

import (
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/fishing"
	"github.com/gin-gonic/gin"
	"strconv"
)

func FishingJackpotAdmin(c *gin.Context) {
	fund, e := model.ReadFishingJackpot()
	if e != nil {
		fishingError(c, e)
		return
	}
	before := int64(0)
	if text := c.Query("before"); text != "" {
		before, e = strconv.ParseInt(text, 10, 64)
		if e != nil || before < 1 {
			fishingError(c, fishing.ErrConfig)
			return
		}
	}
	kind := c.Query("kind")
	if kind != "" && kind != "income" && kind != "award" && kind != "profit" {
		fishingError(c, fishing.ErrConfig)
		return
	}
	rows := []model.FishingJackpotEntry{}
	q := model.DB.Order("id DESC").Limit(100)
	if before > 0 {
		q = q.Where("id < ?", before)
	}
	if kind != "" {
		q = q.Where("kind = ?", kind)
	}
	if e = q.Find(&rows).Error; e != nil {
		fishingError(c, e)
		return
	}
	profits := []model.FishingProfit{}
	ids := []int64{}
	for _, row := range rows {
		if row.Kind == "profit" {
			ids = append(ids, row.ID)
		}
	}
	if len(ids) > 0 {
		if e = model.DB.Where("ledger_id IN ?", ids).Find(&profits).Error; e != nil {
			fishingError(c, e)
			return
		}
	}
	next := int64(0)
	if len(rows) == 100 {
		next = rows[len(rows)-1].ID
	}
	c.JSON(200, gin.H{"success": true, "data": gin.H{"fund": fund, "entries": rows, "profits": profits, "next": next, "bait_book_value": fishing.BaitBookValue}})
}
