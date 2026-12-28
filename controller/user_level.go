package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/userlevel"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type userLevelTaskPayload struct {
	BusinessDate string `json:"business_date"`
}
type userLevelHandler struct{}

const userLevelRankingLimit = 300

// Registration email is an admin-only ranking projection, never routing metadata.
type userLevelRankingItem struct {
	model.UserLevelView
	Email string `json:"email"`
}

func (userLevelHandler) Type() string            { return "user_level_snapshot" }
func (userLevelHandler) Enabled() bool           { return true }
func (userLevelHandler) Interval() time.Duration { return 15 * time.Minute }
func (userLevelHandler) NewPayload() any         { return nil }
func (userLevelHandler) ScheduledPayload(now time.Time, latest *model.SystemTask) (any, bool) {
	_, start, _ := userlevel.Window(now)
	payload := userLevelTaskPayload{start.Format("2006-01-02")}
	if latest != nil {
		var previous userLevelTaskPayload
		if latest.DecodePayload(&previous) == nil && previous.BusinessDate >= payload.BusinessDate && latest.Status == model.SystemTaskStatusSucceeded {
			return nil, false
		}
		if latest.Status == model.SystemTaskStatusFailed && now.Unix()-latest.UpdatedAt < 15*60 {
			return nil, false
		}
	}
	return payload, true
}
func (userLevelHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	var payload userLevelTaskPayload
	if err := task.DecodePayload(&payload); err != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, nil, err)
		return
	}
	batch, err := service.BuildUserLevelSnapshot(ctx, payload.BusinessDate)
	if err != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, nil, err)
		return
	}
	finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusSucceeded, batch, nil)
}

func GetUserLevelRanking(c *gin.Context) {
	page := 1
	if raw := c.Query("page"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 || parsed > userLevelRankingLimit {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid page"})
			return
		}
		page = parsed
	}
	pageSize := 50
	if raw := c.Query("page_size"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 || parsed > userLevelRankingLimit {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid page_size"})
			return
		}
		pageSize = parsed
	}
	limit := pageSize
	if raw := c.Query("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid limit"})
			return
		}
		if parsed > userLevelRankingLimit {
			parsed = userLevelRankingLimit
		}
		limit = parsed
	}
	date := c.Query("business_date")
	var batch *model.UserLevelBatch
	var err error
	if date == "" {
		batch, err = model.LatestUserLevelBatch(model.DB.WithContext(c.Request.Context()))
	} else {
		if _, parseErr := time.Parse("2006-01-02", date); parseErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid business_date"})
			return
		}
		batch = &model.UserLevelBatch{}
		err = model.DB.WithContext(c.Request.Context()).Where("business_date = ?", date).First(batch).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && batch == nil) {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "USER_LEVEL_SNAPSHOT_NOT_FOUND"})
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	rows := make([]model.UserLevelSnapshot, 0)
	if err := model.DB.WithContext(c.Request.Context()).Where("business_date = ? AND rank_position > 0 AND rank_position <= ?", batch.BusinessDate, userLevelRankingLimit).Order("rank_position ASC").Offset((page - 1) * limit).Limit(limit).Find(&rows).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	ids := make([]int, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.UserID)
	}
	emails := make(map[int]string, len(rows))
	if len(ids) > 0 {
		var users []model.User
		if err := model.DB.WithContext(c.Request.Context()).Select("id", "email").Where("id IN ?", ids).Find(&users).Error; err != nil {
			common.ApiError(c, err)
			return
		}
		for _, user := range users {
			emails[user.Id] = user.Email
		}
	}
	stale, expired := model.UserLevelFreshness(batch, time.Now())
	items := make([]userLevelRankingItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, userLevelRankingItem{UserLevelView: model.UserLevelView{UserLevelSnapshot: row, PoolSize: batch.PoolSize, ComputedAt: batch.ComputedAt, InputVersion: batch.InputVersion, Stale: stale, Expired: expired}, Email: emails[row.UserID]})
	}
	c.Header("Cache-Control", "no-store")
	total := min(batch.EligibleUsers, userLevelRankingLimit)
	pages := (total + limit - 1) / limit
	common.ApiSuccess(c, gin.H{"snapshot": batch, "items": items, "returned_count": len(rows), "business_date": batch.BusinessDate, "computed_at": batch.ComputedAt, "input_version": batch.InputVersion, "total_eligible_users": batch.EligibleUsers, "total": total, "page": page, "page_size": limit, "total_pages": pages})
}

func GetSelfRoutingStatus(c *gin.Context) {
	started := time.Now()
	view, err := model.CurrentUserRoutingView(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	levelSource := "automatic"
	if view.ManualOverride != "" {
		levelSource = "manual"
	}
	credentialGroup := strings.ToLower(strings.TrimSpace(c.Query("credential_group")))
	if credentialGroup == "" {
		credentialGroup, err = managedRoutingCredentialGroup(view.UserID)
		if err != nil {
			common.SysLog(fmt.Sprintf("user-routing.status result=unavailable reason=credential_group_lookup_failed request_id=%s elapsed_ms=%d", c.GetString(common.RequestIdKey), time.Since(started).Milliseconds()))
			if routingStatusClientCancelled(c) {
				return
			}
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "ROUTING_STATUS_UNAVAILABLE"})
			return
		}
	}
	status, err := service.FetchUserRoutingStatus(c.Request.Context(), view, credentialGroup)
	if err != nil {
		common.SysLog(fmt.Sprintf("user-routing.status result=unavailable reason=%s request_id=%s level=%s source=%s elapsed_ms=%d", service.RoutingStatusFailureReason(err), c.GetString(common.RequestIdKey), view.Level, levelSource, time.Since(started).Milliseconds()))
		if routingStatusClientCancelled(c) {
			return
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "ROUTING_STATUS_UNAVAILABLE", "routing_level": view})
		return
	}
	reason := ""
	if view.Stale {
		reason = "USER_LEVEL_SNAPSHOT_STALE"
	}
	if view.Expired {
		reason = "USER_LEVEL_SNAPSHOT_EXPIRED"
		status.MatchingEnabled = false
	}
	common.SysLog(fmt.Sprintf("user-routing.status result=ok request_id=%s level=%s source=%s matching_enabled=%t selection_enabled=%t expired=%t elapsed_ms=%d", c.GetString(common.RequestIdKey), view.Level, levelSource, status.MatchingEnabled, status.SessionSelectionEnabled, view.Expired, time.Since(started).Milliseconds()))
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, gin.H{"credential_group": credentialGroup, "routing_level": view, "user_level": view.Level, "level_business_date": view.BusinessDate, "level_score": view.Score, "level_stale": view.Stale, "input_version": view.InputVersion, "reason": reason, "matching_enabled": status.MatchingEnabled, "session_selection_enabled": status.SessionSelectionEnabled, "policy_version": status.PolicyVersion, "server_time": status.ServerTime, "sessions": status.Sessions, "user_capacity": status.UserCapacity, "vip_usage": status.VIPUsage, "channels": status.Channels, "last_decision": status.LastDecision})
}

func routingStatusClientCancelled(c *gin.Context) bool {
	if !errors.Is(c.Request.Context().Err(), context.Canceled) {
		return false
	}
	// Record the closed client explicitly; a canceled read is not an upstream 503.
	c.AbortWithStatus(499)
	return true
}

func GetSelfRoutingLevel(c *gin.Context) {
	view, err := model.CurrentUserRoutingView(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, view)
}
