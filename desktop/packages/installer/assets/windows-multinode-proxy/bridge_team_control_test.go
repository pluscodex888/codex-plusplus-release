//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

const teamTestID = "85f6a011239ce3fd53df4b9a2ae16b35"

func teamHistoryPayload(action string) []byte {
	p := appendProtoString(appendProtoVarint(nil, 1, 1), 2, action)
	switch action {
	case "image_artifact_ack":
		p = appendProtoString(appendProtoString(p, 4, teamTestID), 9, teamTestID)
	case "context_receipt_read":
		p = appendProtoString(p, 11, teamTestID)
	case "session_bridge_prepare":
	default:
		p = appendProtoString(p, 10, "f685c4fe-a8e6-417b-ad17-39e5cf268b91")
	}
	if action == "session_bridge_prepare" || action == "session_bridge_ack" || action == "session_bridge_history_import" || action == "image_artifact_ack" {
		p = appendProtoBytes(p, 6, []byte("{\n\"exact\":true}"))
	}
	return p
}

func TestTeamControlWorkerHistorySelectorsAreStrict(t *testing.T) {
	for _, action := range []string{"session_bridge_prepare", "session_bridge_read", "session_bridge_ack", "session_bridge_history_import", "session_bridge_history_read", "image_artifact_ack", "context_receipt_read"} {
		t.Run(action, func(t *testing.T) {
			payload := teamHistoryPayload(action)
			if got, err := decodeBridgeTeamControl(payload); err != nil || got != action {
				t.Fatal(got, err)
			}
			// Every selector is either already present (duplicate) or forbidden.
			for _, field := range []protowire.Number{3, 4, 5, 8, 9, 10, 11, 12} {
				bad := appendProtoString(append([]byte(nil), payload...), field, teamTestID)
				if _, err := decodeBridgeTeamControl(bad); err == nil {
					t.Fatalf("extra selector %d accepted", field)
				}
			}
			if _, err := decodeBridgeTeamControl(appendProtoVarint(append([]byte(nil), payload...), 7, 1)); err == nil {
				t.Fatal("history cursor accepted")
			}
		})
	}
	for _, tc := range []struct {
		action string
		field  protowire.Number
		value  string
	}{
		{"context_receipt_read", 11, ""}, {"context_receipt_read", 11, strings.ToUpper(teamTestID)}, {"context_receipt_read", 11, "../runs"},
		{"session_bridge_history_read", 10, ""}, {"session_bridge_history_read", 10, teamTestID}, {"session_bridge_history_read", 10, "../runs"},
		{"run_get", 11, teamTestID}, {"run_start", 9, teamTestID},
	} {
		p := appendProtoString(appendProtoString(appendProtoVarint(nil, 1, 1), 2, tc.action), tc.field, tc.value)
		if _, err := decodeBridgeTeamControl(p); err == nil {
			t.Fatalf("invalid %s/%d accepted", tc.action, tc.field)
		}
	}
	for _, action := range []string{"session_bridge_read", "session_bridge_history_read", "context_receipt_read"} {
		if _, err := decodeBridgeTeamControl(appendProtoBytes(teamHistoryPayload(action), 6, []byte("{}"))); err == nil {
			t.Fatal("read accepted body", action)
		}
	}
}

func TestTeamControlWorkerHistoryActionsUseEncrypted82(t *testing.T) {
	for _, action := range []string{"session_bridge_prepare", "session_bridge_read", "session_bridge_ack", "session_bridge_history_import", "session_bridge_history_read", "image_artifact_ack", "context_receipt_read"} {
		t.Run(action, func(t *testing.T) {
			client, peer := teamWorkerFixture(t)
			payload := teamHistoryPayload(action)
			want := []byte(`{"history":[{"type":"function_call","call_id":"keep-1"},{"type":"function_call_output","call_id":"keep-1"}]}`)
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
					observed <- errors.New("history control bytes or method changed")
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
				t.Fatal("history response changed")
			}
		})
	}
}

