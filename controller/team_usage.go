package controller

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func teamUsageError(c *gin.Context, err error) {
	var e *dto.TeamProtocolError
	if errors.As(err, &e) {
		c.JSON(e.HTTPStatus, gin.H{"success": false, "message": e.Message, "code": e.Code})
		return
	}
	if errors.Is(err, model.ErrTeamNotFound) {
		teamError(c, err)
		return
	}
	teamFailure(c, http.StatusServiceUnavailable, "team usage unavailable")
}
func teamUsageFilter(c *gin.Context) (service.TeamUsageFilter, bool) {
	f := service.TeamUsageFilter{}
	q := c.Request.URL.Query()
	for key, values := range q {
		if len(values) != 1 || (key != "start" && key != "end" && key != "timezone_offset_minutes" && key != "cursor") {
			teamFailure(c, 400, "invalid usage query")
			return f, false
		}
	}
	start, e1 := strconv.ParseInt(q.Get("start"), 10, 64)
	end, e2 := strconv.ParseInt(q.Get("end"), 10, 64)
	offset, e3 := strconv.Atoi(q.Get("timezone_offset_minutes"))
	if e1 != nil || e2 != nil || e3 != nil {
		teamFailure(c, 400, "start, end and timezone_offset_minutes are required integers")
		return f, false
	}
	f = service.TeamUsageFilter{Start: start, End: end, TimezoneOffsetMinutes: offset}
	if err := f.Validate(); err != nil {
		teamUsageError(c, err)
		return f, false
	}
	return f, true
}
func GetTeamUsage(c *gin.Context) {
	id, ok := parseTeamID(c)
	if !ok {
		return
	}
	f, ok := teamUsageFilter(c)
	if !ok {
		return
	}
	if c.Query("cursor") != "" {
		teamFailure(c, 400, "summary does not accept a cursor")
		return
	}
	result, err := (service.TeamUsageService{DB: model.DB}).Summary(c.Request.Context(), c.GetInt("id"), id, f)
	if err != nil {
		teamUsageError(c, err)
		return
	}
	teamOK(c, result)
}
func GetTeamUsageSteps(c *gin.Context) {
	id, ok := parseTeamID(c)
	if !ok {
		return
	}
	f, ok := teamUsageFilter(c)
	if !ok {
		return
	}
	result, err := (service.TeamUsageService{DB: model.DB}).Page(c.Request.Context(), c.GetInt("id"), id, f, c.Query("cursor"))
	if err != nil {
		teamUsageError(c, err)
		return
	}
	teamOK(c, result)
}

func CompareTeamUsage(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	id, ok := parseTeamID(c)
	if !ok {
		return
	}
	var body struct {
		Start                 int64    `json:"start"`
		End                   int64    `json:"end"`
		TimezoneOffsetMinutes int      `json:"timezone_offset_minutes"`
		Models                []string `json:"models"`
	}
	if !decodeTeamRequest(c, &body) {
		return
	}
	f := service.TeamUsageFilter{Start: body.Start, End: body.End, TimezoneOffsetMinutes: body.TimezoneOffsetMinutes}
	if err := f.Validate(); err != nil {
		teamUsageError(c, err)
		return
	}
	var team model.Team
	if err := model.DB.WithContext(ctx).Where("id = ? AND user_id = ?", id, c.GetInt("id")).First(&team).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			teamUsageError(c, model.ErrTeamNotFound)
		} else {
			teamUsageError(c, err)
		}
		return
	}
	var user model.User
	err := model.DB.WithContext(ctx).Select("id", "group").First(&user, c.GetInt("id")).Error
	if err != nil {
		teamUsageError(c, err)
		return
	}
	catalog, err := model.GetEnabledModelPoolCatalogContext(ctx)
	if err != nil {
		teamUsageError(c, err)
		return
	}
	resolve := teamUsagePriceResolver(ctx, c.GetInt("id"), user.Group, catalog)
	result, err := (service.TeamUsageService{DB: model.DB}).Compare(c.Request.Context(), c.GetInt("id"), id, f, body.Models, resolve)
	if err != nil {
		teamUsageError(c, err)
		return
	}
	teamOK(c, result)
}

func teamUsagePriceResolver(ctx context.Context, userID int, userGroup string, catalog []model.ModelPoolCatalogEntry) service.TeamUsagePriceResolver {
	return func(name, usingGroup, effort string) (types.PriceData, string, error) {
		if billing_setting.GetBillingMode(name) == billing_setting.BillingModeTieredExpr {
			return types.PriceData{}, "", errors.New("expression pricing cannot be compared without its complete request variables")
		}
		groups := map[string]bool{}
		for _, entry := range catalog {
			if entry.Model != name || entry.DisabledInEveryPool() {
				continue
			}
			for _, channelID := range entry.ChannelIDs {
				var channel model.Channel
				if e := model.DB.WithContext(ctx).Select("id").Where("id = ? AND status = ?", channelID, common.ChannelStatusEnabled).First(&channel).Error; e != nil {
					if errors.Is(e, gorm.ErrRecordNotFound) {
						continue
					}
					return types.PriceData{}, "", e
				}
				g, e := model.GetBillingGroupForChannelContext(ctx, channelID, name)
				if e != nil {
					return types.PriceData{}, "", e
				}
				if g != "" {
					groups[g] = true
				}
			}
		}
		if len(groups) != 1 {
			return types.PriceData{}, "", errors.New("target billing route is missing or ambiguous")
		}
		targetGroup := ""
		for g := range groups {
			targetGroup = g
		}
		info := &relaycommon.RelayInfo{UserId: userID, UserGroup: userGroup, UsingGroup: targetGroup, OriginModelName: name, ReasoningEffort: effort}
		price, e := helper.ModelPriceHelper(&gin.Context{}, info, 0, &types.TokenCountMeta{})
		return price, targetGroup, e
	}
}
