package relay

import (
	"errors"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const nativeReadableProofKey = "codexpp_native_readable_proof"

// This authority exists only in this authenticated request. Neither inbound
// headers nor a public projection boolean can instantiate this private type.
// It keeps digests, not a second plaintext copy of the source history.
type nativeReadableProof struct {
	scope                     model.ContextSummaryScope
	branch                    string
	epoch, revision           int64
	sourceDigest, inputDigest string
	invalid                   bool
}

var errNativeReadableProof = errors.New("native_checkpoint_projection_changed: authenticated readable history changed before dispatch")

func nativeReadableInput(body []byte) ([]byte, bool) {
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() || len(input.Raw) > 2<<20 {
		return nil, false
	}
	for _, item := range input.Array() {
		for _, field := range []string{"encrypted_content", "encrypted_reasoning"} {
			v := item.Get(field)
			if v.Exists() && v.Type != gjson.Null && (v.Type != gjson.String || v.String() != "") {
				return nil, false
			}
		}
	}
	return []byte(input.Raw), true
}

func rememberNativeReadableProof(c *gin.Context, admission *contextSummaryAdmission, snapshot *model.ContextSummarySnapshot, body []byte) {
	if c == nil || admission == nil || snapshot == nil {
		return
	}
	input, ok := nativeReadableInput(body)
	if !ok {
		return
	}
	c.Set(nativeReadableProofKey, &nativeReadableProof{scope: admission.scope, branch: admission.branch, epoch: snapshot.LifecycleEpoch, revision: snapshot.Revision, sourceDigest: snapshot.SourceDigest, inputDigest: summaryCPADigest(input)})
}

// Call only around a fixed, trusted history/codec transformation. Arbitrary
// adaptors, channel overrides and plugins cannot advance this digest chain.
func advanceNativeReadableProof(c *gin.Context, before, after []byte) {
	if c == nil {
		return
	}
	value, _ := c.Get(nativeReadableProofKey)
	proof, ok := value.(*nativeReadableProof)
	if !ok || proof == nil || proof.invalid {
		return
	}
	input, valid := nativeReadableInput(before)
	next, nextValid := nativeReadableInput(after)
	if !valid || !nextValid || summaryCPADigest(input) != proof.inputDigest {
		proof.invalid = true
		return
	}
	proof.inputDigest = summaryCPADigest(next)
}

func nativeReadableSelfProjection(c *gin.Context, admission *contextSummaryAdmission, body []byte) ([]byte, *nativeReadableProof, error) {
	value, _ := c.Get(nativeReadableProofKey)
	proof, ok := value.(*nativeReadableProof)
	if !ok || proof == nil {
		return nil, nil, nil
	}
	input, valid := nativeReadableInput(body)
	if !valid || proof.invalid || admission == nil || proof.scope != admission.scope || proof.branch != admission.branch || proof.epoch != admission.epoch || summaryCPADigest(input) != proof.inputDigest {
		return nil, nil, errNativeReadableProof
	}
	current, err := admission.store.Metadata(c.Request.Context(), proof.scope, proof.branch)
	if err != nil || current.LifecycleEpoch != proof.epoch || current.Revision != proof.revision || current.SourceDigest != proof.sourceDigest {
		return nil, nil, errNativeReadableProof
	}
	return input, proof, nil
}
