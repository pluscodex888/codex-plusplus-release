package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"answergata/internal/bridgecrypto"
	"answergata/internal/config"
	"answergata/internal/relayclient"
	"answergata/internal/store"
	bridgev2 "answergata/proto/bridge/v2"
	"github.com/gorilla/websocket"
	"google.golang.org/protobuf/proto"
)

// This fixture exercises the real encrypted read loop and wire responses. The
// authenticated session is seeded locally; no Answer or production service is used.
type teamReadWireFixture struct {
	conn         *websocket.Conn
	client       *wsClient
	session      store.Session
	sequence     uint64
	lastReceived uint64
	connectionID string
	hello        *bridgev2.ServerHello
}

func newTeamReadWireFixture(t *testing.T, baseURL string, enabled, offered bool) *teamReadWireFixture {
	return newTeamWireFixture(t, baseURL, enabled, false, offered, false)
}

func newTeamWireFixture(t *testing.T, baseURL string, readEnabled, contextEnabled, readOffered, contextOffered bool) *teamReadWireFixture {
	t.Helper()
	session := store.Session{
		ID: "fixture-session", DeviceID: "fixture-device", Platform: "windows",
		UserID: "answer-owner-not-newapi-id", UserEmail: "fixture@example.test",
		RelayAPIBaseURL: baseURL + "/v1", RelayAPIKey: "fixture-relay-key",
		Keys: bridgecrypto.Keys{WSC2S: [32]byte{1}, WSS2C: [32]byte{2}, Sign: [32]byte{3}},
	}
	s := &Server{
		cfg:   config.Config{TeamReadEnabled: readEnabled, TeamContextEnabled: contextEnabled, MaxConcurrentStreams: 1, MaxFrameBytes: 8 << 10},
		store: store.NewMemory(), relay: relayclient.New(),
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	connected := make(chan *wsClient, 1)
	exited := make(chan struct{})
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade fixture websocket: %v", err)
			close(exited)
			return
		}
		client := &wsClient{
			server: s, conn: conn, session: session, connectionID: "fixture-connection",
			cancels: make(map[string]context.CancelFunc), done: make(chan struct{}),
		}
		connected <- client
		defer close(exited)
		client.run()
	}))
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		server.Close()
		t.Fatalf("dial fixture websocket: %v", err)
	}
	f := &teamReadWireFixture{conn: conn, session: session}
	t.Cleanup(func() {
		_ = conn.Close()
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			t.Error("websocket read loop did not stop after disconnect")
		}
		server.Close()
	})
	select {
	case f.client = <-connected:
	case <-time.After(5 * time.Second):
		t.Fatal("fixture websocket did not connect")
	}
	hello := &bridgev2.ClientHello{DeviceId: session.DeviceID, Platform: session.Platform}
	if readOffered {
		hello.Capabilities = []string{"team-read/v1"}
	}
	if contextOffered {
		hello.Capabilities = append(hello.Capabilities, relayclient.TeamContextCapability)
	}
	f.send(t, "hello-request", bridgev2.Method_SYSTEM_HELLO, hello)
	frame, payload := f.receive(t)
	if frame.GetMethod() != bridgev2.Method_SYSTEM_HELLO || !frame.GetFinal() {
		t.Fatalf("unexpected hello response: %v", frame)
	}
	f.hello = &bridgev2.ServerHello{}
	if err := proto.Unmarshal(payload, f.hello); err != nil {
		t.Fatalf("decode hello: %v", err)
	}
	f.connectionID = f.hello.GetConnectionId()
	if got := hasCapability(f.hello.GetCapabilities(), "team-read/v1"); got != (readEnabled && readOffered) {
		t.Fatalf("team capability advertised=%v, enabled=%v offered=%v", got, readEnabled, readOffered)
	}
	if got := hasCapability(f.hello.GetCapabilities(), relayclient.TeamContextCapability); got != (contextEnabled && contextOffered) {
		t.Fatalf("team context capability advertised=%v", got)
	}
	if f.hello.GetMaxConcurrentStreams() != 1 {
		t.Fatalf("team capability changed model stream limit: %d", f.hello.GetMaxConcurrentStreams())
	}
	return f
}

