package egress

import (
	"os"
	"path/filepath"
	"runtime"
)

// ReleaseCronetLibrary uses the executable's immutable release, never the
// current working directory. LoadCronetCandidate verifies the pinned SHA.
func ReleaseCronetLibrary() string {
	executable, err := os.Executable()
	if err != nil {
		return ""
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return ""
	}
	name := "libcronet.so"
	if runtime.GOOS == "windows" {
		name = "libcronet.dll"
	}
	return filepath.Join(filepath.Dir(executable), name)
}
