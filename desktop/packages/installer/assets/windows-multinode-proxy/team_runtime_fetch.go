package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
)

const teamRuntimeOrigin = "https://team-capture.invalid"
const teamRuntimeFetchRequests = 512
const teamRuntimeFetchBytes int64 = 256 * 1024 * 1024

type teamRuntimeLoadedResource struct {
	Index              int
	ResourceID, SHA256 string
	SizeBytes          int64
	Served, Loaded     int
}

type teamRuntimeFetchRequest struct {
	index                                  int
	fetchID                                string
	network, fulfilled, response, finished bool
}

// One instance belongs to one attached page session/frame and one resource
// lease. Handle is called by the owner's existing CDP event loop; it does not
// create another event dispatcher or expose arbitrary CDP to model tools.
type teamRuntimeFetch struct {
	mu                     sync.Mutex
	ctx                    context.Context
	cancel                 context.CancelFunc
	cdp                    *teamRuntimeCDP
	resources              *teamRuntimeResources
	borrowedResources      bool
	session, frame, loader string
	enabled                bool
	failed                 error
	requests               map[string]*teamRuntimeFetchRequest
	fetchIDs               map[string]bool
	supplied               int64
	idleNotifications      uint64
}

func runtimeFetchError(code string) error { return errors.New("team_runtime_fetch_" + code) }

func newTeamRuntimeFetch(ctx context.Context, cdp *teamRuntimeCDP, resources *teamRuntimeResources, session, frame string) (*teamRuntimeFetch, error) {
	return newTeamRuntimeFetchLease(ctx, cdp, resources, session, frame, false)
}

// A page runner borrows the dispatcher's pinned resources. Browser teardown
// must not release them before the dispatcher's final Verify/publication. The
// resources retain their own original authority/deadline and owner cleanup.
func newTeamRuntimeFetchLease(ctx context.Context, cdp *teamRuntimeCDP, resources *teamRuntimeResources, session, frame string, borrowed bool) (*teamRuntimeFetch, error) {
	if ctx == nil || ctx.Err() != nil || cdp == nil || resources == nil || !teamRuntimeCDPToken(session, false) || !teamRuntimeCDPToken(frame, false) {
		return nil, runtimeFetchError("input")
	}
	if err := resources.Check(); err != nil {
		return nil, err
	}
	// The supplied scope is bounded even if a caller accidentally uses a
	// longer parent lifetime. No idle event loop may retain its process.
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(resources.input.ExpiresAtMS))
	context.AfterFunc(ctx, func() {
		if !borrowed {
			resources.Close()
		}
		_ = cdp.Close()
	})
	return &teamRuntimeFetch{ctx: ctx, cancel: cancel, cdp: cdp, resources: resources, borrowedResources: borrowed, session: session, frame: frame, requests: map[string]*teamRuntimeFetchRequest{}, fetchIDs: map[string]bool{}}, nil
}

func (f *teamRuntimeFetch) closeResources() {
	if !f.borrowedResources {
		f.resources.Close()
	}
}

func (f *teamRuntimeFetch) fail(err error) error {
	if f.failed == nil {
		f.failed = err
		f.closeResources()
		// Preserve the first refusal across concurrent Page waits. Close() would
		// replace this specific cause with generic cdp_closed before its consumer
		// can report the resource failure.
		f.cdp.fail(err)
		f.cancel()
	}
	return f.failed
}

func (f *teamRuntimeFetch) check() error {
	if f.failed != nil {
		return f.failed
	}
	if err := f.ctx.Err(); err != nil {
		return f.fail(err)
	}
	if err := f.resources.Check(); err != nil {
		return f.fail(err)
	}
	if err := f.cdp.Err(); err != nil {
		return f.fail(err)
	}
	return nil
}

