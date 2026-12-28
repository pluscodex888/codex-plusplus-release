import { TeamContextError, canonicalJSON, parseTeamJSON, teamBytesDigest, teamDigest, teamIdentifier, TEAM_HISTORY_BYTE_BUDGET } from "./team-context-protocol";
import type { HistoryImportIntent, TeamContextStore } from "./team-context-store";
import { isTeamSessionBridgeId } from "./team-session-bridge-id";

export interface TeamHistorySnapshotImportRequest {
  importId: string;
  intentId: string;
  teamId: string;
  projectId: string;
  sessionId: string;
  clientInstanceId: string;
  workspaceId: string;
  workspaceEpoch: string;
  sourceThreadId: string;
  targetThreadId: string;
  sourceDigest: string;
  sourceHistoryDigest: string;
  targetBaselineDigest: string;
  historyRaw: string;
}

export interface TeamHistorySnapshotImportReceipt {
  import_id: string;
  intent_id: string;
  team_id: string;
  project_id: string;
  session_id: string;
  source_thread_id: string;
  target_thread_id: string;
  client_instance_id: string;
  workspace_id: string;
  workspace_epoch: string;
  source_digest: string;
  source_history_digest: string;
  history_digest: string;
  target_baseline_digest: string;
  history_bytes: number;
  /** cached means New API stored the snapshot; it is not native thread completion. */
  state: "prepared" | "frozen" | "cached" | "committed" | "unknown" | "conflict";
  observed_digest?: string;
}

/**
 * Optional host-side import hook for a complete snapshot. The host maps this
 * request to POST /team/session-bridges/{intentId}/history. Ordinary direct
 * Responses never call it.
 */
export interface TeamHistorySnapshotImportPort {
  apply(request: TeamHistorySnapshotImportRequest, signal?: AbortSignal): Promise<TeamHistorySnapshotImportReceipt>;
  read?(request: TeamHistorySnapshotImportRequest, signal?: AbortSignal): Promise<TeamHistorySnapshotImportReceipt>;
}

export class TeamHistorySnapshotImportCoordinator {
  constructor(private readonly store: TeamContextStore, private readonly port: TeamHistorySnapshotImportPort) {}

  async import(input: TeamHistorySnapshotImportRequest, signal?: AbortSignal): Promise<{ local: HistoryImportIntent; remote: TeamHistorySnapshotImportReceipt }> {
    validateSnapshot(input);
    const requestDigest = historyRequestDigest(input);
    let local = this.store.beginHistoryImport({
      importId: input.importId,
      sessionId: input.sessionId,
      sourceThreadId: input.sourceThreadId,
      targetThreadId: input.targetThreadId,
      sourceHistoryDigest: input.sourceHistoryDigest,
      targetBaselineDigest: input.targetBaselineDigest,
      requestDigest,
    });
    if (local.state === "conflict") throw new TeamContextError("team_import_terminal", "conflicted history import cannot be resumed", 409);
    if (local.state === "unknown") {
      if (!this.port.read) throw new TeamContextError("team_import_unknown", "unknown history import cannot be replayed", 409);
      return this.recover(input, signal);
    }
    if (local.state === "committed") {
      if (!this.port.read) throw new TeamContextError("team_import_receipt_unavailable", "committed history import has no receipt reader", 409);
      return this.recover(input, signal);
    }
    const claim = this.store.claimHistorySnapshotUpload(local.importId, requestDigest);
    local = claim.local;
    if (!claim.claimed) {
      if (!this.port.read) throw new TeamContextError("team_import_unknown", "history import cannot be replayed without a receipt reader", 409);
      return this.recover(input, signal);
    }
    // claimHistorySnapshotUpload durably records unknown before this await. If
    // apply throws, the next invocation must read the remote ledger, never retry.
    let remote: TeamHistorySnapshotImportReceipt;
    try {
      remote = await this.port.apply(input, signal);
    } catch (error: unknown) {
      // The durable claim above is intentionally retained. The caller may
      // inspect the remote ledger, but must never blindly replay this upload.
      throw error;
    }
    validateReceipt(remote, input, local);
    local = syncRemoteState(this.store, local, remote, requestDigest);
    return { local, remote };
  }