func TestTeamControlWorkerHistoryReadsRespectEnableAndNegotiation(t *testing.T) {
	for _, action := range []string{"session_bridge_history_read", "context_receipt_read"} {
		for _, enabled := range []bool{false, true} {
			client, _ := teamWorkerFixture(t)
			client.config.TeamContextEnabled = enabled
			client.connection.teamContextNegotiated = false
			want := "team_context_disabled"
			if enabled {
				want = "team_protocol_not_negotiated"
			}
			if err := client.ServeTeamControl(context.Background(), httptest.NewRecorder(), "POST", "/_codexpp/team/control", teamHistoryPayload(action)); err == nil || err.Error() != want {
				t.Fatal(action, err)
			}
		}
	}
}

func teamTestPayload(action string, body []byte) []byte {
	p := appendProtoVarint(nil, 1, 1)
	p = appendProtoString(p, 2, action)
	if action == "project_context" {
		p = appendProtoString(p, 3, teamTestID)
	} else if action != "project_adopt" && action != "run_start" && action != "run_lookup" && action != "command_runtime_register" {
		p = appendProtoString(p, 4, teamTestID)
	}
	if action == "handoff_ack" {
		p = appendProtoString(p, 5, teamTestID)
	}
	if action == "role_bundle_get" {
		p = appendProtoString(p, 8, teamTestID)
	}
	if body != nil {
		p = appendProtoBytes(p, 6, body)
	}
	return p
}

func TestTeamControlWorkerWireSelectorsAndBudgets(t *testing.T) {
	golden, _ := hex.DecodeString("0801120972756e5f737461727432027b7d3800")
	if action, err := decodeBridgeTeamControl(golden); err != nil || action != "run_start" {
		t.Fatal(action, err)
	}
	for _, action := range []string{"project_adopt", "project_context", "run_start", "run_lookup", "run_get", "run_events", "run_cancel", "handoff_ack", "grant_issue", "operation_admit", "operation_result", "run_reconcile", "role_result", "role_bundle_get"} {
		var body []byte
		if action != "run_get" && action != "run_events" && action != "role_bundle_get" {
			body = []byte("{\n\"exact\":true}")
		}
		if got, err := decodeBridgeTeamControl(teamTestPayload(action, body)); err != nil || got != action {
			t.Fatal(action, err)
		}
	}
	for _, payload := range [][]byte{appendProtoString(teamTestPayload("run_start", []byte("{}")), 4, teamTestID), appendProtoVarint(golden, 1, 1), appendProtoVarint(golden, 8, 1), teamTestPayload("run_get", []byte("{}")), teamTestPayload("run_start", make([]byte, bridgeTeamControlBodyLimit+1))} {
		if _, err := decodeBridgeTeamControl(payload); err == nil {
			t.Fatal("invalid wire accepted")
		}
	}
	if _, err := decodeBridgeTeamControl(teamTestPayload("run_start", make([]byte, bridgeTeamControlBodyLimit))); err != nil {
		t.Fatal(err)
	}
}

func TestTeamControlCommandRuntimeRegistrationSelectorsAndBudgets(t *testing.T) {
	const action = "command_runtime_register"
	if bridgeTeamCommandRuntimeRegistrationLimit != 32768 {
		t.Fatal("command registration budget changed")
	}
	for _, size := range []int{1, 32768} {
		if got, err := decodeBridgeTeamControl(teamTestPayload(action, make([]byte, size))); err != nil || got != action {
			t.Fatal(size, got, err)
		}
	}
	for _, body := range [][]byte{nil, {}, make([]byte, 32769)} {
		if _, err := decodeBridgeTeamControl(teamTestPayload(action, body)); err == nil {
			t.Fatal("invalid body accepted", len(body))
		}
	}
	payload := teamTestPayload(action, []byte("{\n\"exact\":true}"))
	for _, field := range []protowire.Number{3, 4, 5, 8, 9, 10, 11, 12} {
		if _, err := decodeBridgeTeamControl(appendProtoString(bytes.Clone(payload), field, teamTestID)); err == nil {
			t.Fatal("registration selector accepted", field)
		}
	}
	if _, err := decodeBridgeTeamControl(appendProtoVarint(bytes.Clone(payload), 7, 1)); err == nil {
		t.Fatal("registration cursor accepted")
	}
}

