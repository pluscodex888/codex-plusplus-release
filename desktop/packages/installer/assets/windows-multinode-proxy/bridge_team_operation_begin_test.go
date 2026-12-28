//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

type operationControlGolden struct {
	Action      string `json:"action"`
	RunID       string `json:"run_id"`
	CandidateID string `json:"candidate_id"`
	Body        string `json:"body"`
	PayloadHex  string `json:"payload_hex"`
}

func operationControlGoldens(t *testing.T) []operationControlGolden {
	t.Helper()
	raw, err := os.ReadFile("testdata/operation-begin-team-control.json")
	if err != nil {
		t.Fatal(err)
	}
	var values []operationControlGolden
	if err = json.Unmarshal(raw, &values); err != nil || len(values) != 2 {
		t.Fatal("actual TS encoder fixtures invalid", err)
	}
	if values[0].Action != "operation_begin" || values[1].Action != "operation_start_read" {
		t.Fatal("unexpected actions")
	}
	return values
}

func operationControlPayload(action, run, operation string, body []byte, after uint64) []byte {
	p := appendProtoString(appendProtoVarint(nil, 1, 1), 2, action)
	if run != "" {
		p = appendProtoString(p, 4, run)
	}
	if operation != "" {
		p = appendProtoString(p, 5, operation)
	}
	if body != nil {
		p = appendProtoBytes(p, 6, body)
	}
	return appendProtoVarint(p, 7, after)
}

func TestTeamControlOperationBeginActualTypeScriptWire(t *testing.T) {
	for _, tc := range operationControlGoldens(t) {
		t.Run(tc.Action, func(t *testing.T) {
			p, err := hex.DecodeString(tc.PayloadHex)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := decodeBridgeTeamControl(p); err != nil || got != tc.Action {
				t.Fatal(got, err)
			}
			var body []byte
			var run, operation string
			if err := consumeProtoFields(p, func(n protowire.Number, _ protowire.Type, value []byte, _ uint64) {
				if n == 4 {
					run = string(value)
				}
				if n == 5 {
					operation = string(value)
				}
				if n == 6 {
					body = value
				}
			}); err != nil {
				t.Fatal(err)
			}
			if run != tc.RunID || operation != tc.CandidateID || !bytes.Equal(body, []byte(tc.Body)) {
				t.Fatal("TS raw selectors/body changed")
			}
		})
	}
}

func TestTeamControlOperationBeginSelectorsAndBudgets(t *testing.T) {
	for _, tc := range operationControlGoldens(t) {
		t.Run(tc.Action, func(t *testing.T) {
			var body []byte
			if tc.Body != "" {
				body = []byte(tc.Body)
			}
			payload := operationControlPayload(tc.Action, tc.RunID, tc.CandidateID, body, 0)
			for _, field := range []protowire.Number{3, 8, 9, 10, 11, 12} {
				if _, err := decodeBridgeTeamControl(appendProtoString(bytes.Clone(payload), field, teamTestID)); err == nil {
					t.Fatal("extra field accepted", field)
				}
			}
			for _, field := range []protowire.Number{1, 4, 7} {
				if _, err := decodeBridgeTeamControl(appendProtoVarint(bytes.Clone(payload), field, 1)); err == nil {
					t.Fatal("duplicate/wrong wire field accepted", field)
				}
			}
			for _, run := range []string{"", strings.Repeat("A", 32), teamTestID + "\n", "../run?x=1"} {
				if _, err := decodeBridgeTeamControl(operationControlPayload(tc.Action, run, tc.CandidateID, body, 0)); err == nil {
					t.Fatal("invalid run accepted")
				}
			}
			if _, err := decodeBridgeTeamControl(operationControlPayload(tc.Action, tc.RunID, tc.CandidateID, body, 1)); err == nil {
				t.Fatal("cursor accepted")
			}
			if tc.Action == "operation_begin" {
				for _, size := range []int{1, bridgeTeamControlBodyLimit} {
					if _, err := decodeBridgeTeamControl(operationControlPayload(tc.Action, tc.RunID, "", make([]byte, size), 0)); err != nil {
						t.Fatal(size, err)
					}
				}
				for _, size := range []int{0, bridgeTeamControlBodyLimit + 1} {
					if _, err := decodeBridgeTeamControl(operationControlPayload(tc.Action, tc.RunID, "", make([]byte, size), 0)); err == nil {
						t.Fatal("invalid body accepted", size)
					}
				}
				if _, err := decodeBridgeTeamControl(operationControlPayload(tc.Action, tc.RunID, teamTestID, body, 0)); err == nil {
					t.Fatal("begin operation selector accepted")
				}
			} else {
				for _, operation := range []string{"", "original:key", teamTestID + "\n", strings.Repeat("A", 32), "../op?x=1"} {
					if _, err := decodeBridgeTeamControl(operationControlPayload(tc.Action, tc.RunID, operation, nil, 0)); err == nil {
						t.Fatal("invalid operation accepted")
					}
				}
				if _, err := decodeBridgeTeamControl(operationControlPayload(tc.Action, tc.RunID, tc.CandidateID, []byte(" "), 0)); err == nil {
					t.Fatal("GET body accepted")
				}
			}
		})
	}
}

