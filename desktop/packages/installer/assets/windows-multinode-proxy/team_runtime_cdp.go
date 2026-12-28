package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// This internal client consumes the owned NUL-framed pipe only. It neither
// launches a browser nor grants a model access to arbitrary CDP commands.
// The capture runner must still establish OS isolation and fixed authority.
type teamRuntimeCDPTransport interface {
	ReadMessage() ([]byte, error)
	WriteMessage([]byte) error
	Close() error
}

const (
	teamRuntimeCDPMaxCommands = 8192
	teamRuntimeCDPMaxPending  = 32
	teamRuntimeCDPEventCount  = 128
	teamRuntimeCDPEventBytes  = 8 * 1024 * 1024
)

var (
	errTeamRuntimeCDP       = errors.New("team_runtime_cdp_invalid")
	errTeamRuntimeCDPClosed = errors.New("team_runtime_cdp_closed")
	errTeamRuntimeCDPBudget = errors.New("team_runtime_cdp_budget")
)

// Browser error text/data may contain page content or local paths. Retain the
// protocol code without exporting those strings into operation diagnostics.
type teamRuntimeCDPCommandError struct{ Code int64 }

func (e *teamRuntimeCDPCommandError) Error() string {
	return fmt.Sprintf("team_runtime_cdp_command_error:%d", e.Code)
}

type teamRuntimeCDPEvent struct {
	Method    string
	SessionID string
	Params    json.RawMessage
	bytes     int
	sequence  uint64
	owner     *teamRuntimeCDP
}

type teamRuntimeCDPReply struct {
	result json.RawMessage
	err    error
}

type teamRuntimeCDPPending struct {
	session  string
	result   chan teamRuntimeCDPReply
	boundary *uint64
}

type teamRuntimeCDP struct {
	pipe                                                   teamRuntimeCDPTransport
	mu                                                     sync.Mutex
	nextID                                                 uint64
	pending                                                map[uint64]teamRuntimeCDPPending
	eventBytes                                             int
	events                                                 chan teamRuntimeCDPEvent
	done                                                   chan struct{}
	readDone                                               chan struct{}
	closed                                                 chan struct{}
	stopOnce                                               sync.Once
	err                                                    error
	closeErr                                               error
	eventSequence, deliveredSequence, acknowledgedSequence uint64
	eventAcknowledged                                      chan struct{}
	eventTrail                                             []teamRuntimeCDPEventMarker
}

// Bounded diagnostic metadata only; never retain event payloads or page data.
type teamRuntimeCDPEventMarker struct {
	Sequence  uint64
	Method    string
	Lifecycle string `json:",omitempty"`
}

func newTeamRuntimeCDP(ctx context.Context, pipe teamRuntimeCDPTransport) (*teamRuntimeCDP, error) {
	if ctx == nil || pipe == nil || ctx.Err() != nil {
		return nil, errTeamRuntimeCDP
	}
	deadline, bounded := ctx.Deadline()
	if !bounded || time.Until(deadline) > 120*time.Second {
		return nil, errTeamRuntimeCDP
	}
	c := &teamRuntimeCDP{pipe: pipe, pending: make(map[uint64]teamRuntimeCDPPending), events: make(chan teamRuntimeCDPEvent, teamRuntimeCDPEventCount), done: make(chan struct{}), readDone: make(chan struct{}), closed: make(chan struct{}), eventAcknowledged: make(chan struct{})}
	go c.read()
	go func() {
		select {
		case <-ctx.Done():
			c.fail(ctx.Err())
		case <-c.done:
		}
	}()
	return c, nil
}

func (c *teamRuntimeCDP) fail(err error) {
	c.stopOnce.Do(func() {
		c.mu.Lock()
		c.err = err
		c.pending = nil
		close(c.done)
		c.mu.Unlock()
		// Close must interrupt both pipe reads and writes. The native transport
		// separately observes the owned Job's exit; pipe closure is not proof.
		c.closeErr = c.pipe.Close()
		close(c.closed)
	})
}

