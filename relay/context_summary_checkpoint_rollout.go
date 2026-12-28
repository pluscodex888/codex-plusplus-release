package relay

import (
	"errors"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/pkg/contextcompact"
)

const contextSummaryCheckpointWriteVersionEnv = "CONTEXT_SUMMARY_CHECKPOINT_WRITE_VERSION"
const contextSummaryCheckpointWireEncodingEnv = "CONTEXT_SUMMARY_CHECKPOINT_WIRE_ENCODING"

// The logical v1/v2 write contract remains independent of representation.
// Reader-first deployments keep this empty/inline until every receiving
// instance and the retained rollback binary can read the v3 outer envelope.
// Only gzip-v3 enables both the new writer and final complete-wire gate.
func contextSummaryCheckpointWireEncoding() (string, error) {
	switch strings.TrimSpace(os.Getenv(contextSummaryCheckpointWireEncodingEnv)) {
	case "", "inline":
		return "inline", nil
	case "gzip-v3":
		return "gzip-v3", nil
	default:
		return "", errors.New("context_summary_checkpoint_wire_encoding_invalid")
	}
}

// Deploy the reader before enabling v2 writes. The default keeps the original
// v1 wire format until a tested v2-capable rollback binary is retained. This
// switch affects writes only: both formats remain readable in either mode.
func contextSummaryCheckpointWriteBinding(binding *contextcompact.SummaryBinding) (*contextcompact.SummaryBinding, error) {
	switch strings.TrimSpace(os.Getenv(contextSummaryCheckpointWriteVersionEnv)) {
	case "", "1":
		return nil, nil
	case "2":
		return binding, nil
	default:
		return nil, errors.New("context_summary_checkpoint_write_version_invalid")
	}
}
