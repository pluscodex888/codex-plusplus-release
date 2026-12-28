//go:build windows

package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func runtimeCheckpointSend(t *testing.T, browser *teamRuntimePipeCodec, e teamRuntimeCDPEvent) {
	t.Helper()
	teamRuntimeCDPTestWrite(t, browser, map[string]any{"method": e.Method, "sessionId": e.SessionID, "params": e.Params})
}
func runtimeCheckpointSnapshot(t *testing.T, f *teamRuntimeFetch, browser *teamRuntimePipeCodec, ctx context.Context) (teamRuntimeFetchCheckpoint, error) {
	t.Helper()
	type reply struct {
		v   teamRuntimeFetchCheckpoint
		err error
	}
	ch := make(chan reply, 1)
	go func() { v, e := f.SynchronizeSnapshot(ctx); ch <- reply{v, e} }()
	cmd := teamRuntimeCDPTestCommand(t, browser)
	runtimeCheckpointFrameReply(t, browser, cmd)
	select {
	case r := <-ch:
		return r.v, r.err
	case <-ctx.Done():
		t.Fatal("snapshot stuck", ctx.Err())
		return teamRuntimeFetchCheckpoint{}, ctx.Err()
	}
}
func runtimeCheckpointConsumer(t *testing.T, f *teamRuntimeFetch, ctx context.Context, observer func(context.Context, teamRuntimeCDPEvent) error) {
	t.Helper()
	events, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- consumeTeamRuntimeCaptureEvents(events, f.cdp, f, observer) }()
	t.Cleanup(func() {
		cancel()
		_ = f.cdp.Close()
		if e := runtimeFetchCheckpointAwait(t, done); e == nil {
			t.Error("consumer should end on cancellation/closure")
		}
	})
}
func TestTeamRuntimeCheckpointRealFilePendingAndCompleted(t *testing.T) {
	f, browser, ctx, _, m := runtimeFetchFixture(t)
	runtimeCheckpointConsumer(t, f, ctx, func(context.Context, teamRuntimeCDPEvent) error { return nil })
	var final teamRuntimeFetchCheckpoint
	for i, r := range m.Resources {
		runtimeCheckpointSend(t, browser, runtimeFetchEvent("Network.requestWillBeSent", runtimeFetchRequestParams(r, i, false)))
		pending, err := runtimeCheckpointSnapshot(t, f, browser, ctx)
		if err != nil || pending.PendingRequests != 1 {
			t.Fatal("new unfulfilled request not pending", pending, err)
		}
		runtimeCheckpointSend(t, browser, runtimeFetchEvent("Fetch.requestPaused", runtimeFetchRequestParams(r, i, true)))
		cmd := teamRuntimeCDPTestCommand(t, browser)
		if string(cmd["method"]) != `"Fetch.fulfillRequest"` {
			t.Fatal("wrong resource command")
		}
		teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": cmd["id"], "sessionId": "pageA", "result": map[string]any{}})
		served, err := runtimeCheckpointSnapshot(t, f, browser, ctx)
		if err != nil || served.PendingRequests != 1 || served.EventSequence <= pending.EventSequence {
			t.Fatal("fulfilled request became idle", served, err)
		}
		runtimeCheckpointSend(t, browser, runtimeFetchResponse(r, i))
		runtimeCheckpointSend(t, browser, runtimeFetchEvent("Network.loadingFinished", map[string]any{"requestId": "net." + strconv.Itoa(i)}))
		final, err = runtimeCheckpointSnapshot(t, f, browser, ctx)
		if err != nil || final.PendingRequests != 0 || final.EventSequence <= served.EventSequence || final.ResourceDigest == served.ResourceDigest {
			t.Fatal("completed facts lost", final, err)
		}
	}
	if final.RequiredUnloaded != 0 {
		t.Fatal("required resource not observed")
	}
	// Two synchronized boundaries bracket the trusted font callback; no page
	// provided marker or ready bit participates in the guard.
	type result struct {
		v   teamRuntimeMeasurementFence
		err error
	}
	ch := make(chan result, 1)
	go func() {
		v, e := f.MeasurementCheckpoint(ctx, func(context.Context) (string, error) { return strings.Repeat("d", 64), nil })
		ch <- result{v, e}
	}()
	for i := 0; i < 2; i++ {
		runtimeCheckpointFrameReply(t, browser, teamRuntimeCDPTestCommand(t, browser))
	}
	got := <-ch
	if got.err != nil || got.v.Revision != final.EventSequence || got.v.ResourceDigest != final.ResourceDigest || got.v.FontDigest != strings.Repeat("d", 64) {
		t.Fatal(got)
	}
}

