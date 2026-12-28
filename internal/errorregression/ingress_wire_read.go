package errorregression

import (
	"errors"
	"io"
	"net"
)

// Only the original HTTP request-body reader establishes this wire boundary.
// A decoder's unexpected EOF remains a protocol candidate. The wrapper goes
// only to classification; teeBody returns the original bytes and error.
func bodyReadClassificationError(stage string, response bool, err error) error {
	if stage == "ingress" && !response && errors.Is(err, io.ErrUnexpectedEOF) {
		return &net.OpError{Op: "read", Net: "http-request-body", Err: err}
	}
	return err
}
