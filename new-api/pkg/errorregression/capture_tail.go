package errorregression

import (
	"context"
	"errors"
	"io"
	"net/http"
)

// The existing per-request cap includes this small metadata-only tail. Ordinary
// snapshots cannot consume it, and repeated errors cannot exceed the same cap.
const captureFailureReserve int64 = 16 << 10

// Keep half of the metadata tail for the single middleware identity and Finish
// observations. Repeated failure events must not consume their space. This is
// part of the existing cap, not an additional per-request allocation.
const captureFinalReserve int64 = 8 << 10

func captureFailureMetadata(status int, code string, err error) map[string]any {
	data := map[string]any{"error_code": bounded(code, 256), "http_status": status}
	// Never persist arbitrary error text: it can contain credentials or input.
	// These diagnostics do not change classification, forwarding or retry rules.
	switch {
	case errors.Is(err, context.Canceled):
		data["cause_kind"] = "context_canceled"
	case errors.Is(err, context.DeadlineExceeded):
		data["cause_kind"] = "context_deadline_exceeded"
	case errors.Is(err, http.ErrBodyReadAfterClose):
		data["cause_kind"] = "body_read_after_close"
	case errors.Is(err, io.ErrClosedPipe):
		data["cause_kind"] = "closed_pipe"
	case errors.Is(err, io.ErrUnexpectedEOF):
		data["cause_kind"] = "unexpected_eof"
	case err != nil && err.Error() == "http: read on closed response body":
		data["cause_kind"] = "closed_response_body"
	}
	return data
}

func (r *Recorder) writeFailureMetadata(stage string, status int, code string, err error) {
	r.writeWithinLimit(stage, captureFailureMetadata(status, code, err), maxCaptureBytes-captureFinalReserve)
}

func (r *Recorder) writeFinalMetadata(stage string, value any) {
	r.writeWithinLimit(stage, value, maxCaptureBytes)
}
