package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"io"
	"strings"
	"time"
)

const teamImageOperationPrimitive = "windows-team-image-operation/v1"
const teamImagePixelLimit = 16 * 1024 * 1024
const teamImagePreviewLimit = 384 * 1024

type teamImageRect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}
type teamImageArguments struct {
	Path        string           `json:"path"`
	ExpectedSHA string           `json:"expected_sha256,omitempty"`
	SourceSHA   string           `json:"source_sha256,omitempty"`
	OutputPath  string           `json:"output_path,omitempty"`
	Rect        *teamImageRect   `json:"rect,omitempty"`
	Resize      *teamImageResize `json:"resize,omitempty"`
}
type teamImageOperationCommand struct {
	Version        int                    `json:"version"`
	Action         string                 `json:"action"`
	OperationKey   string                 `json:"operation_key"`
	Root           string                 `json:"root"`
	RootIdentity   *teamDirectoryIdentity `json:"root_identity"`
	WriteRoots     []string               `json:"write_roots"`
	ProofDirectory string                 `json:"proof_directory"`
	ExpiresAtMS    int64                  `json:"expires_at_ms"`
	Arguments      teamImageArguments     `json:"arguments"`
}
type teamImageDecodedFact struct {
	Path        string           `json:"path"`
	SHA         string           `json:"sha256"`
	MIME        string           `json:"mime_type"`
	Size        int              `json:"size_bytes"`
	Width       int              `json:"width"`
	Height      int              `json:"height"`
	Transparent bool             `json:"has_transparency"`
	AlphaMin    uint8            `json:"alpha_min"`
	AlphaMax    uint8            `json:"alpha_max"`
	ColorSpace  string           `json:"color_space"`
	SourceSHA   string           `json:"source_sha256,omitempty"`
	Rect        *teamImageRect   `json:"rect,omitempty"`
	Resize      *teamImageResize `json:"resize,omitempty"`
}
type teamImagePreviewFact struct {
	SHA       string `json:"sha256"`
	MIME      string `json:"mime_type"`
	Size      int    `json:"size_bytes"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	SourceSHA string `json:"source_sha256"`
	Transform string `json:"transform"`
}
type teamImageOperationFact struct {
	Schema    string                `json:"schema"`
	Operation string                `json:"operation"`
	Source    teamImageDecodedFact  `json:"source"`
	Preview   teamImagePreviewFact  `json:"preview"`
	Output    *teamImageDecodedFact `json:"output,omitempty"`
}

func decodeTeamImage(raw []byte, path string) (image.Image, teamImageDecodedFact, error) {
	var f teamImageDecodedFact
	if len(raw) == 0 || len(raw) > teamImageFileLimit {
		return nil, f, errors.New("team_image_bytes_limit")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (format != "png" && format != "jpeg") {
		return nil, f, errors.New("team_image_format_unsupported")
	}
	if config.Width < 1 || config.Height < 1 || config.Width > 16384 || config.Height > 16384 || int64(config.Width)*int64(config.Height) > teamImagePixelLimit {
		return nil, f, errors.New("team_image_pixel_limit")
	}
	if format == "png" {
		for p := 8; p+12 <= len(raw); {
			n := int64(binary.BigEndian.Uint32(raw[p : p+4]))
			if n > int64(len(raw)-p-12) {
				return nil, f, errors.New("team_image_decode_failed")
			}
			if string(raw[p+4:p+8]) == "acTL" {
				return nil, f, errors.New("team_image_animation_unsupported")
			}
			p += int(n) + 12
		}
	}
	im, decoded, err := image.Decode(bytes.NewReader(raw))
	if err != nil || decoded != format || im.Bounds().Dx() != config.Width || im.Bounds().Dy() != config.Height {
		return nil, f, errors.New("team_image_decode_failed")
	}
	lo, hi := uint8(255), uint8(0)
	for y := im.Bounds().Min.Y; y < im.Bounds().Max.Y; y++ {
		for x := im.Bounds().Min.X; x < im.Bounds().Max.X; x++ {
			a := color.NRGBAModel.Convert(im.At(x, y)).(color.NRGBA).A
			if a < lo {
				lo = a
			}
			if a > hi {
				hi = a
			}
		}
	}
	mime := "image/" + format
	f = teamImageDecodedFact{Path: path, SHA: teamNativeDigest(raw), MIME: mime, Size: len(raw), Width: config.Width, Height: config.Height, Transparent: lo < 255, AlphaMin: lo, AlphaMax: hi, ColorSpace: "unknown"}
	return im, f, nil
}
func teamImagePreview(im image.Image, source string) ([]byte, teamImagePreviewFact, error) {
	b := im.Bounds()
	w, h := b.Dx(), b.Dy()
	max := w
	if h > max {
		max = h
	}
	if max > 256 {
		w = w * 256 / max
		h = h * 256 / max
		if w < 1 {
			w = 1
		}
		if h < 1 {
			h = 1
		}
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			out.Set(x, y, im.At(b.Min.X+x*b.Dx()/w, b.Min.Y+y*b.Dy()/h))
		}
	}
	var encoded bytes.Buffer
	if png.Encode(&encoded, out) != nil || encoded.Len() > teamImagePreviewLimit {
		return nil, teamImagePreviewFact{}, errors.New("team_image_preview_limit")
	}
	raw := encoded.Bytes()
	return raw, teamImagePreviewFact{teamNativeDigest(raw), "image/png", len(raw), w, h, source, "nearest-neighbor-fit-256/v1"}, nil
}
func prepareTeamImageOperation(c teamImageOperationCommand, raw []byte) (teamImageOperationFact, []byte, []byte, error) {
	f := teamImageOperationFact{Schema: "team-image-operation/v1", Operation: c.Action}
	im, source, err := decodeTeamImage(raw, c.Arguments.Path)
	if err != nil {
		return f, nil, nil, err
	}
	f.Source = source
	a := c.Arguments
	var output []byte
	if c.Action == "inspect_image" {
		if a.SourceSHA != "" || a.OutputPath != "" || a.Rect != nil || a.Resize != nil || (a.ExpectedSHA != "" && a.ExpectedSHA != source.SHA) {
			return f, nil, nil, errors.New("team_image_source_changed")
		}
	} else if c.Action == "crop_image" {
		r := a.Rect
		if a.Resize != nil || a.ExpectedSHA != "" || a.SourceSHA != source.SHA || !teamDirectoryPath(a.OutputPath) || !strings.HasSuffix(a.OutputPath, ".png") || strings.EqualFold(a.OutputPath, a.Path) || r == nil || r.X < 0 || r.Y < 0 || r.Width < 1 || r.Height < 1 || r.X > source.Width-r.Width || r.Y > source.Height-r.Height {
			return f, nil, nil, errors.New("team_image_crop_invalid")
		}
		crop := image.NewNRGBA(image.Rect(0, 0, r.Width, r.Height))
		draw.Draw(crop, crop.Bounds(), im, image.Pt(r.X, r.Y), draw.Src)
		var encoded bytes.Buffer
		if png.Encode(&encoded, crop) != nil {
			return f, nil, nil, errors.New("team_image_encode_failed")
		}
		output = encoded.Bytes()
		var out teamImageDecodedFact
		im, out, err = decodeTeamImage(output, a.OutputPath)
		if err != nil {
			return f, nil, nil, err
		}
		out.SourceSHA = source.SHA
		out.Rect = r
		f.Output = &out
	} else if c.Action == "resize_image" {
		if a.ExpectedSHA != "" || a.Rect != nil || a.SourceSHA != source.SHA || !teamDirectoryPath(a.OutputPath) || !strings.HasSuffix(a.OutputPath, ".png") || strings.EqualFold(a.OutputPath, a.Path) || !validTeamImageResize(a.Resize) {
			return f, nil, nil, errors.New("team_image_resize_invalid")
		}
		resized := resizeTeamImage(im, *a.Resize)
		var encoded bytes.Buffer
		if png.Encode(&encoded, resized) != nil {
			return f, nil, nil, errors.New("team_image_encode_failed")
		}
		output = encoded.Bytes()
		var out teamImageDecodedFact
		im, out, err = decodeTeamImage(output, a.OutputPath)
		if err != nil {
			return f, nil, nil, err
		}
		out.SourceSHA = source.SHA
		out.Resize = a.Resize
		f.Output = &out
	} else {
		return f, nil, nil, errors.New("team_image_operation_invalid")
	}
	digest := source.SHA
	if f.Output != nil {
		digest = f.Output.SHA
	}
	preview, pf, err := teamImagePreview(im, digest)
	f.Preview = pf
	return f, preview, output, err
}

func runTeamImageOperation(input io.Reader, output io.Writer) error {
	r := bufio.NewReader(input)
	raw, err := readTeamImageLine(r, 65536)
	if err != nil {
		return err
	}
	var c teamImageOperationCommand
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || d.Decode(new(interface{})) != io.EOF || c.Version != 1 {
		return errors.New("team_image_input_invalid")
	}
	e := json.NewEncoder(output)
	if c.Action == "probe" {
		return e.Encode(map[string]interface{}{"version": 1, "primitive": teamImageOperationPrimitive, "state": nativeTeamImageFileCapability(), "operations": []string{"inspect_image", "crop_image", "resize_image"}})
	}
	if !teamDirectoryPath(c.Arguments.Path) || len(c.OperationKey) != 64 || !teamImageOperationKey(c.OperationKey) || c.ExpiresAtMS <= time.Now().UnixMilli() {
		return errors.New("team_image_input_invalid")
	}
	return nativeTeamImageSource(c, func(raw []byte) error {
		fact, preview, crop, err := prepareTeamImageOperation(c, raw)
		if err != nil {
			return e.Encode(map[string]interface{}{"version": 1, "primitive": teamImageOperationPrimitive, "operation_key": c.OperationKey, "state": "failed", "error_code": err.Error()})
		}
		if c.Action == "crop_image" || c.Action == "resize_image" {
			if err = e.Encode(map[string]interface{}{"version": 1, "primitive": teamImageOperationPrimitive, "operation_key": c.OperationKey, "phase": "ready", "fact": fact, "preview_base64": base64.StdEncoding.EncodeToString(preview)}); err != nil {
				return err
			}
			line, err := readTeamImageLine(r, 4096)
			if err != nil {
				return err
			}
			var ack struct {
				Version int    `json:"version"`
				Action  string `json:"action"`
				Key     string `json:"operation_key"`
			}
			dd := json.NewDecoder(bytes.NewReader(line))
			dd.DisallowUnknownFields()
			if dd.Decode(&ack) != nil || dd.Decode(new(interface{})) != io.EOF || ack.Version != 1 || ack.Action != "commit" || ack.Key != c.OperationKey || c.ExpiresAtMS <= time.Now().UnixMilli() {
				return errors.New("team_image_authority_expired")
			}
			// The host ACK is the grant/owner authorization point. Native checks
			// its bounded deadline again immediately before the atomic commit.
			// A cancellation racing that commit is unknown, not a promised rollback.
			guard := func() error {
				if c.ExpiresAtMS <= time.Now().UnixMilli() {
					return errors.New("team_image_authority_expired")
				}
				return nil
			}
			_, err = nativeTeamImageFileWithCommitGuard(teamImageFileCommand{Version: 1, Action: "commit", Root: c.Root, RootIdentity: c.RootIdentity, Path: c.Arguments.OutputPath, WriteRoots: c.WriteRoots, ProofDirectory: c.ProofDirectory, ArtifactID: c.OperationKey[:32], CommitID: "image-" + c.OperationKey[:32], SHA256: fact.Output.SHA, SizeBytes: int64(len(crop)), MimeType: "image/png"}, crop, guard, guard)
			if err != nil {
				code := "team_image_crop_commit_unknown"
				if c.Action == "resize_image" {
					code = "team_image_resize_commit_unknown"
				}
				return e.Encode(map[string]interface{}{"version": 1, "primitive": teamImageOperationPrimitive, "operation_key": c.OperationKey, "state": "unknown", "error_code": code})
			}
		}
		return e.Encode(map[string]interface{}{"version": 1, "primitive": teamImageOperationPrimitive, "operation_key": c.OperationKey, "state": "completed", "fact": fact, "preview_base64": base64.StdEncoding.EncodeToString(preview)})
	})
}
