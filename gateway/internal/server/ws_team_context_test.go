package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"answergata/internal/relayclient"
	bridgev2 "answergata/proto/bridge/v2"
	"google.golang.org/protobuf/proto"
)

const contextRunID = "0123456789abcdef0123456789abcdef"

func newTeamContextWireFixture(t *testing.T, baseURL string, enabled, offered bool) *teamReadWireFixture {
	return newTeamWireFixture(t, baseURL, true, enabled, true, offered)
}
func contextRequest(action string) *bridgev2.TeamControlRequest {
	r := &bridgev2.TeamControlRequest{ProtocolVersion: 1, Action: action}
	if action == "run_get" || action == "run_events" || action == "run_cancel" || action == "grant_issue" {
		r.RunId = contextRunID
	}
	if action != "run_get" && action != "run_events" {
		r.Body = []byte("{}")
	}
	return r
}

func TestTeamControlWireRequiresEnableAndNegotiation(t *testing.T) {
	for _, tc := range []struct {
		name             string
		enabled, offered bool
		status           int
		code             string
	}{
		{"disabled", false, true, 503, "team_context_disabled"}, {"not_negotiated", true, false, 409, "team_protocol_not_negotiated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
			defer upstream.Close()
			f := newTeamContextWireFixture(t, upstream.URL, tc.enabled, tc.offered)
			f.send(t, "context-request", bridgev2.Method_TEAM_CONTROL, contextRequest("run_start"))
			body, _ := f.receiveJSON(t, "context-request", bridgev2.Method_TEAM_CONTROL, tc.status)
			assertTeamReadError(t, body, "context-request", tc.code, false)
			if calls.Load() != 0 {
				t.Fatal("disabled control reached upstream")
			}
			f.send(t, "heartbeat-request", bridgev2.Method_SYSTEM_HEARTBEAT, &bridgev2.ClientHello{})
			frame, _ := f.receive(t)
			if frame.GetMethod() != bridgev2.Method_SYSTEM_ACK {
				t.Fatal("control error disrupted connection")
			}
		})
	}
}

func TestTeamProjectMetadataNegotiatesAndUsesMetadataRoutesWithoutFullContext(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/api/team/projects/list" || r.Header.Get("X-AiOpenTool-Team-Protocol") != relayclient.TeamContextCapability {
			t.Errorf("unexpected metadata route %s %s", r.Method, r.URL.RequestURI())
		}
		_, _ = io.WriteString(w, `{"success":true,"data":{"projects":[]}}`)
	}))
	defer upstream.Close()
	f := newTeamContextWireFixture(t, upstream.URL, true, false)
	f.send(t, "metadata-hello", bridgev2.Method_SYSTEM_HELLO, &bridgev2.ClientHello{
		DeviceId: f.session.DeviceID, Platform: f.session.Platform,
		Capabilities: []string{relayclient.TeamProjectMetadataCapability},
	})
	frame, payload := f.receive(t)
	if frame.GetMethod() != bridgev2.Method_SYSTEM_HELLO {
		t.Fatalf("unexpected metadata hello method: %v", frame.GetMethod())
	}
	serverHello := &bridgev2.ServerHello{}
	if err := proto.Unmarshal(payload, serverHello); err != nil {
		t.Fatal(err)
	}
	if !hasCapability(serverHello.GetCapabilities(), relayclient.TeamProjectMetadataCapability) || hasCapability(serverHello.GetCapabilities(), relayclient.TeamContextCapability) {
		t.Fatalf("metadata negotiation=%v full context negotiation=%v", hasCapability(serverHello.GetCapabilities(), relayclient.TeamProjectMetadataCapability), hasCapability(serverHello.GetCapabilities(), relayclient.TeamContextCapability))
	}
	f.send(t, "metadata-request", bridgev2.Method_TEAM_CONTROL, &bridgev2.TeamControlRequest{ProtocolVersion: 1, Action: "project_list", Body: []byte(`{"cursor":"","limit":20}`)})
	body, _ := f.receiveJSON(t, "metadata-request", bridgev2.Method_TEAM_CONTROL, http.StatusOK)
	if string(body) != `{"success":true,"data":{"projects":[]}}` || calls.Load() != 1 {
		t.Fatalf("metadata response=%q calls=%d", body, calls.Load())
	}
}

