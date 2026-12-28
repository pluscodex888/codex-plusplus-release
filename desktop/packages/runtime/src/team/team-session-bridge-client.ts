import { typedTeamClient } from "./team-control-client";
import type { TeamControlTransport } from "./team-control-protocol";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import type { TeamHistorySnapshotImportReceipt, TeamHistorySnapshotImportRequest } from "./team-history-snapshot-import";
import { TEAM_HISTORY_BYTE_BUDGET } from "./team-context-protocol";
import { isTeamSessionBridgeId } from "./team-session-bridge-id";

const SHA256 = /^[a-f0-9]{64}$/;
const IDENTIFIER = /^[A-Za-z0-9_.:-]{1,128}$/;
const MODES = ["direct", "team"] as const;

export type TeamSessionMode = typeof MODES[number];
export interface TeamSessionBridgeRequest {
  intentKey: string; clientInstanceId: string; workspaceId: string; workspaceEpoch: string;
  projectId: string; teamId: string; sessionId: string; fromMode: TeamSessionMode; toMode: TeamSessionMode;
  sourceReceiptId: string; sourceDigest: string; historyDigest: string; targetBaselineDigest: string;
}
export interface TeamSessionBridgeReceipt {
  intent_id: string; intent_key: string; project_id: string; session_id: string;
  team_id: string; client_instance_id: string; workspace_id: string; workspace_epoch: string;
  from_mode: TeamSessionMode; to_mode: TeamSessionMode; source_receipt_id: string;
  source_digest: string; history_digest: string; target_baseline_digest: string;
  state: "prepared" | "committed" | "unknown" | "conflict";
  observed_digest?: string;
}

/**
 * The session bridge is deliberately a TeamControl action. The caller must
 * obtain the owner scope from the authenticated connection and re-check it
 * around every request; no Responses metadata is accepted as identity.
 */
export class TeamSessionBridgeClient {
  constructor(private readonly ports: {
    transport: () => TeamControlTransport;
    ownerScope: () => Promise<TeamOwnerScopeSnapshot>;
    assertOwnerScope: (scope: TeamOwnerScopeSnapshot) => void;
  }) {}

  async prepare(request: TeamSessionBridgeRequest, signal?: AbortSignal): Promise<TeamSessionBridgeReceipt> {
    validateBridgeRequest(request);
    const scope = await this.ports.ownerScope(); this.ports.assertOwnerScope(scope);
    const response = await this.invoke("session_bridge_prepare", bytes({
      intent_key: request.intentKey,
      client_instance_id: request.clientInstanceId,
      workspace_id: request.workspaceId,
      workspace_epoch: request.workspaceEpoch,
      project_id: request.projectId,
      team_id: request.teamId,
      session_id: request.sessionId,
      from_mode: request.fromMode,
      to_mode: request.toMode,
      source_receipt_id: request.sourceReceiptId,
      source_digest: request.sourceDigest,
      history_digest: request.historyDigest,
      target_baseline_digest: request.targetBaselineDigest,
    }), {}, signal);
    this.ports.assertOwnerScope(scope);
    return receipt(response);
  }

  async read(intentId: string, signal?: AbortSignal): Promise<TeamSessionBridgeReceipt> {
    assertBridgeId(intentId);
    const scope = await this.ports.ownerScope(); this.ports.assertOwnerScope(scope);
    const response = await this.invoke("session_bridge_read", undefined, { bridgeId: intentId }, signal);
    this.ports.assertOwnerScope(scope);
    return receipt(response);
  }

  async acknowledge(intentId: string, applied: boolean, observedDigest = "", signal?: AbortSignal): Promise<TeamSessionBridgeReceipt> {
    assertBridgeId(intentId);
    if ((applied && observedDigest === "") || observedDigest !== "" && !SHA256.test(observedDigest)) throw new Error("team_bridge_digest_invalid");
    const scope = await this.ports.ownerScope(); this.ports.assertOwnerScope(scope);
    const response = await this.invoke("session_bridge_ack", bytes({ applied, observed_digest: observedDigest }), { bridgeId: intentId }, signal);
    this.ports.assertOwnerScope(scope);
    return receipt(response);
  }

