package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
)

// Compiled internal assembly only: the caller owns the admitted operation,
// isolated browser process and pinned environment/font profile. This is not a
// wire API or authorization to launch, publish files, or mint Begin receipts.
type teamRuntimePageEnvironment struct {
	Locale, Timezone, ColorScheme string
}

type teamRuntimePage struct {
	cdp                                        *teamRuntimeCDP
	fetch                                      *teamRuntimeFetch
	fontLoads                                  *teamRuntimeFontLoads
	session, frame, contextID, targetID, entry string
	width, height                              int
	cancel                                     context.CancelFunc
	done                                       chan error
	changed                                    chan struct{}
	mu                                         sync.Mutex
	navigated, loaded                          bool
	loader                                     string
	closeOnce                                  sync.Once
}

func runtimePageError(code string) error { return errors.New("team_runtime_page_" + code) }

func runtimePageCall(ctx context.Context, cdp *teamRuntimeCDP, session, method string, params, out any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return runtimePageError("params")
	}
	reply, err := cdp.Call(ctx, session, method, raw)
	if err != nil {
		return err
	}
	if out == nil {
		var empty map[string]json.RawMessage
		if !teamRuntimePipeJSON(reply) || json.Unmarshal(reply, &empty) != nil || len(empty) != 0 {
			return runtimePageError("reply")
		}
		return nil
	}
	if !teamRuntimePipeJSON(reply) || json.Unmarshal(reply, out) != nil {
		return runtimePageError("reply")
	}
	return nil
}

func openTeamRuntimePage(ctx context.Context, cdp *teamRuntimeCDP, resources *teamRuntimeResources, environment teamRuntimePageEnvironment) (page *teamRuntimePage, err error) {
	return openTeamRuntimePageWithAttachment(ctx, cdp, resources, environment, nil)
}

// The private Electron adapter already owns a real attached page. It has no
// browser-wide create-context authority. Consume that exact attachment through
// the same Page/Fetch/measurement path without fabricating Target lifecycle.
func openTeamRuntimeElectronPage(ctx context.Context, cdp *teamRuntimeCDP, resources *teamRuntimeResources, environment teamRuntimePageEnvironment, attachment teamRuntimeElectronAttachment) (*teamRuntimePage, error) {
	if cdp == nil {
		return nil, runtimePageError("electron_attachment")
	}
	transport, ok := cdp.pipe.(*teamRuntimeElectronTransport)
	if !ok || transport.attachment != attachment {
		return nil, runtimePageError("electron_attachment")
	}
	return openTeamRuntimePageWithAttachment(ctx, cdp, resources, environment, &attachment)
}

