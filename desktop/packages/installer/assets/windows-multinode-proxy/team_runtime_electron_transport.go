package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"
)

// Private host assembly only. This adapter is deliberately not selected by an
// environment variable, model argument, CLI switch or installed factory. It
// consumes an already authenticated, exclusively owned Electron attachment;
// it cannot manufacture Target.createBrowserContext/attach events.
type teamRuntimeElectronAttachment struct {
	Profile, Partition, ContextID, TargetID, SessionID, FrameID string
}

type teamRuntimeElectronEnvelope struct {
	Schema       string          `json:"schema"`
	OperationKey string          `json:"operation_key"`
	Kind         string          `json:"kind"`
	Sequence     uint64          `json:"sequence"`
	TargetID     string          `json:"target_id"`
	SessionID    string          `json:"session_id"`
	Payload      json.RawMessage `json:"payload"`
}

type teamRuntimeElectronCloseProof struct {
	WebContentsDestroyed bool `json:"web_contents_destroyed"`
	DebuggerDetached     bool `json:"debugger_detached"`
	SessionCleared       bool `json:"session_cleared"`
}

// Private host observation, not a Chromium/model CDP command. Native code must
// authenticate PID against its held Job, image and process creation identity.
type teamRuntimeElectronRendererIdentity struct {
	PID           uint32 `json:"pid"`
	WebContentsID int    `json:"webContentsId"`
	TargetID      string `json:"targetId"`
}

type teamRuntimeElectronTransport struct {
	base            teamRuntimeCDPTransport
	attachment      teamRuntimeElectronAttachment
	key             string
	mu              sync.Mutex
	writeMu         sync.Mutex
	closing         bool
	proof           bool
	err             error
	written         uint64
	received        uint64
	bytes           int64
	done            chan struct{}
	messages        chan []byte
	once            sync.Once
	closeOnce       sync.Once
	rendererRequest uint64
	rendererPending chan teamRuntimeElectronRendererIdentity
}

func runtimeElectronError(code string) error {
	return errors.New("team_runtime_electron_transport_" + code)
}

func newTeamRuntimeElectronTransport(ctx context.Context, base teamRuntimeCDPTransport, key string, a teamRuntimeElectronAttachment) (*teamRuntimeElectronTransport, error) {
	if ctx == nil || ctx.Err() != nil || base == nil || !teamImageOperationKey(key) || a.Profile != "internal-electron-capture/v1" ||
		!strings.HasPrefix(a.Partition, "team-internal-capture-") || len(a.Partition) > 128 {
		return nil, runtimeElectronError("input")
	}
	for _, id := range []string{a.ContextID, a.TargetID, a.SessionID, a.FrameID} {
		if !teamRuntimeCDPToken(id, false) {
			return nil, runtimeElectronError("attachment")
		}
	}
	deadline, bounded := ctx.Deadline()
	if !bounded || time.Until(deadline) > 120*time.Second {
		return nil, runtimeElectronError("deadline")
	}
	t := &teamRuntimeElectronTransport{base: base, attachment: a, key: key, done: make(chan struct{}), messages: make(chan []byte, 64)}
	go t.read()
	go func() {
		select {
		case <-ctx.Done():
			t.finish(ctx.Err())
		case <-t.done:
		}
	}()
	return t, nil
}

func (t *teamRuntimeElectronTransport) finish(err error) {
	t.once.Do(func() {
		if err == nil {
			// A proven host close is followed by input EOF, not forced process
			// termination. The native owner still verifies actual exit and Job zero.
			if input, ok := t.base.(interface{ CloseInput() error }); ok {
				err = input.CloseInput()
			} else {
				err = runtimeElectronError("input_halfclose_unavailable")
			}
		}
		t.mu.Lock()
		t.err = err
		t.mu.Unlock()
		close(t.done)
		// The supplied private transport must interrupt both reads and writes.
		// Closing bytes alone never creates a target-destruction proof.
		if err != nil {
			_ = t.base.Close()
		}
	})
}

func (t *teamRuntimeElectronTransport) failure() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err != nil {
		return t.err
	}
	return io.EOF
}

