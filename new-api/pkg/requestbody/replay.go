// Package requestbody supplies independent cursors over immutable request bytes.
// Reopening a body does not authorize another model execution.
package requestbody

import (
	"bytes"
	"errors"
	"io"
)

type Open func() (io.ReadCloser, error)

type factoryProvider interface {
	BodyFactory() (Open, error)
}

// Factory snapshots the current unread range without reading or copying it.
// The owner must keep the backing storage alive and immutable until all readers
// have closed. Each returned reader has its own cursor.
func Factory(reader io.Reader) (Open, error) {
	if provider, ok := reader.(factoryProvider); ok {
		return provider.BodyFactory()
	}
	if buffer, ok := reader.(*bytes.Buffer); ok {
		data := buffer.Bytes()
		return func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(data)), nil
		}, nil
	}
	if source, ok := reader.(interface {
		io.ReaderAt
		io.Seeker
		Size() int64
	}); ok {
		offset, err := source.Seek(0, io.SeekCurrent)
		if err != nil {
			return nil, err
		}
		length := source.Size() - offset
		if offset < 0 || length < 0 {
			return nil, errors.New("request body cursor out of range")
		}
		return func() (io.ReadCloser, error) {
			return io.NopCloser(io.NewSectionReader(source, offset, length)), nil
		}, nil
	}
	return nil, errors.New("request body has no independent reader")
}

// Reader hides the storage owner's Close method while preserving its replay
// factory. Closing an HTTP reader must never close the canonical storage.
type Reader struct {
	io.Reader
	open Open
	err  error
}

func Wrap(reader io.Reader) *Reader {
	open, err := Factory(reader)
	return &Reader{Reader: reader, open: open, err: err}
}

func (r *Reader) Close() error               { return nil }
func (r *Reader) BodyFactory() (Open, error) { return r.open, r.err }

type joined struct {
	io.Reader
	closers []io.Closer
}

func (r *joined) Close() error {
	var result error
	for _, closer := range r.closers {
		if err := closer.Close(); result == nil {
			result = err
		}
	}
	return result
}

// Join reopens each component independently, preserving the exact wire
// framing. A failed open closes only the readers already opened by this call.
func Join(parts ...Open) Open {
	return func() (io.ReadCloser, error) {
		result := &joined{}
		readers := make([]io.Reader, 0, len(parts))
		for _, open := range parts {
			reader, err := open()
			if err != nil {
				_ = result.Close()
				return nil, err
			}
			readers = append(readers, reader)
			result.closers = append(result.closers, reader)
		}
		result.Reader = io.MultiReader(readers...)
		return result, nil
	}
}
