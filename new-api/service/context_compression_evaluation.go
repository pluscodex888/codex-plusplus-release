package service

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/model"
)

type ContextCompressionEvaluationSink interface {
	PutComparison(context.Context, model.ContextCompressionComparison) ([]model.ContextCompressionEvaluation, error)
}

type contextCompressionObservationSink interface {
	PutObservation(context.Context, model.ContextCompressionComparison) ([]model.ContextCompressionEvaluation, error)
}

type compressionEvaluationWork struct {
	input       model.ContextCompressionComparison
	observation bool
}

type ContextCompressionEvaluationStats struct {
	Queued, Persisted, Failed, Dropped uint64
}

// A bounded metadata-only writer. Queued is NOT durable success. One consumer
// writes four-arm transactions with a deadline; no goroutine per request and
// no model execution is performed here. Explicit lifecycle is owned by host.
type ContextCompressionEvaluationWriter struct {
	mu                                 sync.Mutex
	closed                             bool
	queue                              chan compressionEvaluationWork
	done                               chan struct{}
	ctx                                context.Context
	cancel                             context.CancelFunc
	sink                               ContextCompressionEvaluationSink
	timeout                            time.Duration
	queued, persisted, failed, dropped atomic.Uint64
}

func NewContextCompressionEvaluationWriter(sink ContextCompressionEvaluationSink, capacity int, timeout time.Duration) (*ContextCompressionEvaluationWriter, error) {
	if sink == nil || capacity < 1 || capacity > 1024 || timeout <= 0 || timeout > 5*time.Second {
		return nil, model.ErrCompressionEvaluationInvalid
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &ContextCompressionEvaluationWriter{queue: make(chan compressionEvaluationWork, capacity), done: make(chan struct{}), ctx: ctx, cancel: cancel, sink: sink, timeout: timeout}
	go w.run()
	return w, nil
}

// No ordinary request waits for a database or gets marked quality-passed.
// Return codes contain no source text or exception details.
func (w *ContextCompressionEvaluationWriter) TrySubmit(input model.ContextCompressionComparison) string {
	return w.submit(input, false)
}

func (w *ContextCompressionEvaluationWriter) TrySubmitObservation(input model.ContextCompressionComparison) string {
	return w.submit(input, true)
}

func (w *ContextCompressionEvaluationWriter) submit(input model.ContextCompressionComparison, observation bool) string {
	if w == nil {
		return "closed"
	}
	normalize := model.NormalizeContextCompressionComparison
	if observation {
		if _, ok := w.sink.(contextCompressionObservationSink); !ok {
			return "invalid"
		}
		normalize = model.NormalizeContextCompressionObservation
	}
	copy, err := normalize(input)
	if err != nil {
		return "invalid"
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return "closed"
	}
	select {
	case w.queue <- compressionEvaluationWork{input: copy, observation: observation}:
		w.queued.Add(1)
		return "queued"
	default:
		w.dropped.Add(1)
		return "queue_full"
	}
}

func (w *ContextCompressionEvaluationWriter) run() {
	defer close(w.done)
	for input := range w.queue {
		if w.ctx.Err() != nil {
			w.dropped.Add(1)
			continue
		}
		ctx, cancel := context.WithTimeout(w.ctx, w.timeout)
		err := w.persist(ctx, input)
		cancel()
		if err != nil {
			w.failed.Add(1)
		} else {
			w.persisted.Add(1)
		}
	}
}

func (w *ContextCompressionEvaluationWriter) persist(ctx context.Context, work compressionEvaluationWork) (err error) {
	defer func() {
		if recover() != nil {
			err = model.ErrCompressionEvaluationStore
		}
	}()
	if work.observation {
		_, err = w.sink.(contextCompressionObservationSink).PutObservation(ctx, work.input)
	} else {
		_, err = w.sink.PutComparison(ctx, work.input)
	}
	return err
}

func (w *ContextCompressionEvaluationWriter) Stats() ContextCompressionEvaluationStats {
	if w == nil {
		return ContextCompressionEvaluationStats{}
	}
	return ContextCompressionEvaluationStats{Queued: w.queued.Load(), Persisted: w.persisted.Load(), Failed: w.failed.Load(), Dropped: w.dropped.Load()}
}

// Flush is bounded by the supplied shutdown context. A canceled flush is
// reported as such; pending observations are never called persisted.
func (w *ContextCompressionEvaluationWriter) Close(ctx context.Context) error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.queue)
	}
	w.mu.Unlock()
	select {
	case <-w.done:
		w.cancel()
		return nil
	case <-ctx.Done():
		w.cancel()
		return ctx.Err()
	}
}
