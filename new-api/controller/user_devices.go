package controller

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func manageableUser(c *gin.Context) (*model.User, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		if err == nil {
			err = errors.New("invalid user id")
		}
		common.ApiError(c, err)
		return nil, false
	}
	user, err := model.GetUserById(id, false)
	if err != nil {
		common.ApiError(c, err)
		return nil, false
	}
	if !canManageTargetRole(c.GetInt("role"), user.Role) {
		common.ApiErrorI18n(c, i18n.MsgUserNoPermissionSameLevel)
		return nil, false
	}
	return user, true
}

func GetUserDevices(c *gin.Context) {
	user, ok := manageableUser(c)
	if !ok {
		return
	}
	devices, err := model.ListAnswerUserDevices(c.Request.Context(), user)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, devices)
}

func GetUserDeviceLogs(c *gin.Context) {
	user, ok := manageableUser(c)
	if !ok {
		return
	}
	terminalID, err := strconv.ParseInt(c.Param("terminal_id"), 10, 64)
	if err != nil || terminalID <= 0 {
		common.ApiError(c, errors.New("invalid terminal id"))
		return
	}
	hours, _ := strconv.Atoi(c.DefaultQuery("hours", "24"))
	logs, err := model.GetAnswerUserDeviceLogs(c.Request.Context(), user, terminalID, hours)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "device not found"})
			return
		}
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, logs)
}

func DownloadUserDeviceLogs(c *gin.Context) {
	user, ok := manageableUser(c)
	if !ok {
		return
	}
	terminalID, err := strconv.ParseInt(c.Param("terminal_id"), 10, 64)
	if err != nil || terminalID <= 0 {
		common.ApiError(c, errors.New("invalid terminal id"))
		return
	}
	archive, filename, err := model.BuildAnswerUserDeviceLogArchive(c.Request.Context(), user, terminalID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "device not found"})
			return
		}
		common.ApiError(c, err)
		return
	}
	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", `attachment; filename="`+filename+`"`)
	c.Data(http.StatusOK, "application/zip", archive)
}
