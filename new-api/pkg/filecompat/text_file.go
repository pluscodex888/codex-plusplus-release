// Package filecompat projects fully available UTF-8 text attachments on a
// destination-only Responses copy. It never fetches URLs or reads local paths.
package filecompat

import (
	"encoding/base64"
	"mime"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// IsGPTTarget uses mapped model authority before caller aliases.
func IsGPTTarget(models ...string) bool {
	for _, model := range models {
		name := strings.ToLower(strings.TrimSpace(model))
		if strings.HasPrefix(name, "gpt-") || strings.HasPrefix(name, "chatgpt-") || name == "o1" || strings.HasPrefix(name, "o1-") || name == "o3" || strings.HasPrefix(name, "o3-") || name == "o4" || strings.HasPrefix(name, "o4-") {
			return true
		}
		for _, family := range []string{"glm-", "deepseek", "grok-", "gemini-", "claude-"} {
			if strings.HasPrefix(name, family) {
				return false
			}
		}
	}
	return false
}

// TextBlock returns nil for references, binary/unknown formats, malformed data,
// or unknown fields: none may be silently discarded or guessed to be text.
func TextBlock(v map[string]any) map[string]any {
	if v["type"] != "input_file" && v["type"] != "file" {
		return nil
	}
	for k := range v {
		switch k {
		case "type", "filename", "file_data", "mime_type":
		default:
			return nil
		}
	}
	data, ok := v["file_data"].(string)
	if !ok {
		return nil
	}
	name, ok := v["filename"].(string)
	if _, exists := v["filename"]; exists && !ok {
		return nil
	}
	contentType := ""
	if m, exists := v["mime_type"]; exists {
		var good bool
		contentType, good = m.(string)
		if !good {
			return nil
		}
	}
	if strings.HasPrefix(data, "data:") {
		header, payload, found := strings.Cut(data[5:], ",")
		if !found || !strings.HasSuffix(header, ";base64") {
			return nil
		}
		uriType := strings.TrimSuffix(header, ";base64")
		if contentType != "" && contentType != uriType {
			return nil
		}
		contentType, data = uriType, payload
	}
	if contentType != "" {
		mediaType, params, err := mime.ParseMediaType(contentType)
		if err != nil {
			return nil
		}
		if charset := strings.ToLower(params["charset"]); charset != "" && charset != "utf-8" && charset != "us-ascii" {
			return nil
		}
		if !strings.HasPrefix(mediaType, "text/") && mediaType != "application/json" && mediaType != "application/xml" && mediaType != "application/yaml" && mediaType != "application/javascript" {
			return nil
		}
	} else {
		switch strings.ToLower(path.Ext(name)) {
		case ".txt", ".md", ".csv", ".tsv", ".log", ".json", ".jsonl", ".yaml", ".yml", ".xml", ".html", ".css", ".js", ".ts", ".py", ".go", ".rs", ".sh", ".ps1":
		default:
			return nil
		}
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(data)
	if err != nil || !utf8.Valid(decoded) {
		return nil
	}
	for _, b := range decoded {
		if (b < 32 && b != '\t' && b != '\n' && b != '\r') || b == 127 {
			return nil
		}
	}
	if name == "" {
		name = "file"
	}
	return map[string]any{"type": "input_text", "text": "[File: " + name + "]\n" + string(decoded)}
}

// ProjectResponses projects readable files into message content, never tool schemas, arguments,
// tool receipts, identifiers, or unrelated JSON bytes. Repeated calls are inert.
func ProjectResponses(body []byte) ([]byte, error) {
	if err := common.ValidateJSONNoDuplicateObjectKeys(body); err != nil {
		return nil, err
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body, nil
	}
	for i, item := range input.Array() {
		kind := item.Get("type").String()
		if kind == "input_file" {
			var v map[string]any
			if err := common.Unmarshal([]byte(item.Raw), &v); err != nil {
				return nil, err
			}
			if projected := TextBlock(v); projected != nil {
				encoded, err := common.Marshal(map[string]any{"type": "message", "role": "user", "content": []any{projected}})
				if err != nil {
					return nil, err
				}
				body, err = sjson.SetRawBytes(body, "input."+strconv.Itoa(i), encoded)
				if err != nil {
					return nil, err
				}
			}
			continue
		}
		if kind != "" && kind != "message" {
			continue
		}
		role := item.Get("role").String()
		if role != "user" && role != "assistant" {
			continue
		}
		content := item.Get("content")
		if !content.IsArray() {
			continue
		}
		for j, block := range content.Array() {
			if block.Get("type").String() != "input_file" {
				continue
			}
			var v map[string]any
			if err := common.Unmarshal([]byte(block.Raw), &v); err != nil {
				return nil, err
			}
			projected := TextBlock(v)
			if projected == nil {
				continue
			}
			encoded, err := common.Marshal(projected)
			if err != nil {
				return nil, err
			}
			body, err = sjson.SetRawBytes(body, "input."+strconv.Itoa(i)+".content."+strconv.Itoa(j), encoded)
			if err != nil {
				return nil, err
			}
		}
	}
	return body, nil
}
