//go:build !windows

package main

import "errors"

func teamVisualPixelOpen(string, string, *teamDirectoryIdentity, int64) (*teamPixelLease, error) {
	return nil, &teamVerificationRootError{cause: errors.New("team_image_platform_unavailable")}
}
