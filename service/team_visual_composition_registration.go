package service

import (
	"encoding/json"
	"github.com/QuantumNous/new-api/common"
)

const teamVisualCompositionPlannerInstruction = `Only an explicitly supported visual_composition_recipe_registration client with its original fixed-write registry may register a visual_composition_recipe context output. Preserve the full team-visual-asset-composition-spec/v1 body (32768 UTF-8 bytes maximum), real write provenance and ACK/continuation. The assistant or lead_art owns missing recipes; never ask the user to manufacture a receipt. A supported compose_image_assets lead_art task binds visual_composition_recipe and its file ref explicitly in input_bindings/input_refs, plus actual task dependencies or authorized continuation review inputs for every layer. One recipe, one new PNG output, 1..32 ordered PNG layers. It requires original A approval, visual_refs, write scope and operation_begin; binding_digest is its only tool argument. Do not give this composer compare_image_pixels for self-acceptance: submit the actual B and let regression_testing independently compare B via its original comparison spec. PNG-only composition cannot satisfy missing text/font/transform, complete B, runtime C or functionality. Preserve every independent acceptance and owned gap.`

func hasTeamVisualCompositionRecipeRegistration(raw []byte) bool {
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
	var c teamVisualCompositionRegistrationCapability
	return decodeTeamVisualCompositionJSON(caps["visual_composition_recipe_registration"], 4096, &c) == nil && c == (teamVisualCompositionRegistrationCapability{Schema: "team-visual-composition-recipe-registration/v1", Kind: teamVisualCompositionRecipeKey, SpecSchema: "team-visual-asset-composition-spec/v1", MaxSpecBytes: 32768})
}
