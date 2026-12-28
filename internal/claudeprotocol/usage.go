// Package claudeprotocol preserves Claude wire data shared by runtime and translators.
package claudeprotocol

import (
	"math"
	"strconv"

	"github.com/tidwall/gjson"
)

// Usage merges cumulative event snapshots, not deltas. When iterations are
// present they are the authoritative billable calls; top-level tokens describe
// only the final reply and must not be added a second time.
type Usage struct {
	InputTokens, OutputTokens, CacheCreationInputTokens, CacheReadInputTokens int64
	HasUsage                                                                  bool
	Iterations                                                                string
}

func (u *Usage) Merge(node gjson.Result) {
	if !node.Exists() {
		return
	}
	u.HasUsage = true
	if iterations := node.Get("iterations"); iterations.IsArray() {
		u.Iterations = iterations.Raw
		u.InputTokens, u.OutputTokens, u.CacheCreationInputTokens, u.CacheReadInputTokens = 0, 0, 0, 0
		for _, iteration := range iterations.Array() {
			u.InputTokens = AddTokens(u.InputTokens, tokenCount(iteration.Get("input_tokens")))
			u.OutputTokens = AddTokens(u.OutputTokens, tokenCount(iteration.Get("output_tokens")))
			u.CacheCreationInputTokens = AddTokens(u.CacheCreationInputTokens, tokenCount(iteration.Get("cache_creation_input_tokens")))
			u.CacheReadInputTokens = AddTokens(u.CacheReadInputTokens, tokenCount(iteration.Get("cache_read_input_tokens")))
		}
		return
	}
	if u.Iterations != "" {
		return
	}
	for _, field := range []struct {
		name   string
		target *int64
	}{
		{"input_tokens", &u.InputTokens}, {"output_tokens", &u.OutputTokens},
		{"cache_creation_input_tokens", &u.CacheCreationInputTokens}, {"cache_read_input_tokens", &u.CacheReadInputTokens},
	} {
		if value := node.Get(field.name); value.Exists() {
			*field.target = tokenCount(value)
		}
	}
}

func (u Usage) OpenAIResponsesUsage() (input, output, total, cached int64) {
	cached = u.CacheReadInputTokens
	input = AddTokens(AddTokens(u.InputTokens, u.CacheCreationInputTokens), cached)
	output = u.OutputTokens
	total = AddTokens(input, output)
	return
}

// AddTokens saturates malformed/extreme provider counts rather than wrapping
// a billable quantity negative.
func AddTokens(left, right int64) int64 {
	if left < 0 {
		left = 0
	}
	if right < 0 {
		right = 0
	}
	if left > math.MaxInt64-right {
		return math.MaxInt64
	}
	return left + right
}

func tokenCount(value gjson.Result) int64 {
	if value.Type != gjson.Number {
		return 0
	}
	count, err := strconv.ParseUint(value.Raw, 10, 64)
	if numberErr, ok := err.(*strconv.NumError); ok && numberErr.Err == strconv.ErrRange {
		return math.MaxInt64
	}
	if err != nil {
		return 0
	}
	if count > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(count)
}
