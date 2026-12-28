//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func runtimeFetchFixture(t *testing.T) (*teamRuntimeFetch, *teamRuntimePipeCodec, context.Context, teamRuntimeResourcesInput, runtimeCandidateManifest) {
	t.Helper()
	in, m := runtimeResourcesFixture(t)
	cdp, browser, ctx := teamRuntimeCDPTestConnection(t)
	resources, err := openTeamRuntimeResources(ctx, in, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	f, err := newTeamRuntimeFetch(ctx, cdp, resources, "pageA", "frameA")
	if err != nil {
		resources.Close()
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	done := make(chan error, 1)
	go func() { done <- f.Enable(ctx) }()
	methods := []string{"Network.enable", "Network.setCacheDisabled", "Network.setBypassServiceWorker", "Fetch.enable"}
	for _, method := range methods {
		cmd := teamRuntimeCDPTestCommand(t, browser)
		if string(cmd["method"]) != strconv.Quote(method) || string(cmd["sessionId"]) != `"pageA"` {
			t.Fatal("wrong fixed setup", string(cmd["method"]))
		}
		if method == "Fetch.enable" && (!bytes.Contains(cmd["params"], []byte(`"requestStage":"Request"`)) || !bytes.Contains(cmd["params"], []byte(`"handleAuthRequests":true`))) {
			t.Fatal("not request stage/all auth")
		}
		teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": cmd["id"], "sessionId": "pageA", "result": map[string]any{}})
	}
	if err = runtimeFetchAwait(t, done); err != nil {
		t.Fatal(err)
	}
	return f, browser, ctx, in, m
}

func runtimeFetchAwait(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("resource supply stuck")
		return errors.New("timeout")
	}
}

func runtimeFetchEvent(method string, params any) teamRuntimeCDPEvent {
	raw, _ := json.Marshal(params)
	return teamRuntimeCDPEvent{Method: method, SessionID: "pageA", Params: raw}
}

func runtimeFetchRequestParams(resource runtimeCandidateResource, index int, fetch bool) map[string]any {
	kind := map[string]string{"document": "Document", "stylesheet": "Stylesheet", "script": "Script", "fixture": "Fetch", "image": "Image", "font": "Font"}[resource.Kind]
	network := "net." + strconv.Itoa(index)
	m := map[string]any{"frameId": "frameA", "requestId": network, "loaderId": "loaderA", "request": map[string]any{"url": teamRuntimeOrigin + resource.RequestPath, "method": "GET", "headers": map[string]any{}}, "type": kind}
	if fetch {
		m["requestId"] = "fetch." + strconv.Itoa(index)
		m["networkId"] = network
		m["resourceType"] = kind
		delete(m, "type")
		delete(m, "loaderId")
	}
	return m
}

func runtimeFetchNetwork(t *testing.T, f *teamRuntimeFetch, ctx context.Context, r runtimeCandidateResource, index int) {
	t.Helper()
	handled, err := f.Handle(ctx, runtimeFetchEvent("Network.requestWillBeSent", runtimeFetchRequestParams(r, index, false)))
	if !handled || err != nil {
		t.Fatal("network event", err)
	}
}

// Send the actual browser event through the existing NUL OS pipe and let the
// production handler issue the real fixed CDP command on that same transport.
func runtimeFetchSupply(t *testing.T, f *teamRuntimeFetch, browser *teamRuntimePipeCodec, ctx context.Context, in teamRuntimeResourcesInput, r runtimeCandidateResource, index int) {
	t.Helper()
	teamRuntimeCDPTestWrite(t, browser, map[string]any{"method": "Fetch.requestPaused", "sessionId": "pageA", "params": runtimeFetchRequestParams(r, index, true)})
	event, err := f.cdp.NextEvent(ctx)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := f.Handle(ctx, event); done <- err }()
	cmd := teamRuntimeCDPTestCommand(t, browser)
	if string(cmd["method"]) != `"Fetch.fulfillRequest"` || string(cmd["sessionId"]) != `"pageA"` {
		t.Fatal("not fixed original-byte fulfillment")
	}
	var p struct {
		RequestID string                         `json:"requestId"`
		Code      int                            `json:"responseCode"`
		Body      string                         `json:"body"`
		Headers   []struct{ Name, Value string } `json:"responseHeaders"`
	}
	if json.Unmarshal(cmd["params"], &p) != nil || p.RequestID != "fetch."+strconv.Itoa(index) || p.Code != 200 {
		t.Fatal("wrong fulfillment tuple")
	}
	body, err := base64.StdEncoding.DecodeString(p.Body)
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(filepath.Join(in.Root, filepath.FromSlash(r.Path)))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, original) || teamNativeDigest(body) != r.SHA256 {
		t.Fatal("response not the full frozen source")
	}
	if len(p.Headers) != 2 || p.Headers[0].Name != "Content-Type" || p.Headers[0].Value != r.MimeType {
		t.Fatal("response MIME changed")
	}
	teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": cmd["id"], "sessionId": "pageA", "result": map[string]any{}})
	if err = runtimeFetchAwait(t, done); err != nil {
		t.Fatal(err)
	}
}

