package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
)

type teamHandoffCommand struct {
	Version         int    `json:"version"`
	Action          string `json:"action"`
	Path            string `json:"path"`
	ProofDirectory  string `json:"proof_directory"`
	CommitID        string `json:"commit_id"`
	ExpectedBase64  string `json:"expected_base64,omitempty"`
	CandidateBase64 string `json:"candidate_base64,omitempty"`
	ExpectedAbsent  bool   `json:"expected_absent,omitempty"`
}

// A private, one-shot stdin interface. No HTTP listener, credential material,
// executable path, shell command or environment setting is accepted as input.
func runTeamHandoffCommand(input io.Reader, output io.Writer) error {
	const limit = (2*bridgeTeamControlBodyLimit+2)*4/3 + 65536
	raw, err := io.ReadAll(io.LimitReader(input, limit+1))
	if err != nil {
		return err
	}
	if len(raw) > limit {
		return errors.New("team_handoff_input_too_large")
	}
	var command teamHandoffCommand
	if err = json.Unmarshal(raw, &command); err != nil || command.Version != 1 {
		return errors.New("team_handoff_input_invalid")
	}
	state := "unknown"
	var operationErr error
	switch command.Action {
	case "inspect":
		if command.ExpectedBase64 != "" || command.CandidateBase64 != "" || command.ExpectedAbsent {
			return errors.New("team_handoff_input_invalid")
		}
		state = inspectNativeTeamHandoffCommit(command.Path, command.ProofDirectory, command.CommitID)
	case "compare_and_replace":
		expected, decodeErr := base64.StdEncoding.Strict().DecodeString(command.ExpectedBase64)
		if decodeErr != nil {
			return decodeErr
		}
		candidate, decodeErr := base64.StdEncoding.Strict().DecodeString(command.CandidateBase64)
		if decodeErr != nil {
			return decodeErr
		}
		state, operationErr = nativeTeamHandoffCAS(teamHandoffCASRequest{Path: command.Path, ProofDirectory: command.ProofDirectory, CommitID: command.CommitID, ExpectedRaw: string(expected), CandidateRaw: string(candidate), ExpectedAbsent: command.ExpectedAbsent})
	default:
		return errors.New("team_handoff_action_invalid")
	}
	result := map[string]interface{}{"version": 1, "state": state, "primitive": "windows-txf/v1"}
	if operationErr != nil {
		result["error_code"] = "team_file_cas_failed"
		if errors.Is(operationErr, errTeamNativeCASUnavailable) {
			result["error_code"] = "team_file_cas_unavailable"
		}
	}
	return json.NewEncoder(output).Encode(result)
}
