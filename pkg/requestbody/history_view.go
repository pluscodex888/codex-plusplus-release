package requestbody

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
)

var ErrHistoryView = errors.New("bounded history view unavailable")

const historyViewBytes = 2 << 20
const historyValueBytes = 64 << 10

type historyValue struct {
	marker      []byte
	start, size int64
	metadata    [32]byte
}

// HistoryView is a private, bounded working view. Large tool output values are
// represented by unguessable local references. JSON must never be dispatched,
// logged, signed, persisted, or used as source provenance. Expand validates that
// every reference survived unchanged and streams the original values back in.
type HistoryView struct {
	JSON   []byte
	open   Open
	values []historyValue
}

type historySink struct {
	data    []byte
	limit   int
	discard bool
}

func (w *historySink) put(b byte) error {
	if len(w.data) == w.limit {
		if w.discard {
			return nil
		}
		return ErrHistoryView
	}
	w.data = append(w.data, b)
	return nil
}

type historyScanner struct {
	r          *bufio.Reader
	ctx        context.Context
	pos, limit int64
	keyBytes   int
	nonce      string
	values     []historyValue
}

func (s *historyScanner) take(w *historySink) (byte, error) {
	if s.pos >= s.limit {
		return 0, ErrHistoryView
	}
	if s.pos&4095 == 0 {
		if err := s.ctx.Err(); err != nil {
			return 0, err
		}
	}
	b, e := s.r.ReadByte()
	if e != nil {
		return 0, e
	}
	s.pos++
	if e = w.put(b); e != nil {
		return 0, e
	}
	return b, nil
}
func (s *historyScanner) peek() (byte, error) {
	b, e := s.r.Peek(1)
	if e != nil {
		return 0, e
	}
	return b[0], nil
}
func (s *historyScanner) space(w *historySink) error {
	for {
		b, e := s.peek()
		if e != nil {
			return e
		}
		if b != ' ' && b != '\r' && b != '\n' && b != '\t' {
			return nil
		}
		if _, e = s.take(w); e != nil {
			return e
		}
	}
}
func (s *historyScanner) quoted(w *historySink, key bool) (string, error) {
	var raw []byte
	read := func() (byte, error) {
		b, e := s.take(w)
		if key {
			if len(raw) >= 4096 {
				return 0, ErrHistoryView
			}
			raw = append(raw, b)
		}
		return b, e
	}
	b, e := read()
	if e != nil || b != '"' {
		return "", ErrHistoryView
	}
	for {
		b, e = read()
		if e != nil {
			return "", e
		}
		if b == '"' {
			break
		}
		if b < 0x20 {
			return "", ErrHistoryView
		}
		if b != '\\' {
			continue
		}
		b, e = read()
		if e != nil {
			return "", e
		}
		if b == 'u' {
			for i := 0; i < 4; i++ {
				b, e = read()
				if e != nil {
					return "", e
				}
				if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F') {
					return "", ErrHistoryView
				}
			}
		} else if !bytes.ContainsRune([]byte(`"\/bfnrt`), rune(b)) {
			return "", ErrHistoryView
		}
	}
	if !key {
		return "", nil
	}
	// This low-level package cannot import common (which owns BodyStorage and
	// imports requestbody). Only bounded object keys use the standard decoder.
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return "", ErrHistoryView
	}
	s.keyBytes += len(text)
	if s.keyBytes > historyViewBytes {
		return "", ErrHistoryView
	}
	return text, nil
}

