//go:build !linux

package runtimedrain

import (
	"errors"
	"os"
)

func tryLock(*os.File, bool) (bool, error) {
	return false, errors.New("runtime drain requires Linux flock")
}
func Default() (*Gate, error) { return nil, nil }