func TestTeamProjectMetadataDoesNotNegotiateWhenTeamContextDisabled(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("disabled metadata reached upstream") }))
	defer upstream.Close()
	f := newTeamContextWireFixture(t, upstream.URL, false, false)
	f.send(t, "metadata-hello-disabled", bridgev2.Method_SYSTEM_HELLO, &bridgev2.ClientHello{
		DeviceId: f.session.DeviceID, Platform: f.session.Platform,
		Capabilities: []string{relayclient.TeamProjectMetadataCapability},
	})
	frame, payload := f.receive(t)
	if frame.GetMethod() != bridgev2.Method_SYSTEM_HELLO {
		t.Fatalf("unexpected disabled hello method: %v", frame.GetMethod())
	}
	serverHello := &bridgev2.ServerHello{}
	if err := proto.Unmarshal(payload, serverHello); err != nil {
		t.Fatal(err)
	}
	if hasCapability(serverHello.GetCapabilities(), relayclient.TeamProjectMetadataCapability) {
		t.Fatal("metadata capability advertised while team context disabled")
	}
	f.send(t, "metadata-request-disabled", bridgev2.Method_TEAM_CONTROL, &bridgev2.TeamControlRequest{ProtocolVersion: 1, Action: "project_list", Body: []byte(`{"cursor":"","limit":20}`)})
	body, _ := f.receiveJSON(t, "metadata-request-disabled", bridgev2.Method_TEAM_CONTROL, http.StatusServiceUnavailable)
	assertTeamReadError(t, body, "metadata-request-disabled", "team_context_disabled", false)
}

func TestTeamControlWirePreservesBodyStatusAndChunks(t *testing.T) {
	want := []byte(`{"error":{"code":"context_conflict"},"opaque":"` + strings.Repeat("x", 32000) + `"}`)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/team/runs" || r.Header.Get("Authorization") != "Bearer fixture-relay-key" || r.Header.Get("X-AiOpenTool-Team-Protocol") != relayclient.TeamContextCapability {
			t.Errorf("unexpected upstream %s %s", r.Method, r.URL)
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != "{\n\"exact\":true}" {
			t.Error("body changed")
		}
		w.WriteHeader(409)
		_, _ = w.Write(want)
	}))
	defer upstream.Close()
	f := newTeamContextWireFixture(t, upstream.URL, true, true)
	request := contextRequest("run_start")
	request.Body = []byte("{\n\"exact\":true}")
	f.send(t, "context-request", bridgev2.Method_TEAM_CONTROL, request)
	body, chunks := f.receiveJSON(t, "context-request", bridgev2.Method_TEAM_CONTROL, 409)
	if !bytes.Equal(body, want) || chunks < 2 {
		t.Fatalf("body/chunks mismatch bytes=%d chunks=%d", len(body), chunks)
	}
}

func TestTeamControlWireRejectsMalformedOrUnknownRequiredSemantics(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer upstream.Close()
	f := newTeamContextWireFixture(t, upstream.URL, true, true)
	requests := []*bridgev2.TeamControlRequest{contextRequest("run_start"), contextRequest("run_get"), contextRequest("run_events"), contextRequest("run_start")}
	requests[0].ProtocolVersion = 2
	requests[1].Body = []byte("{}")
	requests[2].AfterSequence = math.MaxUint64
	requests[3].ProtoReflect().SetUnknown([]byte{0x40, 0x01})
	for i, request := range requests {
		id := fmt.Sprintf("invalid-request-%d", i)
		f.send(t, id, bridgev2.Method_TEAM_CONTROL, request)
		body, _ := f.receiveJSON(t, id, bridgev2.Method_TEAM_CONTROL, 400)
		assertTeamReadError(t, body, id, "team_control_invalid", false)
	}
	raw, _ := proto.Marshal(contextRequest("run_start"))
	f.sendRaw(t, "nonfinal-request", bridgev2.Method_TEAM_CONTROL, raw, false)
	f.receiveJSON(t, "nonfinal-request", bridgev2.Method_TEAM_CONTROL, 400)
	if calls.Load() != 0 {
		t.Fatal("invalid request reached upstream")
	}
}

