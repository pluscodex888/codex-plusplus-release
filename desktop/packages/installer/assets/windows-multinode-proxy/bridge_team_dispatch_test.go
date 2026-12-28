//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

func teamDispatchPayload(action string) []byte {
	p := appendProtoString(appendProtoVarint(nil, 1, 1), 2, action)
	p = appendProtoString(p, 3, teamTestID)
	p = appendProtoString(p, 6, "session-1")
	p = appendProtoString(p, 7, "workspace:epoch")
	p = appendProtoVarint(p, 8, 1<<63-1)
	p = appendProtoVarint(p, 9, 1<<53+1)
	if action != "watch" {
		p = appendProtoString(p, 4, teamTestID)
		p = appendProtoString(p, 5, teamTestID)
		p = appendProtoVarint(p, 10, 3)
	}
	if action == "ack" {
		p = appendProtoString(p, 13, "ack-1")
		p = appendProtoVarint(p, 14, 1<<63-1)
	}
	return p
}

func TestTeamDispatchWorkerStrictFourteenFieldsAndInt64(t *testing.T) {
	for _, action := range []string{"watch", "status", "ack"} {
		t.Run(action, func(t *testing.T) {
			payload := teamDispatchPayload(action)
			if got, err := decodeBridgeTeamDispatch(payload); err != nil || got != action {
				t.Fatal(got, err)
			}
			if _, err := decodeBridgeTeamControl(payload); err == nil {
				t.Fatal("legacy method82 accepted dispatch schema")
			}
			for _, bad := range [][]byte{appendProtoVarint(append([]byte(nil), payload...), 15, 1), append(payload, 0x80), bytes.Repeat([]byte{0}, 1025)} {
				if _, err := decodeBridgeTeamDispatch(bad); err == nil {
					t.Fatal("unknown, truncated or oversized payload accepted")
				}
			}
			for _, field := range []protowire.Number{1, 2, 3, 6, 7, 8, 9} {
				if _, err := decodeBridgeTeamDispatch(appendProtoString(append([]byte(nil), payload...), field, "duplicate")); err == nil {
					t.Fatalf("duplicate or mistyped field %d accepted", field)
				}
			}
		})
	}
	watch := teamDispatchPayload("watch")
	if _, err := decodeBridgeTeamDispatch(appendProtoVarint(append([]byte(nil), watch...), 11, 1<<63-1)); err != nil {
		t.Fatal("exact int64 watch cursor rejected", err)
	}
	for _, extra := range [][]byte{
		appendProtoString(nil, 4, teamTestID), appendProtoString(nil, 5, teamTestID), appendProtoVarint(nil, 10, 1),
		appendProtoVarint(nil, 11, 1<<63), appendProtoVarint(nil, 12, 101), appendProtoString(nil, 13, "ack-1"), appendProtoVarint(nil, 14, 1),
	} {
		if _, err := decodeBridgeTeamDispatch(append(append([]byte(nil), watch...), extra...)); err == nil {
			t.Fatal("watch accepted forbidden or overflowing selector")
		}
	}
	for _, action := range []string{"watch", "status", "ack", "run_cancel", "dispatch_watch"} {
		for _, bad := range [][]byte{
			bytes.Replace(teamDispatchPayload(action), []byte("session-1"), []byte("../secret"), 1),
			bytes.Replace(teamDispatchPayload(action), []byte("workspace:epoch"), []byte("https://bad"), 1),
			bytes.Replace(teamDispatchPayload(action), []byte(teamTestID), []byte(strings.ToUpper(teamTestID)), 1),
		} {
			if _, err := decodeBridgeTeamDispatch(bad); err == nil {
				t.Fatal("invalid dispatch identity accepted")
			}
		}
	}
	for _, action := range []string{"status", "ack"} {
		for _, extra := range [][]byte{appendProtoVarint(nil, 11, 1), appendProtoVarint(nil, 12, 1)} {
			if _, err := decodeBridgeTeamDispatch(append(teamDispatchPayload(action), extra...)); err == nil {
				t.Fatal("non-watch cursor accepted")
			}
		}
	}
	if _, err := decodeBridgeTeamDispatch(appendProtoVarint(teamDispatchPayload("status"), 14, 1)); err == nil {
		t.Fatal("status accepted acknowledgement selector")
	}
	if _, err := decodeBridgeTeamDispatch(teamTestPayload("run_get", nil)); err == nil {
		t.Fatal("legacy82 request accepted on84")
	}
}

