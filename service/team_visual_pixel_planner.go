package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

const teamVisualPixelPlannerInstruction = `A loaded visual_comparison_spec is an exact frozen PNG pair contract, not a visual-quality approval. Preserve its original bytes/path/SHA in the delivery task's file input binding visual_comparison_spec. When the fixed visual_pixel_comparison capability and compare_image_pixels tool are available, assign the read-only tool only to regression_testing with a real source ReviewTarget, or lead_art with an already accepted direct delivery dependency. Parameters select only the server binding_digest. A lead_art report can cite its actual completed measurement; a later independent regression reviewer must replay that same frozen pair in a new operation. Do not alter AcceptanceOwner or fabricate dependencies. Optional image_acceptance_rules kind visual_rgba_exact_v1 uses the original spec_ref/spec_sha256 and check_ids:["full_rgba_equal"], with exactly one separate acceptance_id for the entire frozen RGBA equality criterion. It cannot cover assembly, screenshot provenance, layout, visual quality or functionality; retain their other independent criteria. No capability means coordinate the supported client through the owned gap, not add an unsupported tool or weaken acceptance. Missing source inputs remain lead_art-owned work coordinated by assistant. Never invent a spec, checksum, tool verdict or client protocol for the user to write.`

func teamVisualPixelPlannerIntent(config model.TeamExecutionConfig, envelope dto.TeamContextEnvelope, tasks []model.TeamTask) bool {
	if config.TemplateKey != model.TeamTemplateHeavy {
		return false
	}
	lead := false
	for _, role := range config.Roles {
		lead = lead || role.RoleKey == model.TeamRoleLeadArt
	}
	if !lead {
		return false
	}
	for _, file := range append(append([]dto.TeamContextFile{}, envelope.Constraints...), envelope.FileContext...) {
		if file.State != "loaded" {
			continue
		}
		var shape struct {
			Schema string `json:"schema"`
		}
		if common.Unmarshal([]byte(file.Body), &shape) == nil && shape.Schema == "team-visual-pixel-spec/v1" {
			return true
		}
	}
	for _, task := range tasks {
		var plan dto.TeamPlannedTask
		if common.Unmarshal([]byte(task.Specification), &plan) != nil {
			continue
		}
		if teamStringContains(plan.AllowedTools, teamVisualPixelTool) {
			return true
		}
		for _, input := range plan.InputBindings {
			if input.Key == teamVisualPixelSpecKey {
				return true
			}
		}
	}
	return false
}
