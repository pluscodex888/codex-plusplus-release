//go:build !windows

package main

func nativeTeamFixedWriteProbe() error { return errTeamNativeCASUnavailable }
func nativeTeamFixedWrite(teamFixedWriteCommand, func() error, func() error) (teamFixedWriteResult, error) {
	return teamFixedWriteResult{}, errTeamNativeCASUnavailable
}
