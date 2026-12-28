//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func verificationGolden(t *testing.T, name string) []byte {
	t.Helper()
	b, e := os.ReadFile(filepath.Join("testdata", "image-verification", name+".json"))
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func verificationFixture(t *testing.T) (teamVerificationCommand, imageVerificationSelected) {
	t.Helper()
	requireNativeTestTempRoot(t)
	d := teamDirectoryFixture(t)
	raw := verificationGolden(t, "binding")
	var b imageVerificationBinding
	if err := decodeTeamVerificationStrict(raw, &b); err != nil {
		t.Fatal(err)
	}
	c := teamVerificationCommand{Version: 1, Action: "verify_image_assets", OperationKey: strings.Repeat("a", 64), Root: d.Root, RootIdentity: d.RootIdentity, ExpiresAtMS: time.Now().Add(25 * time.Second).UnixMilli(), RunID: b.RunID, TaskID: b.TaskID, WorkspaceEpoch: b.WorkspaceEpoch, InputSnapshotID: b.InputSnapshotID, BindingBody: string(raw), BindingDigest: teamNativeDigest(raw), Arguments: ImageVerificationInput{b.Spec.Path, b.Spec.SHA256, b.Target.SubmissionID}}
	s, e := selectTeamVerification(c)
	if e != nil {
		t.Fatal(e)
	}
	var asset struct {
		Base64 string `json:"base64"`
	}
	if json.Unmarshal(verificationGolden(t, "asset"), &asset) != nil {
		t.Fatal("asset")
	}
	img, e := base64.StdEncoding.Strict().DecodeString(asset.Base64)
	if e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"docs", "assets"} {
		if e = os.MkdirAll(filepath.Join(c.Root, name), 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e = os.WriteFile(filepath.Join(c.Root, b.Spec.Path), []byte(b.Spec.Body), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(c.Root, "assets/slice.png"), img, 0600); e != nil {
		t.Fatal(e)
	}
	return c, s
}
func rewriteVerificationBinding(t *testing.T, c teamVerificationCommand, change func(*imageVerificationBinding)) teamVerificationCommand {
	t.Helper()
	var b imageVerificationBinding
	if json.Unmarshal([]byte(c.BindingBody), &b) != nil {
		t.Fatal("binding")
	}
	change(&b)
	raw, e := json.Marshal(b)
	if e != nil {
		t.Fatal(e)
	}
	c.BindingBody = string(raw)
	c.BindingDigest = teamNativeDigest(raw)
	c.Arguments = ImageVerificationInput{b.Spec.Path, b.Spec.SHA256, b.Target.SubmissionID}
	return c
}
func TestTeamImageVerificationWindowsGoldenFixedWorker(t *testing.T) {
	c, _ := verificationFixture(t)
	raw, _ := json.Marshal(c)
	var out bytes.Buffer
	if err := runTeamVerification(context.Background(), bytes.NewReader(append(raw, '\n')), &out); err != nil {
		t.Fatal(err)
	}
	var frame struct {
		State  string          `json:"state"`
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(out.Bytes(), &frame) != nil || frame.State != "completed" {
		t.Fatal(out.String())
	}
	var actual, want interface{}
	json.Unmarshal(frame.Result, &actual)
	json.Unmarshal(verificationGolden(t, "result"), &want)
	if !reflect.DeepEqual(actual, want) {
		t.Fatalf("golden mismatch\n%s", frame.Result)
	}
	if bytes.Contains(out.Bytes(), []byte("base64")) || bytes.Contains(out.Bytes(), []byte("preview")) {
		t.Fatal("verification returned image")
	}
	probe := bytes.NewBufferString("{\"version\":1,\"action\":\"probe\"}\n")
	out.Reset()
	if runTeamVerification(context.Background(), probe, &out) != nil || !bytes.Contains(out.Bytes(), []byte(teamVerificationPrimitive)) {
		t.Fatal(out.String())
	}
}
func TestTeamImageVerificationWindowsFourStates(t *testing.T) {
	for _, mode := range []string{"pass", "fail", "spec_missing", "spec_changed", "asset_missing", "asset_changed", "unsupported_format", "source_changed", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			c, s := verificationFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			reads := map[string]int{}
			if mode == "fail" {
				c = rewriteVerificationBinding(t, c, func(b *imageVerificationBinding) {
					b.Spec.Body = strings.Replace(b.Spec.Body, `"width": 3`, `"width": 4`, 1)
					b.Spec.SHA256 = teamNativeDigest([]byte(b.Spec.Body))
				})
				s, _ = selectTeamVerification(c)
				os.WriteFile(filepath.Join(c.Root, s.binding.Spec.Path), []byte(s.binding.Spec.Body), 0600)
			}
			if mode == "spec_missing" {
				os.Remove(filepath.Join(c.Root, s.binding.Spec.Path))
			}
			if mode == "asset_missing" {
				os.Remove(filepath.Join(c.Root, "assets/slice.png"))
			}
			if mode == "spec_changed" {
				os.WriteFile(filepath.Join(c.Root, s.binding.Spec.Path), []byte("changed"), 0600)
			}
			if mode == "asset_changed" {
				os.WriteFile(filepath.Join(c.Root, "assets/slice.png"), []byte("changed"), 0600)
			}
			if mode == "unsupported_format" {
				data := []byte("GIF89a unsupported")
				os.WriteFile(filepath.Join(c.Root, "assets/slice.png"), data, 0600)
				c = rewriteVerificationBinding(t, c, func(b *imageVerificationBinding) { b.Artifacts[0].SHA256 = teamNativeDigest(data) })
				s, _ = selectTeamVerification(c)
			}
			f, err := measureImageVerification(ctx, s, func(name string, limit int64) ([]byte, []byte, error) {
				reads[name]++
				if name != "docs/image-checks.json" && reads[name] > 1 && mode == "source_changed" {
					return nil, nil, errTeamVerificationChanged
				}
				if name != "docs/image-checks.json" && mode == "cancel" {
					cancel()
					return nil, nil, ctx.Err()
				}
				return teamVerificationReadFile(c.Root, name, c.RootIdentity, limit)
			}, ctx.Err)
			if mode == "cancel" {
				if !errors.Is(err, context.Canceled) {
					t.Fatal("cancel produced terminal", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := "blocked"
			switch mode {
			case "pass", "fail":
				want = mode
			case "unsupported_format", "source_changed":
				want = "inconclusive"
			}
			if f.Status != want || len(f.Files) != 1 || len(f.Checks) != 4 {
				t.Fatal(f)
			}
			if want == "blocked" || want == "inconclusive" {
				for _, check := range f.Checks {
					if check.Actual != nil || check.Status != want {
						t.Fatal("invented partial pass", check)
					}
				}
			}
		})
	}
}
func TestTeamImageVerificationWindowsStrictSourceAndNumbers(t *testing.T) {
	c, s := verificationFixture(t)
	for _, num := range []string{"3", "3.0", "3e0"} {
		body := strings.Replace(s.binding.Spec.Body, `"width": 3`, `"width": `+num, 1)
		if _, err := parseImageVerificationSpec(body); err != nil {
			t.Fatal("integer rejected", num, err)
		}
	}
	for _, num := range []string{"3.0000000000000001", "3.1", "null", "9007199254740992", "3e999999999", "0e999999999", strings.Repeat("0", 129)} {
		body := strings.Replace(s.binding.Spec.Body, `"width": 3`, `"width": `+num, 1)
		if _, err := parseImageVerificationSpec(body); err == nil {
			t.Fatal("invalid number accepted", num)
		}
	}
	if _, err := parseImageVerificationExpected(imageVerificationRule{Kind: "dimensions", Expected: []byte(`{"width":16384,"height":16384}`)}); err == nil {
		t.Fatal("oversize product")
	}
	for _, change := range []func(*imageVerificationBinding){func(b *imageVerificationBinding) { b.Mode = "self" }, func(b *imageVerificationBinding) { b.SpecOrigin.InputKey = "model_invented" }, func(b *imageVerificationBinding) { b.Target.TaskID = b.TaskID }, func(b *imageVerificationBinding) { b.CoverageIDs = []string{"foreign"} }, func(b *imageVerificationBinding) { b.Artifacts[0].Path = "other.png" }, func(b *imageVerificationBinding) { b.RunID = strings.Repeat("f", 32) }} {
		if _, err := selectTeamVerification(rewriteVerificationBinding(t, c, change)); err == nil {
			t.Fatal("wrong source accepted")
		}
	}
	for _, body := range []string{strings.Replace(s.binding.Spec.Body, `"width": 3`, `"width":3,"width":3`, 1), strings.Replace(s.binding.Spec.Body, `"width": 3`, `"width":3,"extra":0`, 1), strings.Replace(s.binding.Spec.Body, `"dimensions"`, `"looks_good"`, 1)} {
		if _, err := parseImageVerificationSpec(body); err == nil {
			t.Fatal("invalid spec accepted")
		}
	}
	for _, name := range []string{"../a", "assets/CON.png", ".aiopentool/a", ".git/a", "assets/.team-x", "a\nb", "a//b", "a.", "x\\y"} {
		if validImageVerificationPath(name) {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"specifications/assets.spec", "assets/中文 图.png"} {
		if !validImageVerificationPath(name) {
			t.Fatal(name)
		}
	}
}
func TestTeamImageVerificationWindowsReadBudgetAndIdentity(t *testing.T) {
	c, s := verificationFixture(t)
	for _, limit := range []int64{0, 1, 86} {
		raw, _, err := teamVerificationReadFile(c.Root, "assets/slice.png", c.RootIdentity, limit)
		if !errors.Is(err, errTeamVerificationBudget) || raw != nil {
			t.Fatal(limit, len(raw), err)
		}
	}
	if raw, _, err := teamVerificationReadFile(c.Root, "assets/slice.png", c.RootIdentity, 87); err != nil || len(raw) != 87 {
		t.Fatal(len(raw), err)
	}
	wrong := *c.RootIdentity
	wrong.File = "1"
	if _, _, err := teamVerificationReadFile(c.Root, "assets/slice.png", &wrong, 87); err == nil {
		t.Fatal("wrong root")
	}
	changed := c
	changed.RootIdentity = &wrong
	if _, err := executeTeamVerification(context.Background(), changed); err == nil {
		t.Fatal("workspace mismatch became completed result")
	}
	if err := os.Link(filepath.Join(c.Root, "assets/slice.png"), filepath.Join(c.Root, "assets/alias.png")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := teamVerificationReadFile(c.Root, "assets/alias.png", c.RootIdentity, 87); err == nil {
		t.Fatal("hardlink source")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := executeTeamVerification(ctx, c); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled", err)
	}
	c.ExpiresAtMS = time.Now().Add(-time.Second).UnixMilli()
	if _, err := executeTeamVerification(context.Background(), c); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("expired", err)
	}
	if err := os.WriteFile(filepath.Join(c.Root, s.binding.Spec.Path), bytes.Repeat([]byte(" "), ImageVerificationSpecBudget+1), 0600); err != nil {
		t.Fatal(err)
	}
	c.ExpiresAtMS = time.Now().Add(time.Second).UnixMilli()
	f, err := executeTeamVerification(context.Background(), c)
	if err != nil || f.Status != "blocked" || f.Files[0].Reason != "budget_exceeded" {
		t.Fatal(f, err)
	}
}

func TestTeamImageVerificationWindowsFourRulesAndJPEG(t *testing.T) {
	_, s := verificationFixture(t)
	data, e := base64.StdEncoding.DecodeString(func() string {
		var a struct {
			Base64 string `json:"base64"`
		}
		json.Unmarshal(verificationGolden(t, "asset"), &a)
		return a.Base64
	}())
	if e != nil {
		t.Fatal(e)
	}
	read := func(name string, limit int64) ([]byte, []byte, error) {
		if name == s.binding.Spec.Path {
			return []byte(s.binding.Spec.Body), []byte("spec"), nil
		}
		return data, []byte(name), nil
	}
	for i, expected := range []string{`{"width":4,"height":2}`, `{"mime_type":"image/jpeg"}`, `{"max_bytes":86}`, `{"mode":"opaque"}`} {
		t.Run(s.spec.Checks[i].Kind, func(t *testing.T) {
			original := s.spec.Checks[i].Expected
			s.spec.Checks[i].Expected = []byte(expected)
			defer func() { s.spec.Checks[i].Expected = original }()
			f, err := measureImageVerification(context.Background(), s, read, func() error { return nil })
			if err != nil || f.Status != "fail" || f.Checks[i].Status != "fail" || f.Checks[i].Actual == nil {
				t.Fatal(f, err)
			}
		})
	}
	var jpegRaw bytes.Buffer
	if jpeg.Encode(&jpegRaw, image.NewRGBA(image.Rect(0, 0, 3, 2)), nil) != nil {
		t.Fatal("jpeg")
	}
	data = jpegRaw.Bytes()
	s.binding.Artifacts[0].SHA256 = teamNativeDigest(data)
	s.spec.Checks[1].Expected = []byte(`{"mime_type":"image/jpeg"}`)
	s.spec.Checks[2].Expected = []byte(`{"max_bytes":65536}`)
	s.spec.Checks[3].Expected = []byte(`{"mode":"opaque"}`)
	f, err := measureImageVerification(context.Background(), s, read, func() error { return nil })
	if err != nil || f.Status != "pass" || f.Files[0].Observed.AlphaMin != 255 {
		t.Fatal(f, err)
	}
}

func TestTeamImageVerificationWindowsAggregateBudgets(t *testing.T) {
	for _, kind := range []string{"bytes", "pixels"} {
		t.Run(kind, func(t *testing.T) {
			_, s := verificationFixture(t)
			s.spec.Assets = nil
			s.spec.Checks = nil
			s.binding.Artifacts = nil
			data := make([]byte, teamImageFileLimit)
			if kind == "pixels" {
				data = decodedPNG(t, 4096, 4096)
			}
			sha := teamNativeDigest(data)
			for _, id := range []string{"a", "b", "c", "d", "e"} {
				s.spec.Assets = append(s.spec.Assets, imageVerificationAsset{id, "assets/" + id + ".png"})
				s.spec.Checks = append(s.spec.Checks, imageVerificationRule{id, id, "mime", []byte(`{"mime_type":"image/png"}`)})
				s.binding.Artifacts = append(s.binding.Artifacts, struct {
					AssetID     string `json:"asset_id"`
					Path        string `json:"path"`
					SHA256      string `json:"sha256"`
					EvidenceRef string `json:"evidence_ref"`
				}{id, "assets/" + id + ".png", sha, "fixture"})
			}
			reads := map[string]int{}
			f, err := measureImageVerification(context.Background(), s, func(name string, limit int64) ([]byte, []byte, error) {
				if name == s.binding.Spec.Path {
					return []byte(s.binding.Spec.Body), []byte("spec"), nil
				}
				reads[name]++
				if int64(len(data)) > limit {
					t.Fatal("reader not bounded", limit, len(data))
				}
				return data, []byte(name), nil
			}, func() error { return nil })
			if err != nil || f.Status != "blocked" || len(f.Checks) != 5 || f.Files[4].Reason != "budget_exceeded" || f.Checks[4].Actual != nil {
				t.Fatal(f, err)
			}
			if kind == "bytes" && reads["assets/e.png"] != 0 {
				t.Fatal("read fifth over total byte budget")
			}
			if kind == "pixels" && f.Files[0].Observed == nil {
				t.Fatal("pixel case did not perform actual decoding")
			}
		})
	}
}
