package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

type runtimeCheckpointAnswer struct {
	value teamRuntimeCDPFrameBoundary
	err   error
}

func runtimeCheckpointStart(client *teamRuntimeCDP, ctx context.Context) <-chan runtimeCheckpointAnswer {
	out := make(chan runtimeCheckpointAnswer, 1)
	go func() { v, e := client.synchronizeEvents(ctx, "pageA"); out <- runtimeCheckpointAnswer{v, e} }()
	return out
}
func runtimeCheckpointFrameReply(t *testing.T, browser *teamRuntimePipeCodec, cmd map[string]json.RawMessage) {
	t.Helper()
	if string(cmd["method"]) != `"Page.getFrameTree"` || string(cmd["params"]) != "{}" || string(cmd["sessionId"]) != `"pageA"` {
		t.Fatal("checkpoint is not fixed readonly command")
	}
	teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": cmd["id"], "sessionId": "pageA", "result": map[string]any{"frameTree": map[string]any{"frame": map[string]any{"id": "frameA", "loaderId": "loaderA", "url": teamRuntimeOrigin + "/index.html"}}}})
}
func runtimeCheckpointWait(t *testing.T, ch <-chan runtimeCheckpointAnswer) runtimeCheckpointAnswer {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("checkpoint did not finish")
		return runtimeCheckpointAnswer{}
	}
}
func runtimeCheckpointNotDone(t *testing.T, ch <-chan runtimeCheckpointAnswer) {
	t.Helper()
	select {
	case v := <-ch:
		t.Fatalf("checkpoint bypassed unhandled event: %+v", v)
	case <-time.After(20 * time.Millisecond):
	}
}

func TestTeamRuntimeCheckpointDequeueIsNotAcknowledgement(t *testing.T) {
	client, browser, ctx := teamRuntimeCDPTestConnection(t)
	done := runtimeCheckpointStart(client, ctx)
	command := teamRuntimeCDPTestCommand(t, browser)
	teamRuntimeCDPTestWrite(t, browser, map[string]any{"method": "Runtime.consoleAPICalled", "sessionId": "pageA", "params": map[string]any{"type": "debug", "args": []any{map[string]any{"type": "string", "value": "TEAM_FETCH_OBSERVATION_END"}}}})
	runtimeCheckpointFrameReply(t, browser, command)
	event, err := client.NextEvent(ctx)
	if err != nil {
		t.Fatal(err)
	}
	runtimeCheckpointNotDone(t, done)
	if err = client.AcknowledgeEvent(event); err != nil {
		t.Fatal(err)
	}
	v := runtimeCheckpointWait(t, done)
	if v.err != nil || v.value.Sequence != 1 || v.value.FrameID != "frameA" {
		t.Fatal(v)
	}
}

func TestTeamRuntimeCheckpointAllowsConsumerFulfillment(t *testing.T) {
	client, browser, ctx := teamRuntimeCDPTestConnection(t)
	done := runtimeCheckpointStart(client, ctx)
	command := teamRuntimeCDPTestCommand(t, browser)
	teamRuntimeCDPTestWrite(t, browser, map[string]any{"method": "Fetch.requestPaused", "sessionId": "pageA", "params": map[string]any{"requestId": "f1"}})
	runtimeCheckpointFrameReply(t, browser, command)
	event, err := client.NextEvent(ctx)
	if err != nil {
		t.Fatal(err)
	}
	worker := make(chan error, 1)
	go func() {
		_, e := client.Call(ctx, "pageA", "Fetch.fulfillRequest", json.RawMessage(`{"requestId":"f1","responseCode":200,"body":"b2s="}`))
		if e == nil {
			e = client.AcknowledgeEvent(event)
		}
		worker <- e
	}()
	fulfill := teamRuntimeCDPTestCommand(t, browser)
	runtimeCheckpointNotDone(t, done)
	teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": fulfill["id"], "sessionId": "pageA", "result": map[string]any{}})
	if err = runtimeFetchCheckpointAwait(t, worker); err != nil {
		t.Fatal(err)
	}
	if got := runtimeCheckpointWait(t, done); got.err != nil || got.value.Sequence != 1 {
		t.Fatal(got)
	}
}
func runtimeFetchCheckpointAwait(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case e := <-ch:
		return e
	case <-time.After(3 * time.Second):
		t.Fatal("consumer did not complete")
		return context.DeadlineExceeded
	}
}

