//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTeamImageOperationDeadlineGuardRollsBackAtomicPublication(t *testing.T) {
	c, raw := imageOperationFixture(t)
	fact, _, crop, err := prepareTeamImageOperation(c, raw)
	if err != nil {
		t.Fatal(err)
	}
	_, err = nativeTeamImageFileWithCommitGuard(teamImageFileCommand{Version: 1, Action: "commit", Root: c.Root, RootIdentity: c.RootIdentity, Path: c.Arguments.OutputPath, WriteRoots: c.WriteRoots, ProofDirectory: c.ProofDirectory, ArtifactID: c.OperationKey[:32], CommitID: "image-" + c.OperationKey[:32], SHA256: fact.Output.SHA, SizeBytes: int64(len(crop)), MimeType: "image/png"}, crop, func() error { return nil }, func() error { return errors.New("team_image_authority_expired") })
	if err == nil {
		t.Fatal("expired authorization committed")
	}
	if _, err := os.Stat(filepath.Join(c.Root, c.Arguments.OutputPath)); !os.IsNotExist(err) {
		t.Fatal("output escaped rolled-back transaction", err)
	}
	if _, err := os.Stat(filepath.Join(c.ProofDirectory, "image-"+c.OperationKey[:32]+".json")); !os.IsNotExist(err) {
		t.Fatal("proof escaped rolled-back transaction", err)
	}
}

func imageOperationFixture(t *testing.T) (teamImageOperationCommand, []byte) {
	c := teamDirectoryFixture(t)
	raw := decodedPNG(t, 7, 5)
	if err := os.WriteFile(filepath.Join(c.Root, "source.png"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	return teamImageOperationCommand{Version: 1, Action: "crop_image", OperationKey: strings.Repeat("d", 64), Root: c.Root, RootIdentity: c.RootIdentity, WriteRoots: c.WriteRoots, ProofDirectory: t.TempDir(), ExpiresAtMS: time.Now().Add(time.Minute).UnixMilli(), Arguments: teamImageArguments{Path: "source.png", SourceSHA: teamNativeDigest(raw), OutputPath: "crop.png", Rect: &teamImageRect{2, 1, 3, 2}}}, raw
}
func runImageOperationFixture(c teamImageOperationCommand, ack bool) ([]byte, error) {
	b, _ := json.Marshal(c)
	b = append(b, '\n')
	if ack {
		a, _ := json.Marshal(map[string]interface{}{"version": 1, "action": "commit", "operation_key": c.OperationKey})
		b = append(b, a...)
		b = append(b, '\n')
	}
	var out bytes.Buffer
	err := runTeamImageOperation(bytes.NewReader(b), &out)
	return out.Bytes(), err
}
func TestTeamImageOperationNativeAtomicReadbackAndPinnedSource(t *testing.T) {
	c, source := imageOperationFixture(t)
	out, err := runImageOperationFixture(c, true)
	if err != nil || !bytes.Contains(out, []byte(`"state":"completed"`)) {
		t.Fatal(string(out), err)
	}
	actual, err := os.ReadFile(filepath.Join(c.Root, "crop.png"))
	if err != nil {
		t.Fatal(err)
	}
	_, _, expected, err := prepareTeamImageOperation(c, source)
	if err != nil || !bytes.Equal(actual, expected) {
		t.Fatal(err)
	}
	info, _ := os.Stat(filepath.Join(c.Root, "crop.png"))
	out, err = runImageOperationFixture(c, true)
	after, _ := os.Stat(filepath.Join(c.Root, "crop.png"))
	if err != nil || !bytes.Contains(out, []byte(`"state":"completed"`)) || !os.SameFile(info, after) {
		t.Fatal("replayed publication", string(out), err)
	}
	if err = nativeTeamImageSource(c, func([]byte) error {
		if err := os.WriteFile(filepath.Join(c.Root, "source.png"), []byte("changed"), 0600); err == nil {
			t.Fatal("source mutated while pinned")
		}
		if err := os.Rename(c.Root, c.Root+"-moved"); err == nil {
			t.Fatal("workspace renamed while pinned")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
func TestTeamImageOperationNativeDenials(t *testing.T) {
	for _, name := range []string{"missing ack", "existing unrelated", "write scope", "root replaced", "source changed", "hardlink"} {
		t.Run(name, func(t *testing.T) {
			c, _ := imageOperationFixture(t)
			ack := true
			switch name {
			case "missing ack":
				ack = false
			case "existing unrelated":
				os.WriteFile(filepath.Join(c.Root, "crop.png"), []byte("user"), 0600)
			case "write scope":
				c.WriteRoots = []string{filepath.Join(c.Root, "other")}
			case "root replaced":
				c.RootIdentity.File = "1"
			case "source changed":
				c.Arguments.SourceSHA = strings.Repeat("0", 64)
			case "hardlink":
				if err := os.Link(filepath.Join(c.Root, "source.png"), filepath.Join(c.Root, "other.png")); err != nil {
					t.Fatal(err)
				}
			}
			out, err := runImageOperationFixture(c, ack)
			if err == nil && bytes.Contains(out, []byte(`"state":"completed"`)) {
				t.Fatal(string(out))
			}
			if name != "existing unrelated" {
				if _, err := os.Stat(filepath.Join(c.Root, "crop.png")); !os.IsNotExist(err) {
					t.Fatal("unexpected output", err)
				}
			} else {
				raw, _ := os.ReadFile(filepath.Join(c.Root, "crop.png"))
				if string(raw) != "user" {
					t.Fatal("overwrote user file")
				}
			}
		})
	}
}
