package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type teamRuntimeCDPTestPipe struct {
	*teamRuntimePipeCodec
	files []*os.File
	once  sync.Once
}

func (p *teamRuntimeCDPTestPipe) Close() error {
	p.once.Do(func() {
		for _, f := range p.files {
			_ = f.Close()
		}
	})
	return nil
}

func teamRuntimeCDPTestConnection(t *testing.T) (*teamRuntimeCDP, *teamRuntimePipeCodec, context.Context) {
	t.Helper()
	toClient, browserWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	toBrowser, clientWrite, err := os.Pipe()
	if err != nil {
		toClient.Close()
		browserWrite.Close()
		t.Fatal(err)
	}
	transport := &teamRuntimeCDPTestPipe{files: []*os.File{toClient, browserWrite, toBrowser, clientWrite}}
	limits := teamRuntimeTestLimits()
	limits.MessageBytes, limits.TotalBytes = 12*1024*1024, 32*1024*1024
	transport.teamRuntimePipeCodec, err = newTeamRuntimePipeCodec(toClient, clientWrite, limits, func() { _ = transport.Close() })
	if err != nil {
		t.Fatal(err)
	}
	browser, err := newTeamRuntimePipeCodec(toBrowser, browserWrite, limits, func() { _ = transport.Close() })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	client, err := newTeamRuntimeCDP(ctx, transport)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = client.Close() })
	return client, browser, ctx
}

func teamRuntimeCDPTestCommand(t *testing.T, browser *teamRuntimePipeCodec) map[string]json.RawMessage {
	t.Helper()
	raw, err := browser.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	var command map[string]json.RawMessage
	if err = json.Unmarshal(raw, &command); err != nil {
		t.Fatal(err)
	}
	return command
}

func teamRuntimeCDPTestWrite(t *testing.T, browser *teamRuntimePipeCodec, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err = browser.WriteMessage(raw); err != nil {
		t.Fatal(err)
	}
}

func teamRuntimeCDPTestAwait(t *testing.T, ch <-chan teamRuntimeCDPReply) teamRuntimeCDPReply {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("CDP call did not finish")
		return teamRuntimeCDPReply{}
	}
}

// Real OS pipes and NUL framing: navigation remains pending while an event
// consumer sends Fetch fulfillment; unrelated replies can arrive out of order.
func TestTeamRuntimeCDPNavigationFetchInterleave(t *testing.T) {
	client, browser, ctx := teamRuntimeCDPTestConnection(t)
	navigation := make(chan teamRuntimeCDPReply, 1)
	go func() {
		r, e := client.Call(ctx, "pageA", "Page.navigate", json.RawMessage(`{"url":"https://team-capture.invalid/index.html"}`))
		navigation <- teamRuntimeCDPReply{r, e}
	}()
	nav := teamRuntimeCDPTestCommand(t, browser)
	teamRuntimeCDPTestWrite(t, browser, map[string]any{"method": "Fetch.requestPaused", "sessionId": "pageA", "params": map[string]any{"requestId": "fetch1", "request": map[string]any{"url": "https://team-capture.invalid/index.html", "method": "GET"}}})
	event, err := client.NextEvent(ctx)
	if err != nil || event.Method != "Fetch.requestPaused" || event.SessionID != "pageA" || !bytes.Contains(event.Params, []byte("fetch1")) {
		t.Fatalf("lost Fetch event: %v %+v", err, event)
	}
	fulfill := make(chan teamRuntimeCDPReply, 1)
	go func() {
		r, e := client.Call(ctx, event.SessionID, "Fetch.fulfillRequest", json.RawMessage(`{"requestId":"fetch1","responseCode":200,"body":"b2s="}`))
		fulfill <- teamRuntimeCDPReply{r, e}
	}()
	request := teamRuntimeCDPTestCommand(t, browser)
	if bytes.Equal(nav["id"], request["id"]) || string(request["method"]) != `"Fetch.fulfillRequest"` {
		t.Fatal("command identity lost")
	}
	teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": request["id"], "sessionId": "pageA", "result": map[string]any{}})
	if r := teamRuntimeCDPTestAwait(t, fulfill); r.err != nil || string(r.result) != "{}" {
		t.Fatalf("fulfill failed: %+v", r)
	}
	teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": nav["id"], "sessionId": "pageA", "result": map[string]any{"frameId": "frame1"}})
	if r := teamRuntimeCDPTestAwait(t, navigation); r.err != nil || string(r.result) != `{"frameId":"frame1"}` {
		t.Fatalf("navigation reply wrong: %+v", r)
	}
}

