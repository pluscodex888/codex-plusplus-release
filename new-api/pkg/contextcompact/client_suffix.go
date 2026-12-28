package contextcompact

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
)

// A projection retains both delivery representations of the current request.
// Private reasoning is a known protocol field, not readable recovered history.
// These lists refer only to the immutable JSON clone owned by ClientHistoryView;
// History makes independent copies before returning anything to a caller.
type clientSuffixProjection struct {
	common              []Object
	native              []Object
	hasPrivateReasoning bool
}

func projectClientHistorySuffix(items []Object) (clientSuffixProjection, error) {
	var out clientSuffixProjection
	for _, item := range items {
		if item["type"] == "agent_message" {
			// Collaboration messages are a client-owned Responses item.  A
			// plaintext envelope has a safe, lossless common projection; keep
			// the original item in the native lane so a compatible destination
			// can preserve its delegation metadata.  The shared projector also
			// rejects nested/opaque encrypted content without exposing it.
			raw, err := common.Marshal(item)
			if err != nil {
				return clientSuffixProjection{}, failure("context_compaction_client_source_gap", "The current client window contains history requiring explicit compatibility handling")
			}
			projected, handled, err := responsescompat.ProjectCollaborationHistoryItem(raw)
			if err != nil || !handled {
				// Keep the client-history admission contract stable.  The shared
				// projector may return a more specific opaque-history error, but
				// this layer must not leak that detail or treat it as readable.
				return clientSuffixProjection{}, failure("context_compaction_client_source_gap", "The current client window contains history requiring explicit compatibility handling")
			}
			var readable Object
			if err = common.Unmarshal(projected, &readable); err != nil {
				return clientSuffixProjection{}, failure("context_compaction_client_source_gap", "The current client window contains history requiring explicit compatibility handling")
			}
			out.common = append(out.common, readable)
			out.native = append(out.native, item)
			continue
		}
		readable, knownPrivate := clientNativeReadableReasoning(item)
		if knownPrivate {
			out.common = append(out.common, readable)
			out.native = append(out.native, item)
			out.hasPrivateReasoning = true
			continue
		}
		// Reuse the common-history opaque guard, but also reject unknown item
		// kinds: their payload cannot be assumed readable merely because it
		// does not use one of the known encrypted-field names.
		if !validClientWindow([]Object{item}, false) || !clientSuffixKnownReadableItem(item) {
			return clientSuffixProjection{}, failure("context_compaction_client_source_gap", "The current client window contains history requiring explicit compatibility handling")
		}
		out.common = append(out.common, item)
		out.native = append(out.native, item)
	}
	return out, nil
}

func clientSuffixKnownReadableItem(item Object) bool {
	if clientNativeKnownReadableItem(item) {
		return true
	}
	// Responses also accepts role-only input messages. Do not make a missing
	// optional type field turn an otherwise valid user message into a gap.
	if _, typed := item["type"]; typed {
		return false
	}
	switch item["role"] {
	case "system", "developer", "user", "assistant", "tool", "function":
		return true
	}
	return false
}
