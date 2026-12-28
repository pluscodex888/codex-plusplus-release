package helps

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"strings"
)

// ReadSSEFrames preserves the original event/id/retry/data fields and line
// endings. It never dispatches an unterminated frame as a complete event.
func ReadSSEFrames(reader io.Reader, visit func([]byte) bool) error {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(nil, 50<<20)
	skipLF := false
	scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if skipLF && len(data) > 0 {
			skipLF = false
			if data[0] == '\n' {
				return 1, nil, nil
			}
		}
		if index := bytes.IndexAny(data, "\r\n"); index >= 0 {
			end := index + 1
			if data[index] == '\r' {
				if end < len(data) && data[end] == '\n' {
					end++
				} else if end == len(data) {
					// CR is itself a complete line ending. Do not wait for a
					// possible LF after an already complete terminal event.
					skipLF = true
				}
			}
			return end, data[:end], nil
		}
		if atEOF && len(data) > 0 {
			return len(data), data, nil
		}
		return 0, nil, nil
	})
	var frame bytes.Buffer
	for scanner.Scan() {
		line := scanner.Bytes()
		frame.Write(line)
		if frame.Len() > 50<<20 {
			return fmt.Errorf("upstream SSE frame exceeds limit")
		}
		if len(bytes.TrimRight(line, "\r\n")) == 0 {
			if !visit(bytes.Clone(frame.Bytes())) {
				return nil
			}
			frame.Reset()
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if frame.Len() > 0 {
		return io.ErrUnexpectedEOF
	}
	return nil
}

// SSEFrameData is for classification only; callers retain the original frame.
func SSEFrameData(frame []byte) ([]byte, string) {
	var data []string
	event := ""
	for _, line := range strings.Split(strings.ReplaceAll(strings.ReplaceAll(string(frame), "\r\n", "\n"), "\r", "\n"), "\n") {
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimPrefix(line[5:], " "))
		} else if strings.HasPrefix(line, "event:") {
			event = strings.TrimSpace(line[6:])
		}
	}
	return []byte(strings.Join(data, "\n")), event
}
