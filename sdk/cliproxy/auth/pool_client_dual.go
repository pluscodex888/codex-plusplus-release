package auth

import (
	"bytes"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/nativehistory"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Called only after the original billing Finish accepted this exact stage.
// An unavailable optional proof never changes paid output, retries or routing.
func attestPaidClientDual(leaf *PoolLeafResult, receipt poolrouting.Claims, paidReceipt string, stream bool, now time.Time) string {
	if leaf == nil || leaf.ClientDual == nil || paidReceipt == "" || receipt.Kind != "receipt" || receipt.Outcome != "success" || !leaf.Outcome.Complete || leaf.Outcome.Err != nil {
		return ""
	}
	pool := nativehistory.ClientDualPoolBinding{RequestDigest: receipt.RequestDigest, PlanRevision: receipt.PlanRevision, StageIndex: receipt.StageIndex, Nonce: receipt.Nonce}
	if !stream {
		if len(leaf.Terminal) != 1 {
			return ""
		}
		token, err := leaf.ClientDual.AttestCompleted(pool, leaf.Terminal[0], now)
		if err != nil {
			return ""
		}
		return token
	}
	// Keep every byte of all other events. Multiple/ambiguous completions or
	// non-verbatim joined SSE data simply receive no optional attestation.
	index := -1
	var event, output []byte
	for i, packet := range leaf.Terminal {
		for _, raw := range poolLeafJSONPackets(packet) {
			if gjson.GetBytes(raw, "type").String() != "response.completed" {
				continue
			}
			if index != -1 || gjson.GetBytes(raw, nativehistory.ClientDualAttestationField).Exists() || bytes.Count(packet, raw) != 1 {
				return ""
			}
			response := gjson.GetBytes(raw, "response")
			if !response.IsObject() {
				return ""
			}
			index, event, output = i, raw, []byte(response.Raw)
		}
	}
	if index < 0 {
		return ""
	}
	token, err := leaf.ClientDual.AttestCompleted(pool, output, now)
	if err != nil {
		return ""
	}
	withProof, err := sjson.SetBytes(event, nativehistory.ClientDualAttestationField, token)
	if err != nil {
		return ""
	}
	updated := append([][]byte(nil), leaf.Terminal...)
	updated[index] = bytes.Replace(leaf.Terminal[index], event, withProof, 1)
	leaf.Terminal = updated
	return token
}
