package service

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
)

const aggregateChannelDisableWindow = 2 * time.Minute

type channelFailureWindow struct {
	startedAt time.Time
}

var channelFailureWindows = struct {
	sync.Mutex
	byChannelID map[int]channelFailureWindow
}{
	byChannelID: make(map[int]channelFailureWindow),
}

func formatNotifyType(channelId int, status int) string {
	return fmt.Sprintf("%s_%d_%d", dto.NotifyTypeChannelUpdate, channelId, status)
}

// disable & notify
func DisableChannel(channelError types.ChannelError, reason string) {
	common.SysLog(fmt.Sprintf("通道「%s」（#%d）发生错误，准备禁用，原因：%s", channelError.ChannelName, channelError.ChannelId, common.LocalLogPreview(reason)))

	// 检查是否启用自动禁用功能
	if !channelError.AutoBan {
		common.SysLog(fmt.Sprintf("通道「%s」（#%d）未启用自动禁用功能，跳过禁用操作", channelError.ChannelName, channelError.ChannelId))
		return
	}

	success := model.UpdateChannelStatus(channelError.ChannelId, channelError.UsingKey, common.ChannelStatusAutoDisabled, reason)
	if success {
		subject := fmt.Sprintf("通道「%s」（#%d）已被禁用", channelError.ChannelName, channelError.ChannelId)
		content := fmt.Sprintf("通道「%s」（#%d）已被禁用，原因：%s", channelError.ChannelName, channelError.ChannelId, reason)
		NotifyRootUser(formatNotifyType(channelError.ChannelId, common.ChannelStatusAutoDisabled), subject, content)
	}
}

func EnableChannel(channelId int, usingKey string, channelName string) {
	success := model.UpdateChannelStatus(channelId, usingKey, common.ChannelStatusEnabled, "")
	if success {
		subject := fmt.Sprintf("通道「%s」（#%d）已被启用", channelName, channelId)
		content := fmt.Sprintf("通道「%s」（#%d）已被启用", channelName, channelId)
		NotifyRootUser(formatNotifyType(channelId, common.ChannelStatusEnabled), subject, content)
	}
}

func ShouldDisableChannel(err *types.NewAPIError) bool {
	if IsAuthenticatedNativeHistoryRejection(err) {
		return false
	}
	if !common.AutomaticDisableChannelEnabled {
		return false
	}
	if err == nil {
		return false
	}
	if types.IsChannelError(err) {
		return true
	}
	if types.IsSkipRetryError(err) {
		return false
	}
	if operation_setting.ShouldDisableByStatusCode(err.StatusCode) {
		return true
	}

	lowerMessage := strings.ToLower(err.Error())
	search, _ := AcSearch(lowerMessage, operation_setting.AutomaticDisableKeywords, true)
	return search
}

func ShouldDisableChannelForError(channelError types.ChannelError, err *types.NewAPIError) bool {
	if !ShouldDisableChannel(err) {
		return false
	}
	if !isAggregateTransientChannelError(err) {
		RecordChannelSuccess(channelError.ChannelId)
		return true
	}

	now := time.Now()
	channelFailureWindows.Lock()
	window := channelFailureWindows.byChannelID[channelError.ChannelId]
	if window.startedAt.IsZero() {
		window.startedAt = now
		channelFailureWindows.byChannelID[channelError.ChannelId] = window
		channelFailureWindows.Unlock()
		common.SysLog(fmt.Sprintf("channel #%d transient failure observed, delaying auto-disable for %s: %s",
			channelError.ChannelId, aggregateChannelDisableWindow, common.LocalLogPreview(err.ErrorWithStatusCode())))
		return false
	}
	shouldDisable := !now.Before(window.startedAt.Add(aggregateChannelDisableWindow))
	channelFailureWindows.Unlock()
	return shouldDisable
}

func RecordChannelSuccess(channelId int) {
	if channelId == 0 {
		return
	}
	channelFailureWindows.Lock()
	delete(channelFailureWindows.byChannelID, channelId)
	channelFailureWindows.Unlock()
}

func isAggregateTransientChannelError(err *types.NewAPIError) bool {
	if err == nil || types.IsChannelError(err) {
		return false
	}
	switch err.StatusCode {
	case 408, 429, 500, 502, 503, 504:
		return true
	}
	switch strings.ToLower(strings.TrimSpace(string(err.GetErrorCode()))) {
	case "system_cpu_overloaded",
		"system_memory_overloaded",
		"system_disk_overloaded",
		"model_cooldown",
		"auth_unavailable",
		"do_request_failed":
		return true
	default:
		return false
	}
}

func ShouldEnableChannel(newAPIError *types.NewAPIError, status int) bool {
	if !common.AutomaticEnableChannelEnabled {
		return false
	}
	if newAPIError != nil {
		return false
	}
	if status != common.ChannelStatusAutoDisabled {
		return false
	}
	return true
}
