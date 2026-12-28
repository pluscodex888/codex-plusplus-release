package relay

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const contextSummaryWireInputKey = "context_summary_original_wire_input"
const contextSummaryWireEncodingKey = "context_summary_wire_encoding"

func contextSummaryWireEncodingForRequest(c *gin.Context) (string, error) {
	if value, exists := c.Get(contextSummaryWireEncodingKey); exists {
		mode, ok := value.(string)
		if !ok || (mode != "inline" && mode != "gzip-v3") {
			return "", errors.New("context_summary_checkpoint_wire_encoding_invalid")
		}
		return mode, nil
	}
	mode, err := contextSummaryCheckpointWireEncoding()
	if err != nil {
		return "", err
	}
	c.Set(contextSummaryWireEncodingKey, mode)
	return mode, nil
}

type contextSummaryWireInput struct {
	Input        json.RawMessage
	InputSHA256  string
	Prefix       json.RawMessage
	PrefixSHA256 string
	Source       string
	Invalid      bool
}

func contextSummaryWireHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// captureContextSummaryWireInput runs immediately after the normal compaction
// envelope decoder produced its legal input list, before any model early return
// or history expansion. Capture is first-write-only and independent of rollout.
// Invalid optional capture does not interrupt ordinary legacy requests; the
// gzip writer separately requires a valid baseline before model dispatch.
func captureContextSummaryWireInput(c *gin.Context, input []any, raw []byte) {
	if _, exists := c.Get(contextSummaryWireInputKey); exists {
		return
	}
	if len(gjson.GetBytes(raw, "input").Raw) > 16<<20 {
		c.Set(contextSummaryWireInputKey, contextSummaryWireInput{Source: "decoded-entry", Invalid: true})
		return
	}
	encoded, err := common.Marshal(input)
	if err != nil {
		c.Set(contextSummaryWireInputKey, contextSummaryWireInput{Source: "decoded-entry", Invalid: true})
		return
	}
	captureContextSummaryWireBytes(c, encoded, "decoded-entry")
}

func captureContextSummaryWireBytes(c *gin.Context, input []byte, source string) {
	if _, exists := c.Get(contextSummaryWireInputKey); exists {
		return
	}
	baseline := contextSummaryWireInput{Source: source, Invalid: true}
	defer func() { c.Set(contextSummaryWireInputKey, baseline) }()
	if len(input) == 0 || len(input) > 16<<20 {
		return
	}
	var items []contextcompact.Object
	if err := common.DecodeJsonStrict(input, &items); err != nil || len(items) == 0 {
		return
	}
	for index, item := range items {
		if len(item) == 0 || (item["type"] == "compaction_trigger" && index != len(items)-1) {
			return
		}
	}
	if len(items) == 1 && items[0]["type"] == "compaction_trigger" {
		return
	}
	canonical, err := common.Marshal(items)
	if err != nil || len(canonical) > 16<<20 {
		return
	}
	prefix := []contextcompact.Object{}
	if value, exists := c.Get(contextCompactionOriginalPrefix); exists {
		var ok bool
		prefix, ok = value.([]contextcompact.Object)
		if !ok {
			return
		}
	} else {
		// Controlled callers that bypass Prepare still use the one existing
		// collector's exact replay policy, without changing the outer context.
		child := c.Copy()
		envelope, err := common.Marshal(map[string]json.RawMessage{"input": canonical})
		if err != nil {
			return
		}
		captureContextCompactionPrefix(child, envelope)
		if value, exists := child.Get(contextCompactionOriginalPrefix); exists {
			var ok bool
			prefix, ok = value.([]contextcompact.Object)
			if !ok {
				return
			}
		}
	}
	if prefix == nil {
		prefix = []contextcompact.Object{}
	}
	for _, item := range prefix {
		kind, exists := item["type"]
		role, _ := item["role"].(string)
		if len(item) == 0 || (exists && kind != "message") ||
			(role != "user" && role != "developer" && role != "system") {
			return
		}
	}
	prefixRaw, err := common.Marshal(prefix)
	if err != nil || len(prefixRaw) > 16<<20 {
		return
	}
	baseline.Input, baseline.InputSHA256 = canonical, contextSummaryWireHash(canonical)
	baseline.Prefix, baseline.PrefixSHA256 = prefixRaw, contextSummaryWireHash(prefixRaw)
	baseline.Invalid = false
}

// requireContextSummaryWireInput never substitutes restored input for a missing
// or invalid original. The direct-entry fallback is called before native
// restoration; a prior decoded-entry capture (including failure) always wins.
func requireContextSummaryWireInput(c *gin.Context, originalInput json.RawMessage) (contextSummaryWireInput, []contextcompact.Object, error) {
	if _, exists := c.Get(contextSummaryWireInputKey); !exists {
		captureContextSummaryWireBytes(c, originalInput, "typed-entry-fallback")
	}
	value, exists := c.Get(contextSummaryWireInputKey)
	baseline, ok := value.(contextSummaryWireInput)
	if !exists || !ok || baseline.Invalid ||
		(baseline.Source != "decoded-entry" && baseline.Source != "typed-entry-fallback") ||
		len(baseline.Input) == 0 || contextSummaryWireHash(baseline.Input) != baseline.InputSHA256 ||
		len(baseline.Prefix) == 0 || contextSummaryWireHash(baseline.Prefix) != baseline.PrefixSHA256 {
		return contextSummaryWireInput{}, nil, errors.New("context_summary_v2_wire_baseline_invalid")
	}
	var prefix []contextcompact.Object
	if err := common.DecodeJsonStrict(baseline.Prefix, &prefix); err != nil {
		return contextSummaryWireInput{}, nil, errors.New("context_summary_v2_wire_baseline_invalid")
	}
	// Do not expose the stored byte slices to a writer or its derived view.
	baseline.Input = append(json.RawMessage(nil), baseline.Input...)
	baseline.Prefix = append(json.RawMessage(nil), baseline.Prefix...)
	return baseline, prefix, nil
}
