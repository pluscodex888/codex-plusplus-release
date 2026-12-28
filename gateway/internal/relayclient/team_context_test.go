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

const teamFixtureID = "0123456789abcdef0123456789abcdef"
const teamFixtureCandidate = "abcdef0123456789abcdef0123456789"

func TestTeamControlFixedRoutesAndTrustedHeaders(t *testing.T) {
	for _, tc := range []struct {
		request      TeamControlRequest
		method, path string
	}{
		{TeamControlRequest{Action: "project_adopt", Body: []byte("{\n\"exact\": true}")}, "POST", "/api/team/projects/adopt"},
		{TeamControlRequest{Action: "project_capabilities"}, "GET", "/api/team/projects/capabilities"},
		{TeamControlRequest{Action: "project_list", Body: []byte("{}")}, "POST", "/api/team/projects/list"},
		{TeamControlRequest{Action: "project_workspace_bind", ProjectID: teamFixtureID, Body: []byte("{}")}, "POST", "/api/team/projects/" + teamFixtureID + "/workspace-binding"},
		{TeamControlRequest{Action: "project_resident_setting", ProjectID: teamFixtureID, Body: []byte("{}")}, "POST", "/api/team/projects/" + teamFixtureID + "/resident-setting"},
		{TeamControlRequest{Action: "project_context", ProjectID: teamFixtureID, Body: []byte("{}")}, "POST", "/api/team/projects/" + teamFixtureID + "/context"},
		{TeamControlRequest{Action: "run_start", Body: []byte("{}")}, "POST", "/api/team/runs"},
		{TeamControlRequest{Action: "run_get", RunID: teamFixtureID}, "GET", "/api/team/runs/" + teamFixtureID},
		{TeamControlRequest{Action: "role_bundle_get", RunID: teamFixtureID, TaskID: teamFixtureCandidate}, "GET", "/api/team/runs/" + teamFixtureID + "/tasks/" + teamFixtureCandidate + "/bundle"},
		{TeamControlRequest{Action: "run_events", RunID: teamFixtureID, AfterSequence: math.MaxInt64}, "GET", "/api/team/runs/" + teamFixtureID + "/events?after=9223372036854775807"},
		{TeamControlRequest{Action: "run_cancel", RunID: teamFixtureID, Body: []byte("{}")}, "POST", "/api/team/runs/" + teamFixtureID + "/cancel"},
		{TeamControlRequest{Action: "handoff_ack", RunID: teamFixtureID, CandidateID: teamFixtureCandidate, Body: []byte("{}")}, "POST", "/api/team/runs/" + teamFixtureID + "/handoffs/" + teamFixtureCandidate + "/ack"},
		{TeamControlRequest{Action: "grant_issue", RunID: teamFixtureID, Body: []byte("{}")}, "POST", "/api/team/runs/" + teamFixtureID + "/grants"},
		{TeamControlRequest{Action: "operation_admit", RunID: teamFixtureID, Body: []byte("{}")}, "POST", "/api/team/runs/" + teamFixtureID + "/operations/admit"},
		{TeamControlRequest{Action: "operation_result", RunID: teamFixtureID, Body: []byte("{}")}, "POST", "/api/team/runs/" + teamFixtureID + "/operations/result"},
		{TeamControlRequest{Action: "run_reconcile", RunID: teamFixtureID, Body: []byte("{}")}, "POST", "/api/team/runs/" + teamFixtureID + "/reconcile"},
		{TeamControlRequest{Action: "role_result", RunID: teamFixtureID, Body: []byte("{}")}, "POST", "/api/team/runs/" + teamFixtureID + "/results"},
	} {
		t.Run(tc.request.Action, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tc.method || r.URL.RequestURI() != tc.path {
					t.Errorf("unexpected route: %s %s", r.Method, r.URL.RequestURI())
				}
				if r.Header.Get("Authorization") != "Bearer trusted-token" || r.Header.Get("X-AiOpenTool-Team-Protocol") != TeamContextCapability {
					t.Error("trusted headers missing")
				}
				body, _ := io.ReadAll(r.Body)
				if !bytes.Equal(body, tc.request.Body) {
					t.Error("body bytes changed")
				}
				w.WriteHeader(409)
				_, _ = io.WriteString(w, "{\n\"error\":{\"code\":\"context_conflict\"}}")
			}))
			defer upstream.Close()
			status, body, err := New().TeamControl(context.Background(), upstream.URL+"/v1?owner=other#ignored", "trusted-token", tc.request)
			if err != nil || status != 409 || string(body) != "{\n\"error\":{\"code\":\"context_conflict\"}}" {
				t.Fatalf("status=%d body=%q err=%v", status, body, err)
			}
		})
	}
}

