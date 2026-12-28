package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"time"
)

const teamImageFileLimit = 64 << 20
const teamImageFilePrimitive = "windows-team-image-txf/v1"

type teamImageFileCommand struct {
	Version        int                    `json:"version"`
	Action         string                 `json:"action"`
	Root           string                 `json:"root"`
	Path           string                 `json:"path"`
	RootIdentity   *teamDirectoryIdentity `json:"root_identity"`
	WriteRoots     []string               `json:"write_roots"`
	ProofDirectory string                 `json:"proof_directory"`
	ArtifactID     string                 `json:"artifact_id"`
	CommitID       string                 `json:"commit_id"`
	SHA256         string                 `json:"sha256"`
	SizeBytes      int64                  `json:"size_bytes"`
	MimeType       string                 `json:"mime_type"`
	BytesBase64    string                 `json:"bytes_base64,omitempty"`
	ExpiresAtMS    int64                  `json:"expires_at_ms"`
}
type teamImageFileFact struct {
	ArtifactID string `json:"artifactId"`
	CommitID   string `json:"commitId"`
	Path       string `json:"path"`
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"sizeBytes"`
	MimeType   string `json:"mimeType"`
}

func runTeamImageArtifactCommand(input io.Reader, output io.Writer) error {
	reader := bufio.NewReaderSize(input, 65536)
	raw, err := readTeamImageLine(reader, teamImageFileLimit*4/3+65536)
	if err != nil {
		return err
	}
	var command teamImageFileCommand
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&command) != nil || decoder.Decode(new(interface{})) != io.EOF || command.Version != 1 {
		return errors.New("team_image_input_invalid")
	}
	encoder := json.NewEncoder(output)
	if command.Action == "probe" {
		return encoder.Encode(map[string]interface{}{"version": 1, "primitive": teamImageFilePrimitive, "state": nativeTeamImageFileCapability()})
	}
	if command.Action != "commit" && command.Action != "verify" || command.ExpiresAtMS <= time.Now().UnixMilli() {
		return errors.New("team_image_input_invalid")
	}
	var body []byte
	if command.Action == "commit" {
		body, err = base64.StdEncoding.Strict().DecodeString(command.BytesBase64)
		if err != nil || len(body) == 0 || len(body) > teamImageFileLimit || int64(len(body)) != command.SizeBytes {
			return errors.New("team_image_bytes_invalid")
		}
	} else if command.BytesBase64 != "" {
		return errors.New("team_image_input_invalid")
	}
	ready := func() error {
		if err := encoder.Encode(map[string]interface{}{"version": 1, "primitive": teamImageFilePrimitive, "phase": "ready", "commit_id": command.CommitID}); err != nil {
			return err
		}
		line, err := readTeamImageLine(reader, 4096)
		if err != nil {
			return err
		}
		var ack struct {
			Version  int    `json:"version"`
			Action   string `json:"action"`
			CommitID string `json:"commit_id"`
		}
		d := json.NewDecoder(bytes.NewReader(line))
		d.DisallowUnknownFields()
		if d.Decode(&ack) != nil || d.Decode(new(interface{})) != io.EOF || ack.Version != 1 || ack.Action != "commit" || ack.CommitID != command.CommitID || command.ExpiresAtMS <= time.Now().UnixMilli() {
			return errors.New("team_image_authority_expired")
		}
		return nil
	}
	fact, err := nativeTeamImageFile(command, body, ready)
	if err != nil {
		return encoder.Encode(map[string]interface{}{"version": 1, "primitive": teamImageFilePrimitive, "state": "unknown", "error_code": err.Error(), "commit_id": command.CommitID})
	}
	return encoder.Encode(map[string]interface{}{"version": 1, "primitive": teamImageFilePrimitive, "state": "committed", "commit_id": command.CommitID, "fact": fact})
}
func readTeamImageLine(reader *bufio.Reader, limit int) ([]byte, error) {
	var raw []byte
	for {
		part, more, err := reader.ReadLine()
		if err != nil {
			return nil, err
		}
		if len(raw)+len(part) > limit {
			return nil, errors.New("team_image_input_too_large")
		}
		raw = append(raw, part...)
		if !more {
			return raw, nil
		}
	}
}
