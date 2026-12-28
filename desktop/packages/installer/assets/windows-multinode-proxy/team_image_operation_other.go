//go:build !windows

package main

import "errors"

func nativeTeamImageSource(teamImageOperationCommand, func([]byte) error) error {
	return errors.New("team_image_platform_unavailable")
}
