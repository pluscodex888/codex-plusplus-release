//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"testing"
	"time"
)

// This is an in-process protocol/real-resource-lease test, NOT browser evidence.
// It exercises the existing sole event consumer, Page.MeasureText, original
// Fetch checkpoints, two-sample sampler and production evidence formatter.
func TestTeamRuntimeTextPageConsumerAndPublicationEvidence(t *testing.T) {
	f, browser, ctx, _, manifest := runtimeFetchFixture(t)
	loads, err := newTeamRuntimeFontLoads(f)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := parseCandidateBinding([]byte(f.resources.input.BindingBody))
	if err != nil {
		t.Fatal(err)
	}
	spec, err := parseRuntimeCaptureSpec([]byte(b.Spec.Body))
	if err != nil {
		t.Fatal(err)
	}
	p := &teamRuntimePage{cdp: f.cdp, fetch: f, fontLoads: loads, session: f.session, frame: f.frame, entry: teamRuntimeOrigin + "/index.html", width: int(spec.Viewport.WidthCSS * spec.Viewport.DPR), height: int(spec.Viewport.HeightCSS * spec.Viewport.DPR), changed: make(chan struct{}, 1)}
	consumer := make(chan error, 1)
	go func() { consumer <- consumeTeamRuntimeCaptureEvents(ctx, f.cdp, f, p.observe) }()
	defer func() {
		f.Close()
		select {
		case <-consumer:
		case <-time.After(time.Second):
			t.Error("consumer did not close")
		}
	}()
	for i, r := range manifest.Resources {
		teamRuntimeCDPTestWrite(t, browser, map[string]any{"method": "Network.requestWillBeSent", "sessionId": p.session, "params": runtimeFetchRequestParams(r, i, false)})
		teamRuntimeCDPTestWrite(t, browser, map[string]any{"method": "Fetch.requestPaused", "sessionId": p.session, "params": runtimeFetchRequestParams(r, i, true)})
		cmd := teamRuntimeCDPTestCommand(t, browser)
		if string(cmd["method"]) != `"Fetch.fulfillRequest"` {
			t.Fatal("not original Fetch", cmd)
		}
		teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": cmd["id"], "sessionId": p.session, "result": map[string]any{}})
		reply := runtimeFetchResponse(r, i)
		teamRuntimeCDPTestWrite(t, browser, map[string]any{"method": reply.Method, "sessionId": p.session, "params": reply.Params})
		teamRuntimeCDPTestWrite(t, browser, map[string]any{"method": "Network.loadingFinished", "sessionId": p.session, "params": map[string]any{"requestId": "net." + strconv.Itoa(i), "timestamp": 1.25, "encodedDataLength": int64(r.SizeBytes) + 100}})
		if r.Kind == "font" {
			e := runtimeFontLoadEvent(f, 1, teamRuntimeOrigin+r.RequestPath)
			teamRuntimeCDPTestWrite(t, browser, map[string]any{"method": e.Method, "sessionId": p.session, "params": e.Params})
		}
	}
	v, _ := runtimeTextFixture(t)
	ss := v["strings"].([]any)
	ss[0] = p.entry
	ss[2] = p.frame
	dom := runtimeMeasurementJSON(t, v)
	var pixels bytes.Buffer
	if err = png.Encode(&pixels, image.NewNRGBA(image.Rect(0, 0, p.width, p.height))); err != nil {
		t.Fatal(err)
	}
	type answer struct {
		m   *teamRuntimeStableObservation
		err error
	}
	done := make(chan answer, 1)
	go func() { m, e := p.MeasureText(ctx); done <- answer{m, e} }()
	shots, fonts, boundaries := 0, 0, 0
	// Three handle warm-up commands plus eleven commands per stable sample.
	for i := 0; i < 25; i++ {
		cmd := teamRuntimeCDPTestCommand(t, browser)
		var method string
		_ = json.Unmarshal(cmd["method"], &method)
		var result any
		switch method {
		case "DOMSnapshot.captureSnapshot":
			result = json.RawMessage(dom)
		case "DOM.getDocument":
			result = map[string]any{"root": map[string]any{"nodeId": 1}}
		case "DOM.pushNodesByBackendIdsToFrontend":
			if string(cmd["params"]) != `{"backendNodeIds":[11]}` {
				t.Fatal("wrong actual text mapping")
			}
			result = map[string]any{"nodeIds": []int{41}}
		case "CSS.getPlatformFontsForNode":
			fonts++
			if string(cmd["params"]) != `{"nodeId":41}` {
				t.Fatal("wrong text font query")
			}
			raw, _ := runtimeTextRead(ctx, 41)
			result = raw
		case "Page.getFrameTree":
			boundaries++
			result = map[string]any{"frameTree": map[string]any{"frame": map[string]any{"id": p.frame, "loaderId": "loaderA", "url": p.entry}}}
		case "Page.captureScreenshot":
			shots++
			result = map[string]any{"data": base64.StdEncoding.EncodeToString(pixels.Bytes())}
		default:
			t.Fatal("unexpected owner command", method)
		}
		teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": cmd["id"], "sessionId": p.session, "result": result})
	}
	var got answer
	select {
	case got = <-done:
	case <-time.After(time.Second):
		t.Fatal("MeasureText did not complete")
	}
	if got.err != nil || got.m == nil {
		t.Fatal(got.err)
	}
	if shots != 2 || fonts != 4 || boundaries != 8 || got.m.Text == nil || len(got.m.Text.Runs) != 1 || len(got.m.Text.FontLoads) != 1 {
		t.Fatalf("consumer path not used: %d/%d/%d %+v", shots, fonts, boundaries, got.m.Text)
	}
	if got.m.Text.FontProvenance != "inconclusive" || got.m.Text.FontLoads[0].State != "browser_load_and_resource_observed" {
		t.Fatal("font load became identity proof")
	}
	loaded, err := f.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	out, err := runtimeCapturePageOutput(teamRuntimeCaptureCommand{}, spec, teamRuntimeCaptureEnvironment{}, got.m, loaded)
	if err != nil {
		t.Fatal(err)
	}
	var evidence map[string]json.RawMessage
	if json.Unmarshal(out.Evidence, &evidence) != nil || len(evidence["text_observation"]) == 0 || len(evidence["observation_requirements"]) == 0 {
		t.Fatal("actual facts not persisted")
	}
	got.m.Text.Runs[0].DOMText = "forged"
	if _, err = runtimeCapturePageOutput(teamRuntimeCaptureCommand{}, spec, teamRuntimeCaptureEnvironment{}, got.m, loaded); err == nil {
		t.Fatal("formatter accepted modified observations")
	}
}

