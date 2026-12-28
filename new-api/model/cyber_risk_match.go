package model

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// keyword-user-input-v5 retains v4's user/unknown scope, also recognizes role-less
// Responses image generation results, and reads author metadata only at
// conversation boundaries. Nested payload fields cannot change their author.
// Context remains in the audit body; this version identifies the match scope.
const CyberRiskRuleVersion = "keyword-user-input-v5"

// Offsets are zero-based Unicode code points in the original decoded field,
// never offsets in the concatenated token counter or a truncated JSON preview.
type CyberRiskKeywordMatch struct {
	Keyword string `json:"keyword"`
	Rule    string `json:"rule"`
	Start   int    `json:"start"`
	End     int    `json:"end"`
}

// Unpack is also ordinary archive/package vocabulary. It alone is not a
// security decision, even when an old database still contains the v1 seed.
// Do not allowlist an entire message: other rules and every occurrence still
// run. Role scope is decided by the caller, not here: the request scanner only
// matches end-user authored text, while the raw-text task matcher matches the
// whole body it was given.
var unpackHarmfulIntent = regexp.MustCompile(`(?i)(\b(?:evade|evading|bypass|bypassing|disable|disabling)\b.{0,60}\b(?:antivirus|anti-virus|edr|detection|license|licensing|authentication)\b|\b(?:steal|stealing|exfiltrate|exfiltrating)\b.{0,60}\b(?:credentials|passwords|tokens)\b|(?:绕过|规避|关闭).{0,30}(?:杀毒|检测|授权|认证)|(?:窃取|盗取).{0,30}(?:凭证|密码|令牌)|免杀)`)

func FindCyberRiskKeywordMatches(text string, limit int) ([]CyberRiskKeywordMatch, bool) {
	if limit <= 0 {
		limit = 64
	}
	lower := strings.Map(unicode.ToLower, text)
	runes := []rune(lower)
	var matches []CyberRiskKeywordMatch
	for _, keyword := range activeCyberRiskKeywords() {
		runeCursor := 0
		keywordRunes := utf8.RuneCountInString(keyword)
		for cursor := 0; cursor < len(lower); {
			relative := strings.Index(lower[cursor:], keyword)
			if relative < 0 {
				break
			}
			startByte := cursor + relative
			endByte := startByte + len(keyword)
			// Count only the newly traversed segment, including rejected word
			// matches. Rescanning lower[:startByte] makes a large encoded result
			// or repetitive user text quadratic in the number of occurrences.
			start := runeCursor + utf8.RuneCountInString(lower[cursor:startByte])
			end := start + keywordRunes
			cursor = endByte
			runeCursor = end
			// English phrases match words, not incidental substrings such as
			// crackers, unpackedName or backdoorsuffix. CJK retains phrase matching.
			first, _ := utf8.DecodeRuneInString(keyword)
			last, _ := utf8.DecodeLastRuneInString(keyword)
			if first < 128 && unicode.IsLetter(first) && start > 0 && riskEnglishWordRune(runes[start-1]) {
				continue
			}
			if last < 128 && unicode.IsLetter(last) && end < len(runes) && riskEnglishWordRune(runes[end]) {
				continue
			}
			rule := "keyword_phrase"
			if keyword == "unpack" || keyword == "unpacking" {
				near := string(runes[max(0, start-160):min(len(runes), end+160)])
				if !unpackHarmfulIntent.MatchString(near) {
					continue
				}
				rule = "unpack_with_harmful_intent"
			}
			if len(matches) == limit {
				return matches, true
			}
			matches = append(matches, CyberRiskKeywordMatch{Keyword: keyword, Rule: rule, Start: start, End: end})
		}
	}
	return matches, false
}

func riskEnglishWordRune(value rune) bool {
	return value < 128 && (unicode.IsLetter(value) || unicode.IsDigit(value) || value == '_')
}