func runtimeFetchResponse(r runtimeCandidateResource, index int) teamRuntimeCDPEvent {
	kind := runtimeFetchRequestParams(r, index, false)["type"]
	return runtimeFetchEvent("Network.responseReceived", map[string]any{"requestId": "net." + strconv.Itoa(index), "frameId": "frameA", "loaderId": "loaderA", "type": kind, "response": map[string]any{"url": teamRuntimeOrigin + r.RequestPath, "status": 200, "mimeType": r.MimeType, "fromDiskCache": false, "fromServiceWorker": false}})
}

func TestTeamRuntimeFetchRealFilePipeAndLoadedFacts(t *testing.T) {
	f, browser, ctx, in, m := runtimeFetchFixture(t)
	for i, r := range m.Resources {
		// Both cross-domain arrival orders are legitimate. Each Network stream
		// itself stays ordered and bound to the original navigation loader.
		if i%2 == 0 {
			runtimeFetchNetwork(t, f, ctx, r, i)
		}
		runtimeFetchSupply(t, f, browser, ctx, in, r, i)
		if i%2 != 0 {
			runtimeFetchNetwork(t, f, ctx, r, i)
		}
		rows, err := f.Snapshot()
		if err != nil || rows[i].Served != 1 || rows[i].Loaded != 0 {
			t.Fatal("fulfill ACK became loaded", rows, err)
		}
		if _, err = f.Handle(ctx, runtimeFetchResponse(r, i)); err != nil {
			t.Fatal(err)
		}
		rows, err = f.Snapshot()
		if err != nil || rows[i].Loaded != 0 {
			t.Fatal("response headers became loaded")
		}
		if _, err = f.Handle(ctx, runtimeFetchEvent("Network.loadingFinished", map[string]any{"requestId": "net." + strconv.Itoa(i), "timestamp": 1.25, "encodedDataLength": float64(r.SizeBytes) + 100})); err != nil {
			t.Fatal(err)
		}
		rows, err = f.Snapshot()
		if err != nil || rows[i].Loaded != 1 || rows[i].SHA256 != r.SHA256 {
			t.Fatal("lost completed original source", err)
		}
		rows[i].SHA256 = "mutated"
	}
	rows, err := f.Snapshot()
	if err != nil || len(rows) != 6 {
		t.Fatal(rows, err)
	}
	for i, row := range rows {
		if row.Index != i || row.Served != 1 || row.Loaded != 1 || row.SHA256 != m.Resources[i].SHA256 {
			t.Fatal("manifest order/facts lost")
		}
	}
	// A layout event belongs to the caller's existing loop, not a new broker.
	if handled, err := f.Handle(ctx, runtimeFetchEvent("Page.lifecycleEvent", map[string]any{"name": "load"})); handled || err != nil {
		t.Fatal("unrelated event consumed", err)
	}
}

