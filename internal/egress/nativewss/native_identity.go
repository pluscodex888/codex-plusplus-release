package nativewss

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/nativeasset"
)

// ErrIdentityMismatch means the verified helper artifact does not actually
// declare the Chromium version this package claims on the wire. Sending that
// claim anyway would advertise a browser generation the loaded TLS stack cannot
// produce, so the dialer refuses to start instead.
var ErrIdentityMismatch = errors.New("nativewss: helper identity mismatch")

// NativeProfile is the transport identity the native helper presents: the
// engine profile selector and the matching request User-Agent. Both are derived
// from one verified version so they cannot drift apart from each other.
type NativeProfile struct {
	ID        string
	UserAgent string
}

// deriveNativeProfile builds the identity for a declared Chromium version.
func deriveNativeProfile(version string) NativeProfile {
	major := version
	for index, char := range version {
		if char == '.' {
			major = version[:index]
			break
		}
	}
	return NativeProfile{
		ID: "chromium-third-party-v" + major,
		// This is the pre-existing Codex CLI fallback used by the ordinary
		// executor.  The native WSS extension must not invent an
		// AnswerClient identity of its own.
		UserAgent: NativeCodexCLIFallbackUserAgent,
	}
}

// ResolveNativeProfile verifies the pinned helper and returns the identity that
// matches the artifact on disk.
//
// The declared version is not trusted on its own: EmbeddedChromiumVersion reads
// what the helper actually carries. When the two disagree the caller must not
// continue, because every later request would otherwise assert a version the
// artifact does not implement.
func ResolveNativeProfile(path, expectedSHA string) (NativeProfile, error) {
	if path == "" {
		return NativeProfile{}, fmt.Errorf("%w: helper path required", ErrUnavailable)
	}
	stat, err := os.Lstat(path)
	if err != nil || !stat.Mode().IsRegular() {
		return NativeProfile{}, fmt.Errorf("%w: helper is not a regular file", ErrUnavailable)
	}
	embedded, err := nativeasset.EmbeddedChromiumVersion(path)
	if err != nil {
		return NativeProfile{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if embedded != NativeChromiumVersion {
		return NativeProfile{}, fmt.Errorf("%w: pinned version %s but %s declares %s (sha %s)",
			ErrIdentityMismatch, NativeChromiumVersion, filepath.Base(path), embedded, expectedSHA)
	}
	return deriveNativeProfile(embedded), nil
}
