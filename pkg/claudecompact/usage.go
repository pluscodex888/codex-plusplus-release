package claudecompact

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

var ErrInvalidUsage = errors.New("claude_compaction_usage_invalid")

type TokenUsage struct {
	InputTokens              int64
	OutputTokens             int64
	CacheReadInputTokens     int64
	CacheCreationInputTokens int64
	CacheCreation5mTokens    int64
	CacheCreation1hTokens    int64
}

type Iteration struct {
	Type string
	TokenUsage
}

type Usage struct {
	TokenUsage
	TotalTokens    int64
	FromIterations bool
	Iterations     []Iteration
}

// ParseUsage accepts the usage object (not the full response). When iterations
// is present, its entries are authoritative; top-level tokens must not be added
// again. Cache creation duration counters are a breakdown, not extra tokens.
// Missing usage is an error, never a fabricated zero-cost call.
func ParseUsage(raw []byte) (Usage, error) {
	if len(raw) > MaxResponseBytes || !utf8.Valid(raw) {
		return Usage{}, ErrInvalidUsage
	}
	var fields map[string]json.RawMessage
	if err := common.DecodeJsonStrict(raw, &fields); err != nil || fields == nil {
		return Usage{}, ErrInvalidUsage
	}
	top, err := parseTokenUsage(fields)
	if err != nil {
		return Usage{}, err
	}
	usage := Usage{TokenUsage: top}
	if rawIterations, exists := fields["iterations"]; exists {
		var entries []map[string]json.RawMessage
		if common.Unmarshal(rawIterations, &entries) != nil || entries == nil || len(entries) > 256 {
			return Usage{}, ErrInvalidUsage
		}
		usage = Usage{FromIterations: true, Iterations: make([]Iteration, 0, len(entries))}
		for _, entry := range entries {
			var kind string
			if entry == nil || common.Unmarshal(entry["type"], &kind) != nil || strings.TrimSpace(kind) == "" {
				return Usage{}, ErrInvalidUsage
			}
			tokens, err := parseTokenUsage(entry)
			if err != nil {
				return Usage{}, err
			}
			if err := addTokenUsage(&usage.TokenUsage, tokens); err != nil {
				return Usage{}, err
			}
			usage.Iterations = append(usage.Iterations, Iteration{Type: kind, TokenUsage: tokens})
		}
	}
	for _, value := range []int64{usage.InputTokens, usage.OutputTokens, usage.CacheReadInputTokens, usage.CacheCreationInputTokens} {
		if value > math.MaxInt64-usage.TotalTokens {
			return Usage{}, ErrInvalidUsage
		}
		usage.TotalTokens += value
	}
	return usage, nil
}

func parseTokenUsage(fields map[string]json.RawMessage) (TokenUsage, error) {
	var usage TokenUsage
	for _, field := range []struct {
		name     string
		to       *int64
		required bool
	}{
		{"input_tokens", &usage.InputTokens, true},
		{"output_tokens", &usage.OutputTokens, true},
		{"cache_read_input_tokens", &usage.CacheReadInputTokens, false},
		{"cache_creation_input_tokens", &usage.CacheCreationInputTokens, false},
	} {
		raw, exists := fields[field.name]
		if !exists && !field.required {
			continue
		}
		var value *int64
		if common.Unmarshal(raw, &value) != nil || value == nil || *value < 0 {
			return TokenUsage{}, ErrInvalidUsage
		}
		*field.to = *value
	}
	if raw, exists := fields["cache_creation"]; exists {
		var duration map[string]json.RawMessage
		if common.Unmarshal(raw, &duration) != nil || duration == nil {
			return TokenUsage{}, ErrInvalidUsage
		}
		for _, field := range []struct {
			name string
			to   *int64
		}{{"ephemeral_5m_input_tokens", &usage.CacheCreation5mTokens}, {"ephemeral_1h_input_tokens", &usage.CacheCreation1hTokens}} {
			if raw, exists := duration[field.name]; exists {
				var value *int64
				if common.Unmarshal(raw, &value) != nil || value == nil || *value < 0 {
					return TokenUsage{}, ErrInvalidUsage
				}
				*field.to = *value
			}
		}
		if usage.CacheCreation5mTokens > usage.CacheCreationInputTokens ||
			usage.CacheCreation1hTokens > usage.CacheCreationInputTokens-usage.CacheCreation5mTokens {
			return TokenUsage{}, ErrInvalidUsage
		}
	}
	return usage, nil
}

func addTokenUsage(total *TokenUsage, addition TokenUsage) error {
	for _, field := range []struct {
		to    *int64
		value int64
	}{
		{&total.InputTokens, addition.InputTokens},
		{&total.OutputTokens, addition.OutputTokens},
		{&total.CacheReadInputTokens, addition.CacheReadInputTokens},
		{&total.CacheCreationInputTokens, addition.CacheCreationInputTokens},
		{&total.CacheCreation5mTokens, addition.CacheCreation5mTokens},
		{&total.CacheCreation1hTokens, addition.CacheCreation1hTokens},
	} {
		if field.value > math.MaxInt64-*field.to {
			return ErrInvalidUsage
		}
		*field.to += field.value
	}
	return nil
}