func (f *teamRuntimeFetch) call(ctx context.Context, method string, params any) error {
	if ctx == nil {
		return f.fail(runtimeFetchError("context"))
	}
	if err := ctx.Err(); err != nil {
		return f.fail(err)
	}
	if err := f.check(); err != nil {
		return err
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return f.fail(runtimeFetchError("params"))
	}
	// Cancelling the whole resource scope interrupts an in-flight pipe write.
	op, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(f.ctx, cancel)
	defer func() { stop(); cancel() }()
	reply, err := f.cdp.Call(op, f.session, method, raw)
	clearRuntimeBytes(raw)
	if err != nil {
		return f.fail(err)
	}
	if err = ctx.Err(); err != nil {
		return f.fail(err)
	}
	var result map[string]json.RawMessage
	if !teamRuntimePipeJSON(reply) || json.Unmarshal(reply, &result) != nil || len(result) != 0 {
		return f.fail(runtimeFetchError("reply"))
	}
	return f.check()
}

// Must complete before navigation. Wildcard request-stage interception means
// unknown requests remain paused; this code never issues continueRequest.
func (f *teamRuntimeFetch) Enable(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.enabled {
		return f.fail(runtimeFetchError("already_enabled"))
	}
	for _, cmd := range []struct {
		method string
		params any
	}{
		{"Network.enable", map[string]any{}},
		{"Network.setCacheDisabled", map[string]any{"cacheDisabled": true}},
		{"Network.setBypassServiceWorker", map[string]any{"bypass": true}},
		{"Fetch.enable", map[string]any{"patterns": []any{map[string]any{"urlPattern": "*", "requestStage": "Request"}}, "handleAuthRequests": true}},
	} {
		if err := f.call(ctx, cmd.method, cmd.params); err != nil {
			return err
		}
	}
	f.enabled = true
	return nil
}

func runtimeFetchObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	if len(raw) > 256*1024 || !teamRuntimePipeJSON(raw) || json.Unmarshal(raw, &m) != nil {
		return nil, runtimeFetchError("event")
	}
	return m, nil
}
func runtimeFetchString(m map[string]json.RawMessage, key string) (string, error) {
	var s string
	if json.Unmarshal(m[key], &s) != nil || len(s) == 0 || len(s) > 2048 {
		return "", runtimeFetchError("field")
	}
	return s, nil
}
func runtimeFetchID(m map[string]json.RawMessage, key string) (string, error) {
	s, err := runtimeFetchString(m, key)
	if err != nil || len(s) > 256 {
		return "", runtimeFetchError("identity")
	}
	for _, c := range []byte(s) {
		if c < 33 || c > 126 {
			return "", runtimeFetchError("identity")
		}
	}
	return s, nil
}

func (f *teamRuntimeFetch) pathIndex(url string) (int, error) {
	if !strings.HasPrefix(url, teamRuntimeOrigin+"/") {
		return 0, runtimeFetchError("url")
	}
	path := strings.TrimPrefix(url, teamRuntimeOrigin)
	i, ok := f.resources.routes[path]
	if !ok || !runtimeRequestPath(path) {
		return 0, runtimeFetchError("url")
	}
	return i, nil
}

func runtimeFetchType(resource runtimeCandidateResource, kind string) bool {
	if kind == "Fetch" || kind == "XHR" {
		return resource.Kind != "document"
	}
	// Chrome classifies favicon PNG requests as Other. The original manifest
	// still must declare this exact image path/MIME and every scope check applies.
	if kind == "Other" {
		return resource.Kind == "image"
	}
	return map[string]string{"document": "Document", "stylesheet": "Stylesheet", "script": "Script", "fixture": "Fetch", "image": "Image", "font": "Font"}[resource.Kind] == kind
}

