package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"
	"unicode/utf8"
)

const teamFixedWritePrimitive = "windows-team-fixed-write/v1"
const teamFixedWriteLimit = 1 << 20

type teamFixedWriteCommand struct {
	Version        int                    `json:"version"`
	Action         string                 `json:"action"`
	OperationKey   string                 `json:"operation_key"`
	Root           string                 `json:"root"`
	RootIdentity   *teamDirectoryIdentity `json:"root_identity"`
	WriteRoots     []string               `json:"write_roots"`
	ProofDirectory string                 `json:"proof_directory"`
	ExpiresAtMS    int64                  `json:"expires_at_ms"`
	Arguments      struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	} `json:"arguments"`
}
type teamFixedWriteArtifact struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
	State  string `json:"state"`
}
type teamFixedWriteContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}
type teamFixedWriteResult struct {
	Success      bool                     `json:"success"`
	ExitCode     int                      `json:"exit_code"`
	ContentItems []teamFixedWriteContent  `json:"contentItems"`
	Artifacts    []teamFixedWriteArtifact `json:"artifacts"`
}

func teamFixedWriteResultFor(c teamFixedWriteCommand) teamFixedWriteResult {
	digest := teamNativeDigest([]byte(c.Arguments.Content))
	text, _ := json.Marshal(struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
		Bytes  int    `json:"bytes"`
	}{c.Arguments.Path, digest, len(c.Arguments.Content)})
	return teamFixedWriteResult{true, 0, []teamFixedWriteContent{{"inputText", string(text)}}, []teamFixedWriteArtifact{{c.Arguments.Path, digest, "completed"}}}
}

// The host supplies an already admitted fixed operation, never shell/script code.
// It rechecks its grant/owner/budget at ready. Native checks the same deadline at
// the final TxF commit. Lost completion remains unknown to the operation journal.
func runTeamFixedWrite(input io.Reader, output io.Writer) error {
	reader := bufio.NewReader(input)
	raw, err := readTeamImageLine(reader, 6*teamFixedWriteLimit+65536)
	if err != nil {
		return err
	}
	var c teamFixedWriteCommand
	if !teamFixedWriteUnicode(raw) || decodeTeamVerificationStrict(raw, &c) != nil || c.Version != 1 {
		return errors.New("team_fixed_write_input_invalid")
	}
	encoder := json.NewEncoder(output)
	if c.Action == "probe" {
		if !teamFixedWriteKeys(raw, "version", "action") {
			return errors.New("team_fixed_write_input_invalid")
		}
		state := "unavailable"
		if nativeTeamFixedWriteProbe() == nil {
			state = "available"
		}
		// This worker also validates/transports the two fixed Begin actions.
		// The Host must separately implement their durable execution consumer
		// before advertising visual_operation_begin to the server.
		return encoder.Encode(map[string]any{"version": 1, "primitive": teamFixedWritePrimitive, "state": state, "visual_operation_begin": true})
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	if !teamFixedWriteKeys(raw, "version", "action", "operation_key", "root", "root_identity", "write_roots", "proof_directory", "expires_at_ms", "arguments") || !teamFixedWriteKeys(fields["arguments"], "path", "content") || !teamFixedWriteKeys(fields["root_identity"], "volume", "file") || c.Action != "write_file" || !teamImageOperationKey(c.OperationKey) || !utf8.ValidString(c.Arguments.Content) || len(c.Arguments.Content) > teamFixedWriteLimit || c.ExpiresAtMS <= time.Now().UnixMilli() {
		return errors.New("team_fixed_write_input_invalid")
	}
	guard := func() error {
		if c.ExpiresAtMS <= time.Now().UnixMilli() {
			return errors.New("team_fixed_write_authority_expired")
		}
		return nil
	}
	ready := func() error {
		if err := guard(); err != nil {
			return err
		}
		if err := encoder.Encode(map[string]any{"version": 1, "primitive": teamFixedWritePrimitive, "operation_key": c.OperationKey, "phase": "ready", "result": teamFixedWriteResultFor(c)}); err != nil {
			return err
		}
		raw, err := readTeamImageLine(reader, 4096)
		if err != nil {
			return err
		}
		var ack struct {
			Version int    `json:"version"`
			Action  string `json:"action"`
			Key     string `json:"operation_key"`
		}
		if decodeTeamVerificationStrict(raw, &ack) != nil || !teamFixedWriteKeys(raw, "version", "action", "operation_key") || ack.Version != 1 || ack.Action != "commit" || ack.Key != c.OperationKey {
			return errors.New("team_fixed_write_commit_invalid")
		}
		return guard()
	}
	result, err := nativeTeamFixedWrite(c, ready, guard)
	if err != nil {
		return encoder.Encode(map[string]any{"version": 1, "primitive": teamFixedWritePrimitive, "operation_key": c.OperationKey, "state": "unknown", "error_code": "team_fixed_write_unconfirmed"})
	}
	return encoder.Encode(map[string]any{"version": 1, "primitive": teamFixedWritePrimitive, "operation_key": c.OperationKey, "state": "completed", "result": result})
}

func teamFixedWriteKeys(raw []byte, keys ...string) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || len(m) != len(keys) {
		return false
	}
	for _, k := range keys {
		if len(m[k]) == 0 || bytes.Equal(bytes.TrimSpace(m[k]), []byte("null")) {
			return false
		}
	}
	return true
}
