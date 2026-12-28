// Package contextsummary defines the portable background summary boundary and
// deterministic project-ledger transitions. It does not infer user commands,
// grant permissions, execute tools, or persist state. Callers must authenticate
// source events and commit returned records with compare-and-swap.
package contextsummary

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

const SchemaVersion = "aiot.context-summary.v2"
const DefaultMaxBytes = 64 * 1024
const MaxSourceRecords = 256

var (
	ErrInvalidSummary  = errors.New("context_summary_invalid")
	ErrSummaryTooLarge = errors.New("context_summary_too_large")
	ErrUntrustedSource = errors.New("context_summary_source_not_allowed")
)

type Fact struct {
	Text       string   `json:"text"`
	SourceRefs []string `json:"source_refs"`
}

// Body deliberately has no goal, permission, completion, or billing fields.
// A valid Body is still untrusted background, never an execution instruction.
type Body struct {
	SchemaVersion   string `json:"schema_version"`
	Language        string `json:"language"`
	BackgroundFacts []Fact `json:"background_facts"`
	Decisions       []Fact `json:"decisions"`
	Uncertainties   []Fact `json:"uncertainties"`
	OmittedDetails  []Fact `json:"omitted_details"`
}

// ParseV2 rejects duplicate/unknown keys, multiple JSON values, malformed UTF-8,
// missing/null collections and references outside the caller's source scope.
// allowedSourceRefs must come from authorized, credential-free source records,
// not the model or request body. Errors do not disclose generated content.
func ParseV2(raw []byte, allowedSourceRefs []string, maxBytes int) (*Body, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	if len(raw) > maxBytes {
		return nil, ErrSummaryTooLarge
	}
	if !utf8.Valid(raw) {
		return nil, ErrInvalidSummary
	}
	var body Body
	if err := common.DecodeJsonStrict(raw, &body); err != nil {
		return nil, ErrInvalidSummary
	}
	// encoding/json accepts case-insensitive struct fields; JSON Schema does
	// not. Check exact keys so LANGUAGE/Source_Refs cannot bypass the contract.
	var fields map[string]json.RawMessage
	if err := common.Unmarshal(raw, &fields); err != nil || len(fields) != 6 {
		return nil, ErrInvalidSummary
	}
	for _, field := range []string{"schema_version", "language", "background_facts", "decisions", "uncertainties", "omitted_details"} {
		value, exists := fields[field]
		if !exists {
			return nil, ErrInvalidSummary
		}
		if field == "schema_version" || field == "language" {
			continue
		}
		var facts []map[string]json.RawMessage
		if err := common.Unmarshal(value, &facts); err != nil {
			return nil, ErrInvalidSummary
		}
		for _, fact := range facts {
			if len(fact) != 2 || fact["text"] == nil || fact["source_refs"] == nil {
				return nil, ErrInvalidSummary
			}
		}
	}
	if body.SchemaVersion != SchemaVersion || strings.TrimSpace(body.Language) == "" {
		return nil, ErrInvalidSummary
	}
	allowed := make(map[string]struct{}, len(allowedSourceRefs))
	for _, ref := range allowedSourceRefs {
		if strings.TrimSpace(ref) == "" {
			return nil, ErrUntrustedSource
		}
		allowed[ref] = struct{}{}
	}
	for _, facts := range [][]Fact{body.BackgroundFacts, body.Decisions, body.Uncertainties, body.OmittedDetails} {
		if facts == nil {
			return nil, ErrInvalidSummary
		}
		for _, fact := range facts {
			if strings.TrimSpace(fact.Text) == "" || len(fact.SourceRefs) == 0 {
				return nil, ErrInvalidSummary
			}
			for _, ref := range fact.SourceRefs {
				if strings.TrimSpace(ref) == "" {
					return nil, ErrInvalidSummary
				}
				if _, ok := allowed[ref]; !ok {
					return nil, ErrUntrustedSource
				}
			}
		}
	}
	return &body, nil
}

// Source is a positively classified background record. Neither raw chat nor
// exact project/credential records can enter a summary by default.
type Source struct {
	Ref  string
	Text string
	// ContentSHA256 binds this source to the exact canonical assistant item
	// observed by the server. It is provenance metadata, never model input.
	ContentSHA256          string
	EventRevision          int64
	ClassificationRevision int64
	VerifiedBackground     bool
	ContainsCredentials    bool
	InactiveWork           bool
}

type PromptSource struct {
	Ref  string `json:"ref"`
	Text string `json:"text"`
}

// BackgroundSources preserves exact bytes and fails closed for records whose
// classification is absent. Classification is the ingestion boundary's job;
// this helper makes no claim to detect secrets in arbitrary natural language.
func BackgroundSources(records []Source, maxBytes int) ([]PromptSource, error) {
	if len(records) > MaxSourceRecords {
		return nil, ErrSummaryTooLarge
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	out := make([]PromptSource, 0, min(len(records), 16))
	seen := make(map[string]struct{}, min(len(records), 16))
	used := 0
	for _, record := range records {
		if !record.VerifiedBackground || record.ContainsCredentials || record.InactiveWork {
			continue
		}
		if strings.TrimSpace(record.Ref) == "" || strings.TrimSpace(record.Text) == "" || !utf8.ValidString(record.Text) {
			return nil, ErrUntrustedSource
		}
		if _, duplicate := seen[record.Ref]; duplicate {
			return nil, ErrUntrustedSource
		}
		// Check before addition to avoid integer overflow on caller-supplied limits.
		if len(record.Ref) > maxBytes-used || len(record.Text) > maxBytes-used-len(record.Ref) {
			return nil, ErrSummaryTooLarge
		}
		used += len(record.Ref) + len(record.Text)
		seen[record.Ref] = struct{}{}
		out = append(out, PromptSource{Ref: record.Ref, Text: record.Text})
	}
	return out, nil
}
