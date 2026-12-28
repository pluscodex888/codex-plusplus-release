package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"time"

	teamvisual "github.com/pluscodex888/codexpp-multinode-proxy/internal/teamvisual"
)

const teamRuntimeDOMBudget = 4 * 1024 * 1024
const teamRuntimeDOMNodes = 20000

// Internal observation only. No capability, Begin, filesystem publication or
// browser launch is authorized here. The owner must keep its isolated process,
// resource lease and ordered event consumer alive throughout this operation.
// Font provenance, visibility/contrast and functional acceptance remain separate.
type teamRuntimeMeasurementCaller interface {
	Call(context.Context, string, string, json.RawMessage) (json.RawMessage, error)
}

// Obtained from the trusted owner after draining preceding events and checking
// current authority/resources. Revision must advance on relevant events even if
// the final bytes revert (A -> B -> A). It is never supplied by page JavaScript.
type teamRuntimeMeasurementFence struct {
	AuthorityDigest string
	ResourceDigest  string
	FontDigest      string
	Revision        uint64
	PendingRequests int
}

type teamRuntimeStableObservation struct {
	PNG, DOM                         []byte
	PNGSHA256, RGBASHA256, DOMSHA256 string
	Width, Height, Samples           int
	Fence                            teamRuntimeMeasurementFence
	Text                             *teamRuntimeTextEvidence
}

func runtimeMeasurementError(code string) error {
	return errors.New("team_runtime_measurement_" + code)
}

type teamRuntimeUnstableMeasurement struct {
	Checkpoints []*teamRuntimeCheckpointChanged
	Samples     []teamRuntimeSampleDiagnostic
}

type teamRuntimeSampleDiagnostic struct {
	Sample                                                                                                   int
	WithinFenceEqual, WithinDOMEqual, HasPrevious, PreviousFenceEqual, PreviousPixelsEqual, PreviousDOMEqual bool
}

func (e *teamRuntimeUnstableMeasurement) Error() string { return "team_runtime_measurement_unstable" }

func teamRuntimeCaptureStyles() []string {
	return []string{"color", "background-color", "display", "visibility", "font-family", "font-size", "font-weight", "line-height", "opacity", "overflow-x", "overflow-y", "clip", "clip-path", "transform", "position", "z-index", "white-space", "text-overflow"}
}

type runtimeDOMRare struct {
	Index   []int `json:"index"`
	Value   []int `json:"value"`
	present bool
}

func (r *runtimeDOMRare) UnmarshalJSON(raw []byte) error {
	type plain runtimeDOMRare
	var value plain
	if json.Unmarshal(raw, &value) != nil || value.Index == nil {
		return runtimeMeasurementError("dom")
	}
	*r = runtimeDOMRare(value)
	r.present = true
	return nil
}

type runtimeDOMDocument struct {
	DocumentURL, Title, BaseURL, ContentLanguage, EncodingName, PublicID, SystemID, FrameID *int
	Nodes                                                                                   struct {
		ParentIndex, NodeType, NodeName, NodeValue, BackendNodeID []int
		Attributes                                                [][]int
		ShadowRootType, TextValue, InputValue                     runtimeDOMRare
		PseudoType, PseudoIdentifier, CurrentSourceURL, OriginURL runtimeDOMRare
		InputChecked, OptionSelected, IsClickable                 runtimeDOMRare
		ContentDocumentIndex                                      runtimeDOMRare
	}
	Layout struct {
		NodeIndex, Text, PaintOrders                  []int
		Styles                                        [][]int
		Bounds, OffsetRects, ScrollRects, ClientRects [][]float64
		StackingContexts                              runtimeDOMRare
	}
	TextBoxes struct {
		LayoutIndex, Start, Length []int
		Bounds                     [][]float64
	}
	ScrollOffsetX, ScrollOffsetY, ContentWidth, ContentHeight *float64
}

// Validate the complete tables, not merely a marker in the string pool. CDP
// uses -1 for absent strings and [] for inapplicable DOMRects. Text-box offsets
// are UTF-16 code units, not UTF-8 byte offsets. Preserve the entire raw object
// in the stability digest, including fields not interpreted by this component.
// Internal fixed classification only; Error preserves the existing wire text.
// No DOM bytes, paths or page content are retained in an error.
type runtimeDOMValidationError struct {
	Section                                 string
	AttributeSlot, StringIndex, StringCount int
}

func (e *runtimeDOMValidationError) Error() string { return "team_runtime_measurement_dom" }