func TestTeamDispatchWorkerOptInNegotiationConfigFingerprintAndExactPath(t *testing.T) {
	for _, flags := range [][]bool{nil, {true}, {false, true}, {true, false}} {
		if bytes.Contains(encodeClientHello("v", "windows", "device", false, flags...), []byte(bridgeTeamDispatchCapability)) {
			t.Fatal("disabled capability advertised")
		}
	}
	if !bytes.Contains(encodeClientHello("v", "windows", "device", false, true, true), []byte(bridgeTeamDispatchCapability)) {
		t.Fatal("explicit opt-in capability missing")
	}
	old := bridgeBusinessConfig{Request: bridgeControlRequest{TeamContextEnabled: true}}
	next := old
	next.Request.TeamDispatchEnabled = true
	if old.fingerprint() == next.fingerprint() {
		t.Fatal("dispatch configuration reused old transport")
	}
	for _, enabled := range []bool{false, true} {
		client, _ := teamWorkerFixture(t)
		client.config.TeamDispatchEnabled = enabled
		want := "team_dispatch_disabled"
		if enabled {
			want = "team_dispatch_protocol_not_negotiated"
		}
		if err := client.ServeTeamControl(context.Background(), httptest.NewRecorder(), "POST", "/_codexpp/team/dispatch", teamDispatchPayload("watch")); err == nil || err.Error() != want {
			t.Fatal(err, want)
		}
		// A remote advertisement alone cannot turn on the local capability.
		client.connection.teamDispatchNegotiated = true
		writer := httptest.NewRecorder()
		if err := client.ServeTeamControl(context.Background(), writer, "GET", "/_codexpp/team/capabilities", nil); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(writer.Body.Bytes(), []byte(bridgeTeamDispatchCapability)) != enabled {
			t.Fatal("capabilities misreported", writer.Body.String())
		}
		for _, target := range []struct{ method, path string }{{"GET", "/_codexpp/team/dispatch"}, {"POST", "/_codexpp/team/dispatch?run=other"}, {"POST", "/_codexpp/team/dispatch/"}} {
			if err := client.ServeTeamControl(context.Background(), httptest.NewRecorder(), target.method, target.path, teamDispatchPayload("watch")); err == nil || err.Error() != "team_control_path_invalid" {
				t.Fatal("noncanonical endpoint accepted", err)
			}
		}
	}
}

