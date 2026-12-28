//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"testing"
)

func TestTeamResultRecoveryWorkerClosedTransport(t *testing.T) {
	hello := encodeClientHello("test", "windows", "device", false, false, false, true)
	if !bytes.Contains(hello, []byte(bridgeTeamResultRecoveryCapability)) || bytes.Contains(hello, []byte(bridgeTeamContextCapability)) || bytes.Contains(hello, []byte("team-read/v1")) {
		t.Fatal("recovery advertises execution/discovery")
	}
	for _, action := range []string{"recovery_capabilities", "run_get", "operation_result"} {
		t.Run(action, func(t *testing.T) {
			client, peer := teamWorkerFixture(t)
			client.config.TeamContextEnabled = false
			client.config.TeamResultRecoveryEnabled = true
			client.connection.teamContextNegotiated = false
			client.connection.teamResultRecoveryNegotiated = true
			payload := teamTestPayload(action, nil)
			if action == "recovery_capabilities" {
				payload = appendProtoString(appendProtoVarint(nil, 1, 1), 2, action)
			}
			if action == "operation_result" {
				payload = teamTestPayload(action, bytes.Repeat([]byte("s"), 64<<10))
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
				if err != nil {
					observed <- err
					return
				}
				if frame.Method != 82 || !bytes.Equal(plain, payload) {
					observed <- errors.New("saved bytes changed")
					return
				}
				event := appendProtoString(nil, 4, "json")
				event = appendProtoBytes(event, 5, []byte(`{"success":true}`))
				event = appendProtoVarint(event, 6, 200)
				response, err := sealBridgeFrame(client.session, client.connection.connectionID, frame.RequestID, 82, 1, frame.Sequence, event, "s2c", client.session.WSS2C)
				if err != nil {
					observed <- err
					return
				}
				response.Final = true
				observed <- writeUnmaskedBridgeTestFrame(peer, encodeBridgeFrame(response))
			}()
			w := httptest.NewRecorder()
			if err := client.ServeTeamControl(context.Background(), w, "POST", "/_codexpp/team/control", payload); err != nil {
				t.Fatal(err)
			}
			if err := <-observed; err != nil {
				t.Fatal(err)
			}
			if w.Code != 200 || w.Body.String() != `{"success":true}` {
				t.Fatal(w.Code, w.Body.String())
			}
			for _, forbidden := range []string{"run_start", "grant_issue", "operation_admit", "project_adopt"} {
				err := client.ServeTeamControl(context.Background(), httptest.NewRecorder(), "POST", "/_codexpp/team/control", teamTestPayload(forbidden, []byte("{}")))
				if err == nil || err.Error() != "team_result_recovery_only" {
					t.Fatal(forbidden, err)
				}
			}
			client.connection.teamResultRecoveryNegotiated = false
			if err := client.ServeTeamControl(context.Background(), httptest.NewRecorder(), "POST", "/_codexpp/team/control", payload); err == nil || err.Error() != "team_protocol_not_negotiated" {
				t.Fatal(err)
			}
		})
	}
}