func (f *teamReadWireFixture) send(t *testing.T, id string, method bridgev2.Method, message proto.Message) {
	t.Helper()
	payload, err := proto.Marshal(message)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	f.sendRaw(t, id, method, payload, true)
}

func (f *teamReadWireFixture) sendRaw(t *testing.T, id string, method bridgev2.Method, payload []byte, final bool) {
	t.Helper()
	f.sequence++
	nonce, err := bridgecrypto.RandomBytes(12)
	if err != nil {
		t.Fatalf("create request nonce: %v", err)
	}
	aad := bridgecrypto.FrameAAD(f.session.ID, f.connectionID, id, int32(method), f.sequence, "c2s")
	ciphertext, err := bridgecrypto.Seal(f.session.Keys.WSC2S, nonce, payload, aad)
	if err != nil {
		t.Fatalf("encrypt request: %v", err)
	}
	frame := &bridgev2.EncryptedFrame{
		ProtocolVersion: 2, SessionId: f.session.ID, ConnectionId: f.connectionID,
		RequestId: id, Method: method, Sequence: f.sequence, TimestampMs: time.Now().UnixMilli(),
		Nonce: nonce, Ciphertext: ciphertext, Signature: bridgecrypto.Sign(f.session.Keys.Sign, aad, nonce, ciphertext), Final: final,
	}
	raw, err := proto.Marshal(frame)
	if err != nil {
		t.Fatalf("marshal encrypted request: %v", err)
	}
	if err := f.conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := f.conn.WriteMessage(websocket.BinaryMessage, raw); err != nil {
		t.Fatalf("send encrypted request: %v", err)
	}
}

func (f *teamReadWireFixture) receive(t *testing.T) (*bridgev2.EncryptedFrame, []byte) {
	t.Helper()
	if err := f.conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	kind, raw, err := f.conn.ReadMessage()
	if err != nil {
		t.Fatalf("read encrypted response: %v", err)
	}
	frame := &bridgev2.EncryptedFrame{}
	if kind != websocket.BinaryMessage || proto.Unmarshal(raw, frame) != nil {
		t.Fatal("response is not an encrypted protobuf frame")
	}
	if frame.GetSequence() != f.lastReceived+1 || frame.GetSessionId() != f.session.ID || len(frame.GetCiphertext()) > f.client.server.cfg.MaxFrameBytes {
		t.Fatalf("invalid response frame identity/sequence/size: sequence=%d bytes=%d", frame.GetSequence(), len(frame.GetCiphertext()))
	}
	f.lastReceived = frame.GetSequence()
	aad := bridgecrypto.FrameAAD(frame.GetSessionId(), frame.GetConnectionId(), frame.GetRequestId(), int32(frame.GetMethod()), frame.GetSequence(), "s2c")
	if !bridgecrypto.Verify(f.session.Keys.Sign, aad, frame.GetNonce(), frame.GetCiphertext(), frame.GetSignature()) {
		t.Fatal("invalid response signature")
	}
	payload, err := bridgecrypto.Open(f.session.Keys.WSS2C, frame.GetNonce(), frame.GetCiphertext(), aad)
	if err != nil {
		t.Fatalf("decrypt response: %v", err)
	}
	return frame, payload
}

func (f *teamReadWireFixture) receiveJSON(t *testing.T, id string, method bridgev2.Method, status int) ([]byte, int) {
	t.Helper()
	var body []byte
	for chunks := 1; ; chunks++ {
		frame, payload := f.receive(t)
		event := &bridgev2.StreamEvent{}
		if err := proto.Unmarshal(payload, event); err != nil {
			t.Fatalf("decode response event: %v", err)
		}
		if frame.GetRequestId() != id || frame.GetMethod() != method || event.GetEventType() != "json" || int(event.GetUpstreamStatus()) != status {
			t.Fatalf("unexpected response: request=%q method=%v status=%d event=%q", frame.GetRequestId(), frame.GetMethod(), event.GetUpstreamStatus(), event.GetEventType())
		}
		body = append(body, event.GetData()...)
		if frame.GetFinal() {
			return body, chunks
		}
	}
}