func TestTeamRuntimeCheckpointObserverFailureIsTerminal(t *testing.T) {
	f, browser, ctx, _, m := runtimeFetchFixture(t)
	want := errors.New("test_observer_rejected")
	done := make(chan error, 1)
	go func() {
		done <- consumeTeamRuntimeCaptureEvents(ctx, f.cdp, f, func(context.Context, teamRuntimeCDPEvent) error { return want })
	}()
	runtimeCheckpointSend(t, browser, runtimeFetchEvent("Network.requestWillBeSent", runtimeFetchRequestParams(m.Resources[0], 0, false)))
	if err := runtimeFetchCheckpointAwait(t, done); !errors.Is(err, want) {
		t.Fatal(err)
	}
	f.cdp.mu.Lock()
	ack := f.cdp.acknowledgedSequence
	f.cdp.mu.Unlock()
	if ack != 0 || !errors.Is(f.cdp.Err(), want) {
		t.Fatal("failed event acknowledged")
	}
}

func TestTeamRuntimeCheckpointConsumerCancellationStopsParent(t *testing.T) {
	f, _, parent, _, _ := runtimeFetchFixture(t)
	consumer, cancel := context.WithCancel(parent)
	done := make(chan error, 1)
	go func() {
		done <- consumeTeamRuntimeCaptureEvents(consumer, f.cdp, f, func(context.Context, teamRuntimeCDPEvent) error { return nil })
	}()
	cancel()
	if err := runtimeFetchCheckpointAwait(t, done); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !errors.Is(f.cdp.Err(), context.Canceled) {
		t.Fatal("consumer exited while transport remained healthy")
	}
	if value, err := f.SynchronizeSnapshot(parent); err == nil || value != (teamRuntimeFetchCheckpoint{}) {
		t.Fatal("parent captured after sole consumer ended", value, err)
	}
}

func TestTeamRuntimeCheckpointDeadlineInterruptsLateFulfillment(t *testing.T) {
	f, browser, parent, _, m := runtimeFetchFixture(t)
	// The initial request was accepted; the response boundary itself has no
	// unacknowledged event. A NEW pause arrives after that boundary.
	runtimeFetchNetwork(t, f, parent, m.Resources[0], 0)
	runtimeCheckpointConsumer(t, f, parent, func(context.Context, teamRuntimeCDPEvent) error { return nil })
	ctx, cancel := context.WithTimeout(parent, 300*time.Millisecond)
	defer cancel()
	f.mu.Lock()
	locked := true
	defer func() {
		if locked {
			f.mu.Unlock()
		}
	}()
	done := make(chan error, 1)
	go func() { _, e := f.SynchronizeSnapshot(ctx); done <- e }()
	runtimeCheckpointFrameReply(t, browser, teamRuntimeCDPTestCommand(t, browser))
	runtimeCheckpointSend(t, browser, runtimeFetchEvent("Fetch.requestPaused", runtimeFetchRequestParams(m.Resources[0], 0, true)))
	// A second real pipe response proves the late event has entered the read
	// pump before releasing Fetch's lock. It cannot be passed over as future.
	barrier := make(chan error, 1)
	go func() { _, e := f.cdp.Call(parent, "", "Browser.getVersion", []byte(`{}`)); barrier <- e }()
	cmd := teamRuntimeCDPTestCommand(t, browser)
	teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": cmd["id"], "result": map[string]any{}})
	if e := runtimeFetchCheckpointAwait(t, barrier); e != nil {
		t.Fatal(e)
	}
	f.mu.Unlock()
	locked = false
	fulfill := teamRuntimeCDPTestCommand(t, browser)
	if string(fulfill["method"]) != `"Fetch.fulfillRequest"` {
		t.Fatal("late event did not enter fulfillment")
	}
	// Intentionally withhold this reply. Parent/consumer remain alive; only
	// the short checkpoint context may interrupt the shared transport.
	if e := runtimeFetchCheckpointAwait(t, done); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("checkpoint exceeded its own deadline", e)
	}
	if !errors.Is(f.cdp.Err(), context.DeadlineExceeded) {
		t.Fatal("timeout did not terminate in-flight fulfill")
	}
}

