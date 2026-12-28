//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

func teamACKValidationPayload() []byte {
	p := appendProtoString(appendProtoVarint(nil, 1, 1), 2, "handoff_ack_validate")
	p = appendProtoString(appendProtoString(p, 4, teamTestID), 5, teamTestID)
	return appendProtoBytes(p, 6, []byte("{\n\"commit_id\":\"candidate\",\"context_receipt_id\":\"receipt\"}\n"))
}

func TestTeamHandoffACKValidationWorkerNegotiationAndWire(t *testing.T) {
	payload := teamACKValidationPayload()
	if action, err := decodeBridgeTeamControl(payload); err != nil || action != "handoff_ack_validate" {
		t.Fatal(action, err)
	}
	for _, field := range []protowire.Number{3, 4, 5, 8, 9, 10, 11, 12} {
		if _, err := decodeBridgeTeamControl(appendProtoString(bytes.Clone(payload), field, teamTestID)); err == nil {
			t.Fatal("unexpected selector accepted", field)
		}
	}
	if bytes.Contains(encodeClientHello("v", "windows", "device", false), []byte(bridgeTeamHandoffACKValidationCapability)) ||
		!bytes.Contains(encodeClientHello("v", "windows", "device", false, true), []byte(bridgeTeamHandoffACKValidationCapability)) {
		t.Fatal("validation offer must follow team context opt-in")
	}

	for _, negotiated := range []bool{false, true} {
		t.Run(map[bool]string{false: "rejected", true: "accepted"}[negotiated], func(t *testing.T) {
			client, peer := teamWorkerFixture(t)
			client.connection.teamHandoffACKValidationNegotiated = negotiated
			writer := httptest.NewRecorder()
			if err := client.ServeTeamControl(context.Background(), writer, "GET", "/_codexpp/team/capabilities", nil); err != nil {
				t.Fatal(err)
			}
			var body struct {
				Capabilities []string `json:"capabilities"`
			}
			if err := json.Unmarshal(writer.Body.Bytes(), &body); err != nil ||
				stringSliceContains(body.Capabilities, bridgeTeamHandoffACKValidationCapability) != negotiated {
				t.Fatal("validation capability misreported", writer.Body.String(), err)
			}
			if !negotiated {
				if err := client.ServeTeamControl(context.Background(), httptest.NewRecorder(), "POST", "/_codexpp/team/control", payload); err == nil || err.Error() != "team_handoff_ack_validation_not_negotiated" {
					t.Fatal("unnegotiated validation did not fail closed", err)
				}
				return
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
					observed <- errors.New("validation wire changed")
					return
				}
				responseBody := []byte(`{"success":false,"data":{"validation_only":true}}`)
				event := appendProtoVarint(appendProtoBytes(appendProtoString(nil, 4, "json"), 5, responseBody), 6, 422)
				response, err := sealBridgeFrame(client.session, client.connection.connectionID, frame.RequestID, 82, 1, frame.Sequence, event, "s2c", client.session.WSS2C)
				if err == nil {
					response.Final = true
					err = writeUnmaskedBridgeTestFrame(peer, encodeBridgeFrame(response))
				}
				observed <- err
			}()
			postWriter := httptest.NewRecorder()
			if err := client.ServeTeamControl(context.Background(), postWriter, "POST", "/_codexpp/team/control", payload); err != nil {
				t.Fatal(err)
			}
			if err := <-observed; err != nil {
				t.Fatal(err)
			}
			if postWriter.Code != 422 || !bytes.Contains(postWriter.Body.Bytes(), []byte(`"validation_only":true`)) {
				t.Fatal(postWriter.Code, postWriter.Body.String())
			}
		})
	}
}
