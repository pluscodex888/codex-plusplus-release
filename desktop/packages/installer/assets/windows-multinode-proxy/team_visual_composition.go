package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	teamvisual "github.com/pluscodex888/codexpp-multinode-proxy/internal/teamvisual"
	"image/color"
	"image/png"
	"io"
	"os"
	"reflect"
	"time"
)

const teamCompositionPrimitive = "windows-team-visual-composition/v1"

type teamCompositionCommand struct {
	Root           string
	Identity       *teamDirectoryIdentity
	Expires        int64
	Key            string
	Binding        map[string]interface{}
	Digest         string
	Execution      map[string]interface{}
	WriteRoots     []string
	ProofDirectory string
}

// Only this fixed entry can publish compositions. The host supplies the real
// Admit/Grant/Begin tuple outside model args; leases survive commit and readback.
func runTeamVisualComposition(ctx context.Context, input io.Reader, output io.Writer) error {
	reader := bufio.NewReader(input)
	raw, e := readTeamImageLine(reader, 512*1024)
	if e != nil {
		return e
	}
	v, e := teamPixelParse(raw)
	if e != nil {
		return e
	}
	m := pixelMap(v)
	enc := json.NewEncoder(output)
	if pixelInt(m, "version") != 1 {
		return errTeamComposition
	}
	if pixelText(m, "action") == "probe" {
		if len(m) != 2 {
			return errTeamComposition
		}
		cap := map[string]interface{}{}
		for k, v := range pixelMap(pixelMap(teamCompositionDefinitions["capability"])["properties"]) {
			cap[k] = pixelMap(v)["const"]
		}
		return enc.Encode(map[string]interface{}{"version": 1, "primitive": teamCompositionPrimitive, "state": nativeTeamImageFileCapability(), "capability": cap})
	}
	for _, k := range []string{"version", "action", "operation_key", "root", "root_identity", "write_roots", "proof_directory", "expires_at_ms", "scope", "binding_body", "binding_digest", "arguments", "execution"} {
		if _, ok := m[k]; !ok {
			return errTeamComposition
		}
	}
	if len(m) != 13 || pixelText(m, "action") != "compose_image_assets" || !teamImageOperationKey(pixelText(m, "operation_key")) || compositionShape(m["scope"], "scope") != nil || compositionShape(m["arguments"], "args") != nil || compositionShape(m["execution"], "execution") != nil {
		return errTeamComposition
	}
	b, e := teamCompositionBinding(pixelText(m, "binding_body"), pixelText(m, "binding_digest"))
	if e != nil || !reflect.DeepEqual(m["scope"], b["scope"]) || pixelMap(m["arguments"])["binding_digest"] != m["binding_digest"] {
		return errTeamComposition
	}
	identity := pixelMap(m["root_identity"])
	if len(identity) != 2 || pixelText(identity, "volume") == "" || pixelText(identity, "file") == "" {
		return errTeamComposition
	}
	roots, ok := m["write_roots"].([]interface{})
	if !ok || len(roots) == 0 || len(roots) > 128 {
		return errTeamComposition
	}
	var writes []string
	for _, v := range roots {
		r, ok := v.(string)
		if !ok || r == "" {
			return errTeamComposition
		}
		writes = append(writes, r)
	}
	c := teamCompositionCommand{Root: pixelText(m, "root"), Identity: &teamDirectoryIdentity{Volume: pixelText(identity, "volume"), File: pixelText(identity, "file")}, Expires: pixelInt(m, "expires_at_ms"), Key: pixelText(m, "operation_key"), Binding: b, Digest: pixelText(m, "binding_digest"), Execution: pixelMap(m["execution"]), WriteRoots: writes, ProofDirectory: pixelText(m, "proof_directory")}
	if c.Expires <= time.Now().UnixMilli() || c.Expires > time.Now().Add(30*time.Second).UnixMilli() {
		return errTeamComposition
	}
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(c.Expires))
	defer cancel()
	ready := func(result map[string]interface{}) error {
		if e := enc.Encode(map[string]interface{}{"version": 1, "primitive": teamCompositionPrimitive, "operation_key": c.Key, "phase": "ready", "result": result}); e != nil {
			return e
		}
		line, e := readTeamImageLine(reader, 4096)
		if e != nil {
			return e
		}
		v, e := teamPixelParse(line)
		a := pixelMap(v)
		if e != nil || len(a) != 3 || pixelInt(a, "version") != 1 || a["action"] != "commit" || a["operation_key"] != c.Key || ctx.Err() != nil || c.Expires <= time.Now().UnixMilli() {
			return errors.New("team_visual_composition_commit_denied")
		}
		return nil
	}
	result, e := executeTeamVisualComposition(ctx, c, ready)
	if e != nil {
		return e
	}
	return enc.Encode(map[string]interface{}{"version": 1, "primitive": teamCompositionPrimitive, "operation_key": c.Key, "state": "completed", "result": result})
}
func executeTeamVisualComposition(ctx context.Context, c teamCompositionCommand, ready func(map[string]interface{}) error) (map[string]interface{}, error) {
	if e := teamCompositionWriteScope(c); e != nil {
		return nil, e
	}
	var leases []*teamPixelLease
	defer func() {
		for i := len(leases) - 1; i >= 0; i-- {
			leases[i].close()
		}
	}()
	check := func() error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if c.Expires <= time.Now().UnixMilli() {
			return context.DeadlineExceeded
		}
		for _, l := range leases {
			if e := l.check(); e != nil {
				return e
			}
		}
		return nil
	}
	b := c.Binding
	layers := b["layers"].([]interface{})
	files := make([]interface{}, len(layers))
	for i, v := range layers {
		l := pixelMap(v)
		s := pixelMap(l["source"])
		files[i] = map[string]interface{}{"index": i, "layer_id": l["layer_id"], "path": s["path"], "expected_sha256": s["sha256"], "status": "not_read", "reason_code": "not_attempted", "observed": nil}
	}
	facts := map[string]interface{}{"schema": "team-visual-asset-composition-result/v1", "tool_name": "compose_image_assets", "binding_digest": c.Digest, "recipe_sha256": pixelMap(b["recipe"])["sha256"], "scope": b["scope"], "status": "blocked", "reason_code": "source_unavailable", "execution": c.Execution, "files": files, "composition": nil}
	result := map[string]interface{}{"success": false, "facts": facts, "artifacts": []interface{}{}}
	blocked := func(reason string) (map[string]interface{}, error) {
		facts["reason_code"] = reason
		if e := check(); e != nil {
			return nil, e
		}
		return result, nil
	}
	var inputs []teamvisual.CompositionLayer
	rect := func(v interface{}) teamvisual.CompositionRect {
		m := pixelMap(v)
		return teamvisual.CompositionRect{X: int(pixelInt(m, "x")), Y: int(pixelInt(m, "y")), Width: int(pixelInt(m, "width")), Height: int(pixelInt(m, "height"))}
	}
	for i, v := range layers {
		if e := check(); e != nil {
			return nil, e
		}
		l := pixelMap(v)
		s := pixelMap(l["source"])
		o := pixelMap(files[i])
		lease, e := teamVisualPixelOpen(c.Root, pixelText(s, "path"), c.Identity, 64*1024*1024)
		if lease != nil {
			leases = append(leases, lease)
		}
		var rootError *teamVerificationRootError
		if errors.As(e, &rootError) {
			return nil, e
		}
		if ce := check(); ce != nil {
			return nil, ce
		}
		if e != nil {
			switch {
			case os.IsNotExist(e):
				o["status"] = "unavailable"
				o["reason_code"] = "not_found"
				return blocked("source_unavailable")
			case errors.Is(e, errTeamVerificationBudget):
				o["status"] = "unavailable"
				o["reason_code"] = "budget_exceeded"
				return blocked("budget_exceeded")
			default:
				return nil, e
			}
		}
		sha := teamNativeDigest(lease.raw)
		size := len(lease.raw)
		if size > 0 {
			o["observed"] = map[string]interface{}{"sha256": sha, "size_bytes": size}
		}
		if int64(size) != pixelInt(s, "size_bytes") {
			o["status"] = "mismatch"
			o["reason_code"] = "size_mismatch"
			return blocked("source_changed")
		}
		if sha != s["sha256"] {
			o["status"] = "mismatch"
			o["reason_code"] = "sha_mismatch"
			return blocked("source_changed")
		}
		config, e := png.DecodeConfig(bytes.NewReader(lease.raw))
		if e != nil {
			o["status"] = "unavailable"
			o["reason_code"] = "unsupported_png"
			o["observed"] = nil
			return blocked("unsupported_png")
		}
		if int64(config.Width) != pixelInt(s, "width") || int64(config.Height) != pixelInt(s, "height") {
			o["status"] = "mismatch"
			o["reason_code"] = "dimensions_mismatch"
			return blocked("source_changed")
		}
		o["status"] = "verified"
		o["reason_code"] = "none"
		inputs = append(inputs, teamvisual.CompositionLayer{PNG: lease.raw, ExpectedSHA256: sha, ExpectedSize: size, Width: config.Width, Height: config.Height, X: int(pixelInt(l, "x")), Y: int(pixelInt(l, "y")), Opacity: uint8(pixelInt(l, "opacity")), Clip: rect(l["clip"])})
	}
	canvas := pixelMap(b["canvas"])
	bg := canvas["background_rgba"].([]interface{})
	composed, e := teamvisual.Compose(ctx, inputs, teamvisual.CompositionCanvas{Width: int(pixelInt(canvas, "width")), Height: int(pixelInt(canvas, "height")), Background: color.NRGBA{R: uint8(bg[0].(int64)), G: uint8(bg[1].(int64)), B: uint8(bg[2].(int64)), A: uint8(bg[3].(int64))}})
	if e != nil {
		switch {
		case errors.Is(e, teamvisual.ErrImage):
			return blocked("unsupported_png")
		case errors.Is(e, teamvisual.ErrBudget):
			return blocked("budget_exceeded")
		default:
			return nil, e
		}
	}
	defer func() {
		for i := range composed.PNG {
			composed.PNG[i] = 0
		}
	}()
	if e = check(); e != nil {
		return nil, e
	}
	rectangle := func(r teamvisual.CompositionRect) map[string]interface{} {
		return map[string]interface{}{"x": r.X, "y": r.Y, "width": r.Width, "height": r.Height}
	}
	layerFacts := make([]interface{}, len(composed.Layers))
	for i, l := range composed.Layers {
		layerFacts[i] = map[string]interface{}{"index": l.Index, "source_sha256": l.SourceSHA256, "source_size": l.SourceSize, "source_width": l.SourceWidth, "source_height": l.SourceHeight, "x": l.X, "y": l.Y, "opacity": l.Opacity, "clip": rectangle(l.Clip), "coverage": rectangle(l.Coverage), "sampled_pixels": l.SampledPixels}
	}
	facts["status"] = "completed"
	facts["reason_code"] = "none"
	facts["composition"] = map[string]interface{}{"schema": composed.Schema, "profile": composed.Profile, "png_sha256": composed.PNGSHA256, "png_size": composed.PNGSize, "rgba_sha256": composed.RGBASHA256, "width": composed.Width, "height": composed.Height, "layers": layerFacts}
	result["success"] = true
	result["artifacts"] = []interface{}{map[string]interface{}{"path": b["output_path"], "digest": composed.PNGSHA256, "state": "completed"}}
	encoded, e := json.Marshal(result)
	if e != nil || len(encoded) > 131072 {
		return nil, errTeamComposition
	}
	normalized, e := teamPixelParse(encoded)
	if e != nil || compositionShape(normalized, "result") != nil {
		return nil, errTeamComposition
	}
	artifactID := c.Key[:32]
	command := teamImageFileCommand{Version: 1, Action: "commit", Root: c.Root, Path: pixelText(b, "output_path"), RootIdentity: c.Identity, WriteRoots: c.WriteRoots, ProofDirectory: c.ProofDirectory, ArtifactID: artifactID, CommitID: "image-" + artifactID, SHA256: composed.PNGSHA256, SizeBytes: int64(composed.PNGSize), MimeType: "image/png", ExpiresAtMS: c.Expires}
	// ready runs while output parents are also pinned. No error after this call
	// is converted to a typed blocked result: publication may have happened.
	fact, e := nativeTeamImageFileWithCommitGuard(command, composed.PNG, func() error {
		if e := check(); e != nil {
			return e
		}
		if e := ready(result); e != nil {
			return e
		}
		return check()
	}, check)
	if e != nil {
		return nil, e
	}
	if fact.Path != command.Path || fact.SHA256 != command.SHA256 || fact.SizeBytes != command.SizeBytes || fact.MimeType != "image/png" {
		return nil, errors.New("team_visual_composition_readback_changed")
	}
	if e = check(); e != nil {
		return nil, e
	}
	return result, nil
}
