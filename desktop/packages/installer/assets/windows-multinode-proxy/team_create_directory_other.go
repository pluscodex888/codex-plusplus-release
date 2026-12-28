//go:build !windows

package main

import "errors"

func nativeTeamDirectoryCapability() string { return "unavailable" }
func nativeTeamDirectoryBrokerCreate(command teamDirectoryCommand, _ func() error) (teamDirectoryCreation, error) {
	return nativeTeamCreateDirectory(command)
}
func nativeTeamCreateDirectory(command teamDirectoryCommand) (teamDirectoryCreation, error) {
	return teamDirectoryCreation{Path: command.Path, Kind: "directory"}, errors.New("team_directory_backend_unavailable")
}
