//go:build windows

package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/windows"
)

type teamRuntimeInstalledFont struct {
	Name      string `json:"name"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}
type teamRuntimeInstalledFontSet struct {
	Schema string                     `json:"schema"`
	Scope  string                     `json:"scope"`
	Files  []teamRuntimeInstalledFont `json:"files"`
}

var teamRuntimeFontName = regexp.MustCompile(`(?i)^[a-z0-9][a-z0-9_. -]{0,127}\.(ttf|ttc|otf)$`)

func parseTeamRuntimeInstalledFonts(raw []byte, digest string) (teamRuntimeInstalledFontSet, error) {
	var set teamRuntimeInstalledFontSet
	invalid := teamRuntimeUnavailableReason("font_inventory_invalid")
	if len(raw) > 1<<20 || !teamImageOperationKey(digest) || teamNativeDigest(raw) != digest || decodeTeamVerificationStrict(raw, &set) != nil ||
		set.Schema != "team-capture-font-set/v1" || set.Scope != "registered-windows-font-files" || len(set.Files) < 1 || len(set.Files) > 128 {
		return set, invalid
	}
	seen := map[string]bool{}
	var total int64
	for _, f := range set.Files {
		name := strings.ToLower(f.Name)
		if !teamRuntimeFontName.MatchString(f.Name) || strings.Contains(f.Name, "..") || seen[name] || !teamImageOperationKey(f.SHA256) || f.SizeBytes < 1 || f.SizeBytes > 32<<20 {
			return set, invalid
		}
		seen[name] = true
		total += f.SizeBytes
	}
	if total > 256<<20 {
		return set, invalid
	}
	return set, nil
}

// root is selected by GetWindowsDirectory in production, never by a tool or
// project argument. A separate root allows tests against owned synthetic files.
func pinTeamRuntimeFontSet(root string, set teamRuntimeInstalledFontSet) (pins []*os.File, err error) {
	if !teamDirectoryAbsolute(root) || filepath.Clean(root) != root {
		return nil, teamRuntimeUnavailableReason("font_directory_invalid")
	}
	defer func() {
		if err != nil {
			for _, p := range pins {
				err = errors.Join(err, p.Close())
			}
			pins = nil
		}
	}()
	for _, row := range set.Files {
		f, e := pinTeamRuntimeElectronFile(filepath.Join(root, row.Name), row.SHA256, row.SizeBytes)
		if e != nil {
			return pins, teamRuntimeUnavailableReason("registered_font_invalid")
		}
		pins = append(pins, f)
		info, e := f.Stat()
		if e != nil || info.Size() != row.SizeBytes {
			return pins, teamRuntimeUnavailableReason("registered_font_invalid")
		}
	}
	return pins, nil
}

func (s *teamRuntimeCaptureWorkerScope) loadFonts(base string) error {
	manifest, err := pinTeamRuntimeElectronFile(filepath.Join(base, "font-set.json"), s.manifest.FontSetSHA256, 1<<20)
	if err != nil {
		return teamRuntimeUnavailableReason("font_inventory_unreadable")
	}
	s.pins = append(s.pins, manifest)
	if _, err = manifest.Seek(0, io.SeekStart); err != nil {
		return teamRuntimeUnavailableReason("font_inventory_unreadable")
	}
	raw, err := io.ReadAll(io.LimitReader(manifest, (1<<20)+1))
	if err != nil {
		return teamRuntimeUnavailableReason("font_inventory_unreadable")
	}
	set, err := parseTeamRuntimeInstalledFonts(raw, s.manifest.FontSetSHA256)
	if err != nil {
		return err
	}
	windowsRoot, err := windows.GetWindowsDirectory()
	if err != nil {
		return teamRuntimeUnavailableReason("font_directory_unavailable")
	}
	pins, err := pinTeamRuntimeFontSet(filepath.Join(windowsRoot, "Fonts"), set)
	if err != nil {
		return err
	}
	s.pins = append(s.pins, pins...)
	return nil
}
