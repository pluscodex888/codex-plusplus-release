package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"sort"
)

func validateTeamVisualExecutionRefs(refs dto.TeamVisualDesignRefs, template string) error {
	if len(refs) == 0 {
		return nil
	}
	invalid := teamProtocolError("team_visual_execution_refs_invalid", 422, "visual design references require exact bounded historical candidate states")
	if template != model.TeamTemplateHeavy || len(refs) > 8 {
		return invalid
	}
	seen := map[string]bool{}
	count := 0
	for i, ref := range refs {
		if !teamDocumentRegistryControlID(ref.SourceRunID) || !teamDocumentRegistryControlID(ref.CandidateID) || seen[ref.CandidateID] {
			return invalid
		}
		if i > 0 && refs[i-1].CandidateID >= ref.CandidateID || !sort.StringsAreSorted(ref.StateIDs) {
			return invalid
		}
		seen[ref.CandidateID] = true
		if _, ok := teamVisualDesignIDs(ref.StateIDs, teamImageVerificationAssetLimit); !ok {
			return invalid
		}
		count += len(ref.StateIDs)
		if count > teamImageVerificationAssetLimit {
			return invalid
		}
	}
	return nil
}

// This deliberately closed gate is the common grant integration point while
// project protection-range authority and per-operation begin are unfinished.
// Do not infer that a task with omitted refs is unrelated to a visual scope:
// automatic protected-range admission is a separate required next slice.
func validateTeamVisualExecutionAvailability(task model.TeamTask) error {
	// Decode only the new optional field: legacy task properties keep their
	// existing decoding semantics. The field itself still uses its strict type.
	var spec struct {
		VisualDesignRefs dto.TeamVisualDesignRefs `json:"visual_design_refs"`
	}
	if common.Unmarshal([]byte(task.Specification), &spec) != nil {
		return teamProtocolError("team_visual_execution_refs_invalid", 409, "accepted visual execution inputs changed")
	}
	if len(spec.VisualDesignRefs) == 0 {
		return nil
	}
	return teamProtocolError("team_visual_execution_unavailable", 409, "protected visual execution requires verified project scope and operation-begin support")
}