func TestTeamControlWireBodyBoundaryAndOldMethodFrameLimit(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		if len(body) != relayclient.MaxTeamControlBodyBytes {
			t.Errorf("body bytes=%d", len(body))
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer upstream.Close()
	f := newTeamContextWireFixture(t, upstream.URL, true, true)
	request := contextRequest("run_start")
	request.Body = bytes.Repeat([]byte("x"), relayclient.MaxTeamControlBodyBytes)
	f.send(t, "boundary-request", bridgev2.Method_TEAM_CONTROL, request)
	f.receiveJSON(t, "boundary-request", bridgev2.Method_TEAM_CONTROL, 200)
	request.Body = append(request.Body, 'x')
	f.send(t, "oversize-request", bridgev2.Method_TEAM_CONTROL, request)
	f.receiveJSON(t, "oversize-request", bridgev2.Method_TEAM_CONTROL, 400)
	if calls.Load() != 1 {
		t.Fatal("oversize body reached upstream")
	}
	// Negotiated 82's larger budget cannot be borrowed by any existing method.
	f.sendRaw(t, "old-method-large", bridgev2.Method_MODEL_LIST, bytes.Repeat([]byte("x"), f.client.server.cfg.MaxFrameBytes+1), true)
	_ = f.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := f.conn.ReadMessage(); err == nil {
		t.Fatal("old method borrowed team control frame budget")
	}
}

func TestTeamControlWireDuplicateActiveFramesDoNotCorruptOriginalFinal(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		close(started)
		<-release
		_, _ = io.WriteString(w, `{"original":true}`)
	}))
	defer upstream.Close()
	f := newTeamContextWireFixture(t, upstream.URL, true, true)
	f.send(t, "duplicate-request", bridgev2.Method_TEAM_CONTROL, contextRequest("run_get"))
	<-started
	f.sendRaw(t, "duplicate-request", bridgev2.Method_TEAM_CONTROL, []byte{0xff}, true)
	f.send(t, "heartbeat-request", bridgev2.Method_SYSTEM_HEARTBEAT, &bridgev2.ClientHello{})
	frame, _ := f.receive(t)
	if frame.GetMethod() != bridgev2.Method_SYSTEM_ACK {
		t.Fatal("duplicate emitted a conflicting response")
	}
	close(release)
	body, _ := f.receiveJSON(t, "duplicate-request", bridgev2.Method_TEAM_CONTROL, 200)
	if string(body) != `{"original":true}` || calls.Load() != 1 {
		t.Fatal("duplicate changed original request")
	}
}

func TestTeamControlObservationSlotsReserveBusinessCancelAndIgnoreModelSlot(t *testing.T) {
	started := make(chan struct{}, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/cancel") {
			w.WriteHeader(202)
			_, _ = io.WriteString(w, `{"stop_accepted":true}`)
			return
		}
		started <- struct{}{}
		<-r.Context().Done()
	}))
	defer upstream.Close()
	f := newTeamContextWireFixture(t, upstream.URL, true, true)
	if !f.client.addCancel("model-slot-owned", func() {}) {
		t.Fatal("could not seed ordinary model slot")
	}
	for i := 0; i < 4; i++ {
		f.send(t, fmt.Sprintf("observation-%d", i), bridgev2.Method_TEAM_CONTROL, contextRequest("run_events"))
		<-started
	}
	f.send(t, "observation-full", bridgev2.Method_TEAM_CONTROL, contextRequest("run_events"))
	body, _ := f.receiveJSON(t, "observation-full", bridgev2.Method_TEAM_CONTROL, 429)
	assertTeamReadError(t, body, "observation-full", "team_control_busy", true)
	f.send(t, "business-cancel", bridgev2.Method_TEAM_CONTROL, contextRequest("run_cancel"))
	f.receiveJSON(t, "business-cancel", bridgev2.Method_TEAM_CONTROL, 202)
	// Closing this socket cancels only its outstanding HTTP observations.
	_ = f.conn.Close()
}

func TestTeamControlCancelIsConnectionLocalAndNotBusinessCancel(t *testing.T) {
	started := make(chan struct{}, 1)
	var businessCancels atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/cancel") {
			businessCancels.Add(1)
		}
		started <- struct{}{}
		<-r.Context().Done()
	}))
	defer upstream.Close()
	f := newTeamContextWireFixture(t, upstream.URL, true, true)
	other := newTeamContextWireFixture(t, upstream.URL, true, true)
	f.send(t, "observed-request", bridgev2.Method_TEAM_CONTROL, contextRequest("run_events"))
	<-started
	other.send(t, "foreign-cancel", bridgev2.Method_TEAM_CONTROL_CANCEL, &bridgev2.CancelRequest{TargetRequestId: "observed-request"})
	other.receiveJSON(t, "foreign-cancel", bridgev2.Method_TEAM_CONTROL_CANCEL, 404)
	f.send(t, "local-cancel", bridgev2.Method_TEAM_CONTROL_CANCEL, &bridgev2.CancelRequest{TargetRequestId: "observed-request"})
	seen := map[string]int{}
	for len(seen) < 2 {
		frame, payload := f.receive(t)
		event := &bridgev2.StreamEvent{}
		if proto.Unmarshal(payload, event) != nil {
			t.Fatal("bad event")
		}
		if !frame.GetFinal() {
			t.Fatal("unexpected split small error")
		}
		seen[frame.GetRequestId()] = int(event.GetUpstreamStatus())
	}
	if seen["local-cancel"] != 202 || seen["observed-request"] != 499 || businessCancels.Load() != 0 {
		t.Fatalf("cancel results=%v business=%d", seen, businessCancels.Load())
	}
}

