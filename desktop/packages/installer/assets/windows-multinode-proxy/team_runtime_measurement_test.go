package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
)

func runtimeMeasurementFixture(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile("testdata/runtime-browser-probe/chrome-154-dom.json")
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err = json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}
func runtimeMeasurementDocument(v map[string]any) map[string]any {
	return v["documents"].([]any)[0].(map[string]any)
}
func runtimeMeasurementJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestTeamRuntimeMeasurementActualDOM(t *testing.T) {
	raw, err := os.ReadFile("testdata/runtime-browser-probe/chrome-154-dom.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = validateTeamRuntimeDOM(raw, 6); err != nil {
		t.Fatal("archived actual Chrome 154 tables rejected:", err)
	}
	// Empty optional rects/styles and duplicate paint orders are real, valid
	// CDP output. This test reuses those bytes; it does not rerun a browser.
	fixture := runtimeMeasurementFixture(t)
	fixture["strings"].([]any)[30] = "黄😀鹂"
	b := runtimeMeasurementDocument(fixture)["textBoxes"].(map[string]any)
	b["start"], b["length"] = []any{1}, []any{2}
	if err = validateTeamRuntimeDOM(runtimeMeasurementJSON(t, fixture), 6); err != nil {
		t.Fatal("UTF-16 surrogate pair rejected", err)
	}
	fixture["strings"].([]any)[30] = "null"
	b["start"], b["length"] = []any{0}, []any{4}
	if err = validateTeamRuntimeDOM(runtimeMeasurementJSON(t, fixture), 6); err != nil {
		t.Fatal("literal string null rejected", err)
	}
}

