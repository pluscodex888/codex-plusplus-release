import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { teamBudgetRequestCanonicalDigest, teamBudgetRequestPayload } from "./team-budget-request-evidence";
import { TEAM_CLI_FINGERPRINTS, WINDOWS_TEAM_SCHEMA_FINGERPRINT } from "./codex-team-agent-adapter";

const emptySkills = "<skills_instructions>\n## Orchestrator skills update\nNo orchestrator skills are currently available.\n</skills_instructions>";
function fail(): never { throw Error("team_budget_resume_projection_changed"); }
export function teamBudgetResumeAppendCount(fingerprintId: string): 0 | 1 {
  if (!TEAM_CLI_FINGERPRINTS.some(profile => profile.fingerprintId === fingerprintId)) fail();
  if (fingerprintId === "chatgpt-26.1007.9446") return 0;
  if (fingerprintId === WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId) return 1;
  return fail();
}
function object(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value)) fail(); return value as Record<string, unknown>;
}
function sameExcept(a: Record<string, unknown>, b: Record<string, unknown>, allowed: readonly string[]): void {
  const remove = (value: Record<string, unknown>) => Object.fromEntries(Object.entries(value).filter(([key]) => !allowed.includes(key)));
  if (canonicalJSON(remove(a)) !== canonicalJSON(remove(b))) fail();
}

/** Exact native captures: 7940 appends one skills message; 9446 appends none.
 * Both preserve the original payload and change only current-turn metadata. */
export function validateTeamBudgetResumeProjection(input: {
  originalPayloadRaw: string; resumedBodyRaw: string; nativeThreadId: string; nativeTurnId: string;
  nativeTurnHistoryRaw: string; turnStartedAtMs: number; observedAtMs: number; fingerprintId: string;
}): { oldClientCanonicalDigest: string; newClientCanonicalDigest: string; payloadSha256: string; appendedItemSha256: string } {
  const currentEmpty = teamBudgetResumeAppendCount(input.fingerprintId) === 0;
  if (input.nativeThreadId === input.nativeTurnId
    || !/^[a-f0-9-]{36}$/.test(input.nativeThreadId) || !/^[a-f0-9-]{36}$/.test(input.nativeTurnId)
    || !Number.isSafeInteger(input.turnStartedAtMs) || !Number.isSafeInteger(input.observedAtMs)
    || input.turnStartedAtMs <= 0 || input.observedAtMs < input.turnStartedAtMs) fail();
  const old = object(parseTeamJSON(input.originalPayloadRaw)), payloadRaw = teamBudgetRequestPayload(input.resumedBodyRaw), next = object(parseTeamJSON(payloadRaw));
  sameExcept(old, next, ["input", "client_metadata"]);
  if (!Array.isArray(old.input) || !Array.isArray(next.input) || next.input.length !== old.input.length + (currentEmpty ? 0 : 1)
    || old.input.some((item, i) => canonicalJSON(item) !== canonicalJSON((next.input as unknown[])[i]))) fail();
  const native = parseTeamJSON(input.nativeTurnHistoryRaw);
  if (!Array.isArray(native) || native.length !== (currentEmpty ? 0 : 1)) fail();
  const added = currentEmpty ? [] : object(next.input.at(-1));
  if (!currentEmpty) {
  const message = added as Record<string, unknown>;
  if (Object.keys(message).sort().join(",") !== "content,id,role,type" || message.type !== "message" || message.role !== "developer"
    || typeof message.id !== "string" || !/^msg_[a-f0-9-]{36}$/.test(message.id)
    || canonicalJSON(message.content) !== canonicalJSON([{ type: "input_text", text: emptySkills }])) fail();
  const { internal_chat_message_metadata_passthrough: internal, ...nativeMessage } = object(native[0]);
  const metadata = object(internal);
  if (Object.keys(metadata).sort().join(",") !== "content_item_kinds,create_time,turn_id" || metadata.turn_id !== input.nativeTurnId
    || typeof metadata.create_time !== "number" || !Number.isFinite(metadata.create_time)
    || metadata.create_time * 1000 < input.turnStartedAtMs || metadata.create_time * 1000 > input.observedAtMs
    || canonicalJSON(metadata.content_item_kinds) !== '["orchestrator_skills.instructions"]'
    || canonicalJSON(nativeMessage) !== canonicalJSON(added)) fail();
  }
  const before = object(old.client_metadata), after = object(next.client_metadata);
  sameExcept(before, after, ["turn_id", "root_turn_id", "x-codex-turn-metadata"]);
  if (after.turn_id !== input.nativeTurnId || after.root_turn_id !== input.nativeTurnId
    || before.turn_id === input.nativeTurnId || after.session_id !== input.nativeThreadId || after.thread_id !== input.nativeThreadId) fail();
  const oldTurn = object(parseTeamJSON(String(before["x-codex-turn-metadata"]))), newTurn = object(parseTeamJSON(String(after["x-codex-turn-metadata"])));
  sameExcept(oldTurn, newTurn, ["turn_id", "root_turn_id", "turn_started_at_unix_ms"]);
  if (newTurn.turn_id !== input.nativeTurnId || newTurn.root_turn_id !== input.nativeTurnId
    || newTurn.session_id !== input.nativeThreadId || newTurn.thread_id !== input.nativeThreadId
    || !Number.isSafeInteger(newTurn.turn_started_at_unix_ms) || Number(newTurn.turn_started_at_unix_ms) < input.turnStartedAtMs
    || Number(newTurn.turn_started_at_unix_ms) > input.observedAtMs) fail();
  return { oldClientCanonicalDigest: teamBudgetRequestCanonicalDigest(input.originalPayloadRaw), newClientCanonicalDigest: teamBudgetRequestCanonicalDigest(payloadRaw),
    payloadSha256: teamBytesDigest(payloadRaw), appendedItemSha256: teamBytesDigest(canonicalJSON(added)) };
}