func TestTeamModelStepWireAndStreamingHeader(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		payload := appendProtoVarint(nil, 3, 1)
		payload = appendProtoBytes(payload, 5, []byte("data: [DONE]\n\n"))
		payload = appendProtoString(payload, 9, teamTestID)
		incoming := make(chan bridgeIncoming, 1)
		incoming <- bridgeIncoming{plain: payload, final: true}
		writer := httptest.NewRecorder()
		if err := serveStreamingBridgeResponse(context.Background(), writer, nil, "fixture", incoming, enabled); err != nil {
			t.Fatal(err)
		}
		want := ""
		if enabled {
			want = teamTestID
		}
		if writer.Header().Get("X-AiOpenTool-Team-Step-Id") != want {
			t.Fatal("team step header policy changed")
		}
	}
	if _, err := decodeStreamEvent(appendProtoString(nil, 9, "INVALID")); err == nil {
		t.Fatal("invalid ID accepted")
	}
	if _, err := decodeStreamEvent(appendProtoString(appendProtoString(nil, 9, teamTestID), 9, teamTestID)); err == nil {
		t.Fatal("duplicate ID accepted")
	}
	if !bridgeHasTeamModelMarker([]byte(`{"metadata":{"aiopentool_team":"fixture"}}`)) || bridgeHasTeamModelMarker([]byte(`{"metadata":{"ordinary":true}}`)) {
		t.Fatal("marker isolation failed")
	}
}

func TestTeamControlWorkerHelloDefaultDisabled(t *testing.T) {
	if bytes.Contains(encodeClientHello("v", "windows", "device", false), []byte(bridgeTeamContextCapability)) {
		t.Fatal("default hello changed")
	}
	if !bytes.Contains(encodeClientHello("v", "windows", "device", false, true), []byte(bridgeTeamContextCapability)) {
		t.Fatal("enabled hello missing capability")
	}
	client := &bridgeBusinessClient{}
	if err := client.ServeTeamControl(context.Background(), httptest.NewRecorder(), "POST", "/_codexpp/team/control", teamTestPayload("run_start", []byte("{}"))); err == nil || err.Error() != "team_result_recovery_only" {
		t.Fatal(err)
	}
}

func teamWorkerFixture(t *testing.T) (*bridgeBusinessClient, net.Conn) {
	t.Helper()
	local, peer := net.Pipe()
	_ = peer.SetDeadline(time.Now().Add(5 * time.Second))
	session := &bridgeSessionMaterial{ID: "team-fixture-session", WSC2S: make([]byte, 32), WSS2C: make([]byte, 32), Sign: make([]byte, 32)}
	connection := &bridgeBusinessConnection{session: session, conn: local, reader: bufio.NewReader(local), connectionID: "team-fixture-connection", maxFrameBytes: 1024, maxConcurrentStreams: 1,
		teamContextNegotiated: true, teamControlSlots: make(chan struct{}, 4), teamStopSlots: make(chan struct{}, 1), streamSlots: make(chan struct{}, 1), pending: make(map[string]*bridgePending), done: make(chan struct{}), evidence: newBridgeBusinessEvidenceCounters()}
	client := &bridgeBusinessClient{config: bridgeControlRequest{TeamContextEnabled: true}, session: session, connection: connection, evidence: connection.evidence}
	t.Cleanup(func() { connection.close(errors.New("fixture close")); peer.Close() })
	go connection.readLoop()
	return client, peer
}

