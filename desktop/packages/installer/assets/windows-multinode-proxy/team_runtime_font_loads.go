package main

import (
	"encoding/json"
	"strings"
	"sync"
)

// Retains browser-reported font load facts on the ORIGINAL page event consumer.
// A load is not proof that a particular glyph used that file. These facts are
// deliberately kept separate from CSS.getPlatformFontsForNode name matches.
type teamRuntimeFontLoad struct {
	Sequence       uint64 `json:"event_sequence"`
	Family         string `json:"css_family"`
	PlatformFamily string `json:"platform_family"`
	Style          string `json:"style"`
	Weight         string `json:"weight"`
	SourceSHA256   string `json:"source_value_sha256"`
	ResourceID     string `json:"resource_id,omitempty"`
	ResourceSHA256 string `json:"resource_sha256,omitempty"`
	ResourcePath   string `json:"request_path,omitempty"`
	ResourceIndex  int    `json:"resource_index"`
	Served         int    `json:"served"`
	Loaded         int    `json:"loading_finished"`
	State          string `json:"state"`
}

type teamRuntimeFontLoads struct {
	mu       sync.Mutex
	fetch    *teamRuntimeFetch
	sequence uint64
	rows     []teamRuntimeFontLoad
}

func newTeamRuntimeFontLoads(f *teamRuntimeFetch) (*teamRuntimeFontLoads, error) {
	if f == nil || f.cdp == nil || f.resources == nil || !teamRuntimeCDPToken(f.session, false) {
		return nil, runtimeTextError("font_load_owner")
	}
	return &teamRuntimeFontLoads{fetch: f, rows: []teamRuntimeFontLoad{}}, nil
}

func (l *teamRuntimeFontLoads) Handle(event teamRuntimeCDPEvent) error {
	if l == nil || l.fetch == nil || event.Method != "CSS.fontsUpdated" || event.SessionID != l.fetch.session || event.owner != l.fetch.cdp || event.sequence == 0 {
		return runtimeTextError("font_load_event")
	}
	var p struct {
		Font *struct {
			Family   *string `json:"fontFamily"`
			Platform *string `json:"platformFontFamily"`
			Style    *string `json:"fontStyle"`
			Weight   *string `json:"fontWeight"`
			Source   *string `json:"src"`
		} `json:"font"`
	}
	if len(event.Params) > 32768 || !teamRuntimePipeJSON(event.Params) || json.Unmarshal(event.Params, &p) != nil {
		return runtimeTextError("font_load_event")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if event.sequence <= l.sequence {
		return runtimeTextError("font_load_order")
	}
	l.sequence = event.sequence
	if p.Font == nil {
		return nil
	} // A change notification, not a successful load.
	f := p.Font
	if f.Family == nil || f.Platform == nil || f.Style == nil || f.Weight == nil || f.Source == nil || len(*f.Family) > 512 || len(*f.Platform) > 512 || len(*f.Style) > 128 || len(*f.Weight) > 128 || len(*f.Source) > 4096 || len(l.rows) >= 256 {
		return runtimeTextError("font_load_fields")
	}
	r := teamRuntimeFontLoad{Sequence: event.sequence, Family: *f.Family, PlatformFamily: *f.Platform, Style: *f.Style, Weight: *f.Weight, SourceSHA256: teamNativeDigest([]byte(*f.Source)), ResourceIndex: -1, State: "source_unproven"}
	// Unknown/local/data sources remain explicit gaps and are not echoed (a URL
	// may contain secrets). Only the frozen origin and exact canonical path map.
	if strings.HasPrefix(*f.Source, teamRuntimeOrigin) {
		path := strings.TrimPrefix(*f.Source, teamRuntimeOrigin)
		if runtimeRequestPath(path) {
			for i, resource := range l.fetch.resources.manifest.Resources {
				if resource.RequestPath != path || resource.Kind != "font" {
					continue
				}
				data, err := l.fetch.resources.Read(path)
				if err != nil {
					return err
				}
				valid := data.Index == i && data.Resource == resource && teamNativeDigest(data.Bytes) == resource.SHA256
				clearRuntimeBytes(data.Bytes)
				if !valid {
					return runtimeTextError("font_resource_changed")
				}
				r.ResourceIndex, r.ResourceID, r.ResourceSHA256, r.ResourcePath = i, resource.ID, resource.SHA256, path
				r.State = "resource_bytes_pinned"
			}
		}
	}
	l.rows = append(l.rows, r)
	return nil
}

func (l *teamRuntimeFontLoads) Snapshot() ([]teamRuntimeFontLoad, error) {
	if l == nil || l.fetch == nil {
		return nil, runtimeTextError("font_load_owner")
	}
	// Snapshot verifies the original live resource handles and source bytes.
	loaded, err := l.fetch.Snapshot()
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := append([]teamRuntimeFontLoad{}, l.rows...)
	for i := range out {
		r := &out[i]
		if r.ResourceIndex < 0 {
			continue
		}
		if r.ResourceIndex >= len(loaded) {
			return nil, runtimeTextError("font_resource_snapshot")
		}
		s := loaded[r.ResourceIndex]
		if s.Index != r.ResourceIndex || s.ResourceID != r.ResourceID || s.SHA256 != r.ResourceSHA256 {
			return nil, runtimeTextError("font_resource_snapshot")
		}
		r.Served, r.Loaded = s.Served, s.Loaded
		if r.Served > 0 && r.Loaded > 0 {
			r.State = "browser_load_and_resource_observed"
		}
	}
	return out, nil
}
