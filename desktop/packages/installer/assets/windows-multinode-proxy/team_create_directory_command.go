package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

const teamDirectoryPrimitive = "windows-handle-relative-directory/v1"

type teamDirectoryIdentity struct {
	Volume string `json:"volume"`
	File   string `json:"file"`
}

type teamDirectoryCommand struct {
	Version      int                    `json:"version"`
	Action       string                 `json:"action"`
	Root         string                 `json:"root,omitempty"`
	Path         string                 `json:"path,omitempty"`
	WriteRoots   []string               `json:"write_roots,omitempty"`
	RootIdentity *teamDirectoryIdentity `json:"root_identity,omitempty"`
}

type teamDirectoryCreation struct {
	Path     string                 `json:"path"`
	Kind     string                 `json:"kind"`
	Created  bool                   `json:"created"`
	Identity *teamDirectoryIdentity `json:"identity,omitempty"`
}

// One fixed filesystem operation; no executable, arbitrary argv, credentials,
// implicit parent creation, or adoption of an existing target is accepted.
func runTeamCreateDirectoryCommand(input io.Reader, output io.Writer) error {
	raw, err := io.ReadAll(io.LimitReader(input, 65537))
	if err != nil || len(raw) > 65536 {
		return errors.New("team_directory_input_invalid")
	}
	var command teamDirectoryCommand
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&command) != nil || command.Version != 1 || decoder.Decode(new(interface{})) != io.EOF {
		return errors.New("team_directory_input_invalid")
	}
	result := map[string]interface{}{"version": 1, "primitive": teamDirectoryPrimitive}
	if command.Action == "probe" {
		if command.Root != "" || command.Path != "" || len(command.WriteRoots) != 0 || command.RootIdentity != nil {
			return errors.New("team_directory_input_invalid")
		}
		result["state"] = nativeTeamDirectoryCapability()
		result["broker"] = teamDirectoryBrokerPrimitive
	} else if command.Action == "create_directory" {
		creation, operationErr := nativeTeamCreateDirectory(command)
		result["creation"] = creation
		result["state"] = "completed"
		if operationErr != nil {
			result["state"] = "failed"
			if creation.Created {
				result["state"] = "unknown"
			}
			result["error_code"] = operationErr.Error()
		}
	} else {
		return errors.New("team_directory_input_invalid")
	}
	return json.NewEncoder(output).Encode(result)
}