func assertTeamReadError(t *testing.T, body []byte, id, code string, retryable bool) {
	t.Helper()
	var envelope struct {
		Error struct {
			Code      string `json:"code"`
			RequestID string `json:"request_id"`
			Retryable bool   `json:"retryable"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode structured error: %v", err)
	}
	if envelope.Error.Code != code || envelope.Error.RequestID != id || envelope.Error.Retryable != retryable {
		t.Fatalf("unexpected structured error: %s", body)
	}
}

func TestTeamReadRequiresEnabledNegotiatedCapability(t *testing.T) {
	for _, test := range []struct {
		name             string
		enabled, offered bool
		status           int
		code             string
	}{
		{"disabled", false, true, 503, "team_bridge_disabled"},
		{"not_negotiated", true, false, 409, "team_protocol_not_negotiated"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
			t.Cleanup(upstream.Close)
			f := newTeamReadWireFixture(t, upstream.URL, test.enabled, test.offered)
			f.send(t, "read-request", bridgev2.Method_TEAM_READ, &bridgev2.TeamReadRequest{ProtocolVersion: 1, Resource: "instances"})
			body, _ := f.receiveJSON(t, "read-request", bridgev2.Method_TEAM_READ, test.status)
			assertTeamReadError(t, body, "read-request", test.code, false)
			if calls.Load() != 0 {
				t.Fatal("unavailable team read reached upstream")
			}
			f.send(t, "heartbeat-request", bridgev2.Method_SYSTEM_HEARTBEAT, &bridgev2.ClientHello{})
			frame, _ := f.receive(t)
			if frame.GetMethod() != bridgev2.Method_SYSTEM_ACK {
				t.Fatal("team rejection disrupted existing websocket")
			}
		})
	}
}

func TestTeamReadPreservesUpstreamStatusBodyAndChunks(t *testing.T) {
	for _, status := range []int{200, 401, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			body := []byte(fmt.Sprintf(`{"status":%d,"error":{"code":"fixture_upstream_error"},"data":"%s"}`, status, strings.Repeat("opaque-data-", 1800)))
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/team/bridge/v1/instances/42" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer fixture-relay-key" {
					t.Errorf("incorrect team request method/path/identity: %s %s", r.Method, r.URL.RequestURI())
				}
				if r.Header.Get("X-Request-ID") != "read-request" || r.Header.Get("X-Answer-Session-ID") != "fixture-session" {
					t.Error("lost authenticated request correlation")
				}
				w.WriteHeader(status)
				_, _ = w.Write(body)
			}))
			t.Cleanup(upstream.Close)
			f := newTeamReadWireFixture(t, upstream.URL, true, true)
			f.send(t, "read-request", bridgev2.Method_TEAM_READ, &bridgev2.TeamReadRequest{ProtocolVersion: 1, Resource: "instance", TeamId: 42})
			got, chunks := f.receiveJSON(t, "read-request", bridgev2.Method_TEAM_READ, status)
			if !bytes.Equal(got, body) || chunks < 2 {
				t.Fatalf("upstream body changed or was not chunked: bytes=%d chunks=%d", len(got), chunks)
			}
		})
	}
}

func TestTeamReadRejectsInvalidWireRequestsBeforeUpstream(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	t.Cleanup(upstream.Close)
	f := newTeamReadWireFixture(t, upstream.URL, true, true)
	valid := &bridgev2.TeamReadRequest{ProtocolVersion: 1, Resource: "instances"}
	unknown := proto.Clone(valid).(*bridgev2.TeamReadRequest)
	unknown.ProtoReflect().SetUnknown([]byte{0x78, 0x01})
	for _, test := range []struct {
		name     string
		request  *bridgev2.TeamReadRequest
		raw      []byte
		nonFinal bool
	}{
		{name: "unsupported_version", request: &bridgev2.TeamReadRequest{ProtocolVersion: 2, Resource: "instances"}},
		{name: "route_injection", request: &bridgev2.TeamReadRequest{ProtocolVersion: 1, Resource: "../instances"}},
		{name: "instance_without_id", request: &bridgev2.TeamReadRequest{ProtocolVersion: 1, Resource: "instance"}},
		{name: "list_with_id", request: &bridgev2.TeamReadRequest{ProtocolVersion: 1, Resource: "instances", TeamId: 42}},
		{name: "overflow_id", request: &bridgev2.TeamReadRequest{ProtocolVersion: 1, Resource: "instance", TeamId: uint64(math.MaxInt64) + 1}},
		{name: "unknown_field", request: unknown},
		{name: "malformed_protobuf", raw: []byte{0xff}},
		{name: "oversized_payload", raw: bytes.Repeat([]byte{0}, 1025)},
		{name: "incomplete_request", request: valid, nonFinal: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			payload := test.raw
			if test.request != nil {
				var err error
				payload, err = proto.Marshal(test.request)
				if err != nil {
					t.Fatal(err)
				}
			}
			f.sendRaw(t, "invalid-request", bridgev2.Method_TEAM_READ, payload, !test.nonFinal)
			body, _ := f.receiveJSON(t, "invalid-request", bridgev2.Method_TEAM_READ, 400)
			assertTeamReadError(t, body, "invalid-request", "team_read_invalid", false)
		})
	}
	if calls.Load() != 0 {
		t.Fatal("invalid request reached upstream")
	}
}

func TestTeamReadSlotsAreIndependentAndRejectDuplicateIDs(t *testing.T) {
	started := make(chan struct{}, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
	}))
	t.Cleanup(upstream.Close)
	f := newTeamReadWireFixture(t, upstream.URL, true, true)
	modelContext, modelCancel := context.WithCancel(context.Background())
	defer modelCancel()
	if !f.client.addCancel("model-request", modelCancel) {
		t.Fatal("could not fill model stream slot")
	}
	for index := 0; index < 4; index++ {
		f.send(t, fmt.Sprintf("read-request-%d", index), bridgev2.Method_TEAM_READ, &bridgev2.TeamReadRequest{ProtocolVersion: 1, Resource: "instances"})
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("model slot blocked independent team read")
		}
	}
	for _, test := range []struct {
		id, code  string
		status    int
		retryable bool
	}{
		{"extra-request", "team_read_busy", 429, true},
		{"model-request", "team_read_request_conflict", 409, false},
	} {
		f.send(t, test.id, bridgev2.Method_TEAM_READ, &bridgev2.TeamReadRequest{ProtocolVersion: 1, Resource: "instances"})
		body, _ := f.receiveJSON(t, test.id, bridgev2.Method_TEAM_READ, test.status)
		assertTeamReadError(t, body, test.id, test.code, test.retryable)
	}
	f.client.removeCancel("model-request")
	if f.client.addCancel("read-request-0", modelCancel) {
		t.Fatal("model request reused an active team request ID")
	}
	if !f.client.addCancel("model-request", modelCancel) {
		t.Fatal("team reads consumed model stream slot")
	}
	if modelContext.Err() != nil {
		t.Fatal("team admission changed active model context")
	}
}

func TestTeamReadRepeatedFramesPreserveOriginalResponse(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	body := []byte(`{"data":"` + strings.Repeat("original-response-", 1200) + `"}`)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			_, _ = w.Write(body)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(upstream.Close)
	f := newTeamReadWireFixture(t, upstream.URL, true, true)
	request := &bridgev2.TeamReadRequest{ProtocolVersion: 1, Resource: "instances"}
	f.send(t, "read-request", bridgev2.Method_TEAM_READ, request)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("original team read did not start")
	}
	// Neither a valid retransmission nor a malformed duplicate may terminate
	// the active request with a second response using the same wire identity.
	f.send(t, "read-request", bridgev2.Method_TEAM_READ, request)
	f.sendRaw(t, "read-request", bridgev2.Method_TEAM_READ, []byte{0xff}, true)
	f.send(t, "heartbeat-before", bridgev2.Method_SYSTEM_HEARTBEAT, &bridgev2.ClientHello{})
	frame, _ := f.receive(t)
	if frame.GetMethod() != bridgev2.Method_SYSTEM_ACK || frame.GetRequestId() != "heartbeat-before" {
		t.Fatalf("duplicate team frame generated an extra response: method=%v request=%q", frame.GetMethod(), frame.GetRequestId())
	}
	close(release)
	got, chunks := f.receiveJSON(t, "read-request", bridgev2.Method_TEAM_READ, 200)
	if !bytes.Equal(got, body) || chunks < 2 {
		t.Fatalf("duplicate request corrupted original response: bytes=%d chunks=%d", len(got), chunks)
	}
	f.send(t, "heartbeat-after", bridgev2.Method_SYSTEM_HEARTBEAT, &bridgev2.ClientHello{})
	frame, _ = f.receive(t)
	if frame.GetMethod() != bridgev2.Method_SYSTEM_ACK || frame.GetRequestId() != "heartbeat-after" {
		t.Fatalf("duplicate team frame left an extra response: method=%v request=%q", frame.GetMethod(), frame.GetRequestId())
	}
	if calls.Load() != 1 {
		t.Fatalf("duplicate frames reached upstream %d times", calls.Load())
	}
}

func TestTeamReadCancelStopsOnlyTheTargetRead(t *testing.T) {
	started, cancelled := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(cancelled)
	}))
	t.Cleanup(upstream.Close)
	f := newTeamReadWireFixture(t, upstream.URL, true, true)
	modelContext, modelCancel := context.WithCancel(context.Background())
	defer modelCancel()
	if !f.client.addCancel("model-request", modelCancel) {
		t.Fatal("could not register model request")
	}
	f.send(t, "read-request", bridgev2.Method_TEAM_READ, &bridgev2.TeamReadRequest{ProtocolVersion: 1, Resource: "instances"})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("team read did not start")
	}
	f.send(t, "cancel-request", bridgev2.Method_TEAM_READ_CANCEL, &bridgev2.CancelRequest{TargetRequestId: "read-request"})
	seen := map[string]bool{}
	for len(seen) < 2 {
		frame, payload := f.receive(t)
		event := &bridgev2.StreamEvent{}
		if err := proto.Unmarshal(payload, event); err != nil {
			t.Fatal(err)
		}
		if !frame.GetFinal() || seen[frame.GetRequestId()] {
			t.Fatal("duplicate or incomplete cancellation response")
		}
		switch frame.GetRequestId() {
		case "cancel-request":
			if frame.GetMethod() != bridgev2.Method_TEAM_READ_CANCEL || event.GetUpstreamStatus() != 202 || string(event.GetData()) != `{"cancel_requested":true}` {
				t.Fatalf("incorrect cancel acknowledgement: %v", event)
			}
		case "read-request":
			if frame.GetMethod() != bridgev2.Method_TEAM_READ || event.GetUpstreamStatus() != 499 {
				t.Fatalf("incorrect cancelled read status: %v", event)
			}
			assertTeamReadError(t, event.GetData(), "read-request", "team_read_cancelled", false)
		default:
			t.Fatalf("unexpected cancellation request id: %q", frame.GetRequestId())
		}
		seen[frame.GetRequestId()] = true
	}
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not reach upstream HTTP context")
	}
	if modelContext.Err() != nil {
		t.Fatal("team read cancellation cancelled a model request")
	}
	f.send(t, "cancel-model-request", bridgev2.Method_TEAM_READ_CANCEL, &bridgev2.CancelRequest{TargetRequestId: "model-request"})
	body, _ := f.receiveJSON(t, "cancel-model-request", bridgev2.Method_TEAM_READ_CANCEL, 404)
	assertTeamReadError(t, body, "cancel-model-request", "team_read_not_active", false)
	if modelContext.Err() != nil {
		t.Fatal("team cancel reached model cancellation map")
	}
}

func TestTeamReadDisconnectCancelsUpstream(t *testing.T) {
	started, cancelled := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(cancelled)
	}))
	t.Cleanup(upstream.Close)
	f := newTeamReadWireFixture(t, upstream.URL, true, true)
	f.send(t, "read-request", bridgev2.Method_TEAM_READ, &bridgev2.TeamReadRequest{ProtocolVersion: 1, Resource: "instances"})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("team read did not start")
	}
	if err := f.conn.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("disconnect did not cancel upstream HTTP context")
	}
	select {
	case <-f.client.done:
	case <-time.After(5 * time.Second):
		t.Fatal("websocket did not close")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if got := f.client.addTeamRead("late-request", cancel); got != "team_connection_closed" {
		t.Fatalf("closed connection accepted new read: %q", got)
	}
	if ctx.Err() != nil {
		t.Fatal("rejected admission unexpectedly owns caller context")
	}
}
