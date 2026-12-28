package main

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
)

func decodedPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			im.SetNRGBA(x, y, color.NRGBA{uint8(x), uint8(y), 31, uint8(255 - (x+y)%2*128)})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func TestTeamImageOperationPixelsAndFacts(t *testing.T) {
	raw := decodedPNG(t, 7, 5)
	c := teamImageOperationCommand{Action: "crop_image", Arguments: teamImageArguments{Path: "source.png", SourceSHA: teamNativeDigest(raw), OutputPath: "crop.png", Rect: &teamImageRect{2, 1, 3, 2}}}
	f, preview, out, err := prepareTeamImageOperation(c, raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.Source.SHA != teamNativeDigest(raw) || !f.Source.Transparent || f.Source.AlphaMin != 127 || f.Source.AlphaMax != 255 || f.Source.ColorSpace != "unknown" || f.Output.SHA != teamNativeDigest(out) || f.Output.SourceSHA != f.Source.SHA || f.Preview.SourceSHA != f.Output.SHA {
		t.Fatal(f)
	}
	im, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if im.Bounds() != image.Rect(0, 0, 3, 2) {
		t.Fatal(im.Bounds())
	}
	for y := 0; y < 2; y++ {
		for x := 0; x < 3; x++ {
			actual := color.NRGBAModel.Convert(im.At(x, y)).(color.NRGBA)
			want := color.NRGBA{uint8(x + 2), uint8(y + 1), 31, uint8(255 - (x+y+3)%2*128)}
			if actual != want {
				t.Fatalf("pixel %d,%d: %v != %v", x, y, actual, want)
			}
		}
	}
	if !bytes.Equal(preview, out) {
		t.Fatal("small crop preview changed stored pixels")
	}
}
func TestTeamImageOperationJPEGAndPreview(t *testing.T) {
	var b bytes.Buffer
	jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 700, 301)), nil)
	f, p, _, err := prepareTeamImageOperation(teamImageOperationCommand{Action: "inspect_image", Arguments: teamImageArguments{Path: "a.jpg"}}, b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if f.Source.MIME != "image/jpeg" || f.Source.Transparent || f.Source.AlphaMin != 255 || f.Source.AlphaMax != 255 || f.Preview.Width != 256 || f.Preview.Height != 110 || f.Preview.SourceSHA != f.Source.SHA || len(p) > teamImagePreviewLimit {
		t.Fatal(f)
	}
}
func TestTeamImageOperationRejectsInvalidAndUnsupported(t *testing.T) {
	raw := decodedPNG(t, 3, 2)
	for _, r := range []teamImageRect{{-1, 0, 1, 1}, {0, 0, 0, 1}, {2, 0, 2, 1}, {0, 1, 1, 2}, {0, 0, 16385, 1}} {
		_, _, _, err := prepareTeamImageOperation(teamImageOperationCommand{Action: "crop_image", Arguments: teamImageArguments{Path: "a.png", SourceSHA: teamNativeDigest(raw), OutputPath: "b.png", Rect: &r}}, raw)
		if err == nil {
			t.Fatal(r)
		}
	}
	_, _, _, err := prepareTeamImageOperation(teamImageOperationCommand{Action: "inspect_image", Arguments: teamImageArguments{Path: "a.png", ExpectedSHA: strings.Repeat("0", 64)}}, raw)
	if err == nil {
		t.Fatal("wrong SHA accepted")
	}
	chunk := make([]byte, 20)
	binary.BigEndian.PutUint32(chunk, 8)
	copy(chunk[4:8], "acTL")
	binary.BigEndian.PutUint32(chunk[8:12], 2)
	binary.BigEndian.PutUint32(chunk[16:], crc32.ChecksumIEEE(chunk[4:16]))
	animated := append(append(append([]byte{}, raw[:33]...), chunk...), raw[33:]...)
	if _, _, err = decodeTeamImage(animated, "a.png"); err == nil || err.Error() != "team_image_animation_unsupported" {
		t.Fatal(err)
	}
	huge := append([]byte{}, raw...)
	binary.BigEndian.PutUint32(huge[16:20], 16384)
	binary.BigEndian.PutUint32(huge[20:24], 16384)
	binary.BigEndian.PutUint32(huge[29:33], crc32.ChecksumIEEE(huge[12:29]))
	if _, _, err = decodeTeamImage(huge, "a.png"); err == nil || err.Error() != "team_image_pixel_limit" {
		t.Fatal(err)
	}
	if _, _, err = decodeTeamImage(raw[:len(raw)/2], "a.png"); err == nil {
		t.Fatal("truncated PNG accepted")
	}
}
