package controller

import (
	"crypto/sha256"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type smartSessionPresentation struct {
	Model     string
	ExpiresAt time.Time
}

// The registry is deliberately a short-lived compatibility layer while the
// durable canonical transcript store is rolled out. It only owns the first
// presentation model; provider state and transcript data never live here.
var smartSessionPresentations = struct {
	sync.Mutex
	items map[string]smartSessionPresentation
}{items: make(map[string]smartSessionPresentation)}

const smartSessionPresentationTTL = 24 * time.Hour

func replaceSmartSessionBody(c *gin.Context, body []byte) error {
	if c == nil || c.Request == nil {
		return fmt.Errorf("smart session request context is missing")
	}
	storage, err := common.CreateBodyStorage(body)
	if err != nil {
		return err
	}
	if previous, exists := c.Get(common.KeyBodyStorage); exists {
		if previousStorage, ok := previous.(interface{ Close() error }); ok {
			_ = previousStorage.Close()
		}
	}
	c.Set(common.KeyBodyStorage, storage)
	c.Request.Body = io.NopCloser(storage)
	c.Request.ContentLength = storage.Size()
	return nil
}

// prepareSmartSchedulingSessionRequest records the portable request and, when
// a later turn carries a provider-only continuation ID, expands it back to
// canonical inline history before any provider adaptor sees it.
func prepareSmartSchedulingSessionRequest(c *gin.Context, relayFormat types.RelayFormat, info *relaycommon.RelayInfo, request dto.Request) (dto.Request, bool, error) {
	if c == nil || info == nil || request == nil || !info.SmartSchedulingActive || info.SmartSchedulingSessionID == "" {
		return request, false, nil
	}
	responses := relayFormat == types.RelayFormatOpenAIResponses
	if relayFormat != types.RelayFormatOpenAI && !responses {
		return request, false, nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return request, false, err
	}
	body, err := storage.Bytes()
	if err != nil {
		return request, false, err
	}
	expanded, changed, drops, err := service.PrepareSmartSessionRequestWithAudit(info.SmartSchedulingSessionID, body, responses)
	for _, drop := range drops {
		id := drop.ID
		if id == "" {
			id = drop.CallID
		}
		if len(id) > 160 {
			id = id[:160]
		}
		kind := drop.Type
		if len(kind) > 80 {
			kind = kind[:80]
		}
		record := map[string]any{"event": "conversation_history_item_skipped", "stage": "smart_session", "request_id": info.RequestId, "model": info.OriginModelName, "input_index": drop.Index, "item_type": kind, "item_id": id, "reason": drop.Reason}
		record["field"] = drop.Field
		record["body"] = drop.Body
		if encoded, encodeErr := common.Marshal(record); encodeErr == nil {
			logger.LogWarn(c, string(encoded))
		}
	}
	if err != nil {
		return request, false, err
	}
	if !changed {
		if err := service.ObserveSmartSessionRequest(info.SmartSchedulingSessionID, body, responses, info.RequestId); err != nil {
			logger.LogWarn(c, "smart session cache observation skipped for request "+info.RequestId)
		}
		return request, false, nil
	}
	if err := service.ObserveSmartSessionRequest(info.SmartSchedulingSessionID, expanded, responses, info.RequestId); err != nil {
		logger.LogWarn(c, "smart session cache observation skipped for request "+info.RequestId)
	}
	if err := replaceSmartSessionBody(c, expanded); err != nil {
		return request, false, err
	}
	parsed, err := helper.GetAndValidateRequest(c, relayFormat)
	if err != nil {
		return request, false, err
	}
	return parsed, true, nil
}

func normalizedSmartSchedulingSessionID(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 256 {
		return ""
	}
	return value
}

func smartSchedulingSessionID(c *gin.Context) string {
	if c == nil {
		return ""
	}
	for _, name := range []string{"X-CodexPP-Session-Id", "Session_id"} {
		if value := normalizedSmartSchedulingSessionID(c.GetHeader(name)); value != "" {
			return value
		}
	}
	// The official server-assistant edge accepts the same identity in the
	// Responses request metadata.  Codex clients commonly send it there and
	// omit the legacy HTTP header, so treating headers as the only source made
	// the session cooldown a no-op for native compaction and subsequent turns.
	if storage, err := common.GetBodyStorage(c); err == nil {
		if body, readErr := storage.Bytes(); readErr == nil {
			for _, path := range []string{
				"metadata.session_id",
				"metadata.externalSessionId",
				"client_metadata.session_id",
				"session_id",
				"externalSessionId",
			} {
				if value := normalizedSmartSchedulingSessionID(gjson.GetBytes(body, path).String()); value != "" {
					return value
				}
			}
		}
	}
	return ""
}

func smartSchedulingSessionKey(info *relaycommon.RelayInfo, sessionID string) string {
	if info == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	seed := fmt.Sprintf("%d\x00%s\x00%s", info.UserId, info.AnswerUserID, sessionID)
	digest := sha256.Sum256([]byte(seed))
	return fmt.Sprintf("smart-session:%x", digest[:])
}

// Pool leases and signed route notices still need the authenticated session
// identity. Do not enable the retired smart routes or its presentation cache.
// Cross-pool permission is independently decided at signed pool admission.
func initializePoolSessionIdentity(c *gin.Context, info *relaycommon.RelayInfo) {
	if c == nil || info == nil {
		return
	}
	info.PresentationModelName = info.OriginModelName
	info.SmartSchedulingSessionID = smartSchedulingSessionKey(info, smartSchedulingSessionID(c))
}

// initializeSmartSchedulingSession establishes the public model identity
// before channel selection. The map is intentionally only a presentation
// alias; full transcript persistence is handled by the canonical session
// rollout and must never depend on provider response IDs.
func initializeSmartSchedulingSession(c *gin.Context, info *relaycommon.RelayInfo) {
	if c == nil || info == nil {
		return
	}
	info.PresentationModelName = info.OriginModelName
	sessionID := smartSchedulingSessionID(c)
	if sessionID != "" {
		info.SmartSchedulingSessionID = smartSchedulingSessionKey(info, sessionID)
	}
	canonical := info.RelayFormat == types.RelayFormatOpenAI || info.RelayFormat == types.RelayFormatOpenAIResponses
	if canonical {
		c.Header("X-CodexPP-Protocol", "canonical-responses-v1")
		c.Header("X-CodexPP-Model-Contract", "responses-canonical-v1")
	} else {
		return
	}
	allowed := smartSchedulingUserEnabled(c, info.UserId)
	c.Set("smart_scheduling_allowed", allowed && operation_setting.GetSmartSchedulingSetting().Enabled)
	if !allowed {
		c.Header("X-CodexPP-Smart-Scheduling", "disabled")
		c.Header("X-CodexPP-Model-View", "actual")
		return
	}
	info.SmartSchedulingActive = true
	c.Header("X-CodexPP-Smart-Scheduling", "enabled")
	c.Header("X-CodexPP-Requested-Model", info.PresentationModelName)
	if info.SmartSchedulingSessionID == "" {
		return
	}
	now := time.Now()
	smartSessionPresentations.Lock()
	defer smartSessionPresentations.Unlock()
	for key, item := range smartSessionPresentations.items {
		if !item.ExpiresAt.After(now) {
			delete(smartSessionPresentations.items, key)
		}
	}
	selectionMode := strings.ToLower(strings.TrimSpace(c.GetHeader("X-CodexPP-Model-Selection")))
	if item, ok := smartSessionPresentations.items[info.SmartSchedulingSessionID]; ok && strings.TrimSpace(item.Model) != "" && selectionMode != "manual" && selectionMode != "explicit" {
		info.PresentationModelName = item.Model
		// A changed request model is an explicit user selection from the
		// desktop composer. Automatic fallback keeps sending the pinned model,
		// so a difference here is safe to treat as a new presentation choice.
		if info.OriginModelName != "" && item.Model != info.OriginModelName {
			info.PresentationModelName = info.OriginModelName
		}
		item.ExpiresAt = now.Add(smartSessionPresentationTTL)
		if info.PresentationModelName != item.Model {
			item.Model = info.PresentationModelName
		}
		smartSessionPresentations.items[info.SmartSchedulingSessionID] = item
		return
	}
	smartSessionPresentations.items[info.SmartSchedulingSessionID] = smartSessionPresentation{
		Model: info.PresentationModelName, ExpiresAt: now.Add(smartSessionPresentationTTL),
	}
}

// Subscription idempotency keys have a 64-character database limit.
func smartBillingReference(requestID string) string {
	digest := sha256.Sum256([]byte(requestID))
	return fmt.Sprintf("glm:%x", digest[:30])
}

// A cached relay user can predate a frontend opt-out. Read only this routing
// preference from the database; failures disable fallback, not the GPT request.
func smartSchedulingUserEnabled(c *gin.Context, userID int) bool {
	if c == nil || c.Request == nil || userID <= 0 || model.DB == nil {
		return false
	}
	// Desktop clients may opt out locally without mutating the account-wide
	// preference. Opt-out is fail-closed and only disables the replacement
	// route; clients cannot use this header to enable scheduling for an account
	// that has it disabled in the profile.
	switch strings.ToLower(strings.TrimSpace(c.GetHeader("X-CodexPP-Smart-Scheduling"))) {
	case "0", "false", "off", "disabled":
		return false
	}
	var user model.User
	if err := model.DB.WithContext(c.Request.Context()).Select("setting").First(&user, "id = ?", userID).Error; err != nil {
		return false
	}
	var setting dto.UserSetting
	if strings.TrimSpace(user.Setting) != "" && common.UnmarshalJsonStr(user.Setting, &setting) != nil {
		return false
	}
	return setting.SmartSchedulingEnabled()
}

// A private summary may use the configured finite fallback chain without
// enrolling the task in the legacy session/presentation routing machinery.
// As for a normal turn, account state is authoritative and client opt-out wins.
func initializeCompactionSchedulingPermission(c *gin.Context, info *relaycommon.RelayInfo) {
	if c == nil || info == nil {
		return
	}
	allowed := operation_setting.GetSmartSchedulingSetting().Enabled && smartSchedulingUserEnabled(c, info.UserId)
	c.Set("smart_scheduling_allowed", allowed)
	if allowed {
		// Native compaction must stay on its signed provider protocol, but its
		// failure still belongs to the same conversation cooldown as the next
		// ordinary turn.  Keep only the durable identity here; do not enroll the
		// compaction request in presentation/model routing.
		info.SmartSchedulingSessionID = smartSchedulingSessionKey(info, smartSchedulingSessionID(c))
	}
}

func smartFallbackChannelAllowed(channelType int) bool {
	return channelType == constant.ChannelTypeOpenAI || channelType == constant.ChannelTypeZhipu_v4
}
