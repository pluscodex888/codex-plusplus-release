package main

import (
	"bytes"
	"encoding/json"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// This schema extends original specification bytes; it conveys restrictions,
// never user approval or permission to execute an implementation task.
type imageVisualScope struct {
	BaselineID string                   `json:"baseline_id"`
	Revision   imageVerificationInteger `json:"revision"`
	States     []imageVisualState       `json:"states"`
}
type imageVisualState struct {
	StateID   string                   `json:"state_id"`
	PageID    string                   `json:"page_id"`
	Documents []imageVisualRequirement `json:"requirement_documents"`
	Paths     []string                 `json:"implementation_paths"`
}
type imageVisualRequirement struct {
	RequirementID string `json:"requirement_id"`
	Ref           string `json:"ref"`
	SHA256        string `json:"sha256"`
}

func imageVisualFields(raw []byte, keys ...string) (map[string]json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if decodeTeamVerificationStrict(raw, &fields) != nil || len(fields) != len(keys) {
		return nil, false
	}
	for _, key := range keys {
		if len(fields[key]) == 0 || bytes.Equal(bytes.TrimSpace(fields[key]), []byte("null")) {
			return nil, false
		}
	}
	return fields, true
}

func validImageVisualScopePath(value string) bool {
	if !utf8.ValidString(value) || value == "" || len(value) > 1024 || path.Clean(value) != value || path.IsAbs(value) || strings.ContainsAny(value, "\\:*?<>|\"") {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	for _, part := range strings.Split(value, "/") {
		lower := strings.ToLower(part)
		if part == "." || part == ".." || part == "" || strings.TrimRight(part, " .") != part || lower == ".git" || lower == ".aiopentool" || strings.HasPrefix(lower, ".team-new-") {
			return false
		}
		stem := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		if stem == "CON" || stem == "PRN" || stem == "AUX" || stem == "NUL" || len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '1' && stem[3] <= '9' {
			return false
		}
	}
	return true
}

func validateImageVerificationSpecVersion(raw []byte, s imageVerificationSpec) error {
	if s.Schema == "team-image-verification-spec/v1" {
		if s.VisualScope != nil {
			return errTeamVerificationProtocol
		}
		return nil
	}
	if s.Schema != "team-image-verification-spec/v2" {
		return errTeamVerificationProtocol
	}
	if _, ok := imageVisualFields(raw, "schema", "asset_list", "checks", "coverage", "visual_scope"); !ok {
		return errTeamVerificationProtocol
	}
	var scope imageVisualScope
	if decodeTeamVerificationStrict(s.VisualScope, &scope) != nil || !teamVerificationContextID(scope.BaselineID) || scope.Revision < 1 || len(scope.States) < 1 || len(scope.States) > 32 {
		return errTeamVerificationProtocol
	}
	fields, ok := imageVisualFields(s.VisualScope, "baseline_id", "revision", "states")
	if !ok {
		return errTeamVerificationProtocol
	}
	var states []json.RawMessage
	if json.Unmarshal(fields["states"], &states) != nil {
		return errTeamVerificationProtocol
	}
	docs, refs := map[string]imageVisualRequirement{}, map[string]string{}
	totalDocs, totalPaths := 0, 0
	for i, state := range scope.States {
		f, ok := imageVisualFields(states[i], "state_id", "page_id", "requirement_documents", "implementation_paths")
		if !ok || !teamVerificationContextID(state.StateID) || !teamVerificationContextID(state.PageID) || i > 0 && scope.States[i-1].StateID >= state.StateID || len(state.Documents) < 1 || len(state.Documents) > 32 || len(state.Paths) < 1 || len(state.Paths) > 32 {
			return errTeamVerificationProtocol
		}
		var rawDocs []json.RawMessage
		if json.Unmarshal(f["requirement_documents"], &rawDocs) != nil {
			return errTeamVerificationProtocol
		}
		for j, doc := range state.Documents {
			if _, ok := imageVisualFields(rawDocs[j], "requirement_id", "ref", "sha256"); !ok || !teamVerificationContextID(doc.RequirementID) || j > 0 && state.Documents[j-1].RequirementID >= doc.RequirementID || !strings.HasPrefix(doc.Ref, "file:") || !validImageVisualScopePath(strings.TrimPrefix(doc.Ref, "file:")) || !teamImageOperationKey(doc.SHA256) {
				return errTeamVerificationProtocol
			}
			if old, exists := docs[doc.RequirementID]; exists && old != doc {
				return errTeamVerificationProtocol
			}
			key, value := strings.ToLower(doc.Ref), doc.Ref+":"+doc.SHA256
			if old, exists := refs[key]; exists && old != value {
				return errTeamVerificationProtocol
			}
			docs[doc.RequirementID], refs[key] = doc, value
		}
		seen := map[string]bool{}
		for j, value := range state.Paths {
			key := strings.ToLower(value)
			if !validImageVisualScopePath(value) || seen[key] || j > 0 && state.Paths[j-1] >= value {
				return errTeamVerificationProtocol
			}
			seen[key] = true
		}
		totalDocs += len(state.Documents)
		totalPaths += len(state.Paths)
		if totalDocs > 128 || totalPaths > 128 {
			return errTeamVerificationProtocol
		}
	}
	return nil
}
