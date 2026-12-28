package relayclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestTeamModelSingleAttemptNeverRetriesBeforeFirstByte(t *testing.T) {
	for _, mode := range []string{"status", "empty"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if mode == "status" {
					w.WriteHeader(503)
					w.Write([]byte("temporarily unavailable"))
				} else {
					w.WriteHeader(200)
				}
			}))
			defer upstream.Close()
			client := &Client{httpClient: upstream.Client()}
			_, err := client.Stream(WithTeamSingleAttempt(context.Background()), upstream.URL, "fixture", "responses", []byte(`{}`), time.Second, time.Second, func([]byte) error { return nil })
			if err == nil || calls.Load() != 1 {
				t.Fatalf("calls=%d err=%v", calls.Load(), err)
			}
		})
	}
}

func TestTeamModelStepHeaderRequiresNegotiatedPolicyAndValidID(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	for _, item := range []struct {
		header string
		team   bool
		want   string
	}{{id, true, id}, {id, false, ""}, {"BAD", true, ""}, {"", true, ""}} {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-AiOpenTool-Team-Step-Id", item.header)
			w.Write([]byte("data: fixture\n\n"))
		}))
		ctx := context.Background()
		if item.team {
			ctx = WithTeamSingleAttempt(ctx)
		}
		step := ""
		ctx = WithTeamModelStepObserver(ctx, func(value string) { step = value })
		_, err := (&Client{httpClient: upstream.Client()}).Stream(ctx, upstream.URL, "fixture", "responses", []byte(`{}`), time.Second, time.Second, func([]byte) error {
			if step != item.want {
				t.Fatalf("first chunk step=%q want=%q", step, item.want)
			}
			return nil
		})
		upstream.Close()
		if err != nil || step != item.want {
			t.Fatalf("step=%q err=%v", step, err)
		}
	}
}