func TestTeamRuntimeCheckpointRejectsWrongFrameAndMissingResources(t *testing.T) {
	for _, kind := range []string{"frame", "loader", "url", "required"} {
		t.Run(kind, func(t *testing.T) {
			f, browser, ctx, _, m := runtimeFetchFixture(t)
			runtimeCheckpointConsumer(t, f, ctx, func(context.Context, teamRuntimeCDPEvent) error { return nil })
			runtimeCheckpointSend(t, browser, runtimeFetchEvent("Network.requestWillBeSent", runtimeFetchRequestParams(m.Resources[0], 0, false)))
			ch := make(chan error, 1)
			go func() {
				_, e := f.MeasurementCheckpoint(ctx, func(context.Context) (string, error) {
					t.Error("font callback ran before resources complete")
					return strings.Repeat("a", 64), nil
				})
				ch <- e
			}()
			cmd := teamRuntimeCDPTestCommand(t, browser)
			frame, loader, url := "frameA", "loaderA", teamRuntimeOrigin+"/index.html"
			switch kind {
			case "frame":
				frame = "other"
			case "loader":
				loader = "other"
			case "url":
				url = teamRuntimeOrigin + "/wrong"
			}
			teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": cmd["id"], "sessionId": "pageA", "result": map[string]any{"frameTree": map[string]any{"frame": map[string]any{"id": frame, "loaderId": loader, "url": url}}}})
			if err := runtimeFetchCheckpointAwait(t, ch); err == nil {
				t.Fatal("invalid checkpoint accepted")
			}
		})
	}
}

func runtimeCheckpointLoadResource(t *testing.T, f *teamRuntimeFetch, browser *teamRuntimePipeCodec, r runtimeCandidateResource, index int) {
	t.Helper()
	runtimeCheckpointSend(t, browser, runtimeFetchEvent("Network.requestWillBeSent", runtimeFetchRequestParams(r, index, false)))
	runtimeCheckpointSend(t, browser, runtimeFetchEvent("Fetch.requestPaused", runtimeFetchRequestParams(r, index, true)))
	cmd := teamRuntimeCDPTestCommand(t, browser)
	if string(cmd["method"]) != `"Fetch.fulfillRequest"` {
		t.Fatal("wrong resource command")
	}
	teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": cmd["id"], "sessionId": "pageA", "result": map[string]any{}})
	runtimeCheckpointSend(t, browser, runtimeFetchResponse(r, index))
	runtimeCheckpointSend(t, browser, runtimeFetchEvent("Network.loadingFinished", map[string]any{"requestId": "net." + strconv.Itoa(index)}))
}

func TestTeamRuntimeCheckpointRequiredMissingWithoutPending(t *testing.T) {
	f, browser, ctx, _, m := runtimeFetchFixture(t)
	runtimeCheckpointConsumer(t, f, ctx, func(context.Context, teamRuntimeCDPEvent) error { return nil })
	runtimeCheckpointLoadResource(t, f, browser, m.Resources[0], 0)
	v, err := runtimeCheckpointSnapshot(t, f, browser, ctx)
	if err != nil || v.PendingRequests != 0 || v.RequiredUnloaded == 0 {
		t.Fatal("fixture did not isolate missing required resource", v, err)
	}
	done := make(chan error, 1)
	go func() {
		_, e := f.MeasurementCheckpoint(ctx, func(context.Context) (string, error) {
			t.Error("font callback ran with unloaded required resources")
			return strings.Repeat("d", 64), nil
		})
		done <- e
	}()
	runtimeCheckpointFrameReply(t, browser, teamRuntimeCDPTestCommand(t, browser))
	if e := runtimeFetchCheckpointAwait(t, done); e == nil || e.Error() != "team_runtime_fetch_checkpoint_loading" {
		t.Fatal(e)
	}
}

func TestTeamRuntimeCheckpointFontObservationCannotHideEvents(t *testing.T) {
	f, browser, ctx, _, m := runtimeFetchFixture(t)
	runtimeCheckpointConsumer(t, f, ctx, func(context.Context, teamRuntimeCDPEvent) error { return nil })
	for i, r := range m.Resources {
		runtimeCheckpointLoadResource(t, f, browser, r, i)
	}
	done := make(chan error, 1)
	go func() {
		_, e := f.MeasurementCheckpoint(ctx, func(context.Context) (string, error) {
			// Simulate candidate activity while the trusted font reader awaits CDP.
			runtimeCheckpointSend(t, browser, runtimeFetchEvent("Runtime.consoleAPICalled", map[string]any{"type": "debug", "args": []any{}}))
			return strings.Repeat("d", 64), nil
		})
		done <- e
	}()
	for i := 0; i < 2; i++ {
		runtimeCheckpointFrameReply(t, browser, teamRuntimeCDPTestCommand(t, browser))
	}
	if e := runtimeFetchCheckpointAwait(t, done); e == nil || e.Error() != "team_runtime_fetch_checkpoint_changed" {
		t.Fatal("activity during font read disappeared", e)
	}
}
