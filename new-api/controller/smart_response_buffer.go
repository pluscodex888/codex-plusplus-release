package controller

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// smartResponseBuffer keeps a smart-scheduling candidate response private
// for a bounded startup window or until a protocol terminal event. This is
// required because a Responses/Chat upstream can emit normal SSE frames and
// only then report model_at_capacity or rate_limit_exceeded. In that case the
// original frames must never be exposed before the GLM replacement is ready.
//
// The buffer is bounded in both bytes and elapsed time. Waiting for terminal
// alone turns an active long generation into a downstream first-byte timeout.
// The time budget is checked only on actual upstream writes; no synthetic
// model event or background writer is created. Once released, replacement is
// permanently disabled, just as for a byte-budget overflow.
// A normal response larger than the bound
// is committed and the transaction is disabled; retaining an unbounded model
// response would let a provider exhaust gateway memory. The bound is large
// enough for ordinary tool runs and is observable in logs when exceeded.
const smartResponseBufferLimit = 2 << 20
const smartResponseBufferWindow = 5 * time.Second

type smartResponseBuffer struct {
	gin.ResponseWriter
	body        bytes.Buffer
	status      int
	written     bool
	passthrough bool
	overflow    bool
	startedAt   time.Time
}

func newSmartResponseBuffer(underlying gin.ResponseWriter) *smartResponseBuffer {
	return &smartResponseBuffer{ResponseWriter: underlying}
}

func (w *smartResponseBuffer) WriteHeader(code int) {
	if code <= 0 || w.passthrough {
		if w.passthrough {
			w.ResponseWriter.WriteHeader(code)
		}
		return
	}
	if !w.written {
		w.status = code
	}
}

func (w *smartResponseBuffer) WriteHeaderNow() {
	if w.passthrough {
		w.ResponseWriter.WriteHeaderNow()
		return
	}
	if !w.written {
		w.status = w.statusOrDefault()
		w.written = true
	}
}

func (w *smartResponseBuffer) Write(p []byte) (int, error) {
	if w.passthrough {
		return w.ResponseWriter.Write(p)
	}
	if len(p) > 0 && w.startedAt.IsZero() {
		w.startedAt = time.Now()
	}
	if w.body.Len()+len(p) > smartResponseBufferLimit ||
		(!w.startedAt.IsZero() && time.Since(w.startedAt) >= smartResponseBufferWindow) {
		w.commit()
		w.passthrough = true
		w.overflow = true
		return w.ResponseWriter.Write(p)
	}
	w.WriteHeaderNow()
	return w.body.Write(p)
}

func (w *smartResponseBuffer) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *smartResponseBuffer) Flush() {
	// Flush becomes live once a real write exhausts the startup budget.
	if w.passthrough {
		w.ResponseWriter.Flush()
	}
}

func (w *smartResponseBuffer) Status() int {
	if w.passthrough {
		return w.ResponseWriter.Status()
	}
	return w.statusOrDefault()
}

func (w *smartResponseBuffer) Size() int {
	if w.passthrough {
		return w.ResponseWriter.Size()
	}
	if !w.written {
		return -1
	}
	return w.body.Len()
}

func (w *smartResponseBuffer) Written() bool {
	if w.passthrough {
		return w.ResponseWriter.Written()
	}
	return w.written
}

func (w *smartResponseBuffer) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if !w.passthrough {
		w.commit()
		w.passthrough = true
	}
	return w.ResponseWriter.(http.Hijacker).Hijack()
}

func (w *smartResponseBuffer) CloseNotify() <-chan bool {
	return w.ResponseWriter.(http.CloseNotifier).CloseNotify()
}

func (w *smartResponseBuffer) Pusher() http.Pusher {
	return w.ResponseWriter.Pusher()
}

func (w *smartResponseBuffer) statusOrDefault() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (w *smartResponseBuffer) commit() {
	if w.passthrough {
		return
	}
	if w.written {
		w.ResponseWriter.WriteHeader(w.statusOrDefault())
	}
	if w.body.Len() != 0 {
		_, _ = w.ResponseWriter.Write(w.body.Bytes())
	}
	w.body.Reset()
	w.written = false
	w.startedAt = time.Time{}
}

func (w *smartResponseBuffer) Commit() {
	if w.passthrough {
		return
	}
	w.commit()
}

func (w *smartResponseBuffer) Discard() {
	if w.passthrough {
		return
	}
	w.body.Reset()
	w.status = 0
	w.written = false
	w.startedAt = time.Time{}
}

func (w *smartResponseBuffer) Overflowed() bool { return w.overflow }

func (w *smartResponseBuffer) String() string {
	return fmt.Sprintf("written=%t passthrough=%t overflow=%t bytes=%d", w.written, w.passthrough, w.overflow, w.body.Len())
}

var _ gin.ResponseWriter = (*smartResponseBuffer)(nil)
var _ io.Writer = (*smartResponseBuffer)(nil)
