package main

import (
	"image"
	"image/color"
)

type teamImageResize struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Filter string `json:"filter"`
}

func validTeamImageResize(r *teamImageResize) bool {
	return r != nil && r.Width > 0 && r.Height > 0 && r.Width <= 16384 && r.Height <= 16384 && int64(r.Width)*int64(r.Height) <= teamImagePixelLimit && (r.Filter == "nearest" || r.Filter == "bilinear")
}

// Pixel centers use a rational coordinate (2*x+1)*source/(2*target)-1/2.
// The denominator stays constant when the coordinate is clamped at an edge.
func teamResizeAxis(x, source, target int) (lo, hi int, remainder, denominator int64) {
	denominator = int64(2 * target)
	numerator := int64(2*x+1)*int64(source) - int64(target)
	if numerator <= 0 {
		return 0, 0, 0, denominator
	}
	if numerator >= int64(source-1)*denominator {
		return source - 1, source - 1, 0, denominator
	}
	lo = int(numerator / denominator)
	return lo, lo + 1, numerator % denominator, denominator
}

// Call only after validTeamImageResize. All weighted sums fit int64 under the
// 16384-side bound. No floating-point architecture-dependent rounding is used.
func resizeTeamImage(source image.Image, r teamImageResize) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, r.Width, r.Height))
	b := source.Bounds()
	pixel := func(x, y int) color.NRGBA {
		return color.NRGBAModel.Convert(source.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
	}
	for y := 0; y < r.Height; y++ {
		for x := 0; x < r.Width; x++ {
			if r.Filter == "nearest" {
				out.SetNRGBA(x, y, pixel(x*b.Dx()/r.Width, y*b.Dy()/r.Height))
				continue
			}
			x0, x1, fx, dx := teamResizeAxis(x, b.Dx(), r.Width)
			y0, y1, fy, dy := teamResizeAxis(y, b.Dy(), r.Height)
			colors := [4]color.NRGBA{pixel(x0, y0), pixel(x1, y0), pixel(x0, y1), pixel(x1, y1)}
			weights := [4]int64{(dx - fx) * (dy - fy), fx * (dy - fy), (dx - fx) * fy, fx * fy}
			var alpha, red, green, blue int64
			for i, p := range colors {
				w := weights[i] * int64(p.A)
				alpha += w
				red += w * int64(p.R)
				green += w * int64(p.G)
				blue += w * int64(p.B)
			}
			denominator := dx * dy
			result := color.NRGBA{A: uint8((alpha + denominator/2) / denominator)}
			if result.A > 0 && alpha > 0 {
				result.R = uint8((red + alpha/2) / alpha)
				result.G = uint8((green + alpha/2) / alpha)
				result.B = uint8((blue + alpha/2) / alpha)
			}
			out.SetNRGBA(x, y, result)
		}
	}
	return out
}
