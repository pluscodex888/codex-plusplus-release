package errorregression

import (
	"bytes"
	"encoding/json"
	"strings"
)

const maxInspectionRecordBytes = 256 << 10

// Payload archival happens before inspection. A bounded classifier may lack a
// view of one large record while the original bytes remain completely sealed.
func (r *Recorder) inspectionLimit(stage, format string) {
	r.write("stream_inspection_limited", map[string]any{
		"stream_stage": stage, "format": format, "limit_bytes": maxInspectionRecordBytes,
		"inspection_complete": false, "payload_capture_unchanged": true,
	})
}

func (r *Recorder) inspectChunk(stage string, p *streamParser, data []byte) {
	if len(data) == 0 || p.skipJSON {
		return
	}
	if p.mode == "" {
		start := bytes.TrimSpace(data)
		if len(start) == 0 {
			return
		}
		p.mode = "sse"
		if start[0] == '{' || start[0] == '[' {
			p.mode = "json"
		}
	}
	if p.mode == "json" {
		if len(p.pending)+len(data) > maxInspectionRecordBytes {
			p.pending = nil
			p.skipJSON = true
			r.inspectionLimit(stage, "json")
			return
		}
		p.pending = append(p.pending, data...)
		if json.Valid(p.pending) {
			r.inspect(stage, string(p.pending), "")
			p.pending = nil
		}
		return
	}
	// Bound an individual SSE line, not the HTTP reader's arbitrary chunk.
	// Once an oversized line ends, resume inspection at the next line so an
	// image/tool result cannot hide a later failure in this same read.
	for len(data) > 0 {
		end := bytes.IndexByte(data, '\n')
		part := data
		if end >= 0 {
			part, data = data[:end], data[end+1:]
		} else {
			data = nil
		}
		if p.skipLine {
			p.skipLine = end < 0
			continue
		}
		if len(p.pending)+len(part) > maxInspectionRecordBytes {
			p.pending = nil
			p.skipLine = end < 0
			r.inspectionLimit(stage, "sse")
			if p.event == "error" || p.event == "response.failed" || p.event == "response.incomplete" {
				// The known terminal event remains a failure even when its
				// detailed object is too large for bounded classification.
				r.failure(stage, p.status, p.event)
			}
			continue
		}
		p.pending = append(p.pending, part...)
		if end >= 0 {
			r.inspectSSELine(stage, p, string(p.pending))
			p.pending = nil
		}
	}
}

func (r *Recorder) inspectSSELine(stage string, p *streamParser, raw string) {
	line := strings.TrimSpace(raw)
	if line == "" {
		p.event = ""
	} else if strings.HasPrefix(line, "event:") {
		p.event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
	} else if strings.HasPrefix(line, "data:") {
		r.inspect(stage, strings.TrimSpace(strings.TrimPrefix(line, "data:")), p.event)
	}
}

func (r *Recorder) finishInspection(stage string, p *streamParser) {
	if len(p.pending) == 0 {
		return
	}
	if p.mode == "sse" {
		r.inspectSSELine(stage, p, string(p.pending))
	} else {
		r.inspect(stage, string(p.pending), p.event)
	}
	p.pending = nil
}