func openTeamRuntimePageWithAttachment(ctx context.Context, cdp *teamRuntimeCDP, resources *teamRuntimeResources, environment teamRuntimePageEnvironment, attachment *teamRuntimeElectronAttachment) (page *teamRuntimePage, err error) {
	if ctx == nil || ctx.Err() != nil || cdp == nil || resources == nil {
		return nil, runtimePageError("input")
	}
	// Values are from the trusted registry, never from candidate HTML or model
	// arguments. Preserve the requested rendering; do not disable animations.
	if environment.Locale == "" || len(environment.Locale) > 64 || environment.Timezone == "" || len(environment.Timezone) > 128 || (environment.ColorScheme != "light" && environment.ColorScheme != "dark") {
		return nil, runtimePageError("environment")
	}
	if err = resources.Verify(); err != nil {
		return nil, err
	}
	b, _, err := parseCandidateBinding([]byte(resources.input.BindingBody))
	if err != nil {
		return nil, err
	}
	spec, err := parseRuntimeCaptureSpec([]byte(b.Spec.Body))
	if err != nil {
		return nil, err
	}
	op, cancel := context.WithCancel(ctx)
	p := &teamRuntimePage{cdp: cdp, cancel: cancel, changed: make(chan struct{}, 1), width: int(spec.Viewport.WidthCSS * spec.Viewport.DPR), height: int(spec.Viewport.HeightCSS * spec.Viewport.DPR)}
	defer func() {
		if err != nil {
			cdp.fail(err)
			p.Close()
		}
	}()
	for _, r := range resources.manifest.Resources {
		if r.ID == resources.manifest.EntryResourceID {
			p.entry = teamRuntimeOrigin + r.RequestPath
		}
	}
	call := func(session, method string, params, out any) error {
		return runtimePageCall(op, cdp, session, method, params, out)
	}
	if attachment != nil {
		p.contextID, p.targetID, p.session = attachment.ContextID, attachment.TargetID, attachment.SessionID
	} else {
		var bc struct {
			ID string `json:"browserContextId"`
		}
		if err = call("", "Target.createBrowserContext", map[string]any{"disposeOnDetach": true}, &bc); err != nil {
			return nil, err
		}
		if !teamRuntimeCDPToken(bc.ID, false) {
			return nil, runtimePageError("context_identity")
		}
		p.contextID = bc.ID
		if err = call("", "Browser.setDownloadBehavior", map[string]any{"browserContextId": bc.ID, "behavior": "deny", "eventsEnabled": true}, nil); err != nil {
			return nil, err
		}
		var target struct {
			ID string `json:"targetId"`
		}
		if err = call("", "Target.createTarget", map[string]any{"url": "about:blank", "browserContextId": bc.ID}, &target); err != nil {
			return nil, err
		}
		if !teamRuntimeCDPToken(target.ID, false) {
			return nil, runtimePageError("target_identity")
		}
		p.targetID = target.ID
		var attached struct {
			ID string `json:"sessionId"`
		}
		if err = call("", "Target.attachToTarget", map[string]any{"targetId": target.ID, "flatten": true}, &attached); err != nil {
			return nil, err
		}
		if !teamRuntimeCDPToken(attached.ID, false) {
			return nil, runtimePageError("session_identity")
		}
		p.session = attached.ID
		// The first event authenticates this exact attachment. Only after ACK does
		// the single consumer take ownership; any later target event is rejected.
		event, err := cdp.NextEvent(op)
		if err != nil {
			return nil, err
		}
		var ae struct {
			Session string `json:"sessionId"`
			Waiting bool   `json:"waitingForDebugger"`
			Info    struct {
				ID      string `json:"targetId"`
				Type    string `json:"type"`
				URL     string `json:"url"`
				Context string `json:"browserContextId"`
			} `json:"targetInfo"`
		}
		if event.Method != "Target.attachedToTarget" || event.SessionID != "" || json.Unmarshal(event.Params, &ae) != nil || ae.Session != p.session || ae.Waiting || ae.Info.ID != p.targetID || ae.Info.Type != "page" || ae.Info.URL != "about:blank" || ae.Info.Context != p.contextID {
			return nil, runtimePageError("attachment")
		}
		if err = cdp.AcknowledgeEvent(event); err != nil {
			return nil, err
		}
	}
	for _, method := range []string{"Page.enable", "DOM.enable", "CSS.enable", "Runtime.enable", "Inspector.enable"} {
		if err = call(p.session, method, map[string]any{}, nil); err != nil {
			return nil, err
		}
	}
	commands := []struct {
		method string
		params any
	}{
		{"Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}},
		{"Page.setInterceptFileChooserDialog", map[string]any{"enabled": true}},
		{"Page.setLifecycleEventsEnabled", map[string]any{"enabled": true}},
		{"Emulation.setDeviceMetricsOverride", map[string]any{"width": spec.Viewport.WidthCSS, "height": spec.Viewport.HeightCSS, "deviceScaleFactor": spec.Viewport.DPR, "mobile": false}},
		{"Emulation.setLocaleOverride", map[string]any{"locale": environment.Locale}},
		{"Emulation.setTimezoneOverride", map[string]any{"timezoneId": environment.Timezone}},
		{"Emulation.setEmulatedMedia", map[string]any{"media": "screen", "features": []any{map[string]any{"name": "prefers-color-scheme", "value": environment.ColorScheme}}}},
	}
	for _, command := range commands {
		if err = call(p.session, command.method, command.params, nil); err != nil {
			return nil, err
		}
	}
	var tree struct {
		Tree struct {
			Frame struct {
				ID     string `json:"id"`
				URL    string `json:"url"`
				Parent string `json:"parentId"`
			} `json:"frame"`
			Children []json.RawMessage `json:"childFrames"`
		} `json:"frameTree"`
	}
	if err = call(p.session, "Page.getFrameTree", map[string]any{}, &tree); err != nil {
		return nil, err
	}
	if tree.Tree.Frame.URL != "about:blank" || tree.Tree.Frame.Parent != "" || len(tree.Tree.Children) != 0 || !teamRuntimeCDPToken(tree.Tree.Frame.ID, false) || attachment != nil && tree.Tree.Frame.ID != attachment.FrameID {
		return nil, runtimePageError("initial_frame")
	}
	p.frame = tree.Tree.Frame.ID
	p.fetch, err = newTeamRuntimeFetchLease(op, cdp, resources, p.session, p.frame, true)
	if err != nil {
		return nil, err
	}
	if err = p.fetch.Enable(op); err != nil {
		return nil, err
	}
	p.fontLoads, err = newTeamRuntimeFontLoads(p.fetch)
	if err != nil {
		return nil, err
	}
	p.done = make(chan error, 1)
	go func() { p.done <- consumeTeamRuntimeCaptureEvents(op, cdp, p.fetch, p.observe) }()
	var nav struct {
		Frame    string `json:"frameId"`
		Loader   string `json:"loaderId"`
		Error    string `json:"errorText"`
		Download bool   `json:"isDownload"`
	}
	if err = call(p.session, "Page.navigate", map[string]any{"url": p.entry}, &nav); err != nil {
		return nil, err
	}
	if nav.Error != "" || nav.Download || nav.Frame != p.frame || !teamRuntimeCDPToken(nav.Loader, false) {
		return nil, runtimePageError("navigation")
	}
	if err = p.waitLoaded(op, nav.Loader); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *teamRuntimePage) observe(ctx context.Context, event teamRuntimeCDPEvent) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if event.SessionID != p.session {
		return runtimePageError("event_session")
	}
	if strings.HasPrefix(event.Method, "Target.") || strings.HasPrefix(event.Method, "ServiceWorker.") || strings.HasPrefix(event.Method, "Browser.") || strings.HasPrefix(event.Method, "WebAudio.") || strings.HasPrefix(event.Method, "Media.") {
		return runtimePageError("unsupported_activity")
	}
	switch event.Method {
	case "CSS.fontsUpdated":
		if p.fontLoads != nil {
			if err := p.fontLoads.Handle(event); err != nil {
				return err
			}
		}
	case "Runtime.exceptionThrown", "Inspector.detached", "Inspector.targetCrashed", "Page.javascriptDialogOpening", "Page.fileChooserOpened", "Page.downloadWillBegin", "Page.interstitialShown", "Page.documentOpened", "Page.frameRequestedNavigation", "Page.frameScheduledNavigation", "Page.navigatedWithinDocument":
		return runtimePageError("unsupported_activity")
	case "Page.frameNavigated":
		var nav struct {
			Frame struct {
				ID     string `json:"id"`
				URL    string `json:"url"`
				Parent string `json:"parentId"`
				Loader string `json:"loaderId"`
			} `json:"frame"`
		}
		if json.Unmarshal(event.Params, &nav) != nil || nav.Frame.ID != p.frame || nav.Frame.URL != p.entry || nav.Frame.Parent != "" || !teamRuntimeCDPToken(nav.Frame.Loader, false) {
			return runtimePageError("navigation")
		}
		p.mu.Lock()
		duplicate := p.navigated
		p.navigated = true
		p.loader = nav.Frame.Loader
		p.mu.Unlock()
		if duplicate {
			return runtimePageError("renavigation")
		}
	case "Page.lifecycleEvent":
		var eventData struct {
			Frame  string `json:"frameId"`
			Loader string `json:"loaderId"`
			Name   string `json:"name"`
		}
		if json.Unmarshal(event.Params, &eventData) != nil || eventData.Frame != p.frame || !teamRuntimeCDPToken(eventData.Loader, false) || eventData.Name == "" {
			return runtimePageError("lifecycle")
		}
		p.mu.Lock()
		// Ignore initial about:blank lifecycle events. A load signal only counts
		// for the document authenticated by frameNavigated and the request chain.
		if p.navigated && eventData.Name == "load" && eventData.Loader == p.loader {
			p.loaded = true
		}
		p.mu.Unlock()
	case "Runtime.executionContextCreated":
		var context struct {
			Context struct {
				Aux struct {
					Frame string `json:"frameId"`
				} `json:"auxData"`
			} `json:"context"`
		}
		if json.Unmarshal(event.Params, &context) != nil || context.Context.Aux.Frame != p.frame {
			return runtimePageError("execution_context")
		}
	}
	// No console payload is read or retained. All accepted events still advance
	// the ordered CDP revision, including DOM/CSS changes that later revert.
	select {
	case p.changed <- struct{}{}:
	default:
	}
	return nil
}