func TestTeamRuntimeMeasurementInvalidDOM(t *testing.T) {
	cases := map[string]func(map[string]any){
		"rare_missing_index": func(v map[string]any) {
			runtimeMeasurementDocument(v)["nodes"].(map[string]any)["inputValue"] = map[string]any{"value": []any{}}
		},
		"rare_missing_value": func(v map[string]any) {
			runtimeMeasurementDocument(v)["nodes"].(map[string]any)["inputValue"] = map[string]any{"index": []any{}}
		},
		"rare_boolean_value": func(v map[string]any) {
			runtimeMeasurementDocument(v)["nodes"].(map[string]any)["inputChecked"] = map[string]any{"index": []any{}, "value": []any{}}
		},
		"second_document": func(v map[string]any) { v["documents"] = append(v["documents"].([]any), runtimeMeasurementDocument(v)) },
		"missing_header":  func(v map[string]any) { delete(runtimeMeasurementDocument(v), "documentURL") },
		"null_header":     func(v map[string]any) { runtimeMeasurementDocument(v)["documentURL"] = nil },
		"cycle_parent": func(v map[string]any) {
			runtimeMeasurementDocument(v)["nodes"].(map[string]any)["parentIndex"].([]any)[12] = 12
		},
		"null_parent": func(v map[string]any) {
			runtimeMeasurementDocument(v)["nodes"].(map[string]any)["parentIndex"].([]any)[12] = nil
		},
		"node_table_length": func(v map[string]any) { runtimeMeasurementDocument(v)["nodes"].(map[string]any)["nodeValue"] = []any{} },
		"last_node_string": func(v map[string]any) {
			runtimeMeasurementDocument(v)["nodes"].(map[string]any)["nodeValue"].([]any)[12] = 999
		},
		"backend_duplicate": func(v map[string]any) {
			runtimeMeasurementDocument(v)["nodes"].(map[string]any)["backendNodeId"].([]any)[12] = 1
		},
		"attribute_odd": func(v map[string]any) {
			runtimeMeasurementDocument(v)["nodes"].(map[string]any)["attributes"].([]any)[9] = []any{25}
		},
		"attribute_bad_string": func(v map[string]any) {
			// -1 is the real browser's empty attribute value sentinel; -2
			// remains invalid. Empty names are tested independently.
			runtimeMeasurementDocument(v)["nodes"].(map[string]any)["attributes"].([]any)[9] = []any{25, -2}
		},
		"rare_duplicate": func(v map[string]any) {
			runtimeMeasurementDocument(v)["nodes"].(map[string]any)["inputValue"] = map[string]any{"index": []any{9, 9}, "value": []any{30, 30}}
		},
		"rare_mismatch": func(v map[string]any) {
			runtimeMeasurementDocument(v)["nodes"].(map[string]any)["inputValue"] = map[string]any{"index": []any{9}, "value": []any{}}
		},
		"nested_document": func(v map[string]any) {
			runtimeMeasurementDocument(v)["nodes"].(map[string]any)["contentDocumentIndex"] = map[string]any{"index": []any{9}, "value": []any{0}}
		},
		"layout_node": func(v map[string]any) {
			runtimeMeasurementDocument(v)["layout"].(map[string]any)["nodeIndex"].([]any)[4] = 99
		},
		"layout_missing_paint": func(v map[string]any) {
			delete(runtimeMeasurementDocument(v)["layout"].(map[string]any), "paintOrders")
		},
		"layout_style_count": func(v map[string]any) {
			runtimeMeasurementDocument(v)["layout"].(map[string]any)["styles"].([]any)[4] = []any{6}
		},
		"negative_width": func(v map[string]any) {
			runtimeMeasurementDocument(v)["layout"].(map[string]any)["bounds"].([]any)[4] = []any{-2, 0, -1, 3}
		},
		"missing_bounds": func(v map[string]any) {
			runtimeMeasurementDocument(v)["layout"].(map[string]any)["bounds"].([]any)[4] = []any{}
		},
		"nullable_dom_rect": func(v map[string]any) {
			runtimeMeasurementDocument(v)["layout"].(map[string]any)["offsetRects"].([]any)[4] = nil
		},
		"text_box_uses_node_index": func(v map[string]any) {
			runtimeMeasurementDocument(v)["textBoxes"].(map[string]any)["layoutIndex"].([]any)[0] = 10
		},
		"text_box_overflow": func(v map[string]any) {
			runtimeMeasurementDocument(v)["textBoxes"].(map[string]any)["length"].([]any)[0] = 8
		},
		"missing_text_boxes": func(v map[string]any) { delete(runtimeMeasurementDocument(v), "textBoxes") },
		"utf16_overflow": func(v map[string]any) {
			v["strings"].([]any)[30] = "黄😀鹂"
			runtimeMeasurementDocument(v)["textBoxes"].(map[string]any)["length"].([]any)[0] = 5
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			v := runtimeMeasurementFixture(t)
			mutate(v)
			if err := validateTeamRuntimeDOM(runtimeMeasurementJSON(t, v), 6); err == nil {
				t.Fatal("malformed complete table accepted")
			}
		})
	}
	t.Run("budget", func(t *testing.T) {
		if validateTeamRuntimeDOM(bytes.Repeat([]byte(" "), teamRuntimeDOMBudget+1), 6) == nil {
			t.Fatal("oversized DOM accepted")
		}
	})
}

func TestTeamRuntimeMeasurementRepeatedTextBoxes(t *testing.T) {
	v := runtimeMeasurementFixture(t)
	v["strings"].([]any)[30] = strings.Repeat("黄😀", 10000)
	b := runtimeMeasurementDocument(v)["textBoxes"].(map[string]any)
	indices, starts, lengths, bounds := []any{}, []any{}, []any{}, []any{}
	for i := 0; i < 10000; i++ {
		indices = append(indices, 4)
		starts = append(starts, i*3)
		lengths = append(lengths, 3)
		bounds = append(bounds, []any{-0.5, i, 10.25, 1})
	}
	b["layoutIndex"], b["start"], b["length"], b["bounds"] = indices, starts, lengths, bounds
	if err := validateTeamRuntimeDOM(runtimeMeasurementJSON(t, v), 6); err != nil {
		t.Fatal("bounded repeated text boxes rejected:", err)
	}
}

type runtimeMeasurementMock struct {
	t                   *testing.T
	dom                 [][]byte
	shots               [][]byte
	domCalls, shotCalls int
	malformedShot       bool
	lastMethod          string
}

