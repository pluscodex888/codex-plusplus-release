package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf16"
)

// These are internal measurements, not a capability or a new wire contract.
// The reader must resolve this exact backend text node on the owned document;
// querying an ancestor is not equivalent (CDP only descends two layout levels).
type teamRuntimeTextFontReader func(context.Context, int) (json.RawMessage, error)

type teamRuntimeTextBox struct {
	StartUTF16  int       `json:"start_utf16"`
	LengthUTF16 int       `json:"length_utf16"`
	Text        string    `json:"text"`
	Bounds      []float64 `json:"bounds"`
}

type teamRuntimeLayoutFact struct {
	BackendNodeID int               `json:"backend_node_id"`
	Bounds        []float64         `json:"bounds"`
	OffsetRect    []float64         `json:"offset_rect"`
	ScrollRect    []float64         `json:"scroll_rect"`
	ClientRect    []float64         `json:"client_rect"`
	PaintOrder    int               `json:"paint_order"`
	Styles        map[string]string `json:"computed_styles"`
}

type teamRuntimePlatformFont struct {
	Family     string `json:"family_name"`
	PostScript string `json:"postscript_name"`
	Custom     bool   `json:"is_custom_font"`
	GlyphCount int    `json:"glyph_count"`
}

type teamRuntimeTextRun struct {
	BackendNodeID int                       `json:"backend_node_id"`
	DOMText       string                    `json:"dom_text"`
	LayoutText    string                    `json:"layout_text"`
	Layout        teamRuntimeLayoutFact     `json:"layout"`
	Boxes         []teamRuntimeTextBox      `json:"text_boxes"`
	Fonts         []teamRuntimePlatformFont `json:"platform_fonts"`
	// Usage is node aggregate. CDP cannot assign a font to an individual box,
	// character, or ligature, and glyph count must not be compared to rune count.
	FontScope string `json:"font_scope"`
}

type teamRuntimeTextObservation struct {
	ID                 string                  `json:"id"`
	TestID             string                  `json:"test_id"`
	ExpectedText       string                  `json:"expected_text"`
	DOMText            string                  `json:"dom_text"`
	TextEqualsExpected bool                    `json:"text_equals_expected"`
	BackendNodeID      int                     `json:"backend_node_id"`
	TextNodes          []int                   `json:"text_nodes"`
	Layout             []teamRuntimeLayoutFact `json:"layout"`
	Ancestors          []teamRuntimeLayoutFact `json:"ancestor_layout"`
	Gaps               []string                `json:"gaps"`
}

type teamRuntimeTextEvidence struct {
	DOMSHA256             string                       `json:"dom_sha256"`
	FontObservationSHA256 string                       `json:"font_observation_sha256"`
	Runs                  []teamRuntimeTextRun         `json:"text_runs"`
	Observations          []teamRuntimeTextObservation `json:"observations"`
	Gaps                  []string                     `json:"gaps"`
	// Layout facts do not prove contrast, complete visibility or font origins.
	FontProvenance   string                `json:"font_provenance"`
	VisualAcceptance string                `json:"visual_acceptance"`
	FontLoads        []teamRuntimeFontLoad `json:"font_loads"`
	fontBytes        []byte
}

func runtimeTextError(code string) error { return errors.New("team_runtime_text_" + code) }

