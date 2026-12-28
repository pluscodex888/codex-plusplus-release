// Package teamvisual measures exact decoded PNG pixels. It does not establish
// screenshot provenance, grant authority, or semantic/project acceptance.
package teamvisual

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
)

const (
	MaxFileBytes = 64 * 1024 * 1024
	MaxPixels    = 16 * 1024 * 1024
	MaxSide      = 8192
	MaxSpans     = 4096
)

var (
	ErrImage   = errors.New("invalid_or_unsupported_png")
	ErrBudget  = errors.New("image_budget_exceeded")
	ErrBinding = errors.New("image_binding_mismatch")
)

// Binding must come from the independently frozen baseline/capture contract.
// Matching it proves byte identity only, never the origin of those bytes.
type Binding struct {
	Width           int
	Height          int
	ReferenceSHA256 string
	ActualSHA256    string
}

type Span struct {
	Y      int `json:"y"`
	StartX int `json:"start_x"`
	EndX   int `json:"end_x"` // inclusive; coordinates are zero-based
}

type Result struct {
	Schema                string `json:"schema"`
	ReferenceSHA256       string `json:"reference_sha256"`
	ActualSHA256          string `json:"actual_sha256"`
	ReferencePixelsSHA256 string `json:"reference_pixels_sha256"`
	ActualPixelsSHA256    string `json:"actual_pixels_sha256"`
	Width                 int    `json:"width"`
	Height                int    `json:"height"`
	ComparedPixels        int    `json:"compared_pixels"`
	DiffPixels            int    `json:"diff_pixels"`
	RowDiffPixels         []int  `json:"row_diff_pixels"`
	MaxChannelDelta       int    `json:"max_delta"`
	Equal                 bool   `json:"equal"`
	Spans                 []Span `json:"spans"`
	SpansTruncated        bool   `json:"spans_truncated"`
}

func digest(b []byte) string {
	d := sha256.Sum256(b)
	return hex.EncodeToString(d[:])
}

// decode accepts only single-frame, 8-bit RGB/RGBA PNGs in the frozen sRGB
// pipeline. Unknown ancillary transformations/color profiles fail closed.
// No resize, mask, blur, alpha flattening, or color correction is performed.
func decode(raw []byte) (image.Image, error) {
	if len(raw) > MaxFileBytes {
		return nil, ErrBudget
	}
	if len(raw) < 33 || !bytes.Equal(raw[:8], []byte("\x89PNG\r\n\x1a\n")) {
		return nil, ErrImage
	}
	ended, seenSRGB, seenIDAT := false, false, false
	var compressed []byte
	var expectedInflated int64
	for pos := 8; pos < len(raw); {
		if len(raw)-pos < 12 {
			return nil, ErrImage
		}
		n := int64(binary.BigEndian.Uint32(raw[pos : pos+4]))
		if n > int64(len(raw)-pos-12) {
			return nil, ErrImage
		}
		end := pos + 12 + int(n)
		kind := string(raw[pos+4 : pos+8])
		body := raw[pos+8 : end-4]
		if crc32.ChecksumIEEE(raw[pos+4:end-4]) != binary.BigEndian.Uint32(raw[end-4:end]) {
			return nil, ErrImage
		}
		switch kind {
		case "IHDR":
			if pos != 8 || len(body) != 13 {
				return nil, ErrImage
			}
			w, h := uint64(binary.BigEndian.Uint32(body[:4])), uint64(binary.BigEndian.Uint32(body[4:8]))
			if w == 0 || h == 0 {
				return nil, ErrImage
			}
			if w > MaxSide || h > MaxSide || w*h > MaxPixels {
				return nil, ErrBudget
			}
			if body[8] != 8 || (body[9] != 2 && body[9] != 6) || body[10] != 0 || body[11] != 0 || body[12] != 0 {
				return nil, ErrImage
			}
			channels := uint64(3)
			if body[9] == 6 {
				channels = 4
			}
			expectedInflated = int64((w*channels + 1) * h)
		case "IDAT":
			seenIDAT = true
			compressed = append(compressed, body...)
		case "IEND":
			if len(body) != 0 || end != len(raw) {
				return nil, ErrImage
			}
			ended = true
		case "sRGB":
			if pos == 8 || seenSRGB || seenIDAT || len(body) != 1 || body[0] != 0 {
				return nil, ErrImage
			}
			seenSRGB = true
		default:
			// Includes APNG, iCCP, gAMA, cHRM, tRNS, EXIF orientation,
			// palette and unrecognized metadata. Extend only with a contract.
			return nil, ErrImage
		}
		pos = end
	}
	if !ended {
		return nil, ErrImage
	}
	// png.Decode deliberately ignores trailing garbage IDAT data. Validate the
	// full concatenated zlib stream first with a bounded, discard-only decode.
	// bytes.Reader implements ReadByte, so zlib cannot hide unused trailing bytes
	// in its own buffering. A second stream or junk cannot become equal evidence.
	compressedReader := bytes.NewReader(compressed)
	zr, err := zlib.NewReader(compressedReader)
	if err != nil {
		return nil, ErrImage
	}
	n, readErr := io.Copy(io.Discard, io.LimitReader(zr, expectedInflated+1))
	closeErr := zr.Close()
	if readErr != nil || closeErr != nil || n != expectedInflated || compressedReader.Len() != 0 {
		return nil, ErrImage
	}
	im, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, ErrImage
	}
	return im, nil
}

