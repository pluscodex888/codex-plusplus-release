//go:build windows

package main

import (
	"encoding/json"
	"testing"
)

func TestTeamRuntimePageNavigationLoaderMismatch(t *testing.T) {
	f, browser, ctx, _, _ := runtimeFetchFixture(t)
	f.loader = "loaderA"
	p := &teamRuntimePage{cdp: f.cdp, fetch: f, loaded: true, changed: make(chan struct{}, 1)}
	done := make(chan error, 1)
	go func() { done <- p.waitLoaded(ctx, "otherLoader") }()
	cmd := teamRuntimeCDPTestCommand(t, browser)
	runtimeCheckpointFrameReply(t, browser, cmd)
	if err := runtimeFetchAwait(t, done); err == nil || err.Error() != "team_runtime_page_navigation_loader" {
		t.Fatal("navigate reply identity not bound", err)
	}
}

func TestTeamRuntimePageBootstrapFailures(t *testing.T) {
	for _, scenario := range []string{"attachment", "initial-frame", "navigation", "setup-error"} {
		t.Run(scenario, func(t *testing.T) {
			in, _ := runtimeResourcesFixture(t)
			cdp, browser, ctx := teamRuntimeCDPTestConnection(t)
			resources, err := openTeamRuntimeResources(ctx, in, func() error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			defer resources.Close()
			type result struct {
				page *teamRuntimePage
				err  error
			}
			done := make(chan result, 1)
			go func() {
				p, e := openTeamRuntimePage(ctx, cdp, resources, teamRuntimePageEnvironment{"en-US", "UTC", "light"})
				done <- result{p, e}
			}()
			stopped := false
			for !stopped {
				cmd := teamRuntimeCDPTestCommand(t, browser)
				var method string
				_ = json.Unmarshal(cmd["method"], &method)
				out := map[string]any{}
				switch method {
				case "Target.createBrowserContext":
					out["browserContextId"] = "contextA"
				case "Target.createTarget":
					out["targetId"] = "targetA"
				case "Target.attachToTarget":
					out["sessionId"] = "pageA"
					contextID := "contextA"
					if scenario == "attachment" {
						contextID = "foreign"
						stopped = true
					}
					teamRuntimeCDPTestWrite(t, browser, map[string]any{"method": "Target.attachedToTarget", "params": map[string]any{"sessionId": "pageA", "waitingForDebugger": false, "targetInfo": map[string]any{"targetId": "targetA", "type": "page", "url": "about:blank", "browserContextId": contextID}}})
				case "Page.getFrameTree":
					url := "about:blank"
					if scenario == "initial-frame" {
						url = "https://foreign.invalid/"
						stopped = true
					}
					out["frameTree"] = map[string]any{"frame": map[string]any{"id": "frameA", "url": url}}
				case "Page.navigate":
					out = map[string]any{"frameId": "frameA", "errorText": "private upstream body must not escape"}
					stopped = true
				}
				reply := map[string]any{"id": cmd["id"], "result": out}
				if session, ok := cmd["sessionId"]; ok {
					reply["sessionId"] = session
				}
				if scenario == "setup-error" && method == "Emulation.setTimezoneOverride" {
					delete(reply, "result")
					reply["error"] = map[string]any{"code": -32601, "message": "secret-path"}
					stopped = true
				}
				teamRuntimeCDPTestWrite(t, browser, reply)
			}
			select {
			case r := <-done:
				if r.page != nil || r.err == nil || cdp.Err() == nil {
					t.Fatal("partial runner survived failed bootstrap", r.err)
				}
			case <-ctx.Done():
				t.Fatal("bootstrap did not settle", ctx.Err())
			}
		})
	}
}