func TestTeamRuntimeFetchRejectsRequestsBeforeSupplyingBytes(t *testing.T) {
	for _, kind := range []string{"external", "userinfo", "port", "query", "fragment", "escaped", "dot_alias", "double_slash", "missing", "post", "auth", "cookie", "range", "frame", "session", "network_missing", "redirect", "response_stage", "post_data", "type"} {
		t.Run(kind, func(t *testing.T) {
			f, _, ctx, _, m := runtimeFetchFixture(t)
			p := runtimeFetchRequestParams(m.Resources[0], 0, true)
			request := p["request"].(map[string]any)
			headers := request["headers"].(map[string]any)
			event := teamRuntimeCDPEvent{Method: "Fetch.requestPaused", SessionID: "pageA"}
			switch kind {
			case "external":
				request["url"] = "https://other.invalid/index.html"
			case "userinfo":
				request["url"] = "https://u@team-capture.invalid/index.html"
			case "port":
				request["url"] = "https://team-capture.invalid:443/index.html"
			case "query":
				request["url"] = teamRuntimeOrigin + "/index.html?q=1"
			case "fragment":
				request["urlFragment"] = "#a"
			case "escaped":
				request["url"] = teamRuntimeOrigin + "/%69ndex.html"
			case "dot_alias":
				request["url"] = teamRuntimeOrigin + "/./index.html"
			case "double_slash":
				request["url"] = teamRuntimeOrigin + "//index.html"
			case "missing":
				request["url"] = teamRuntimeOrigin + "/missing"
			case "post":
				request["method"] = "POST"
			case "auth":
				headers["aUtHoRiZaTiOn"] = "never-log"
			case "cookie":
				headers["Cookie"] = "never-log"
			case "range":
				headers["Range"] = "bytes=0-1"
			case "frame":
				p["frameId"] = "different"
			case "session":
				event.SessionID = "other"
			case "network_missing":
				delete(p, "networkId")
			case "redirect":
				p["redirectedRequestId"] = "old"
			case "response_stage":
				p["responseStatusCode"] = 200
			case "post_data":
				request["postData"] = ""
			case "type":
				p["resourceType"] = "WebSocket"
			}
			event.Params, _ = json.Marshal(p)
			if handled, err := f.Handle(ctx, event); !handled || err == nil {
				t.Fatal("invalid request supplied")
			}
			if f.supplied != 0 || len(f.fetchIDs) != 0 || f.cdp.Err() == nil {
				t.Fatal("not closed before supplying bytes")
			}
			if _, err := f.Snapshot(); err == nil {
				t.Fatal("failed snapshot resurrected")
			}
		})
	}
}

func TestTeamRuntimeFetchRejectsFalseLoadedAndActivity(t *testing.T) {
	for _, kind := range []string{"finish_without_request", "finish_before_response", "duplicate_finish", "wrong_loader", "wrong_response_url", "wrong_mime", "cached", "service_worker", "status", "duplicate_request", "target", "worker", "socket", "auth_required", "frame_detached", "frame_navigation"} {
		t.Run(kind, func(t *testing.T) {
			f, browser, ctx, in, m := runtimeFetchFixture(t)
			r := m.Resources[0]
			finish := runtimeFetchEvent("Network.loadingFinished", map[string]any{"requestId": "net.0"})
			if kind != "finish_without_request" {
				runtimeFetchNetwork(t, f, ctx, r, 0)
				runtimeFetchSupply(t, f, browser, ctx, in, r, 0)
			}
			event := runtimeFetchResponse(r, 0)
			var p map[string]any
			json.Unmarshal(event.Params, &p)
			resp := p["response"].(map[string]any)
			switch kind {
			case "finish_without_request", "finish_before_response":
				event = finish
			case "duplicate_finish":
				if _, err := f.Handle(ctx, event); err != nil {
					t.Fatal(err)
				}
				if _, err := f.Handle(ctx, finish); err != nil {
					t.Fatal(err)
				}
				event = finish
			case "wrong_loader":
				p["loaderId"] = "other"
			case "wrong_response_url":
				resp["url"] = teamRuntimeOrigin + "/main.css"
			case "wrong_mime":
				resp["mimeType"] = "text/plain"
			case "cached":
				resp["fromDiskCache"] = true
			case "service_worker":
				resp["fromServiceWorker"] = true
			case "status":
				resp["status"] = 302
			case "duplicate_request":
				event = runtimeFetchEvent("Network.requestWillBeSent", runtimeFetchRequestParams(r, 0, false))
			case "target":
				event = runtimeFetchEvent("Target.targetCreated", map[string]any{})
			case "worker":
				event = runtimeFetchEvent("ServiceWorker.workerVersionUpdated", map[string]any{})
			case "socket":
				event = runtimeFetchEvent("Network.webSocketCreated", map[string]any{})
			case "auth_required":
				event = runtimeFetchEvent("Fetch.authRequired", map[string]any{})
			case "frame_detached":
				event = runtimeFetchEvent("Page.frameDetached", map[string]any{})
			case "frame_navigation":
				event = runtimeFetchEvent("Page.frameNavigated", map[string]any{"frame": map[string]any{"id": "frameA", "loaderId": "other", "url": teamRuntimeOrigin + r.RequestPath}})
			}
			if event.Method == "Network.responseReceived" {
				event.Params, _ = json.Marshal(p)
			}
			if handled, err := f.Handle(ctx, event); !handled || err == nil {
				t.Fatal("false loaded/activity accepted", kind)
			}
			if _, err := f.Snapshot(); err == nil {
				t.Fatal("failure discarded")
			}
		})
	}
}

