package service

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
)

const teamRuntimeCaptureRegistrationInstruction = `For heavy-team interface work, a client with runtime_capture_spec_registration, the original context_document_registry and fixed write_file/create_file may register runtime_capture_spec. The assistant or lead_art writes the complete team-runtime-capture-spec/v1 JSON (16384 UTF-8 bytes maximum), then uses the original write artifact, registry, local readback, ACK and continuation. The candidate manifest is a real build-delivery artifact, not a separate context-output kind. Preserve explicit source_task_key, reference candidate/state, viewport/DPR, environment profile, observations and output paths. Registration does not prove the candidate build, approve a design, authorize a browser or establish capture capability. Do not plan capture_runtime_page until a separately verified executable capability exists. Each required reference viewport has its own exact comparison; unreferenced responsive widths need a separately supported layout-observation contract. Never resize A, remove required cases or count registration as visual/layout/function acceptance. The assistant coordinates missing inputs; do not ask the user to manufacture a receipt.`

func hasTeamRuntimeCaptureSpecRegistration(raw []byte) bool {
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
	if decodeTeamVisualCompositionJSON(caps["context_document_registry"], 4096, &registry) != nil || registry.Schema != "document_registry/v1" || registry.WriteEvidence != "fixed-context-write/v1" {
		return false
	}
	var descriptor struct {
		Schema       string `json:"schema"`
		Kind         string `json:"kind"`
		SpecSchema   string `json:"spec_schema"`
		MaxSpecBytes int64  `json:"max_spec_bytes"`
	}
	value := caps["runtime_capture_spec_registration"]
	return teamRuntimeCaptureIntegerTokens(value) && decodeTeamVisualCompositionJSON(value, 4096, &descriptor) == nil && descriptor.Schema == "team-runtime-capture-spec-registration/v1" && descriptor.Kind == teamRuntimeCaptureSpecKind && descriptor.SpecSchema == "team-runtime-capture-spec/v1" && descriptor.MaxSpecBytes == teamRuntimeCaptureSpecLimit
}
