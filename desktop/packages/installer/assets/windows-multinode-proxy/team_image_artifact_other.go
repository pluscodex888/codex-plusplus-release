//go:build !windows

package main

import "errors"

func nativeTeamImageFileCapability() string { return "unavailable" }
func nativeTeamImageFile(teamImageFileCommand, []byte, func() error) (teamImageFileFact, error) {
	return teamImageFileFact{}, errors.New("team_image_platform_unavailable")
}
func nativeTeamImageFileWithCommitGuard(teamImageFileCommand, []byte, func() error, func() error) (teamImageFileFact, error) {
	return teamImageFileFact{}, errors.New("team_image_platform_unavailable")
}
