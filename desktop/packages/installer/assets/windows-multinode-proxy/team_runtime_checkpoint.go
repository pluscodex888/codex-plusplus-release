package main

import (
	"context"
	"encoding/json"
	"time"
)

type teamRuntimeFetchCheckpoint struct {
	BindingDigest, ResourceDigest, FrameID, LoaderID string
	EventSequence                                    uint64
	MeasurementRevision                              uint64
	PendingRequests, RequiredUnloaded                int
}

// Retain the two factual checkpoints for trusted diagnostics. Public wire
// errors remain the existing fixed code; no page content is included here.
type teamRuntimeCheckpointChanged struct {
	Before, After teamRuntimeFetchCheckpoint
	Events        []teamRuntimeCDPEventMarker
}

func (e *teamRuntimeCheckpointChanged) Error() string { return "team_runtime_fetch_checkpoint_changed" }
func (e *teamRuntimeCheckpointChanged) eventOnly() bool {
	before := e.Before
	before.EventSequence = e.After.EventSequence
	before.MeasurementRevision = e.After.MeasurementRevision
	return before == e.After && e.After.EventSequence > e.Before.EventSequence && e.After.PendingRequests == 0 && e.After.RequiredUnloaded == 0
}

// Run on the capture owner's ONE event-consumer goroutine. The supplied
// observer is compiled trusted code, never a model callback or page marker.
// Even events already handled by Fetch go to that observer before ACK; it owns
// the remaining Page/DOM/CSS/Runtime restrictions and observations.
func consumeTeamRuntimeCaptureEvents(ctx context.Context, cdp *teamRuntimeCDP, fetch *teamRuntimeFetch, observe func(context.Context, teamRuntimeCDPEvent) error) error {
	if ctx == nil || cdp == nil || fetch == nil || fetch.cdp != cdp || observe == nil {
		return runtimeFetchError("event_consumer")
	}
	for {
		event, err := cdp.NextEvent(ctx)
		if err != nil {
			cdp.fail(err)
			return err
		}
		if _, err = fetch.Handle(ctx, event); err == nil {
			err = observe(ctx, event)
		}
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			fetch.observeMeasurementEvent(event)
		}
		if err != nil {
			cdp.fail(err)
			return err
		}
		if err = cdp.AcknowledgeEvent(event); err != nil {
			return err
		}
	}
}