func (f *teamRuntimeFetch) request(m map[string]json.RawMessage, typeKey string) (int, error) {
	frame, err := runtimeFetchString(m, "frameId")
	if err != nil || frame != f.frame {
		return 0, runtimeFetchError("frame")
	}
	r, err := runtimeFetchObject(m["request"])
	if err != nil {
		return 0, err
	}
	url, err := runtimeFetchString(r, "url")
	if err != nil {
		return 0, err
	}
	i, err := f.pathIndex(url)
	if err != nil {
		return 0, err
	}
	method, err := runtimeFetchString(r, "method")
	if err != nil || method != "GET" {
		return 0, runtimeFetchError("method")
	}
	for _, key := range []string{"postData", "postDataEntries", "urlFragment"} {
		if _, ok := r[key]; ok {
			return 0, runtimeFetchError("request_body_or_fragment")
		}
	}
	if raw, ok := r["hasPostData"]; ok && string(raw) != "false" {
		return 0, runtimeFetchError("request_body")
	}
	headers, err := runtimeFetchObject(r["headers"])
	if err != nil {
		return 0, err
	}
	for key, raw := range headers {
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return 0, runtimeFetchError("headers")
		}
		switch strings.ToLower(key) {
		case "authorization", "proxy-authorization", "cookie", "range":
			return 0, runtimeFetchError("credentials_or_range")
		}
	}
	kind, err := runtimeFetchString(m, typeKey)
	if err != nil || !runtimeFetchType(f.resources.manifest.Resources[i], kind) {
		return 0, runtimeFetchError("resource_type")
	}
	return i, nil
}

func (f *teamRuntimeFetch) entry(id string, index int) (*teamRuntimeFetchRequest, error) {
	if r, ok := f.requests[id]; ok {
		if r.index != index {
			return nil, runtimeFetchError("request_identity")
		}
		return r, nil
	}
	if len(f.requests) >= teamRuntimeFetchRequests {
		return nil, runtimeFetchError("request_budget")
	}
	r := &teamRuntimeFetchRequest{index: index}
	f.requests[id] = r
	return r, nil
}

