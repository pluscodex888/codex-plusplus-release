package nativewss

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const releaseNativeLibrary = "libgptws_chromium_native.so"

// resolveNativeArtifact binds the helper to the executable's immutable release.
// Explicit environment pins are retained for isolated development probes. A
// partial override must fail instead of silently selecting a different helper.
func resolveNativeArtifact(path, hash string, executable func() (string, error)) (string, string, error) {
	if path != "" || hash != "" {
		if path == "" || hash == "" {
			return "", "", fmt.Errorf("%w: both native artifact environment pins are required", ErrUnavailable)
		}
		return path, hash, nil
	}
	exe, err := executable()
	if err != nil {
		return "", "", fmt.Errorf("%w: cannot locate executable", ErrUnavailable)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil || !filepath.IsAbs(exe) {
		return "", "", fmt.Errorf("%w: cannot resolve executable release", ErrUnavailable)
	}
	directory := filepath.Dir(exe)
	manifestPath := filepath.Join(directory, "release.json")
	stat, err := os.Lstat(manifestPath)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() > 1<<20 {
		return "", "", fmt.Errorf("%w: release manifest missing or invalid", ErrUnavailable)
	}
	stream, err := os.Open(manifestPath)
	if err != nil {
		return "", "", fmt.Errorf("%w: cannot read release manifest", ErrUnavailable)
	}
	defer stream.Close()
	var manifest struct {
		NativeWSS *struct {
			Schema  int    `json:"schema"`
			Library string `json:"library"`
			SHA256  string `json:"sha256"`
			Size    int64  `json:"size"`
		} `json:"native_wss"`
	}
	decoder := json.NewDecoder(io.LimitReader(stream, (1<<20)+1))
	if err = decoder.Decode(&manifest); err != nil {
		return "", "", fmt.Errorf("%w: invalid release manifest JSON", ErrUnavailable)
	}
	var extra any
	if err = decoder.Decode(&extra); err != io.EOF {
		return "", "", fmt.Errorf("%w: trailing release manifest data", ErrUnavailable)
	}
	native := manifest.NativeWSS
	if native == nil {
		return "", "", ErrUnavailable
	}
	digest, err := hex.DecodeString(native.SHA256)
	if native.Schema != 1 || native.Library != releaseNativeLibrary || native.Size <= 0 || err != nil || len(digest) != 32 {
		return "", "", fmt.Errorf("%w: invalid native release identity", ErrUnavailable)
	}
	path = filepath.Join(directory, releaseNativeLibrary)
	stat, err = os.Lstat(path)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() != native.Size {
		return "", "", fmt.Errorf("%w: native release file missing or size mismatch", ErrUnavailable)
	}
	// ProbeLibrary verifies the whole file's SHA before loading it.
	return path, native.SHA256, nil
}