func validateTeamRuntimeDOM(raw []byte, styleCount int) error {
	if len(raw) == 0 || len(raw) > teamRuntimeDOMBudget || styleCount < 1 || styleCount > 64 || !teamRuntimePipeJSON(raw) {
		return &runtimeDOMValidationError{Section: "envelope"}
	}
	var s struct {
		Documents []runtimeDOMDocument
		Strings   []string
	}
	// null in an int slice silently becomes zero in encoding/json. CDP tables
	// have no nullable members: optional data is absent or an empty array.
	decoder := json.NewDecoder(bytes.NewReader(raw))
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil || token == nil {
			return &runtimeDOMValidationError{Section: "null_or_token"}
		}
	}
	if json.Unmarshal(raw, &s) != nil || len(s.Documents) != 1 || len(s.Strings) == 0 {
		return &runtimeDOMValidationError{Section: "document_table"}
	}
	str := func(n int, absent bool) bool { return absent && n == -1 || n >= 0 && n < len(s.Strings) }
	d := s.Documents[0]
	for _, p := range []*int{d.DocumentURL, d.Title, d.BaseURL, d.ContentLanguage, d.EncodingName, d.PublicID, d.SystemID, d.FrameID} {
		if p == nil || !str(*p, true) {
			return &runtimeDOMValidationError{Section: "document_string_index"}
		}
	}
	if *d.DocumentURL < 0 || *d.BaseURL < 0 || *d.FrameID < 0 || s.Strings[*d.FrameID] == "" {
		return &runtimeDOMValidationError{Section: "document_identity"}
	}
	for i, p := range []*float64{d.ScrollOffsetX, d.ScrollOffsetY, d.ContentWidth, d.ContentHeight} {
		if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) || i >= 2 && *p < 0 {
			return &runtimeDOMValidationError{Section: "document_dimensions"}
		}
	}
	n := d.Nodes
	count := len(n.NodeType)
	if count < 1 || count > teamRuntimeDOMNodes || len(n.ParentIndex) != count || len(n.NodeName) != count || len(n.NodeValue) != count || len(n.BackendNodeID) != count || len(n.Attributes) != count || n.NodeType[0] != 9 || n.ParentIndex[0] != -1 {
		return &runtimeDOMValidationError{Section: "node_columns"}
	}
	backends := map[int]bool{}
	for i, typ := range n.NodeType {
		if typ < 1 || typ > 12 || i > 0 && (typ == 9 || n.ParentIndex[i] < 0 || n.ParentIndex[i] >= i) || !str(n.NodeName[i], false) || !str(n.NodeValue[i], true) || n.BackendNodeID[i] < 1 || backends[n.BackendNodeID[i]] || n.Attributes[i] == nil || len(n.Attributes[i])%2 != 0 {
			return &runtimeDOMValidationError{Section: "node_row"}
		}
		backends[n.BackendNodeID[i]] = true
		for slot, a := range n.Attributes[i] {
			// CDP represents an empty attribute value (e.g. img alt="") as
			// -1. Names must still be actual string-table entries.
			if !str(a, slot%2 == 1) {
				return &runtimeDOMValidationError{Section: "node_attribute", AttributeSlot: slot, StringIndex: a, StringCount: len(s.Strings)}
			}
		}
	}
	rare := func(r runtimeDOMRare, size int, hasValue bool, strings bool) bool {
		if hasValue && r.present && r.Value == nil || hasValue && len(r.Index) != len(r.Value) || !hasValue && r.Value != nil || len(r.Index) > size {
			return false
		}
		seen := map[int]bool{}
		for i, index := range r.Index {
			if index < 0 || index >= size || seen[index] {
				return false
			}
			seen[index] = true
			if hasValue && strings && !str(r.Value[i], false) {
				return false
			}
		}
		return true
	}
	for _, r := range []runtimeDOMRare{n.ShadowRootType, n.TextValue, n.InputValue, n.PseudoType, n.PseudoIdentifier, n.CurrentSourceURL, n.OriginURL} {
		if !rare(r, count, true, true) {
			return &runtimeDOMValidationError{Section: "rare_string"}
		}
	}
	for _, r := range []runtimeDOMRare{n.InputChecked, n.OptionSelected, n.IsClickable} {
		if !rare(r, count, false, false) {
			return &runtimeDOMValidationError{Section: "rare_boolean"}
		}
	}
	// Nested documents are outside this fixed single-page capture profile.
	if len(n.ContentDocumentIndex.Index) != 0 || len(n.ContentDocumentIndex.Value) != 0 {
		return &runtimeDOMValidationError{Section: "nested_document"}
	}
	rect := func(v []float64, optional bool) bool {
		if optional && len(v) == 0 {
			return true
		}
		if len(v) != 4 {
			return false
		}
		for _, x := range v {
			if math.IsNaN(x) || math.IsInf(x, 0) {
				return false
			}
		}
		return v[2] >= 0 && v[3] >= 0
	}
	l := d.Layout
	lc := len(l.NodeIndex)
	if lc < 1 || len(l.Text) != lc || len(l.Styles) != lc || len(l.Bounds) != lc || len(l.PaintOrders) != lc || len(l.OffsetRects) != lc || len(l.ScrollRects) != lc || len(l.ClientRects) != lc || l.StackingContexts.Index == nil || !rare(l.StackingContexts, lc, false, false) {
		return &runtimeDOMValidationError{Section: "layout_columns"}
	}
	for i, node := range l.NodeIndex {
		if node < 0 || node >= count || !str(l.Text[i], true) || l.PaintOrders[i] < 0 || len(l.Styles[i]) != 0 && len(l.Styles[i]) != styleCount || !rect(l.Bounds[i], false) || !rect(l.OffsetRects[i], true) || !rect(l.ScrollRects[i], true) || !rect(l.ClientRects[i], true) {
			return &runtimeDOMValidationError{Section: "layout_row"}
		}
		for _, v := range l.Styles[i] {
			if !str(v, true) {
				return &runtimeDOMValidationError{Section: "layout_style"}
			}
		}
	}
	b := d.TextBoxes
	bc := len(b.LayoutIndex)
	if b.LayoutIndex == nil || b.Start == nil || b.Length == nil || b.Bounds == nil || len(b.Start) != bc || len(b.Length) != bc || len(b.Bounds) != bc {
		return &runtimeDOMValidationError{Section: "textbox_columns"}
	}
	// A long text can own many line boxes. Count its UTF-16 units once;
	// rescanning/allocating per box makes a bounded JSON an unbounded CPU bill.
	textUnits := make(map[int]int)
	for i, layout := range b.LayoutIndex {
		if layout < 0 || layout >= lc || l.Text[layout] < 0 || !rect(b.Bounds[i], false) {
			return &runtimeDOMValidationError{Section: "textbox_layout"}
		}
		textIndex := l.Text[layout]
		units, counted := textUnits[textIndex]
		if !counted {
			for _, r := range s.Strings[textIndex] {
				units++
				if r > 0xffff {
					units++
				}
			}
			textUnits[textIndex] = units
		}
		if b.Start[i] < 0 || b.Length[i] < 0 || b.Start[i] > units || b.Length[i] > units-b.Start[i] {
			return &runtimeDOMValidationError{Section: "textbox_range"}
		}
	}
	return nil
}

