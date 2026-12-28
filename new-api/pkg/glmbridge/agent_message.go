package glmbridge

import "github.com/QuantumNous/new-api/pkg/responsescompat"

// All function-only routes share the same readable-history classification.
// In particular, namespace/custom tools cannot turn encrypted state into text
// before the native provider adapter gets a chance to validate its provenance.
func functionCollaborationHistory(raw []byte) ([]byte, bool, error) {
	projected, handled, err := responsescompat.ProjectCollaborationHistoryItem(raw)
	if err != nil {
		return nil, handled, invalidRequest(err.Error())
	}
	return projected, handled, nil
}