func (t *teamRuntimeElectronTransport) read() {
	for {
		raw, err := t.base.ReadMessage()
		if err != nil {
			t.finish(err)
			return
		}
		var frame teamRuntimeElectronEnvelope
		if len(raw) > 90*1024*1024 || !teamRuntimePipeJSON(raw) || json.Unmarshal(raw, &frame) != nil {
			t.finish(runtimeElectronError("frame"))
			return
		}
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(raw, &fields)
		if len(fields) != 7 || frame.Schema != "team-runtime-electron-cdp/v1" || frame.OperationKey != t.key ||
			frame.TargetID != t.attachment.TargetID || frame.SessionID != t.attachment.SessionID || frame.Sequence != t.received+1 || frame.Sequence > 32768 {
			t.finish(runtimeElectronError("scope_or_sequence"))
			return
		}
		t.received++
		t.bytes += int64(len(raw))
		if t.bytes > 256*1024*1024 {
			t.finish(runtimeElectronError("budget"))
			return
		}
		if frame.Kind == "renderer_identity" {
			var reply struct {
				Request  uint64                              `json:"request"`
				Identity teamRuntimeElectronRendererIdentity `json:"identity"`
			}
			var shape map[string]json.RawMessage
			var identityShape map[string]json.RawMessage
			if json.Unmarshal(frame.Payload, &reply) != nil || json.Unmarshal(frame.Payload, &shape) != nil || len(shape) != 2 ||
				json.Unmarshal(shape["identity"], &identityShape) != nil || len(identityShape) != 3 || reply.Identity.PID == 0 ||
				reply.Identity.WebContentsID < 1 || reply.Identity.TargetID != t.attachment.TargetID {
				t.finish(runtimeElectronError("renderer_identity_shape"))
				return
			}
			t.mu.Lock()
			pending := t.rendererPending
			valid := pending != nil && !t.closing && reply.Request == t.rendererRequest
			if valid {
				t.rendererPending = nil
			}
			t.mu.Unlock()
			if !valid {
				t.finish(runtimeElectronError("renderer_identity_unsolicited"))
				return
			}
			pending <- reply.Identity
			continue
		}
		if frame.Kind == "closed" {
			var proof teamRuntimeElectronCloseProof
			var shape map[string]json.RawMessage
			if json.Unmarshal(frame.Payload, &proof) != nil || json.Unmarshal(frame.Payload, &shape) != nil || len(shape) != 3 ||
				!proof.WebContentsDestroyed || !proof.DebuggerDetached || !proof.SessionCleared {
				t.finish(runtimeElectronError("close_proof"))
				return
			}
			t.mu.Lock()
			requested := t.closing
			t.proof = requested
			t.mu.Unlock()
			if !requested {
				t.finish(runtimeElectronError("unsolicited_close"))
			} else {
				t.finish(nil)
			}
			return
		}
		var payload map[string]json.RawMessage
		var session string
		if frame.Kind != "message" || json.Unmarshal(frame.Payload, &payload) != nil || json.Unmarshal(payload["sessionId"], &session) != nil || session != t.attachment.SessionID {
			t.finish(runtimeElectronError("message_scope"))
			return
		}
		// The original CDP client validates request IDs, duplicate keys, reply
		// shape, event ordering and the original page/Fetch restrictions.
		select {
		case t.messages <- frame.Payload:
		default:
			t.finish(runtimeElectronError("event_budget"))
			return
		}
	}
}

func (t *teamRuntimeElectronTransport) ReadMessage() ([]byte, error) {
	select {
	case <-t.done:
		return nil, t.failure()
	default:
	}
	select {
	case raw := <-t.messages:
		return raw, nil
	case <-t.done:
		return nil, t.failure()
	}
}

func (t *teamRuntimeElectronTransport) write(kind string, raw []byte) error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	t.mu.Lock()
	closing := t.closing
	t.mu.Unlock()
	if kind != "close" && closing {
		return runtimeElectronError("closed")
	}
	select {
	case <-t.done:
		return t.failure()
	default:
	}
	t.written++
	if t.written > 8193 {
		return runtimeElectronError("command_budget")
	}
	frame, err := json.Marshal(teamRuntimeElectronEnvelope{Schema: "team-runtime-electron-cdp/v1", OperationKey: t.key, Kind: kind,
		Sequence: t.written, TargetID: t.attachment.TargetID, SessionID: t.attachment.SessionID, Payload: raw})
	if err == nil {
		err = t.base.WriteMessage(frame)
	}
	if err != nil {
		t.finish(err)
	}
	return err
}

