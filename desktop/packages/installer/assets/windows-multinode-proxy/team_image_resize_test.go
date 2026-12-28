package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func resizeFixture(t *testing.T, filter string, width, height int) (teamImageOperationCommand, []byte) {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	im.SetNRGBA(0, 0, color.NRGBA{255, 0, 0, 255})
	im.SetNRGBA(1, 0, color.NRGBA{0, 255, 0, 0})
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	raw := b.Bytes()
	return teamImageOperationCommand{Action: "resize_image", Arguments: teamImageArguments{Path: "source.png", SourceSHA: teamNativeDigest(raw), OutputPath: "asset@2x.png", Resize: &teamImageResize{width, height, filter}}}, raw
}

func TestTeamImageResizeExportPixelsAndProvenance(t *testing.T) {
	for _, filter := range []string{"nearest", "bilinear"} {
		t.Run(filter, func(t *testing.T) {
			c, raw := resizeFixture(t, filter, 3, 2)
			original := append([]byte(nil), raw...)
			f, preview, output, err := prepareTeamImageOperation(c, raw)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(raw, original) || f.Operation != "resize_image" || f.Source.SHA != c.Arguments.SourceSHA || f.Output == nil || f.Output.SourceSHA != f.Source.SHA || f.Output.Path != c.Arguments.OutputPath || f.Output.SHA != teamNativeDigest(output) || f.Output.Width != 3 || f.Output.Height != 2 || f.Output.Rect != nil || *f.Output.Resize != *c.Arguments.Resize || f.Preview.SourceSHA != f.Output.SHA {
				t.Fatal("unbound resize facts", f)
			}
			im, err := png.Decode(bytes.NewReader(output))
			if err != nil {
				t.Fatal(err)
			}
			expected := []color.NRGBA{{255, 0, 0, 255}, {255, 0, 0, 255}, {0, 255, 0, 0}}
			if filter == "bilinear" {
				expected = []color.NRGBA{{255, 0, 0, 255}, {255, 0, 0, 128}, {0, 0, 0, 0}}
			}
			for y := 0; y < 2; y++ {
				for x := 0; x < 3; x++ {
					got := color.NRGBAModel.Convert(im.At(x, y)).(color.NRGBA)
					if got != expected[x] {
						t.Fatalf("pixel %d,%d got %v want %v", x, y, got, expected[x])
					}
				}
			}
			if !bytes.Equal(preview, output) {
				t.Fatal("small exported asset differs from preview")
			}
		})
	}
}

func TestTeamImageResizeBilinearDownsampleAndIdentity(t *testing.T) {
	im := image.NewNRGBA(image.Rect(3, 7, 5, 9))
	im.SetNRGBA(3, 7, color.NRGBA{255, 0, 0, 255})
	im.SetNRGBA(4, 7, color.NRGBA{0, 255, 0, 0})
	im.SetNRGBA(3, 8, color.NRGBA{0, 0, 255, 255})
	im.SetNRGBA(4, 8, color.NRGBA{255, 255, 255, 0})
	out := resizeTeamImage(im, teamImageResize{1, 1, "bilinear"})
	if got := out.NRGBAAt(0, 0); got != (color.NRGBA{128, 0, 128, 128}) {
		t.Fatal("premultiplied average", got)
	}
	same := resizeTeamImage(im, teamImageResize{2, 2, "nearest"})
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			if same.NRGBAAt(x, y) != im.NRGBAAt(x+3, y+7) {
				t.Fatal("identity lost stored RGBA")
			}
		}
	}
}

func TestTeamImageResizeRejectsBeforeOutput(t *testing.T) {
	for _, name := range []string{"zero", "negative", "side", "pixels", "filter", "source", "same path", "jpeg output", "crop mixed", "inspect mixed", "missing"} {
		t.Run(name, func(t *testing.T) {
			c, raw := resizeFixture(t, "bilinear", 3, 2)
			switch name {
			case "zero":
				c.Arguments.Resize.Width = 0
			case "negative":
				c.Arguments.Resize.Height = -1
			case "side":
				c.Arguments.Resize.Width = 16385
			case "pixels":
				c.Arguments.Resize = &teamImageResize{16384, 16384, "nearest"}
			case "filter":
				c.Arguments.Resize.Filter = "auto"
			case "source":
				c.Arguments.SourceSHA = strings.Repeat("0", 64)
			case "same path":
				c.Arguments.OutputPath = c.Arguments.Path
			case "jpeg output":
				c.Arguments.OutputPath = "asset.jpg"
			case "crop mixed":
				c.Arguments.Rect = &teamImageRect{0, 0, 1, 1}
			case "inspect mixed":
				c.Action = "inspect_image"
				c.Arguments.SourceSHA = ""
				c.Arguments.OutputPath = ""
			case "missing":
				c.Arguments.Resize = nil
			}
			f, preview, out, err := prepareTeamImageOperation(c, raw)
			if err == nil || len(out) > 0 || len(preview) > 0 || f.Output != nil {
				t.Fatal("invalid operation produced output", name, err)
			}
		})
	}
}
