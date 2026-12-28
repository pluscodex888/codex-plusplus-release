package poolproof

import (
	"context"
	"errors"
	"io"
	"time"
)

// FinalizeHTTPStream lets the observer verify the original EOF after an
// adapter stops on a valid native terminal. Any buffered trailing bytes were
// already observed; further bytes still pass through the same observer. No
// completion is synthesized, and a stuck/malformed tail cannot hold a card.
func FinalizeHTTPStream(ctx context.Context, body io.ReadCloser) error {
	if CollectorFromContext(ctx) == nil || body == nil {
		return nil
	}
	timer := time.AfterFunc(2*time.Second, func() { _ = body.Close() })
	defer timer.Stop()
	_, err := io.CopyN(io.Discard, body, 64<<10)
	if err == io.EOF {
		return nil
	}
	if err == nil {
		return errors.New("pool proof: excessive bytes after terminal")
	}
	return err
}
