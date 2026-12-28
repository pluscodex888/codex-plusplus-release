package relay

import (
	"encoding/json"
	"errors"

	"github.com/QuantumNous/new-api/pkg/contextcompact"
)

// sealContextSummaryCheckpoint owns the representation fallback and final
// publication gate. Callers supply the real codec operations for the same
// authenticated history, prefix and logical binding; this helper never
// generates a summary or changes the durable job/settlement.
func sealContextSummaryCheckpoint(mode string, originalInput json.RawMessage, prefix []contextcompact.Object,
	sealCompressed, sealInline func() (contextcompact.Object, error),
) (contextcompact.Object, error) {
	var item contextcompact.Object
	var err error
	switch mode {
	case "inline":
		item, err = sealInline()
	case "gzip-v3":
		item, err = sealCompressed()
		if errors.Is(err, contextcompact.ErrCompressedCheckpointBudgetExceeded) {
			// Only the compressed representation's capacity error permits
			// fallback. The inline result must still pass the same wire gate.
			item, err = sealInline()
		}
	default:
		return nil, errors.New("context_summary_checkpoint_wire_encoding_invalid")
	}
	if err != nil {
		return nil, errors.New("context_summary_v2_seal_failed")
	}
	if mode == "gzip-v3" {
		if _, err := checkContextSummaryWireReduction(originalInput, item, prefix); err != nil {
			return nil, err
		}
	}
	return item, nil
}
