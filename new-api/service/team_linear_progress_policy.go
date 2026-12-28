package service

import (
	"github.com/QuantumNous/new-api/model"
	"strings"
)

// This policy is an additive request contract. It does not change the frozen
// team-role/v1 contract or rewrite already persisted bundles.
const teamAssistantLinearProgressPolicyVersion = "assistant-linear-progress/v3"
const teamAssistantLinearProgressPolicyV2 = "assistant-linear-progress/v2"
const teamAssistantLinearProgressPolicyV1 = "assistant-linear-progress/v1"

var teamAssistantLinearProgressRulesV2 = []string{
	"LP-01/02: derive the next step from one observable accepted outcome; keep the parent goal, acceptance ID, owner, receiver, verifier, inputs, scope, deadline, recovery condition and continuation point explicit.",
	"LP-03: check the current step and its direct prerequisites before dispatch; the assistant owns missing inputs and records a concrete read or repair action instead of rejecting the request.",
	"LP-04: keep source tests, offline checks, model responses, real tool operations, artifacts and client acceptance as separate evidence layers; update the state when a real terminal fact arrives.",
	"LP-05/06: a repeated failure only gets another attempt after a relevant input, repair or evidence change; reconcile unknown operations first and preserve the original issue, timing, budget and failure history.",
	"LP-07/08: every review or recovery conclusion must cite the original requirement and evidence, state good/needs_improvement/bad/insufficient_evidence, and name one owner, deadline, verification and return point.",
	"LP-09/10: detail only the current step and at most the next three; do not reset identity, budget or elapsed time by re-planning, and do not create a new loop when the smallest next action is already known.",
	"Maintain the root 团队AI测试.md after each real terminal, failure or blocked outcome: fixed parent/node/round identities, first failure and downstream blocked nodes, original evidence, unknowns, actual model/tool increments, reuse and business signoffs. Deduplicate real executions, retain prior failures and publish through the existing authorized project-document and accepted-context path; missing inputs stay assistant-owned, never invented.",
	"Before the existing hourly expert patrol, provide the versioned test ledger, node and adjacent-node failure concentration, prior recommendations/adoption and open regressions. Two real failures at one node or three failed rounds in the last five near adjacent nodes of one parent stage require local review of higher-level contract/state conflicts and a smallest discriminating regression; this adds no paid call, authority, completion credit or full-workflow retry.",
	"Keep the existing four-hour stagnation review. If trustworthy stage evidence shows five hours without identifiable progress, use the existing expert review/help authority for a second decomposition of only the stuck task into two to four verifiable steps; retain its parent ID, elapsed time, budget and failure episode. Missing timing coverage stays unknown, not a manufactured five-hour trigger.",
}

// This text is appended to the actual assistant planner and role requests.
// Keep it separate from the role-result schema so historical responses remain
// decodable and ordinary direct-model traffic remains unchanged.
const teamAssistantLinearProgressInstructionBase = `Use the stable original goal, acceptance ID and parent checkpoint as the identity of work. Select one current observable delivery and produce the smallest executable next task; detail only that task and at most the next three. Each task must name the exact loaded inputs, scope, execution owner, receiver, independent verifier, deadline, recovery condition and continuation point. Missing material is an assistant-owned gap with a concrete read or repair action, not a reason to reject the request.
Separate source tests, offline checks, model responses, real role-tool operations, artifacts and client acceptance in progress statements. A result, ACK, HTTP success, commit or heartbeat is not semantic acceptance by itself. Preserve the first-start time, parent identity, failures, unknown operations, budget and acceptance conditions across replans. Reconcile an unknown operation before sending another side effect. Retry only the smallest affected step after a relevant input, repair or new evidence changes; do not replay a whole workflow or reset its clock. Every review or recovery conclusion cites the original requirement and evidence, gives a good/needs_improvement/bad/insufficient_evidence assessment, and records one owner, deadline, verification and return point. When the next action is known, continue it instead of opening another planning or archival loop.`

