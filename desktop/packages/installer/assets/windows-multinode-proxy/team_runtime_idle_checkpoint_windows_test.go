//go:build windows

package main

import (
	"context"
	"strings"
	"testing"
)

func TestTeamRuntimeCheckpointIdleNotificationsDoNotInvalidateObservation(t *testing.T) {
	for _, mode := range []string{"networkIdle", "networkAlmostIdle", "firstPaint", "firstContentfulPaint", "firstMeaningfulPaint", "firstMeaningfulPaintCandidate", "init", "load", "unknown", "dom_mutation", "wrong_loader", "wrong_frame", "wrong_session", "idle_then_mutation"} {
		t.Run(mode, func(t *testing.T) {
			f, browser, ctx, _, manifest := runtimeFetchFixture(t)
			runtimeCheckpointConsumer(t, f, ctx, func(context.Context, teamRuntimeCDPEvent) error { return nil })
			for i, resource := range manifest.Resources {
				runtimeCheckpointLoadResource(t, f, browser, resource, i)
			}
			done := make(chan error, 1)
			go func() {
				_, err := f.MeasurementCheckpoint(ctx, func(context.Context) (string, error) {
					name, frame, loader := "networkIdle", "frameA", "loaderA"
					if !strings.Contains(mode, "_") {
						name = mode
					}
					if mode == "wrong_loader" {
						loader = "foreign"
					}
					if mode == "wrong_frame" {
						frame = "foreign"
					}
					event := runtimeFetchEvent("Page.lifecycleEvent", map[string]any{"name": name, "frameId": frame, "loaderId": loader})
					if mode == "wrong_session" {
						event.SessionID = "foreign"
					}
					if mode == "dom_mutation" {
						event = runtimeFetchEvent("DOM.attributeModified", map[string]any{})
					}
					runtimeCheckpointSend(t, browser, event)
					if mode == "idle_then_mutation" {
						runtimeCheckpointSend(t, browser, runtimeFetchEvent("DOM.attributeModified", map[string]any{}))
					}
					return strings.Repeat("d", 64), nil
				})
				done <- err
			}()
			for i := 0; i < 2; i++ {
				runtimeCheckpointFrameReply(t, browser, teamRuntimeCDPTestCommand(t, browser))
			}
			err := runtimeFetchCheckpointAwait(t, done)
			if mode == "networkIdle" || mode == "networkAlmostIdle" || strings.HasPrefix(mode, "first") {
				if err != nil {
					t.Fatal("idle notification invalidated stable content", err)
				}
			} else if err == nil {
				t.Fatal("content mutation or foreign milestone disappeared")
			}
		})
	}
}
