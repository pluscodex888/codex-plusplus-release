// Package nativeasset reads the browser version out of a shipped native
// browser-network asset (Cronet or the gptws Chromium helper).
//
// Why this exists: a Go-side constant such as "the Cronet asset is Chromium X"
// is an unverifiable claim. It is correct only as long as every later asset
// swap remembers to edit it, and a stale claim is exactly the kind of invisible
// identity drift that must not ship. This package turns such a claim into
// something a test can compare against the real binary:
//
//	asset still on 143 -> both consumers still declare 143, gate passes
//	asset moved to 150, declaration not moved -> gate fails with the real value
//
// It deliberately does not load or execute the asset; it only scans the file
// for the embedded browser version, so it is safe in any test process.
package nativeasset

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"regexp"
)

// ErrVersionNotFound means the file was readable but carried no embedded
// Chromium version, so no truthful version claim can be made about it.
var ErrVersionNotFound = errors.New("nativeasset: no embedded Chromium version")

// maxScan bounds how much of an asset is read. Every Chromium-embedded version
// literal lives in read-only string data near the start of the mapped image, so
// a bounded prefix keeps the scan cheap.
const maxScan = 8 << 20

// versionLiteral matches a four-component Chromium version, for example
// 150.0.7871.63. Both shipped assets carry at least one such literal, and
// libcronet additionally exposes it through the Cronet_Engine_GetVersionString
// entry point.
var versionLiteral = regexp.MustCompile(`\b1[0-9]{2}\.0\.[0-9]{4}\.[0-9]+\b`)

// EmbeddedChromiumVersion returns the first Chromium version literal embedded
// in the asset at path.
//
// The shipped assets are whole file (size) and content (SHA-256) verified
// before they are ever loaded, so the first literal is deterministic for a
// given asset. It is not proof that the version is semantically "the" version;
// it is proof of what the artifact itself declares, which is what a Go-side
// declaration must agree with.
func EmbeddedChromiumVersion(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !stat.Mode().IsRegular() || stat.Size() <= 0 {
		return "", fmt.Errorf("%w: %s is not a non-empty regular file", ErrVersionNotFound, path)
	}
	limit := stat.Size()
	if limit > maxScan {
		limit = maxScan
	}
	buf := make([]byte, limit)
	read, err := file.Read(buf)
	if err != nil {
		return "", err
	}
	match := versionLiteral.Find(bytes.TrimRight(buf[:read], "\x00"))
	if match == nil {
		return "", fmt.Errorf("%w: %s", ErrVersionNotFound, path)
	}
	return string(match), nil
}
