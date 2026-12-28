package contextcompact

import (
	"encoding/json"
	"net/url"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/filecompat"
)

// historicalMediaKeepRounds is independent of model context limits. The
// newest five user rounds keep file/video payloads; older files/videos keep
// reference metadata and an omission marker. Images keep their existing JPEG.
const historicalMediaKeepRounds = 5
const historicalMediaOmittedMarker = "aiot-history-media-omitted:v1"

// projectHistoricalMedia only walks JSON already present in the request. It
// never opens a path, fetches a URL, or resolves a provider file ID.
func projectHistoricalMedia(items []Object, keepRounds int) ([]Object, error) {
	return projectHistoricalMediaVersion(items, keepRounds, false)
}

// legacyMedia also projects images/audio exactly as the old v1 implementation
// did. It is used only to validate already-issued, explicitly marked omissions.
func projectHistoricalMediaVersion(items []Object, keepRounds int, legacyMedia bool) ([]Object, error) {
	if keepRounds < 0 {
		keepRounds = 0
	}
	raw, err := common.Marshal(items)
	if err != nil {
		return nil, err
	}
	var cloned []Object
	if common.DecodeJsonStrict(raw, &cloned) != nil {
		return nil, failure("context_compaction_media_projection", "History media projection received invalid JSON")
	}
	age := make([]int, len(cloned))
	rounds := 0
	for i := len(cloned) - 1; i >= 0; i-- {
		if role, _ := cloned[i]["role"].(string); role == "user" {
			rounds++
		}
		age[i] = rounds
	}
	for i := range cloned {
		// A trailing assistant response belongs to the current round (age 0).
		if age[i] == 0 || age[i] <= keepRounds {
			continue
		}
		projected, err := projectHistoricalMediaValue(cloned[i], false, legacyMedia)
		if err != nil {
			return nil, err
		}
		cloned[i] = projected.(map[string]any)
	}
	return cloned, nil
}

// ProjectCompactionInput returns the JSON-only view sent to a native model
// compaction request. Existing images/JPEG bytes are retained. File/video bytes
// are not uploaded: available UTF-8 text files become input_text; other files
// retain the existing reference/omission policy. The client cycle is untouched.
// The function does not open paths, fetch URLs, resolve provider IDs, or
// mutate the caller's objects.
func ProjectCompactionInput(items []Object) ([]Object, error) {
	raw, err := common.Marshal(items)
	if err != nil {
		return nil, err
	}
	var cloned []Object
	if common.DecodeJsonStrict(raw, &cloned) != nil {
		return nil, failure("context_compaction_media_projection", "Native compaction media projection received invalid JSON")
	}
	for i := range cloned {
		cloned[i] = projectNativeMediaValue(cloned[i]).(map[string]any)
	}
	return cloned, nil
}

func projectHistoricalMediaValue(value any, inMedia, legacyMedia bool) (any, error) {
	switch v := value.(type) {
	case map[string]any:
		kind, _ := v["type"].(string)
		if !legacyMedia && (strings.Contains(strings.ToLower(kind), "image") || strings.Contains(strings.ToLower(kind), "audio")) {
			return v, nil // already cloned; keep client-carried image/audio bytes
		}
		media := inMedia || isHistoricalMediaType(kind)
		out := make(map[string]any, len(v)+2)
		omitted := false
		for key, child := range v {
			if media && historicalMediaPayloadKey(key, child) {
				omitted = true
				continue
			}
			next, err := projectHistoricalMediaValue(child, media, legacyMedia)
			if err != nil {
				return nil, err
			}
			out[key] = next
		}
		if media && omitted {
			out["history_media_omitted"] = true
			out["history_media_marker"] = historicalMediaOmittedMarker
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			next, err := projectHistoricalMediaValue(child, inMedia, legacyMedia)
			if err != nil {
				return nil, err
			}
			out[i] = next
		}
		return out, nil
	case []Object:
		out := make([]Object, len(v))
		for i, child := range v {
			next, err := projectHistoricalMediaValue(child, inMedia, legacyMedia)
			if err != nil {
				return nil, err
			}
			out[i] = next.(map[string]any)
		}
		return out, nil
	default:
		return value, nil
	}
}

