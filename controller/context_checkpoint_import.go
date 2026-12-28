package controller

import (
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/modelidentity"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

const contextCheckpointImportMaxRequestBytes = 2 << 20

// Capabilities describe the installed data protocol, not provider model
// availability. Reading them cannot create a session or renew its retention.
func ContextCheckpointCapabilities(c *gin.Context) {
	contextCheckpointCapabilitiesUsing(c, model.NewContextSummaryStore(model.DB, nil))
}

func contextCheckpointCapabilitiesUsing(c *gin.Context, store *model.ContextSummaryStore) {
	scope, ok := contextCheckpointImportScope(c)
	if !ok {
		return
	}
	view := gin.H{
		"version":           "aiot.context-migration.v1",
		"checkpoint_import": "aiot.client-checkpoint-import.v1",
		"branch":            "main", "max_request_bytes": contextCheckpointImportMaxRequestBytes,
		"max_receipts_per_request": 16, "imports_header": "X-AiOpenTool-Checkpoint-Imports",
		"provenance": "client_reported", "source_revision": int64(0), "epoch": int64(0), "expired": false,
		// Import support alone must never turn off unrelated client adapters.
		"client_model_adapters_retired": false,
		// This compiled operation is a separate, explicitly negotiated request.
		// Advertising it does not schedule a paid call or assert a lane is ready.
		"client_history_common": gin.H{
			"version": 1, "operation": "common_v1", "enabled": true,
			"packet_version": 5, "max_input_bytes": 16 << 20,
			"receipt_version": 1, "packet_sha256": "encrypted_content_utf8",
			"independent_request": true, "automatic": false,
		},
		// Optional native completion uses the existing explicit compact endpoint.
		// The client owns its job/CAS and must not wait before ordinary delivery.
		"client_history_native": gin.H{
			"version": 1, "operation": "compact", "enabled": operation_setting.IsGPTNativeDualEnabled(),
			"packet_version": 5, "receipt_version": 1,
			"independent_request": true, "automatic": false,
		},
	}
	if modelidentity.AdvertiseReady() {
		view["server_compatibility"] = gin.H{
			"version": "aiot.server-compatibility.v1",
			"features": []gin.H{{
				"id": "model_identity_prompt", "version": 1, "directions": []string{"request"},
			}},
		}
	}
	session, expired, err := store.CheckpointImportSession(c.Request.Context(), scope)
	if err != nil {
		if !errors.Is(err, model.ErrContextSummaryNotFound) {
			contextCheckpointImportError(c, err)
			return
		}
		view["session_exists"] = false
	} else {
		view["session_exists"], view["epoch"], view["expires_at"] = true, session.LifecycleEpoch, session.ExpiresAt
		if expired {
			next := session.LifecycleEpoch + 1
			if session.LifecycleEpoch < 1 || next <= session.LifecycleEpoch {
				contextCheckpointImportError(c, model.ErrContextSummaryInvalid)
				return
			}
			view["expired"], view["next_epoch"] = true, next
			c.Header("Cache-Control", "no-store")
			c.JSON(http.StatusOK, view)
			return
		}
		snapshot, readErr := store.Metadata(c.Request.Context(), scope, "main")
		if readErr != nil && !errors.Is(readErr, model.ErrContextSummaryNotFound) {
			contextCheckpointImportError(c, readErr)
			return
		}
		if snapshot != nil {
			view["source_revision"] = snapshot.Revision
		}
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, view)
}

// The write uses ordinary authenticated relay credentials without creating a
// billable model request. Owner and session are never accepted from JSON.
func ContextCheckpointImport(c *gin.Context) {
	scope, ok := contextCheckpointImportScope(c)
	if !ok {
		return
	}
	loadKey := model.GetOrCreateContextCompactionKey
	if c.Request.Method == http.MethodGet {
		loadKey = model.LoadContextCompactionKey
	}
	key, err := loadKey(c.Request.Context())
	if err != nil {
		contextCheckpointImportError(c, err)
		return
	}
	cipher, err := service.NewContextSummaryCipher(key)
	if err != nil {
		contextCheckpointImportError(c, err)
		return
	}
	contextCheckpointImportUsing(c, model.NewContextSummaryStore(model.DB, nil), cipher, scope)
}

func contextCheckpointImportUsing(c *gin.Context, store *model.ContextSummaryStore, cipher *service.ContextSummaryCipher, scope model.ContextSummaryScope) {
	c.Header("Cache-Control", "no-store")
	if c.Request.Method == http.MethodGet {
		id := c.Query("receipt_id")
		if len(id) != 64 || id != strings.ToLower(id) || len(c.Request.URL.Query()["receipt_id"]) != 1 {
			contextCheckpointImportError(c, model.ErrContextSummaryInvalid)
			return
		}
		if _, err := hex.DecodeString(id); err != nil {
			contextCheckpointImportError(c, model.ErrContextSummaryInvalid)
			return
		}
		receipt, _, _, err := service.LoadContextSummaryCheckpointImport(c.Request.Context(), store, cipher, scope, id)
		if err != nil {
			contextCheckpointImportError(c, err)
			return
		}
		// Read back persisted/decrypted bytes before acknowledging the receipt;
		// private history itself is never returned by this public metadata route.
		c.JSON(http.StatusOK, receipt)
		return
	}
	if c.Request.Method != http.MethodPost {
		c.Status(http.StatusMethodNotAllowed)
		return
	}
	reader := http.MaxBytesReader(c.Writer, c.Request.Body, contextCheckpointImportMaxRequestBytes)
	defer reader.Close()
	body, err := io.ReadAll(reader)
	if err != nil {
		var oversized *http.MaxBytesError
		if errors.As(err, &oversized) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "checkpoint_import_too_large"})
		} else {
			contextCheckpointImportError(c, model.ErrContextSummaryInvalid)
		}
		return
	}
	var request service.ContextSummaryCheckpointImportRequest
	if common.DecodeJsonStrict(body, &request) != nil {
		contextCheckpointImportError(c, model.ErrContextSummaryInvalid)
		return
	}
	receipt, err := service.ImportContextSummaryCheckpoint(c.Request.Context(), store, cipher, scope, request)
	if err != nil {
		contextCheckpointImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, receipt)
}

