package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func runtimeTextFixture(t *testing.T) (map[string]any, runtimeCaptureSpec) {
	t.Helper()
	v := runtimeMeasurementFixture(t)
	d := runtimeMeasurementDocument(v)
	ss := v["strings"].([]any)
	ss[25] = "data-team-visual-id"
	// Extend the archived actual six-style snapshot to the current fixed style
	// table for deterministic unit tests. This is not a new browser observation.
	for _, style := range []string{"400", "normal", "1", "hidden", "hidden", "auto", "none", "none", "static", "auto", "normal", "clip"} {
		ss = append(ss, style)
	}
	v["strings"] = ss
	styles := d["layout"].(map[string]any)["styles"].([]any)
	for i, row := range styles {
		r := row.([]any)
		if len(r) > 0 {
			for j := len(ss) - 12; j < len(ss); j++ {
				r = append(r, j)
			}
			styles[i] = r
		}
	}
	b, _, err := parseCandidateBinding([]byte(readRuntimeCandidateCorpus(t).BindingRaw))
	if err != nil {
		t.Fatal(err)
	}
	s, err := parseRuntimeCaptureSpec([]byte(b.Spec.Body))
	if err != nil {
		t.Fatal(err)
	}
	s.Observations = append(s.Observations[:0], struct {
		ID           string `json:"id"`
		TestID       string `json:"test_id"`
		ExpectedText string `json:"expected_text"`
	}{ID: "title"})
	s.Observations[0].TestID = "probe"
	s.Observations[0].ExpectedText = "TEAM_OK"
	return v, s
}

func runtimeTextRead(_ context.Context, _ int) (json.RawMessage, error) {
	return json.RawMessage(`{"fonts":[{"familyName":"Observed Family","postScriptName":"Observed-Regular","isCustomFont":true,"glyphCount":4}]}`), nil
}

