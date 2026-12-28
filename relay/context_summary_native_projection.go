package relay

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func nativeCheckpointDestinationNeedsPortable(info *relaycommon.RelayInfo, body []byte) bool {
	// A desktop-owned envelope is never a native provider checkpoint, even
	// when the currently selected model is GPT. Only its matching authenticated
	// readable source can authorize a projection; this does not decrypt it.
	if hasClientOwnedCompaction(body) {
		return true
	}
	// Share target authority ordering with the actual history adaptor. Unknown
	// aliases can fall through; a genuine GPT target preserves native input.
	for _, candidate := range responseTargetModels(info, body) {
		name := strings.ToLower(strings.TrimSpace(candidate))
		if contextcompact.SupportsModel(name) {
			return true
		}
		if strings.HasPrefix(name, "gpt-") || strings.HasPrefix(name, "chatgpt-") || name == "o1" || strings.HasPrefix(name, "o1-") || name == "o3" || strings.HasPrefix(name, "o3-") || name == "o4" || strings.HasPrefix(name, "o4-") {
			return false
		}
	}
	return false
}

func hasClientOwnedCompaction(body []byte) bool {
	for _, item := range gjson.GetBytes(body, "input").Array() {
		if item.Get("type").String() != "compaction" {
			continue
		}
		content := item.Get("encrypted_content").String()
		if strings.HasPrefix(content, "codexpp_compact_v1.") || strings.HasPrefix(content, "codexpp_compact_v2.") {
			return true
		}
	}
	return false
}

// hasGatewayOwnedCompaction distinguishes the gateway's authenticated,
// portable checkpoint envelope from provider-owned opaque state. The two use
// the same Responses compaction item shape but have different recovery
// contracts; native GPT binding checks must never downgrade this envelope.
func hasGatewayOwnedCompaction(body []byte) bool {
	for _, item := range gjson.GetBytes(body, "input").Array() {
		if item.Get("type").String() == "compaction" && strings.HasPrefix(item.Get("encrypted_content").String(), "aiot-compact-") {
			return true
		}
	}
	return false
}

func hasOpaqueNativeCheckpoint(body []byte) bool {
	for _, item := range gjson.GetBytes(body, "input").Array() {
		if item.Get("type").String() == "compaction" && (item.Get("encrypted_content").String() != "" || item.Get("encrypted_reasoning").String() != "") {
			return true
		}
	}
	return false
}

func projectNativeCheckpointDestination(c *gin.Context, info *relaycommon.RelayInfo, admission *contextSummaryAdmission, snapshot *model.ContextSummarySnapshot, body []byte) ([]byte, bool, error) {
	if !hasOpaqueNativeCheckpoint(body) {
		return body, false, nil
	}
	bundle, err := service.LoadContextSummarySource(admission.cipher, admission.scope, admission.branch, snapshot)
	if err != nil {
		return body, false, err
	}
	// A preexisting portable summary may still recover a legacy checkpoint.
	// Do not mistake absence of a new native mapping for summary authority.
	if len(bundle.NativeCheckpoints) == 0 && !hasClientOwnedCompaction(body) {
		return body, false, nil
	}
	input := gjson.GetBytes(body, "input")
	restored, changed, err := service.RestoreNativeCheckpointHistory(c.Request.Context(), admission.store, admission.cipher, admission.scope, admission.branch, snapshot, []byte(input.Raw))
	if err != nil || !changed {
		return body, false, err
	}
	// Disabling capture/sender preserves the v3 reader, but cannot forward a
	// newly restored plaintext view without its authenticated CPA log guard.
	// This is a deployment switch, not a provider capability restriction.
	if !service.NativeCheckpointCaptureEnabled() {
		return body, false, errors.New("native_checkpoint_projection_protection_disabled: deployment switch disables signed protection for restored native history")
	}
	out, err := sjson.SetRawBytes(body, "input", restored)
	if err != nil {
		return body, false, err
	}
	// The restored prefix is complete; a provider continuation pointer could
	// implicitly reinsert the same history. Remove it only on this derived copy.
	for _, key := range []string{"previous_response_id", "conversation"} {
		out, err = sjson.DeleteBytes(out, key)
		if err != nil {
			return body, false, err
		}
		// Passthrough rereads the original bytes after DTO conversion. Delete
		// removes only one occurrence; never send a hidden duplicate pointer.
		if gjson.GetBytes(out, key).Exists() {
			return body, false, errors.New("native_checkpoint_continuation_conflict: duplicate provider continuation remains after readable projection")
		}
	}
	record := map[string]any{"event": "channel_history_conversion", "action": "portable_native_replaced", "reason": "authenticated_native_checkpoint_source_restored", "request_id": info.RequestId, "model": info.OriginModelName, "source_revision": snapshot.Revision, "source_digest": snapshot.SourceDigest, "before_items": len(input.Array()), "after_items": len(gjson.ParseBytes(restored).Array()), "before_bytes": len(body), "after_bytes": len(out), "compression_calls": 0}
	if info.ChannelMeta != nil {
		record["channel_id"], record["actual_model"] = info.ChannelId, info.UpstreamModelName
	}
	if raw, marshalErr := common.Marshal(record); marshalErr == nil {
		logger.LogInfo(c, string(raw))
	}
	c.Set("codexpp_history_projection", true)
	rememberNativeReadableProof(c, admission, snapshot, out)
	return out, true, nil
}

func validateNativeCheckpointDestination(info *relaycommon.RelayInfo, body []byte) error {
	if nativeCheckpointDestinationNeedsPortable(info, body) && hasOpaqueNativeCheckpoint(body) {
		// A current model name is not evidence about an old checkpoint producer.
		// In particular, same-family routing must not turn unknown source into
		// "[compaction unavailable]" and report a successful lost-history call.
		return responsescompat.ErrHistoryUnavailable
	}
	return nil
}