func (c *teamRuntimeCDP) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *teamRuntimeCDP) Close() error {
	c.fail(errTeamRuntimeCDPClosed)
	<-c.readDone
	<-c.closed
	return c.closeErr
}

func teamRuntimeCDPToken(s string, method bool) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for _, b := range []byte(s) {
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == '-' || method && b == '.') {
			return false
		}
	}
	return !method || strings.Count(s, ".") == 1 && !strings.HasPrefix(s, ".") && !strings.HasSuffix(s, ".")
}

// Cancelling any in-flight command terminates this capture's transport. We
// never reuse an abandoned command ID or silently accept its late response.
func (c *teamRuntimeCDP) Call(ctx context.Context, session, method string, params json.RawMessage) (json.RawMessage, error) {
	return c.callWithBoundary(ctx, session, method, params, nil)
}

// boundary is written by the read pump before publishing the matching reply.
// It counts only events received BEFORE that response, not future browser work.
func (c *teamRuntimeCDP) callWithBoundary(ctx context.Context, session, method string, params json.RawMessage, boundary *uint64) (json.RawMessage, error) {
	if ctx == nil || !teamRuntimeCDPToken(method, true) || session != "" && !teamRuntimeCDPToken(session, false) || !teamRuntimePipeJSON(params) {
		return nil, errTeamRuntimeCDP
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return nil, err
	}
	if c.nextID >= teamRuntimeCDPMaxCommands || len(c.pending) >= teamRuntimeCDPMaxPending {
		c.mu.Unlock()
		c.fail(errTeamRuntimeCDPBudget)
		return nil, errTeamRuntimeCDPBudget
	}
	c.nextID++
	id := c.nextID
	pending := teamRuntimeCDPPending{session: session, result: make(chan teamRuntimeCDPReply, 1), boundary: boundary}
	c.pending[id] = pending
	c.mu.Unlock()
	command := struct {
		ID        uint64          `json:"id"`
		Method    string          `json:"method"`
		Params    json.RawMessage `json:"params"`
		SessionID string          `json:"sessionId,omitempty"`
	}{id, method, params, session}
	raw, err := json.Marshal(command)
	if err != nil {
		c.fail(errTeamRuntimeCDP)
		return nil, errTeamRuntimeCDP
	}
	stop := context.AfterFunc(ctx, func() { c.fail(ctx.Err()) })
	defer stop()
	if err = c.pipe.WriteMessage(raw); err != nil {
		c.fail(errTeamRuntimeCDP)
		return nil, c.Err()
	}
	select {
	case reply := <-pending.result:
		return reply.result, reply.err
	case <-c.done:
		// A final, fully received reply preceding EOF must not be lost to
		// select scheduling. The runner still checks terminal transport state.
		select {
		case reply := <-pending.result:
			return reply.result, reply.err
		default:
			return nil, c.Err()
		}
	}
}

// A separate event consumer can issue Fetch.fulfillRequest while navigation
// is awaiting its reply. The read pump never invokes user callbacks or waits
// for event handling, preventing a navigation/Fetch deadlock.
func (c *teamRuntimeCDP) NextEvent(ctx context.Context) (teamRuntimeCDPEvent, error) {
	if ctx == nil {
		return teamRuntimeCDPEvent{}, errTeamRuntimeCDP
	}
	if err := ctx.Err(); err != nil {
		return teamRuntimeCDPEvent{}, err
	}
	select {
	case <-ctx.Done():
		return teamRuntimeCDPEvent{}, ctx.Err()
	case <-c.done:
		return teamRuntimeCDPEvent{}, c.Err()
	case event := <-c.events:
		c.mu.Lock()
		c.eventBytes -= event.bytes
		err := c.err
		if event.sequence != c.deliveredSequence+1 && err == nil {
			err = errTeamRuntimeCDP
		}
		if err == nil {
			c.deliveredSequence = event.sequence
		}
		c.mu.Unlock()
		if err != nil {
			c.fail(err)
			return teamRuntimeCDPEvent{}, err
		}
		if err := ctx.Err(); err != nil {
			// This event has already left the queue. Do not continue a capture
			// after silently losing a request/resource observation to a race.
			c.fail(err)
			return teamRuntimeCDPEvent{}, err
		}
		return event, nil
	}
}

