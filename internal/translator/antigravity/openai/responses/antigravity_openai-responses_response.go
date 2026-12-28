package responses

import (
	"context"
	"fmt"
	"strings"

	. "github.com/router-for-me/CLIProxyAPI/v7/internal/translator/gemini/openai/responses"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/util"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func ConvertAntigravityResponseToOpenAIResponses(ctx context.Context, modelName string, originalRequestRawJSON, requestRawJSON, rawJSON []byte, param *any) [][]byte {
	responseResult := gjson.GetBytes(rawJSON, "response")
	if responseResult.Exists() {
		rawJSON = []byte(responseResult.Raw)
	}
	rawJSON = restoreEmptyClaudeToolArguments(modelName, originalRequestRawJSON, rawJSON)
	return ConvertGeminiResponseToOpenAIResponses(ctx, modelName, originalRequestRawJSON, requestRawJSON, rawJSON, param)
}

func ConvertAntigravityResponseToOpenAIResponsesNonStream(ctx context.Context, modelName string, originalRequestRawJSON, requestRawJSON, rawJSON []byte, param *any) []byte {
	responseResult := gjson.GetBytes(rawJSON, "response")
	if responseResult.Exists() {
		rawJSON = []byte(responseResult.Raw)
	}

	requestResult := gjson.GetBytes(originalRequestRawJSON, "request")
	if requestResult.Exists() {
		originalRequestRawJSON = []byte(requestResult.Raw)
	}

	requestResult = gjson.GetBytes(requestRawJSON, "request")
	if requestResult.Exists() {
		requestRawJSON = []byte(requestResult.Raw)
	}

	rawJSON = restoreEmptyClaudeToolArguments(modelName, originalRequestRawJSON, rawJSON)
	return ConvertGeminiResponseToOpenAIResponsesNonStream(ctx, modelName, originalRequestRawJSON, requestRawJSON, rawJSON, param)
}

// The Claude VALIDATED request adapter adds a required "reason" property to
// empty object schemas. Undo only that adapter-owned field for a tool whose
// caller explicitly disallows arguments. Real tool fields, unknown extensions,
// signatures and error payloads must remain untouched.
func restoreEmptyClaudeToolArguments(modelName string, original, response []byte) []byte {
	if !strings.Contains(strings.ToLower(modelName), "claude") {
		return response
	}
	root := gjson.ParseBytes(original)
	if wrapped := root.Get("request"); wrapped.Get("tools").IsArray() {
		root = wrapped
	}
	emptyTools := make(map[string]bool)
	for _, tool := range root.Get("tools").Array() {
		params := tool.Get("parameters")
		if tool.Get("type").String() != "function" || params.Get("type").String() != "object" {
			continue
		}
		props := params.Get("properties")
		if !props.IsObject() || len(props.Map()) != 0 || params.Get("additionalProperties").Type != gjson.False {
			continue
		}
		// Restrict the inverse to the exact schema shape transformed by our
		// adapter. Composed/ref schemas can declare fields elsewhere.
		plain := true
		for key := range params.Map() {
			switch key {
			case "type", "properties", "additionalProperties", "required", "description", "title":
			default:
				plain = false
			}
		}
		if plain && len(params.Get("required").Array()) == 0 {
			emptyTools[tool.Get("name").String()] = true
		}
	}
	if len(emptyTools) == 0 {
		return response
	}
	names := util.SanitizedToolNameMap([]byte(root.Raw))
	for i, candidate := range gjson.GetBytes(response, "candidates").Array() {
		for j, part := range candidate.Get("content.parts").Array() {
			call := part.Get("functionCall")
			name := util.RestoreSanitizedToolName(names, call.Get("name").String())
			args := call.Get("args")
			if !emptyTools[name] || !args.IsObject() || len(args.Map()) != 1 || args.Get("reason").Type != gjson.String {
				continue
			}
			updated, err := sjson.SetRawBytes(response, fmt.Sprintf("candidates.%d.content.parts.%d.functionCall.args", i, j), []byte(`{}`))
			if err == nil {
				response = updated
			}
		}
	}
	return response
}