// At most three observations in five seconds. Two consecutive full RGBA/DOM
// observations and unchanged owner checkpoints are required. This proves only
// stability in the sampled window, never full page correctness or font origin.
// Cancellation, malformed data or authority loss returns no partial result.
func observeTeamRuntimeStable(ctx context.Context, client teamRuntimeMeasurementCaller, session string, width, height int, checkpoint func(context.Context) (teamRuntimeMeasurementFence, error)) (*teamRuntimeStableObservation, error) {
	if ctx == nil || client == nil || checkpoint == nil || !teamRuntimeCDPToken(session, false) || width < 1 || height < 1 || width > 8192 || height > 8192 || int64(width)*int64(height) > 16777216 {
		return nil, runtimeMeasurementError("input")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	styles := teamRuntimeCaptureStyles()
	domParams, _ := json.Marshal(map[string]any{"computedStyles": styles, "includePaintOrder": true, "includeDOMRects": true})
	shotParams := json.RawMessage(`{"format":"png","fromSurface":true,"captureBeyondViewport":false}`)
	var authority string
	var revision uint64
	check := func() (teamRuntimeMeasurementFence, error) {
		if err := ctx.Err(); err != nil {
			return teamRuntimeMeasurementFence{}, err
		}
		v, err := checkpoint(ctx)
		if err != nil {
			return teamRuntimeMeasurementFence{}, err
		}
		if !teamImageOperationKey(v.AuthorityDigest) || !teamImageOperationKey(v.ResourceDigest) || !teamImageOperationKey(v.FontDigest) || v.PendingRequests != 0 {
			return teamRuntimeMeasurementFence{}, runtimeMeasurementError("checkpoint")
		}
		if authority != "" && authority != v.AuthorityDigest || v.Revision < revision {
			return teamRuntimeMeasurementFence{}, runtimeMeasurementError("authority_changed")
		}
		authority, revision = v.AuthorityDigest, v.Revision
		return v, ctx.Err()
	}
	readDOM := func() ([]byte, error) {
		raw, err := client.Call(ctx, session, "DOMSnapshot.captureSnapshot", domParams)
		if err != nil {
			return nil, err
		}
		if err = validateTeamRuntimeDOM(raw, len(styles)); err != nil {
			return nil, err
		}
		// DOM coordinates are fractional. The integer-only document/binding
		// canonicalizer cannot be used here. UseNumber retains exact lexemes.
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var value any
		if err := decoder.Decode(&value); err != nil {
			return nil, runtimeMeasurementError("dom")
		}
		var canonical bytes.Buffer
		encoder := json.NewEncoder(&canonical)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(value); err != nil {
			return nil, runtimeMeasurementError("dom")
		}
		if canonical.Len() > teamRuntimeDOMBudget {
			return nil, runtimeMeasurementError("dom_budget")
		}
		return canonical.Bytes(), nil
	}
	var previous *teamRuntimeStableObservation
	unstable := &teamRuntimeUnstableMeasurement{}
	// An event during font observation invalidates this sample, not the whole
	// capture. Keep the original three-sample budget and require two NEW stable
	// samples. Changed resources, ownership, frames, loading or regressed event
	// sequences are never retryable here.
	retryCheckpoint := func(err error) bool {
		var changed *teamRuntimeCheckpointChanged
		if ctx.Err() != nil || !errors.As(err, &changed) || !changed.eventOnly() || !teamImageOperationKey(changed.After.BindingDigest) ||
			(authority != "" && authority != changed.After.BindingDigest) || changed.Before.MeasurementRevision < revision {
			return false
		}
		authority, revision = changed.After.BindingDigest, changed.After.MeasurementRevision
		unstable.Checkpoints = append(unstable.Checkpoints, changed)
		previous = nil
		return true
	}
	for sample := 1; sample <= 3; sample++ {
		before, err := check()
		if err != nil {
			if retryCheckpoint(err) {
				continue
			}
			return nil, err
		}
		left, err := readDOM()
		if err != nil {
			return nil, err
		}
		reply, err := client.Call(ctx, session, "Page.captureScreenshot", shotParams)
		if err != nil {
			return nil, err
		}
		maxEncoded := base64.StdEncoding.EncodedLen(teamvisual.MaxFileBytes)
		if len(reply) > maxEncoded+1024 || !teamRuntimePipeJSON(reply) {
			return nil, runtimeMeasurementError("png")
		}
		var shot struct {
			Data string `json:"data"`
		}
		if json.Unmarshal(reply, &shot) != nil || len(shot.Data) == 0 || len(shot.Data) > maxEncoded {
			return nil, runtimeMeasurementError("png")
		}
		png, err := base64.StdEncoding.Strict().DecodeString(shot.Data)
		if err != nil || len(png) > teamvisual.MaxFileBytes {
			return nil, runtimeMeasurementError("png")
		}
		sha := teamNativeDigest(png)
		pixels, err := teamvisual.Compare(ctx, png, png, teamvisual.Binding{Width: width, Height: height, ReferenceSHA256: sha, ActualSHA256: sha})
		if err != nil {
			return nil, runtimeMeasurementError("png")
		}
		right, err := readDOM()
		if err != nil {
			return nil, err
		}
		after, err := check()
		if err != nil {
			if retryCheckpoint(err) {
				continue
			}
			return nil, err
		}
		if before.AuthorityDigest != after.AuthorityDigest || previous != nil && previous.Fence.AuthorityDigest != before.AuthorityDigest {
			return nil, runtimeMeasurementError("authority_changed")
		}
		if before != after || !bytes.Equal(left, right) {
			unstable.Samples = append(unstable.Samples, teamRuntimeSampleDiagnostic{Sample: sample, WithinFenceEqual: before == after, WithinDOMEqual: bytes.Equal(left, right)})
			previous = nil
			continue
		}
		current := &teamRuntimeStableObservation{PNG: png, DOM: right, PNGSHA256: sha, RGBASHA256: pixels.ActualPixelsSHA256, DOMSHA256: teamNativeDigest(right), Width: width, Height: height, Samples: sample, Fence: after}
		diagnostic := teamRuntimeSampleDiagnostic{Sample: sample, WithinFenceEqual: true, WithinDOMEqual: true, HasPrevious: previous != nil}
		if previous != nil {
			diagnostic.PreviousFenceEqual = previous.Fence == current.Fence
			diagnostic.PreviousPixelsEqual = previous.RGBASHA256 == current.RGBASHA256
			diagnostic.PreviousDOMEqual = previous.DOMSHA256 == current.DOMSHA256
		}
		unstable.Samples = append(unstable.Samples, diagnostic)
		if previous != nil && previous.Fence == current.Fence && previous.RGBASHA256 == current.RGBASHA256 && previous.DOMSHA256 == current.DOMSHA256 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return current, nil
		}
		previous = current
	}
	return nil, unstable
}
