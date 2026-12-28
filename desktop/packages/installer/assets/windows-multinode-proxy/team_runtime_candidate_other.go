//go:build !windows

package main

import "errors"

func openRuntimeCandidateFile(string, string, *teamDirectoryIdentity, int64) (*teamPixelLease, string, error) {
	return nil, "", &teamVerificationRootError{cause: errors.New("team_runtime_candidate_platform_unavailable")}
}
