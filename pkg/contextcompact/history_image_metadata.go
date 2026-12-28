package contextcompact

import (
	"bytes"
	"encoding/binary"
)

// validateSingleHistoryJPEG scans markers, including markers between scans,
// without decoding pixel data. Go's JPEG decoder alone accepts a first image
// followed by another image; history conversion must not silently discard it.
func validateSingleHistoryJPEG(raw []byte) error {
	return walkHistoryJPEGSegments(raw, nil)
}

func walkHistoryJPEGSegments(raw []byte, visit func(marker byte, start, end int, payload []byte) error) error {
	if len(raw) < 4 || raw[0] != 0xff || raw[1] != 0xd8 {
		return historyImageError("invalid_jpeg")
	}
	pos, scan := 2, false
	for pos < len(raw) {
		if scan {
			for pos < len(raw) && raw[pos] != 0xff {
				pos++
			}
			if pos == len(raw) {
				break
			}
		}
		if raw[pos] != 0xff {
			return historyImageError("invalid_jpeg")
		}
		start := pos
		for pos < len(raw) && raw[pos] == 0xff {
			pos++
		}
		if pos == len(raw) {
			break
		}
		marker := raw[pos]
		pos++
		if scan && (marker == 0 || marker >= 0xd0 && marker <= 0xd7) {
			continue
		}
		scan = false
		switch {
		case marker == 0xd9:
			if pos != len(raw) {
				return historyImageError("trailing_image_data")
			}
			return nil
		case marker == 0xd8:
			return historyImageError("multipage_unsupported")
		case marker == 0 || marker >= 0xd0 && marker <= 0xd7:
			return historyImageError("invalid_jpeg")
		case marker == 1:
			continue
		}
		if pos+2 > len(raw) {
			break
		}
		n := int(binary.BigEndian.Uint16(raw[pos : pos+2]))
		if n < 2 || n > len(raw)-pos {
			return historyImageError("invalid_jpeg")
		}
		if marker == 0xe2 && bytes.HasPrefix(raw[pos+2:pos+n], []byte("MPF\x00")) {
			return historyImageError("multipage_unsupported")
		}
		if visit != nil {
			if err := visit(marker, start, pos+n, raw[pos+2:pos+n]); err != nil {
				return err
			}
		}
		pos += n
		scan = marker == 0xda
	}
	return historyImageError("invalid_jpeg")
}

// Only a bounded TIFF IFD0 orientation is read. Offsets never escape the EXIF
// payload; thumbnails/other IFDs are not decoded or followed.
func historyEXIFOrientation(exif []byte) (int, error) {
	if bytes.HasPrefix(exif, []byte("Exif\x00\x00")) {
		exif = exif[6:]
	}
	if len(exif) < 8 || len(exif) > 1<<20 {
		return 0, historyImageError("invalid_orientation")
	}
	var order binary.ByteOrder
	switch string(exif[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0, historyImageError("invalid_orientation")
	}
	if order.Uint16(exif[2:4]) != 42 {
		return 0, historyImageError("invalid_orientation")
	}
	start := uint64(order.Uint32(exif[4:8]))
	if start < 8 || start+2 > uint64(len(exif)) {
		return 0, historyImageError("invalid_orientation")
	}
	count := uint64(order.Uint16(exif[int(start) : int(start)+2]))
	if count > 4096 || start+2+count*12+4 > uint64(len(exif)) {
		return 0, historyImageError("invalid_orientation")
	}
	orientation, found := 1, false
	for i := uint64(0); i < count; i++ {
		p := int(start + 2 + i*12)
		if order.Uint16(exif[p:p+2]) != 0x112 {
			continue
		}
		if found || order.Uint16(exif[p+2:p+4]) != 3 || order.Uint32(exif[p+4:p+8]) != 1 {
			return 0, historyImageError("invalid_orientation")
		}
		orientation = int(order.Uint16(exif[p+8 : p+10]))
		found = true
		if orientation < 1 || orientation > 8 {
			return 0, historyImageError("invalid_orientation")
		}
	}
	return orientation, nil
}

func historyImageOrientation(raw []byte) (int, error) {
	orientation, found := 1, false
	consume := func(payload []byte) error {
		if found {
			return historyImageError("invalid_orientation")
		}
		value, err := historyEXIFOrientation(payload)
		if err != nil {
			return err
		}
		orientation, found = value, true
		return nil
	}
	if len(raw) >= 2 && raw[0] == 0xff && raw[1] == 0xd8 {
		err := walkHistoryJPEGSegments(raw, func(marker byte, _, _ int, payload []byte) error {
			if marker == 0xe1 && bytes.HasPrefix(payload, []byte("Exif\x00\x00")) {
				return consume(payload)
			}
			return nil
		})
		return orientation, err
	}
	if len(raw) >= 8 && bytes.Equal(raw[:8], []byte{137, 80, 78, 71, 13, 10, 26, 10}) {
		for pos := 8; pos+12 <= len(raw); {
			n := uint64(binary.BigEndian.Uint32(raw[pos : pos+4]))
			if n > uint64(len(raw)-pos-12) {
				return 0, historyImageError("invalid_image")
			}
			if string(raw[pos+4:pos+8]) == "eXIf" {
				if err := consume(raw[pos+8 : pos+8+int(n)]); err != nil {
					return 0, err
				}
			}
			pos += 12 + int(n)
		}
	}
	if len(raw) >= 12 && string(raw[:4]) == "RIFF" && string(raw[8:12]) == "WEBP" {
		for pos := 12; pos+8 <= len(raw); {
			n := uint64(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
			if n > uint64(len(raw)-pos-8) {
				return 0, historyImageError("invalid_image")
			}
			if string(raw[pos:pos+4]) == "EXIF" {
				if err := consume(raw[pos+8 : pos+8+int(n)]); err != nil {
					return 0, err
				}
			}
			pos += 8 + int(n) + int(n&1)
		}
	}
	return orientation, nil
}
