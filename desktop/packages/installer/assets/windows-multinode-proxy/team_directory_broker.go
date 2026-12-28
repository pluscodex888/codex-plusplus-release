package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"sync"
	"time"
)

const teamDirectoryBrokerPrimitive = "team-directory-broker/v1"

type teamDirectoryBrokerRequest struct {
	Version     int                  `json:"version"`
	OperationKey string               `json:"operation_key"`
	ExpiresAtMs int64                `json:"expires_at_ms"`
	Command     teamDirectoryCommand `json:"command"`
}

// The host keeps stdin open for the lifetime of this one operation. EOF means
// the owning host died or canceled. No PID polling, service, child process,
// arbitrary command or ambient model credential is involved.
func runTeamDirectoryBroker(input io.Reader, output io.Writer) error {
	return runTeamDirectoryBrokerWithStop(input, output, func() { os.Exit(78) })
}

func runTeamDirectoryBrokerWithStop(input io.Reader, output io.Writer, stop func()) error {
	var lifetime sync.Mutex
	finished := false
	stopIfActive := func() { lifetime.Lock(); defer lifetime.Unlock(); if !finished { stop() } }
	timer := time.AfterFunc(30*time.Second, stopIfActive)
	defer func() { lifetime.Lock(); finished = true; lifetime.Unlock(); timer.Stop() }()
	reader := bufio.NewReaderSize(input, 65537)
	var request teamDirectoryBrokerRequest
	if err := readTeamDirectoryBrokerFrame(reader, &request); err != nil || request.Version != 1 || request.Command.Version != 1 || request.Command.Action != "create_directory" || !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(request.OperationKey) || request.ExpiresAtMs <= time.Now().UnixMilli() {
		return errors.New("team_directory_broker_input_invalid")
	}
	result, operationErr := nativeTeamDirectoryBrokerCreate(request.Command, func() error {
		if time.Now().UnixMilli() >= request.ExpiresAtMs { return errors.New("team_directory_broker_expired") }
		if err := json.NewEncoder(output).Encode(map[string]interface{}{"version": 1, "primitive": teamDirectoryBrokerPrimitive, "phase": "ready", "operation_key": request.OperationKey}); err != nil { return err }
		var commit struct { Version int `json:"version"`; Action string `json:"action"`; OperationKey string `json:"operation_key"` }
		if err := readTeamDirectoryBrokerFrame(reader, &commit); err != nil || commit.Version != 1 || commit.Action != "commit" || commit.OperationKey != request.OperationKey { return errors.New("team_directory_broker_commit_invalid") }
		if time.Now().UnixMilli() >= request.ExpiresAtMs { return errors.New("team_directory_broker_expired") }
		// Receiving any extra bytes, EOF, or pipe failure after commit revokes
		// the one operation; the host must wait for real exit and record unknown.
		go func() { _, _ = reader.ReadByte(); stopIfActive() }()
		return nil
	})
	response := map[string]interface{}{"version": 1, "primitive": teamDirectoryPrimitive, "broker": teamDirectoryBrokerPrimitive, "operation_key": request.OperationKey, "creation": result, "state": "completed"}
	if operationErr != nil {
		response["state"] = "failed"
		if result.Created { response["state"] = "unknown" }
		response["error_code"] = operationErr.Error()
	}
	return json.NewEncoder(output).Encode(response)
}

func readTeamDirectoryBrokerFrame(reader *bufio.Reader, value interface{}) error {
	raw, err := reader.ReadSlice('\n')
	if err != nil || len(raw) > 65536 { return errors.New("team_directory_broker_frame_invalid") }
	decoder := json.NewDecoder(bytes.NewReader(raw)); decoder.DisallowUnknownFields()
	if decoder.Decode(value) != nil || decoder.Decode(new(interface{})) != io.EOF { return errors.New("team_directory_broker_frame_invalid") }
	return nil
}