// Chrome events may have additional version-specific metadata. The protocol
// decoder rejects duplicate keys/invalid Unicode; this consumer requires and
// binds its security-relevant fields without rejecting harmless extra metadata.
func (f *teamRuntimeFetch) Handle(ctx context.Context, event teamRuntimeCDPEvent) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ctx == nil {
		return true, f.fail(runtimeFetchError("context"))
	}
	if err := ctx.Err(); err != nil {
		return true, f.fail(err)
	}
	if err := f.check(); err != nil {
		return true, err
	}
	if !f.enabled {
		return true, f.fail(runtimeFetchError("not_enabled"))
	}
	if strings.HasPrefix(event.Method, "Target.") || strings.HasPrefix(event.Method, "ServiceWorker.") ||
		strings.HasPrefix(event.Method, "Network.webSocket") || strings.HasPrefix(event.Method, "Network.webTransport") ||
		strings.HasPrefix(event.Method, "Network.direct") || event.Method == "Page.windowOpen" || event.Method == "Page.frameAttached" || event.Method == "Page.frameDetached" || event.Method == "Fetch.authRequired" {
		return true, f.fail(runtimeFetchError("unsupported_activity"))
	}
	if event.Method == "Page.frameNavigated" || event.Method == "Page.navigatedWithinDocument" {
		if event.SessionID != f.session {
			return true, f.fail(runtimeFetchError("session"))
		}
		m, err := runtimeFetchObject(event.Params)
		if err != nil {
			return true, f.fail(err)
		}
		frameKey := "frameId"
		if event.Method == "Page.frameNavigated" {
			m, err = runtimeFetchObject(m["frame"])
			frameKey = "id"
			if err != nil {
				return true, f.fail(err)
			}
		}
		id, err := runtimeFetchString(m, frameKey)
		if err != nil || id != f.frame {
			return true, f.fail(runtimeFetchError("frame"))
		}
		url, err := runtimeFetchString(m, "url")
		if err != nil {
			return true, f.fail(err)
		}
		i, err := f.pathIndex(url)
		if err != nil || f.resources.manifest.Resources[i].ID != f.resources.manifest.EntryResourceID {
			return true, f.fail(runtimeFetchError("navigation"))
		}
		if _, ok := m["parentId"]; ok {
			return true, f.fail(runtimeFetchError("frame"))
		}
		if event.Method == "Page.frameNavigated" {
			loader, err := runtimeFetchID(m, "loaderId")
			if err != nil || f.loader == "" || loader != f.loader {
				return true, f.fail(runtimeFetchError("loader"))
			}
		}
		return false, nil // Let the capture's existing event loop observe it too.
	}
	known := event.Method == "Fetch.requestPaused" || event.Method == "Network.requestWillBeSent" || event.Method == "Network.responseReceived" || event.Method == "Network.loadingFinished" || event.Method == "Network.loadingFailed" || event.Method == "Network.requestServedFromCache"
	if !known {
		return false, nil
	}
	if event.SessionID != f.session {
		return true, f.fail(runtimeFetchError("session"))
	}
	m, err := runtimeFetchObject(event.Params)
	if err != nil {
		return true, f.fail(err)
	}
	for _, key := range []string{"redirectResponse", "redirectedRequestId", "responseStatusCode", "responseErrorReason"} {
		if _, ok := m[key]; ok {
			return true, f.fail(runtimeFetchError("redirect_or_response_stage"))
		}
	}
	switch event.Method {
	case "Fetch.requestPaused":
		i, err := f.request(m, "resourceType")
		if err != nil {
			return true, f.fail(err)
		}
		fetchID, err := runtimeFetchID(m, "requestId")
		if err != nil {
			return true, f.fail(err)
		}
		networkID, err := runtimeFetchID(m, "networkId")
		if err != nil {
			return true, f.fail(err)
		}
		if f.fetchIDs[fetchID] {
			return true, f.fail(runtimeFetchError("duplicate_fetch"))
		}
		r, err := f.entry(networkID, i)
		if err != nil {
			return true, f.fail(err)
		}
		if r.fetchID != "" || r.finished {
			return true, f.fail(runtimeFetchError("duplicate_network"))
		}
		data, err := f.resources.Read(f.resources.manifest.Resources[i].RequestPath)
		if err != nil {
			return true, f.fail(err)
		}
		defer clearRuntimeBytes(data.Bytes)
		if int64(len(data.Bytes)) > teamRuntimeFetchBytes-f.supplied {
			return true, f.fail(runtimeFetchError("response_budget"))
		}
		f.supplied += int64(len(data.Bytes))
		f.fetchIDs[fetchID] = true
		r.fetchID = fetchID
		params := map[string]any{"requestId": fetchID, "responseCode": 200, "responseHeaders": []any{map[string]string{"name": "Content-Type", "value": data.Resource.MimeType}, map[string]string{"name": "Cache-Control", "value": "no-store"}}, "body": base64.StdEncoding.EncodeToString(data.Bytes)}
		if err = f.call(ctx, "Fetch.fulfillRequest", params); err != nil {
			return true, err
		}
		r.fulfilled = true
	case "Network.requestWillBeSent":
		i, err := f.request(m, "type")
		if err != nil {
			return true, f.fail(err)
		}
		loader, err := runtimeFetchID(m, "loaderId")
		if err != nil {
			return true, f.fail(err)
		}
		resource := f.resources.manifest.Resources[i]
		if resource.Kind == "document" {
			if f.loader != "" || resource.ID != f.resources.manifest.EntryResourceID {
				return true, f.fail(runtimeFetchError("navigation"))
			}
			f.loader = loader
		} else if f.loader == "" || loader != f.loader {
			return true, f.fail(runtimeFetchError("loader"))
		}
		id, err := runtimeFetchID(m, "requestId")
		if err != nil {
			return true, f.fail(err)
		}
		r, err := f.entry(id, i)
		if err != nil {
			return true, f.fail(err)
		}
		if r.network || r.finished {
			return true, f.fail(runtimeFetchError("duplicate_network"))
		}
		r.network = true
	case "Network.responseReceived":
		id, err := runtimeFetchID(m, "requestId")
		if err != nil {
			return true, f.fail(err)
		}
		r := f.requests[id]
		if r == nil || !r.network || !r.fulfilled || r.response || r.finished {
			return true, f.fail(runtimeFetchError("response_order"))
		}
		frame, err := runtimeFetchString(m, "frameId")
		if err != nil || frame != f.frame {
			return true, f.fail(runtimeFetchError("frame"))
		}
		loader, err := runtimeFetchID(m, "loaderId")
		if err != nil || loader != f.loader {
			return true, f.fail(runtimeFetchError("loader"))
		}
		kind, err := runtimeFetchString(m, "type")
		if err != nil || !runtimeFetchType(f.resources.manifest.Resources[r.index], kind) {
			return true, f.fail(runtimeFetchError("resource_type"))
		}
		resp, err := runtimeFetchObject(m["response"])
		if err != nil {
			return true, f.fail(err)
		}
		url, err := runtimeFetchString(resp, "url")
		if err != nil {
			return true, f.fail(err)
		}
		i, err := f.pathIndex(url)
		if err != nil || i != r.index {
			return true, f.fail(runtimeFetchError("response_url"))
		}
		var status float64
		if json.Unmarshal(resp["status"], &status) != nil || status != 200 {
			return true, f.fail(runtimeFetchError("response_status"))
		}
		mime, err := runtimeFetchString(resp, "mimeType")
		if err != nil || mime != f.resources.manifest.Resources[r.index].MimeType {
			return true, f.fail(runtimeFetchError("response_mime"))
		}
		for _, key := range []string{"fromDiskCache", "fromServiceWorker", "fromPrefetchCache"} {
			if raw, ok := resp[key]; ok && string(raw) != "false" {
				return true, f.fail(runtimeFetchError("cache_or_worker"))
			}
		}
		r.response = true
	case "Network.loadingFinished":
		id, err := runtimeFetchID(m, "requestId")
		if err != nil {
			return true, f.fail(err)
		}
		r := f.requests[id]
		if r == nil || !r.network || !r.fulfilled || !r.response || r.finished {
			return true, f.fail(runtimeFetchError("finish_order"))
		}
		r.finished = true
	case "Network.loadingFailed", "Network.requestServedFromCache":
		return true, f.fail(runtimeFetchError("loading_failed_or_cached"))
	}
	return true, f.check()
}