func (t *teamRuntimeElectronTransport) RendererIdentity(ctx context.Context) (teamRuntimeElectronRendererIdentity, error) {
	var zero teamRuntimeElectronRendererIdentity
	if ctx == nil || ctx.Err() != nil {
		return zero, runtimeElectronError("renderer_identity_context")
	}
	deadline, bounded := ctx.Deadline()
	if !bounded || time.Until(deadline) <= 0 || time.Until(deadline) > 120*time.Second {
		return zero, runtimeElectronError("renderer_identity_deadline")
	}
	t.mu.Lock()
	if t.closing || t.rendererPending != nil || t.rendererRequest >= 4 {
		t.mu.Unlock()
		return zero, runtimeElectronError("renderer_identity_busy_or_budget")
	}
	t.rendererRequest++
	request := t.rendererRequest
	result := make(chan teamRuntimeElectronRendererIdentity, 1)
	t.rendererPending = result
	t.mu.Unlock()
	// The supplied context owns this exact transport/process, not a detached
	// goroutine. Cancellation interrupts a stalled pipe write as well as read.
	stop := context.AfterFunc(ctx, func() { t.finish(ctx.Err()) })
	defer stop()
	raw, _ := json.Marshal(map[string]uint64{"request": request})
	if err := t.write("renderer_identity", raw); err != nil {
		return zero, err
	}
	select {
	case identity := <-result:
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		select {
		case <-t.done:
			return zero, t.failure()
		default:
		}
		return identity, nil
	case <-t.done:
		return zero, t.failure()
	case <-ctx.Done():
		t.finish(ctx.Err())
		return zero, ctx.Err()
	}
}

func (t *teamRuntimeElectronTransport) WriteMessage(raw []byte) error {
	t.mu.Lock()
	closing := t.closing
	t.mu.Unlock()
	if closing {
		return runtimeElectronError("closed")
	}
	var c struct {
		ID      uint64          `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
		Session string          `json:"sessionId"`
	}
	var shape map[string]json.RawMessage
	if len(raw) > 24*1024*1024 || !teamRuntimePipeJSON(raw) || json.Unmarshal(raw, &c) != nil || json.Unmarshal(raw, &shape) != nil || len(shape) != 4 ||
		c.ID == 0 || c.ID > 8192 || c.Session != t.attachment.SessionID || !teamRuntimeCDPToken(c.Method, true) || len(c.Params) == 0 || c.Params[0] != '{' {
		return runtimeElectronError("command_scope")
	}
	// Host independently checks the exact parameter shapes and resource bytes.
	switch c.Method {
	case "Page.enable", "DOM.enable", "CSS.enable", "Runtime.enable", "Inspector.enable", "Network.enable", "Page.getFrameTree",
		"DOMSnapshot.captureSnapshot", "DOM.getDocument", "DOM.pushNodesByBackendIdsToFrontend", "DOM.querySelector", "DOM.querySelectorAll", "DOM.describeNode", "CSS.getPlatformFontsForNode",
		"Target.setAutoAttach", "Page.setInterceptFileChooserDialog", "Page.setLifecycleEventsEnabled", "Emulation.setDeviceMetricsOverride",
		"Emulation.setLocaleOverride", "Emulation.setTimezoneOverride", "Emulation.setEmulatedMedia", "Network.setCacheDisabled", "Network.setBypassServiceWorker",
		"Fetch.enable", "Fetch.fulfillRequest", "Page.navigate", "Page.captureScreenshot":
	default:
		return runtimeElectronError("command_forbidden")
	}
	return t.write("command", raw)
}

func (t *teamRuntimeElectronTransport) Close() error {
	t.closeOnce.Do(func() {
		t.mu.Lock()
		t.closing = true
		t.mu.Unlock()
		go func() { _ = t.write("close", []byte(`{}`)) }()
		go func() {
			timer := time.NewTimer(2 * time.Second)
			defer timer.Stop()
			select {
			case <-t.done:
			case <-timer.C:
				t.finish(runtimeElectronError("close_unknown"))
			}
		}()
	})
	<-t.done
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err != nil {
		return t.err
	}
	if !t.proof {
		return runtimeElectronError("close_unknown")
	}
	return nil
}
