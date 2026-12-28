//go:build windows

package main

import "path/filepath"

func teamCompositionWriteScope(c teamCompositionCommand) error {
	if !teamDirectoryAbsolute(c.Root) || !teamDirectoryAbsolute(c.ProofDirectory) || teamDirectoryWithin(c.Root, c.ProofDirectory) {
		return errTeamComposition
	}
	target := filepath.Join(c.Root, filepath.FromSlash(pixelText(c.Binding, "output_path")))
	allowed := false
	for _, r := range c.WriteRoots {
		if !teamDirectoryAbsolute(r) || !teamDirectoryWithin(c.Root, r) {
			return errTeamComposition
		}
		allowed = allowed || teamDirectoryWithin(r, target)
	}
	if !allowed {
		return errTeamComposition
	}
	return nil
}