func runtimeTextCanonical(raw []byte) ([]byte, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value any
	if err := d.Decode(&value); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	if err := e.Encode(value); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func runtimeTextFonts(raw []byte) ([]teamRuntimePlatformFont, error) {
	var wire struct {
		Fonts []struct {
			Family     *string `json:"familyName"`
			PostScript *string `json:"postScriptName"`
			Custom     *bool   `json:"isCustomFont"`
			Glyphs     *int    `json:"glyphCount"`
		} `json:"fonts"`
	}
	if len(raw) > 65536 || !teamRuntimePipeJSON(raw) || json.Unmarshal(raw, &wire) != nil || wire.Fonts == nil || len(wire.Fonts) > 128 {
		return nil, runtimeTextError("fonts")
	}
	out := make([]teamRuntimePlatformFont, 0, len(wire.Fonts))
	seen := map[string]bool{}
	for _, f := range wire.Fonts {
		if f.Family == nil || f.PostScript == nil || f.Custom == nil || f.Glyphs == nil || len(*f.Family) > 512 || len(*f.PostScript) > 512 || *f.Glyphs < 1 || *f.Glyphs > 16777216 {
			return nil, runtimeTextError("fonts")
		}
		// Empty platform names are reported, not replaced with CSS family names.
		key := *f.PostScript + "\x00" + *f.Family
		if *f.Custom {
			key += "\x01"
		}
		if seen[key] {
			return nil, runtimeTextError("duplicate_font")
		}
		seen[key] = true
		out = append(out, teamRuntimePlatformFont{*f.Family, *f.PostScript, *f.Custom, *f.Glyphs})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Custom != b.Custom {
			return !a.Custom
		}
		if a.PostScript != b.PostScript {
			return a.PostScript < b.PostScript
		}
		return a.Family < b.Family
	})
	return out, nil
}