func TestTeamRuntimeCDPRejectsWrongReplies(t *testing.T) {
	for name, template := range map[string]string{
		"wrong_session":     `{"id":%s,"sessionId":"other","result":{}}`,
		"unknown_id":        `{"id":8192,"sessionId":"pageA","result":{}}`,
		"float_id":          `{"id":%s.0,"sessionId":"pageA","result":{}}`,
		"both_result_error": `{"id":%s,"sessionId":"pageA","result":{},"error":{"code":-1,"message":"bad"}}`,
		"null_result":       `{"id":%s,"sessionId":"pageA","result":null}`,
		"event_response":    `{"id":%s,"sessionId":"pageA","method":"Page.loadEventFired","params":{}}`,
		"null_error_code":   `{"id":%s,"sessionId":"pageA","error":{"code":null,"message":"bad"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			client, browser, ctx := teamRuntimeCDPTestConnection(t)
			result := make(chan teamRuntimeCDPReply, 1)
			go func() {
				r, e := client.Call(ctx, "pageA", "Page.enable", json.RawMessage(`{}`))
				result <- teamRuntimeCDPReply{r, e}
			}()
			command := teamRuntimeCDPTestCommand(t, browser)
			raw := strings.ReplaceAll(template, "%s", string(command["id"]))
			if err := browser.WriteMessage([]byte(raw)); err != nil {
				t.Fatal(err)
			}
			if reply := teamRuntimeCDPTestAwait(t, result); !errors.Is(reply.err, errTeamRuntimeCDP) || len(reply.result) != 0 {
				t.Fatalf("bad response accepted: %+v", reply)
			}
			if _, err := client.Call(ctx, "pageA", "Page.enable", json.RawMessage(`{}`)); err == nil {
				t.Fatal("terminal stream reused")
			}
		})
	}
}

func TestTeamRuntimeCDPCommandErrorIsBoundedAndRecoverable(t *testing.T) {
	client, browser, ctx := teamRuntimeCDPTestConnection(t)
	for i := 0; i < 2; i++ {
		result := make(chan teamRuntimeCDPReply, 1)
		go func() {
			r, e := client.Call(ctx, "", "Browser.getVersion", json.RawMessage(`{}`))
			result <- teamRuntimeCDPReply{r, e}
		}()
		command := teamRuntimeCDPTestCommand(t, browser)
		if _, exists := command["sessionId"]; exists {
			t.Fatal("root command gained session")
		}
		if i == 0 {
			teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": command["id"], "error": map[string]any{"code": -32601, "message": "private-page-content", "data": "private-local-path"}})
			reply := teamRuntimeCDPTestAwait(t, result)
			var protocol *teamRuntimeCDPCommandError
			if !errors.As(reply.err, &protocol) || protocol.Code != -32601 || strings.Contains(reply.err.Error(), "private") || client.Err() != nil {
				t.Fatalf("wrong protocol failure: %+v", reply)
			}
		} else {
			teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": command["id"], "result": map[string]any{"protocolVersion": "fixture"}})
			if r := teamRuntimeCDPTestAwait(t, result); r.err != nil {
				t.Fatal(r.err)
			}
		}
	}
}

func TestTeamRuntimeCDPCancelPendingAndBlockedWrite(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		t.Run(fmt.Sprint(blocked), func(t *testing.T) {
			client, browser, parent := teamRuntimeCDPTestConnection(t)
			ctx, cancel := context.WithCancel(parent)
			result := make(chan teamRuntimeCDPReply, 1)
			params := json.RawMessage(`{}`)
			if blocked {
				params = json.RawMessage(`{"body":"` + strings.Repeat("x", 2*1024*1024) + `"}`)
			}
			go func() {
				r, e := client.Call(ctx, "pageA", "Fetch.fulfillRequest", params)
				result <- teamRuntimeCDPReply{r, e}
			}()
			if blocked {
				// Observe an actual pipe write, then leave the body unread so
				// cancellation must interrupt the kernel write, not just await.
				if _, err := browser.r.ReadByte(); err != nil {
					t.Fatal(err)
				}
			} else {
				_ = teamRuntimeCDPTestCommand(t, browser)
			}
			cancel()
			if r := teamRuntimeCDPTestAwait(t, result); !errors.Is(r.err, context.Canceled) {
				t.Fatalf("cancel lost: %v", r.err)
			}
			if err := client.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTeamRuntimeCDPEventOverflowIsTerminal(t *testing.T) {
	for _, byteLimit := range []bool{false, true} {
		t.Run(fmt.Sprint(byteLimit), func(t *testing.T) {
			client, browser, ctx := teamRuntimeCDPTestConnection(t)
			count := teamRuntimeCDPEventCount + 1
			payload := "x"
			if byteLimit {
				count, payload = 1, strings.Repeat("x", teamRuntimeCDPEventBytes)
			}
			for i := 0; i < count; i++ {
				teamRuntimeCDPTestWrite(t, browser, map[string]any{"method": "Network.dataReceived", "params": map[string]any{"data": payload}})
			}
			select {
			case <-client.done:
			case <-ctx.Done():
				t.Fatal("overflow did not terminate")
			}
			if !errors.Is(client.Err(), errTeamRuntimeCDPBudget) {
				t.Fatal(client.Err())
			}
			if _, err := client.NextEvent(ctx); !errors.Is(err, errTeamRuntimeCDPBudget) {
				t.Fatal("partial event accepted after overflow")
			}
		})
	}
}

func TestTeamRuntimeCDPFinalReplyBeforeEOF(t *testing.T) {
	client, browser, ctx := teamRuntimeCDPTestConnection(t)
	result := make(chan teamRuntimeCDPReply, 1)
	go func() {
		r, e := client.Call(ctx, "", "Browser.getVersion", json.RawMessage(`{}`))
		result <- teamRuntimeCDPReply{r, e}
	}()
	command := teamRuntimeCDPTestCommand(t, browser)
	teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": command["id"], "result": map[string]any{"product": "fixture"}})
	// Close only the browser's write end: buffered complete response must drain.
	if err := browser.w.(*os.File).Close(); err != nil {
		t.Fatal(err)
	}
	if r := teamRuntimeCDPTestAwait(t, result); r.err != nil || string(r.result) != `{"product":"fixture"}` {
		t.Fatalf("final response lost: %+v", r)
	}
}

func TestTeamRuntimeCDPDuplicateReplyCannotResolveAnotherCall(t *testing.T) {
	client, browser, ctx := teamRuntimeCDPTestConnection(t)
	first := make(chan teamRuntimeCDPReply, 1)
	go func() {
		r, e := client.Call(ctx, "pageA", "Page.enable", json.RawMessage(`{}`))
		first <- teamRuntimeCDPReply{r, e}
	}()
	command := teamRuntimeCDPTestCommand(t, browser)
	reply := map[string]any{"id": command["id"], "sessionId": "pageA", "result": map[string]any{}}
	teamRuntimeCDPTestWrite(t, browser, reply)
	if result := teamRuntimeCDPTestAwait(t, first); result.err != nil {
		t.Fatal(result.err)
	}
	second := make(chan teamRuntimeCDPReply, 1)
	go func() {
		r, e := client.Call(ctx, "pageA", "Network.enable", json.RawMessage(`{}`))
		second <- teamRuntimeCDPReply{r, e}
	}()
	_ = teamRuntimeCDPTestCommand(t, browser)
	teamRuntimeCDPTestWrite(t, browser, reply)
	if result := teamRuntimeCDPTestAwait(t, second); !errors.Is(result.err, errTeamRuntimeCDP) || len(result.result) != 0 {
		t.Fatalf("duplicate resolved next call: %+v", result)
	}
}

func TestTeamRuntimeCDPInvalidCallerDoesNotWrite(t *testing.T) {
	client, browser, ctx := teamRuntimeCDPTestConnection(t)
	for _, item := range []struct{ session, method, params string }{
		{"", "Browser.getVersion\n", "{}"}, {"a/b", "Browser.getVersion", "{}"},
		{"", "Runtime.evaluate", `{"expression":"1","expression":"2"}`}, {"", "Browser.getVersion", "null"},
	} {
		if _, err := client.Call(ctx, item.session, item.method, json.RawMessage(item.params)); !errors.Is(err, errTeamRuntimeCDP) {
			t.Fatalf("invalid caller accepted: %v", err)
		}
	}
	result := make(chan teamRuntimeCDPReply, 1)
	go func() {
		r, e := client.Call(ctx, "", "Browser.getVersion", json.RawMessage(`{}`))
		result <- teamRuntimeCDPReply{r, e}
	}()
	command := teamRuntimeCDPTestCommand(t, browser)
	if string(command["id"]) != "1" || string(command["method"]) != `"Browser.getVersion"` {
		t.Fatal("invalid command leaked to pipe")
	}
	teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": command["id"], "result": map[string]any{}})
	if reply := teamRuntimeCDPTestAwait(t, result); reply.err != nil {
		t.Fatal(reply.err)
	}
}

func TestTeamRuntimeCDPCanceledEventWait(t *testing.T) {
	client, browser, ctx := teamRuntimeCDPTestConnection(t)
	barrier := make(chan teamRuntimeCDPReply, 1)
	go func() {
		r, e := client.Call(ctx, "", "Browser.getVersion", json.RawMessage(`{}`))
		barrier <- teamRuntimeCDPReply{r, e}
	}()
	command := teamRuntimeCDPTestCommand(t, browser)
	teamRuntimeCDPTestWrite(t, browser, map[string]any{"method": "Fetch.requestPaused", "sessionId": "pageA", "params": map[string]any{"requestId": "kept"}})
	teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": command["id"], "result": map[string]any{}})
	if r := teamRuntimeCDPTestAwait(t, barrier); r.err != nil {
		t.Fatal(r.err)
	}
	// The reply is a read-pump barrier: the earlier event is already queued.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if event, err := client.NextEvent(canceled); !errors.Is(err, context.Canceled) || event.Method != "" {
		t.Fatalf("canceled consumer received event: %+v %v", event, err)
	}
	event, err := client.NextEvent(ctx)
	if err != nil || event.Method != "Fetch.requestPaused" || string(event.Params) != `{"requestId":"kept"}` {
		t.Fatalf("pre-canceled wait consumed queued event: %+v %v", event, err)
	}
}

func TestTeamRuntimeCDPCommandBudgets(t *testing.T) {
	t.Run("pending", func(t *testing.T) {
		client, browser, ctx := teamRuntimeCDPTestConnection(t)
		results := make(chan teamRuntimeCDPReply, teamRuntimeCDPMaxPending)
		for i := 0; i < teamRuntimeCDPMaxPending; i++ {
			go func() {
				r, e := client.Call(ctx, "pageA", "Network.enable", json.RawMessage(`{}`))
				results <- teamRuntimeCDPReply{r, e}
			}()
			_ = teamRuntimeCDPTestCommand(t, browser)
		}
		if _, err := client.Call(ctx, "pageA", "Page.enable", json.RawMessage(`{}`)); !errors.Is(err, errTeamRuntimeCDPBudget) {
			t.Fatalf("pending bound: %v", err)
		}
		for i := 0; i < teamRuntimeCDPMaxPending; i++ {
			if r := teamRuntimeCDPTestAwait(t, results); !errors.Is(r.err, errTeamRuntimeCDPBudget) {
				t.Fatalf("pending caller leaked: %v", r.err)
			}
		}
	})
	t.Run("command_id", func(t *testing.T) {
		client, browser, ctx := teamRuntimeCDPTestConnection(t)
		// Seed the counter at the last valid ID; do not spend thousands of
		// redundant calls reaching the boundary under test.
		client.mu.Lock()
		client.nextID = teamRuntimeCDPMaxCommands - 1
		client.mu.Unlock()
		result := make(chan teamRuntimeCDPReply, 1)
		go func() {
			r, e := client.Call(ctx, "", "Browser.getVersion", json.RawMessage(`{}`))
			result <- teamRuntimeCDPReply{r, e}
		}()
		command := teamRuntimeCDPTestCommand(t, browser)
		if string(command["id"]) != fmt.Sprint(teamRuntimeCDPMaxCommands) {
			t.Fatal("last valid ID changed")
		}
		teamRuntimeCDPTestWrite(t, browser, map[string]any{"id": command["id"], "result": map[string]any{}})
		if r := teamRuntimeCDPTestAwait(t, result); r.err != nil {
			t.Fatal(r.err)
		}
		if _, err := client.Call(ctx, "", "Browser.getVersion", json.RawMessage(`{}`)); !errors.Is(err, errTeamRuntimeCDPBudget) {
			t.Fatal("exhausted IDs reused")
		}
	})
}

func TestTeamRuntimeCDPConcurrentCloseAndCancel(t *testing.T) {
	client, browser, parent := teamRuntimeCDPTestConnection(t)
	ctx, cancel := context.WithCancel(parent)
	result := make(chan teamRuntimeCDPReply, 1)
	go func() {
		r, e := client.Call(ctx, "pageA", "Fetch.fulfillRequest", json.RawMessage(`{"body":"`+strings.Repeat("x", 2*1024*1024)+`"}`))
		result <- teamRuntimeCDPReply{r, e}
	}()
	if _, err := browser.r.ReadByte(); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	closed := make(chan error, 3)
	for i := 0; i < 2; i++ {
		go func() { <-start; closed <- client.Close() }()
	}
	go func() { <-start; cancel(); closed <- client.Close() }()
	close(start)
	for i := 0; i < 3; i++ {
		select {
		case err := <-closed:
			if err != nil {
				t.Fatal(err)
			}
		case <-parent.Done():
			t.Fatal("concurrent close did not complete")
		}
	}
	r := teamRuntimeCDPTestAwait(t, result)
	if !errors.Is(r.err, context.Canceled) && !errors.Is(r.err, errTeamRuntimeCDPClosed) {
		t.Fatalf("wrong concurrent termination: %v", r.err)
	}
}
