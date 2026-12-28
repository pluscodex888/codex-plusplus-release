package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	teamvisual "github.com/pluscodex888/codexpp-multinode-proxy/internal/teamvisual"
	"io"
	"os"
	"reflect"
	"time"
)

const teamPixelPrimitive = "windows-team-visual-pixels/v1"

type teamPixelLease struct {
	raw   []byte
	check func() error
	close func()
}
type teamPixelObserved struct {
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}
type teamPixelFile struct {
	Path           string             `json:"path"`
	ExpectedSHA256 string             `json:"expected_sha256"`
	Status         string             `json:"status"`
	Reason         string             `json:"reason_code"`
	Observed       *teamPixelObserved `json:"observed"`
}
type teamPixelFacts struct {
	Schema         string             `json:"schema"`
	BindingDigest  string             `json:"binding_digest"`
	DecoderProfile string             `json:"decoder_profile"`
	Reference      teamPixelFile      `json:"reference"`
	Actual         teamPixelFile      `json:"actual"`
	Status         string             `json:"status"`
	Reason         string             `json:"reason_code"`
	Comparison     *teamvisual.Result `json:"comparison"`
}
type teamPixelCommand struct {
	Root     string
	Identity *teamDirectoryIdentity
	Expires  int64
	Key      string
	Binding  map[string]interface{}
	Digest   string
}