// location: 0 root object, 1 input array, 2 input item, -1 other data.
func (s *historyScanner) value(w *historySink, depth, location int) error {
	if depth > 128 {
		return ErrHistoryView
	}
	if e := s.space(w); e != nil {
		return e
	}
	b, e := s.peek()
	if e != nil {
		return e
	}
	switch b {
	case '{':
		if _, e = s.take(w); e != nil {
			return e
		}
		keys := map[string]bool{}
		if e = s.space(w); e != nil {
			return e
		}
		b, _ = s.peek()
		if b == '}' {
			_, e = s.take(w)
			return e
		}
		for {
			key, e := s.quoted(w, true)
			if e != nil || keys[key] {
				return ErrHistoryView
			}
			keys[key] = true
			if e = s.space(w); e != nil {
				return e
			}
			b, e = s.take(w)
			if e != nil || b != ':' {
				return ErrHistoryView
			}
			child := -1
			if location == 0 && key == "input" {
				child = 1
			}
			if location == 2 && key == "output" {
				start := s.pos
				part := &historySink{limit: historyValueBytes, discard: true}
				if e = s.value(part, depth+1, -1); e != nil {
					return e
				}
				if s.pos-start > historyValueBytes {
					if len(s.values) >= 256 {
						return ErrHistoryView
					}
					marker := []byte(fmt.Sprintf(`"__local_history_output_%s_%d"`, s.nonce, len(s.values)))
					for _, c := range marker {
						if e = w.put(c); e != nil {
							return e
						}
					}
					s.values = append(s.values, historyValue{marker: marker, start: start, size: s.pos - start})
				} else {
					for _, c := range part.data {
						if e = w.put(c); e != nil {
							return e
						}
					}
				}
			} else if e = s.value(w, depth+1, child); e != nil {
				return e
			}
			if e = s.space(w); e != nil {
				return e
			}
			b, e = s.take(w)
			if e != nil {
				return e
			}
			if b == '}' {
				return nil
			}
			if b != ',' {
				return ErrHistoryView
			}
			if e = s.space(w); e != nil {
				return e
			}
		}
	case '[':
		if _, e = s.take(w); e != nil {
			return e
		}
		if e = s.space(w); e != nil {
			return e
		}
		b, _ = s.peek()
		if b == ']' {
			_, e = s.take(w)
			return e
		}
		count := 0
		for {
			count++
			if location == 1 && count > 32768 {
				return ErrHistoryView
			}
			child := -1
			if location == 1 {
				child = 2
			}
			if e = s.value(w, depth+1, child); e != nil {
				return e
			}
			if e = s.space(w); e != nil {
				return e
			}
			b, e = s.take(w)
			if e != nil {
				return e
			}
			if b == ']' {
				return nil
			}
			if b != ',' {
				return ErrHistoryView
			}
		}
	case '"':
		_, e = s.quoted(w, false)
		return e
	default:
		var token []byte
		for {
			b, e = s.peek()
			if e == io.EOF {
				break
			}
			if e != nil {
				return e
			}
			if b == ',' || b == '}' || b == ']' || b == ' ' || b == '\t' || b == '\n' || b == '\r' {
				break
			}
			if len(token) >= 128 {
				return ErrHistoryView
			}
			b, e = s.take(w)
			if e != nil {
				return e
			}
			token = append(token, b)
		}
		if len(token) == 0 || !json.Valid(token) {
			return ErrHistoryView
		}
		return nil
	}
}

// ReadHistoryView scans an independent immutable body cursor. Payload strings
// are validated a byte at a time, never decoded or accumulated beyond 64 KiB.
// All non-detached JSON and object keys share a two-MiB working budget.
func ReadHistoryView(ctx context.Context, open Open, size int64) (*HistoryView, error) {
	if open == nil || size <= 0 || size > 128<<20 {
		return nil, ErrHistoryView
	}
	r, e := open()
	if e != nil {
		return nil, e
	}
	defer r.Close()
	var nonce [16]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		return nil, e
	}
	s := &historyScanner{r: bufio.NewReaderSize(r, 32<<10), ctx: ctx, limit: size, nonce: hex.EncodeToString(nonce[:])}
	w := &historySink{limit: historyViewBytes}
	if e = s.value(w, 0, 0); e != nil {
		return nil, e
	}
	for s.pos < size {
		b, e := s.take(w)
		if e != nil {
			return nil, e
		}
		if b != ' ' && b != '\t' && b != '\r' && b != '\n' {
			return nil, ErrHistoryView
		}
	}
	if _, e = s.r.ReadByte(); e != io.EOF {
		return nil, ErrHistoryView
	}
	if len(s.values) == 0 {
		return nil, ErrHistoryView
	}
	v := &HistoryView{JSON: w.data, open: open, values: s.values}
	metadata, e := v.referenceMetadata(w.data)
	if e != nil {
		return nil, e
	}
	for i := range v.values {
		v.values[i].metadata = metadata[i]
	}
	return v, nil
}