func TestTeamRuntimeCheckpointRejectsInvalidAcknowledgements(t *testing.T) {
	for _, kind := range []string{"forged", "foreign", "duplicate", "out_of_order", "not_delivered"} {
		t.Run(kind, func(t *testing.T) {
			client, browser, ctx := teamRuntimeCDPTestConnection(t)
			teamRuntimeCDPTestWrite(t, browser, map[string]any{"method": "Page.loadEventFired", "sessionId": "pageA", "params": map[string]any{}})
			first, err := client.NextEvent(ctx)
			if err != nil {
				t.Fatal(err)
			}
			event := first
			switch kind {
			case "forged":
				event = teamRuntimeCDPEvent{Method: first.Method, SessionID: first.SessionID, Params: first.Params}
			case "foreign":
				event.owner = &teamRuntimeCDP{}
			case "duplicate":
				if client.AcknowledgeEvent(first) != nil {
					t.Fatal("first ACK failed")
				}
			case "out_of_order":
				teamRuntimeCDPTestWrite(t, browser, map[string]any{"method": "Page.loadEventFired", "sessionId": "pageA", "params": map[string]any{}})
				event, err = client.NextEvent(ctx)
				if err != nil {
					t.Fatal(err)
				}
			case "not_delivered":
				event.sequence++
			}
			if !errors.Is(client.AcknowledgeEvent(event), errTeamRuntimeCDP) || !errors.Is(client.Err(), errTeamRuntimeCDP) {
				t.Fatal("invalid ACK did not terminate")
			}
		})
	}
}

func TestTeamRuntimeCheckpointCancellationAndEOF(t *testing.T) {
	for _, eof := range []bool{false, true} {
		name := "cancel"
		if eof {
			name = "eof"
		}
		t.Run(name, func(t *testing.T) {
			client, browser, parent := teamRuntimeCDPTestConnection(t)
			ctx, cancel := context.WithCancel(parent)
			defer cancel()
			done := runtimeCheckpointStart(client, ctx)
			command := teamRuntimeCDPTestCommand(t, browser)
			teamRuntimeCDPTestWrite(t, browser, map[string]any{"method": "Page.loadEventFired", "sessionId": "pageA", "params": map[string]any{}})
			runtimeCheckpointFrameReply(t, browser, command)
			if _, err := client.NextEvent(ctx); err != nil {
				t.Fatal(err)
			}
			runtimeCheckpointNotDone(t, done)
			if eof {
				browser.w.(interface{ Close() error }).Close()
			} else {
				cancel()
			}
			got := runtimeCheckpointWait(t, done)
			want := error(context.Canceled)
			if eof {
				want = errTeamRuntimeCDPClosed
			}
			if !errors.Is(got.err, want) || got.value != (teamRuntimeCDPFrameBoundary{}) {
				t.Fatal("terminal stream became checkpoint", got)
			}
		})
	}
}

func TestTeamRuntimeCheckpointReplyBoundaryExcludesLaterEvents(t *testing.T) {
	client, browser, ctx := teamRuntimeCDPTestConnection(t)
	// Hold the prior event unacknowledged, deliver a response and a later event.
	// The response boundary must stay at 1 even after event 2 is in the queue.
	done := runtimeCheckpointStart(client, ctx)
	command := teamRuntimeCDPTestCommand(t, browser)
	for _, before := range []bool{true, false} {
		if !before {
			runtimeCheckpointFrameReply(t, browser, command)
		}
		teamRuntimeCDPTestWrite(t, browser, map[string]any{"method": "Page.loadEventFired", "sessionId": "pageA", "params": map[string]any{}})
	}
	first, err := client.NextEvent(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := client.NextEvent(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.sequence != 1 || second.sequence != 2 {
		t.Fatal("bad local event order")
	}
	if err = client.AcknowledgeEvent(first); err != nil {
		t.Fatal(err)
	}
	got := runtimeCheckpointWait(t, done)
	if got.err != nil || got.value.Sequence != 1 {
		t.Fatal("fence incorrectly chased future event", got)
	}
	if err = client.AcknowledgeEvent(second); err != nil {
		t.Fatal(err)
	}
}
