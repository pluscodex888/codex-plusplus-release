//go:build !windows

package main

import "errors"

var errTeamNativeCASUnavailable = errors.New("team_native_cas_unavailable")

type teamHandoffCASRequest struct {
	Path, ProofDirectory, CommitID, ExpectedRaw, CandidateRaw string
	ExpectedAbsent                                            bool
}

func nativeTeamHandoffCAS(teamHandoffCASRequest) (string, error) {
	return "unknown", errTeamNativeCASUnavailable
}
func inspectNativeTeamHandoffCommit(string, string, string) string { return "unknown" }