func TestTeamDispatchWorkerEncrypted84Preserves409BytesAndSharesOnlyControlSlots(t *testing.T) {
	client, peer := teamWorkerFixture(t)
	client.config.TeamDispatchEnabled, client.connection.teamDispatchNegotiated = true, true
	client.connection.streamSlots <- struct{}{}
	for i := 0; i < 4; i++ {
		client.connection.teamControlSlots <- struct{}{}
	}
	if err := client.ServeTeamControl(context.Background(), httptest.NewRecorder(), "POST", "/_codexpp/team/dispatch", teamDispatchPayload("watch")); err == nil || err.Error() != "team_control_busy" {
		t.Fatal(err)
	}
	if len(client.connection.teamStopSlots) != 0 {
		t.Fatal("dispatch consumed reserved stop capacity")
	}
	<-client.connection.teamControlSlots
	payload := teamDispatchPayload("ack")
	observed := make(chan error, 1)
	go func() {
		_, raw, err := readBridgeBusinessTestFrame(bufio.NewReader(peer), true)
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
		if err != nil || frame.Method != 84 || !bytes.Equal(plain, payload) {
			observed <- errors.New("dispatch protobuf bytes or method changed")
			return
		}
		for i, body := range []string{"{\n\"code\":", "\"TEAM_DISPATCH_STALE\"}"} {
			event := appendProtoString(nil, 4, "json")
			event = appendProtoBytes(event, 5, []byte(body))
			event = appendProtoVarint(event, 6, 409)
			response, err := sealBridgeFrame(client.session, client.connection.connectionID, frame.RequestID, 84, uint64(i+1), frame.Sequence, event, "s2c", client.session.WSS2C)
			if err != nil {
				observed <- err
				return
			}
			response.Final = i == 1
			if err := writeUnmaskedBridgeTestFrame(peer, encodeBridgeFrame(response)); err != nil {
				observed <- err
				return
			}
		}
		observed <- nil
	}()
	writer := httptest.NewRecorder()
	if err := client.ServeTeamControl(context.Background(), writer, "POST", "/_codexpp/team/dispatch", payload); err != nil {
		t.Fatal(err)
	}
	if err := <-observed; err != nil {
		t.Fatal(err)
	}
	if writer.Code != 409 || writer.Body.String() != "{\n\"code\":\"TEAM_DISPATCH_STALE\"}" || len(client.connection.teamControlSlots) != 3 || len(client.connection.streamSlots) != 1 {
		t.Fatal("dispatch response or capacity changed", writer.Code, writer.Body.String())
	}
}

func TestTeamDispatchWorkerObserverAbortSends85ForExact84Request(t *testing.T) {
	client, peer := teamWorkerFixture(t)
	client.config.TeamDispatchEnabled, client.connection.teamDispatchNegotiated = true, true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	observed := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(peer)
		_, raw, err := readBridgeBusinessTestFrame(reader, true)
		if err != nil {
			observed <- err
			return
		}
		request, err := decodeBridgeFrame(raw)
		if err != nil || request.Method != 84 {
			observed <- errors.New("dispatch watch was not sent")
			return
		}
		time.AfterFunc(50*time.Millisecond, cancel)
		_, raw, err = readBridgeBusinessTestFrame(reader, true)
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
		if err != nil || frame.Method != 85 || !bytes.Equal(plain, appendProtoString(nil, 1, request.RequestID)) {
			observed <- errors.New("dispatch cancel crossed request namespace")
			return
		}
		observed <- nil
	}()
	if err := client.ServeTeamControl(ctx, httptest.NewRecorder(), "POST", "/_codexpp/team/dispatch", teamDispatchPayload("watch")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := <-observed; err != nil {
		t.Fatal(err)
	}
	if client.connection.closed.Load() || len(client.connection.teamControlSlots) != 0 || len(client.connection.teamStopSlots) != 0 {
		t.Fatal("observer cancellation closed shared connection or leaked capacity")
	}
}

func TestTeamDispatchWorkerCollectorRejectsWrongMethodPartialStatusAndOverflow(t *testing.T) {
	for _, fixture := range []struct {
		method       uint64
		status       int
		size         int
		secondStatus int
	}{
		{82, 200, 3, 0}, {80, 200, 3, 0}, {84, 200, bridgeTeamControlBodyLimit + 1, 0}, {84, 200, 3, 409},
	} {
		incoming := make(chan bridgeIncoming, 2)
		event := appendProtoBytes(appendProtoString(nil, 4, "json"), 5, bytes.Repeat([]byte("x"), fixture.size))
		event = appendProtoVarint(event, 6, uint64(fixture.status))
		incoming <- bridgeIncoming{method: fixture.method, plain: event, final: fixture.secondStatus == 0}
		if fixture.secondStatus != 0 {
			incoming <- bridgeIncoming{method: fixture.method, plain: appendProtoVarint(appendProtoString(nil, 4, "json"), 6, uint64(fixture.secondStatus)), final: true}
		}
		writer := httptest.NewRecorder()
		if err := serveBridgeTeamJSONResponse(context.Background(), writer, incoming, bridgeMethodTeamDispatch, bridgeTeamControlBodyLimit); err == nil || writer.Body.Len() != 0 {
			t.Fatal("invalid dispatch response exposed partial bytes")
		}
	}
}
