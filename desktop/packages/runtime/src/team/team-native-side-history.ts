import { parseTeamJSON, teamBytesDigest, teamIdentifier } from "./team-context-protocol";
import type { NativeSideReceipt } from "./team-native-side-coordinator";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import type { TeamSideHistoryPage, TeamSideHistoryRequest } from "./team-side-history-contract";

export interface TeamNativeSideHistoryPorts {
  ownerScope(): Promise<TeamOwnerScopeSnapshot>;
  assertScope(scope: TeamOwnerScopeSnapshot): void;
  readPage(scope: TeamOwnerScopeSnapshot, threadId: string, before?: number): {
    records: Array<NativeSideReceipt & { inputRaw: string }>; olderThan: number | null;
  };
}
/** Only reads the journal. Opening history cannot execute, recover, resend or
 * change an admission. The caller must bind visibility to the actual window. */
export async function readTeamNativeSideHistory(
  ports: TeamNativeSideHistoryPorts, request: TeamSideHistoryRequest, isViewCurrent: () => boolean,
): Promise<TeamSideHistoryPage> {
  const threadId = teamIdentifier(request.threadId), before = request.before;
  if (before !== undefined && (!Number.isSafeInteger(before) || before <= 0)) throw new Error("team_side_history_cursor_invalid");
  if (!isViewCurrent()) throw new Error("team_side_history_view_changed");
  const scope = await ports.ownerScope(); ports.assertScope(scope);
  if (!isViewCurrent()) throw new Error("team_side_history_view_changed");
  const page = ports.readPage(scope, threadId, before);
  const ids = new Set<string>(); let previous = 0;
  const items = page.records.map(row => {
    if (row.accountScope !== scope.accountScope || row.threadId !== threadId || !Number.isSafeInteger(row.admissionSequence)
      || row.admissionSequence <= previous || before !== undefined && row.admissionSequence >= before || ids.has(row.clientTurnId)
      || !["queued", "dispatching", "accepted", "completed", "failed", "needs_recovery"].includes(row.state)) {
      throw new Error("team_side_history_identity_invalid");
    }
    previous = row.admissionSequence; ids.add(row.clientTurnId);
    const input = parseTeamJSON(row.inputRaw);
    if (!Array.isArray(input)) throw new Error("team_side_history_input_invalid");
    const completed = row.state === "completed";
    if (completed && (row.completionScope !== "turn" || typeof row.reply !== "string" || !row.reply.trim() || teamBytesDigest(row.reply) !== row.replyDigest)) {
      throw new Error("team_side_history_reply_invalid");
    }
    return { id: row.clientTurnId, sequence: row.admissionSequence, nativeTurnId: row.nativeTurnId,
      userMessageId: row.userMessageId, assistantMessageId: row.assistantMessageId, state: row.state, input,
      ...(completed ? { reply: row.reply } : {}),
      ...(row.failureCode && /^[a-z][a-z0-9_]{0,95}$/.test(row.failureCode) ? { failureCode: row.failureCode } : {}) };
  });
  if (page.olderThan !== null && (items.length === 0 || page.olderThan !== items[0].sequence)) throw new Error("team_side_history_cursor_invalid");
  ports.assertScope(scope);
  if (!isViewCurrent()) throw new Error("team_side_history_view_changed");
  return { threadId, items, olderThan: page.olderThan };
}