func TestTeamRuntimeTextActualRangesAndStableIdentity(t *testing.T) {
	v, s := runtimeTextFixture(t)
	v["strings"].([]any)[30] = "黄😀鹂"
	s.Observations[0].ExpectedText = "黄😀鹂"
	b := runtimeMeasurementDocument(v)["textBoxes"].(map[string]any)
	b["start"] = []int{1}
	b["length"] = []int{2}
	var ids []int
	e, err := observeTeamRuntimeText(context.Background(), runtimeMeasurementJSON(t, v), s, func(ctx context.Context, id int) (json.RawMessage, error) {
		ids = append(ids, id)
		return runtimeTextRead(ctx, id)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != 11 || len(e.Runs) != 1 || e.Runs[0].Boxes[0].Text != "😀" || e.Runs[0].Boxes[0].LengthUTF16 != 2 || e.Runs[0].Fonts[0].GlyphCount != 4 {
		t.Fatalf("wrong actual node/range: %+v", e)
	}
	o := e.Observations[0]
	if !o.TextEqualsExpected || o.DOMText != "黄😀鹂" || len(o.Ancestors) != 3 || len(o.Layout) != 2 || e.FontProvenance != "inconclusive" {
		t.Fatalf("observation %+v", o)
	}
	canonical, _ := runtimeTextCanonical(runtimeMeasurementJSON(t, v))
	m := &teamRuntimeStableObservation{DOM: canonical, DOMSHA256: teamNativeDigest(canonical), Samples: 2, Fence: teamRuntimeMeasurementFence{FontDigest: e.FontObservationSHA256}}
	if err = e.VerifyStable(m); err != nil {
		t.Fatal(err)
	}
	m.Samples = 1
	if e.VerifyStable(m) == nil {
		t.Fatal("one sample accepted")
	}
	m.Samples = 2
	e.Runs[0].Fonts[0].GlyphCount++
	if e.VerifyStable(m) == nil {
		t.Fatal("mutated font accepted")
	}
}

func TestTeamRuntimeTextMissingAmbiguousAndHidden(t *testing.T) {
	for _, name := range []string{"missing", "duplicate", "hidden", "mismatch", "canvas", "shadow", "pseudo"} {
		t.Run(name, func(t *testing.T) {
			v, s := runtimeTextFixture(t)
			d := runtimeMeasurementDocument(v)
			n := d["nodes"].(map[string]any)
			switch name {
			case "missing":
				s.Observations[0].TestID = "other"
			case "duplicate":
				n["attributes"].([]any)[11] = []any{25, 26}
			case "hidden":
				d["layout"].(map[string]any)["nodeIndex"].([]any)[4] = 12
			case "mismatch":
				s.Observations[0].ExpectedText = "other"
			case "canvas":
				v["strings"].([]any)[31] = "CANVAS"
			case "shadow":
				n["shadowRootType"] = map[string]any{"index": []int{9}, "value": []int{26}}
			case "pseudo":
				n["pseudoType"] = map[string]any{"index": []int{9}, "value": []int{26}}
			}
			e, err := observeTeamRuntimeText(context.Background(), runtimeMeasurementJSON(t, v), s, runtimeTextRead)
			if err != nil {
				t.Fatal(err)
			}
			if name == "mismatch" {
				if e.Observations[0].TextEqualsExpected {
					t.Fatal("expected text copied into actual")
				}
				return
			}
			want := map[string]string{"missing": "node_missing", "duplicate": "node_ambiguous", "hidden": "text_not_laid_out", "canvas": "canvas_text_unproven", "shadow": "shadow_dom_unproven", "pseudo": "pseudo_content_unproven"}[name]
			all := append(append([]string{}, e.Gaps...), e.Observations[0].Gaps...)
			if !strings.Contains(strings.Join(all, ","), want) {
				t.Fatalf("gap missing %s %+v", want, e)
			}
		})
	}
}

func TestTeamRuntimeTextRejectsMalformedFontAndRange(t *testing.T) {
	for name, raw := range map[string]string{"missing": "{}", "null": "{\"fonts\":null}", "family_missing": `{"fonts":[{"postScriptName":"A","isCustomFont":true,"glyphCount":1}]}`, "zero": `{"fonts":[{"familyName":"A","postScriptName":"A","isCustomFont":true,"glyphCount":0}]}`, "duplicate": `{"fonts":[{"familyName":"A","postScriptName":"A","isCustomFont":true,"glyphCount":1},{"familyName":"A","postScriptName":"A","isCustomFont":true,"glyphCount":1}]}`} {
		t.Run(name, func(t *testing.T) {
			v, s := runtimeTextFixture(t)
			_, err := observeTeamRuntimeText(context.Background(), runtimeMeasurementJSON(t, v), s, func(context.Context, int) (json.RawMessage, error) { return json.RawMessage(raw), nil })
			if err == nil {
				t.Fatal("accepted")
			}
		})
	}
	v, s := runtimeTextFixture(t)
	v["strings"].([]any)[30] = "😀"
	b := runtimeMeasurementDocument(v)["textBoxes"].(map[string]any)
	b["start"] = []int{1}
	b["length"] = []int{1}
	if _, err := observeTeamRuntimeText(context.Background(), runtimeMeasurementJSON(t, v), s, runtimeTextRead); err == nil || !strings.Contains(err.Error(), "utf16_boundary") {
		t.Fatal("half surrogate", err)
	}
}

func TestTeamRuntimeTextCancellationAndReaderFailure(t *testing.T) {
	v, s := runtimeTextFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	if e, err := observeTeamRuntimeText(ctx, runtimeMeasurementJSON(t, v), s, func(context.Context, int) (json.RawMessage, error) { called = true; return nil, nil }); e != nil || err == nil || called {
		t.Fatal("canceled work")
	}
	if e, err := observeTeamRuntimeText(context.Background(), runtimeMeasurementJSON(t, v), s, func(context.Context, int) (json.RawMessage, error) { return nil, errors.New("lost owned text node") }); e != nil || err == nil {
		t.Fatal("reader error lost")
	}
}

func TestTeamRuntimeTextFontOrderingAndFallback(t *testing.T) {
	a := `{"familyName":"A","postScriptName":"a","isCustomFont":false,"glyphCount":2}`
	b := `{"familyName":"B","postScriptName":"b","isCustomFont":true,"glyphCount":3}`
	v, s := runtimeTextFixture(t)
	observe := func(parts string) *teamRuntimeTextEvidence {
		e, err := observeTeamRuntimeText(context.Background(), runtimeMeasurementJSON(t, v), s, func(context.Context, int) (json.RawMessage, error) {
			return json.RawMessage(`{"fonts":[` + parts + `]}`), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e, f := observe(a+","+b), observe(b+","+a)
	if e.FontObservationSHA256 != f.FontObservationSHA256 || !strings.Contains(strings.Join(e.Gaps, ","), "system_font_source_unproven") {
		t.Fatal("ordering or fallback")
	}
}
