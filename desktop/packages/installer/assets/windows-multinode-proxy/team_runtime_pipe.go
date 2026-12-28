package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"sync/atomic"
)

var errTeamRuntimePipe = errors.New("team_runtime_pipe_invalid")
var errTeamRuntimePipeBudget = errors.New("team_runtime_pipe_budget")
var errTeamRuntimePipeExit = errors.New("team_runtime_pipe_exit_unobserved")

// Internal transport limits, not a capture capability or a browser sandbox.
// The future authenticated environment must select its own bounded profile.
type teamRuntimePipeLimits struct {
	MessageBytes   int
	TotalBytes     int64
	Processes      uint32
	JobMemoryBytes uintptr
}

func (l teamRuntimePipeLimits) valid() bool {
	return l.MessageBytes > 0 && l.MessageBytes <= 96*1024*1024 && l.TotalBytes >= int64(l.MessageBytes)+1 && l.TotalBytes <= 512*1024*1024 &&
		l.Processes > 0 && l.Processes <= 64 && l.JobMemoryBytes >= 32*1024*1024 && l.JobMemoryBytes <= 2*1024*1024*1024
}

// Chromium's JSON pipe uses a NUL byte after each complete JSON message.
// A malformed/truncated/over-budget stream is terminal, never resynchronized.
type teamRuntimePipeCodec struct {
	r               *bufio.Reader
	w               io.Writer
	limits          teamRuntimePipeLimits
	readMu, writeMu sync.Mutex
	used            atomic.Int64
	failed          atomic.Bool
	stop            func()
}

func newTeamRuntimePipeCodec(r io.Reader, w io.Writer, limits teamRuntimePipeLimits, stop func()) (*teamRuntimePipeCodec, error) {
	if r == nil || w == nil || stop == nil || !limits.valid() {
		return nil, errTeamRuntimePipe
	}
	return &teamRuntimePipeCodec{r: bufio.NewReaderSize(r, 16*1024), w: w, limits: limits, stop: stop}, nil
}

func (p *teamRuntimePipeCodec) fail(err error) error {
	if p.failed.CompareAndSwap(false, true) {
		p.stop()
	}
	return err
}

func teamRuntimePipeJSON(raw []byte) bool {
	var object map[string]json.RawMessage
	return len(raw) > 0 && !bytes.ContainsRune(raw, 0) && teamFixedWriteUnicode(raw) && decodeTeamVerificationStrict(raw, &object) == nil && object != nil
}

func (p *teamRuntimePipeCodec) ReadMessage() ([]byte, error) {
	p.readMu.Lock()
	defer p.readMu.Unlock()
	if p.failed.Load() {
		return nil, errTeamRuntimePipe
	}
	var raw []byte
	for {
		part, err := p.r.ReadSlice(0)
		if p.used.Add(int64(len(part))) > p.limits.TotalBytes {
			return nil, p.fail(errTeamRuntimePipeBudget)
		}
		terminated := len(part) > 0 && part[len(part)-1] == 0
		if terminated {
			part = part[:len(part)-1]
		}
		if len(part) > p.limits.MessageBytes-len(raw) {
			return nil, p.fail(errTeamRuntimePipeBudget)
		}
		raw = append(raw, part...)
		if terminated {
			if err != nil || !teamRuntimePipeJSON(raw) {
				return nil, p.fail(errTeamRuntimePipe)
			}
			if p.failed.Load() {
				return nil, errTeamRuntimePipe
			}
			return raw, nil
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF && len(raw) != 0 {
			err = io.ErrUnexpectedEOF
		}
		if err == nil {
			err = errTeamRuntimePipe
		}
		return nil, p.fail(err)
	}
}

func (p *teamRuntimePipeCodec) WriteMessage(raw []byte) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.failed.Load() {
		return errTeamRuntimePipe
	}
	if len(raw) > p.limits.MessageBytes {
		return p.fail(errTeamRuntimePipeBudget)
	}
	if !teamRuntimePipeJSON(raw) {
		return p.fail(errTeamRuntimePipe)
	}
	if p.used.Add(int64(len(raw))+1) > p.limits.TotalBytes {
		return p.fail(errTeamRuntimePipeBudget)
	}
	for _, data := range [][]byte{raw, {0}} {
		for len(data) != 0 {
			n, err := p.w.Write(data)
			if err != nil {
				return p.fail(err)
			}
			if n < 1 || n > len(data) {
				return p.fail(io.ErrShortWrite)
			}
			data = data[n:]
		}
	}
	if p.failed.Load() {
		return errTeamRuntimePipe
	}
	return nil
}
