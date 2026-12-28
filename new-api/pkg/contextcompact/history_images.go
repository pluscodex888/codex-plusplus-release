package contextcompact

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"sort"
	"strings"
)

const historyImageReferencePrefix = "aiot-history-image:"

type historyImageEntry struct {
	ID, Data, SourceSHA, OriginSHA, SourceBasis string
	Width, Height, Orientation, Bytes           int
}

func (e historyImageEntry) object() Object {
	return Object{"id": e.ID, "jpeg_base64": e.Data, "source_sha256": e.SourceSHA,
		"origin_sha256": e.OriginSHA, "source_basis": e.SourceBasis,
		"source_orientation": e.Orientation, "width": e.Width, "height": e.Height,
		"bytes": e.Bytes, "mime_type": "image/jpeg", "quality": HistoryJPEGQuality, "version": 1}
}

type historyImageBudget struct {
	bytes, pixels int64
	count         int
}

func (b *historyImageBudget) add(size, width, height int) error {
	if !historyImageDimensionsOK(width, height) {
		return historyImageError("pixel_budget")
	}
	b.bytes += int64(size)
	b.pixels += int64(width) * int64(height)
	b.count++
	if b.bytes > maxCheckpointBytes || b.pixels > historyImageTotalPixels || b.count > historyImageMaxCount {
		return historyImageError("archive_budget")
	}
	return nil
}

func historyImageInt(value any) (int, bool) {
	switch n := value.(type) {
	case int:
		return n, true
	case int64:
		if n >= 0 && n <= maxCheckpointBytes*8 {
			return int(n), true
		}
	case float64:
		if n >= 0 && n <= maxCheckpointBytes*8 && n == float64(int(n)) {
			return int(n), true
		}
	case json.Number:
		v, err := n.Int64()
		if err == nil && v >= 0 && v <= maxCheckpointBytes*8 {
			return int(v), true
		}
	}
	return 0, false
}

