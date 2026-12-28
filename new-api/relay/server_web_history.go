package relay

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	"github.com/QuantumNous/new-api/pkg/serverweb"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// serverWebThreadID accepts the established PC/mobile wire aliases. It never
// uses model, prompt, user affinity or response ID as a substitute for a thread.
func serverWebThreadID(c *gin.Context, original serverweb.Object) string {
	if c != nil && c.Request != nil {
		for _, key := range []string{"x-codex-thread-id", "x-codex-session-id", "x-openai-conversation-id", "openai-conversation-id"} {
			if id := strings.TrimSpace(c.GetHeader(key)); id != "" {
				return id
			}
		}
	}
	for _, keys := range [][]string{
		{"thread_id", "threadId", "codex_thread_id", "codexThreadId", "x-codex-thread-id"},
		{"session_id", "sessionId", "codex_session_id", "codexSessionId", "conversation_id", "conversationId"},
	} {
		for _, container := range []string{"client_metadata", "metadata", "responsesapiClientMetadata", ""} {
			value := original
			if container != "" {
				value, _ = original[container].(map[string]any)
			}
			for _, key := range keys {
				if id, ok := value[key].(string); ok && strings.TrimSpace(id) != "" {
					return strings.TrimSpace(id)
				}
			}
		}
	}
	return ""
}

func serverWebScope(c *gin.Context, original serverweb.Object, info *relaycommon.RelayInfo) string {
	thread := serverWebThreadID(c, original)
	// Preserve the old account/token scope for anonymous opaque receipt IDs.
	// Query-cache reuse is separately disabled when thread identity is absent.
	if thread == "" {
		thread = "<nil>"
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%s", info.UserId, info.TokenId, thread))))
}

func restoreServerWebHistory(c *gin.Context, info *relaycommon.RelayInfo, raw []byte) ([]byte, error) {
	return restoreServerWebHistoryWithRecovery(c, info, raw, func(body []byte) ([]byte, error) {
		return recoverConversationHistory(c, info, body)
	})
}

// The server-assistant raw handoff is canonical context, not the selected
// provider's wire format. Keep valid metadata, tool payloads, model and unknown
// controls intact while applying the same tenant-scoped receipt recovery.
func restoreCanonicalServerAssistantHistory(c *gin.Context, info *relaycommon.RelayInfo, raw []byte) ([]byte, error) {
	if c != nil && info != nil {
		if expanded, _, handled, err := expandClientHistory(c, info.UserId, raw); handled {
			if err != nil { return nil, err }
			raw = expanded
		}
	}
	// The private assistant envelope is the one body that can be reused by
	// several CPA pool stages.  Recover receipts first, then project any
	// authenticated foreign opaque checkpoint to the common portable summary.
	// This keeps the inner finite fallback chain provider-neutral without
	// guessing which stage will ultimately receive the request.
	recoverCanonical := func(body []byte) ([]byte, error) {
		if deferNativeHistoryToCPA(c, info, body) {
			return body, nil
		}
		recovered, drops, err := responsescompat.RecoverHistoryWithAudit(body)
		if err == nil { err = bindClientHistoryWireTransform(c, info, body, recovered) }
		for _, drop := range drops {
			id := drop.ID
			if id == "" {
				id = drop.CallID
			}
			logConversationHistoryDrop(c, info, drop.Index, drop.Type, id, drop.Reason, drop)
		}
		return recovered, err
	}
	recover := func(body []byte) ([]byte, error) {
		recovered, err := recoverCanonical(body)
		if err != nil {
			return nil, err
		}
		recovered, err = projectCompletedConversationHistory(c, info, recovered)
		if err != nil {
			return nil, err
		}
		// This canonical copy is signed into raw_request before the assistant
		// is selected. A clean ordinary part cannot make its opaque twin safe.
		if hasClientOwnedCompaction(recovered) {
			return nil, responsescompat.ErrHistoryUnavailable
		}
		return recovered, nil
	}
	// Validate controls and drop malformed/ambiguous items before decoding a
	// map could collapse duplicate keys. Results with a parent stay pending
	// until that parent's owner has had the opportunity to restore its calls.
	checked, err := recover(raw)
	if err != nil {
		return nil, err
	}
	return restoreServerWebHistoryWithRecovery(c, info, checked, recover)
}

func restoreServerWebHistoryWithRecovery(c *gin.Context, info *relaycommon.RelayInfo, raw []byte, recover func([]byte) ([]byte, error)) ([]byte, error) {
	if c != nil && info != nil {
		if expanded, _, handled, err := expandClientHistory(c, info.UserId, raw); handled {
			if err != nil { return nil, err }
			// v5 history is client-carried. Legacy receipt storage cannot fill
			// or replace any part of its business history.
			return recover(expanded)
		}
	}
	if !json.Valid(raw) {
		return nil, fmt.Errorf("invalid history request JSON")
	}
	var request serverweb.Object
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&request); err != nil {
		return nil, err
	}
	// Load scope from the original body: compact DTOs need not retain extension
	// metadata, and the mapped model must not change the receipt's owner.
	var scope string
	changed, err := serverweb.RestoreHistory(request, func(id string) ([]serverweb.Object, error) {
		if scope == "" {
			storage, err := common.GetBodyStorage(c)
			if err != nil {
				return nil, err
			}
			body, err := storage.Bytes()
			if err != nil {
				return nil, err
			}
			var original serverweb.Object
			if err = common.Unmarshal(body, &original); err != nil {
				return nil, err
			}
			scope = serverWebScope(c, original, info)
		}
		data, found, err := getServerWebReceipt(scope + ":" + id)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, fmt.Errorf("%w: %s", serverweb.ErrHistoryNotFound, id)
		}
		if !json.Valid([]byte(data)) {
			return nil, fmt.Errorf("invalid recorded history JSON")
		}
		var receipt []serverweb.Object
		decoder := json.NewDecoder(strings.NewReader(data))
		decoder.UseNumber()
		err = decoder.Decode(&receipt)
		return receipt, err
	}, func(drop serverweb.HistoryDrop) {
		logConversationHistoryDrop(c, info, drop.Index, drop.Type, drop.ID, drop.Reason, responsescompat.HistoryDrop{Body: drop.Body})
	})
	if err != nil {
		return nil, err
	}
	if !changed {
		return recover(raw)
	}
	encoded, err := common.Marshal(request)
	if err != nil {
		return nil, err
	}
	return recover(encoded)
}