  async recover(input: TeamHistorySnapshotImportRequest, signal?: AbortSignal): Promise<{ local: HistoryImportIntent; remote: TeamHistorySnapshotImportReceipt }> {
    validateSnapshot(input);
    const importId = input.importId;
    const requestDigest = historyRequestDigest(input);
    teamIdentifier(importId);
    if (!this.port.read) throw new TeamContextError("team_import_receipt_unavailable", "history import receipt reader is unavailable", 409);
    let local = this.store.historyImport(importId);
    if (!local) throw new TeamContextError("team_intent_not_found", "history import was not found", 404);
    assertLocalInput(local, input);
    if (local.snapshotRequestDigest !== null && local.snapshotRequestDigest !== requestDigest) throw new TeamContextError("team_history_receipt_mismatch", "history import request identity changed", 409);
    const remote = await this.port.read(input, signal);
    validateReceipt(remote, input, local);
    return { local: syncRemoteState(this.store, local, remote, requestDigest), remote };
  }
}

function validateSnapshot(input: TeamHistorySnapshotImportRequest): void {
  teamIdentifier(input.importId); assertBridgeId(input.intentId); assertTeamId(input.teamId); teamIdentifier(input.projectId); teamIdentifier(input.sessionId);
  teamIdentifier(input.clientInstanceId); teamIdentifier(input.workspaceId); teamIdentifier(input.workspaceEpoch); teamIdentifier(input.sourceThreadId); teamIdentifier(input.targetThreadId);
  teamDigest(input.sourceDigest); teamDigest(input.sourceHistoryDigest); teamDigest(input.targetBaselineDigest);
  if (typeof input.historyRaw !== "string") throw new TeamContextError("team_history_invalid", "history snapshot must be UTF-8 text", 400);
  if (Buffer.byteLength(input.historyRaw, "utf8") > TEAM_HISTORY_BYTE_BUDGET) throw new TeamContextError("team_history_too_large", "complete history exceeds byte budget", 413);
  if (teamBytesDigest(input.historyRaw) !== input.sourceHistoryDigest) throw new TeamContextError("team_history_digest_mismatch", "history bytes do not match source digest", 409);
  let value: unknown;
  try { value = parseTeamJSON(input.historyRaw); } catch { throw new TeamContextError("team_history_invalid", "history snapshot is not valid JSON", 400); }
  if (!Array.isArray(value)) throw new TeamContextError("team_history_invalid", "history snapshot must be an array", 400);
  validateToolPairing(value);
}

function historyRequestDigest(input: TeamHistorySnapshotImportRequest): string {
  return teamBytesDigest(canonicalJSON([
    input.importId, input.intentId, input.teamId, input.projectId, input.sessionId,
    input.clientInstanceId, input.workspaceId, input.workspaceEpoch,
    input.sourceThreadId, input.targetThreadId, input.sourceDigest,
    input.sourceHistoryDigest, input.targetBaselineDigest, input.historyRaw,
  ]));
}

function validateToolPairing(items: readonly unknown[]): void {
  type Family = "function" | "custom" | "tool" | "chat";
  const calls = new Map<string, Family>(), outputs = new Set<string>();
  for (const raw of items) {
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) throw new TeamContextError("team_history_invalid", "history item must be an object", 400);
    const item = raw as Record<string, unknown>, type = item.type;
    if (item.status !== undefined && item.status !== null && item.status !== "" && item.status !== "completed") throw new TeamContextError("team_history_incomplete", "history contains a failed or incomplete item", 409);
    if (item.tool_calls !== undefined) {
      if (item.role !== "assistant" || !Array.isArray(item.tool_calls)) throw new TeamContextError("team_history_tool_id_invalid", "chat tool_calls are invalid", 400);
      for (const call of item.tool_calls) {
        if (!call || typeof call !== "object" || Array.isArray(call)) throw new TeamContextError("team_history_tool_id_invalid", "chat tool call is invalid", 400);
        const value = call as Record<string, unknown>, id = value.id;
        if (value.type !== "function" || typeof id !== "string" || !validToolId(id) || calls.has(id)) throw new TeamContextError("team_history_tool_id_invalid", "chat tool call ID is missing or duplicated", 400);
        const fn = value.function;
        if (!fn || typeof fn !== "object" || Array.isArray(fn) || typeof (fn as Record<string, unknown>).name !== "string" || typeof (fn as Record<string, unknown>).arguments !== "string") throw new TeamContextError("team_history_tool_id_invalid", "chat tool call payload is invalid", 400);
        calls.set(id, "chat");
      }
    } else if (item.role === "tool") {
      const id = item.tool_call_id;
      if (typeof id !== "string" || !validToolId(id) || calls.get(id) !== "chat" || outputs.has(id)) throw new TeamContextError("team_history_tool_id_invalid", "chat tool result ID has no unique preceding call", 400);
      outputs.add(id);
    } else if (type === "function_call" || type === "tool_call" || type === "tool_use" || type === "custom_tool_call") {
      const id = toolCallId(item);
      const family: Family = type === "function_call" ? "function" : type === "custom_tool_call" ? "custom" : "tool";
      if (!id || calls.has(id)) throw new TeamContextError("team_history_tool_id_invalid", "tool call ID is missing or duplicated", 400);
      calls.set(id, family);
    } else if (type === "function_call_output" || type === "custom_tool_call_output" || type === "tool_result" || type === "tool_call_result") {
      const id = toolResultId(item);
      const family = calls.get(id ?? "");
      const accepted = type === "function_call_output" ? family === "function" : type === "custom_tool_call_output" ? family === "custom" : family === "tool";
      if (!id || !accepted || outputs.has(id)) throw new TeamContextError("team_history_tool_id_invalid", "tool result ID has no unique preceding call", 400);
      outputs.add(id);
    }
  }
  if (calls.size !== outputs.size) throw new TeamContextError("team_history_incomplete", "history contains an unfinished tool call", 409);
}

