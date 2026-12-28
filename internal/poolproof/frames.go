package poolproof

import (
	"context"
	"errors"
	"sync"
)

// FrameObserver consumes original, complete WebSocket message payloads before
// any translator or compatibility rewrite. A successful handshake is no proof.
type FrameObserver struct {
	mu        sync.Mutex
	ctx       context.Context
	parser    *parser
	binding   Binding
	model     string
	sequence  uint64
	collector *Collector
	done      bool
}

func NewFrameObserver(ctx context.Context, binding Binding, model string) *FrameObserver {
	if ctx == nil || binding.CredentialID == "" || model == "" || binding.Protocol != "openai-responses" {
		return nil
	}
	collector := CollectorFromContext(ctx)
	if collector == nil && (binding.ProviderID == "" || binding.Fingerprint == "") {
		return nil
	}
	sequence := Default.sequence.Add(1)
	collector.begin(binding, model, sequence)
	p := newParser(binding.Protocol, true)
	p.allowResponseDone = true
	return &FrameObserver{ctx: ctx, parser: p, binding: binding, model: model, sequence: sequence, collector: collector}
}

func (o *FrameObserver) ObserveFrame(payload []byte) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.done || o.parser.failed {
		return
	}
	if len(payload) > 2<<20 {
		o.parser.failed = true
		return
	}
	o.parser.parseEvent(payload)
}

// Finish must run before the leaf executor publishes its final completion. The
// caller passes its actual transport/context error, never translated status.
func (o *FrameObserver) Finish(err error) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.done {
		return
	}
	o.done = true
	caps, complete := o.parser.result()
	complete = complete && err == nil && o.ctx.Err() == nil
	if o.binding.ProviderID != "" && o.binding.Fingerprint != "" {
		if complete {
			Default.finish(o.binding, o.model, o.sequence, caps, true)
		} else {
			status := o.parser.failureStatus
			if status == -1 && (err != nil || o.ctx.Err() != nil) {
				status = 0
				var statusError interface{ StatusCode() int }
				if errors.As(err, &statusError) {
					status = statusError.StatusCode()
				}
			}
			Default.RecordFailure(o.binding, o.model, o.sequence, status)
		}
	}
	o.collector.finish(o.sequence, caps, complete)
}
