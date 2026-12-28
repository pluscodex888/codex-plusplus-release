package relay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/glmbridge"
	"github.com/QuantumNous/new-api/pkg/serverweb"
)

var serverWebIdleDeadline = &serverWebIdleTimeout{}

// net/http returns a request's cancellation cause from Body.Read. Preserve the
// stable wire message while letting transport observers recognize this local
// idle deadline instead of archiving it as an unknown body/protocol failure.
type serverWebIdleTimeout struct{}

func (*serverWebIdleTimeout) Error() string { return "server_web_upstream_idle_timeout" }
func (*serverWebIdleTimeout) Unwrap() error { return context.DeadlineExceeded }

// Each model round owns its inactivity budget. Local Flush/keepalive calls do
// not count as upstream activity, and a client cancellation always wins.
func serverWebIdleContext(parent context.Context, budget time.Duration) (context.Context, func(), context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)
	var mu sync.Mutex
	last := time.Now()
	stopped := false
	var timer *time.Timer
	mu.Lock()
	timer = time.AfterFunc(budget, func() {
		mu.Lock()
		defer mu.Unlock()
		if stopped {
			return
		}
		remaining := budget - time.Since(last)
		if remaining > 0 {
			timer.Reset(remaining)
			return
		}
		stopped = true
		cancel(serverWebIdleDeadline)
	})
	mu.Unlock()
	progress := func() {
		mu.Lock()
		defer mu.Unlock()
		if stopped || ctx.Err() != nil {
			return
		}
		last = time.Now()
		timer.Reset(budget)
	}
	stop := func() {
		mu.Lock()
		stopped = true
		timer.Stop()
		mu.Unlock()
		cancel(context.Canceled)
	}
	return ctx, progress, stop
}

// Internal tool calls stay private until the complete upstream response has
// passed its normal adaptor and terminal checks. EOF/DONE alone is not success.
func serverWebRoundResponse(raw []byte) (serverweb.Object, error) {
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		var result serverweb.Object
		if err := common.Unmarshal(raw, &result); err != nil {
			return nil, err
		}
		if result["status"] != "completed" || result["error"] != nil {
			return nil, errors.New("server web round did not complete")
		}
		return result, nil
	}
	reader := glmbridge.NewFrameReader(bytes.NewReader(raw))
	var completed serverweb.Object
	for {
		frame, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		data := bytes.TrimSpace(frame.Data)
		if len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
			continue
		}
		var event serverweb.Object
		if err = common.Unmarshal(data, &event); err != nil {
			return nil, err
		}
		if completed != nil {
			return nil, errors.New("server web round data after terminal")
		}
		kind, _ := event["type"].(string)
		if kind == "error" || kind == "response.failed" || kind == "response.incomplete" || event["error"] != nil {
			return nil, fmt.Errorf("server web round upstream terminal failure: %s", kind)
		}
		if kind != "response.completed" {
			continue
		}
		completed, _ = event["response"].(map[string]any)
		if completed == nil || completed["status"] != "completed" || completed["error"] != nil {
			return nil, errors.New("invalid server web round terminal response")
		}
	}
	if completed == nil {
		return nil, errors.New("server web round ended without completed response")
	}
	return completed, nil
}