func TestTeamRuntimeTextCaptureRetainsInconclusiveEvidence(t *testing.T) {
	v, s := runtimeTextFixture(t)
	raw := runtimeMeasurementJSON(t, v)
	shot := runtimeMeasurementPNG(t, color.NRGBA{R: 17, A: 255}, png.BestSpeed)
	client := &runtimeMeasurementMock{t: t, dom: [][]byte{raw, raw, raw, raw}, shots: [][]byte{shot, shot}}
	var observed *teamRuntimeTextEvidence
	fontSHA := teamNativeDigest([]byte("unit-test-resource-identity"))
	measured, err := observeTeamRuntimeStable(context.Background(), client, "capture_session", 64, 48, func(ctx context.Context) (teamRuntimeMeasurementFence, error) {
		var e error
		observed, e = observeTeamRuntimeText(ctx, raw, s, runtimeTextRead)
		if e == nil {
			e = observed.bindFontLoads([]teamRuntimeFontLoad{{Sequence: 1, Family: "Declared", PlatformFamily: "Observed Family", ResourceID: "font", ResourceSHA256: fontSHA, ResourceIndex: 0, Served: 1, Loaded: 1, State: "browser_load_and_resource_observed"}})
		}
		f := runtimeMeasurementCheckpoint()
		if e == nil {
			f.FontDigest = observed.FontObservationSHA256
		}
		return f, e
	})
	if err != nil {
		t.Fatal(err)
	}
	measured.Text = observed
	out, err := runtimeCapturePageOutput(teamRuntimeCaptureCommand{}, s, teamRuntimeCaptureEnvironment{}, measured, nil)
	if err != nil || out == nil || !bytes.Equal(out.Observation.PNG, shot) {
		t.Fatal("inconclusive provenance erased completed capture", err)
	}
	var e struct {
		Font       string                  `json:"font_provenance"`
		Acceptance string                  `json:"visual_acceptance"`
		Text       teamRuntimeTextEvidence `json:"text_observation"`
		Coverage   map[string]string       `json:"coverage"`
	}
	if json.Unmarshal(out.Evidence, &e) != nil || e.Font != "inconclusive" || e.Acceptance != "not_evaluated" || e.Coverage["capture"] != "complete" || len(e.Text.Runs) != 1 || len(e.Text.Gaps) == 0 || len(e.Text.FontLoads) != 1 || e.Text.FontLoads[0].ResourceSHA256 != fontSHA {
		t.Fatal("actual evidence or limits lost")
	}
	for _, field := range []string{"font", "visual"} {
		t.Run(field, func(t *testing.T) {
			observed.FontProvenance = "inconclusive"
			observed.VisualAcceptance = "not_evaluated"
			if field == "font" {
				observed.FontProvenance = "complete"
			} else {
				observed.VisualAcceptance = "passed"
			}
			// Even a caller that recomputes the digest cannot promote this observer's
			// supported inconclusive/not_evaluated outcomes into acceptance.
			if err := observed.bindFontLoads(observed.FontLoads); err != nil {
				t.Fatal(err)
			}
			measured.Fence.FontDigest = observed.FontObservationSHA256
			if _, err := runtimeCapturePageOutput(teamRuntimeCaptureCommand{}, s, teamRuntimeCaptureEnvironment{}, measured, nil); err == nil {
				t.Fatal("unimplemented acceptance promoted")
			}
		})
	}
}