  /**
   * Upload one complete history snapshot for a prepared bridge. This stays on
   * TeamControl method 82 so direct and Windows sidecar transports share the
   * same authenticated owner scope and body budget. The history member is
   * inserted as its original JSON bytes; re-stringifying it would change the
   * digest used by the server.
   */
  async importHistory(request: TeamHistorySnapshotImportRequest, signal?: AbortSignal): Promise<TeamHistorySnapshotImportReceipt> {
    validateHistoryImportRequest(request);
    const scope = await this.ports.ownerScope(); this.ports.assertOwnerScope(scope);
    const response = await this.invoke("session_bridge_history_import", historyImportBody(request), { bridgeId: request.intentId }, signal);
    this.ports.assertOwnerScope(scope);
    return historyReceipt(response);
  }

  async readHistory(request: TeamHistorySnapshotImportRequest, signal?: AbortSignal): Promise<TeamHistorySnapshotImportReceipt> {
    validateHistoryImportRequest(request);
    const scope = await this.ports.ownerScope(); this.ports.assertOwnerScope(scope);
    const response = await this.invoke("session_bridge_history_read", undefined, { bridgeId: request.intentId }, signal);
    this.ports.assertOwnerScope(scope);
    return historyReceipt(response);
  }

  /** Explicit host adapter for TeamHistorySnapshotImportCoordinator. This is
   * never installed into ordinary direct Responses handling automatically. */
  historySnapshotPort(): { apply: (request: TeamHistorySnapshotImportRequest, signal?: AbortSignal) => Promise<TeamHistorySnapshotImportReceipt>; read: (request: TeamHistorySnapshotImportRequest, signal?: AbortSignal) => Promise<TeamHistorySnapshotImportReceipt> } {
    return {
      apply: (request, signal) => this.importHistory(request, signal),
      read: (request, signal) => this.readHistory(request, signal),
    };
  }

  private invoke(action: Parameters<ReturnType<typeof typedTeamClient>>[0], body: Uint8Array | undefined, selectors: Record<string, string>, signal?: AbortSignal) {
    return typedTeamClient(this.ports.transport())(action, body, selectors, signal);
  }
}

function bytes(value: unknown): Uint8Array { return new TextEncoder().encode(JSON.stringify(value)); }
function assertIdentifier(value: string, code = "team_bridge_identity_invalid"): void { if (typeof value !== "string" || !IDENTIFIER.test(value)) throw new Error(code); }
function assertBridgeId(value: string): void { if (!isTeamSessionBridgeId(value)) throw new Error("team_bridge_id_invalid"); }
function validateBridgeRequest(request: TeamSessionBridgeRequest): void {
  for (const value of [request.intentKey, request.clientInstanceId, request.workspaceId, request.workspaceEpoch, request.projectId, request.teamId, request.sessionId, request.sourceReceiptId]) assertIdentifier(value);
  if (!MODES.includes(request.fromMode) || !MODES.includes(request.toMode) || request.fromMode === request.toMode) throw new Error("team_bridge_mode_invalid");
  for (const value of [request.sourceDigest, request.historyDigest, request.targetBaselineDigest]) if (!SHA256.test(value)) throw new Error("team_bridge_digest_invalid");
}

function validateHistoryImportRequest(request: TeamHistorySnapshotImportRequest): void {
  assertBridgeId(request.intentId);
  for (const value of [request.importId, request.projectId, request.sessionId, request.clientInstanceId, request.workspaceId, request.workspaceEpoch, request.sourceThreadId, request.targetThreadId]) assertIdentifier(value);
  if (!/^[1-9][0-9]{0,18}$/.test(request.teamId)) throw new Error("team_bridge_identity_invalid");
  for (const value of [request.sourceDigest, request.sourceHistoryDigest, request.targetBaselineDigest]) if (!SHA256.test(value)) throw new Error("team_bridge_digest_invalid");
  if (typeof request.historyRaw !== "string" || Buffer.byteLength(request.historyRaw, "utf8") > TEAM_HISTORY_BYTE_BUDGET) throw new Error("team_history_invalid");
  try { if (!Array.isArray(JSON.parse(request.historyRaw))) throw new Error("not_array"); } catch { throw new Error("team_history_invalid"); }
}

function historyImportBody(request: TeamHistorySnapshotImportRequest): Uint8Array {
  const metadata = JSON.stringify({
    import_id: request.importId,
    team_id: request.teamId,
    project_id: request.projectId,
    session_id: request.sessionId,
    source_thread_id: request.sourceThreadId,
    target_thread_id: request.targetThreadId,
    client_instance_id: request.clientInstanceId,
    workspace_id: request.workspaceId,
    workspace_epoch: request.workspaceEpoch,
    source_digest: request.sourceDigest,
    source_history_digest: request.sourceHistoryDigest,
    history_digest: request.sourceHistoryDigest,
    target_baseline_digest: request.targetBaselineDigest,
  });
  return new TextEncoder().encode(metadata.slice(0, -1) + ',"history_raw":' + JSON.stringify(request.historyRaw) + "}");
}