func (m *runtimeMeasurementMock) Call(ctx context.Context, session, method string, params json.RawMessage) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if session != "capture_session" {
		m.t.Fatal("wrong session")
	}
	m.lastMethod = method
	switch method {
	case "DOMSnapshot.captureSnapshot":
		var p struct {
			ComputedStyles                     []string
			IncludePaintOrder, IncludeDOMRects bool
		}
		if json.Unmarshal(params, &p) != nil || len(p.ComputedStyles) != len(teamRuntimeCaptureStyles()) || !p.IncludePaintOrder || !p.IncludeDOMRects {
			m.t.Fatal("incomplete fixed DOM request")
		}
		i := m.domCalls
		m.domCalls++
		if i >= len(m.dom) {
			m.t.Fatal("unexpected DOM call")
		}
		return m.dom[i], nil
	case "Page.captureScreenshot":
		if string(params) != `{"format":"png","fromSurface":true,"captureBeyondViewport":false}` {
			m.t.Fatal("screenshot cropped or overridden")
		}
		i := m.shotCalls
		m.shotCalls++
		if i >= len(m.shots) {
			m.t.Fatal("unexpected screenshot")
		}
		if m.malformedShot {
			return json.RawMessage(`{"data":"%%%"}`), nil
		}
		return json.Marshal(map[string]any{"data": base64.StdEncoding.EncodeToString(m.shots[i])})
	default:
		m.t.Fatal("unexpected command:", method)
		return nil, errors.New("unexpected")
	}
}
func runtimeMeasurementDOM(t *testing.T, text string) []byte {
	v := runtimeMeasurementFixture(t)
	v["strings"].([]any)[30] = text
	d := runtimeMeasurementDocument(v)
	d["layout"].(map[string]any)["bounds"].([]any)[4] = []any{0.25, -0.5, 51.125, 13.5}
	d["textBoxes"].(map[string]any)["length"] = []any{len(text)}
	styles := d["layout"].(map[string]any)["styles"].([]any)
	for i := range styles {
		if len(styles[i].([]any)) > 0 {
			row := make([]any, len(teamRuntimeCaptureStyles()))
			for j := range row {
				row[j] = 6
			}
			styles[i] = row
		}
	}
	return runtimeMeasurementJSON(t, v)
}
func runtimeMeasurementPNG(t *testing.T, c color.NRGBA, level png.CompressionLevel) []byte {
	im := image.NewNRGBA(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			im.SetNRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: level}).Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func runtimeMeasurementCheckpoint() teamRuntimeMeasurementFence {
	return teamRuntimeMeasurementFence{AuthorityDigest: strings.Repeat("a", 64), ResourceDigest: strings.Repeat("b", 64), FontDigest: strings.Repeat("c", 64)}
}

func TestTeamRuntimeMeasurementStability(t *testing.T) {
	a, b := runtimeMeasurementDOM(t, "TEAM_OK"), runtimeMeasurementDOM(t, "CHANGED")
	p := runtimeMeasurementPNG(t, color.NRGBA{22, 72, 168, 255}, png.BestSpeed)
	q := runtimeMeasurementPNG(t, color.NRGBA{22, 72, 168, 255}, png.BestCompression)
	if bytes.Equal(p, q) {
		t.Fatal("compression fixture has no byte difference")
	}
	type testCase struct {
		text    [][]byte
		png     [][]byte
		fences  []teamRuntimeMeasurementFence
		want    bool
		samples int
	}
	f := runtimeMeasurementCheckpoint()
	fr, ff := f, f
	fr.Revision = 1
	ff.FontDigest = strings.Repeat("d", 64)
	cases := map[string]testCase{
		"same_pixels_different_png":    {[][]byte{a, a, a, a}, [][]byte{p, q}, []teamRuntimeMeasurementFence{f, f, f, f}, true, 2},
		"ABA_not_adjacent":             {[][]byte{a, a, b, b, a, a}, [][]byte{p, p, p}, []teamRuntimeMeasurementFence{f, f, f, f, f, f}, false, 0},
		"ABB_stable":                   {[][]byte{a, a, b, b, b, b}, [][]byte{p, p, p}, []teamRuntimeMeasurementFence{f, f, f, f, f, f}, true, 3},
		"torn_DOM_then_stable":         {[][]byte{a, b, b, b, b, b}, [][]byte{p, p, p}, []teamRuntimeMeasurementFence{f, f, f, f, f, f}, true, 3},
		"font_change_even_same_pixels": {[][]byte{a, a, a, a, a, a}, [][]byte{p, p, p}, []teamRuntimeMeasurementFence{f, f, ff, ff, f, f}, false, 0},
		"revision_between_samples":     {[][]byte{a, a, a, a, a, a}, [][]byte{p, p, p}, []teamRuntimeMeasurementFence{f, f, fr, fr, fr, fr}, true, 3},
		"revision_during_sample":       {[][]byte{a, a, a, a, a, a}, [][]byte{p, p, p}, []teamRuntimeMeasurementFence{f, fr, fr, fr, fr, fr}, true, 3},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			m := &runtimeMeasurementMock{t: t, dom: c.text, shots: c.png}
			checks := 0
			out, err := observeTeamRuntimeStable(context.Background(), m, "capture_session", 64, 48, func(context.Context) (teamRuntimeMeasurementFence, error) {
				if checks >= len(c.fences) {
					t.Fatal("unexpected guard")
				}
				v := c.fences[checks]
				checks++
				return v, nil
			})
			if c.want {
				if err != nil || out == nil || out.Samples != c.samples || len(out.PNG) == 0 || len(out.DOM) == 0 {
					t.Fatalf("out=%v err=%v", out, err)
				}
			} else if err == nil || out != nil {
				t.Fatal("unstable observation accepted")
			}
		})
	}
}

