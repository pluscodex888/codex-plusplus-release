package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func runtimePageTestEvent(method string, body any) teamRuntimeCDPEvent {
	raw, _ := json.Marshal(body)
	return teamRuntimeCDPEvent{SessionID: "pageA", Method: method, Params: raw}
}

func TestTeamRuntimePageEventPolicy(t *testing.T) {
	for _, method := range []string{"Runtime.exceptionThrown", "Inspector.detached", "Inspector.targetCrashed", "Page.javascriptDialogOpening", "Page.fileChooserOpened", "Page.downloadWillBegin", "Page.interstitialShown", "Page.documentOpened", "Page.frameRequestedNavigation", "Page.frameScheduledNavigation", "Page.navigatedWithinDocument", "Target.attachedToTarget", "ServiceWorker.workerRegistrationUpdated", "Browser.downloadWillBegin", "WebAudio.contextCreated", "Media.playersCreated"} {
		t.Run(method, func(t *testing.T) {
			p := &teamRuntimePage{session: "pageA", frame: "frameA", changed: make(chan struct{}, 1)}
			if err := p.observe(context.Background(), runtimePageTestEvent(method, map[string]any{})); err == nil || !strings.HasPrefix(err.Error(), "team_runtime_page_") {
				t.Fatal("unsupported activity accepted", err)
			}
		})
	}
	t.Run("foreign-session", func(t *testing.T) {
		p := &teamRuntimePage{session: "pageA", changed: make(chan struct{}, 1)}
		e := runtimePageTestEvent("DOM.documentUpdated", map[string]any{})
		e.SessionID = "pageB"
		if p.observe(context.Background(), e) == nil {
			t.Fatal("foreign event accepted")
		}
	})
	t.Run("context-frame", func(t *testing.T) {
		p := &teamRuntimePage{session: "pageA", frame: "frameA", changed: make(chan struct{}, 1)}
		for _, frame := range []string{"", "frameB"} {
			if p.observe(context.Background(), runtimePageTestEvent("Runtime.executionContextCreated", map[string]any{"context": map[string]any{"auxData": map[string]any{"frameId": frame}}})) == nil {
				t.Fatal("foreign frame accepted")
			}
		}
		if err := p.observe(context.Background(), runtimePageTestEvent("Runtime.executionContextCreated", map[string]any{"context": map[string]any{"auxData": map[string]any{"frameId": "frameA"}}})); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("document-order", func(t *testing.T) {
		p := &teamRuntimePage{session: "pageA", frame: "frameA", entry: teamRuntimeOrigin + "/index.html", changed: make(chan struct{}, 1)}
		loaded := runtimePageTestEvent("Page.loadEventFired", map[string]any{"timestamp": 1})
		if p.observe(context.Background(), loaded) != nil || p.loaded {
			t.Fatal("unrelated initial load accepted")
		}
		initial := runtimePageTestEvent("Page.lifecycleEvent", map[string]any{"frameId": "frameA", "loaderId": "blankLoader", "name": "load"})
		if p.observe(context.Background(), initial) != nil || p.loaded {
			t.Fatal("blank lifecycle accepted")
		}
		nav := runtimePageTestEvent("Page.frameNavigated", map[string]any{"frame": map[string]any{"id": "frameA", "url": p.entry, "loaderId": "loaderA"}})
		if err := p.observe(context.Background(), nav); err != nil {
			t.Fatal(err)
		}
		if p.observe(context.Background(), initial) != nil || p.loaded {
			t.Fatal("late blank lifecycle accepted")
		}
		if p.observe(context.Background(), loaded) != nil || p.loaded {
			t.Fatal("loader-free event gained authority")
		}
		loaded = runtimePageTestEvent("Page.lifecycleEvent", map[string]any{"frameId": "frameA", "loaderId": "loaderA", "name": "load"})
		if err := p.observe(context.Background(), loaded); err != nil || !p.loaded {
			t.Fatal("load not observed", err)
		}
		if p.observe(context.Background(), nav) == nil {
			t.Fatal("reload accepted")
		}
	})
	t.Run("console-cannot-complete", func(t *testing.T) {
		p := &teamRuntimePage{session: "pageA", changed: make(chan struct{}, 1)}
		if err := p.observe(context.Background(), runtimePageTestEvent("Runtime.consoleAPICalled", map[string]any{"args": []any{"READY", "TEAM_FETCH_OBSERVATION_END"}})); err != nil || p.loaded || p.navigated {
			t.Fatal("console gained authority", err)
		}
		for _, method := range []string{"DOM.documentUpdated", "CSS.styleSheetChanged", "CSS.fontsUpdated"} {
			if err := p.observe(context.Background(), runtimePageTestEvent(method, map[string]any{})); err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		p := &teamRuntimePage{session: "pageA", changed: make(chan struct{}, 1)}
		if p.observe(ctx, runtimePageTestEvent("DOM.documentUpdated", map[string]any{})) != context.Canceled {
			t.Fatal("cancel lost")
		}
	})
}