func TestTeamControlWorkerEncryptedBodyBoundaryPreserves409(t *testing.T) {
	for _, tc := range []struct {
		action string
		size   int
	}{{"run_start", bridgeTeamControlBodyLimit}, {"command_runtime_register", 32768}} {
		t.Run(tc.action, func(t *testing.T) {
			client, peer := teamWorkerFixture(t)
			payload := teamTestPayload(tc.action, bytes.Repeat([]byte("x"), tc.size))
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
					observed <- errors.New("control wire changed")
					return
				}
				for i, part := range []string{"{\n\"conflict\":", "true}"} {
					event := appendProtoString(nil, 4, "json")
					event = appendProtoBytes(event, 5, []byte(part))
					event = appendProtoVarint(event, 6, 409)
					response, err := sealBridgeFrame(client.session, client.connection.connectionID, frame.RequestID, 82, uint64(i+1), frame.Sequence, event, "s2c", client.session.WSS2C)
					if err != nil {
						observed <- err
						return
					}
					response.Final = i == 1
					if err = writeUnmaskedBridgeTestFrame(peer, encodeBridgeFrame(response)); err != nil {
						observed <- err
						return
					}
				}
				observed <- nil
			}()
			writer := httptest.NewRecorder()
			if err := client.ServeTeamControl(context.Background(), writer, "POST", "/_codexpp/team/control", payload); err != nil {
				t.Fatal(err)
			}
			if err := <-observed; err != nil {
				t.Fatal(err)
			}
			if writer.Code != 409 || writer.Body.String() != "{\n\"conflict\":true}" {
				t.Fatal(writer.Code, writer.Body.String())
			}
			if err := client.connection.send("ordinary-request", bridgeMethodModelList, make([]byte, 1024), false); err == nil {
				t.Fatal("ordinary method borrowed 82 budget")
			}
		})
	}
}

// The legacy fixture intentionally caps old methods at 1 MiB. Only this new
// control fixture accepts the negotiated 4 MiB request plus wire metadata.
func readTeamWorkerTestFrame(reader io.Reader) ([]byte, error) {
	var head [2]byte
	if _, err := io.ReadFull(reader, head[:]); err != nil {
		return nil, err
	}
	if head[0] != 0x82 || head[1]&0x80 == 0 {
		return nil, errors.New("invalid masked binary frame")
	}
	size := uint64(head[1] & 0x7f)
	if size == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(reader, ext[:]); err != nil {
			return nil, err
		}
		size = uint64(binary.BigEndian.Uint16(ext[:]))
	}
	if size == 127 {
		var ext [8]byte
		if _, err := io.ReadFull(reader, ext[:]); err != nil {
			return nil, err
		}
		size = binary.BigEndian.Uint64(ext[:])
	}
	if size > bridgeTeamControlPayloadLimit+2048 {
		return nil, errors.New("team wire budget exceeded")
	}
	var mask [4]byte
	if _, err := io.ReadFull(reader, mask[:]); err != nil {
		return nil, err
	}
	body := make([]byte, int(size))
	if _, err := io.ReadFull(reader, body); err != nil {
		return nil, err
	}
	for i := range body {
		body[i] ^= mask[i%4]
	}
	return body, nil
}

func TestTeamControlWorkerObserverAbortSends83AndStopHasReservedSlot(t *testing.T) {
	client, peer := teamWorkerFixture(t)
	for i := 0; i < 4; i++ {
		client.connection.teamControlSlots <- struct{}{}
	}
	client.connection.streamSlots <- struct{}{}
	if err := client.ServeTeamControl(context.Background(), httptest.NewRecorder(), "POST", "/_codexpp/team/control", teamTestPayload("run_get", nil)); err == nil || err.Error() != "team_control_busy" {
		t.Fatal(err)
	}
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
		frame, err := decodeBridgeFrame(raw)
		if err != nil || frame.Method != 82 {
			observed <- errors.New("stop was not sent")
			return
		}
		// Exercise observation cancellation, after the small frame's write has
		// completed. Cancellation during a partial WS write may correctly close
		// the entire socket instead of appending another frame to broken bytes.
		time.AfterFunc(50*time.Millisecond, cancel)
		_, raw, err = readBridgeBusinessTestFrame(reader, true)
		if err != nil {
			observed <- err
			return
		}
		frame, err = decodeBridgeFrame(raw)
		if err == nil && frame.Method != 83 {
			err = errors.New("observer cancel became business/model cancel")
		}
		observed <- err
	}()
	if err := client.ServeTeamControl(ctx, httptest.NewRecorder(), "POST", "/_codexpp/team/control", teamTestPayload("run_cancel", []byte("{}"))); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := <-observed; err != nil {
		t.Fatal(err)
	}
}

