package service

import (
	"encoding/json"
	"github.com/QuantumNous/new-api/model"
)

// History contains many completed turns. It must not share the item budget of
// one accepted provider completion. Derived history includes canonical JSON
// escaping and current input beside the restored checkpoint. Its aggregate is
// bounded by the cold binding budget; incoming capture remains two MiB.
const ContextSummaryHistoryMaxItems = 32768

func canonicalNativeHistoryItems(raw []byte) ([]json.RawMessage, []byte, error) {
	return canonicalNativeItemsWithBudgets(raw, ContextSummaryHistoryMaxItems, model.ContextSummaryNativeCheckpointMaxBytes)
}
