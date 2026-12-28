package relayclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTeamReadFixedPathsAndTrustedHeaders(t *testing.T) {
	for _, tc := range []struct {
		resource string
		id       uint64
		path     string
	}{
		{"capabilities", 0, "/api/team/bridge/v1/capabilities"},
		{"instances", 0, "/api/team/bridge/v1/instances"},
		{"instance", math.MaxInt64, "/api/team/bridge/v1/instances/9223372036854775807"},
	} {
		t.Run(tc.resource, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "GET" || r.URL.Path != tc.path || r.URL.RawQuery != "" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
				}
				for key, want := range map[string]string{
					"Authorization": "Bearer trusted-token", "Accept": "application/json",
					"X-Request-ID": "team-read-request", "X-Answer-Session-ID": "trusted-session",
					"X-Answer-Registered-Email": "owner@example.test",
				} {
					if got := r.Header.Get(key); got != want {
						t.Errorf("%s=%q", key, got)
					}
				}
				body, _ := io.ReadAll(r.Body)
				if len(body) != 0 {
					t.Errorf("GET body=%q", body)
				}
				_, _ = io.WriteString(w, `{"data":[]}`)
			}))
			defer upstream.Close()
			ctx := WithRequestID(context.Background(), "team-read-request")
			ctx = WithAnswerSessionID(ctx, "trusted-session")
			ctx = WithRegisteredEmail(ctx, "owner@example.test")
			status, body, err := New().TeamRead(ctx, upstream.URL+"/v1?owner=another#ignored", "trusted-token", tc.resource, tc.id)
			if err != nil || status != 200 || string(body) != `{"data":[]}` || calls.Load() != 1 {
				t.Fatalf("status=%d body=%s err=%v calls=%d", status, body, err, calls.Load())
			}
		})
	}
}

func TestTeamReadPreservesErrorsAndDoesNotFollowRedirects(t *testing.T) {
	for _, status := range []int{200, 401, 403, 404, 429, 503, 302} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var calls atomic.Int32
			want := []byte("{\"error\":{\"code\":\"upstream_exact\"}}\n")
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Location", "/must-not-follow")
				w.WriteHeader(status)
				_, _ = w.Write(want)
			}))
			defer upstream.Close()
			got, body, err := New().TeamRead(context.Background(), upstream.URL, "token", "instances", 0)
			if err != nil || got != status || !bytes.Equal(body, want) || calls.Load() != 1 {
				t.Fatalf("status=%d body=%q err=%v calls=%d", got, body, err, calls.Load())
			}
		})
	}
}

func TestTeamReadRejectsUntrustedSelectorsBeforeHTTP(t *testing.T) {
	for _, tc := range []struct {
		resource string
		id       uint64
	}{
		{"../team", 0}, {"https://example.test", 0}, {"instances?user_id=2", 0},
		{"instances", 1}, {"capabilities", 1}, {"instance", 0}, {"instance", math.MaxUint64},
	} {
		// A nil HTTP client would panic if validation allowed any outbound call.
		status, body, err := (&Client{}).TeamRead(context.Background(), "https://example.test", "token", tc.resource, tc.id)
		if err == nil || status != 0 || len(body) != 0 {
			t.Fatalf("accepted %#v", tc)
		}
	}
}

func TestTeamReadBodyBudgetNeverReturnsTruncatedSuccess(t *testing.T) {
	for _, size := range []int{maxTeamReadResponseBytes, maxTeamReadResponseBytes + 1} {
		want := strings.Repeat("x", size)
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, want) }))
		status, body, err := New().TeamRead(context.Background(), upstream.URL, "token", "instances", 0)
		upstream.Close()
		if size == maxTeamReadResponseBytes {
			if err != nil || status != 200 || string(body) != want {
				t.Fatalf("exact budget failed: status=%d len=%d err=%v", status, len(body), err)
			}
		} else if !errors.Is(err, ErrTeamReadResponseTooLarge) || len(body) != 0 {
			t.Fatalf("oversize leaked truncated body: len=%d err=%v", len(body), err)
		}
	}
}

func TestTeamReadCancellationReachesUpstream(t *testing.T) {
	started, cancelled := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(cancelled)
	}))
	defer upstream.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, _, err := New().TeamRead(ctx, upstream.URL, "token", "instances", 0); result <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream not started")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err=%v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("read not cancelled")
	}
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream not cancelled")
	}
}
