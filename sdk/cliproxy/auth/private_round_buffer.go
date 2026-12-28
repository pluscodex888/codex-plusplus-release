package auth

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"syscall"

	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
)

// The limit bounds retained payload memory, not the size of a valid response.
// SSE framing and item/done snapshots can be much larger than generated text.
const privateRoundMemoryLimit = 8 * 1024 * 1024

// Include slice capacity growth and small-allocation overhead, so millions of
// tiny frames cannot bypass the retained-memory threshold.
const privateRoundChunkOverhead = 64

var errPrivateRoundStorage = &Error{Code: "private_round_storage_failed", Message: "private model round staging failed", HTTPStatus: 502}

// Retain the existing complete public error while keeping a typed local storage
// cause available to the caller's no-fallback/no-provider-penalty decision.
type privateRoundCommittedFailure struct {
	detail *Error
	cause  error
}

func (e *privateRoundCommittedFailure) Error() string   { return e.detail.Error() }
func (e *privateRoundCommittedFailure) StatusCode() int { return e.detail.StatusCode() }
func (e *privateRoundCommittedFailure) Unwrap() []error { return []error{e.detail, e.cause} }

type privateRoundBuffer struct {
	chunks      [][]byte
	memoryBytes int
	totalBytes  int64
	chunkCount  int
	maxChunk    int
	file        *os.File
	writer      *bufio.Writer
	sealed      bool
	// Tests use a small threshold and an isolated temporary directory.
	memoryLimit int
	tempDir     string
}

func newPrivateRoundBuffer() *privateRoundBuffer {
	return &privateRoundBuffer{memoryLimit: privateRoundMemoryLimit}
}

func (b *privateRoundBuffer) append(payload []byte) error {
	if b.sealed {
		return errors.New("private round buffer already sealed")
	}
	if b.file == nil && len(payload)+privateRoundChunkOverhead <= b.memoryLimit-b.memoryBytes {
		b.chunks = append(b.chunks, bytes.Clone(payload))
		b.memoryBytes += len(payload) + privateRoundChunkOverhead
	} else {
		if b.file == nil {
			file, err := os.CreateTemp(b.tempDir, "cpa-private-round-*")
			if err != nil {
				return err
			}
			// CreateTemp uses mode 0600. Never expose the name or payload in logs.
			b.file = file
			b.writer = bufio.NewWriterSize(file, 64*1024)
			for _, chunk := range b.chunks {
				if err := b.writeChunk(chunk); err != nil {
					return err
				}
			}
			b.chunks = nil
			b.memoryBytes = 0
		}
		if err := b.writeChunk(payload); err != nil {
			return err
		}
	}
	b.totalBytes += int64(len(payload))
	b.chunkCount++
	if len(payload) > b.maxChunk {
		b.maxChunk = len(payload)
	}
	return nil
}

func (b *privateRoundBuffer) writeChunk(payload []byte) error {
	var length [8]byte
	binary.LittleEndian.PutUint64(length[:], uint64(len(payload)))
	if _, err := b.writer.Write(length[:]); err != nil {
		return err
	}
	_, err := b.writer.Write(payload)
	return err
}

// Flush all staged bytes before the caller can commit any output. Upstream
// completion and admission release are still checked by the collector.
func (b *privateRoundBuffer) seal() error {
	if b.file != nil {
		if err := b.writer.Flush(); err != nil {
			return err
		}
		b.writer = nil
		if _, err := b.file.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	b.sealed = true
	return nil
}

// Replay is one-way: a storage/read/send failure after delivery must never
// return to provider selection. Preserve every original byte and chunk boundary.
func (b *privateRoundBuffer) replay(send func(ce.StreamChunk) bool) error {
	if !b.sealed {
		return errors.New("private round buffer is not sealed")
	}
	if b.file == nil {
		for _, payload := range b.chunks {
			if !send(ce.StreamChunk{Payload: payload}) {
				return context.Canceled
			}
		}
		return nil
	}
	reader := bufio.NewReaderSize(b.file, 64*1024)
	for i := 0; i < b.chunkCount; i++ {
		var length [8]byte
		if _, err := io.ReadFull(reader, length[:]); err != nil {
			return err
		}
		size := binary.LittleEndian.Uint64(length[:])
		if size > uint64(b.maxChunk) {
			return errors.New("invalid private round frame length")
		}
		payload := make([]byte, int(size))
		if _, err := io.ReadFull(reader, payload); err != nil {
			return err
		}
		if !send(ce.StreamChunk{Payload: payload}) {
			return context.Canceled
		}
	}
	return nil
}

// Only this request's newly created staging file is removed. It is not history
// storage and is never reused by another attempt or retained after cancellation.
func (b *privateRoundBuffer) close() error {
	b.chunks = nil
	b.memoryBytes = 0
	if b.file == nil {
		return nil
	}
	file := b.file
	b.file, b.writer = nil, nil
	errClose := file.Close()
	errRemove := os.Remove(file.Name())
	if errors.Is(errRemove, os.ErrNotExist) {
		errRemove = nil
	}
	return errors.Join(errClose, errRemove)
}

func privateRoundStorageError() error {
	return errPrivateRoundStorage
}

func closePrivateRound(ctx context.Context, buffer *privateRoundBuffer) {
	if err := buffer.close(); err != nil {
		// Avoid a temporary path or response contents in durable diagnostics.
		logEntryWithRequestID(ctx).WithField("event", "private_round_storage_cleanup_failed").
			Warn("private_round_storage_cleanup_failed")
	}
}

func logPrivateRoundStorageFailure(ctx context.Context, operation string, err error) {
	kind := "io_failure"
	switch {
	case errors.Is(err, syscall.ENOSPC):
		kind = "disk_full"
	case errors.Is(err, os.ErrPermission):
		kind = "permission"
	case errors.Is(err, os.ErrNotExist):
		kind = "missing_path"
	case errors.Is(err, os.ErrClosed):
		kind = "closed_file"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		kind = "truncated"
	}
	logEntryWithRequestID(ctx).WithField("event", "private_round_storage_failure").
		WithField("operation", operation).WithField("storage_error_kind", kind).
		Warn("private_round_storage_failure")
}