func (c *teamRuntimeCDP) read() {
	defer close(c.readDone)
	for {
		raw, err := c.pipe.ReadMessage()
		if err != nil {
			reason := errTeamRuntimeCDP
			if errors.Is(err, io.EOF) {
				reason = errTeamRuntimeCDPClosed
			} else if errors.Is(err, errTeamRuntimePipeBudget) {
				reason = errTeamRuntimeCDPBudget
			}
			c.fail(reason)
			return
		}
		if err := c.receive(raw); err != nil {
			c.fail(err)
			return
		}
	}
}

func (c *teamRuntimeCDP) receive(raw []byte) error {
	if !teamRuntimePipeJSON(raw) {
		return errTeamRuntimeCDP
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil {
		return errTeamRuntimeCDP
	}
	var session string
	if v, exists := envelope["sessionId"]; exists {
		if json.Unmarshal(v, &session) != nil || !teamRuntimeCDPToken(session, false) {
			return errTeamRuntimeCDP
		}
	}
	if value, response := envelope["id"]; response {
		for key := range envelope {
			if key != "id" && key != "sessionId" && key != "result" && key != "error" {
				return errTeamRuntimeCDP
			}
		}
		id, err := strconv.ParseUint(string(bytes.TrimSpace(value)), 10, 32)
		if err != nil || id == 0 || id > teamRuntimeCDPMaxCommands {
			return errTeamRuntimeCDP
		}
		result, hasResult := envelope["result"]
		failure, hasFailure := envelope["error"]
		if hasResult == hasFailure || hasResult && !teamRuntimePipeJSON(result) {
			return errTeamRuntimeCDP
		}
		reply := teamRuntimeCDPReply{result: result}
		if hasFailure {
			var body struct {
				Code    *int64          `json:"code"`
				Message *string         `json:"message"`
				Data    json.RawMessage `json:"data,omitempty"`
			}
			if !teamRuntimePipeJSON(failure) || decodeTeamVerificationStrict(failure, &body) != nil || body.Code == nil || body.Message == nil {
				return errTeamRuntimeCDP
			}
			reply.err = &teamRuntimeCDPCommandError{Code: *body.Code}
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		pending, exists := c.pending[id]
		if c.err != nil || !exists || pending.session != session {
			return errTeamRuntimeCDP
		}
		delete(c.pending, id)
		if pending.boundary != nil {
			*pending.boundary = c.eventSequence
		}
		pending.result <- reply
		return nil
	}
	for key := range envelope {
		if key != "method" && key != "params" && key != "sessionId" {
			return errTeamRuntimeCDP
		}
	}
	var method string
	if json.Unmarshal(envelope["method"], &method) != nil || !teamRuntimeCDPToken(method, true) {
		return errTeamRuntimeCDP
	}
	params, exists := envelope["params"]
	if !exists {
		params = json.RawMessage(`{}`)
	}
	if !teamRuntimePipeJSON(params) {
		return errTeamRuntimeCDP
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	if len(raw) > teamRuntimeCDPEventBytes-c.eventBytes {
		return errTeamRuntimeCDPBudget
	}
	if c.eventSequence == ^uint64(0) {
		return errTeamRuntimeCDPBudget
	}
	event := teamRuntimeCDPEvent{Method: method, SessionID: session, Params: params, bytes: len(raw), sequence: c.eventSequence + 1, owner: c}
	select {
	case c.events <- event:
		c.eventBytes += len(raw)
		c.eventSequence++
		if len(c.eventTrail) == 16 {
			c.eventTrail = c.eventTrail[1:]
		}
		marker := teamRuntimeCDPEventMarker{Sequence: c.eventSequence, Method: method}
		if method == "Page.lifecycleEvent" {
			var value struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(params, &value) == nil {
				switch value.Name {
				case "init", "DOMContentLoaded", "load", "firstPaint", "firstContentfulPaint", "firstMeaningfulPaint", "firstMeaningfulPaintCandidate", "networkIdle", "networkAlmostIdle":
					marker.Lifecycle = value.Name
				default:
					marker.Lifecycle = "other"
				}
			}
		}
		c.eventTrail = append(c.eventTrail, marker)
		return nil
	default:
		return errTeamRuntimeCDPBudget
	}
}

// Only the existing single event consumer calls this, AFTER all handlers have
// accepted the event. Taking it out of the queue is not completion. The local
// owner/sequence are never decoded from page-controlled params or console text.
// Existing Call/NextEvent consumers do not need ACK unless using a checkpoint.
func (c *teamRuntimeCDP) AcknowledgeEvent(event teamRuntimeCDPEvent) error {
	c.mu.Lock()
	err := c.err
	if err == nil && (event.owner != c || event.sequence == 0 || event.sequence != c.acknowledgedSequence+1 || event.sequence > c.deliveredSequence) {
		err = errTeamRuntimeCDP
	}
	if err == nil {
		c.acknowledgedSequence = event.sequence
		close(c.eventAcknowledged)
		c.eventAcknowledged = make(chan struct{})
	}
	c.mu.Unlock()
	if err != nil {
		c.fail(err)
	}
	return err
}

func (c *teamRuntimeCDP) waitEvents(ctx context.Context, sequence uint64) error {
	if ctx == nil {
		return errTeamRuntimeCDP
	}
	for {
		if err := ctx.Err(); err != nil {
			c.fail(err)
			return err
		}
		c.mu.Lock()
		err := c.err
		if err == nil && sequence > c.eventSequence {
			err = errTeamRuntimeCDP
		}
		done, changed := c.acknowledgedSequence >= sequence, c.eventAcknowledged
		c.mu.Unlock()
		if err != nil {
			c.fail(err)
			return err
		}
		if done {
			return nil
		}
		select {
		case <-changed:
		case <-c.done:
			return c.Err()
		case <-ctx.Done():
			c.fail(ctx.Err())
			return ctx.Err()
		}
	}
}

type teamRuntimeCDPFrameBoundary struct {
	FrameID, LoaderID, URL string
	Sequence               uint64
}

// A read-only protocol response establishes an input-stream boundary. It is
// NOT a renderer/network-idle claim. Never invoke this from the event consumer:
// that consumer must remain able to fulfill requests and acknowledge events.
func (c *teamRuntimeCDP) synchronizeEvents(ctx context.Context, session string) (teamRuntimeCDPFrameBoundary, error) {
	var out teamRuntimeCDPFrameBoundary
	if ctx == nil || !teamRuntimeCDPToken(session, false) {
		return out, errTeamRuntimeCDP
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := c.callWithBoundary(ctx, session, "Page.getFrameTree", json.RawMessage(`{}`), &out.Sequence)
	if err != nil {
		return teamRuntimeCDPFrameBoundary{}, err
	}
	var body struct {
		FrameTree struct {
			Frame struct {
				ID, LoaderID, URL string
				ParentID          json.RawMessage
			}
			ChildFrames []json.RawMessage
		}
	}
	if len(raw) > 64*1024 || json.Unmarshal(raw, &body) != nil || !teamRuntimeCDPToken(body.FrameTree.Frame.ID, false) || !teamRuntimeCDPToken(body.FrameTree.Frame.LoaderID, false) || len(body.FrameTree.Frame.URL) == 0 || len(body.FrameTree.Frame.URL) > 2048 || len(body.FrameTree.Frame.ParentID) != 0 || len(body.FrameTree.ChildFrames) != 0 {
		c.fail(errTeamRuntimeCDP)
		return teamRuntimeCDPFrameBoundary{}, errTeamRuntimeCDP
	}
	if err = c.waitEvents(ctx, out.Sequence); err != nil {
		return teamRuntimeCDPFrameBoundary{}, err
	}
	if err = ctx.Err(); err == nil {
		err = c.Err()
	}
	if err != nil {
		return teamRuntimeCDPFrameBoundary{}, err
	}
	out.FrameID, out.LoaderID, out.URL = body.FrameTree.Frame.ID, body.FrameTree.Frame.LoaderID, body.FrameTree.Frame.URL
	return out, nil
}
