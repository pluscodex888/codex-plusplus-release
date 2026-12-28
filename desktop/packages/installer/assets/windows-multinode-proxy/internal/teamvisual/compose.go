package teamvisual

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
)

const (
	CompositionSchema         = "team-visual-composition-pixels/v1"
	CompositionProfile        = "rgba8-source-over-half-up/v1"
	MaxCompositionLayers      = 32
	MaxCompositionSourceBytes = 256 * 1024 * 1024
	MaxCompositionPixels      = 64 * 1024 * 1024
)

var ErrComposition = errors.New("invalid_composition_recipe")

type CompositionRect struct {
	X, Y, Width, Height int
}

type CompositionCanvas struct {
	Width, Height int
	Background    color.NRGBA
}

// These values must come from the caller's checked, immutable binding. This
// kernel verifies bytes and geometry, not project/source authority or approval.
// Callers must not concurrently mutate layers or the supplied byte slices.
type CompositionLayer struct {
	PNG                         []byte
	ExpectedSHA256              string
	ExpectedSize, Width, Height int
	X, Y                        int
	Opacity                     uint8
	Clip                        CompositionRect
}

type CompositionLayerFact struct {
	Index                                 int
	SourceSHA256                          string
	SourceSize, SourceWidth, SourceHeight int
	X, Y                                  int
	Opacity                               uint8
	Clip, Coverage                        CompositionRect
	SampledPixels                         int
}

type CompositionResult struct {
	Schema, Profile        string
	PNG                    []byte
	PNGSHA256, RGBASHA256  string
	PNGSize, Width, Height int
	Layers                 []CompositionLayerFact
}

// Compose layers in their supplied order over explicit straight RGBA8 canvas
// bytes. Source-over is computed in stored sRGB channel values; no linear-light
// conversion, transforms, interpolation, text, fonts or browser rendering occurs.
// The v1 integer rounding is our deterministic contract, not a W3C guarantee.
// A successful result is a complete raster fact, never a complete-B/pass claim.
// Any error/cancellation returns the zero result, including after PNG encoding.
func Compose(ctx context.Context, layers []CompositionLayer, canvas CompositionCanvas) (CompositionResult, error) {
	if err := ctx.Err(); err != nil {
		return CompositionResult{}, err
	}
	if canvas.Width < 1 || canvas.Height < 1 || len(layers) < 1 {
		return CompositionResult{}, ErrComposition
	}
	if canvas.Width > MaxSide || canvas.Height > MaxSide || int64(canvas.Width)*int64(canvas.Height) > MaxPixels || len(layers) > MaxCompositionLayers {
		return CompositionResult{}, ErrBudget
	}
	var totalBytes, totalPixels int64
	for _, layer := range layers {
		if err := ctx.Err(); err != nil {
			return CompositionResult{}, err
		}
		if layer.Width < 1 || layer.Height < 1 || layer.ExpectedSize < 1 || layer.X < -MaxSide || layer.X > MaxSide || layer.Y < -MaxSide || layer.Y > MaxSide || !compositionClipValid(layer.Clip, canvas) {
			return CompositionResult{}, ErrComposition
		}
		if layer.Width > MaxSide || layer.Height > MaxSide || int64(layer.Width)*int64(layer.Height) > MaxPixels || layer.ExpectedSize > MaxFileBytes {
			return CompositionResult{}, ErrBudget
		}
		if len(layer.PNG) != layer.ExpectedSize {
			return CompositionResult{}, ErrBinding
		}
		totalBytes += int64(layer.ExpectedSize)
		totalPixels += int64(layer.Width) * int64(layer.Height)
		if totalBytes > MaxCompositionSourceBytes || totalPixels > MaxCompositionPixels {
			return CompositionResult{}, ErrBudget
		}
	}
	// Snapshot each occurrence, even a repeated source: its bytes/pixels count
	// against the per-layer work budget. No layer is silently deduplicated.
	frozen := append([]CompositionLayer(nil), layers...)
	for i := range frozen {
		if err := ctx.Err(); err != nil {
			return CompositionResult{}, err
		}
		frozen[i].PNG = bytes.Clone(frozen[i].PNG)
		if digest(frozen[i].PNG) != frozen[i].ExpectedSHA256 {
			return CompositionResult{}, ErrBinding
		}
	}
	im := image.NewNRGBA(image.Rect(0, 0, canvas.Width, canvas.Height))
	for y := 0; y < canvas.Height; y++ {
		if err := ctx.Err(); err != nil {
			return CompositionResult{}, err
		}
		for x := 0; x < canvas.Width; x++ {
			im.SetNRGBA(x, y, canvas.Background)
		}
	}
	facts := make([]CompositionLayerFact, 0, len(frozen))
	for index, layer := range frozen {
		if err := ctx.Err(); err != nil {
			return CompositionResult{}, err
		}
		source, err := decode(layer.PNG)
		if err != nil {
			return CompositionResult{}, err
		}
		if source.Bounds().Dx() != layer.Width || source.Bounds().Dy() != layer.Height {
			return CompositionResult{}, ErrBinding
		}
		coverage := compositionCoverage(layer, canvas)
		facts = append(facts, CompositionLayerFact{Index: index, SourceSHA256: layer.ExpectedSHA256, SourceSize: layer.ExpectedSize, SourceWidth: layer.Width, SourceHeight: layer.Height, X: layer.X, Y: layer.Y, Opacity: layer.Opacity, Clip: layer.Clip, Coverage: coverage, SampledPixels: coverage.Width * coverage.Height})
		for y := coverage.Y; y < coverage.Y+coverage.Height; y++ {
			if err := ctx.Err(); err != nil {
				return CompositionResult{}, err
			}
			for x := coverage.X; x < coverage.X+coverage.Width; x++ {
				src := color.NRGBAModel.Convert(source.At(x-layer.X, y-layer.Y)).(color.NRGBA)
				im.SetNRGBA(x, y, compositionOver(src, im.NRGBAAt(x, y), layer.Opacity))
			}
		}
		frozen[index].PNG = nil
	}
	encoded := &compositionPNGWriter{ctx: ctx}
	if err := png.Encode(encoded, im); err != nil {
		return CompositionResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return CompositionResult{}, err
	}
	result := CompositionResult{Schema: CompositionSchema, Profile: CompositionProfile, PNG: encoded.Bytes(), PNGSize: encoded.Len(), PNGSHA256: digest(encoded.Bytes()), RGBASHA256: digest(im.Pix), Width: canvas.Width, Height: canvas.Height, Layers: facts}
	if err := ctx.Err(); err != nil {
		return CompositionResult{}, err
	}
	return result, nil
}

