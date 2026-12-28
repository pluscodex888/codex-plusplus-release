package server

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	bridgev2 "answergata/proto/bridge/v2"
	"google.golang.org/protobuf/proto"
)

func TestTeamRejectionPreservesOrdinaryStreamOnSameConnection(t *testing.T) {
	for _, tc := range []struct {
		name              string
		enabled, offered  bool
		status            int
		upstreamTeamCalls int32
	}{
		{"both_disabled", false, false, 503, 0},
		{"server_disabled", false, true, 503, 0},
		{"legacy_client", true, false, 409, 0},
		{"legacy_upstream", true, true, 404, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"model":"physical-model","input":"same ordinary conversation input","stream":true}`)
			const reply = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"fixture ordinary reply\"}\n\ndata: [DONE]\n\n"
			var ordinaryCalls, teamCalls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/responses" {
					ordinaryCalls.Add(1)
					actual, err := io.ReadAll(r.Body)
					if err != nil || !bytes.Equal(actual, body) {
						t.Errorf("ordinary input changed: %s, %v", actual, err)
					}
					if r.Header.Get("X-AiOpenTool-Team-Protocol") != "" {
						t.Error("team protocol leaked into ordinary model request")
					}
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, reply)
					return
				}
				teamCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"error":{"code":"legacy_service_no_team"}}`)
			}))
			defer upstream.Close()
			f := newTeamContextWireFixture(t, upstream.URL, tc.enabled, tc.offered)
			f.client.server.cfg.StreamTotalTimeout = 5 * time.Second
			f.client.server.cfg.StreamEventTTL = time.Minute
			ordinary := func(index int) {
				id := fmt.Sprintf("ordinary-request-%d", index)
				f.send(t, id, bridgev2.Method_MODEL_RESPONSES, &bridgev2.ModelRequest{RequestBody: body, IdempotencyKey: id, CodexSessionId: "same-codex-session"})
				var got []byte
				for events := 0; events < 20; events++ {
					_ = f.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
					frame, payload := f.receive(t)
					event := &bridgev2.StreamEvent{}
					if err := proto.Unmarshal(payload, event); err != nil {
						t.Fatal(err)
					}
					if frame.GetRequestId() != id || frame.GetMethod() != bridgev2.Method_MODEL_RESPONSES || event.GetUpstreamStatus() != 200 {
						t.Fatalf("ordinary stream failed: %v", event)
					}
					if event.GetEventType() == "sse" {
						got = append(got, event.GetData()...)
					} else if event.GetEventType() != "done" {
						t.Fatalf("unexpected ordinary event %v", event)
					}
					if frame.GetFinal() {
						if string(got) != reply {
							t.Fatalf("ordinary reply changed: %q", got)
						}
						return
					}
				}
				t.Fatal("ordinary response did not end")
			}
			ordinary(1)
			f.send(t, "team-rejected", bridgev2.Method_TEAM_CONTROL, contextRequest("run_start"))
			f.receiveJSON(t, "team-rejected", bridgev2.Method_TEAM_CONTROL, tc.status)
			ordinary(2)
			if ordinaryCalls.Load() != 2 || teamCalls.Load() != tc.upstreamTeamCalls {
				t.Fatalf("calls ordinary=%d team=%d", ordinaryCalls.Load(), teamCalls.Load())
			}
		})
	}
}
