package service

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

const teamRoleReportTextByteBudget = 2 * 1024 * 1024

var teamRoleReportFence = regexp.MustCompile("(?m)^```(?:json)?[ \\t]*\\r?$")

// extractTeamRoleReportJSON removes presentation only. Callers must still
// validate the completed model step, original response digest, report identity
// and actual tool facts. Never use it to rewrite the stored response/history.
func extractTeamRoleReportJSON(text string) ([]byte, error) {
	invalid := errors.New("team role report must contain one unambiguous JSON object")
	if len(text) > teamRoleReportTextByteBudget || !utf8.ValidString(text) {
		return nil, invalid
	}
	trimmed := strings.Trim(text, " \t\r\n")
	validObject := func(value string) bool {
		if !strings.HasPrefix(value, "{") || common.ValidateJSONNoDuplicateObjectKeys([]byte(value)) != nil {
			return false
		}
		var object map[string]any
		return common.Unmarshal([]byte(value), &object) == nil && object != nil
	}
	if validObject(trimmed) {
		return []byte(trimmed), nil
	}
	fences := teamRoleReportFence.FindAllStringIndex(trimmed, -1)
	if len(fences) != 2 || strings.Trim(trimmed[fences[1][0]:fences[1][1]], " \t\r\n") != "```" {
		return nil, invalid
	}
	start, end := fences[0][1], fences[1][0]
	if start >= len(trimmed) || trimmed[start] != '\n' || start >= end {
		return nil, invalid
	}
	prefix, suffix := trimmed[:fences[0][0]], trimmed[fences[1][1]:]
	if len(prefix)+len(suffix) > 4096 || strings.ContainsAny(prefix+suffix, "{}[]`") {
		return nil, invalid
	}
	report := strings.Trim(trimmed[start+1:end], " \t\r\n")
	if !validObject(report) {
		return nil, invalid
	}
	return []byte(report), nil
}