func (p *teamRuntimePage) waitLoaded(ctx context.Context, expectedLoader string) error {
	for {
		p.mu.Lock()
		loaded := p.loaded
		p.mu.Unlock()
		if loaded {
			checkpoint, err := p.fetch.SynchronizeSnapshot(ctx)
			if err != nil {
				return err
			}
			if checkpoint.LoaderID != expectedLoader {
				return runtimePageError("navigation_loader")
			}
			if checkpoint.PendingRequests == 0 && checkpoint.RequiredUnloaded == 0 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.cdp.done:
			return p.cdp.Err()
		case <-p.changed:
		}
	}
}

func (p *teamRuntimePage) Measure(ctx context.Context, fonts func(context.Context, string) (string, error)) (*teamRuntimeStableObservation, error) {
	if p == nil || fonts == nil || ctx == nil {
		return nil, runtimePageError("measurement_input")
	}
	result, err := observeTeamRuntimeStable(ctx, p.cdp, p.session, p.width, p.height, func(ctx context.Context) (teamRuntimeMeasurementFence, error) {
		return p.fetch.MeasurementCheckpoint(ctx, func(ctx context.Context) (string, error) { return fonts(ctx, p.session) })
	})
	if err != nil {
		p.cdp.fail(err)
		return nil, err
	}
	return result, nil
}

func (p *teamRuntimePage) Close() {
	if p == nil {
		return
	}
	p.closeOnce.Do(func() {
		p.cancel()
		_ = p.cdp.Close()
		if p.done != nil {
			<-p.done
		}
		if p.fetch != nil {
			p.fetch.Close()
		}
	})
}