func contextCheckpointImportScope(c *gin.Context) (model.ContextSummaryScope, bool) {
	owner := common.GetContextKeyInt(c, constant.ContextKeyUserId)
	if owner <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "context_summary_owner_required"})
		return model.ContextSummaryScope{}, false
	}
	first, second := c.GetHeader("X-CodexPP-Session-Id"), c.GetHeader("Session_id")
	if len(c.Request.Header.Values("X-CodexPP-Session-Id")) > 1 || len(c.Request.Header.Values("Session_id")) > 1 ||
		(first != "" && second != "" && first != second) {
		contextCheckpointImportError(c, model.ErrContextSummaryInvalid)
		return model.ContextSummaryScope{}, false
	}
	if first == "" {
		first = second
	}
	if first == "" || len(first) > 256 || strings.TrimSpace(first) != first || strings.ContainsAny(first, "\x00\r\n") {
		contextCheckpointImportError(c, model.ErrContextSummaryInvalid)
		return model.ContextSummaryScope{}, false
	}
	return model.ContextSummaryScope{OwnerUserID: owner, SessionID: first}, true
}

func contextCheckpointImportError(c *gin.Context, err error) {
	status, code := http.StatusServiceUnavailable, "checkpoint_import_store_unavailable"
	switch {
	case errors.Is(err, model.ErrContextSummaryInvalid):
		status, code = http.StatusBadRequest, "checkpoint_import_invalid"
	case errors.Is(err, model.ErrContextSummaryNotFound):
		status, code = http.StatusNotFound, "checkpoint_import_not_found"
	case errors.Is(err, model.ErrContextSummaryExpired):
		status, code = http.StatusGone, "checkpoint_import_expired"
	case errors.Is(err, model.ErrContextSummaryConflict):
		status, code = http.StatusConflict, "checkpoint_import_conflict"
	case errors.Is(err, model.ErrContextSummaryQuota):
		status, code = http.StatusInsufficientStorage, "checkpoint_import_capacity_exceeded"
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(status, gin.H{"error": code})
}