func compositionClipValid(r CompositionRect, canvas CompositionCanvas) bool {
	return r.X >= 0 && r.Y >= 0 && r.X < canvas.Width && r.Y < canvas.Height && r.Width > 0 && r.Height > 0 && r.Width <= canvas.Width-r.X && r.Height <= canvas.Height-r.Y
}

func compositionCoverage(layer CompositionLayer, canvas CompositionCanvas) CompositionRect {
	r := image.Rect(layer.X, layer.Y, layer.X+layer.Width, layer.Y+layer.Height)
	c := layer.Clip
	r = r.Intersect(image.Rect(c.X, c.Y, c.X+c.Width, c.Y+c.Height)).Intersect(image.Rect(0, 0, canvas.Width, canvas.Height))
	if r.Empty() {
		return CompositionRect{}
	}
	return CompositionRect{r.Min.X, r.Min.Y, r.Dx(), r.Dy()}
}

func compositionOver(src, dst color.NRGBA, opacity uint8) color.NRGBA {
	sa := (uint64(src.A)*uint64(opacity) + 127) / 255
	if sa == 0 {
		return dst // Includes the RGB of a fully transparent destination.
	}
	da := uint64(dst.A)
	a := sa*255 + da*(255-sa)
	channel := func(s, d uint8) uint8 {
		return uint8((uint64(s)*sa*255 + uint64(d)*da*(255-sa) + a/2) / a)
	}
	return color.NRGBA{R: channel(src.R, dst.R), G: channel(src.G, dst.G), B: channel(src.B, dst.B), A: uint8((a + 127) / 255)}
}

type compositionPNGWriter struct {
	bytes.Buffer
	ctx context.Context
}

func (w *compositionPNGWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) > MaxFileBytes-w.Len() {
		return 0, ErrBudget
	}
	return w.Buffer.Write(p)
}