func decodeHistoryImageBase64(value string) ([]byte, error) {
	if value == "" || len(value) > base64.StdEncoding.EncodedLen(maxCheckpointBytes) || strings.ContainsAny(value, "\r\n\t ") {
		return nil, historyImageError("source_budget_or_base64")
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(value)
	if err != nil || len(decoded) == 0 || len(decoded) > maxCheckpointBytes {
		return nil, historyImageError("invalid_base64")
	}
	return decoded, nil
}

func readHistoryImageArchive(archive Object) (map[string]historyImageEntry, error) {
	entries := make(map[string]historyImageEntry)
	if len(archive) == 0 {
		return entries, nil
	}
	version, ok := historyImageInt(archive["version"])
	if !ok || version != 1 || len(archive) != 2 {
		return nil, historyImageError("invalid_archive")
	}
	var values []any
	switch list := archive["entries"].(type) {
	case []any:
		values = list
	case []Object:
		for _, e := range list {
			values = append(values, e)
		}
	default:
		return nil, historyImageError("invalid_archive")
	}
	if len(values) == 0 || len(values) > historyImageMaxCount {
		return nil, historyImageError("archive_budget")
	}
	var budget historyImageBudget
	for _, value := range values {
		obj, ok := value.(map[string]any)
		if !ok || len(obj) != 12 {
			return nil, historyImageError("invalid_archive")
		}
		id, _ := obj["id"].(string)
		data, _ := obj["jpeg_base64"].(string)
		source, _ := obj["source_sha256"].(string)
		origin, _ := obj["origin_sha256"].(string)
		basis, _ := obj["source_basis"].(string)
		w, wok := historyImageInt(obj["width"])
		h, hok := historyImageInt(obj["height"])
		size, sok := historyImageInt(obj["bytes"])
		orientation, ook := historyImageInt(obj["source_orientation"])
		quality, qok := historyImageInt(obj["quality"])
		version, vok := historyImageInt(obj["version"])
		if !historyImageDigestValid(id) || !historyImageDigestValid(source) || !historyImageDigestValid(origin) || !wok || !hok || !sok || !ook || !qok || !vok || version != 1 || quality != HistoryJPEGQuality || orientation < 1 || orientation > 8 || obj["mime_type"] != "image/jpeg" {
			return nil, historyImageError("invalid_archive")
		}
		if basis != "original_bytes" && basis != "marked_jpeg" || basis == "original_bytes" && source != origin || basis == "marked_jpeg" && source != id {
			return nil, historyImageError("invalid_archive")
		}
		if _, exists := entries[id]; exists {
			return nil, historyImageError("duplicate_id")
		}
		if size <= 0 || size > maxCheckpointBytes {
			return nil, historyImageError("archive_budget")
		}
		if err := budget.add(size, w, h); err != nil {
			return nil, err
		}
		raw, err := decodeHistoryImageBase64(data)
		if err != nil {
			return nil, err
		}
		if len(raw) != size || historyImageHash(raw) != id {
			return nil, historyImageError("archive_hash_mismatch")
		}
		encoded, markerSource, width, height, reused, err := encodeHistoryJPEG(raw)
		if err != nil {
			return nil, err
		}
		if !reused || !bytes.Equal(encoded, raw) || width != w || height != h || markerSource != origin {
			return nil, historyImageError("archive_metadata_mismatch")
		}
		marker, err := readHistoryJPEGMarker(raw)
		if err != nil || marker == nil || marker.Orientation != orientation {
			return nil, historyImageError("archive_metadata_mismatch")
		}
		entries[id] = historyImageEntry{id, data, source, origin, basis, w, h, orientation, size}
	}
	return entries, nil
}

// PrepareHistoryImages copies JSON history and moves inline historical images
// into a deduplicated quality-5 JPEG archive. It never reads a URL or filesystem.
// Supported shapes: Responses input_image, Chat image_url, and base64 image/source.
// URLs/file IDs remain untouched: they are references, not backed-up image data.
// priorArchive MUST come from an authenticated owned checkpoint, not a user field.
// Both returned objects must be sealed together; neither is safe to send to a
// model before RestoreHistoryImages. Errors leave the caller's input unchanged.
func PrepareHistoryImages(items []Object, priorArchive Object) ([]Object, Object, error) {
	prior, err := readHistoryImageArchive(priorArchive)
	if err != nil {
		return nil, nil, err
	}
	bySource := make(map[string]string)
	for id, e := range prior {
		if e.SourceBasis == "original_bytes" {
			if old, ok := bySource[e.SourceSHA]; ok && old != id {
				return nil, nil, historyImageError("conflicting_source")
			}
			bySource[e.SourceSHA] = id
		}
	}
	used := make(map[string]historyImageEntry)
	cache := make(map[string]string)
	converted := make(map[string]historyImageEntry)
	var sourceBudget, encodedBudget historyImageBudget
	use := func(e historyImageEntry) (string, error) {
		if _, ok := used[e.ID]; !ok {
			if err := encodedBudget.add(e.Bytes, e.Width, e.Height); err != nil {
				return "", err
			}
			used[e.ID] = e
		}
		return historyImageReferencePrefix + e.ID, nil
	}
	convert := func(value string) (string, error) {
		if strings.HasPrefix(value, historyImageReferencePrefix) {
			id := strings.TrimPrefix(value, historyImageReferencePrefix)
			e, ok := prior[id]
			if !ok {
				return "", historyImageError("missing_reference")
			}
			return use(e)
		}
		if !strings.HasPrefix(strings.ToLower(value), "data:") {
			return value, nil
		}
		if ref, ok := cache[value]; ok {
			return ref, nil
		}
		comma := strings.IndexByte(value, ',')
		if comma < 0 || comma > 128 {
			return "", historyImageError("invalid_data_url")
		}
		header := strings.ToLower(value[:comma])
		var format string
		switch header {
		case "data:image/jpeg;base64", "data:image/jpg;base64":
			format = "jpeg"
		case "data:image/png;base64":
			format = "png"
		case "data:image/gif;base64":
			format = "gif"
		case "data:image/webp;base64":
			format = "webp"
		default:
			return "", historyImageError("unsupported_data_url")
		}
		raw, err := decodeHistoryImageBase64(value[comma+1:])
		if err != nil {
			return "", err
		}
		receivedSHA := historyImageHash(raw)
		config, actual, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil || actual != format {
			return "", historyImageError("format_mismatch_or_invalid")
		}
		if e, ok := converted[receivedSHA]; ok {
			ref, err := use(e)
			if err == nil {
				cache[value] = ref
			}
			return ref, err
		}
		if id, ok := bySource[receivedSHA]; ok {
			ref, err := use(prior[id])
			if err == nil {
				cache[value] = ref
			}
			return ref, err
		}
		if e, ok := prior[receivedSHA]; ok {
			ref, err := use(e)
			if err == nil {
				cache[value] = ref
			}
			return ref, err
		}
		if err := sourceBudget.add(len(raw), config.Width, config.Height); err != nil {
			return "", err
		}
		encoded, origin, w, h, reused, err := encodeHistoryJPEG(raw)
		if err != nil {
			return "", err
		}
		marker, err := readHistoryJPEGMarker(encoded)
		if err != nil || marker == nil {
			return "", historyImageError("invalid_marker")
		}
		basis := "original_bytes"
		if reused {
			basis = "marked_jpeg"
		}
		e := historyImageEntry{historyImageHash(encoded), base64.StdEncoding.EncodeToString(encoded), receivedSHA, origin, basis, w, h, marker.Orientation, len(encoded)}
		converted[receivedSHA] = e
		ref, err := use(e)
		if err == nil {
			cache[value] = ref
		}
		return ref, err
	}
	prepared, err := walkHistoryImageItems(items, convert)
	if err != nil {
		return nil, nil, err
	}
	if len(used) == 0 {
		return prepared, nil, nil
	}
	ids := make([]string, 0, len(used))
	for id := range used {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	values := make([]any, 0, len(ids))
	for _, id := range ids {
		values = append(values, used[id].object())
	}
	return prepared, Object{"version": 1, "entries": values}, nil
}

// RestoreHistoryImages validates an AEAD-authenticated owned archive and copies
// items into model-ready history. No internal reference or unused archive entry
// is accepted. Repeated references count toward the expanded byte budget.
// The caller must not expose archive metadata itself to the model.
func RestoreHistoryImages(items []Object, archive Object) ([]Object, error) {
	entries, err := readHistoryImageArchive(archive)
	if err != nil {
		return nil, err
	}
	used := make(map[string]bool)
	var expanded int64
	convert := func(value string) (string, error) {
		if !strings.HasPrefix(value, historyImageReferencePrefix) {
			return value, nil
		}
		id := strings.TrimPrefix(value, historyImageReferencePrefix)
		e, ok := entries[id]
		if !ok {
			return "", historyImageError("missing_reference")
		}
		url := "data:image/jpeg;base64," + e.Data
		expanded += int64(len(url))
		if expanded > maxCheckpointBytes {
			return "", historyImageError("expansion_budget")
		}
		used[id] = true
		return url, nil
	}
	restored, err := walkHistoryImageItems(items, convert)
	if err != nil {
		return nil, err
	}
	if len(used) != len(entries) {
		return nil, historyImageError("unreferenced_archive")
	}
	return restored, nil
}

// RetainsHistoryImages enforces the common-lane media contract across a summary
// result. It compares the complete, ordered sequence of normalized image parts,
// including repeated occurrences and per-reference metadata such as detail.
// Text may change; dropping, inserting, swapping or editing an image part may
// not. Remote URLs and provider file IDs are compared as references, never read.
// Both arguments are readable views, not unresolved archive references. The
// caller must keep its previous readable window when this returns an error.
func RetainsHistoryImages(before, after []Object) error {
	sequence := func(items []Object) ([]string, error) {
		prepared, _, err := PrepareHistoryImages(items, nil)
		if err != nil {
			return nil, err
		}
		var out []string
		var visit func(any) error
		visit = func(value any) error {
			switch v := value.(type) {
			case map[string]any:
				typeName, _ := v["type"].(string)
				if typeName == "input_image" || typeName == "image_url" || typeName == "image" {
					raw, err := json.Marshal(v)
					if err != nil {
						return historyImageError("invalid_structure")
					}
					out = append(out, historyImageHash(raw))
					return nil
				}
				keys := make([]string, 0, len(v))
				for key := range v {
					keys = append(keys, key)
				}
				sort.Strings(keys)
				for _, key := range keys {
					if err := visit(v[key]); err != nil {
						return err
					}
				}
			case []any:
				for _, child := range v {
					if err := visit(child); err != nil {
						return err
					}
				}
			case []Object:
				for _, child := range v {
					if err := visit(child); err != nil {
						return err
					}
				}
			}
			return nil
		}
		if err := visit(prepared); err != nil {
			return nil, err
		}
		return out, nil
	}
	old, err := sequence(before)
	if err != nil {
		return err
	}
	current, err := sequence(after)
	if err != nil {
		return err
	}
	if len(old) != len(current) {
		return historyImageError("reference_changed")
	}
	for i := range old {
		if old[i] != current[i] {
			return historyImageError("reference_changed")
		}
	}
	return nil
}

// Only explicit image fields are rewritten. A text string that happens to look
// like a data URL, a code sample, or encrypted_content is never decoded.
func walkHistoryImageItems(items []Object, convert func(string) (string, error)) ([]Object, error) {
	nodes := 0
	var walk func(any, int) (any, error)
	walk = func(value any, depth int) (any, error) {
		nodes++
		if depth > 64 || nodes > 100000 {
			return nil, historyImageError("structure_budget")
		}
		switch v := value.(type) {
		case map[string]any:
			copy := make(Object, len(v))
			for k, child := range v {
				transformed, err := walk(child, depth+1)
				if err != nil {
					return nil, err
				}
				copy[k] = transformed
			}
			typeName, _ := copy["type"].(string)
			if typeName == "input_image" || typeName == "image_url" {
				switch url := copy["image_url"].(type) {
				case string:
					updated, err := convert(url)
					if err != nil {
						return nil, err
					}
					copy["image_url"] = updated
				case map[string]any:
					if text, ok := url["url"].(string); ok {
						updated, err := convert(text)
						if err != nil {
							return nil, err
						}
						url["url"] = updated
					}
				}
			}
			if typeName == "image" {
				if source, ok := copy["source"].(map[string]any); ok && source["type"] == "base64" {
					data, dok := source["data"].(string)
					mime, mok := source["media_type"].(string)
					if !dok || !mok {
						return nil, historyImageError("invalid_base64_source")
					}
					value := data
					if !strings.HasPrefix(data, historyImageReferencePrefix) {
						value = "data:" + mime + ";base64," + data
					}
					updated, err := convert(value)
					if err != nil {
						return nil, err
					}
					if strings.HasPrefix(updated, historyImageReferencePrefix) {
						source["data"] = updated
						source["media_type"] = "image/jpeg"
					} else if strings.HasPrefix(updated, "data:image/jpeg;base64,") {
						source["data"] = strings.TrimPrefix(updated, "data:image/jpeg;base64,")
						source["media_type"] = "image/jpeg"
					}
				}
			}
			return copy, nil
		case []any:
			out := make([]any, len(v))
			for i, child := range v {
				next, err := walk(child, depth+1)
				if err != nil {
					return nil, err
				}
				out[i] = next
			}
			return out, nil
		case []Object:
			out := make([]Object, len(v))
			for i, child := range v {
				next, err := walk(child, depth+1)
				if err != nil {
					return nil, err
				}
				out[i] = next.(map[string]any)
			}
			return out, nil
		case nil, string, bool, float64, float32, int, int64, int32, uint, uint64, json.Number:
			return value, nil
		default:
			return nil, historyImageError("invalid_structure")
		}
	}
	result, err := walk(items, 0)
	if err != nil {
		return nil, err
	}
	return result.([]Object), nil
}
