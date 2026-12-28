package main

import (
	"context"
	"encoding/json"
	"errors"
	"image/color"
	"image/png"
	"reflect"
	"testing"
)

type runtimeTextCaller func(context.Context, string, string, json.RawMessage) (json.RawMessage, error)

func (f runtimeTextCaller) Call(ctx context.Context, s, m string, p json.RawMessage) (json.RawMessage, error) {
	return f(ctx, s, m, p)
}

func TestTeamRuntimeTextOwnedNodeMapping(t *testing.T) {
	for _, mode := range []string{"valid", "zero", "missing", "bad_document", "foreign_session", "canceled", "command_failure"} {
		t.Run(mode, func(t *testing.T) {
			v, _ := runtimeTextFixture(t)
			calls := []string{}
			c := runtimeTextCaller(func(ctx context.Context, s, m string, p json.RawMessage) (json.RawMessage, error) {
				if s != "pageA" {
					t.Fatal("foreign CDP session")
				}
				calls = append(calls, m)
				if mode == "command_failure" {
					return nil, errors.New("closed pipe")
				}
				switch m {
				case "DOM.getDocument":
					if string(p) != `{"depth":0}` {
						t.Fatal("expanded DOM")
					}
					if mode == "bad_document" {
						return json.RawMessage(`{"root":{"nodeId":0}}`), nil
					}
					return json.RawMessage(`{"root":{"nodeId":1}}`), nil
				case "DOM.pushNodesByBackendIdsToFrontend":
					if string(p) != `{"backendNodeIds":[11]}` {
						t.Fatal("not the actual text node", string(p))
					}
					if mode == "zero" {
						return json.RawMessage(`{"nodeIds":[0]}`), nil
					}
					if mode == "missing" {
						return json.RawMessage(`{"nodeIds":[]}`), nil
					}
					return json.RawMessage(`{"nodeIds":[41]}`), nil
				case "CSS.getPlatformFontsForNode":
					if string(p) != `{"nodeId":41}` {
						t.Fatal("wrong frontend")
					}
					return runtimeTextRead(ctx, 41)
				}
				t.Fatal("unexpected method", m)
				return nil, nil
			})
			session := "pageA"
			if mode == "foreign_session" {
				session = ""
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "canceled" {
				cancel()
			}
			read, err := runtimeTextNodeReader(ctx, c, session, runtimeMeasurementJSON(t, v))
			if mode != "valid" {
				if err == nil {
					t.Fatal("bad mapping accepted", mode)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err = read(ctx, 11); err != nil {
				t.Fatal(err)
			}
			if _, err = read(ctx, 999); err == nil {
				t.Fatal("new text node gained identity")
			}
			if !reflect.DeepEqual(calls, []string{"DOM.getDocument", "DOM.pushNodesByBackendIdsToFrontend", "CSS.getPlatformFontsForNode"}) {
				t.Fatal(calls)
			}
		})
	}
}

func TestTeamRuntimeTextOriginalStableSampler(t *testing.T) {
	v, s := runtimeTextFixture(t)
	raw := runtimeMeasurementJSON(t, v)
	shot := runtimeMeasurementPNG(t, color.NRGBA{R: 17, A: 255}, png.BestSpeed)
	m := &runtimeMeasurementMock{t: t, dom: [][]byte{raw, raw, raw, raw}, shots: [][]byte{shot, shot}}
	var text *teamRuntimeTextEvidence
	result, err := observeTeamRuntimeStable(context.Background(), m, "capture_session", 64, 48, func(ctx context.Context) (teamRuntimeMeasurementFence, error) {
		var e error
		text, e = observeTeamRuntimeText(ctx, raw, s, runtimeTextRead)
		f := runtimeMeasurementCheckpoint()
		if e == nil {
			f.FontDigest = text.FontObservationSHA256
		}
		return f, e
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = text.VerifyStable(result); err != nil {
		t.Fatal(err)
	}
	if result.Samples != 2 || m.shotCalls != 2 {
		t.Fatal("original stable sampler bypassed")
	}
	text.Observations[0].DOMText = "forged"
	if text.VerifyStable(result) == nil {
		t.Fatal("mutated actual observations accepted")
	}
}

func TestTeamRuntimeTextOwnedDocumentScope(t *testing.T) {
	for _, mode := range []string{"valid", "foreign_frame", "foreign_url", "missing_frame"} {
		t.Run(mode, func(t *testing.T) {
			v, _ := runtimeTextFixture(t)
			ss := v["strings"].([]any)
			p := &teamRuntimePage{frame: ss[2].(string), entry: ss[0].(string)}
			switch mode {
			case "foreign_frame":
				p.frame = "another-frame"
			case "foreign_url":
				p.entry = teamRuntimeOrigin + "/other.html"
			case "missing_frame":
				delete(runtimeMeasurementDocument(v), "frameId")
			}
			err := p.verifyTextDocument(runtimeMeasurementJSON(t, v))
			if (err == nil) != (mode == "valid") {
				t.Fatal(mode, err)
			}
		})
	}
}
