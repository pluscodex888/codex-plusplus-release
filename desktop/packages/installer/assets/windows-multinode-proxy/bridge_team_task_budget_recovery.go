package main

import (
	"bytes"
	"encoding/json"
	"io"
)

const bridgeTeamTaskBudgetRecoveryCapability = "team-task-budget-recovery/v1"
const bridgeTeamTaskBudgetRecoveryBodyLimit = 8192

// Inspect only the bounded object envelope. The gateway signs these original
// bytes under its current command authority; New API owns decision semantics.
func validBridgeTeamTaskBudgetRecoveryBody(body []byte) bool {
	if len(body) == 0 || len(body) > bridgeTeamTaskBudgetRecoveryBodyLimit {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(body))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return false
		}
		seen[key] = true
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return false
		}
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') {
		return false
	}
	_, err := d.Token()
	return err == io.EOF && len(seen) != 0
}
