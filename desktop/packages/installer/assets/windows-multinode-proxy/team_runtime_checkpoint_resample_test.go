package main

import (
	"context"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func TestTeamRuntimeMeasurementCheckpointResample(t *testing.T) {
	for _, mode := range []string{"event_before", "event_after", "continuous_events", "resource", "authority", "frame", "pending", "regressed"} {
		t.Run(mode, func(t *testing.T) {
			dom := runtimeMeasurementDOM(t, "TEAM_OK")
			shot := runtimeMeasurementPNG(t, color.NRGBA{1, 2, 3, 255}, png.DefaultCompression)
			mock := &runtimeMeasurementMock{t: t, dom: [][]byte{dom, dom, dom, dom, dom, dom}, shots: [][]byte{shot, shot, shot}}
			calls := 0
			fence := runtimeMeasurementCheckpoint()
			fence.Revision = 2
			out, err := observeTeamRuntimeStable(context.Background(), mock, "capture_session", 64, 48, func(context.Context) (teamRuntimeMeasurementFence, error) {
				calls++
				at := 1
				if mode == "event_after" {
					at = 2
				}
				if calls == at || mode == "continuous_events" {
					before := teamRuntimeFetchCheckpoint{BindingDigest: fence.AuthorityDigest, ResourceDigest: fence.ResourceDigest, FrameID: "frame", LoaderID: "loader", EventSequence: 1}
					after := before
					after.EventSequence = 2
					if mode == "continuous_events" {
						before.EventSequence = uint64(calls)
						after.EventSequence = uint64(calls + 1)
					}
					switch mode {
					case "resource":
						after.ResourceDigest = strings.Repeat("d", 64)
					case "authority":
						after.BindingDigest = strings.Repeat("d", 64)
					case "frame":
						after.FrameID = "other"
					case "pending":
						after.PendingRequests = 1
					case "regressed":
						before.EventSequence = 3
					}
					before.MeasurementRevision = before.EventSequence
					after.MeasurementRevision = after.EventSequence
					return teamRuntimeMeasurementFence{}, &teamRuntimeCheckpointChanged{Before: before, After: after}
				}
				if mode == "event_after" && calls == 1 {
					first := fence
					first.Revision = 1
					return first, nil
				}
				return fence, nil
			})
			if mode == "event_before" || mode == "event_after" {
				if err != nil || out == nil || out.Samples != 3 {
					t.Fatalf("expected two fresh stable samples: out=%v err=%v", out, err)
				}
			} else if err == nil || out != nil {
				t.Fatal("invalid checkpoint was accepted")
			}
			if mode == "continuous_events" && calls != 3 {
				t.Fatal("sample budget changed", calls)
			}
		})
	}
}