func TestTeamControlOperationBeginEncrypted82PreservesFactsAndConflicts(t *testing.T) {
	golden := operationControlGoldens(t)
	fixtureRaw, err := os.ReadFile("testdata/visual-operation-begin-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture map[string]json.RawMessage
	if err = json.Unmarshal(fixtureRaw, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		wire   operationControlGolden
		status int
		body   []byte
	}{
		{"begin", golden[0], 200, fixture["first_response"]},
		{"conflict", golden[0], 409, []byte("{\n\"success\":false,\"error\":{\"code\":\"team_operation_already_begun\"}}\n")},
		{"read_started", golden[1], 200, fixture["read_started_response"]},
		{"read_not_started", golden[1], 200, fixture["read_not_started_response"]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, peer := teamWorkerFixture(t)
			if err := peer.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			payload, err := hex.DecodeString(tc.wire.PayloadHex)
			if err != nil {
				t.Fatal(err)
			}
			observed := make(chan error, 1)
			go func() {
				raw, err := readTeamWorkerTestFrame(bufio.NewReader(peer))
				if err != nil {
					observed <- err
					return
				}
				frame, err := decodeBridgeFrame(raw)
				if err != nil {
					observed <- err
					return
				}
				plain, err := openBridgeFrame(client.session, frame, "c2s", client.session.WSC2S)
				if err != nil || frame.Method != 82 || !bytes.Equal(plain, payload) {
					observed <- errors.New("Begin TS payload changed on encrypted transport")
					return
				}
				event := appendProtoVarint(appendProtoBytes(appendProtoString(nil, 4, "json"), 5, tc.body), 6, uint64(tc.status))
				response, err := sealBridgeFrame(client.session, client.connection.connectionID, frame.RequestID, 82, 1, frame.Sequence, event, "s2c", client.session.WSS2C)
				if err == nil {
					response.Final = true
					err = writeUnmaskedBridgeTestFrame(peer, encodeBridgeFrame(response))
				}
				observed <- err
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			writer := httptest.NewRecorder()
			if err := client.ServeTeamControl(ctx, writer, "POST", "/_codexpp/team/control", payload); err != nil {
				t.Fatal(err)
			}
			if err := <-observed; err != nil {
				t.Fatal(err)
			}
			if writer.Code != tc.status || !bytes.Equal(writer.Body.Bytes(), tc.body) {
				t.Fatal("upstream status/body changed")
			}
		})
	}
}

func TestTeamControlOperationBeginEnableAndNegotiation(t *testing.T) {
	for _, tc := range operationControlGoldens(t) {
		for _, enabled := range []bool{false, true} {
			client, _ := teamWorkerFixture(t)
			client.config.TeamContextEnabled = enabled
			client.connection.teamContextNegotiated = false
			payload, err := hex.DecodeString(tc.PayloadHex)
			if err != nil {
				t.Fatal(err)
			}
			want := "team_context_disabled"
			if enabled {
				want = "team_protocol_not_negotiated"
			}
			if err := client.ServeTeamControl(context.Background(), httptest.NewRecorder(), "POST", "/_codexpp/team/control", payload); err == nil || err.Error() != want {
				t.Fatal(tc.Action, enabled, err)
			}
		}
	}
}
