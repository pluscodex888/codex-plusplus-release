package responsescompat

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"strconv"
	"strings"
	"sync"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// ProjectCustomImagesForGPT changes only the selected provider delivery copy.
// Remove verified owned JPEG comments wherever Responses carries image parts.
// Only custom exec image outputs omit detail; message/function detail, ordinary
// metadata, arguments, text and canonical archives remain untouched.
func ProjectCustomImagesForGPT(body []byte, models ...string) ([]byte, error) {
	if responsesHistoryTargetFamily(models) != "gpt" {
		return body, nil
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body, nil
	}
	validated := false
	result := body
	for i, item := range input.Array() {
		partKey := "output"
		customOutput := false
		switch item.Get("type").String() {
		case "custom_tool_call_output":
			customOutput = true
		case "function_call_output":
		case "message":
			partKey = "content"
		case "":
			// Responses also accepts messages without an explicit type.
			switch item.Get("role").String() {
			case "user", "assistant", "system", "developer":
				partKey = "content"
			default:
				continue
			}
		default:
			continue
		}
		parts := item.Get(partKey)
		if !parts.IsArray() {
			continue
		}
		for j, part := range parts.Array() {
			url := part.Get("image_url")
			if part.Get("type").String() != "input_image" || url.Type != gjson.String || url.String() == "" {
				continue
			}
			replacement, strip := stripOwnedHistoryJPEGComment(url.String())
			detail := part.Get("detail")
			removeDetail := customOutput && detail.Type == gjson.String && (detail.String() == "high" || detail.String() == "auto" || detail.String() == "low")
			if !strip && !removeDetail {
				continue
			}
			if !validated {
				if err := validateImageProjectionJSON(body); err != nil {
					return nil, err
				}
				validated = true
			}
			prefix := "input." + strconv.Itoa(i) + "." + partKey + "." + strconv.Itoa(j)
			var err error
			if strip {
				result, err = sjson.SetBytes(result, prefix+".image_url", replacement)
				if err != nil {
					return nil, err
				}
			}
			if removeDetail {
				result, err = sjson.DeleteBytes(result, prefix+".detail")
				if err != nil {
					return nil, err
				}
			}
		}
	}
	return result, nil
}

// Only our exact first COM segment, with valid metadata and matching JPEG core
// hash, is eligible. Unknown/damaged metadata is not guessed or stripped.
// The opaque JPEG core is copied, never re-encoded; no pixels are decoded here.
func stripOwnedHistoryJPEGComment(url string) (string, bool) {
	const prefix = "data:image/jpeg;base64,"
	const tag = "AIOT-HISTORY-JPEG:"
	if !strings.HasPrefix(url, prefix) {
		return url, false
	}
	decoder := base64.NewDecoder(base64.StdEncoding, strings.NewReader(url[len(prefix):]))
	header := make([]byte, 6)
	if _, err := io.ReadFull(decoder, header); err != nil || !bytes.Equal(header[:4], []byte{255, 216, 255, 254}) {
		return url, false
	}
	length := (int(header[4]) << 8) + int(header[5]) - 2
	if length < len(tag) || length > 512 {
		return url, false
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(decoder, payload); err != nil || !bytes.HasPrefix(payload, []byte(tag)) {
		return url, false
	}
	raw := payload[len(tag):]
	if validateImageProjectionJSON(raw) != nil {
		return url, false
	}
	var marker struct {
		Version     int    `json:"v"`
		Quality     int    `json:"q"`
		Source      string `json:"source_sha256"`
		Core        string `json:"jpeg_sha256"`
		Orientation int    `json:"source_orientation"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&marker) != nil || d.InputOffset() != int64(len(raw)) || marker.Version != 1 || marker.Quality != 5 || marker.Orientation < 1 || marker.Orientation > 8 {
		return url, false
	}
	for _, hash := range []string{marker.Source, marker.Core} {
		if len(hash) != 64 || hash != strings.ToLower(hash) {
			return url, false
		}
		if _, err := hex.DecodeString(hash); err != nil {
			return url, false
		}
	}
	remainder, err := io.ReadAll(decoder)
	if err != nil {
		return url, false
	}
	core := make([]byte, 2+len(remainder))
	copy(core, header[:2])
	copy(core[2:], remainder)
	if len(core) < 4 || !bytes.Equal(core[len(core)-2:], []byte{255, 217}) {
		return url, false
	}
	sum := sha256.Sum256(core)
	if hex.EncodeToString(sum[:]) != marker.Core {
		return url, false
	}
	tables, ok := gptImageQuantTables(core)
	if !ok || !bytes.Equal(tables, gptHistoryQualityTables()) {
		return url, false
	}
	if _, format, err := image.DecodeConfig(bytes.NewReader(core)); err != nil || format != "jpeg" {
		return url, false
	}
	return prefix + base64.StdEncoding.EncodeToString(core), true
}

var gptHistoryQualityTables = sync.OnceValue(func() []byte {
	var buffer bytes.Buffer
	_ = jpeg.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 1, 1)), &jpeg.Options{Quality: 5})
	tables, _ := gptImageQuantTables(buffer.Bytes())
	return tables
})

// Inspect only JPEG header segments, never entropy-coded image bytes.
func gptImageQuantTables(raw []byte) ([]byte, bool) {
	if len(raw) < 4 || raw[0] != 255 || raw[1] != 216 {
		return nil, false
	}
	var tables []byte
	for at := 2; at < len(raw); {
		if raw[at] != 255 {
			return nil, false
		}
		for at < len(raw) && raw[at] == 255 {
			at++
		}
		if at >= len(raw) {
			return nil, false
		}
		marker := raw[at]
		at++
		if marker == 0xda {
			return tables, len(tables) > 0
		}
		if marker == 0xd9 || marker == 0 || marker == 0xd8 {
			return nil, false
		}
		if marker == 1 || marker >= 0xd0 && marker <= 0xd7 {
			continue
		}
		if at+2 > len(raw) {
			return nil, false
		}
		size := (int(raw[at]) << 8) + int(raw[at+1])
		if size < 2 || size > len(raw)-at {
			return nil, false
		}
		if marker == 0xdb {
			tables = append(tables, raw[at+2:at+size]...)
		}
		at += size
	}
	return nil, false
}