func runTeamVisualPixels(ctx context.Context, input io.Reader, output io.Writer) error {
	raw, e := readTeamImageLine(bufio.NewReader(input), 128*1024)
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
		return errTeamPixels
	}
	if pixelText(m, "action") == "probe" {
		if len(m) != 2 {
			return errTeamPixels
		}
		cap := map[string]interface{}{}
		for k, v := range pixelMap(pixelMap(teamPixelDefinitions["capability"])["properties"]) {
			cap[k] = pixelMap(v)["const"]
		}
		return enc.Encode(map[string]interface{}{"version": 1, "primitive": teamPixelPrimitive, "state": nativeTeamImageFileCapability(), "capability": cap})
	}
	for _, k := range []string{"version", "action", "operation_key", "root", "root_identity", "expires_at_ms", "scope", "binding_body", "binding_digest", "arguments"} {
		if _, ok := m[k]; !ok {
			return errTeamPixels
		}
	}
	if len(m) != 10 || pixelText(m, "action") != "compare_image_pixels" || !teamImageOperationKey(pixelText(m, "operation_key")) || pixelShape(m["scope"], "scope") != nil || pixelShape(m["arguments"], "args") != nil {
		return errTeamPixels
	}
	b, e := teamPixelBinding(pixelText(m, "binding_body"), pixelText(m, "binding_digest"))
	if e != nil || !reflect.DeepEqual(m["scope"], b["scope"]) || pixelMap(m["arguments"])["binding_digest"] != m["binding_digest"] {
		return errTeamPixels
	}
	identity := pixelMap(m["root_identity"])
	if len(identity) != 2 || pixelText(identity, "volume") == "" || pixelText(identity, "file") == "" {
		return errTeamPixels
	}
	c := teamPixelCommand{Root: pixelText(m, "root"), Identity: &teamDirectoryIdentity{Volume: pixelText(identity, "volume"), File: pixelText(identity, "file")}, Expires: pixelInt(m, "expires_at_ms"), Key: pixelText(m, "operation_key"), Binding: b, Digest: pixelText(m, "binding_digest")}
	if c.Expires <= time.Now().UnixMilli() || c.Expires > time.Now().Add(30*time.Second).UnixMilli() {
		return errTeamPixels
	}
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(c.Expires))
	defer cancel()
	facts, e := executeTeamVisualPixels(ctx, c)
	if e != nil && facts == nil {
		return e
	}
	state := "completed"
	if e != nil {
		state = "unknown"
	}
	return enc.Encode(map[string]interface{}{"version": 1, "primitive": teamPixelPrimitive, "operation_key": c.Key, "state": state, "result": map[string]interface{}{"success": true, "facts": facts}})
}
func executeTeamVisualPixels(ctx context.Context, c teamPixelCommand) (*teamPixelFacts, error) {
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
	f := &teamPixelFacts{Schema: "team-visual-pixel-comparison/v1", BindingDigest: c.Digest, DecoderProfile: "png-rgba8-straight-srgb/v1"}
	read := func(expected map[string]interface{}) (teamPixelFile, []byte, error) {
		item := teamPixelFile{Path: pixelText(expected, "path"), ExpectedSHA256: pixelText(expected, "sha256"), Status: "inconclusive", Reason: "not_checked"}
		if e := check(); e != nil {
			return item, nil, e
		}
		lease, e := teamVisualPixelOpen(c.Root, item.Path, c.Identity, 64*1024*1024)
		if lease != nil {
			leases = append(leases, lease)
		}
		var rootError *teamVerificationRootError
		if errors.As(e, &rootError) {
			return item, nil, e
		}
		if ce := check(); ce != nil {
			return item, nil, ce
		}
		if e != nil {
			switch {
			case os.IsNotExist(e):
				item.Status = "blocked"
				item.Reason = "asset_missing"
			case os.IsPermission(e):
				item.Status = "blocked"
				item.Reason = "access_denied"
			case errors.Is(e, errTeamVerificationBudget):
				item.Status = "blocked"
				item.Reason = "image_budget_exceeded"
			case errors.Is(e, errTeamVerificationChanged):
				item.Reason = "source_changed"
			default:
				item.Reason = "read_failed"
			}
			return item, nil, nil
		}
		item.Observed = &teamPixelObserved{SHA256: teamNativeDigest(lease.raw), SizeBytes: int64(len(lease.raw))}
		if item.Observed.SHA256 != item.ExpectedSHA256 || item.Observed.SizeBytes != pixelInt(expected, "size_bytes") {
			item.Status = "blocked"
			item.Reason = "asset_changed"
			return item, nil, nil
		}
		item.Status = "ready"
		item.Reason = "ok"
		return item, lease.raw, nil
	}
	reference, actual := pixelMap(c.Binding["reference"]), pixelMap(c.Binding["actual"])
	var a, z []byte
	var e error
	f.Reference, a, e = read(reference)
	if e != nil {
		return nil, e
	}
	f.Actual, z, e = read(actual)
	if e != nil {
		return nil, e
	}
	for _, status := range []string{"blocked", "inconclusive"} {
		for _, file := range []teamPixelFile{f.Reference, f.Actual} {
			if file.Status == status {
				f.Status = status
				f.Reason = file.Reason
				if e = check(); e != nil {
					return nil, e
				}
				return f, nil
			}
		}
	}
	result, e := teamvisual.Compare(ctx, a, z, teamvisual.Binding{Width: int(pixelInt(reference, "width")), Height: int(pixelInt(reference, "height")), ReferenceSHA256: pixelText(reference, "sha256"), ActualSHA256: pixelText(actual, "sha256")})
	switch {
	case e == nil:
		f.Comparison = &result
		f.Status = "different"
		f.Reason = "pixels_differ"
		if result.Equal {
			f.Status = "equal"
			f.Reason = "ok"
		}
	case errors.Is(e, teamvisual.ErrImage):
		f.Status = "inconclusive"
		f.Reason = "invalid_or_unsupported_png"
	case errors.Is(e, teamvisual.ErrBudget):
		f.Status = "blocked"
		f.Reason = "image_budget_exceeded"
	case errors.Is(e, teamvisual.ErrBinding):
		f.Status = "blocked"
		f.Reason = "dimensions_mismatch"
	default:
		return nil, e
	}
	if e = check(); e != nil {
		return f, e
	}
	return f, nil
}