// Timing milestones report render/network progress; they are not mutations. They
// still pass the original consumer, validation and ACK barrier. Scope these
// exclusions to the authenticated page and current loader; every other
// event (including resource requests and changes that revert) advances revision.
func (f *teamRuntimeFetch) observeMeasurementEvent(event teamRuntimeCDPEvent) {
	if event.Method != "Page.lifecycleEvent" || event.owner != f.cdp || event.sequence == 0 {
		return
	}
	var v struct {
		Frame  string `json:"frameId"`
		Loader string `json:"loaderId"`
		Name   string `json:"name"`
	}
	if json.Unmarshal(event.Params, &v) != nil {
		return
	}
	switch v.Name {
	case "networkIdle", "networkAlmostIdle", "firstPaint", "firstContentfulPaint", "firstMeaningfulPaint", "firstMeaningfulPaintCandidate":
		// These are timing milestones. DOM/paint stability is still checked by
		// two complete pixel and DOM observations and all mutation events.
	default:
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if event.SessionID == f.session && v.Frame == f.frame && f.loader != "" && v.Loader == f.loader {
		f.idleNotifications++
	}
}

// An immutable point-in-time observation after a real protocol-response
// boundary and all received events are handled. This is not future-idleness.
// Pending counts include requests seen BEFORE any fulfill/finish counters move.
// The resource lease rechecks the original owner/root/epoch and all input files.
func (f *teamRuntimeFetch) SynchronizeSnapshot(ctx context.Context) (teamRuntimeFetchCheckpoint, error) {
	if ctx == nil {
		return teamRuntimeFetchCheckpoint{}, runtimeFetchError("context")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	// A late Fetch handler can hold f.mu while awaiting its CDP reply. Merely
	// checking ctx around Lock cannot bound that wait; interrupt the transport
	// at this checkpoint's own deadline so the handler releases the lock.
	stop := context.AfterFunc(ctx, func() { f.cdp.fail(ctx.Err()) })
	defer func() { stop(); cancel() }()
	frame, err := f.cdp.synchronizeEvents(ctx, f.session)
	if err != nil {
		return teamRuntimeFetchCheckpoint{}, err
	}
	for {
		if err = ctx.Err(); err != nil {
			f.cdp.fail(err)
			return teamRuntimeFetchCheckpoint{}, err
		}
		f.mu.Lock()
		rows, snapshotErr := f.snapshotLocked()
		if snapshotErr != nil {
			f.mu.Unlock()
			return teamRuntimeFetchCheckpoint{}, snapshotErr
		}
		index, pathErr := f.pathIndex(frame.URL)
		if pathErr != nil || f.frame != frame.FrameID || f.loader != frame.LoaderID || f.loader == "" || f.resources.manifest.Resources[index].ID != f.resources.manifest.EntryResourceID {
			err = f.fail(runtimeFetchError("checkpoint_frame"))
			f.mu.Unlock()
			return teamRuntimeFetchCheckpoint{}, err
		}
		out := teamRuntimeFetchCheckpoint{BindingDigest: f.resources.input.BindingDigest, FrameID: f.frame, LoaderID: f.loader}
		for _, request := range f.requests {
			if !request.finished {
				out.PendingRequests++
			}
		}
		for i, row := range rows {
			if f.resources.manifest.Resources[i].Required && row.Loaded == 0 {
				out.RequiredUnloaded++
			}
		}
		raw, marshalErr := json.Marshal(rows)
		if marshalErr != nil {
			f.mu.Unlock()
			return teamRuntimeFetchCheckpoint{}, runtimeFetchError("checkpoint_encoding")
		}
		out.ResourceDigest = teamNativeDigest(raw)
		// Lock order is always Fetch -> CDP. The read pump never takes Fetch.
		// If a later event arrived while verifying files, wait outside both locks
		// so its handler can fulfill the request and acknowledge completion.
		f.cdp.mu.Lock()
		sequence, acknowledged, streamErr := f.cdp.eventSequence, f.cdp.acknowledgedSequence, f.cdp.err
		idleNotifications := f.idleNotifications
		f.cdp.mu.Unlock()
		f.mu.Unlock()
		if streamErr != nil {
			return teamRuntimeFetchCheckpoint{}, streamErr
		}
		if err = ctx.Err(); err != nil {
			f.cdp.fail(err)
			return teamRuntimeFetchCheckpoint{}, err
		}
		if sequence == acknowledged {
			if idleNotifications > sequence {
				return teamRuntimeFetchCheckpoint{}, runtimeFetchError("checkpoint_revision")
			}
			out.EventSequence = sequence
			out.MeasurementRevision = sequence - idleNotifications
			return out, nil
		}
		if err = f.cdp.waitEvents(ctx, sequence); err != nil {
			return teamRuntimeFetchCheckpoint{}, err
		}
	}
}

// Builds the actual measurement guard from the owned Fetch/session and a
// trusted font-identity observation. Font observation must check real used
// fonts against the pinned font set; this component cannot infer it from CSS.
// Two event/resource boundaries surround that observation to catch new work.
func (f *teamRuntimeFetch) MeasurementCheckpoint(ctx context.Context, fontObservation func(context.Context) (string, error)) (teamRuntimeMeasurementFence, error) {
	if ctx == nil || fontObservation == nil {
		return teamRuntimeMeasurementFence{}, runtimeFetchError("checkpoint_input")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	before, err := f.SynchronizeSnapshot(ctx)
	if err != nil {
		return teamRuntimeMeasurementFence{}, err
	}
	if before.PendingRequests != 0 || before.RequiredUnloaded != 0 {
		return teamRuntimeMeasurementFence{}, runtimeFetchError("checkpoint_loading")
	}
	font, err := fontObservation(ctx)
	if err != nil {
		return teamRuntimeMeasurementFence{}, err
	}
	if !teamImageOperationKey(font) {
		return teamRuntimeMeasurementFence{}, runtimeFetchError("checkpoint_font")
	}
	after, err := f.SynchronizeSnapshot(ctx)
	if err != nil {
		return teamRuntimeMeasurementFence{}, err
	}
	comparison := before
	comparison.EventSequence = after.EventSequence
	if comparison != after {
		changed := &teamRuntimeCheckpointChanged{Before: before, After: after}
		f.cdp.mu.Lock()
		for _, event := range f.cdp.eventTrail {
			if event.Sequence > before.EventSequence && event.Sequence <= after.EventSequence {
				changed.Events = append(changed.Events, event)
			}
		}
		f.cdp.mu.Unlock()
		return teamRuntimeMeasurementFence{}, changed
	}
	if err = ctx.Err(); err != nil {
		return teamRuntimeMeasurementFence{}, err
	}
	if err = f.cdp.Err(); err != nil {
		return teamRuntimeMeasurementFence{}, err
	}
	return teamRuntimeMeasurementFence{AuthorityDigest: after.BindingDigest, ResourceDigest: after.ResourceDigest, FontDigest: font, Revision: after.MeasurementRevision, PendingRequests: after.PendingRequests}, nil
}
