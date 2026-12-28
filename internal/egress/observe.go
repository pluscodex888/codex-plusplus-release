package egress

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
)

var routeSalt = []byte(rand.Text())

func routeID(raw string) string {
	h := hmac.New(sha256.New, routeSalt)
	_, _ = h.Write([]byte(raw))
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// Classify reports local transport failures without replacing an upstream status.
func Classify(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline"
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return "dns"
	}
	var stage *stageError
	if errors.As(err, &stage) {
		return stage.stage
	}
	return "transport"
}

type stageError struct {
	stage string
	cause error
	// failure carries the classified transport reason when the stage knows it,
	// so the caller sees DNS/TCP/TLS/proxy instead of a bare stage name.
	failure *Failure
}

// Error keeps the historical "egress: <stage> failed" prefix — callers match on
// it — and appends the classified cause when one is known.
func (e *stageError) Error() string {
	message := "egress: " + e.stage + " failed"
	if summary := e.failure.Summary(); summary != "" {
		message += " (" + summary + ")"
	}
	return message
}

func (e *stageError) Unwrap() error { return e.cause }

// FailureOf reports the classified transport failure behind err, if any.
func FailureOf(err error) *Failure {
	var stage *stageError
	if errors.As(err, &stage) {
		return stage.failure
	}
	return nil
}

// observeFailure records the transport class plus the detailed failure fields
// on an audit event.
func observeFailure(event *Event, err error) {
	event.ErrorClass = Classify(err)
	if failure := FailureOf(err); failure != nil {
		event.FailureClass = failure.Category
		event.FailureDetail = failure.Detail()
		event.FailureMessage = failure.Message
	}
}
