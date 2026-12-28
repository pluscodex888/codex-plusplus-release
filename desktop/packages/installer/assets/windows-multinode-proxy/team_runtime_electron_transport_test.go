package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// Protocol fixtures only: these do not assert Electron/process availability.
type teamRuntimeElectronTestWire struct {
	in, out     chan []byte
	closed      chan struct{}
	once        sync.Once
	inputClosed bool
}

func (w *teamRuntimeElectronTestWire) ReadMessage() ([]byte, error) {
	select {
	case b := <-w.in:
		return b, nil
	case <-w.closed:
		return nil, io.EOF
	}
}
func (w *teamRuntimeElectronTestWire) WriteMessage(b []byte) error {
	select {
	case w.out <- append([]byte(nil), b...):
		return nil
	case <-w.closed:
		return io.ErrClosedPipe
	}
}
func (w *teamRuntimeElectronTestWire) Close() error {
	w.once.Do(func() { close(w.closed) })
	return nil
}
func (w *teamRuntimeElectronTestWire) CloseInput() error { w.inputClosed = true; return nil }
func runtimeElectronTestTransport(t *testing.T) (*teamRuntimeElectronTransport, *teamRuntimeElectronTestWire) {
	t.Helper()
	w := &teamRuntimeElectronTestWire{in: make(chan []byte, 8), out: make(chan []byte, 8), closed: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	a := teamRuntimeElectronAttachment{Profile: "internal-electron-capture/v1", Partition: "team-internal-capture-00000000-0000-4000-8000-000000000000", ContextID: "context", TargetID: "target", SessionID: "session", FrameID: "frame"}
	p, err := newTeamRuntimeElectronTransport(ctx, w, strings.Repeat("a", 64), a)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = w.Close() })
	return p, w
}
func runtimeElectronTestFrame(t *testing.T, p *teamRuntimeElectronTransport, sequence uint64, kind string, payload string) []byte {
	t.Helper()
	raw, err := json.Marshal(teamRuntimeElectronEnvelope{Schema: "team-runtime-electron-cdp/v1", OperationKey: p.key, Kind: kind,
		Sequence: sequence, TargetID: p.attachment.TargetID, SessionID: p.attachment.SessionID, Payload: json.RawMessage(payload)})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func TestTeamRuntimeElectronTransportOriginalCDP(t *testing.T) {
	p, w := runtimeElectronTestTransport(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cdp, err := newTeamRuntimeCDP(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	answer := make(chan error, 1)
	go func() {
		_, e := cdp.Call(ctx, "session", "Page.enable", []byte(`{}`))
		answer <- e
	}()
	var request teamRuntimeElectronEnvelope
	if err = json.Unmarshal(<-w.out, &request); err != nil || request.Kind != "command" || request.Sequence != 1 || request.TargetID != "target" {
		t.Fatalf("bad request: %+v %v", request, err)
	}
	w.in <- runtimeElectronTestFrame(t, p, 1, "message", `{"id":1,"sessionId":"session","result":{}}`)
	if err = <-answer; err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- cdp.Close() }()
	if err = json.Unmarshal(<-w.out, &request); err != nil || request.Kind != "close" || request.Sequence != 2 {
		t.Fatalf("bad close request: %+v %v", request, err)
	}
	w.in <- runtimeElectronTestFrame(t, p, 2, "closed", `{"web_contents_destroyed":true,"debugger_detached":true,"session_cleared":true}`)
	if err = <-closed; err != nil {
		t.Fatal(err)
	}
	if !p.proof {
		t.Fatal("missing actual host close proof")
	}
	if !w.inputClosed {
		t.Fatal("successful close did not half-close input")
	}
	select {
	case <-w.closed:
		t.Fatal("successful close forced process termination")
	default:
	}
}
func TestTeamRuntimeElectronTransportScopeAndReplay(t *testing.T) {
	for _, name := range []string{"operation", "target", "session", "sequence", "payload-session", "duplicate", "unsolicited-close"} {
		t.Run(name, func(t *testing.T) {
			p, w := runtimeElectronTestTransport(t)
			raw := runtimeElectronTestFrame(t, p, 1, "message", `{"id":1,"sessionId":"session","result":{}}`)
			switch name {
			case "operation":
				raw = []byte(strings.Replace(string(raw), p.key, strings.Repeat("b", 64), 1))
			case "target":
				raw = []byte(strings.Replace(string(raw), `"target_id":"target"`, `"target_id":"other"`, 1))
			case "session":
				raw = []byte(strings.Replace(string(raw), `"session_id":"session"`, `"session_id":"other"`, 1))
			case "sequence":
				raw = []byte(strings.Replace(string(raw), `"sequence":1`, `"sequence":2`, 1))
			case "payload-session":
				raw = []byte(strings.Replace(string(raw), `"sessionId":"session"`, `"sessionId":"other"`, 1))
			case "duplicate":
				raw = []byte(strings.Replace(string(raw), `"sequence":1`, `"sequence":1,"sequence":1`, 1))
			case "unsolicited-close":
				raw = runtimeElectronTestFrame(t, p, 1, "closed", `{"web_contents_destroyed":true,"debugger_detached":true,"session_cleared":true}`)
			}
			w.in <- raw
			if _, err := p.ReadMessage(); err == nil {
				t.Fatal("bad scope accepted")
			}
			if p.Close() == nil {
				t.Fatal("failure changed into proven closure")
			}
		})
	}
	t.Run("replay-after-valid", func(t *testing.T) {
		p, w := runtimeElectronTestTransport(t)
		raw := runtimeElectronTestFrame(t, p, 1, "message", `{"id":1,"sessionId":"session","result":{}}`)
		w.in <- raw
		if _, err := p.ReadMessage(); err != nil {
			t.Fatal(err)
		}
		w.in <- raw
		if _, err := p.ReadMessage(); err == nil {
			t.Fatal("replay accepted")
		}
	})
}
func TestTeamRuntimeElectronTransportCommands(t *testing.T) {
	p, w := runtimeElectronTestTransport(t)
	for _, raw := range []string{
		`{"id":1,"method":"Target.createBrowserContext","params":{},"sessionId":"session"}`,
		`{"id":1,"method":"Runtime.evaluate","params":{"expression":"1"},"sessionId":"session"}`,
		`{"id":1,"method":"Fetch.continueRequest","params":{},"sessionId":"session"}`,
		`{"id":1,"method":"Page.enable","params":{},"sessionId":"other"}`,
		`{"id":1,"method":"Page.enable","params":{}}`,
		`{"id":1,"method":"Page.enable","params":{},"sessionId":"session","extra":true}`,
	} {
		if p.WriteMessage([]byte(raw)) == nil {
			t.Fatal("unowned command accepted", raw)
		}
	}
	if len(w.out) != 0 {
		t.Fatal("rejected command reached host")
	}
}
func TestTeamRuntimeElectronTransportCloseUnknown(t *testing.T) {
	p, w := runtimeElectronTestTransport(t)
	closed := make(chan error, 1)
	go func() { closed <- p.Close() }()
	<-w.out
	w.in <- runtimeElectronTestFrame(t, p, 1, "closed", `{"web_contents_destroyed":true,"debugger_detached":true,"session_cleared":false}`)
	if err := <-closed; err == nil || !strings.Contains(err.Error(), "close_proof") {
		t.Fatal("incomplete closure accepted", err)
	}
	if p.proof {
		t.Fatal("false closure proof")
	}
}
func TestTeamRuntimeElectronTransportDeadlineInterrupts(t *testing.T) {
	w := &teamRuntimeElectronTestWire{in: make(chan []byte), out: make(chan []byte), closed: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	a := teamRuntimeElectronAttachment{Profile: "internal-electron-capture/v1", Partition: "team-internal-capture-test", ContextID: "c", TargetID: "t", SessionID: "s", FrameID: "f"}
	p, err := newTeamRuntimeElectronTransport(ctx, w, strings.Repeat("a", 64), a)
	if err != nil {
		t.Fatal(err)
	}
	write := make(chan error, 1)
	go func() { write <- p.WriteMessage([]byte(`{"id":1,"method":"Page.enable","params":{},"sessionId":"s"}`)) }()
	if _, err = p.ReadMessage(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("read not interrupted by deadline", err)
	}
	select {
	case err = <-write:
		if err == nil {
			t.Fatal("write succeeded after deadline")
		}
	case <-time.After(time.Second):
		t.Fatal("write remained blocked")
	}
	if p.Close() == nil {
		t.Fatal("deadline became proven target closure")
	}
}

func TestTeamRuntimeElectronTransportRendererIdentity(t *testing.T) {
	for _, mode := range []string{"valid", "wrong-request", "wrong-target", "extra-field", "canceled", "blocked-write"} {
		t.Run(mode, func(t *testing.T) {
			p, w := runtimeElectronTestTransport(t)
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			if mode == "blocked-write" {
				w.out = make(chan []byte)
			}
			result := make(chan error, 1)
			go func() {
				identity, err := p.RendererIdentity(ctx)
				if err == nil && (identity.PID != 123 || identity.WebContentsID != 7 || identity.TargetID != "target") {
					err = errors.New("wrong renderer identity")
				}
				result <- err
			}()
			if mode == "blocked-write" {
				cancel()
			} else {
				var request teamRuntimeElectronEnvelope
				if err := json.Unmarshal(<-w.out, &request); err != nil || request.Kind != "renderer_identity" || string(request.Payload) != `{"request":1}` {
					t.Fatal(request, err)
				}
				if mode == "canceled" {
					cancel()
				} else {
					raw := `{"request":1,"identity":{"pid":123,"webContentsId":7,"targetId":"target"}}`
					switch mode {
					case "wrong-request":
						raw = strings.Replace(raw, `"request":1`, `"request":2`, 1)
					case "wrong-target":
						raw = strings.Replace(raw, `"targetId":"target"`, `"targetId":"other"`, 1)
					case "extra-field":
						raw = strings.Replace(raw, `"pid":123`, `"pid":123,"secret":1`, 1)
					}
					w.in <- runtimeElectronTestFrame(t, p, 1, "renderer_identity", raw)
				}
			}
			select {
			case err := <-result:
				if (err == nil) != (mode == "valid") {
					t.Fatal("identity acceptance", mode, err)
				}
			case <-time.After(time.Second):
				t.Fatal("identity request did not terminate")
			}
			if mode == "valid" {
				w.in <- runtimeElectronTestFrame(t, p, 2, "renderer_identity", `{"request":1,"identity":{"pid":123,"webContentsId":7,"targetId":"target"}}`)
				if _, err := p.ReadMessage(); err == nil {
					t.Fatal("duplicate private identity accepted")
				}
			}
		})
	}
}
