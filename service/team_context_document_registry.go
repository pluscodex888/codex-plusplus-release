package service

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

const teamDocumentRegistryLimit = 128 * 1024
const teamDocumentRegistryEntryLimit = 64

// Registry entries describe authenticated file provenance, not semantic
// approval. They live outside objectives and never modify its goal anchor.
type teamContextDocumentRegistry struct {
	Schema  string                             `json:"schema"`
	Entries []teamContextDocumentRegistryEntry `json:"entries"`
}

type teamContextDocumentRegistryEntry struct {
	Path   string                            `json:"path"`
	Kind   string                            `json:"kind"`
	SHA256 string                            `json:"sha256"`
	Source teamContextDocumentRegistrySource `json:"source"`
}

type teamContextDocumentRegistrySource struct {
	RunID                 string `json:"run_id"`
	TaskID                string `json:"task_id"`
	PlanVersion           int64  `json:"plan_version"`
	GrantID               string `json:"grant_id"`
	WorkerEpoch           int64  `json:"worker_epoch"`
	OperationID           string `json:"operation_id"`
	OperationResultDigest string `json:"operation_result_digest"`
	RoleResultDigest      string `json:"role_result_digest"`
	BundleDigest          string `json:"bundle_digest"`
}

func teamDocumentRegistryInvalid() error {
	return teamProtocolError("team_document_registry_invalid", 409, "project document registration is invalid or changed")
}