func (v *HistoryView) referenceMetadata(raw []byte) ([][32]byte, error) {
	if len(raw) > historyViewBytes {
		return nil, ErrHistoryView
	}
	var body struct {
		Input []map[string]json.RawMessage `json:"input"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return nil, ErrHistoryView
	}
	positions := map[string]int{}
	for i, r := range v.values {
		positions[string(r.marker)] = i
	}
	seen := make([]bool, len(v.values))
	metadata := make([][32]byte, len(v.values))
	for _, item := range body.Input {
		i, ok := positions[string(item["output"])]
		if !ok {
			continue
		}
		if seen[i] {
			return nil, ErrHistoryView
		}
		seen[i] = true
		var kind, id string
		if json.Unmarshal(item["type"], &kind) != nil || json.Unmarshal(item["call_id"], &id) != nil || id == "" || (kind != "function_call_output" && kind != "custom_tool_call_output") {
			return nil, ErrHistoryView
		}
		if _, ok = item["encrypted_content"]; ok {
			return nil, ErrHistoryView
		}
		if _, ok = item["encrypted_reasoning"]; ok {
			return nil, ErrHistoryView
		}
		delete(item, "output")
		canonical, e := json.Marshal(item)
		if e != nil {
			return nil, e
		}
		// Object key order/spacing can change in the existing canonical history
		// reader. Compare all metadata recursively without rounding numbers.
		decoder := json.NewDecoder(bytes.NewReader(canonical))
		decoder.UseNumber()
		var fields any
		if e = decoder.Decode(&fields); e != nil {
			return nil, e
		}
		canonical, e = json.Marshal(fields)
		if e != nil {
			return nil, e
		}
		metadata[i] = sha256.Sum256(canonical)
	}
	for _, found := range seen {
		if !found {
			return nil, ErrHistoryView
		}
	}
	return metadata, nil
}

type historyPiece struct {
	bytes       []byte
	start, size int64
}

// Expand checks every tool reference and its surrounding item, then returns a
// replayable reader over exact original output values. It opens no upstream
// connection and grants no permission to execute or replay tools.
func (v *HistoryView) Expand(raw []byte) (io.ReadCloser, int64, error) {
	metadata, e := v.referenceMetadata(raw)
	if e != nil {
		return nil, 0, e
	}
	type replacement struct{ at, index int }
	var replacements []replacement
	for i, r := range v.values {
		if metadata[i] != r.metadata || bytes.Count(raw, r.marker) != 1 {
			return nil, 0, ErrHistoryView
		}
		replacements = append(replacements, replacement{bytes.Index(raw, r.marker), i})
	}
	sort.Slice(replacements, func(i, j int) bool { return replacements[i].at < replacements[j].at })
	var pieces []historyPiece
	cursor := 0
	var sourceEnd int64
	size := int64(len(raw))
	for _, p := range replacements {
		r := v.values[p.index]
		if r.start < sourceEnd {
			return nil, 0, ErrHistoryView
		}
		pieces = append(pieces, historyPiece{bytes: raw[cursor:p.at]}, historyPiece{start: r.start, size: r.size})
		cursor = p.at + len(r.marker)
		sourceEnd = r.start + r.size
		size += r.size - int64(len(r.marker))
	}
	pieces = append(pieces, historyPiece{bytes: raw[cursor:]})
	if size > 128<<20 {
		return nil, 0, ErrHistoryView
	}
	open := func() (io.ReadCloser, error) { return &historyExpanded{open: v.open, pieces: pieces}, nil }
	return &historyReplay{open: open}, size, nil
}

type historyExpanded struct {
	open   Open
	pieces []historyPiece
	base   io.ReadCloser
	active io.Reader
	offset int64
	closed bool
}

func (r *historyExpanded) Read(p []byte) (int, error) {
	if r.closed {
		return 0, io.EOF
	}
	for {
		if r.active != nil {
			n, e := r.active.Read(p)
			if e == io.EOF {
				r.active = nil
				if n > 0 {
					return n, nil
				}
			} else {
				return n, e
			}
		}
		if len(r.pieces) == 0 {
			_ = r.Close()
			return 0, io.EOF
		}
		piece := r.pieces[0]
		r.pieces = r.pieces[1:]
		if piece.bytes != nil {
			r.active = bytes.NewReader(piece.bytes)
			continue
		}
		if r.base == nil {
			var e error
			r.base, e = r.open()
			if e != nil {
				return 0, e
			}
		}
		if _, e := io.CopyN(io.Discard, r.base, piece.start-r.offset); e != nil {
			_ = r.Close()
			return 0, e
		}
		r.active = &historyExactReader{reader: r.base, remaining: piece.size}
		r.offset = piece.start + piece.size
	}
}
func (r *historyExpanded) Close() error {
	r.closed = true
	if r.base != nil {
		return r.base.Close()
	}
	return nil
}

type historyExactReader struct {
	reader    io.Reader
	remaining int64
}

func (r *historyExactReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, e := r.reader.Read(p)
	r.remaining -= int64(n)
	if e == io.EOF && r.remaining > 0 {
		e = io.ErrUnexpectedEOF
	}
	return n, e
}

type historyReplay struct {
	open   Open
	reader io.ReadCloser
	closed bool
}

func (r *historyReplay) Read(p []byte) (int, error) {
	if r.closed {
		return 0, io.EOF
	}
	if r.reader == nil {
		var e error
		r.reader, e = r.open()
		if e != nil {
			return 0, e
		}
	}
	return r.reader.Read(p)
}
func (r *historyReplay) Close() error {
	r.closed = true
	if r.reader != nil {
		return r.reader.Close()
	}
	return nil
}
func (r *historyReplay) BodyFactory() (Open, error) { return r.open, nil }
