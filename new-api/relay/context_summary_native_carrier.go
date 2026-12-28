package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/gin-gonic/gin"
)

const contextSummaryNativeCarrierEnabledEnv = "CONTEXT_SUMMARY_NATIVE_CARRIER_ENABLED"
const contextSummaryNativeCarrierKey = "context_summary_protected_native_carrier"

type contextSummaryNativeCarrier struct {
	inputSHA string
	item     contextcompact.Object
}

// This writer is independent from native capture. Missing optional server
// source is not permission to discard the client's complete native item.
func contextSummaryNativeCarrierEnabled() bool {
	return strings.TrimSpace(os.Getenv(contextSummaryNativeCarrierEnabledEnv)) == "1"
}

func protectedNativeCarrier(input []byte) (contextcompact.Object, error) {
	var items []contextcompact.Object
	if len(input) > 16<<20 || common.DecodeJsonStrict(input, &items) != nil || len(items) == 0 {
		return nil, model.ErrContextSummaryInvalid
	}
	var carrier contextcompact.Object
	for index, item := range items {
		if len(item) == 0 || (item["type"] == "compaction_trigger" && index != len(items)-1) {
			return nil, model.ErrContextSummaryInvalid
		}
		if item["type"] != "compaction" {
			continue
		}
		if carrier != nil || !contextcompact.IsProtectedNativeCarrier(item) {
			return nil, model.ErrContextSummaryInvalid
		}
		carrier = item
	}
	if carrier == nil {
		return nil, model.ErrContextSummaryInvalid
	}
	return carrier, nil
}

// Called only after authenticated restoration returned the precise missing
// binding sentinel. No stale source, identity, storage or decryption error is
// recoverable here. The ordinary durable generator keeps its existing CAS and
// source eligibility checks; this marker grants only inert preservation.
func prepareProtectedNativeCarrier(c *gin.Context, input []byte) (func(), error) {
	carrier, err := protectedNativeCarrier(input)
	if err != nil {
		return nil, err
	}
	if _, _, err = requireContextSummaryWireInput(c, input); err != nil {
		return nil, err
	}
	prior, exists := c.Get(contextSummaryNativeCarrierKey)
	c.Set(contextSummaryNativeCarrierKey, contextSummaryNativeCarrier{inputSHA: contextSummaryWireHash(input), item: carrier})
	return func() {
		if exists {
			c.Set(contextSummaryNativeCarrierKey, prior)
		} else {
			delete(c.Keys, contextSummaryNativeCarrierKey)
		}
	}, nil
}

func nativeCarrierForInput(c *gin.Context, input []byte) (contextcompact.Object, error) {
	value, exists := c.Get(contextSummaryNativeCarrierKey)
	if !exists {
		return nil, nil
	}
	proof, ok := value.(contextSummaryNativeCarrier)
	if !ok || !contextSummaryNativeCarrierEnabled() || proof.inputSHA != contextSummaryWireHash(input) {
		return nil, model.ErrContextSummaryConflict
	}
	carrier, err := protectedNativeCarrier(input)
	if err != nil {
		return nil, err
	}
	a, _ := common.Marshal(proof.item)
	b, _ := common.Marshal(carrier)
	if !bytes.Equal(a, b) {
		return nil, model.ErrContextSummaryConflict
	}
	return carrier, nil
}

// V4 is account-authenticated by the codec and additionally session-bound.
// Server source loss may prevent further summarization, but cannot erase this
// client-owned history. A known lifecycle reset must still reject old state.
func validateNativeCarrierScope(c *gin.Context, binding *contextcompact.SummaryBinding) error {
	if binding == nil || contextSummarySessionID(c) == "" ||
		binding.SessionSHA256 != contextSummaryWireHash([]byte(contextSummarySessionID(c))) ||
		binding.Branch != contextSummaryBranch {
		return model.ErrContextSummaryConflict
	}
	if value, exists := c.Get(contextSummaryAdmissionKey); exists {
		admission, ok := value.(*contextSummaryAdmission)
		if !ok || admission == nil || (admission.snapshotReadError != nil && !errors.Is(admission.snapshotReadError, model.ErrContextSummaryNotFound)) ||
			(admission.epoch > 0 && admission.epoch != binding.Epoch) ||
			(admission.snapshot != nil && admission.snapshot.LifecycleEpoch != binding.Epoch) {
			return model.ErrContextSummaryConflict
		}
	}
	return nil
}

func sealProtectedNativeCarrier(codec contextcompact.Codec, userID int, original json.RawMessage, history, prefix []contextcompact.Object, binding *contextcompact.SummaryBinding, carrier contextcompact.Object) (contextcompact.Object, error) {
	item, err := codec.SealNativeCarrierWithSummary(userID, history, prefix, binding, carrier)
	if err != nil {
		return nil, errors.New("context_summary_native_carrier_seal_failed")
	}
	if _, err = checkContextSummaryWireReduction(original, item, prefix); err != nil {
		return nil, err
	}
	return item, nil
}