func TestTeamRuntimeFetchCancellationAndBudgets(t *testing.T) {
	for _, kind := range []string{"cancel", "close", "source_owner", "response_budget", "request_budget", "duplicate_fetch"} {
		t.Run(kind, func(t *testing.T) {
			f, _, ctx, _, m := runtimeFetchFixture(t)
			p := runtimeFetchRequestParams(m.Resources[0], 0, true)
			switch kind {
			case "cancel":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			case "close":
				f.Close()
			case "source_owner":
				f.resources.mu.Lock()
				f.resources.current = func() error { return errors.New("owner revoked") }
				f.resources.mu.Unlock()
			case "response_budget":
				f.supplied = teamRuntimeFetchBytes
			case "request_budget":
				for i := 0; i < teamRuntimeFetchRequests; i++ {
					f.requests["old"+strconv.Itoa(i)] = &teamRuntimeFetchRequest{index: 0}
				}
			case "duplicate_fetch":
				f.fetchIDs["fetch.0"] = true
			}
			if _, err := f.Handle(ctx, runtimeFetchEvent("Fetch.requestPaused", p)); err == nil {
				t.Fatal("invalid lifetime/budget accepted")
			}
			if f.cdp.Err() == nil {
				t.Fatal("failure did not close channel")
			}
			if _, err := f.Snapshot(); err == nil {
				t.Fatal("lifetime restored")
			}
		})
	}
}

func TestTeamRuntimeFetchCloseInterruptsPendingFulfillment(t *testing.T) {
	f, browser, ctx, _, m := runtimeFetchFixture(t)
	done := make(chan error, 1)
	go func() {
		_, err := f.Handle(ctx, runtimeFetchEvent("Fetch.requestPaused", runtimeFetchRequestParams(m.Resources[0], 0, true)))
		done <- err
	}()
	cmd := teamRuntimeCDPTestCommand(t, browser)
	if !strings.Contains(string(cmd["method"]), "fulfillRequest") {
		t.Fatal("did not send original response")
	}
	closed := make(chan error, 1)
	go func() { f.Close(); closed <- nil }()
	if err := runtimeFetchAwait(t, done); err == nil {
		t.Fatal("pending fulfillment accepted after close")
	}
	if err := runtimeFetchAwait(t, closed); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Snapshot(); err == nil {
		t.Fatal("closed snapshot")
	}
}

func TestTeamRuntimeFetchDeclaredImageOtherType(t *testing.T) {
	in, manifest := runtimeResourcesFixture(t)
	r, err := openTeamRuntimeResources(context.Background(), in, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	f := &teamRuntimeFetch{resources: r, frame: "frameA"}
	for i, resource := range manifest.Resources {
		t.Run(resource.Kind, func(t *testing.T) {
			for _, fetch := range []bool{false, true} {
				params := runtimeFetchRequestParams(resource, i, fetch)
				key := "type"
				if fetch {
					key = "resourceType"
				}
				params[key] = "Other"
				raw, _ := json.Marshal(params)
				decoded, e := runtimeFetchObject(raw)
				if e != nil {
					t.Fatal(e)
				}
				index, e := f.request(decoded, key)
				if resource.Kind == "image" {
					if e != nil || index != i {
						t.Fatal("declared favicon rejected", e)
					}
				} else if e == nil {
					t.Fatal("Other accepted for non-image")
				}
			}
		})
	}
	for _, kind := range []string{"unknown_path", "external", "post", "frame"} {
		t.Run(kind, func(t *testing.T) {
			params := runtimeFetchRequestParams(manifest.Resources[len(manifest.Resources)-1], 0, true)
			params["resourceType"] = "Other"
			request := params["request"].(map[string]any)
			switch kind {
			case "unknown_path":
				request["url"] = teamRuntimeOrigin + "/favicon.png"
			case "external":
				request["url"] = "https://other.invalid/icon.png"
			case "post":
				request["method"] = "POST"
			case "frame":
				params["frameId"] = "other"
			}
			raw, _ := json.Marshal(params)
			decoded, e := runtimeFetchObject(raw)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = f.request(decoded, "resourceType"); e == nil {
				t.Fatal("favicon weakened original checks")
			}
		})
	}
}
