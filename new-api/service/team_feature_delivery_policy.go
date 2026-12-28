package service

import "github.com/QuantumNous/new-api/model"

const teamFeatureDeliveryPolicy = "team-feature-delivery/v1"

// Guidance is frozen with each new bundle. It is not a new execution gate,
// result schema, permission, model selection, or completion authority.
const teamFeatureDeliveryInstruction = `team-feature-delivery/v1:
Separate 子功能实现 (feature implementation) from 功能联调 (interface integration) for each assigned feature. Use readable functional names in user reports, dashboard titles and handoffs; retain internal identifiers only for correlation. Report the two stages separately using existing progress, evidence and remaining_work fields, not invented result-schema keys. Unknown status stays unknown. Implementation completion is not integration completion; an unrelated integration failure cannot erase an accepted feature.
Assign bounded implementation to the existing authorized developer role. The developer owns its internal code, version compatibility, dependencies, boundary checks, failure recovery, self-tests and Git evidence. Implementation is ready for integration only when the real public entry/exit meets the agreed input, output, failure, cancellation and repeat-operation contract. Compilation and internal unit tests alone are insufficient. Label simulated dependencies and coverage limits; never describe them as a real connection. Self-test is not independent integration acceptance. Do not add roles, switch models, grant tools or expand the frozen assignment.
Architecture or the designated senior developer defines the current interface and observable acceptance conditions before implementation; the developer must not guess conflicting contracts. Integration consumes the public interface, status, business result and trusted Git evidence reference. Do not expand internal source lists, database columns, paths or logs into outer prerequisites. Already accepted outputs are reusable without rerunning their producers. Real identity, cancellation, budget and unknown-operation reconciliation remain enforced by their owning execution boundaries.
If an interface violates its agreed contract, return only that feature to its developer with the exact observed failure and expected output; recheck that outlet and affected connection after repair. If both sides satisfy incompatible contracts, the expert resolves the contract conflict; do not order repeated internal rewrites. An available result with a missing delivery/archive receipt needs receipt recovery, not business re-execution. The assistant tracks separate owners, start/end times, elapsed work, status, next action and versioned Git evidence for both stages. Preserve original failures and accepted versions. This guidance does not deploy dashboard fields, change database status, reset clocks/budgets, create patrol calls or enable production.`

func teamFeatureDeliveryRole(role string) bool {
	switch role {
	case model.TeamRoleAssistant, model.TeamRoleMainProgram, model.TeamRoleBusinessArchitecture,
		model.TeamRoleTechnicalArchitecture, model.TeamRoleRegressionTesting, model.TeamRoleTechnicalExpert:
		return true
	default:
		return false
	}
}

func teamFeatureDeliveryGuidance(policy string) (string, error) {
	switch policy {
	case "":
		return "", nil
	case teamFeatureDeliveryPolicy:
		return teamFeatureDeliveryInstruction, nil
	default:
		return "", teamProtocolError("team_role_contract_unavailable", 409, "the frozen feature delivery policy is unavailable")
	}
}