func TestTeamControlWorkerRejectsResponseOverflowAndWrongMethod(t *testing.T) {
	for _, method := range []uint64{21, 82} {
		incoming := make(chan bridgeIncoming, 1)
		event := appendProtoString(nil, 4, "json")
		event = appendProtoBytes(event, 5, make([]byte, bridgeTeamControlBodyLimit+1))
		incoming <- bridgeIncoming{method: method, plain: event, final: true}
		writer := httptest.NewRecorder()
		if err := serveBridgeTeamControlResponse(context.Background(), writer, incoming); err == nil || writer.Body.Len() != 0 {
			t.Fatal("bad response exposed partial output")
		}
	}
}

func TestTeamReadWorkerCapabilitiesUse80AndPreserveTrustedOwnerScope(t *testing.T) {
	client, peer := teamWorkerFixture(t)
	client.connection.teamReadNegotiated = true
	client.connection.teamReadSlots = make(chan struct{}, 4)
	payload := appendProtoString(appendProtoVarint(nil, 1, 1), 2, "capabilities")
	for _, bad := range [][]byte{appendProtoVarint(payload, 3, 1), appendProtoVarint(payload, 4, 1)} {
		if err := validateBridgeTeamRead(bad); err == nil {
			t.Fatal("invalid read accepted")
		}
	}
	body := []byte(`{"success":true,"data":{"protocol":"team-read/v1","read_enabled":true,"execution_enabled":false,"owner_scope":{"authority":"https://relay.example/v1","answer_user_id":"answer-user","relay_user_id":"9223372036854775807"}}}`)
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
		if err != nil || frame.Method != 80 || !bytes.Equal(plain, payload) {
			observed <- errors.New("scope read did not use exact method80")
			return
		}
		event := appendProtoString(nil, 4, "json")
		event = appendProtoBytes(event, 5, body)
		event = appendProtoVarint(event, 6, 200)
		response, err := sealBridgeFrame(client.session, client.connection.connectionID, frame.RequestID, 80, 1, frame.Sequence, event, "s2c", client.session.WSS2C)
		if err == nil {
			err = writeUnmaskedBridgeTestFrame(peer, encodeBridgeFrame(response))
		}
		observed <- err
	}()
	writer := httptest.NewRecorder()
	if err := client.ServeTeamControl(context.Background(), writer, "POST", "/_codexpp/team/read", payload); err != nil {
		t.Fatal(err)
	}
	if err := <-observed; err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(writer.Body.Bytes(), body) {
		t.Fatal("scope fields changed")
	}
}

func TestTeamControlEvaluationStartUsesExistingBoundary(t *testing.T) {
	payload := appendProtoBytes(appendProtoString(appendProtoVarint(nil, 1, 1), 2, "evaluation_run_start"), 6, []byte(`{"start":{},"evaluation":{}}`))
	if action, err := decodeBridgeTeamControl(payload); err != nil || action != "evaluation_run_start" {
		t.Fatal(action, err)
	}
	for _, field := range []protowire.Number{3, 4, 5, 8, 9, 10, 11} {
		if _, err := decodeBridgeTeamControl(appendProtoString(append([]byte(nil), payload...), field, teamTestID)); err == nil {
			t.Fatalf("extra selector %d accepted", field)
		}
	}
	for _, body := range [][]byte{nil, make([]byte, bridgeTeamControlBodyLimit+1)} {
		p := appendProtoBytes(appendProtoString(appendProtoVarint(nil, 1, 1), 2, "evaluation_run_start"), 6, body)
		if _, err := decodeBridgeTeamControl(p); err == nil {
			t.Fatal("invalid body accepted")
		}
	}
	client := &bridgeBusinessClient{}
	if err := client.ServeTeamControl(context.Background(), httptest.NewRecorder(), "POST", "/_codexpp/team/control", payload); err == nil || err.Error() != "team_result_recovery_only" {
		t.Fatal(err)
	}
}
