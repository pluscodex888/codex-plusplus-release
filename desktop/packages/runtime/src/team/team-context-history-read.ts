import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamDigest, TeamContextError, TEAM_HISTORY_BYTE_BUDGET } from "./team-context-protocol";
import type { TeamContextReceipt } from "./team-context-store";
import { typedTeamClient } from "./team-control-client";
import { TEAM_CONTROL_BODY_LIMIT, type TeamControlTransport } from "./team-control-protocol";

/** Read the server's actual immutable serialization, rather than predicting
 * Go JSON escaping in JavaScript. A read receipt is never native apply proof. */
export async function readTeamContextHistory(input: {
  transport: TeamControlTransport; receipt: TeamContextReceipt;
  expectedHistoryRaw: string; assertScope(): void; signal?: AbortSignal;
}): Promise<string> {
  const receipt = structuredClone(input.receipt), expected = historyIdentity(input.expectedHistoryRaw);
  if ([receipt.project_id, receipt.context_receipt_id, receipt.snapshot_id].some(id => typeof id !== "string" || !/^[a-f0-9]{32}$/.test(id))
    || receipt.snapshot_id !== receipt.context_receipt_id || typeof receipt.workspace_epoch !== "string" || !receipt.workspace_epoch
    || !Number.isSafeInteger(receipt.context_revision) || receipt.context_revision < 1
    || !Number.isSafeInteger(receipt.history_bytes) || receipt.history_bytes < 0 || receipt.history_bytes > TEAM_HISTORY_BYTE_BUDGET) throw failure("team_context_history_receipt_mismatch");
  teamDigest(receipt.digest);
  const check = () => { input.assertScope(); input.signal?.throwIfAborted(); };
  check();
  const guardedTransport: TeamControlTransport = { teamContextCapabilities: () => input.transport.teamContextCapabilities(),
    teamControl(request, signal) { check(); return input.transport.teamControl(request, signal); } };
  const response = await typedTeamClient(guardedTransport)("context_receipt_read", undefined,
    { contextReceiptId: receipt.context_receipt_id }, input.signal);
  check();
  if (response.status !== 200) throw failure("team_context_history_read_failed");
  if (response.body.byteLength > TEAM_CONTROL_BODY_LIMIT) throw failure("team_control_response_too_large");
  let historyRaw: string | undefined;
  const root = parseTeamJSON(new TextDecoder("utf8", { fatal: true }).decode(response.body), (path, raw) => {
    if (path.length === 2 && path[0] === "data" && path[1] === "history") historyRaw = raw;
  }) as Record<string, unknown>;
  const data = root?.data as Record<string, unknown> | undefined;
  if (root?.success !== true || !data || Array.isArray(data) || typeof data !== "object"
    || historyRaw === undefined) throw failure("team_context_history_response_invalid");
  for (const key of RECEIPT_KEYS) if (data[key] !== receipt[key]) throw failure("team_context_history_receipt_mismatch");
  if (receipt.snapshot_id !== receipt.context_receipt_id || !Number.isSafeInteger(receipt.history_bytes)
    || Buffer.byteLength(historyRaw) !== receipt.history_bytes || teamBytesDigest(historyRaw) !== data.history_digest
    || historyIdentity(historyRaw) !== expected) throw failure("team_context_history_mismatch");
  check();
  return historyRaw;
}

/** Structural equality plus exact numeric tokens: JSON.parse alone would
 * equate different integers beyond 2^53. Go RawMessage preserves these tokens.
 * Strings may differ in wire escaping, but IDs, opaque values and order cannot. */
function historyIdentity(raw: string): string {
  if (typeof raw !== "string" || Buffer.byteLength(raw) > TEAM_HISTORY_BYTE_BUDGET) throw failure("team_history_too_large");
  const numbers: Array<[string, string]> = [];
  const items = parseTeamJSON(raw, (path, token) => {
    if (/^-?[0-9]/.test(token)) numbers.push([JSON.stringify(path), token]);
  });
  if (!Array.isArray(items) || items.some(item => item === null || typeof item !== "object" || Array.isArray(item))) throw failure("team_history_invalid");
  numbers.sort((a, b) => a[0].localeCompare(b[0]));
  return canonicalJSON([items, numbers]);
}
const RECEIPT_KEYS = ["project_id", "context_receipt_id", "snapshot_id", "context_revision", "digest", "workspace_epoch", "history_bytes"] as const;
function failure(code: string): TeamContextError { return new TeamContextError(code, code, 409); }
