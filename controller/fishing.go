package controller

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/fishing"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func fishingError(c *gin.Context, err error) {
	status, code, message := 503, 2, "钓鱼服务暂不可用，请使用原流水查询结果"
	switch {
	case errors.Is(err, model.ErrFishingMembership):
		status, message = 403, "需要有效会员才能购买鱼饵"
	case errors.Is(err, model.ErrFishingBait):
		status, code, message = 409, 3, "鱼饵不足"
	case errors.Is(err, model.ErrFishingInventory):
		status, message = 409, "背包鱼已过期、数量不足或出售参数错误"
	case errors.Is(err, model.ErrVoucherBalance):
		status, code, message = 409, 3, "点券余额不足"
	case errors.Is(err, model.ErrFishingConflict), errors.Is(err, model.ErrGameVoucherConflict):
		status, message = 409, "请求或配置已变化，请刷新后重试"
	case errors.Is(err, fishing.ErrConfig), errors.Is(err, model.ErrGameVoucherInput):
		status, message = 400, "请求参数错误"
	case errors.Is(err, fishing.ErrEmpty), errors.Is(err, model.ErrFishingDisabled):
		status, message = 409, "鱼塘暂未开放或奖池已用完"
	case errors.Is(err, gorm.ErrRecordNotFound):
		status, message = 404, "未找到记录"
	}
	c.JSON(status, gin.H{"success": false, "code": code, "msg": message})
}
func fishingBody(c *gin.Context, dst any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32768)
	raw, e := io.ReadAll(c.Request.Body)
	if e != nil || common.DecodeJsonStrict(raw, dst) != nil {
		fishingError(c, fishing.ErrConfig)
		return false
	}
	return true
}
func fishingResult(c *gin.Context, d *model.FishingDraw) {
	results, e := d.Results()
	if e != nil {
		fishingError(c, e)
		return
	}
	c.JSON(200, gin.H{"success": true, "code": 0, "status": "caught", "request_id": d.RequestID, "data": results, "luck_count": d.LuckCount, "pity_count": d.PityCount, "bait_spent": d.Cost, "gift_value": d.GiftValue, "expires_at": d.ExpiresAt, "membership_id": d.CycleID})
}