func TestTeamControlRejectsInvalidSelectorsBeforeHTTP(t *testing.T) {
	for _, request := range []TeamControlRequest{
		{Action: "role_bundle_get", RunID: teamFixtureID}, {Action: "role_bundle_get", RunID: teamFixtureID, TaskID: teamFixtureCandidate, Body: []byte("{}")},
		{Action: "run_get", RunID: teamFixtureID, TaskID: teamFixtureCandidate},
		{Action: "https://untrusted.example", Body: []byte("{}")}, {Action: "run_get", RunID: "../owner"},
		{Action: "run_get", RunID: strings.ToUpper(teamFixtureID)}, {Action: "run_get", RunID: teamFixtureID, Body: []byte("{}")},
		{Action: "project_adopt", ProjectID: teamFixtureID, Body: []byte("{}")}, {Action: "project_context", Body: []byte("{}")},
		{Action: "run_start", RunID: teamFixtureID, Body: []byte("{}")}, {Action: "run_start"},
		{Action: "run_get", RunID: teamFixtureID, AfterSequence: 1}, {Action: "run_events", RunID: teamFixtureID, AfterSequence: math.MaxUint64},
		{Action: "handoff_ack", RunID: teamFixtureID, Body: []byte("{}")},
		{Action: "run_start", Body: make([]byte, MaxTeamControlBodyBytes+1)},
	} {
		if _, _, err := (&Client{}).TeamControl(context.Background(), "https://unused.example", "unused", request); err == nil {
			t.Fatalf("accepted %#v", request.Action)
		}
	}
}

func TestTeamControlResponseBudgetAndRedirectAreNotTruncatedOrRetried(t *testing.T) {
	for _, size := range []int{MaxTeamControlBodyBytes, MaxTeamControlBodyBytes + 1} {
		var calls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Location", "/never-follow")
			w.WriteHeader(302)
			_, _ = io.WriteString(w, strings.Repeat("x", size))
		}))
		status, body, err := New().TeamControl(context.Background(), upstream.URL, "token", TeamControlRequest{Action: "run_get", RunID: teamFixtureID})
		upstream.Close()
		if calls.Load() != 1 {
			t.Fatal("redirect or retry occurred")
		}
		if size == MaxTeamControlBodyBytes {
			if err != nil || status != 302 || len(body) != size {
				t.Fatalf("boundary status=%d bytes=%d err=%v", status, len(body), err)
			}
		} else if !errors.Is(err, ErrTeamControlResponseTooLarge) || len(body) != 0 {
			t.Fatal("oversize response returned partial body")
		}
	}
}

func TestTeamControlTransportCancellationDoesNotSubmitBusinessCancel(t *testing.T) {
	started := make(chan struct{})
	ended := make(chan struct{})
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if strings.HasSuffix(r.URL.Path, "/cancel") {
			t.Error("transport cancel invoked business cancel")
		}
		close(started)
		<-r.Context().Done()
		close(ended)
	}))
	defer upstream.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, _, err := New().TeamControl(ctx, upstream.URL, "token", TeamControlRequest{Action: "run_events", RunID: teamFixtureID})
		result <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not start")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("request did not cancel")
	}
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream did not cancel")
	}
	if calls.Load() != 1 {
		t.Fatal("unexpected extra request")
	}
}

func TestTeamCatalogHeaderRequiresExplicitNegotiationContext(t *testing.T) {
	for _, offered := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "negotiated"}[offered], func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				want := ""
				if offered {
					want = TeamContextCapability
				}
				if r.Header.Get("X-AiOpenTool-Team-Protocol") != want {
					t.Error("unexpected catalog capability header")
				}
				_, _ = io.WriteString(w, `{"data":[{"id":"physical-model"}]}`)
			}))
			defer upstream.Close()
			ctx := context.Background()
			if offered {
				ctx = WithTeamContextCatalog(ctx)
			}
			if _, _, err := New().Models(ctx, upstream.URL, "token", "version"); err != nil {
				t.Fatal(err)
			}
		})
	}
}