// Compare scans every row and every unpremultiplied RGBA8 channel, including
// RGB under alpha=0. Equal is true only after a complete zero-difference scan.
// The bounded coordinate list may truncate; aggregate comparison never does.
// On any failure/cancellation no partial Result may be used as evidence.
func Compare(ctx context.Context, reference, actual []byte, binding Binding) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if len(reference) > MaxFileBytes || len(actual) > MaxFileBytes {
		return Result{}, ErrBudget
	}
	if binding.Width < 1 || binding.Height < 1 || binding.Width > MaxSide || binding.Height > MaxSide || int64(binding.Width)*int64(binding.Height) > MaxPixels {
		return Result{}, ErrBinding
	}
	refSHA, actualSHA := digest(reference), digest(actual)
	if binding.ReferenceSHA256 != refSHA || binding.ActualSHA256 != actualSHA {
		return Result{}, ErrBinding
	}
	a, err := decode(reference)
	if err != nil {
		return Result{}, err
	}
	b, err := decode(actual)
	if err != nil {
		return Result{}, err
	}
	expected := image.Rect(0, 0, binding.Width, binding.Height)
	if a.Bounds() != expected || b.Bounds() != expected {
		return Result{}, ErrBinding
	}
	r := Result{Schema: "team-visual-pixels/v1", ReferenceSHA256: refSHA, ActualSHA256: actualSHA, Width: binding.Width, Height: binding.Height, RowDiffPixels: make([]int, binding.Height), Spans: []Span{}}
	refPixels, actualPixels := sha256.New(), sha256.New()
	refRow, actualRow := make([]byte, binding.Width*4), make([]byte, binding.Width*4)
	appendSpan := func(y, start, end int) {
		if len(r.Spans) < MaxSpans {
			r.Spans = append(r.Spans, Span{Y: y, StartX: start, EndX: end})
		} else {
			r.SpansTruncated = true
		}
	}
	for y := 0; y < binding.Height; y++ {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		start := -1
		for x := 0; x < binding.Width; x++ {
			ac := color.NRGBAModel.Convert(a.At(x, y)).(color.NRGBA)
			bc := color.NRGBAModel.Convert(b.At(x, y)).(color.NRGBA)
			av, bv := [4]uint8{ac.R, ac.G, ac.B, ac.A}, [4]uint8{bc.R, bc.G, bc.B, bc.A}
			copy(refRow[x*4:x*4+4], av[:])
			copy(actualRow[x*4:x*4+4], bv[:])
			different := false
			for i := range av {
				d := int(av[i]) - int(bv[i])
				if d < 0 {
					d = -d
				}
				if d != 0 {
					different = true
				}
				if d > r.MaxChannelDelta {
					r.MaxChannelDelta = d
				}
			}
			r.ComparedPixels++
			if different {
				r.DiffPixels++
				r.RowDiffPixels[y]++
				if start < 0 {
					start = x
				}
			} else if start >= 0 {
				appendSpan(y, start, x-1)
				start = -1
			}
		}
		if start >= 0 {
			appendSpan(y, start, binding.Width-1)
		}
		refPixels.Write(refRow)
		actualPixels.Write(actualRow)
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	r.Equal = r.DiffPixels == 0 && r.MaxChannelDelta == 0 && r.ComparedPixels == binding.Width*binding.Height
	r.ReferencePixelsSHA256 = hex.EncodeToString(refPixels.Sum(nil))
	r.ActualPixelsSHA256 = hex.EncodeToString(actualPixels.Sum(nil))
	return r, nil
}
