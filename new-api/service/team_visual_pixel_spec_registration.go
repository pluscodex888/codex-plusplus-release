package service

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

const teamVisualPixelSpecContextOutput = "visual_comparison_spec"

const teamVisualPixelSpecRegistrationPlannerInstruction = `A client advertising visual_comparison_spec_registration together with the original context_document_registry and an actual fixed write_file/create_file can register a new comparison specification. An assistant or lead_art draft task may declare context_outputs:[{"path":"docs/pixel-spec.json","kind":"visual_comparison_spec"}]. Preserve the full team-visual-pixel-spec/v1 UTF-8 body, at most 16384 bytes, using the already accepted fixed-write path. Use a safe project-relative JSON path of at most 512 UTF-8 bytes. Cite the real write artifact and operation; the server alone builds registry provenance. The original reference candidate/state and actual source task/path remain explicit; registration does not authorize comparison or satisfy acceptance. Keep the draft's independent review and unfinished obligations through the existing ACK and continuation. A subsequent accepted source plan may load that exact file as visual_comparison_spec; never ask the user to edit HANDOFF or manufacture a receipt.`

func hasTeamVisualPixelSpecRegistration(raw json.RawMessage) bool {
	var caps map[string]json.RawMessage
	if common.DecodeJsonStrict(raw, &caps) != nil {
		return false
	}
	var tools []string
	if common.Unmarshal(caps["tools"], &tools) != nil || !teamStringContains(tools, "write_file") && !teamStringContains(tools, "create_file") {
		return false
	}
	var registry struct {
		Schema        string `json:"schema"`
		WriteEvidence string `json:"write_evidence"`
	}
	if decodeTeamVisualPixelJSON(caps["context_document_registry"], 4096, &registry) != nil || registry.Schema != "document_registry/v1" || registry.WriteEvidence != "fixed-context-write/v1" {
		return false
	}
	var descriptor struct {
		Schema       string `json:"schema"`
		Kind         string `json:"kind"`
		SpecSchema   string `json:"spec_schema"`
		MaxSpecBytes int64  `json:"max_spec_bytes"`
	}
	if decodeTeamVisualPixelJSON(caps["visual_comparison_spec_registration"], 4096, &descriptor) != nil {
		return false
	}
	return descriptor.Schema == "team-visual-comparison-spec-registration/v1" &&
		descriptor.Kind == teamVisualPixelSpecContextOutput &&
		descriptor.SpecSchema == "team-visual-pixel-spec/v1" && descriptor.MaxSpecBytes == teamVisualPixelSpecLimit
}

func teamContextOutputKind(kind string) bool {
	return kind == teamImageSpecContextOutput || kind == teamVisualPixelSpecContextOutput || kind == teamVisualCompositionRecipeKey || kind == teamRuntimeCaptureSpecKind || kind == teamVisualDesignDraftKind
}

func teamContextOutputBodyLimit(kind string) int {
	if kind == teamRuntimeCaptureSpecKind {
		return teamRuntimeCaptureSpecLimit
	}
	if kind == teamVisualCompositionRecipeKey {
		return teamVisualCompositionRecipeLimit
	}
	if kind == teamVisualPixelSpecContextOutput {
		return teamVisualPixelSpecLimit
	}
	return teamImageVerificationSpecLimit
}

func validateTeamContextOutputBody(kind, body string) bool {
	if len(body) > teamContextOutputBodyLimit(kind) || !utf8.ValidString(body) {
		return false
	}
	if kind == teamVisualDesignDraftKind {
		_, err := ValidateTeamVisualDesignCandidateDraft([]byte(body))
		return err == nil
	}
	if kind == teamRuntimeCaptureSpecKind {
		_, err := parseTeamRuntimeCaptureSpec([]byte(body))
		return err == nil
	}
	if kind == teamVisualCompositionRecipeKey {
		_, err := parseTeamVisualCompositionRecipe([]byte(body))
		return err == nil
	}
	if kind == teamVisualPixelSpecContextOutput {
		_, err := parseTeamVisualPixelSpec([]byte(body))
		return err == nil
	}
	if kind == teamImageSpecContextOutput {
		_, err := parseTeamImageVerificationSpec([]byte(body))
		return err == nil
	}
	return false
}

// The older kind keeps its original path rules. This stricter path contract
// belongs only to newly registered fixed pixel specifications.
func teamVisualPixelSpecOutputPath(kind, path string) bool {
	return kind != teamVisualPixelSpecContextOutput && kind != teamVisualCompositionRecipeKey && kind != teamRuntimeCaptureSpecKind && kind != teamVisualDesignDraftKind || teamVisualPixelPath(path) && strings.HasSuffix(path, ".json")
}