// A snapshot is observation only: optional resources may be unrequested and
// even all Loaded counts do not establish font use, layout, build or capture.
// Call again after the capture's final event drain; it is not a readiness gate.
func (f *teamRuntimeFetch) Snapshot() ([]teamRuntimeLoadedResource, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snapshotLocked()
}

func (f *teamRuntimeFetch) snapshotLocked() ([]teamRuntimeLoadedResource, error) {
	if err := f.check(); err != nil {
		return nil, err
	}
	if !f.enabled {
		return nil, f.fail(runtimeFetchError("not_enabled"))
	}
	if err := f.resources.Verify(); err != nil {
		return nil, f.fail(err)
	}
	rows := make([]teamRuntimeLoadedResource, len(f.resources.manifest.Resources))
	for i, r := range f.resources.manifest.Resources {
		rows[i] = teamRuntimeLoadedResource{Index: i, ResourceID: r.ID, SHA256: r.SHA256, SizeBytes: int64(r.SizeBytes)}
	}
	for _, r := range f.requests {
		if r.fulfilled {
			rows[r.index].Served++
		}
		if r.finished {
			rows[r.index].Loaded++
		}
	}
	return rows, f.check()
}

func (f *teamRuntimeFetch) Close() {
	// Interrupt a blocked Call before waiting for the serialized event handler.
	f.cancel()
	_ = f.cdp.Close()
	f.closeResources()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failed == nil {
		f.failed = runtimeFetchError("closed")
	}
}
