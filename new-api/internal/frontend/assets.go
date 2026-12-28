// Package frontend loads immutable assets paired with a runtime release.
package frontend

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

type Theme struct {
	FS    fs.FS
	Index []byte
}

type Assets struct {
	Default Theme
	Classic Theme
}

// Load keeps the existing router/theme behavior while removing dist from the
// executable. The deploy entry verifies manifests; startup only reads indexes.
func Load(directory string) (Assets, error) {
	var assets Assets
	for name, theme := range map[string]*Theme{"default": &assets.Default, "classic": &assets.Classic} {
		theme.FS = os.DirFS(filepath.Join(directory, name))
		index, err := fs.ReadFile(theme.FS, "index.html")
		if err != nil || len(index) == 0 {
			return Assets{}, fmt.Errorf("frontend %s index missing or empty in %s: %v", name, directory, err)
		}
		theme.Index = index
	}
	return assets, nil
}
