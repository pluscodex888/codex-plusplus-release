//go:build windows

package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var teamImageTestPNG = append([]byte{137, 80, 78, 71, 13, 10, 26, 10}, bytes.Repeat([]byte{1, 2, 3, 4}, 600000)...)

func imageFileFixture(t *testing.T) teamImageFileCommand {
	c := teamDirectoryFixture(t)
	return teamImageFileCommand{Version: 1, Action: "commit", Root: c.Root, RootIdentity: c.RootIdentity, Path: "image.png", WriteRoots: c.WriteRoots,
		ProofDirectory: t.TempDir(), ArtifactID: strings.Repeat("a", 32), CommitID: "image-" + strings.Repeat("a", 32), SHA256: teamNativeDigest(teamImageTestPNG),
		SizeBytes: int64(len(teamImageTestPNG)), MimeType: "image/png", BytesBase64: base64.StdEncoding.EncodeToString(teamImageTestPNG), ExpiresAtMS: time.Now().Add(time.Minute).UnixMilli()}
}
func TestTeamImageArtifactFullBytesAndProofRecovery(t *testing.T) {
	c := imageFileFixture(t)
	ready := 0
	fact, err := nativeTeamImageFile(c, teamImageTestPNG, func() error { ready++; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if fact.SizeBytes <= 2<<20 || fact.SHA256 != c.SHA256 || ready != 1 {
		t.Fatal(fact, ready)
	}
	actual, err := os.ReadFile(filepath.Join(c.Root, c.Path))
	if err != nil || !bytes.Equal(actual, teamImageTestPNG) {
		t.Fatal(err)
	}
	fact, err = nativeTeamImageFile(c, teamImageTestPNG, func() error { ready++; return nil })
	if err != nil || fact.SHA256 != c.SHA256 || ready != 2 {
		t.Fatal(fact, err)
	}
	c.Action = "verify"
	c.BytesBase64 = ""
	if _, err = nativeTeamImageFile(c, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(c.Root, c.Path), []byte("external change"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = nativeTeamImageFile(c, nil, nil); err == nil {
		t.Fatal("changed file accepted")
	}
}
func TestTeamImageArtifactNoAdoptionAndAuthorityAbort(t *testing.T) {
	t.Run("existing no proof", func(t *testing.T) {
		c := imageFileFixture(t)
		if err := os.WriteFile(filepath.Join(c.Root, c.Path), teamImageTestPNG, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := nativeTeamImageFile(c, teamImageTestPNG, func() error { return nil }); err == nil {
			t.Fatal("adopted unrelated existing file")
		}
	})
	t.Run("abort before commit", func(t *testing.T) {
		c := imageFileFixture(t)
		if _, err := nativeTeamImageFile(c, teamImageTestPNG, func() error { return errors.New("owner changed") }); err == nil {
			t.Fatal("accepted canceled authority")
		}
		if _, err := os.Stat(filepath.Join(c.Root, c.Path)); !os.IsNotExist(err) {
			t.Fatal("file mutated", err)
		}
	})
	t.Run("pinned parent", func(t *testing.T) {
		c := imageFileFixture(t)
		if err := os.Mkdir(filepath.Join(c.Root, "assets"), 0700); err != nil {
			t.Fatal(err)
		}
		c.Path = "assets/image.png"
		_, err := nativeTeamImageFile(c, teamImageTestPNG, func() error {
			if err := os.Rename(filepath.Join(c.Root, "assets"), filepath.Join(c.Root, "moved")); err == nil {
				t.Fatal("parent rename escaped pinned handle")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
	t.Run("wrong scope", func(t *testing.T) {
		c := imageFileFixture(t)
		c.RootIdentity.File = "1"
		if _, err := nativeTeamImageFile(c, teamImageTestPNG, func() error { return nil }); err == nil {
			t.Fatal("wrong root identity accepted")
		}
	})
	t.Run("outside path", func(t *testing.T) {
		c := imageFileFixture(t)
		c.Path = "../outside.png"
		if _, err := nativeTeamImageFile(c, teamImageTestPNG, func() error { return nil }); err == nil {
			t.Fatal("outside path accepted")
		}
	})
	t.Run("mime", func(t *testing.T) {
		c := imageFileFixture(t)
		c.MimeType = "image/jpeg"
		if _, err := nativeTeamImageFile(c, teamImageTestPNG, func() error { return nil }); err == nil {
			t.Fatal("wrong MIME accepted")
		}
	})
}
func TestTeamImageArtifactProcessCommand(t *testing.T) {
	if os.Getenv("TEAM_IMAGE_ARTIFACT_TEST_CHILD") == "1" {
		if err := runTeamImageArtifactCommand(os.Stdin, os.Stdout); err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
	c := imageFileFixture(t)
	child := exec.Command(os.Args[0], "-test.run=^TestTeamImageArtifactProcessCommand$")
	child.Env = append(os.Environ(), "TEAM_IMAGE_ARTIFACT_TEST_CHILD=1")
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	child.Stderr = &stderr
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill() })
	writer := json.NewEncoder(stdin)
	if err = writer.Encode(c); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(stdout)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatal(err, stderr.String())
	}
	var ready map[string]interface{}
	if json.Unmarshal(line, &ready) != nil || ready["phase"] != "ready" {
		t.Fatal(string(line))
	}
	if err = writer.Encode(map[string]interface{}{"version": 1, "action": "commit", "commit_id": c.CommitID}); err != nil {
		t.Fatal(err)
	}
	line, err = reader.ReadBytes('\n')
	if err != nil {
		t.Fatal(err, stderr.String())
	}
	var result map[string]interface{}
	if json.Unmarshal(line, &result) != nil || result["state"] != "committed" {
		t.Fatal(string(line))
	}
	stdin.Close()
	if err = child.Wait(); err != nil {
		t.Fatal(err, stderr.String())
	}
}
