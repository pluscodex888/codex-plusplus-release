package relay

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/QuantumNous/new-api/pkg/contextcompact"
)

// This is a client-side storage view, never an upstream request extension.
// Keep the portable packet as the canonical output for older clients and for
// any local persistence failure. The entire completed native window replaces
// it in the enhanced client's CLI counting view; never extract one checkpoint.
func clientHistoryNativeView(cycle contextcompact.ClientCycle, packet contextcompact.Object) map[string]any {
	if cycle.Native.Status != "ready" || len(cycle.Native.Items) == 0 {
		return nil
	}
	found := false
	for _, item := range cycle.Native.Items {
		if item == nil {
			return nil
		}
		if item["type"] != "compaction" {
			continue
		}
		cipher, ok := item["encrypted_content"].(string)
		if !ok || cipher == "" || strings.HasPrefix(cipher, "aiot-compact-") || strings.HasPrefix(cipher, "codexpp_compact_") {
			return nil
		}
		found = true
	}
	if !found {
		return nil
	}
	portable, ok := packet["encrypted_content"].(string)
	if !ok || packet["type"] != "compaction" || !strings.HasPrefix(portable, "aiot-compact-v5:") {
		return nil
	}
	sum := sha256.Sum256([]byte(portable))
	return map[string]any{"version": 1, "packet_sha256": hex.EncodeToString(sum[:]), "items": cycle.Native.Items}
}