// Observe the full DOM snapshot and every laid-out text node, even when it is
// outside a requested observation. No #probe, known glyph count, arbitrary JS,
// model selector, text/style rewrite, or font-success shortcut is used here.
// Call this within the existing Fetch.MeasurementCheckpoint; its digest is the
// checkpoint's font digest. Node-handle discovery belongs before that fence.
func observeTeamRuntimeText(ctx context.Context, rawDOM []byte, spec runtimeCaptureSpec, read teamRuntimeTextFontReader) (*teamRuntimeTextEvidence, error) {
	if ctx == nil || read == nil {
		return nil, runtimeTextError("input")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	styles := teamRuntimeCaptureStyles()
	if err := validateTeamRuntimeDOM(rawDOM, len(styles)); err != nil {
		return nil, err
	}
	// Validate the original spec again so callers cannot inject selector syntax.
	specRaw, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	if _, err = parseRuntimeCaptureSpec(specRaw); err != nil {
		return nil, err
	}
	canonical, err := runtimeTextCanonical(rawDOM)
	if err != nil {
		return nil, err
	}
	var snap struct {
		Documents []runtimeDOMDocument
		Strings   []string
	}
	if err = json.Unmarshal(rawDOM, &snap); err != nil {
		return nil, err
	}
	d, ss := snap.Documents[0], snap.Strings
	str := func(i int) string {
		if i < 0 {
			return ""
		}
		return ss[i]
	}
	out := &teamRuntimeTextEvidence{DOMSHA256: teamNativeDigest(canonical), Runs: []teamRuntimeTextRun{}, Observations: []teamRuntimeTextObservation{}, Gaps: []string{}, FontProvenance: "inconclusive", VisualAcceptance: "not_evaluated"}
	layouts := make(map[int][]int)
	for i, node := range d.Layout.NodeIndex {
		layouts[node] = append(layouts[node], i)
	}
	layoutFact := func(i int) teamRuntimeLayoutFact {
		values := map[string]string{}
		for j, value := range d.Layout.Styles[i] {
			values[styles[j]] = str(value)
		}
		return teamRuntimeLayoutFact{d.Nodes.BackendNodeID[d.Layout.NodeIndex[i]], append([]float64{}, d.Layout.Bounds[i]...), append([]float64{}, d.Layout.OffsetRects[i]...), append([]float64{}, d.Layout.ScrollRects[i]...), append([]float64{}, d.Layout.ClientRects[i]...), d.Layout.PaintOrders[i], values}
	}
	boxes := map[int][]teamRuntimeTextBox{}
	units := map[int][]uint16{}
	for i, layout := range d.TextBoxes.LayoutIndex {
		u, ok := units[layout]
		if !ok {
			u = utf16.Encode([]rune(str(d.Layout.Text[layout])))
			units[layout] = u
		}
		start, length := d.TextBoxes.Start[i], d.TextBoxes.Length[i]
		end := start + length
		// Reject half-surrogate ranges instead of silently decoding U+FFFD.
		boundary := func(p int) bool {
			return p == 0 || p == len(u) || !(u[p] >= 0xdc00 && u[p] <= 0xdfff && u[p-1] >= 0xd800 && u[p-1] <= 0xdbff)
		}
		if !boundary(start) || !boundary(end) {
			return nil, runtimeTextError("utf16_boundary")
		}
		boxes[layout] = append(boxes[layout], teamRuntimeTextBox{start, length, string(utf16.Decode(u[start:end])), append([]float64{}, d.TextBoxes.Bounds[i]...)})
	}
	fonts := map[int][]teamRuntimePlatformFont{}
	for i, node := range d.Layout.NodeIndex {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if d.Layout.Text[i] < 0 || str(d.Layout.Text[i]) == "" {
			continue
		}
		if d.Nodes.NodeType[node] != 3 {
			out.Gaps = append(out.Gaps, "non_text_layout")
			continue
		}
		backend := d.Nodes.BackendNodeID[node]
		f, ok := fonts[backend]
		if !ok {
			raw, e := read(ctx, backend)
			if e != nil {
				return nil, e
			}
			if err = ctx.Err(); err != nil {
				return nil, err
			}
			f, e = runtimeTextFonts(raw)
			if e != nil {
				return nil, e
			}
			fonts[backend] = f
		}
		b := boxes[i]
		if b == nil {
			b = []teamRuntimeTextBox{}
			out.Gaps = append(out.Gaps, "text_boxes_missing")
		}
		if len(f) == 0 {
			out.Gaps = append(out.Gaps, "platform_font_missing")
		}
		for _, font := range f {
			if !font.Custom {
				out.Gaps = append(out.Gaps, "system_font_source_unproven")
			} else {
				out.Gaps = append(out.Gaps, "custom_font_source_unproven")
			}
		}
		out.Runs = append(out.Runs, teamRuntimeTextRun{backend, str(d.Nodes.NodeValue[node]), str(d.Layout.Text[i]), layoutFact(i), b, f, "text_node_aggregate"})
	}
	if len(d.Nodes.ShadowRootType.Index) > 0 {
		out.Gaps = append(out.Gaps, "shadow_dom_unproven")
	}
	if len(d.Nodes.PseudoType.Index) > 0 {
		out.Gaps = append(out.Gaps, "pseudo_content_unproven")
	}
	byTest := map[string][]int{}
	for node, attrs := range d.Nodes.Attributes {
		if strings.EqualFold(str(d.Nodes.NodeName[node]), "CANVAS") {
			out.Gaps = append(out.Gaps, "canvas_text_unproven")
		}
		for i := 0; i < len(attrs); i += 2 {
			if str(attrs[i]) == "data-team-visual-id" {
				byTest[str(attrs[i+1])] = append(byTest[str(attrs[i+1])], node)
			}
		}
	}
	for _, want := range spec.Observations {
		o := teamRuntimeTextObservation{ID: want.ID, TestID: want.TestID, ExpectedText: want.ExpectedText, TextNodes: []int{}, Layout: []teamRuntimeLayoutFact{}, Ancestors: []teamRuntimeLayoutFact{}, Gaps: []string{}}
		matches := byTest[want.TestID]
		if len(matches) != 1 {
			if len(matches) == 0 {
				o.Gaps = append(o.Gaps, "node_missing")
			} else {
				o.Gaps = append(o.Gaps, "node_ambiguous")
			}
			out.Observations = append(out.Observations, o)
			continue
		}
		root := matches[0]
		o.BackendNodeID = d.Nodes.BackendNodeID[root]
		desc := make([]bool, len(d.Nodes.NodeType))
		desc[root] = true
		var text strings.Builder
		for node := root; node < len(desc); node++ {
			if node != root {
				desc[node] = desc[d.Nodes.ParentIndex[node]]
			}
			if !desc[node] {
				continue
			}
			if d.Nodes.NodeType[node] == 3 {
				text.WriteString(str(d.Nodes.NodeValue[node]))
				o.TextNodes = append(o.TextNodes, d.Nodes.BackendNodeID[node])
				if len(layouts[node]) == 0 && strings.TrimSpace(str(d.Nodes.NodeValue[node])) != "" {
					o.Gaps = append(o.Gaps, "text_not_laid_out")
				}
			}
			for _, i := range layouts[node] {
				o.Layout = append(o.Layout, layoutFact(i))
			}
		}
		o.DOMText = text.String()
		o.TextEqualsExpected = o.DOMText == o.ExpectedText
		if len(o.Layout) == 0 {
			o.Gaps = append(o.Gaps, "layout_missing")
		}
		for parent := d.Nodes.ParentIndex[root]; parent >= 0; parent = d.Nodes.ParentIndex[parent] {
			for _, i := range layouts[parent] {
				o.Ancestors = append(o.Ancestors, layoutFact(i))
			}
		}
		o.Gaps = runtimeTextUnique(o.Gaps)
		out.Observations = append(out.Observations, o)
		if raw, e := json.Marshal(out); e != nil || len(raw) > 131072 {
			return nil, runtimeTextError("evidence_budget")
		}
	}
	out.Gaps = runtimeTextUnique(out.Gaps)
	// Font digest includes actual node identities, ranges/layout text and DOM
	// identity. Sorting platform-font results only removes protocol map order.
	err = out.bindFontLoads(nil)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(out)
	if err != nil || len(raw) > 131072 {
		return nil, runtimeTextError("evidence_budget")
	}
	return out, ctx.Err()
}

func runtimeTextUnique(values []string) []string {
	sort.Strings(values)
	out := make([]string, 0, len(values))
	for _, v := range values {
		if len(out) == 0 || out[len(out)-1] != v {
			out = append(out, v)
		}
	}
	return out
}

// Reuse the original two-sample PNG/DOM fence. A later read or an unrelated
// digest cannot be presented as the font/text observation of that screenshot.
func (e *teamRuntimeTextEvidence) VerifyStable(measured *teamRuntimeStableObservation) error {
	if e == nil || measured == nil || e.FontProvenance != "inconclusive" || e.VisualAcceptance != "not_evaluated" || measured.Samples < 2 || measured.Samples > 3 || measured.DOMSHA256 != e.DOMSHA256 || teamNativeDigest(measured.DOM) != e.DOMSHA256 || measured.Fence.FontDigest != e.FontObservationSHA256 || teamNativeDigest(e.fontBytes) != e.FontObservationSHA256 {
		return runtimeTextError("stable_identity")
	}
	// Recompute from exported values so mutation after observation is rejected.
	raw, err := e.fontPayload()
	if err != nil || !bytes.Equal(raw, e.fontBytes) {
		return runtimeTextError("stable_identity")
	}
	return nil
}

func (e *teamRuntimeTextEvidence) fontPayload() ([]byte, error) {
	return json.Marshal(struct {
		DOM          string                       `json:"dom_sha256"`
		Runs         []teamRuntimeTextRun         `json:"text_runs"`
		Loads        []teamRuntimeFontLoad        `json:"font_loads"`
		Observations []teamRuntimeTextObservation `json:"observations"`
		Gaps         []string                     `json:"gaps"`
		Provenance   string                       `json:"font_provenance"`
		Acceptance   string                       `json:"visual_acceptance"`
	}{e.DOMSHA256, e.Runs, e.FontLoads, e.Observations, e.Gaps, e.FontProvenance, e.VisualAcceptance})
}
func (e *teamRuntimeTextEvidence) bindFontLoads(loads []teamRuntimeFontLoad) error {
	e.FontLoads = append([]teamRuntimeFontLoad{}, loads...)
	var err error
	e.fontBytes, err = e.fontPayload()
	if err != nil {
		return err
	}
	e.FontObservationSHA256 = teamNativeDigest(e.fontBytes)
	raw, err := json.Marshal(e)
	if err != nil || len(raw) > 131072 {
		return runtimeTextError("evidence_budget")
	}
	return nil
}
