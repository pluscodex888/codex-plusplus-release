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

func teamACKRecoveryPayload() []byte {
	p := appendProtoString(appendProtoVarint(nil, 1, 1), 2, "handoff_ack_recover")
	p = appendProtoString(appendProtoString(p, 4, teamTestID), 5, teamTestID)
	return appendProtoBytes(p, 6, []byte("{\n\"commit_id\":\"original-commit\",\"context_receipt_id\":\"original-receipt\"}\n"))
}

func TestTeamHandoffACKRecoveryWorkerSelectorsAndNegotiation(t *testing.T) {
	payload := teamACKRecoveryPayload()
	if action, err := decodeBridgeTeamControl(payload); err != nil || action != "handoff_ack_recover" {
		t.Fatal(action, err)
	}
	for _, field := range []protowire.Number{3, 4, 5, 8, 9, 10, 11, 12} {
		if _, err := decodeBridgeTeamControl(appendProtoString(bytes.Clone(payload), field, teamTestID)); err == nil {
			t.Fatal("unexpected selector accepted", field)
		}
	}
	if _, err := decodeBridgeTeamControl(appendProtoVarint(bytes.Clone(payload), 7, 1)); err == nil {
		t.Fatal("unexpected cursor accepted")
	}
	if bytes.Contains(encodeClientHello("v", "windows", "device", false), []byte(bridgeTeamHandoffACKRecoveryCapability)) ||
		!bytes.Contains(encodeClientHello("v", "windows", "device", false, true), []byte(bridgeTeamHandoffACKRecoveryCapability)) {
		t.Fatal("recovery offer must follow context opt-in")
	}
	for _, negotiated := range []bool{false, true} {
		client, _ := teamWorkerFixture(t)
		client.connection.teamHandoffACKRecoveryNegotiated = negotiated
		writer := httptest.NewRecorder()
		if err := client.ServeTeamControl(context.Background(), writer, "GET", "/_codexpp/team/capabilities", nil); err != nil {
			t.Fatal(err)
		}
		var body struct {
			Capabilities []string `json:"capabilities"`
		}
		if json.Unmarshal(writer.Body.Bytes(), &body) != nil || stringSliceContains(body.Capabilities, bridgeTeamHandoffACKRecoveryCapability) != negotiated {
			t.Fatal("worker advertised unnegotiated recovery")
		}
		if !negotiated {
			if err := client.ServeTeamControl(context.Background(), httptest.NewRecorder(), "POST", "/_codexpp/team/control", payload); err == nil || err.Error() != "team_handoff_ack_recovery_not_negotiated" {
				t.Fatal("missing capability did not reject before writing", err)
			}
		}
	}
}

func TestTeamHandoffACKRecoveryWorkerUses82AndPreservesOriginalBytes(t *testing.T) {
	client, peer := teamWorkerFixture(t)
	client.connection.teamHandoffACKRecoveryNegotiated = true
	payload := teamACKRecoveryPayload()
	// Match the New API recover-ack response contract. This is fact acceptance,
	// with no semantic acceptance or subsequent coordinator execution.
	want := []byte(`{"success":true,"data":{"ack_only":true,"coordination_deferred":true,"run_id":"` + teamTestID + `","candidate_id":"` + teamTestID + `","commit_id":"original-commit","context_receipt_id":"original-receipt","semantic_accepted":false}}`)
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
			observed <- errors.New("recovery changed original protobuf/body or method")
			return
		}
		event := appendProtoVarint(appendProtoBytes(appendProtoString(nil, 4, "json"), 5, want), 6, 200)
		response, err := sealBridgeFrame(client.session, client.connection.connectionID, frame.RequestID, 82, 1, frame.Sequence, event, "s2c", client.session.WSS2C)
		if err == nil {
			response.Final = true
			err = writeUnmaskedBridgeTestFrame(peer, encodeBridgeFrame(response))
		}
		observed <- err
	}()
	writer := httptest.NewRecorder()
	if err := client.ServeTeamControl(context.Background(), writer, "POST", "/_codexpp/team/control", payload); err != nil {
		t.Fatal(err)
	}
	if err := <-observed; err != nil {
		t.Fatal(err)
	}
	if writer.Code != 200 || !bytes.Equal(writer.Body.Bytes(), want) {
		t.Fatal("recovery response contract changed")
	}
}