func teamDocumentRegistryControlID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, r := range id {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

func parseTeamContextDocumentRegistry(raw []byte) (*teamContextDocumentRegistry, error) {
	var registry teamContextDocumentRegistry
	if len(raw) == 0 || len(raw) > teamDocumentRegistryLimit || !utf8.Valid(raw) || decodeTeamVerificationJSON(raw, &registry) != nil ||
		registry.Schema != "document_registry/v1" || registry.Entries == nil || len(registry.Entries) > teamDocumentRegistryEntryLimit {
		return nil, teamDocumentRegistryInvalid()
	}
	paths := map[string]bool{}
	for _, entry := range registry.Entries {
		source := entry.Source
		key := strings.ToLower(entry.Path)
		if !validTeamVerificationPath(entry.Path) || !strings.HasSuffix(entry.Path, ".json") || !teamVisualPixelSpecOutputPath(entry.Kind, entry.Path) || paths[key] || !teamContextOutputKind(entry.Kind) || !teamSHA256Digest(entry.SHA256) ||
			!teamDocumentRegistryControlID(source.RunID) || !teamDocumentRegistryControlID(source.TaskID) || !teamDocumentRegistryControlID(source.GrantID) || !teamDocumentRegistryControlID(source.OperationID) ||
			source.PlanVersion < 1 || source.PlanVersion > 9007199254740991 || source.WorkerEpoch < 1 || source.WorkerEpoch > 9007199254740991 ||
			!teamSHA256Digest(source.OperationResultDigest) || !teamSHA256Digest(source.RoleResultDigest) || !teamSHA256Digest(source.BundleDigest) {
			return nil, teamDocumentRegistryInvalid()
		}
		paths[key] = true
	}
	return &registry, nil
}

// A missing field is the historical contract. An explicit null is never a
// substitute for a valid registry. The caller authenticates the full HANDOFF.
func teamDocumentRegistryFromHandoff(handoff []byte) (json.RawMessage, *teamContextDocumentRegistry, error) {
	var document map[string]json.RawMessage
	if len(handoff) > dto.TeamContextByteBudget || !utf8.Valid(handoff) || common.DecodeJsonStrict(handoff, &document) != nil || document == nil {
		return nil, nil, teamDocumentRegistryInvalid()
	}
	raw, exists := document["document_registry"]
	if !exists {
		return nil, nil, nil
	}
	registry, err := parseTeamContextDocumentRegistry(raw)
	return append(json.RawMessage(nil), raw...), registry, err
}

// This only merges entries already produced by an authenticated source
// validator. Never call it with a model's registry or a client's new entries.
// Exact replay retains original bytes; conflicting paths retain old evidence.
func mergeTeamContextDocumentRegistry(original []byte, additions []teamContextDocumentRegistryEntry) (json.RawMessage, error) {
	registry := &teamContextDocumentRegistry{Schema: "document_registry/v1", Entries: []teamContextDocumentRegistryEntry{}}
	if len(original) != 0 {
		var err error
		registry, err = parseTeamContextDocumentRegistry(original)
		if err != nil {
			return nil, err
		}
	}
	changed := false
	for _, addition := range additions {
		found := false
		for _, entry := range registry.Entries {
			if strings.EqualFold(entry.Path, addition.Path) {
				if entry != addition {
					return nil, teamDocumentRegistryInvalid()
				}
				found = true
				break
			}
		}
		if !found {
			registry.Entries = append(registry.Entries, addition)
			changed = true
		}
	}
	if !changed {
		return append(json.RawMessage(nil), original...), nil
	}
	raw, err := common.Marshal(registry)
	if err != nil {
		return nil, err
	}
	if _, err = parseTeamContextDocumentRegistry(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// Old entries are immutable provenance, not perpetual locks on local files.
// Only additions to this candidate require the original write bytes to be read
// back. Later contexts report the actual changed/missing local document and
// cannot silently rebind its original provenance.
func teamDocumentRegistryAdditions(baseHandoff, candidateHandoff []byte) ([]teamContextDocumentRegistryEntry, error) {
	_, base, err := teamDocumentRegistryFromHandoff(baseHandoff)
	if err != nil {
		return nil, err
	}
	_, candidate, err := teamDocumentRegistryFromHandoff(candidateHandoff)
	if err != nil {
		return nil, err
	}
	if base == nil {
		if candidate == nil {
			return nil, nil
		}
		return candidate.Entries, nil
	}
	if candidate == nil || len(candidate.Entries) < len(base.Entries) {
		return nil, teamDocumentRegistryInvalid()
	}
	for i, entry := range base.Entries {
		if candidate.Entries[i] != entry {
			return nil, teamDocumentRegistryInvalid()
		}
	}
	return candidate.Entries[len(base.Entries):], nil
}

// Complements the full candidate/receipt/scope checks. Newly registered files
// require actual FileContext bodies; a constraint/digest alone is insufficient.
func validateTeamDocumentRegistryReadback(baseHandoff, candidateHandoff []byte, committed dto.TeamContextEnvelope) error {
	additions, err := teamDocumentRegistryAdditions(baseHandoff, candidateHandoff)
	if err != nil {
		return err
	}
	expectedRaw, expected, err := teamDocumentRegistryFromHandoff(candidateHandoff)
	if err != nil {
		return err
	}
	actualRaw, actual, err := teamDocumentRegistryFromHandoff([]byte(committed.Handoff.Content))
	if err != nil {
		return err
	}
	if expected == nil && actual == nil {
		return nil
	}
	if expected == nil || actual == nil || !equalTeamVerificationJSON(expectedRaw, actualRaw) {
		return teamDocumentRegistryInvalid()
	}
	for _, entry := range additions {
		for _, constraint := range committed.Constraints {
			if strings.EqualFold(constraint.Path, entry.Path) {
				return teamDocumentRegistryInvalid()
			}
		}
		found := false
		for _, file := range committed.FileContext {
			if !strings.EqualFold(file.Path, entry.Path) {
				continue
			}
			if found || file.Path != entry.Path || file.Scope != "project" || file.State != "loaded" || len(file.Body) > teamContextOutputBodyLimit(entry.Kind) || !utf8.ValidString(file.Body) ||
				file.Digest != entry.SHA256 || TeamBytesDigest([]byte(file.Body)) != entry.SHA256 {
				return teamDocumentRegistryInvalid()
			}
			if entry.Kind != teamImageSpecContextOutput && !validateTeamContextOutputBody(entry.Kind, file.Body) {
				return teamDocumentRegistryInvalid()
			}
			found = true
		}
		if !found {
			return teamDocumentRegistryInvalid()
		}
	}
	return nil
}
