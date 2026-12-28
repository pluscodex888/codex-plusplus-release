package responses

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Gemini 3 can consume media attached to a function response. Preserving a
// data URL only inside response.result retains bytes but does not supply an
// image to the model. Keep that original result and attach its validated image
// parts separately. Never fetch remote URLs or guess a MIME type.
func appendResponsesToolImageParts(modelName string, response []byte, output gjson.Result) []byte {
	model := strings.ToLower(strings.TrimSpace(modelName))
	if !strings.HasPrefix(model, "gemini-3") && model != "gemini-pro-agent" {
		return response
	}
	if output.Type == gjson.String {
		output = gjson.Parse(output.String())
	}
	if !output.IsArray() {
		return response
	}
	for index, block := range output.Array() {
		if block.Get("type").String() != "input_image" {
			continue
		}
		url := block.Get("image_url").String()
		if nested := block.Get("image_url.url"); nested.Exists() {
			url = nested.String()
		}
		if url == "" {
			url = block.Get("url").String()
		}
		if !strings.HasPrefix(url, "data:") {
			continue
		}
		mime, data, ok := strings.Cut(strings.TrimPrefix(url, "data:"), ";base64,")
		if !ok || data == "" {
			continue
		}
		switch mime {
		case "image/png", "image/jpeg", "image/webp", "image/heic", "image/heif":
		default:
			continue
		}
		if decoded, err := base64.StdEncoding.DecodeString(data); err != nil || len(decoded) == 0 {
			continue
		}
		part := []byte(`{"inlineData":{}}`)
		part, _ = sjson.SetBytes(part, "inlineData.mimeType", mime)
		part, _ = sjson.SetBytes(part, "inlineData.data", data)
		part, _ = sjson.SetBytes(part, "inlineData.displayName", fmt.Sprintf("tool-image-%d", index))
		response, _ = sjson.SetRawBytes(response, "functionResponse.parts.-1", part)
	}
	return response
}
