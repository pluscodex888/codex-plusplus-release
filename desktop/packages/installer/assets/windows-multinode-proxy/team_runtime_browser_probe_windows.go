//go:build windows

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	teamvisual "github.com/pluscodex888/codexpp-multinode-proxy/internal/teamvisual"
)

// This is a component of preflight, not the runtime_page_capture capability.
// It operates only on a caller-owned fresh browser pipe, creates its own context,
// and renders a compiled-in trusted page. It never accepts project HTML, URLs,
// JavaScript, browser switches or model input. OS isolation, font identity,
// installed authority and cache lifecycle must still be proved by its caller.
const teamRuntimeProbeHTML = `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline';"><style>html,body{margin:0;width:64px;height:48px;overflow:hidden;background:#ffffff}#probe{position:absolute;left:0;top:0;width:32px;height:48px;background:#1648a8;color:#ffffff;font:10px Arial,sans-serif}</style></head><body><div id="probe">BEFORE_SCRIPT</div><script>document.getElementById('probe').textContent='TEAM_OK';</script></body></html>`

const teamRuntimeProbeRead = `new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(()=>resolve({text:document.getElementById('probe').textContent,width:innerWidth,height:innerHeight}))))`

type teamRuntimeBrowserVersion struct {
	ProtocolVersion string `json:"protocolVersion"`
	Product         string `json:"product"`
	Revision        string `json:"revision"`
	UserAgent       string `json:"userAgent"`
	JSVersion       string `json:"jsVersion"`
}
type teamRuntimeBrowserProbe struct {
	Version         teamRuntimeBrowserVersion `json:"version"`
	Methods         []string                  `json:"methods"`
	Width           int                       `json:"width"`
	Height          int                       `json:"height"`
	PNGSHA256       string                    `json:"png_sha256"`
	RGBASHA256      string                    `json:"rgba_sha256"`
	DOMSHA256       string                    `json:"dom_sha256"`
	FontObservation json.RawMessage           `json:"font_observation"`
	PNG             []byte                    `json:"-"`
	DOM             []byte                    `json:"-"`
}
type teamRuntimeBrowserProbeError struct {
	Stage string
	Cause error
}

func (e *teamRuntimeBrowserProbeError) Error() string {
	return "team_runtime_browser_probe_" + e.Stage + ": " + e.Cause.Error()
}
func (e *teamRuntimeBrowserProbeError) Unwrap() error { return e.Cause }

var errTeamRuntimeBrowserProbe = errors.New("invalid_probe_evidence")

