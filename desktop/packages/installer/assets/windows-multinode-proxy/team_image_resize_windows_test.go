//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTeamImageResizeNativeCommitAndRetry(t *testing.T) {
	c, raw := imageOperationFixture(t)
	c.Action = "resize_image"
	c.Arguments.Rect = nil
	c.Arguments.Resize = &teamImageResize{14, 10, "bilinear"}
	c.Arguments.OutputPath = "resource@2x.png"
	before := append([]byte(nil), raw...)
	reply, err := runImageOperationFixture(c, true)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(reply), []byte{'\n'})
	if len(lines) != 2 {
		t.Fatal("expected prepare and completed", string(reply))
	}
	var ready, done struct {
		Phase string                 `json:"phase"`
		State string                 `json:"state"`
		Fact  teamImageOperationFact `json:"fact"`
	}
	if json.Unmarshal(lines[0], &ready) != nil || json.Unmarshal(lines[1], &done) != nil || ready.Phase != "ready" || done.State != "completed" {
		t.Fatal(string(reply))
	}
	a, _ := json.Marshal(ready.Fact)
	b, _ := json.Marshal(done.Fact)
	if !bytes.Equal(a, b) {
		t.Fatal("commit facts changed")
	}
	path := filepath.Join(c.Root, c.Arguments.OutputPath)
	actual, err := os.ReadFile(path)
	if err != nil || done.Fact.Output == nil || done.Fact.Output.SHA != teamNativeDigest(actual) || done.Fact.Output.SourceSHA != teamNativeDigest(before) {
		t.Fatal("actual file/provenance", err)
	}
	_, _, want, err := prepareTeamImageOperation(c, raw)
	if err != nil || !bytes.Equal(actual, want) {
		t.Fatal("actual export", err)
	}
	info, _ := os.Stat(path)
	reply, err = runImageOperationFixture(c, true)
	after, _ := os.Stat(path)
	if err != nil || !bytes.Contains(reply, []byte(`"state":"completed"`)) || !os.SameFile(info, after) {
		t.Fatal("retry replaced output", err, string(reply))
	}
	original, err := os.ReadFile(filepath.Join(c.Root, "source.png"))
	if err != nil || !bytes.Equal(original, before) {
		t.Fatal("source changed", err)
	}
}

func TestTeamImageResizeNativeWriteDenials(t *testing.T) {
	for _, name := range []string{"no acknowledgement", "existing file", "outside grant", "expired", "wrong source"} {
		t.Run(name, func(t *testing.T) {
			c, _ := imageOperationFixture(t)
			c.Action = "resize_image"
			c.Arguments.Rect = nil
			c.Arguments.Resize = &teamImageResize{14, 10, "nearest"}
			c.Arguments.OutputPath = "asset.png"
			ack := true
			switch name {
			case "no acknowledgement":
				ack = false
			case "existing file":
				if err := os.WriteFile(filepath.Join(c.Root, "asset.png"), []byte("user data"), 0600); err != nil {
					t.Fatal(err)
				}
			case "outside grant":
				c.WriteRoots = []string{filepath.Join(c.Root, "other")}
			case "expired":
				c.ExpiresAtMS = time.Now().Add(-time.Minute).UnixMilli()
			case "wrong source":
				c.Arguments.SourceSHA = strings.Repeat("0", 64)
			}
			reply, err := runImageOperationFixture(c, ack)
			if err == nil && bytes.Contains(reply, []byte(`"state":"completed"`)) {
				t.Fatal("denial completed")
			}
			data, readErr := os.ReadFile(filepath.Join(c.Root, "asset.png"))
			if name == "existing file" {
				if readErr != nil || string(data) != "user data" {
					t.Fatal("overwritten", readErr)
				}
			} else if !os.IsNotExist(readErr) {
				t.Fatal("uncommitted output exists", readErr)
			}
		})
	}
}
