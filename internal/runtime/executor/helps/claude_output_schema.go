package helps

import (
	"fmt"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// ApplyClaudeOutputSchema carries the caller's JSON Schema into the Messages
// API format. Preserve schema bytes, including unsupported constraints: only
// the upstream may reject them. OpenAI name/strict are envelope fields, not
// Messages API format fields. Native Claude requests keep their own envelope.
func ApplyClaudeOutputSchema(sourceFormat string, source, translated []byte) ([]byte, error) {
	var format, schema gjson.Result
	switch sourceFormat {
	case "openai-response":
		format = gjson.GetBytes(source, "text.format")
		schema = format.Get("schema")
	default:
		return translated, nil
	}
	if format.Get("type").String() != "json_schema" {
		return translated, nil
	}
	rawSchema := schema.Raw
	if !schema.Exists() {
		// Do not turn an invalid strict request into unconstrained generation.
		// The native endpoint will report its original schema validation error.
		rawSchema = "null"
	}
	native := []byte(`{"type":"json_schema","schema":` + rawSchema + `}`)
	out, err := sjson.SetRawBytes(translated, "output_config.format", native)
	if err != nil {
		return nil, fmt.Errorf("claude output schema: %w", err)
	}
	return out, nil
}
