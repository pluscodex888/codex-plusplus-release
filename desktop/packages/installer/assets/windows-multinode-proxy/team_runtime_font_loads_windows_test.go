//go:build windows

package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func runtimeFontLoadEvent(f *teamRuntimeFetch, sequence uint64, src string) teamRuntimeCDPEvent {
	raw, _ := json.Marshal(map[string]any{"font": map[string]any{"fontFamily": "Declared", "platformFontFamily": "Actual", "fontStyle": "normal", "fontWeight": "400", "src": src}})
	return teamRuntimeCDPEvent{Method: "CSS.fontsUpdated", SessionID: f.session, Params: raw, sequence: sequence, owner: f.cdp}
}

func TestTeamRuntimeFontLoadOriginalResourcesAndConsumer(t *testing.T) {
	f, browser, ctx, in, m := runtimeFetchFixture(t)
	l, err := newTeamRuntimeFontLoads(f)
	if err != nil {
		t.Fatal(err)
	}
	p := &teamRuntimePage{session: f.session, fontLoads: l, changed: make(chan struct{}, 1)}
	index := -1
	for i, r := range m.Resources {
		if r.Kind == "font" {
			index = i
			break
		}
	}
	if index < 0 {
		t.Fatal("font fixture")
	}
	r := m.Resources[index]
	if err = p.observe(ctx, runtimeFontLoadEvent(f, 1, teamRuntimeOrigin+r.RequestPath)); err != nil {
		t.Fatal(err)
	}
	rows, err := l.Snapshot()
	if err != nil || len(rows) != 1 || rows[0].State != "resource_bytes_pinned" || rows[0].Loaded != 0 || rows[0].ResourceSHA256 != r.SHA256 {
		t.Fatal("load invented", rows, err)
	}
	// Establish the original document loader before its font request; do not
	// bypass the Fetch state machine by assigning loader/finished fields.
	for i, resource := range m.Resources[:index+1] {
		runtimeFetchNetwork(t, f, ctx, resource, i)
		runtimeFetchSupply(t, f, browser, ctx, in, resource, i)
		if _, err = f.Handle(ctx, runtimeFetchResponse(resource, i)); err != nil {
			t.Fatal(err)
		}
		if _, err = f.Handle(ctx, runtimeFetchEvent("Network.loadingFinished", map[string]any{"requestId": "net." + strconv.Itoa(i), "timestamp": 1.25, "encodedDataLength": float64(resource.SizeBytes) + 100})); err != nil {
			t.Fatal(err)
		}
	}
	rows, err = l.Snapshot()
	if err != nil || rows[0].State != "browser_load_and_resource_observed" || rows[0].Served != 1 || rows[0].Loaded != 1 {
		t.Fatal(rows, err)
	}
	// Even a same-named actual platform font cannot turn this load into unique
	// glyph-to-file provenance. The text evidence always keeps that limitation.
	rows[0].ResourceSHA256 = "mutated"
	again, err := l.Snapshot()
	if err != nil || again[0].ResourceSHA256 != r.SHA256 {
		t.Fatal("mutable ledger", err)
	}
	if err = p.observe(ctx, runtimeFontLoadEvent(f, 2, "https://else.invalid/font?token=private")); err != nil {
		t.Fatal(err)
	}
	rows, err = l.Snapshot()
	raw, _ := json.Marshal(rows)
	if err != nil || strings.Contains(string(raw), "token") || rows[1].State != "source_unproven" {
		t.Fatal("unknown source leak or promotion", err)
	}
	f.resources.Close()
	if _, err = l.Snapshot(); err == nil {
		t.Fatal("expired resource retained authority")
	}
}

func TestTeamRuntimeFontLoadRejectsForeignAndMalformed(t *testing.T) {
	for _, mode := range []string{"session", "owner", "sequence", "method", "fields", "order"} {
		t.Run(mode, func(t *testing.T) {
			f, _, _, _, _ := runtimeFetchFixture(t)
			l, err := newTeamRuntimeFontLoads(f)
			if err != nil {
				t.Fatal(err)
			}
			e := runtimeFontLoadEvent(f, 1, "local-font")
			switch mode {
			case "session":
				e.SessionID = "foreign"
			case "owner":
				e.owner = nil
			case "sequence":
				e.sequence = 0
			case "method":
				e.Method = "Runtime.consoleAPICalled"
			case "fields":
				e.Params = json.RawMessage(`{"font":{"fontFamily":"forged"}}`)
			case "order":
				if err = l.Handle(e); err != nil {
					t.Fatal(err)
				}
			}
			if l.Handle(e) == nil {
				t.Fatal("bad source event accepted")
			}
		})
	}
}