const teamAssistantLinearProgressInstructionV1 = "team-assistant-linear-progress/v1:\n" + teamAssistantLinearProgressInstructionBase
const teamAssistantLinearProgressInstructionV2 = "team-assistant-linear-progress/v2:\n" + teamAssistantLinearProgressInstructionBase + `
The assistant owns the root 团队AI测试.md. After each actual terminal/failure/blocked outcome, update its fixed parent/node/round path, first failure, downstream blocked nodes, cause/evidence/unknowns, affected-input reuse, real model/tool increments and verified business signoffs through the existing authorized project-document workflow. Preserve prior records and concurrent edits; do not claim a write or sync without its receipt. Deduplicate actual executions rather than status reads, and never count downstream blockage as another failure. Before the existing hourly expert patrol, provide the ledger's accepted receipt/version, per-node and adjacent-node failure concentration, previous expert conclusions, adoption decisions and unresolved regression evidence. Missing or invalid ledger/evidence is an assistant-owned restore/read action, not a reason to stop independent safe work or fabricate zero counts.
Two actual failures at one fixed node, or three failed rounds among the last five at adjacent nodes in one stable parent stage, require a local higher-level conflict review even if error messages differ. Check contradictory pre/postconditions, competing state authorities, successful work rejected by observation, version-only invalidation, stale snapshots, incompatible authorization/resume lifetimes and dependency cycles. Record competing hypotheses, evidence and counterevidence, the smallest discriminating regression, owner/deadline and exact resume node; experts' suggestions are pending until actually adopted and verified. These diagnostic triggers add no new paid calls, quotas, release gates or permissions; preserve the existing hourly patrol/help limits and do not restart completed work.
Keep the existing four-hour stagnation review. When trustworthy original stage evidence shows five hours without identifiable progress, request a second expert decomposition under the existing patrol/help authorization, not a new scheduler or quota. Split only the current stuck task into two to four verifiable steps, each with inputs, result, owner, test, deadline and return point. Retain the same parent identity, original elapsed time, budget and failure episode; do not recreate completed work or reset the clock with a document edit or new task ID. Reuse a completed expert decomposition for the same unchanged episode instead of requesting it every hour. A heartbeat, run creation time, raw activity or a bounded partial one-hour snapshot does not prove the five-hour condition: record time_evidence_missing and collect the missing original progress/pause evidence. A rule in this request is not proof that an automatic five-hour timer or persistent episode detector exists.`

var teamAssistantLinearProgressRules = append(append([]string(nil), teamAssistantLinearProgressRulesV2[:8]...), "Every actual task strictly over six hours without a verifiable task result, including no first result, has one durable task-lineage/result-anchor review episode. Review current plus up to five frozen nearest tasks through the existing expert lane, decide split/keep/evidence-insufficient, and persist assistant disposition and actual implementation separately. Retry, version, other-role activity, review or pause never resets the clock. Expert tasks cannot recursively dispatch experts; OFF/paused episodes remain deferred.")
var teamAssistantLinearProgressInstruction = strings.Replace(strings.Split(teamAssistantLinearProgressInstructionV2, "\nKeep the existing four-hour stagnation review.")[0], "team-assistant-linear-progress/v2:", "team-assistant-linear-progress/v3:", 1) + "\n" + teamAssistantLinearProgressRules[8]

func teamAssistantFrozenProgressInstruction(contract TeamRoleContract) (string, error) {
	var rules []string
	switch contract.ProgressPolicyVersion {
	case teamAssistantLinearProgressPolicyVersion:
		rules = teamAssistantLinearProgressRules
	case teamAssistantLinearProgressPolicyV2:
		rules = teamAssistantLinearProgressRulesV2
	case teamAssistantLinearProgressPolicyV1:
		rules = teamAssistantLinearProgressRules[:6]
	case "":
	default:
		return "", teamProtocolError("team_progress_policy_unavailable", 409, "the frozen progress policy is unavailable")
	}
	if len(rules) != len(contract.ProgressRules) {
		return "", teamProtocolError("team_progress_policy_unavailable", 409, "the frozen progress policy rules do not match")
	}
	for i := range rules {
		if rules[i] != contract.ProgressRules[i] {
			return "", teamProtocolError("team_progress_policy_unavailable", 409, "the frozen progress policy rules do not match")
		}
	}
	if contract.ProgressPolicyVersion == teamAssistantLinearProgressPolicyVersion {
		return teamAssistantLinearProgressInstruction, nil
	}
	if contract.ProgressPolicyVersion == teamAssistantLinearProgressPolicyV2 {
		return teamAssistantLinearProgressInstructionV2, nil
	}
	// The prior request path also supplied v1 to bundles predating the additive
	// field. Keep that behavior without silently upgrading frozen work to v2.
	return teamAssistantLinearProgressInstructionV1, nil
}

func applyTeamAssistantLinearProgressContract(contract *TeamRoleContract) {
	if contract == nil || contract.RoleKey != model.TeamRoleAssistant {
		return
	}
	contract.ProgressPolicyVersion = teamAssistantLinearProgressPolicyVersion
	contract.ProgressRules = append([]string(nil), teamAssistantLinearProgressRules...)
}
