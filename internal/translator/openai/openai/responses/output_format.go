package responses

import (
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// ChatOutputFormat translates the standard structured-output envelope. Chat
// nests the same schema controls under json_schema; preserve their raw JSON
// (including large numbers, missing fields and explicit nulls) for the actual
// destination's validation. Unknown formats stay with the caller's loss checker.
func ChatOutputFormat(raw []byte) ([]byte, error) {
	format := gjson.GetBytes(raw, "text.format")
	if !format.IsObject() || format.Get("type").Type != gjson.String {
		return nil, nil
	}
	switch format.Get("type").String() {
	case "json_schema":
		schemaEnvelope, err := sjson.DeleteBytes([]byte(format.Raw), "type")
		if err != nil {
			return nil, err
		}
		out := append([]byte(`{"type":"json_schema","json_schema":`), schemaEnvelope...)
		return append(out, '}'), nil
	case "json_object":
		return []byte(format.Raw), nil
	default:
		return nil, nil
	}
}
