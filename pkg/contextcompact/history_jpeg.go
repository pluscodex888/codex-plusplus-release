package contextcompact

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"strings"
	"sync"

	_ "golang.org/x/image/webp"
)

// HistoryJPEGQuality is an encoder setting, not a target byte-size ratio.
const HistoryJPEGQuality = 5

const (
	historyImageMaxPixels   = 16_000_000
	historyImageMaxCount    = 64
	historyImageTotalPixels = 64_000_000
	historyJPEGMarkerMax    = 512
	historyJPEGMarkerTag    = "AIOT-HISTORY-JPEG:"
)

type historyJPEGMarker struct {
	Version      int    `json:"v"`
	Quality      int    `json:"q"`
	SourceSHA256 string `json:"source_sha256"`
	JPEGHash     string `json:"jpeg_sha256"`
	Orientation  int    `json:"source_orientation"`
}

func historyImageHash(raw []byte) string {
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func historyImageDigestValid(value string) bool {
	if len(value) != 64 || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func historyImageError(reason string) error {
	return failure("context_history_image_"+reason, "Historical image cannot be converted safely: "+reason)
}

func historyImageDimensionsOK(width, height int) bool {
	return width > 0 && height > 0 && width < 65536 && height < 65536 && int64(width) <= historyImageMaxPixels/int64(height)
}

// jpegHeaderSegments never interprets entropy-coded scan bytes as metadata.
func jpegHeaderSegments(raw []byte, visit func(marker byte, start, end int, payload []byte) error) error {
	if len(raw) < 4 || raw[0] != 0xff || raw[1] != 0xd8 {
		return historyImageError("invalid_jpeg")
	}
	for offset := 2; offset < len(raw); {
		start := offset
		if raw[offset] != 0xff {
			return historyImageError("invalid_jpeg")
		}
		for offset < len(raw) && raw[offset] == 0xff {
			offset++
		}
		if offset >= len(raw) {
			return historyImageError("invalid_jpeg")
		}
		marker := raw[offset]
		offset++
		if marker == 0xda { // Start of scan: metadata is complete.
			return nil
		}
		if marker == 0xd9 || marker == 0x00 || marker == 0xd8 {
			return historyImageError("invalid_jpeg")
		}
		if marker == 0x01 || marker >= 0xd0 && marker <= 0xd7 {
			continue
		}
		if offset+2 > len(raw) {
			return historyImageError("invalid_jpeg")
		}
		length := int(binary.BigEndian.Uint16(raw[offset : offset+2]))
		if length < 2 || length > len(raw)-offset {
			return historyImageError("invalid_jpeg")
		}
		end := offset + length
		if err := visit(marker, start, end, raw[offset+2:end]); err != nil {
			return err
		}
		offset = end
	}
	return historyImageError("invalid_jpeg")
}

var historyJPEGQuantTables = sync.OnceValue(func() []byte {
	var out bytes.Buffer
	_ = jpeg.Encode(&out, image.NewRGBA(image.Rect(0, 0, 1, 1)), &jpeg.Options{Quality: HistoryJPEGQuality})
	var tables []byte
	_ = jpegHeaderSegments(out.Bytes(), func(marker byte, _, _ int, payload []byte) error {
		if marker == 0xdb {
			tables = append(tables, payload...)
		}
		return nil
	})
	return tables
})

// A marker is self-contained, but is not an authorization proof. Reuse requires
// both exact encoded-byte integrity and actual quality-5 quantization tables.
func readHistoryJPEGMarker(raw []byte) (*historyJPEGMarker, error) {
	if len(raw) < 2 || raw[0] != 0xff || raw[1] != 0xd8 {
		return nil, nil
	}
	var found *historyJPEGMarker
	var start, end int
	var tables []byte
	err := walkHistoryJPEGSegments(raw, func(kind byte, from, to int, payload []byte) error {
		if kind == 0xdb {
			tables = append(tables, payload...)
		}
		if kind != 0xfe || !bytes.HasPrefix(payload, []byte(historyJPEGMarkerTag)) {
			return nil
		}
		if found != nil || len(payload) > historyJPEGMarkerMax {
			return historyImageError("invalid_marker")
		}
		var marker historyJPEGMarker
		decoder := json.NewDecoder(bytes.NewReader(payload[len(historyJPEGMarkerTag):]))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&marker); err != nil || decoder.InputOffset() != int64(len(payload)-len(historyJPEGMarkerTag)) ||
			marker.Version != 1 || marker.Quality != HistoryJPEGQuality ||
			marker.Orientation < 1 || marker.Orientation > 8 ||
			!historyImageDigestValid(marker.SourceSHA256) || !historyImageDigestValid(marker.JPEGHash) {
			return historyImageError("invalid_marker")
		}
		found, start, end = &marker, from, to
		return nil
	})
	if err != nil {
		return nil, err
	}
	if found == nil {
		return nil, nil
	}
	core := make([]byte, 0, len(raw)-(end-start))
	core = append(core, raw[:start]...)
	core = append(core, raw[end:]...)
	if historyImageHash(core) != found.JPEGHash || !bytes.Equal(tables, historyJPEGQuantTables()) {
		return nil, historyImageError("invalid_marker")
	}
	return found, nil
}

func addHistoryJPEGMarker(core []byte, sourceHash string, orientation int) ([]byte, error) {
	metadata, err := json.Marshal(historyJPEGMarker{Version: 1, Quality: HistoryJPEGQuality,
		SourceSHA256: sourceHash, JPEGHash: historyImageHash(core), Orientation: orientation})
	if err != nil {
		return nil, err
	}
	payload := append([]byte(historyJPEGMarkerTag), metadata...)
	if len(payload) > historyJPEGMarkerMax {
		return nil, historyImageError("invalid_marker")
	}
	result := make([]byte, 0, len(core)+len(payload)+4)
	result = append(result, core[:2]...)
	result = append(result, 0xff, 0xfe, byte((len(payload)+2)>>8), byte(len(payload)+2))
	result = append(result, payload...)
	result = append(result, core[2:]...)
	return result, nil
}

// Reject animated formats before allocating decoded frames. The GIF scan only
// skips bounded encoded sub-blocks; DecodeAll could allocate every frame.
func rejectAnimatedHistoryImage(raw []byte) error {
	if len(raw) >= 13 && (string(raw[:6]) == "GIF87a" || string(raw[:6]) == "GIF89a") {
		position := 13
		if raw[10]&0x80 != 0 {
			position += 3 * (1 << ((raw[10] & 7) + 1))
		}
		frames := 0
		for position < len(raw) {
			switch raw[position] {
			case 0x3b:
				if position+1 != len(raw) {
					return historyImageError("trailing_image_data")
				}
				return nil
			case 0x21:
				position += 2
			case 0x2c:
				frames++
				if frames > 1 {
					return historyImageError("animation_unsupported")
				}
				if position+10 > len(raw) {
					return historyImageError("invalid_image")
				}
				left := int(binary.LittleEndian.Uint16(raw[position+1 : position+3]))
				top := int(binary.LittleEndian.Uint16(raw[position+3 : position+5]))
				width := int(binary.LittleEndian.Uint16(raw[position+5 : position+7]))
				height := int(binary.LittleEndian.Uint16(raw[position+7 : position+9]))
				if !historyImageDimensionsOK(width, height) || left+width > int(binary.LittleEndian.Uint16(raw[6:8])) || top+height > int(binary.LittleEndian.Uint16(raw[8:10])) {
					return historyImageError("pixel_budget")
				}
				packed := raw[position+9]
				position += 10
				if packed&0x80 != 0 {
					position += 3 * (1 << ((packed & 7) + 1))
				}
				position++ // LZW minimum code size.
			default:
				return historyImageError("invalid_image")
			}
			for {
				if position >= len(raw) {
					return historyImageError("invalid_image")
				}
				length := int(raw[position])
				position++
				if length == 0 {
					break
				}
				if length > len(raw)-position {
					return historyImageError("invalid_image")
				}
				position += length
			}
		}
		return historyImageError("invalid_image")
	}
	if len(raw) >= 12 && string(raw[:4]) == "RIFF" && string(raw[8:12]) == "WEBP" {
		if uint64(binary.LittleEndian.Uint32(raw[4:8]))+8 != uint64(len(raw)) {
			return historyImageError("invalid_image")
		}
		for position := 12; position+8 <= len(raw); {
			length := uint64(binary.LittleEndian.Uint32(raw[position+4 : position+8]))
			if length > uint64(len(raw)-position-8) {
				return historyImageError("invalid_image")
			}
			kind := string(raw[position : position+4])
			if kind == "ANIM" || kind == "ANMF" || kind == "VP8X" && length > 0 && raw[position+8]&2 != 0 {
				return historyImageError("animation_unsupported")
			}
			position += 8 + int(length) + int(length&1)
		}
	}
	if len(raw) >= 8 && bytes.Equal(raw[:8], []byte{137, 80, 78, 71, 13, 10, 26, 10}) {
		for position := 8; position+12 <= len(raw); {
			length := uint64(binary.BigEndian.Uint32(raw[position : position+4]))
			if length > uint64(len(raw)-position-12) {
				return historyImageError("invalid_image")
			}
			if string(raw[position+4:position+8]) == "acTL" {
				return historyImageError("animation_unsupported")
			}
			if string(raw[position+4:position+8]) == "IEND" && (length != 0 || position+12 != len(raw)) {
				return historyImageError("trailing_image_data")
			}
			position += 12 + int(length)
		}
	}
	return nil
}

// encodeHistoryJPEG never reads a path, fetches a URL, or mutates source bytes.
func encodeHistoryJPEG(source []byte) (encoded []byte, sourceHash string, width, height int, reused bool, err error) {
	if len(source) == 0 || len(source) > maxCheckpointBytes {
		err = historyImageError("source_budget")
		return
	}
	if err = rejectAnimatedHistoryImage(source); err != nil {
		return
	}
	if len(source) >= 2 && source[0] == 0xff && source[1] == 0xd8 {
		if err = validateSingleHistoryJPEG(source); err != nil {
			return
		}
	}
	orientation, orientationErr := historyImageOrientation(source)
	if orientationErr != nil {
		err = orientationErr
		return
	}
	config, _, decodeErr := image.DecodeConfig(bytes.NewReader(source))
	if decodeErr != nil {
		err = historyImageError("unsupported_or_invalid_format")
		return
	}
	if !historyImageDimensionsOK(config.Width, config.Height) {
		err = historyImageError("pixel_budget")
		return
	}
	marker, markerErr := readHistoryJPEGMarker(source)
	if markerErr != nil {
		err = markerErr
		return
	}
	decoded, _, decodeErr := image.Decode(bytes.NewReader(source))
	if decodeErr != nil || decoded == nil || decoded.Bounds().Dx() != config.Width || decoded.Bounds().Dy() != config.Height {
		err = historyImageError("invalid_image")
		return
	}
	width, height = config.Width, config.Height
	if marker != nil {
		if orientation != 1 {
			err = historyImageError("invalid_marker")
			return
		}
		return bytes.Clone(source), marker.SourceSHA256, width, height, true, nil
	}
	view := orientedHistoryImage{source: decoded, orientation: orientation}
	width, height = view.Bounds().Dx(), view.Bounds().Dy()
	// JPEG has no alpha channel. Composite on white instead of silently making
	// transparent PNG/GIF pixels black. Dimensions are not reduced.
	flattened := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(flattened, flattened.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(flattened, flattened.Bounds(), view, image.Point{}, draw.Over)
	var buffer bytes.Buffer
	if err = jpeg.Encode(&buffer, flattened, &jpeg.Options{Quality: HistoryJPEGQuality}); err != nil {
		err = historyImageError("encode_failed")
		return
	}
	sourceHash = historyImageHash(source)
	encoded, err = addHistoryJPEGMarker(buffer.Bytes(), sourceHash, orientation)
	if err == nil && len(encoded) > maxCheckpointBytes {
		err = historyImageError("encoded_budget")
	}
	return
}

// This view applies all eight EXIF orientations before encoding. The resulting
// JPEG contains upright pixels and no active EXIF orientation, avoiding a second
// rotation when the data URL is replayed by another consumer.
type orientedHistoryImage struct {
	source      image.Image
	orientation int
}

func (v orientedHistoryImage) ColorModel() color.Model { return v.source.ColorModel() }
func (v orientedHistoryImage) Bounds() image.Rectangle {
	w, h := v.source.Bounds().Dx(), v.source.Bounds().Dy()
	if v.orientation >= 5 {
		w, h = h, w
	}
	return image.Rect(0, 0, w, h)
}
func (v orientedHistoryImage) At(x, y int) color.Color {
	b := v.source.Bounds()
	w, h := b.Dx(), b.Dy()
	if !image.Pt(x, y).In(v.Bounds()) {
		return color.Transparent
	}
	switch v.orientation {
	case 2:
		x = w - 1 - x
	case 3:
		x, y = w-1-x, h-1-y
	case 4:
		y = h - 1 - y
	case 5:
		x, y = y, x
	case 6:
		x, y = y, h-1-x
	case 7:
		x, y = w-1-y, h-1-x
	case 8:
		x, y = w-1-y, x
	}
	return v.source.At(b.Min.X+x, b.Min.Y+y)
}
