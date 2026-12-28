//go:build !windows

package main

import "errors"

func teamVerificationReadFile(string, string, *teamDirectoryIdentity, int64) ([]byte, []byte, error) {
	return nil, nil, errors.New("team_image_platform_unavailable")
}
