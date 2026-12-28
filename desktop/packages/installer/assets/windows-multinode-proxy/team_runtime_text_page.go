package main

import (
	"context"
	"encoding/json"
)

func runtimeTextReadDOM(ctx context.Context, c teamRuntimeMeasurementCaller, session string) ([]byte, error) {
	params, _ := json.Marshal(map[string]any{"computedStyles": teamRuntimeCaptureStyles(), "includePaintOrder": true, "includeDOMRects": true})
	raw, err := c.Call(ctx, session, "DOMSnapshot.captureSnapshot", params)
	if err != nil {
		return nil, err
	}
	if err = validateTeamRuntimeDOM(raw, len(teamRuntimeCaptureStyles())); err != nil {
		return nil, err
	}
	return raw, nil
}

// Warm frontend handles before the measurement fence, through exactly one
// fixed read-only mapping. No selector, evaluate, or recursive event consumer.
func runtimeTextNodeReader(ctx context.Context, c teamRuntimeMeasurementCaller, session string, raw []byte) (teamRuntimeTextFontReader, error) {
	if ctx == nil || c == nil || !teamRuntimeCDPToken(session, false) {
		return nil, runtimeTextError("node_owner")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateTeamRuntimeDOM(raw, len(teamRuntimeCaptureStyles())); err != nil {
		return nil, err
	}
	var s struct{ Documents []runtimeDOMDocument }
	if json.Unmarshal(raw, &s) != nil {
		return nil, runtimeTextError("dom")
	}
	var doc struct {
		Root struct {
			NodeID int `json:"nodeId"`
		} `json:"root"`
	}
	root, err := c.Call(ctx, session, "DOM.getDocument", json.RawMessage(`{"depth":0}`))
	if err != nil {
		return nil, err
	}
	if !teamRuntimePipeJSON(root) || json.Unmarshal(root, &doc) != nil || doc.Root.NodeID < 1 {
		return nil, runtimeTextError("document")
	}
	d := s.Documents[0]
	backends := []int{}
	seen := map[int]bool{}
	for i, node := range d.Layout.NodeIndex {
		if d.Nodes.NodeType[node] == 3 && d.Layout.Text[i] >= 0 {
			id := d.Nodes.BackendNodeID[node]
			if !seen[id] {
				seen[id] = true
				backends = append(backends, id)
			}
		}
	}
	nodes := map[int]int{}
	if len(backends) > 0 {
		params, _ := json.Marshal(map[string]any{"backendNodeIds": backends})
		reply, e := c.Call(ctx, session, "DOM.pushNodesByBackendIdsToFrontend", params)
		if e != nil {
			return nil, e
		}
		var r struct {
			IDs []int `json:"nodeIds"`
		}
		if !teamRuntimePipeJSON(reply) || json.Unmarshal(reply, &r) != nil || len(r.IDs) != len(backends) {
			return nil, runtimeTextError("node_mapping")
		}
		front := map[int]bool{}
		for i, id := range r.IDs {
			if id < 1 || front[id] {
				return nil, runtimeTextError("node_mapping")
			}
			front[id] = true
			nodes[backends[i]] = id
		}
	}
	return func(ctx context.Context, backend int) (json.RawMessage, error) {
		if ctx == nil {
			return nil, runtimeTextError("input")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		node, ok := nodes[backend]
		if !ok {
			return nil, runtimeTextError("text_node_changed")
		}
		params, _ := json.Marshal(map[string]any{"nodeId": node})
		return c.Call(ctx, session, "CSS.getPlatformFontsForNode", params)
	}, nil
}

// This consumes the ORIGINAL Measure/Fetch checkpoint. It adds no Begin,
// publication or process authority, and it does not promote font provenance.
func (p *teamRuntimePage) MeasureText(ctx context.Context) (*teamRuntimeStableObservation, error) {
	if p == nil || p.fetch == nil || p.fontLoads == nil || ctx == nil {
		return nil, runtimeTextError("page_owner")
	}
	b, _, err := parseCandidateBinding([]byte(p.fetch.resources.input.BindingBody))
	if err != nil {
		return nil, err
	}
	spec, err := parseRuntimeCaptureSpec([]byte(b.Spec.Body))
	if err != nil {
		return nil, err
	}
	warm, err := runtimeTextReadDOM(ctx, p.cdp, p.session)
	if err != nil {
		return nil, err
	}
	if err = p.verifyTextDocument(warm); err != nil {
		return nil, err
	}
	read, err := runtimeTextNodeReader(ctx, p.cdp, p.session, warm)
	if err != nil {
		return nil, err
	}
	var evidence *teamRuntimeTextEvidence
	measured, err := p.Measure(ctx, func(ctx context.Context, session string) (string, error) {
		if session != p.session {
			return "", runtimeTextError("session")
		}
		dom, e := runtimeTextReadDOM(ctx, p.cdp, session)
		if e != nil {
			return "", e
		}
		if e = p.verifyTextDocument(dom); e != nil {
			return "", e
		}
		observed, e := observeTeamRuntimeText(ctx, dom, spec, read)
		if e != nil {
			return "", e
		}
		loads, e := p.fontLoads.Snapshot()
		if e != nil {
			return "", e
		}
		if e = observed.bindFontLoads(loads); e != nil {
			return "", e
		}
		evidence = observed
		return observed.FontObservationSHA256, nil
	})
	if err != nil {
		return nil, err
	}
	if err = evidence.VerifyStable(measured); err != nil {
		p.cdp.fail(err)
		return nil, err
	}
	measured.Text = evidence
	return measured, nil
}

func (p *teamRuntimePage) verifyTextDocument(raw []byte) error {
	var s struct {
		Documents []runtimeDOMDocument
		Strings   []string
	}
	// The caller has already validated all indexes with validateTeamRuntimeDOM.
	if json.Unmarshal(raw, &s) != nil || len(s.Documents) != 1 {
		return runtimeTextError("document_scope")
	}
	d := s.Documents[0]
	for _, index := range []*int{d.FrameID, d.DocumentURL} {
		if index == nil || *index < 0 || *index >= len(s.Strings) {
			return runtimeTextError("document_scope")
		}
	}
	if s.Strings[*d.FrameID] != p.frame || s.Strings[*d.DocumentURL] != p.entry {
		return runtimeTextError("document_scope")
	}
	return nil
}
