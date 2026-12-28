package poolrouting

import (
	"bytes"
	"encoding/json"
)

// upstreamCorrectionSSE reconstructs framing only for the two recorder formats
// we can identify without guessing: a complete framed stream, or alternating
// event/data Scanner lines. It does not classify output or authorize a refund.
// The archived chunks remain unchanged and remain the evidence hash input.
func (s *ArchivedReceiptSource) upstreamCorrectionSSE() ([]byte, error) {
	if s == nil {
		return nil, errReceiptArchiveSource
	}
	return correctionArchiveSSE(s.upstreamChunks)
}

func correctionArchiveSSE(chunks [][]byte) ([]byte, error) {
	if len(chunks) == 0 || len(chunks) > 1024 {
		return nil, errReceiptArchiveSource
	}
	size, framed := 0, false
	for _, chunk := range chunks {
		size += len(chunk)
		if len(chunk) == 0 || size > 1<<20 {
			return nil, errReceiptArchiveSource
		}
		framed = framed || bytes.ContainsAny(chunk, "\r\n")
	}
	var lines [][]byte
	if framed {
		stream := bytes.Join(chunks, nil)
		stream = bytes.ReplaceAll(stream, []byte("\r\n"), []byte("\n"))
		if bytes.ContainsRune(stream, '\r') || !bytes.HasSuffix(stream, []byte("\n\n")) {
			return nil, errReceiptArchiveSource
		}
		lines = bytes.Split(stream, []byte{'\n'})
	} else {
		// Scanner removes line endings. Each captured boundary is significant;
		// concatenating raw fragments first would erase event/data boundaries.
		lines = chunks
	}
	var output, name, data []byte
	flush := func() bool {
		if len(name) == 0 || len(data) == 0 {
			return false
		}
		var event struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &event) != nil || event.Type != string(name) {
			return false
		}
		output = append(output, "event: "...)
		output = append(output, name...)
		output = append(output, '\n')
		output = append(output, "data: "...)
		output = append(output, data...)
		output = append(output, '\n', '\n')
		name, data = nil, nil
		return true
	}
	for _, line := range lines {
		switch {
		case len(line) == 0:
			if len(name)+len(data) != 0 && !flush() {
				return nil, errReceiptArchiveSource
			}
		case bytes.HasPrefix(line, []byte("event:")):
			if len(name)+len(data) != 0 {
				return nil, errReceiptArchiveSource
			}
			name = bytes.TrimSpace(line[len("event:"):])
			if len(name) == 0 || len(name) > 128 || bytes.ContainsAny(name, " \t\r\n") {
				return nil, errReceiptArchiveSource
			}
		case bytes.HasPrefix(line, []byte("data:")):
			if len(name) == 0 || len(data) != 0 {
				return nil, errReceiptArchiveSource
			}
			data = bytes.TrimSpace(line[len("data:"):])
			if !framed && !flush() {
				return nil, errReceiptArchiveSource
			}
		default:
			return nil, errReceiptArchiveSource
		}
	}
	if len(output) == 0 || len(name)+len(data) != 0 {
		return nil, errReceiptArchiveSource
	}
	return output, nil
}
