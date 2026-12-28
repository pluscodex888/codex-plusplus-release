package glmbridge

import (
	"bytes"
	"encoding/json"
	"math/big"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// Only an explicit, unambiguous integer schema authorizes lexical repair.
// This is not a validator: fractions, strings and out-of-range values remain
// available to the client's own validation, rather than being rounded/clamped.
type integerArgumentPlan struct {
	integer    bool
	properties map[string]*integerArgumentPlan
	items      *integerArgumentPlan
}

func compileIntegerArguments(raw json.RawMessage, depth int) *integerArgumentPlan {
	if depth > 64 {
		return nil
	}
	var schema object
	if common.Unmarshal(raw, &schema) != nil || schema == nil {
		return nil
	}
	for _, key := range []string{"$ref", "oneOf", "anyOf", "allOf", "not", "if"} {
		if schema[key] != nil {
			return nil // Do not guess the active schema branch.
		}
	}
	plan := &integerArgumentPlan{}
	kind, _ := stringField(schema, "type")
	plan.integer = kind == "integer"
	if isArray(schema["type"]) {
		var kinds []string
		if common.Unmarshal(schema["type"], &kinds) == nil {
			for _, value := range kinds {
				if value == "integer" {
					plan.integer = true
				} else if value != "null" {
					return nil
				}
			}
		}
	}
	if kind == "object" || kind == "" {
		var properties object
		if common.Unmarshal(schema["properties"], &properties) == nil {
			for name, child := range properties {
				if next := compileIntegerArguments(child, depth+1); next != nil {
					if plan.properties == nil {
						plan.properties = map[string]*integerArgumentPlan{}
					}
					plan.properties[name] = next
				}
			}
		}
	}
	if kind == "array" || kind == "" {
		plan.items = compileIntegerArguments(schema["items"], depth+1)
	}
	if !plan.integer && len(plan.properties) == 0 && plan.items == nil {
		return nil
	}
	return plan
}

func (p *integerArgumentPlan) normalize(raw json.RawMessage) json.RawMessage {
	if p == nil {
		return raw
	}
	switch common.GetJsonType(raw) {
	case "number":
		if !p.integer {
			return raw
		}
		value := strings.TrimSpace(string(raw))
		if len(value) > 4096 || !strings.ContainsAny(value, ".eE") {
			return raw
		}
		if i := strings.IndexAny(value, "eE"); i >= 0 {
			exponent, err := strconv.Atoi(value[i+1:])
			if err != nil || exponent < -4096 || exponent > 4096 {
				return raw
			}
		}
		// No float64 round-trip: 9007199254740993.0 must stay exact.
		number, ok := new(big.Rat).SetString(value)
		if !ok || !number.IsInt() {
			return raw
		}
		return json.RawMessage(number.Num().String())
	case "object":
		if len(p.properties) == 0 {
			return raw
		}
		var value object
		if common.Unmarshal(raw, &value) != nil {
			return raw
		}
		changed := false
		for name, next := range p.properties {
			if original, exists := value[name]; exists {
				normalized := next.normalize(original)
				changed = changed || !bytes.Equal(original, normalized)
				value[name] = normalized
			}
		}
		if changed {
			if encoded, err := common.Marshal(value); err == nil {
				return encoded
			}
		}
	case "array":
		if p.items == nil {
			return raw
		}
		var values []json.RawMessage
		if common.Unmarshal(raw, &values) != nil {
			return raw
		}
		changed := false
		for i, original := range values {
			values[i] = p.items.normalize(original)
			changed = changed || !bytes.Equal(original, values[i])
		}
		if changed {
			if encoded, err := common.Marshal(values); err == nil {
				return encoded
			}
		}
	}
	return raw
}
