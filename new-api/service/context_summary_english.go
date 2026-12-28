package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	"github.com/tidwall/sjson"
)

// NormalizePrivateCommonSummaryCandidate handles the private writer's model
// result, never a stored Body or client packet. Besides presentation, it may
// discard a nonempty omitted_details array made entirely of explanation
// strings. These notes carry no source authority and never authorize deleting
// history. No source_refs are invented, and the other fields stay byte-exact.
// The repaired object must pass the unchanged strict schema/source validator;
// the writer still enforces English, protected history and actual reduction.
func NormalizePrivateCommonSummaryCandidate(raw []byte, refs []string) []byte {
	candidate := NormalizeCommonSummaryPresentation(raw)
	if len(candidate) > contextsummary.DefaultMaxBytes || !utf8.Valid(candidate) {
		return candidate
	}
	if _, err := contextsummary.ParseV2(candidate, refs, contextsummary.DefaultMaxBytes); err == nil {
		return candidate
	}
	// A model can emit stray Unicode between JSON tokens (not inside a quoted
	// value). Preserve every string byte and accept this bounded lexical repair
	// only when the complete result passes the existing schema/source validator.
	// This does not repair truncated JSON, invent punctuation or remove fields.
	if repaired := repairPrivateSummaryTokenNoise(candidate, refs); repaired != nil {
		return repaired
	}
	var fields map[string]json.RawMessage
	if common.DecodeJsonStrict(candidate, &fields) != nil {
		return candidate
	}
	var notes []json.RawMessage
	if common.Unmarshal(fields["omitted_details"], &notes) != nil || len(notes) == 0 {
		return candidate
	}
	for _, note := range notes {
		// Decoding []string alone would also accept JSON null elements.
		if common.GetJsonType(note) != "string" {
			return candidate
		}
	}
	normalized, err := sjson.SetRawBytes(candidate, "omitted_details", []byte("[]"))
	if err != nil {
		return candidate
	}
	if _, err := contextsummary.ParseV2(normalized, refs, contextsummary.DefaultMaxBytes); err != nil {
		return candidate
	}
	return normalized
}

func repairPrivateSummaryTokenNoise(raw []byte, refs []string) []byte {
	trimmed := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(trimmed, "{") || !strings.HasSuffix(trimmed, "}") {
		return nil
	}
	quoted, escaped, removed := false, false, 0
	out := make([]byte, 0, len(raw))
	for offset := 0; offset < len(raw); {
		r, size := utf8.DecodeRune(raw[offset:])
		if !quoted && r > 127 {
			removed++
			if removed > 8 {
				return nil
			}
			offset += size
			continue
		}
		out = append(out, raw[offset:offset+size]...)
		if quoted {
			if escaped {
				escaped = false
			} else if r == '\\' {
				escaped = true
			} else if r == '"' {
				quoted = false
			}
		} else if r == '"' {
			quoted = true
		}
		offset += size
	}
	if removed == 0 || quoted {
		return nil
	}
	if _, err := contextsummary.ParseV2(out, refs, contextsummary.DefaultMaxBytes); err != nil {
		return nil
	}
	return out
}

// NormalizeCommonSummaryPresentation is only for the private common writer's
// complete model result. Reuse the established JSON presentation extractor,
// but accept no prose outside the single whole-result fence. Inner JSON bytes
// are not rewritten; the caller still validates schema, source refs, language,
// protected history and reduction. Existing size limits and raw receipts stay.
func NormalizeCommonSummaryPresentation(raw []byte) []byte {
	if len(raw) > contextsummary.DefaultMaxBytes {
		return raw
	}
	trimmed := strings.Trim(string(raw), " \t\r\n")
	if !strings.HasPrefix(trimmed, "```") || !strings.HasSuffix(trimmed, "```") {
		return raw
	}
	value, err := extractTeamRoleReportJSON(trimmed)
	if err != nil {
		return raw
	}
	return value
}

// CompressEnglishContextSummary is optional local scoring after a valid model
// summary. It never performs another generative request, changes billing, or
// makes an unavailable worker interrupt an otherwise usable conversation.
func CompressEnglishContextSummary(ctx context.Context, body *contextsummary.Body) *contextsummary.Body {
	endpoint := strings.TrimSpace(os.Getenv("CONTEXT_COMPRESSION_ENDPOINT"))
	if endpoint == "" {
		return body
	}
	client := contextsummary.LinguaClient{Endpoint: endpoint, Token: os.Getenv("CONTEXT_COMPRESSION_TOKEN")}
	observed := &observedEnglishCompressor{inner: client}
	next, report := contextsummary.CompressEnglishBody(ctx, body, observed)
	recordCompressionHealth(report, observed.problemReason)
	common.SysLog(fmt.Sprintf("context_english_scoring state=%s candidates=%d scored=%d applied=%d retained=%d before_bytes=%d after_bytes=%d",
		report.State, report.Candidates, report.Scored, report.Compressed, report.Fallback, report.BytesBefore, report.BytesAfter))
	return next
}

// CompressEnglishSummaryJSON runs only before a newly generated result is
// persisted or delivered. Already committed bodies are never rescored, since
// changing them would invalidate lineage/output hashes and duplicate work.
func CompressEnglishSummaryJSON(ctx context.Context, raw []byte, refs []string) []byte {
	if ctx.Err() != nil || strings.TrimSpace(os.Getenv("CONTEXT_COMPRESSION_ENDPOINT")) == "" {
		return raw
	}
	body, err := contextsummary.ParseV2(raw, refs, contextsummary.DefaultMaxBytes)
	if err != nil {
		return raw
	}
	return compressEnglishSummaryJSON(ctx, raw, body, contextsummary.LinguaClient{Endpoint: strings.TrimSpace(os.Getenv("CONTEXT_COMPRESSION_ENDPOINT")), Token: os.Getenv("CONTEXT_COMPRESSION_TOKEN")})
}

func compressEnglishSummaryJSON(ctx context.Context, raw []byte, body *contextsummary.Body, client contextsummary.EnglishCompressor) []byte {
	// Body callers are not double-recorded. Only this JSON boundary knows if
	// serialization still shrinks the actual returned bytes.
	var recorder *compressionEvaluationRecorder
	var runID string
	if strings.EqualFold(body.Language, "en") || strings.HasPrefix(strings.ToLower(body.Language), "en-") {
		recorder, runID = sampledCompressionEvaluation()
	}
	observed := &observedEnglishCompressor{inner: client}
	start := time.Now()
	next, report := contextsummary.CompressEnglishBody(ctx, body, observed)
	final := raw
	if next != body {
		encoded, err := common.Marshal(next)
		if err == nil && len(encoded) < len(raw) {
			final = encoded
		}
	}
	if len(final) >= len(raw) && report.Compressed > 0 {
		// Adoption belongs to the returned JSON boundary. A shorter fact can
		// still serialize to a larger body, so retain those candidates without
		// claiming they were applied. Keep the actual scorer execution count.
		report.Fallback += report.Compressed
		report.Compressed = 0
		report.State = "unchanged"
	}
	recordCompressionHealth(report, observed.problemReason)
	if recorder != nil {
		recorder.record(runID, raw, final, report, observed, time.Since(start))
	}
	common.SysLog(fmt.Sprintf("context_english_scoring state=%s candidates=%d scored=%d applied=%d retained=%d before_bytes=%d after_bytes=%d",
		report.State, report.Candidates, report.Scored, report.Compressed, report.Fallback, len(raw), len(final)))
	return final
}
