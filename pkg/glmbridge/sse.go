package glmbridge

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"strings"
)

// Frame preserves the SSE envelope independently of the JSON data it carries.
type Frame struct {
	Lines []string
	Data  []byte
	Event string
	raw   []byte
}

type FrameReader struct {
	reader    *bufio.Reader
	skipLF    bool
	firstLine bool
	failure   error
}

func NewFrameReader(reader io.Reader) *FrameReader {
	return &FrameReader{reader: bufio.NewReaderSize(reader, 32*1024), firstLine: true}
}

func (r *FrameReader) Next() (frame *Frame, err error) {
	if r.failure != nil {
		return nil, r.failure
	}
	defer func() {
		if err != nil {
			r.failure = err
		}
	}()
	f := &Frame{}
	var data []string
	size := 0
	for {
		line, readErr := r.readLine(&size, &f.raw)
		if readErr != nil {
			if readErr == io.EOF && (len(f.Lines) != 0 || len(line) != 0) {
				return nil, io.ErrUnexpectedEOF // Unterminated frames are not dispatched.
			}
			return nil, readErr
		}
		value := string(line)
		if r.firstLine {
			value = strings.TrimPrefix(value, "\ufeff")
			r.firstLine = false
		}
		if value == "" {
			if len(f.Lines) == 0 {
				size = 0
				f.raw = nil
				continue
			}
			if data != nil {
				f.Data = []byte(strings.Join(data, "\n"))
			}
			return f, nil
		}
		f.Lines = append(f.Lines, value)
		field, rest, _ := strings.Cut(value, ":")
		rest = strings.TrimPrefix(rest, " ")
		switch field {
		case "data":
			data = append(data, rest)
		case "event":
			f.Event = rest
		}
	}
}

// SSE lines end with LF, CRLF or CR. Defer consuming the optional LF after CR
// until the next read, so a complete CR-terminated frame does not wait for more
// network bytes merely to decide whether the sender uses CRLF.
func (r *FrameReader) readLine(size *int, raw *[]byte) ([]byte, error) {
	var line []byte
	for {
		value, err := r.reader.ReadByte()
		if err != nil {
			return line, err
		}
		if r.skipLF {
			r.skipLF = false
			if value == '\n' {
				if len(*raw) != 0 {
					*raw = append(*raw, value)
				}
				continue
			}
		}
		*size = *size + 1
		if *size > maxPendingToolBytes {
			return nil, fmt.Errorf("SSE frame exceeds size limit")
		}
		*raw = append(*raw, value)
		switch value {
		case '\r':
			r.skipLF = true
			if r.reader.Buffered() > 0 {
				if next, _ := r.reader.Peek(1); next[0] == '\n' {
					_, _ = r.reader.ReadByte()
					*raw = append(*raw, '\n')
					r.skipLF = false
				}
			}
			return line, nil
		case '\n':
			return line, nil
		default:
			line = append(line, value)
		}
	}
}

// Encode replaces only event/data, retaining comments, IDs, retry and extensions.
func (f *Frame) Encode(data []byte, event string) []byte {
	if f.raw != nil && (data == nil) == (f.Data == nil) && bytes.Equal(data, f.Data) && event == f.Event {
		return bytes.Clone(f.raw)
	}
	var out bytes.Buffer
	for _, line := range f.Lines {
		field, _, _ := strings.Cut(line, ":")
		if field != "data" && field != "event" {
			out.WriteString(line)
			out.WriteByte('\n')
		}
	}
	if event != "" {
		fmt.Fprintf(&out, "event: %s\n", event)
	}
	if data != nil {
		for _, line := range bytes.Split(data, []byte("\n")) {
			out.WriteString("data: ")
			out.Write(line)
			out.WriteByte('\n')
		}
	}
	out.WriteByte('\n')
	return out.Bytes()
}