func TestTeamRuntimeMeasurementFailureDoesNotReturnPartial(t *testing.T) {
	a := runtimeMeasurementDOM(t, "TEAM_OK")
	p := runtimeMeasurementPNG(t, color.NRGBA{1, 2, 3, 255}, png.DefaultCompression)
	for _, name := range []string{"pending_request", "missing_font", "revoked_after_shot", "authority_changed", "revision_regressed", "cancel_final", "EOF_final", "bad_base64", "wrong_dimensions"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			m := &runtimeMeasurementMock{t: t, dom: [][]byte{a, a, a, a, a, a}, shots: [][]byte{p, p, p}, malformedShot: name == "bad_base64"}
			calls := 0
			width := 64
			if name == "wrong_dimensions" {
				width = 63
			}
			out, err := observeTeamRuntimeStable(ctx, m, "capture_session", width, 48, func(context.Context) (teamRuntimeMeasurementFence, error) {
				calls++
				f := runtimeMeasurementCheckpoint()
				switch name {
				case "pending_request":
					f.PendingRequests = 1
				case "missing_font":
					f.FontDigest = ""
				case "revoked_after_shot":
					if calls == 2 {
						return f, errors.New("test_authority_revoked")
					}
				case "authority_changed":
					if calls >= 3 {
						f.AuthorityDigest = strings.Repeat("f", 64)
					}
				case "revision_regressed":
					if calls == 1 {
						f.Revision = 1
					}
				case "cancel_final":
					if calls == 4 {
						cancel()
					}
				case "EOF_final":
					if calls == 4 {
						return f, errTeamRuntimeCDPClosed
					}
				}
				return f, nil
			})
			if err == nil || out != nil {
				t.Fatal("failure returned partial success")
			}
		})
	}
}

func TestTeamRuntimeMeasurementCanonicalBudget(t *testing.T) {
	raw := runtimeMeasurementDOM(t, "TEAM_OK")
	// U+2028 is a legal raw UTF-8 string but encoding/json writes six-byte
	// escapes even with HTML escaping off. Both input AND output are bounded.
	raw = bytes.Replace(raw, []byte(`"TEAM_OK"`), []byte(`"`+strings.Repeat("\u2028", 800000)+`"`), 1)
	if len(raw) >= teamRuntimeDOMBudget || !json.Valid(raw) {
		t.Fatal("budget fixture invalid")
	}
	m := &runtimeMeasurementMock{t: t, dom: [][]byte{raw}}
	out, err := observeTeamRuntimeStable(context.Background(), m, "capture_session", 64, 48, func(context.Context) (teamRuntimeMeasurementFence, error) { return runtimeMeasurementCheckpoint(), nil })
	if out != nil || err == nil || err.Error() != "team_runtime_measurement_dom_budget" || m.shotCalls != 0 {
		t.Fatalf("canonical budget not enforced: out=%v err=%v shots=%d", out, err, m.shotCalls)
	}
}
