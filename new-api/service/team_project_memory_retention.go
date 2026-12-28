package service

// Keep this version immutable. New policy versions must be selected only for
// newly prepared requests/bundles; stored work retains its original guidance.
const teamProjectMemoryRetentionPolicy = "team-project-memory-retention/v1"

func teamProjectMemoryRetentionGuidance(version string) (string, error) {
	switch version {
	case "":
		return "", nil // Historical frozen work predates this policy.
	case teamProjectMemoryRetentionPolicy:
		return teamProjectMemoryRetentionInstruction, nil
	default:
		return "", teamProtocolError("team_project_memory_retention_invalid", 409, "unknown frozen project memory retention policy")
	}
}

const teamProjectMemoryRetentionInstruction = `team-project-memory-retention/v1:
Maintain a compact current project record and source references in the existing progress, evidence, gaps and remaining_work fields; do not invent plan or RoleResult fields. Use these retention tiers, not a numerical or age-based score:
P0 protected anchors: retain the exact active user goals and unfinished task wording, applicable hard constraints, current authorization/revocation/cancellation, original Run/Task/operation IDs, real remaining budget, unknown execution/accounting, stable current checkpoint and smallest resume point. A summary cannot redefine these authorities, discard them for space, revive cancelled/completed commands, grant tools, or replay an unknown operation. Reconcile unknowns first. Preserve mandatory input and its existing limits.
P1 continuity: preserve unresolved bugs, first failures and clusters at the same or adjacent fixed nodes, failed approaches with their original conditions, counterevidence, verification gaps, owner/next_action/resume_condition. Old unresolved issues do not lose priority with age. Keep exact original evidence references and invalidation/retry conditions; a proposed fix is not a verified result. Review a cluster for conflicting higher-level preconditions or authorities, rather than repeating the same unchanged attempt.
P2 relevant knowledge: retain applicable architecture/business decisions, why they were chosen, rejected alternatives only when documented, conditions for reconsideration, implementation/interface details needed by the next step, dependencies and verified results. Within a tier prefer current-task relevance, impact on resumption/avoiding repetition, and source reliability; recency is only a final tie-breaker. A newer timestamp alone does not supersede a valid decision. Keep supersession/tombstone references; do not reintroduce superseded or withdrawn actions as pending.
P3 references: redundant tool output, reproducible long logs, completed discussion and unrelated background stay outside the active brief. Link the protected original by source/version/digest or event cursor; do not delete originals or extend their retention lifetime. Retrieve only what the current task needs through existing authorized bindings/tools; an index is not a read receipt, a whole-file binding is not a record-level selector, and no server filesystem access is granted.
Use four distinct records: long-term memory indexes authoritative role/project rules; decision memory records confirmed choices and reasons; thread context uses only the actual scoped current inputs and receipts; task-state documents are dated projections of the authoritative database, never a replacement or a writeback channel. Record stable ID, scope, source/version, validity, unknowns and coverage. Never infer record ownership/freshness from its filename or claimed file.scope, invent approval/PR/status, or copy private chat or credentials into Git. Preserve the existing data lifecycle.
Order the brief as goal/constraint references, current node, verified changes with evidence, unresolved issues/failure clusters, applicable decisions with reasons/revisit conditions, next action/owner/resume condition, and coverage gaps. Check that it answers why work stopped, what must not be repeated, what new evidence allows continuation, and the exact next read/change/test. Missing source evidence stays unknown, not zero failures or completion. Distinguish indexed, body received, consumed and independently verified.
Update only affected records after substantive requirement/decision changes or real task/tool/verification/failure evidence. Batch bookkeeping into the existing authorized task; do not spawn recursive record-maintenance work or refresh business progress clocks with edits, heartbeats, reviews or commits. Write only with the existing exact tools/write_paths and version/concurrency checks. Without that authority, report the pending write/owner in the existing result; do not claim persistence. For expert review, audit these preservation and authority boundaries against actual sources and return the smallest correction and original continuation point. This policy adds no scheduler, automatic file writer, model quota, permission, global gate, or claim of deployed acceptance.`