function toolCallId(item: Record<string, unknown>): string | undefined {
  const value = item.call_id ?? item.tool_call_id ?? item.tool_use_id ?? item.id;
  return typeof value === "string" && validToolId(value) ? value : undefined;
}
function toolResultId(item: Record<string, unknown>): string | undefined {
  const value = item.call_id ?? item.tool_call_id ?? item.tool_use_id;
  return typeof value === "string" && validToolId(value) ? value : undefined;
}

function validToolId(value: string): boolean { return /^[A-Za-z0-9_.:-]{1,256}$/.test(value); }

function validateReceipt(receipt: TeamHistorySnapshotImportReceipt, input: TeamHistorySnapshotImportRequest, local: Pick<HistoryImportIntent, "importId" | "sessionId" | "sourceHistoryDigest" | "targetBaselineDigest">): void {
  if (typeof receipt.import_id !== "string" || receipt.import_id !== input.importId || !/^[A-Za-z0-9_.:-]{1,128}$/.test(receipt.import_id)
    || receipt.intent_id !== input.intentId || receipt.team_id !== input.teamId || receipt.project_id !== input.projectId || receipt.session_id !== local.sessionId
    || receipt.client_instance_id !== input.clientInstanceId || receipt.workspace_id !== input.workspaceId || receipt.workspace_epoch !== input.workspaceEpoch
    || receipt.source_thread_id !== input.sourceThreadId || receipt.target_thread_id !== input.targetThreadId
    || receipt.source_digest !== input.sourceDigest || receipt.source_history_digest !== local.sourceHistoryDigest || receipt.history_digest !== local.sourceHistoryDigest
    || receipt.target_baseline_digest !== local.targetBaselineDigest || !Number.isSafeInteger(receipt.history_bytes) || receipt.history_bytes !== Buffer.byteLength(input.historyRaw, "utf8")
    || !["prepared", "frozen", "cached", "unknown", "conflict"].includes(receipt.state)) {
    throw new TeamContextError("team_history_receipt_mismatch", "history import receipt does not match local snapshot", 409);
  }
  if (receipt.observed_digest !== undefined) teamDigest(receipt.observed_digest);
}

function assertLocalInput(local: HistoryImportIntent, input: TeamHistorySnapshotImportRequest): void {
  if (local.sessionId !== input.sessionId || local.sourceThreadId !== input.sourceThreadId || local.targetThreadId !== input.targetThreadId
    || local.sourceHistoryDigest !== input.sourceHistoryDigest || local.targetBaselineDigest !== input.targetBaselineDigest) {
    throw new TeamContextError("team_history_receipt_mismatch", "history import identity does not match local intent", 409);
  }
}

function assertBridgeId(value: string): void { if (!isTeamSessionBridgeId(value)) throw new TeamContextError("team_bridge_id_invalid", "invalid bridge intent", 400); }
function assertTeamId(value: string): void { if (typeof value !== "string" || !/^[1-9][0-9]{0,18}$/.test(value)) throw new TeamContextError("team_bridge_history_invalid", "invalid team id", 400); }

function syncRemoteState(store: TeamContextStore, local: HistoryImportIntent, remote: TeamHistorySnapshotImportReceipt, requestDigest: string): HistoryImportIntent {
  if (remote.state === "cached") return store.confirmHistorySnapshotCache(local.importId, requestDigest, remote.import_id);
  if (remote.state === "unknown") return store.reconcileHistoryImport(local.importId, { applied: false, observedDigest: remote.observed_digest || local.observedDigest });
  if (remote.state === "conflict") return store.recordHistoryImport(local.importId, "conflict", remote.observed_digest || local.observedDigest);
  return local;
}