// This is a projection of JSON already in memory, not a media loader. The
// cycle constructor has already applied PrepareHistoryImages/JPEG quality 5;
// preserving its data URL avoids another lossy encode on every compaction.
func projectNativeMediaValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		kind, _ := v["type"].(string)
		switch kind {
		case "input_image", "image_url", "image":
			out := map[string]any{"type": "input_image"}
			if imageURL := nativeMediaURL(v["image_url"], true); imageURL != "" {
				out["image_url"] = imageURL
			} else if fileID, _ := v["file_id"].(string); strings.TrimSpace(fileID) != "" {
				out["file_id"] = fileID
			} else if source, ok := v["source"].(map[string]any); ok && kind == "image" {
				data, _ := source["data"].(string)
				mime, _ := source["media_type"].(string)
				if source["type"] == "base64" && data != "" && strings.HasPrefix(mime, "image/") {
					out["image_url"] = "data:" + mime + ";base64," + data
				} else if imageURL := nativeMediaURL(source["url"], true); imageURL != "" {
					out["image_url"] = imageURL
				}
			}
			if len(out) == 1 {
				return nativeMediaOmission(v, kind)
			}
			if detail, ok := v["detail"].(string); ok && (detail == "auto" || detail == "low" || detail == "high") {
				out["detail"] = detail
			} else if imageURL, ok := v["image_url"].(map[string]any); ok {
				if detail, ok := imageURL["detail"].(string); ok && (detail == "auto" || detail == "low" || detail == "high") {
					out["detail"] = detail
				}
			}
			return out
		case "input_file", "file":
			if text := filecompat.TextBlock(v); text != nil {
				return text
			}
			if fileID, _ := v["file_id"].(string); strings.TrimSpace(fileID) != "" {
				return map[string]any{"type": "input_file", "file_id": fileID}
			}
			if fileURL := nativeMediaURL(v["file_url"], false); fileURL != "" {
				return map[string]any{"type": "input_file", "file_url": fileURL}
			}
			return nativeMediaOmission(v, kind)
		case "input_video", "video", "video_url", "input_audio", "audio", "audio_url":
			return nativeMediaOmission(v, kind)
		}
		out := make(map[string]any, len(v))
		for key, child := range v {
			out[key] = projectNativeMediaValue(child)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = projectNativeMediaValue(child)
		}
		return out
	default:
		return value
	}
}

func nativeMediaURL(value any, allowImageData bool) string {
	if object, ok := value.(map[string]any); ok {
		value = object["url"]
	}
	text, _ := value.(string)
	if allowImageData && strings.HasPrefix(strings.ToLower(text), "data:image/") {
		return text
	}
	parsed, err := url.Parse(text)
	if err == nil && parsed.Host != "" && (parsed.Scheme == "http" || parsed.Scheme == "https") {
		return text
	}
	return ""
}

func nativeMediaOmission(media map[string]any, kind string) map[string]any {
	metadata := make(map[string]any)
	for _, key := range []string{"file_id", "video_id", "image_id", "audio_id", "filename", "name", "mime_type", "media_type", "text", "description", "caption", "alt"} {
		if value, ok := media[key].(string); ok && value != "" {
			metadata[key] = value
		}
	}
	for _, key := range []string{"file_url", "video_url", "image_url", "audio_url"} {
		if reference := nativeMediaURL(media[key], false); reference != "" {
			metadata[key] = reference
		}
	}
	encoded, _ := json.Marshal(metadata)
	return map[string]any{"type": "input_text", "text": "Historical " + kind + " payload unavailable in this compaction input. Existing reference metadata: " + string(encoded) + ". Do not infer missing contents."}
}

func isHistoricalMediaType(kind string) bool {
	kind = strings.ToLower(kind)
	return strings.Contains(kind, "image") || strings.Contains(kind, "video") ||
		strings.Contains(kind, "audio") || kind == "input_file" || kind == "file"
}

func historicalMediaPayloadKey(key string, value any) bool {
	lower := strings.ToLower(key)
	if lower == "file_data" || lower == "video_data" || lower == "image_data" || lower == "audio_data" || lower == "file_bytes" || lower == "content_bytes" {
		return value != nil
	}
	if lower == "data" {
		text, ok := value.(string)
		// Inside a typed media node, data is the payload even when the fixture
		// is tiny. Do not retain a small base64 image/video by accident.
		return ok && text != ""
	}
	if lower == "image_url" || lower == "video_url" || lower == "file_url" || lower == "audio_url" {
		if text, ok := value.(string); ok {
			return strings.HasPrefix(strings.ToLower(text), "data:")
		}
		if obj, ok := value.(map[string]any); ok {
			text, _ := obj["url"].(string)
			return strings.HasPrefix(strings.ToLower(text), "data:")
		}
	}
	return false
}

// historicalMediaProjectionValid accepts only deterministic old-round payload
// removal. It does not bless arbitrary media edits or URL/file ID changes.
func historicalMediaProjectionValid(before, after []Object) bool {
	expected, err := projectHistoricalMedia(before, historicalMediaKeepRounds)
	if err != nil {
		return false
	}
	actual := historicalMediaSequence(after)
	if historicalMediaSequence(expected) == actual {
		return true
	}
	// This accepts only the exact deterministic legacy v1 shape (including
	// its omission markers), never arbitrary missing/edited image references.
	legacy, err := projectHistoricalMediaVersion(before, historicalMediaKeepRounds, true)
	return err == nil && historicalMediaSequence(legacy) == actual
}

func historicalMediaSequence(items []Object) string {
	var values []string
	var visit func(any)
	visit = func(value any) {
		switch v := value.(type) {
		case map[string]any:
			kind, _ := v["type"].(string)
			if isHistoricalMediaType(kind) {
				raw, _ := json.Marshal(v)
				values = append(values, string(raw))
				return
			}
			keys := make([]string, 0, len(v))
			for key := range v {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				visit(v[key])
			}
		case []any:
			for _, child := range v {
				visit(child)
			}
		case []Object:
			for _, child := range v {
				visit(child)
			}
		}
	}
	visit(items)
	raw, _ := json.Marshal(values)
	return string(raw)
}