func TestTeamControlIdentityConflictsWithModelAndReadWithoutCancellingThem(t *testing.T) {
	c := &wsClient{done: make(chan struct{}), cancels: map[string]context.CancelFunc{"model-request": func() {}}, teamReadCancels: map[string]context.CancelFunc{"read-request": func() {}}}
	for _, id := range []string{"model-request", "read-request"} {
		if code := c.addTeamControl(id, "run_get", func() {}); code != "team_control_request_conflict" {
			t.Fatal(code)
		}
	}
	if code := c.addTeamControl("control-request", "run_get", func() {}); code != "" {
		t.Fatal(code)
	}
	if code := c.addTeamRead("control-request", func() {}); code != "team_read_request_conflict" {
		t.Fatal(code)
	}
	if c.addCancel("control-request", func() {}) {
		t.Fatal("model stole control request ID")
	}
}

func TestTeamCatalogHeaderOnlyAfterEnabledBidirectionalHello(t *testing.T) {
	for _, tc := range []struct{ enabled, offered bool }{{false, false}, {false, true}, {true, false}, {true, true}} {
		t.Run(fmt.Sprint(tc), func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				want := ""
				if tc.enabled && tc.offered {
					want = relayclient.TeamContextCapability
				}
				if r.Header.Get("X-AiOpenTool-Team-Protocol") != want {
					t.Errorf("header=%q want=%q", r.Header.Get("X-AiOpenTool-Team-Protocol"), want)
				}
				_, _ = io.WriteString(w, `{"data":[{"id":"physical-model"}]}`)
			}))
			defer upstream.Close()
			f := newTeamContextWireFixture(t, upstream.URL, tc.enabled, tc.offered)
			f.send(t, "catalog-request", bridgev2.Method_MODEL_LIST, &bridgev2.ModelRequest{})
			frame, payload := f.receive(t)
			event := &bridgev2.StreamEvent{}
			_ = proto.Unmarshal(payload, event)
			if frame.GetMethod() != bridgev2.Method_MODEL_LIST || event.GetEventType() != "models" || event.GetUpstreamStatus() != 200 {
				t.Fatal("ordinary catalog behavior changed")
			}
		})
	}
}

func TestTeamControlStoppedFeatureRetainsPreviouslyNegotiatedCancel(t *testing.T) {
	var businessCancels atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/cancel") {
			businessCancels.Add(1)
		}
		w.WriteHeader(202)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer upstream.Close()
	f := newTeamContextWireFixture(t, upstream.URL, true, true)
	f.client.server.cfg.TeamContextEnabled = false
	f.send(t, "closed-start", bridgev2.Method_TEAM_CONTROL, contextRequest("run_start"))
	f.receiveJSON(t, "closed-start", bridgev2.Method_TEAM_CONTROL, 503)
	for _, action := range []string{"run_get", "run_events", "run_cancel", "operation_result", "run_reconcile", "role_result", "handoff_ack"} {
		request := contextRequest(action)
		request.RunId = contextRunID
		if action == "handoff_ack" {
			request.CandidateId = contextRunID
		}
		f.send(t, "recovery-"+action, bridgev2.Method_TEAM_CONTROL, request)
		f.receiveJSON(t, "recovery-"+action, bridgev2.Method_TEAM_CONTROL, 202)
	}
	for _, action := range []string{"grant_issue", "operation_admit"} {
		request := contextRequest(action)
		request.RunId = contextRunID
		f.send(t, "blocked-"+action, bridgev2.Method_TEAM_CONTROL, request)
		f.receiveJSON(t, "blocked-"+action, bridgev2.Method_TEAM_CONTROL, 503)
	}
	if businessCancels.Load() != 1 {
		t.Fatal("existing stop was blocked")
	}
}