function historyReceipt(response: { status: number; body: Uint8Array }): TeamHistorySnapshotImportReceipt {
  if (response.status < 200 || response.status >= 300) throw new Error(`team_session_bridge_history_http_${response.status}`);
  let root: unknown;
  try { root = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(response.body)); } catch { throw new Error("team_bridge_history_response_invalid"); }
  if (!root || typeof root !== "object" || Array.isArray(root) || (root as Record<string, unknown>).success !== true) throw new Error("team_bridge_history_response_invalid");
  const value = (root as Record<string, unknown>).data;
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("team_bridge_history_response_invalid");
  const data = value as Record<string, unknown>;
  for (const key of ["import_id", "intent_id", "team_id", "project_id", "session_id", "source_thread_id", "target_thread_id", "client_instance_id", "workspace_id", "workspace_epoch", "source_digest", "source_history_digest", "history_digest", "target_baseline_digest", "state"]) if (typeof data[key] !== "string") throw new Error("team_bridge_history_response_invalid");
  assertIdentifier(data.import_id as string); assertBridgeId(data.intent_id as string); if (!/^[1-9][0-9]{0,18}$/.test(data.team_id as string)) throw new Error("team_bridge_history_response_invalid"); assertIdentifier(data.project_id as string); assertIdentifier(data.session_id as string); assertIdentifier(data.source_thread_id as string); assertIdentifier(data.target_thread_id as string); assertIdentifier(data.client_instance_id as string); assertIdentifier(data.workspace_id as string); assertIdentifier(data.workspace_epoch as string);
  if (!SHA256.test(data.source_digest as string) || !SHA256.test(data.source_history_digest as string) || !SHA256.test(data.history_digest as string) || data.source_history_digest !== data.history_digest || !SHA256.test(data.target_baseline_digest as string) || !["prepared", "frozen", "cached", "unknown", "conflict"].includes(data.state as string) || !Number.isSafeInteger(data.history_bytes)) throw new Error("team_bridge_history_response_invalid");
  if (data.observed_digest !== undefined && (typeof data.observed_digest !== "string" || !SHA256.test(data.observed_digest))) throw new Error("team_bridge_history_response_invalid");
  return data as unknown as TeamHistorySnapshotImportReceipt;
}
function receipt(response: { status: number; body: Uint8Array }): TeamSessionBridgeReceipt {
  if (response.status < 200 || response.status >= 300) throw new Error(`team_session_bridge_http_${response.status}`);
  let root: unknown;
  try { root = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(response.body)); } catch { throw new Error("team_bridge_response_invalid"); }
  if (!root || typeof root !== "object" || Array.isArray(root) || (root as Record<string, unknown>).success !== true) throw new Error("team_bridge_response_invalid");
  const data = (root as Record<string, unknown>).data;
  if (!data || typeof data !== "object" || Array.isArray(data)) throw new Error("team_bridge_response_invalid");
  const value = data as Record<string, unknown>;
  for (const key of ["intent_id", "intent_key", "project_id", "session_id", "team_id", "client_instance_id", "workspace_id", "workspace_epoch", "source_receipt_id", "source_digest", "history_digest", "target_baseline_digest"]) if (typeof value[key] !== "string") throw new Error("team_bridge_response_invalid");
  assertBridgeId(value.intent_id as string); assertIdentifier(value.intent_key as string); assertIdentifier(value.project_id as string); assertIdentifier(value.session_id as string); assertIdentifier(value.source_receipt_id as string);
  if (!/^[1-9][0-9]{0,18}$/.test(value.team_id as string)) throw new Error("team_bridge_response_invalid");
  assertIdentifier(value.client_instance_id as string); assertIdentifier(value.workspace_id as string); assertIdentifier(value.workspace_epoch as string);
  if (!SHA256.test(value.source_digest as string) || !SHA256.test(value.history_digest as string) || !SHA256.test(value.target_baseline_digest as string) || !MODES.includes(value.from_mode as TeamSessionMode) || !MODES.includes(value.to_mode as TeamSessionMode) || !["prepared", "committed", "unknown", "conflict"].includes(value.state as string)) throw new Error("team_bridge_response_invalid");
  if (value.observed_digest !== undefined && (typeof value.observed_digest !== "string" || !SHA256.test(value.observed_digest))) throw new Error("team_bridge_response_invalid");
  return value as unknown as TeamSessionBridgeReceipt;
}