func probeTeamRuntimeBrowser(ctx context.Context, cdp *teamRuntimeCDP) (_ *teamRuntimeBrowserProbe, finalErr error) {
	if ctx == nil || cdp == nil || ctx.Err() != nil {
		return nil, errTeamRuntimeBrowserProbe
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out := &teamRuntimeBrowserProbe{Width: 64, Height: 48}
	call := func(session, method string, params any, result any) error {
		raw, err := json.Marshal(params)
		if err != nil {
			return err
		}
		reply, err := cdp.Call(ctx, session, method, raw)
		if err != nil {
			return &teamRuntimeBrowserProbeError{method, err}
		}
		if len(reply) > 4*1024*1024 || !teamRuntimePipeJSON(reply) {
			return &teamRuntimeBrowserProbeError{method, errTeamRuntimeBrowserProbe}
		}
		if result != nil && json.Unmarshal(reply, result) != nil {
			return &teamRuntimeBrowserProbeError{method, errTeamRuntimeBrowserProbe}
		}
		out.Methods = append(out.Methods, method)
		return nil
	}
	empty := map[string]any{}
	if err := call("", "Browser.getVersion", empty, &out.Version); err != nil {
		return nil, err
	}
	for _, value := range []string{out.Version.ProtocolVersion, out.Version.Product, out.Version.Revision, out.Version.UserAgent, out.Version.JSVersion} {
		if value == "" || len(value) > 512 {
			return nil, errTeamRuntimeBrowserProbe
		}
	}
	var bc struct {
		ID string `json:"browserContextId"`
	}
	if err := call("", "Target.createBrowserContext", map[string]any{"disposeOnDetach": true}, &bc); err != nil {
		return nil, err
	}
	if !teamRuntimeCDPToken(bc.ID, false) {
		return nil, errTeamRuntimeBrowserProbe
	}
	// Disposal is part of success. Failure never leaks an owned context into a
	// later probe; caller closes the whole owned process even on any error.
	defer func() {
		if ctx.Err() != nil {
			if finalErr == nil {
				finalErr = ctx.Err()
			}
			return
		}
		if cdp.Err() != nil {
			if finalErr == nil {
				finalErr = cdp.Err()
			}
			return
		}
		if err := call("", "Target.disposeBrowserContext", map[string]any{"browserContextId": bc.ID}, nil); err != nil && finalErr == nil {
			finalErr = err
		}
	}()
	if err := call("", "Browser.setDownloadBehavior", map[string]any{"behavior": "deny", "browserContextId": bc.ID}, nil); err != nil {
		return nil, err
	}
	var target struct {
		ID string `json:"targetId"`
	}
	if err := call("", "Target.createTarget", map[string]any{"url": "about:blank", "browserContextId": bc.ID}, &target); err != nil {
		return nil, err
	}
	if !teamRuntimeCDPToken(target.ID, false) {
		return nil, errTeamRuntimeBrowserProbe
	}
	var attached struct {
		ID string `json:"sessionId"`
	}
	if err := call("", "Target.attachToTarget", map[string]any{"targetId": target.ID, "flatten": true}, &attached); err != nil {
		return nil, err
	}
	if !teamRuntimeCDPToken(attached.ID, false) {
		return nil, errTeamRuntimeBrowserProbe
	}
	session := attached.ID
	for _, method := range []string{"Page.enable", "DOM.enable", "CSS.enable"} {
		if err := call(session, method, empty, nil); err != nil {
			return nil, err
		}
	}
	if err := call(session, "Emulation.setDeviceMetricsOverride", map[string]any{"width": 64, "height": 48, "deviceScaleFactor": 1, "mobile": false}, nil); err != nil {
		return nil, err
	}
	var tree struct {
		FrameTree struct {
			Frame struct {
				ID  string `json:"id"`
				URL string `json:"url"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := call(session, "Page.getFrameTree", empty, &tree); err != nil {
		return nil, err
	}
	if !teamRuntimeCDPToken(tree.FrameTree.Frame.ID, false) || tree.FrameTree.Frame.URL != "about:blank" {
		return nil, errTeamRuntimeBrowserProbe
	}
	if err := call(session, "Page.setDocumentContent", map[string]any{"frameId": tree.FrameTree.Frame.ID, "html": teamRuntimeProbeHTML}, nil); err != nil {
		return nil, err
	}
	var evaluated struct {
		Result struct {
			Type  string `json:"type"`
			Value struct {
				Text   string `json:"text"`
				Width  int    `json:"width"`
				Height int    `json:"height"`
			} `json:"value"`
		} `json:"result"`
		Exception json.RawMessage `json:"exceptionDetails"`
	}
	if err := call(session, "Runtime.evaluate", map[string]any{"expression": teamRuntimeProbeRead, "awaitPromise": true, "returnByValue": true, "timeout": 2000}, &evaluated); err != nil {
		return nil, err
	}
	if len(evaluated.Exception) != 0 || evaluated.Result.Type != "object" || evaluated.Result.Value.Text != "TEAM_OK" || evaluated.Result.Value.Width != 64 || evaluated.Result.Value.Height != 48 {
		return nil, errTeamRuntimeBrowserProbe
	}
	var shot struct {
		Data string `json:"data"`
	}
	if err := call(session, "Page.captureScreenshot", map[string]any{"format": "png", "fromSurface": true, "captureBeyondViewport": false}, &shot); err != nil {
		return nil, err
	}
	if len(shot.Data) > 1024*1024 {
		return nil, errTeamRuntimeBrowserProbe
	}
	png, err := base64.StdEncoding.Strict().DecodeString(shot.Data)
	if err != nil || len(png) == 0 {
		return nil, errTeamRuntimeBrowserProbe
	}
	out.PNGSHA256 = teamNativeDigest(png)
	measured, err := teamvisual.Compare(ctx, png, png, teamvisual.Binding{Width: 64, Height: 48, ReferenceSHA256: out.PNGSHA256, ActualSHA256: out.PNGSHA256})
	if err != nil {
		return nil, &teamRuntimeBrowserProbeError{"png_decode", err}
	}
	out.PNG = png
	out.RGBASHA256 = measured.ActualPixelsSHA256
	var snapshot json.RawMessage
	if err := call(session, "DOMSnapshot.captureSnapshot", map[string]any{"computedStyles": []string{"color", "background-color", "display", "visibility", "font-family", "font-size"}, "includePaintOrder": true, "includeDOMRects": true}, &snapshot); err != nil {
		return nil, err
	}
	if !teamRuntimeProbeDOM(snapshot) {
		return nil, &teamRuntimeBrowserProbeError{"dom_text", errTeamRuntimeBrowserProbe}
	}
	out.DOM = append([]byte(nil), snapshot...)
	out.DOMSHA256 = teamNativeDigest(snapshot)
	var document struct {
		Root struct {
			NodeID int `json:"nodeId"`
		} `json:"root"`
	}
	if err := call(session, "DOM.getDocument", map[string]any{"depth": 0}, &document); err != nil {
		return nil, err
	}
	if document.Root.NodeID <= 0 {
		return nil, errTeamRuntimeBrowserProbe
	}
	var selected struct {
		NodeID int `json:"nodeId"`
	}
	if err := call(session, "DOM.querySelector", map[string]any{"nodeId": document.Root.NodeID, "selector": "#probe"}, &selected); err != nil {
		return nil, err
	}
	if selected.NodeID <= 0 {
		return nil, errTeamRuntimeBrowserProbe
	}
	var fonts json.RawMessage
	if err := call(session, "CSS.getPlatformFontsForNode", map[string]any{"nodeId": selected.NodeID}, &fonts); err != nil {
		return nil, err
	}
	var observation struct {
		Fonts []struct {
			GlyphCount int    `json:"glyphCount"`
			FamilyName string `json:"familyName"`
		} `json:"fonts"`
	}
	if len(fonts) > 65536 || json.Unmarshal(fonts, &observation) != nil || len(observation.Fonts) == 0 || len(observation.Fonts) > 16 {
		return nil, errTeamRuntimeBrowserProbe
	}
	glyphs := 0
	for _, font := range observation.Fonts {
		if font.GlyphCount < 0 || font.GlyphCount > 128 || font.FamilyName == "" || len(font.FamilyName) > 256 {
			return nil, errTeamRuntimeBrowserProbe
		}
		glyphs += font.GlyphCount
	}
	if glyphs == 0 {
		return nil, errTeamRuntimeBrowserProbe
	}
	out.FontObservation = append([]byte(nil), fonts...)
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// A string-table occurrence alone is not proof of rendered text: the marker
// could appear only in an attribute/script. Require its actual text node and a
// layout node carrying that same string index.
func teamRuntimeProbeDOM(raw []byte) bool {
	var snap struct {
		Strings   []string `json:"strings"`
		Documents []struct {
			Nodes struct {
				NodeType  []int `json:"nodeType"`
				NodeValue []int `json:"nodeValue"`
			} `json:"nodes"`
			Layout struct {
				NodeIndex []int `json:"nodeIndex"`
				Text      []int `json:"text"`
			} `json:"layout"`
		} `json:"documents"`
	}
	if len(raw) > 4*1024*1024 || !teamRuntimePipeJSON(raw) || json.Unmarshal(raw, &snap) != nil || len(snap.Documents) != 1 || len(snap.Strings) > 20000 {
		return false
	}
	d := snap.Documents[0]
	if len(d.Nodes.NodeType) != len(d.Nodes.NodeValue) || len(d.Nodes.NodeType) > 20000 || len(d.Layout.NodeIndex) != len(d.Layout.Text) {
		return false
	}
	found := false
	for i, node := range d.Layout.NodeIndex {
		text := d.Layout.Text[i]
		if node < 0 || node >= len(d.Nodes.NodeType) || text < -1 || text >= len(snap.Strings) {
			return false
		}
		// Chromium uses -1 for absent strings (including non-text layout
		// nodes). It is not evidence of text and must never index the table.
		if text == -1 {
			continue
		}
		if d.Nodes.NodeType[node] == 3 && d.Nodes.NodeValue[node] == text && snap.Strings[text] == "TEAM_OK" {
			found = true
		}
	}
	return found
}

func (r *teamRuntimeBrowserProbe) String() string {
	return fmt.Sprintf("%s protocol=%s viewport=%dx%d", r.Version.Product, r.Version.ProtocolVersion, r.Width, r.Height)
}
