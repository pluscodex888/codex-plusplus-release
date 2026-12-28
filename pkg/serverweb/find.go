package serverweb

import (
	"errors"
	"strings"
	"unicode/utf8"
)

type PageMatch struct {
	// Offset counts Unicode characters in the extracted page, not UTF-8 bytes.
	Offset int    `json:"offset"`
	Text   string `json:"text"`
}

type FindResult struct {
	Pattern   string      `json:"pattern"`
	Matches   []PageMatch `json:"matches"`
	Truncated bool        `json:"truncated"`
}

func validateFindPattern(pattern string) error {
	if !utf8.ValidString(pattern) || strings.TrimSpace(pattern) == "" || utf8.RuneCountInString(pattern) > 512 {
		return errors.New("find pattern must contain 1 to 512 characters and cannot be blank")
	}
	return nil
}

// Input is bounded by the HTTP reader. Matching is literal, case-insensitive,
// non-overlapping, and keeps original case in excerpts. No regular expressions.
func findInPage(text, pattern string) *FindResult {
	result := &FindResult{Pattern: pattern, Matches: []PageMatch{}}
	lower, needle := strings.ToLower(text), strings.ToLower(pattern)
	runes, width := []rune(text), utf8.RuneCountInString(pattern)
	byteOffset, runeOffset := 0, 0
	for byteOffset < len(lower) {
		index := strings.Index(lower[byteOffset:], needle)
		if index < 0 {
			break
		}
		if len(result.Matches) == 32 {
			result.Truncated = true
			break
		}
		runeOffset += utf8.RuneCountInString(lower[byteOffset : byteOffset+index])
		start, end := max(0, runeOffset-80), min(len(runes), runeOffset+width+80)
		result.Matches = append(result.Matches, PageMatch{Offset: runeOffset, Text: string(runes[start:end])})
		byteOffset += index + len(needle)
		runeOffset += width
	}
	return result
}
