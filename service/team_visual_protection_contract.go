package service

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

const teamImageVerificationSpecV2 = "team-image-verification-spec/v2"

func teamVisualProtectionInvalid() error {
	return teamProtocolError("team_visual_protection_invalid", 409, "visual scope provenance or complete project documents changed")
}

func parseTeamVisualProtectionScope(raw []byte) (*dto.TeamVisualProtectionScope, error) {
	var scope dto.TeamVisualProtectionScope
	if len(raw) == 0 || len(raw) > teamImageVerificationSpecLimit || !utf8.Valid(raw) || decodeTeamVerificationJSON(raw, &scope) != nil {
		return nil, teamVisualProtectionInvalid()
	}
	fields, ok := teamImageObjectFields(raw, []string{"baseline_id", "revision", "states"}, nil)
	if !ok || !validTeamIdentifier(scope.BaselineID) || scope.Revision < 1 || scope.Revision > 9007199254740991 || len(scope.States) < 1 || len(scope.States) > 32 {
		return nil, teamVisualProtectionInvalid()
	}
	var states []json.RawMessage
	if common.Unmarshal(fields["states"], &states) != nil || len(states) != len(scope.States) {
		return nil, teamVisualProtectionInvalid()
	}
	totalDocuments, totalPaths := 0, 0
	documents := map[string]dto.TeamVisualRequirementDocument{}
	fileDigests := map[string]string{}
	for i, state := range scope.States {
		object, valid := teamImageObjectFields(states[i], []string{"state_id", "page_id", "requirement_documents", "implementation_paths"}, nil)
		if !valid || !validTeamIdentifier(state.StateID) || !validTeamIdentifier(state.PageID) || i > 0 && scope.States[i-1].StateID >= state.StateID || len(state.RequirementDocuments) < 1 || len(state.RequirementDocuments) > 32 || len(state.ImplementationPaths) < 1 || len(state.ImplementationPaths) > 32 {
			return nil, teamVisualProtectionInvalid()
		}
		var docs []json.RawMessage
		if common.Unmarshal(object["requirement_documents"], &docs) != nil || len(docs) != len(state.RequirementDocuments) {
			return nil, teamVisualProtectionInvalid()
		}
		for j, document := range state.RequirementDocuments {
			if _, valid = teamImageObjectFields(docs[j], []string{"requirement_id", "ref", "sha256"}, nil); !valid || !validTeamIdentifier(document.RequirementID) || j > 0 && state.RequirementDocuments[j-1].RequirementID >= document.RequirementID || !strings.HasPrefix(document.Ref, "file:") || !validTeamVisualProtectionPath(strings.TrimPrefix(document.Ref, "file:")) || !teamSHA256Digest(document.SHA256) {
				return nil, teamVisualProtectionInvalid()
			}
			if prior, exists := documents[document.RequirementID]; exists && prior != document {
				return nil, teamVisualProtectionInvalid()
			}
			key := strings.ToLower(document.Ref)
			if prior, exists := fileDigests[key]; exists && prior != document.Ref+":"+document.SHA256 {
				return nil, teamVisualProtectionInvalid()
			}
			documents[document.RequirementID], fileDigests[key] = document, document.Ref+":"+document.SHA256
		}
		paths := map[string]bool{}
		for j, path := range state.ImplementationPaths {
			key := strings.ToLower(path)
			if !validTeamVisualProtectionPath(path) || paths[key] || j > 0 && state.ImplementationPaths[j-1] >= path {
				return nil, teamVisualProtectionInvalid()
			}
			paths[key] = true
		}
		totalDocuments += len(state.RequirementDocuments)
		totalPaths += len(state.ImplementationPaths)
		if totalDocuments > 128 || totalPaths > 128 {
			return nil, teamVisualProtectionInvalid()
		}
	}
	return &scope, nil
}

func validTeamVisualProtectionPath(path string) bool {
	return len(path) <= 1024 && validTeamVerificationPath(path)
}

func validateTeamVisualSpecVersion(raw []byte, spec *teamImageVerificationSpec) error {
	var fields map[string]json.RawMessage
	if common.Unmarshal(raw, &fields) != nil {
		return teamImageVerificationInvalid()
	}
	scope, present := fields["visual_scope"]
	if spec.Schema == "team-image-verification-spec/v1" {
		if present || spec.VisualScope != nil {
			return teamImageVerificationInvalid()
		}
		return nil
	}
	if spec.Schema != teamImageVerificationSpecV2 || !present || !utf8.Valid(raw) {
		return teamImageVerificationInvalid()
	}
	if _, ok := teamImageObjectFields(raw, []string{"schema", "asset_list", "checks", "coverage", "visual_scope"}, nil); !ok {
		return teamImageVerificationInvalid()
	}
	parsed, err := parseTeamVisualProtectionScope(scope)
	if err != nil {
		return err
	}
	spec.VisualScope = parsed
	return nil
}