// Identity always comes from New API's session middleware, never legacy user_id/token.
func FishingDraw(c *gin.Context) {
	if c.GetInt("id") <= 0 {
		c.AbortWithStatus(401)
		return
	}
	var req struct {
		Count     int    `json:"type"`
		Pond      int    `json:"luck_style"`
		Room      int    `json:"roomid"`
		RequestID string `json:"request_id"`
	}
	if !fishingBody(c, &req) {
		return
	}
	result, e := model.DrawFishing(c.GetInt("id"), req.Pond, req.Count, req.RequestID, time.Now())
	if e != nil {
		fishingError(c, e)
		return
	}
	fishingResult(c, result)
}
func FishingQuery(c *gin.Context) {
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
	d, e := model.GetFishingDraw(c.GetInt("id"), req.RequestID)
	if e != nil {
		fishingError(c, e)
		return
	}
	fishingResult(c, d)
}
func FishingBalance(c *gin.Context) {
	user := c.GetInt("id")
	if user <= 0 {
		c.AbortWithStatus(401)
		return
	}
	b, e := model.GetGameVoucherBalance("fishing", user, time.Now())
	if e != nil {
		fishingError(c, e)
		return
	}
	bag, e := model.GetFishingBag(user, time.Now())
	if e != nil {
		fishingError(c, e)
		return
	}
	c.JSON(200, gin.H{"success": true, "code": 200, "data": gin.H{"bait": bag.Bait, "voucher": b}})
}
func FishingTypeConfig(c *gin.Context) {
	var req struct {
		Type int `json:"type"`
	}
	if !fishingBody(c, &req) {
		return
	}
	p, cfg, e := model.ReadFishingConfig(req.Type)
	if e != nil {
		fishingError(c, e)
		return
	}
	var stats model.FishingStats
	e = model.DB.First(&stats, "user_id = ?", c.GetInt("id")).Error
	if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
		fishingError(c, e)
		return
	}
	pity := map[int]int64{}
	if stats.PityIsCurrent(time.Now()) && stats.PityJSON != "" {
		if e = common.Unmarshal([]byte(stats.PityJSON), &pity); e != nil {
			fishingError(c, e)
			return
		}
	}
	specialWheel := false
	fund, e := model.ReadFishingJackpot()
	if e != nil {
		fishingError(c, e)
		return
	}
	if fund.Enabled {
		specialWheel = true
	}
	for _, pool := range cfg.Pools {
		for _, gift := range pool.Prizes {
			if pool.Enabled && gift.ID == 4008 && gift.Count > 0 {
				specialWheel = true
			}
		}
	}
	c.JSON(200, gin.H{"code": 0, "row": gin.H{"id": req.Type, "is_show": cfg.Enabled, "onebait": cfg.OneCost, "tenbait": cfg.TenCost, "luck_count": p.LuckCount, "max_luckcount": cfg.LuckMax, "minimum": cfg.Minimum, "special_wheel": specialWheel}, "userInfo": gin.H{"today_number": pity[req.Type]}, "minimum": cfg.Minimum, "currency": "bait"})
}
func FishingGifts(c *gin.Context) {
	id, _ := strconv.Atoi(c.DefaultQuery("pond_id", "1"))
	_, cfg, e := model.ReadFishingConfig(id)
	if e != nil {
		fishingError(c, e)
		return
	}
	gifts := []gin.H{}
	fund, e := model.ReadFishingJackpot()
	if e != nil {
		fishingError(c, e)
		return
	}
	var rare []fishing.RareChance
	for _, p := range cfg.Pools {
		if p.Kind == 0 {
			if fund.Enabled {
				p = fishing.JackpotPrizes(*cfg, p)
				rare, e = fishing.JackpotChances(*cfg, p, fund.Balance, cfg.OneCost)
				if e != nil {
					fishingError(c, e)
					return
				}
			}
			for _, g := range p.Prizes {
				gifts = append(gifts, gin.H{"id": g.ID, "name": g.Name, "price": cfg.RewardPrice(g)})
			}
			break
		}
	}
	c.JSON(200, gin.H{"code": 0, "data": gifts, "jackpot_enabled": fund.Enabled, "rare": rare})
}
func FishingHistory(c *gin.Context) {
	rows, e := model.FishingHistory(c.GetInt("id"))
	if e != nil {
		fishingError(c, e)
		return
	}
	data := []gin.H{}
	for _, r := range rows {
		items, e := r.Results()
		if e != nil {
			fishingError(c, e)
			return
		}
		data = append(data, gin.H{"draw": r, "data": items})
	}
	c.JSON(200, gin.H{"code": 0, "data": data})
}
func FishingRank(c *gin.Context) {
	start := time.Now().In(fishing.China)
	start = time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, fishing.China)
	rows := []struct {
		UserID int
		Total  int64
	}{}
	e := model.DB.Model(&model.FishingDraw{}).Where("created_at >= ? AND created_at < ?", start.Unix(), start.AddDate(0, 0, 1).Unix()).Select("user_id, SUM(gift_value) as total").Group("user_id").Order("total DESC, user_id ASC").Limit(10).Scan(&rows).Error
	if e != nil {
		fishingError(c, e)
		return
	}
	data := []gin.H{}
	for _, r := range rows {
		var u model.User
		if e = model.DB.Select("id, display_name").First(&u, r.UserID).Error; e != nil {
			fishingError(c, e)
			return
		}
		data = append(data, gin.H{"totalmoney": r.Total, "userinfo": gin.H{"NickName": u.DisplayName}})
	}
	c.JSON(200, gin.H{"code": 0, "data": data})
}
func FishingActivity(c *gin.Context) {
	rows := []model.FishingDraw{}
	e := model.DB.Where("gift_value >= ?", 50).Order("created_at DESC, id DESC").Limit(15).Find(&rows).Error
	if e != nil {
		fishingError(c, e)
		return
	}
	data := []gin.H{}
	for _, r := range rows {
		items, e := r.Results()
		if e != nil {
			fishingError(c, e)
			return
		}
		var u model.User
		if e = model.DB.Select("id, display_name").First(&u, r.UserID).Error; e != nil {
			fishingError(c, e)
			return
		}
		grouped := []gin.H{}
		counts := map[int]int{}
		for _, item := range items {
			if item.GiftPrice >= 50 {
				counts[item.GiftID]++
			}
		}
		for _, item := range items {
			if n := counts[item.GiftID]; n > 0 {
				grouped = append(grouped, gin.H{"gift_id": item.GiftID, "gift_title": item.GiftTitle, "gift_lang": item.GiftLang, "gift_pic": item.GoodsImage, "count": n})
				delete(counts, item.GiftID)
			}
		}
		if len(grouped) > 0 {
			data = append(data, gin.H{"type": r.PondID, "nickname": u.DisplayName, "data": grouped})
		}
	}
	if strings.HasSuffix(c.FullPath(), "/GetActive") {
		var latest any = nil
		if len(data) > 0 {
			latest = data[0]
		}
		c.JSON(200, gin.H{"code": 0, "alldata": latest})
		return
	}
	c.JSON(200, gin.H{"code": 0, "alldata": data})
}
func GetFishingAdmin(c *gin.Context) {
	id, e := strconv.Atoi(c.Param("pond"))
	if e != nil {
		fishingError(c, fishing.ErrConfig)
		return
	}
	p, cfg, e := model.ReadFishingConfig(id)
	if e != nil {
		fishingError(c, e)
		return
	}
	pools := []model.FishingPool{}
	if e = model.DB.Where("pond_id = ?", id).Find(&pools).Error; e != nil {
		fishingError(c, e)
		return
	}
	stock := []gin.H{}
	for _, p := range pools {
		var q []int
		if e = common.Unmarshal([]byte(p.Queue), &q); e != nil {
			fishingError(c, e)
			return
		}
		stock = append(stock, gin.H{"kind": p.Kind, "remaining": len(q) - p.Cursor})
	}
	c.JSON(200, gin.H{"success": true, "data": gin.H{"pond": p, "config": cfg, "stock": stock}})
}
func PutFishingAdmin(c *gin.Context) {
	var req model.FishingChange
	if !fishingBody(c, &req) {
		return
	}
	a, e := model.ChangeFishingConfig(c.GetInt("id"), req, time.Now())
	if e != nil {
		fishingError(c, e)
		return
	}
	c.JSON(200, gin.H{"success": true, "data": a})
}
func FishingAdminHistory(c *gin.Context) {
	rows := []model.FishingAudit{}
	if e := model.DB.Order("created_at DESC, id DESC").Limit(50).Find(&rows).Error; e != nil {
		fishingError(c, e)
		return
	}
	c.JSON(200, gin.H{"success": true, "data": rows})
}

func FishingBag(c *gin.Context) {
	bag, e := model.GetFishingBagPage(c.GetInt("id"), c.Query("after"), time.Now())
	if e != nil {
		fishingError(c, e)
		return
	}
	c.JSON(200, gin.H{"success": true, "data": bag})
}
func FishingSell(c *gin.Context) {
	var req struct {
		RequestID string                  `json:"request_id"`
		Items     []model.FishingSaleItem `json:"items"`
	}
	if !fishingBody(c, &req) {
		return
	}
	sale, e := model.SellFishingFish(c.GetInt("id"), req.RequestID, req.Items, time.Now())
	if e != nil {
		fishingError(c, e)
		return
	}
	c.JSON(200, gin.H{"success": true, "status": "sold", "data": sale})
}
func FishingSaleQuery(c *gin.Context) {
	var req struct {
		RequestID string `json:"request_id"`
	}
	if !fishingBody(c, &req) {
		return
	}
	sale, e := model.GetFishingSale(c.GetInt("id"), req.RequestID)
	if e != nil {
		fishingError(c, e)
		return
	}
	c.JSON(200, gin.H{"success": true, "status": "sold", "data": sale})
}
