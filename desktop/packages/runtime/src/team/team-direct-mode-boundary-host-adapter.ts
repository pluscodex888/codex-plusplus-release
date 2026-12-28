import { TeamContextError, TEAM_HISTORY_BYTE_BUDGET, canonicalJSON, parseTeamJSON, teamBytesDigest, teamDigest, teamIdentifier } from "./team-context-protocol";
import type { HistoryImportIntent, ModeTransitionIntent, TeamContextStore } from "./team-context-store";
import { TeamHistorySnapshotImportHostAdapter } from "./team-history-snapshot-import-host-adapter";
import type { TeamHistorySnapshotImportReceipt, TeamHistorySnapshotImportRequest } from "./team-history-snapshot-import";
import { TeamSessionBridgeClient, type TeamSessionBridgeReceipt } from "./team-session-bridge-client";
import type { TeamNativeHistoryApplier } from "./team-native-history-apply";

/**
 * Evidence supplied by a trusted host after the user has selected a target
 * mode. The adapter never infers a mode from a display name or from history.
 * historyRaw must be the complete ordered source history, including tool
 * calls and results; the coordinator validates pairing and the byte budget.
 */
export interface TeamDirectModeBoundaryInput {
  transitionId: string;
  historyImportId: string;
  fromMode: "direct" | "team";
  toMode: "direct" | "team";
  teamId: string;
  /** Exact selected catalog identity; never inferred from a display label. */
  targetModel: string;
  sessionId: string;
  sourceThreadId: string;
  targetThreadId: string;
  clientInstanceId: string;
  projectId: string;
  sourceReceiptId: string;
  sourceDigest: string;
  historyRaw: string;
  targetBaselineDigest: string;
}

export interface TeamDirectModeBoundaryResult {
  transition: ModeTransitionIntent;
  history: { local: HistoryImportIntent; remote: TeamHistorySnapshotImportReceipt };
  /** A cached server snapshot alone never proves native thread application. */
  nativeApplyRequired: boolean;
}

/**
 * Explicit host-side orchestration for a direct↔team transition. This module
 * does not observe ordinary /v1/responses requests and is never installed by
 * the default direct model path. A successful result only means the remote
 * history cache is prepared; it is not permission to claim native completion.
 */
export class TeamDirectModeBoundaryHostAdapter {
  readonly mode = "team-boundary" as const;
  private readonly history: TeamHistorySnapshotImportHostAdapter;
  private readonly workspaceId: string;
  private readonly workspaceEpoch: string;

  constructor(private readonly store: TeamContextStore, private readonly bridge: TeamSessionBridgeClient) {
    this.history = new TeamHistorySnapshotImportHostAdapter(store, bridge);
    this.workspaceId = store.registration.workspaceId;
    this.workspaceEpoch = store.registration.workspaceEpoch;
  }

  async prepare(input: TeamDirectModeBoundaryInput, signal?: AbortSignal): Promise<TeamDirectModeBoundaryResult> {
    input = { ...input };
    validateBoundaryInput(input);
    this.bindSelection(input);
    let local = this.beginTransition(input);
    if (local.state === "conflict") throw new TeamContextError("team_transition_terminal", "conflicted mode transition cannot be resumed", 409);
    if (local.state === "unknown" || local.state === "committed") return this.recover(input, signal);
    if (local.state === "prepared") local = this.store.recordModeTransition(local.transitionId, "frozen");
    const remote = local.remoteIntentId ? await this.bridge.read(local.remoteIntentId, signal) : await this.bridge.prepare({
      intentKey: input.transitionId,
      clientInstanceId: input.clientInstanceId,
      workspaceId: this.workspaceId,
      workspaceEpoch: this.workspaceEpoch,
      projectId: input.projectId,
      teamId: input.teamId,
      sessionId: input.sessionId,
      fromMode: input.fromMode,
      toMode: input.toMode,
      sourceReceiptId: input.sourceReceiptId,
      sourceDigest: input.sourceDigest,
      historyDigest: local.historyDigest,
      targetBaselineDigest: input.targetBaselineDigest,
    }, signal);
    this.validateRemote(remote, input, local);
    if (!local.remoteIntentId) local = this.store.attachModeTransitionRemote(local.transitionId, remote.intent_id);
    if (remote.state === "committed") return this.recoverFromReceipt(input, local, remote, signal);
    this.requirePrepared(local, remote);
    const history = await this.history.importSnapshot(this.historyRequest(input, remote.intent_id), signal);
    this.requireCached(history.remote);
    return { transition: local, history, nativeApplyRequired: !this.nativeApplied(input, history.local) };
  }

  /** Restart/timeout recovery reads both ledgers; it never uploads or ACKs. */
  async recover(input: TeamDirectModeBoundaryInput, signal?: AbortSignal): Promise<TeamDirectModeBoundaryResult> {
    input = { ...input };
    validateBoundaryInput(input);
    if (!this.store.modeTransition(input.transitionId)) throw new TeamContextError("team_intent_not_found", "mode transition was not found", 404);
    this.bindSelection(input);
    const local = this.beginTransition(input);
    if (!local.remoteIntentId) throw new TeamContextError("team_transition_unknown", "unknown transition has no remote identity", 409);
    const remote = await this.bridge.read(local.remoteIntentId, signal);
    this.validateRemote(remote, input, local);
    return this.recoverFromReceipt(input, local, remote, signal);
  }

  /** Host-owned native injection and readback must finish before bridge ACK. */
  async applyNative(input: TeamDirectModeBoundaryInput, native: TeamNativeHistoryApplier, signal?: AbortSignal): Promise<{ local: ModeTransitionIntent; remote: TeamSessionBridgeReceipt }> {
    input = { ...input };
    await this.recover(input, signal);
    if (signal?.aborted) throw signal.reason ?? new TeamContextError("team_history_native_cancelled", "native history application was cancelled", 409);
    await native.apply(input.historyImportId, input.historyRaw);
    return this.acknowledge(input, signal);
  }

  /** Only local native readback, bound to this import, can authorize an ACK. */
  async acknowledge(input: TeamDirectModeBoundaryInput, signal?: AbortSignal): Promise<{ local: ModeTransitionIntent; remote: TeamSessionBridgeReceipt }> {
    input = { ...input };
    validateBoundaryInput(input);
    if (!this.store.modeTransition(input.transitionId)) throw new TeamContextError("team_intent_not_found", "mode transition was not found", 404);
    this.bindSelection(input);
    let local = this.beginTransition(input);
    if (!local.remoteIntentId) throw new TeamContextError("team_bridge_not_prepared", "mode transition has no remote identity", 409);
    const remoteIntentId = local.remoteIntentId;
    const history = this.store.historyImport(input.historyImportId);
    if (!history || !this.nativeApplied(input, history)) throw new TeamContextError("team_history_native_unconfirmed", "native history has not been verified for this transition", 409);
    const observedDigest = nativeDigest(input.historyRaw);
    // Validate identity before performing the remote mutation, not only after it.
    let remote = await this.bridge.read(remoteIntentId, signal);
    this.validateRemote(remote, input, local);
    if (remote.state !== "committed") {
      this.requirePrepared(local, remote);
      local = this.store.recordModeTransition(local.transitionId, "unknown");
      try { remote = await this.bridge.acknowledge(remoteIntentId, true, observedDigest, signal); }
      catch (error) { this.store.recordModeTransition(local.transitionId, "unknown"); throw error; }
      this.validateRemote(remote, input, local);
    }
    if (remote.state !== "committed" || remote.observed_digest !== observedDigest) {
      this.store.recordModeTransition(local.transitionId, "unknown");
      throw new TeamContextError("team_bridge_receipt_mismatch", "bridge ACK does not prove the observed native history", 409);
    }
    local = this.store.recordModeTransition(local.transitionId, "committed", observedDigest);
    this.finishSelection(input, local);
    return { local, remote };
  }

  private async recoverFromReceipt(input: TeamDirectModeBoundaryInput, local: ModeTransitionIntent, remote: TeamSessionBridgeReceipt, signal?: AbortSignal): Promise<TeamDirectModeBoundaryResult> {
    if (remote.state !== "committed") this.requirePrepared(local, remote);
    if (remote.state === "prepared" && local.state === "unknown") local = this.store.recordModeTransition(local.transitionId, "frozen");
    const history = await this.history.recoverSnapshot(this.historyRequest(input, remote.intent_id), signal);
    this.requireCached(history.remote);
    const applied = this.nativeApplied(input, history.local);
    if (remote.state === "committed") {
      if (!applied || remote.observed_digest !== nativeDigest(input.historyRaw)) throw new TeamContextError("team_history_native_unconfirmed", "remote commitment lacks matching native history evidence", 409);
      local = this.store.recordModeTransition(local.transitionId, "committed", remote.observed_digest);
      this.finishSelection(input, local);
    }
    return { transition: local, history, nativeApplyRequired: !applied };
  }

  private beginTransition(input: TeamDirectModeBoundaryInput): ModeTransitionIntent {
    return this.store.beginModeTransition({ transitionId: input.transitionId, sessionId: input.sessionId, threadId: input.sourceThreadId,
      teamId: input.teamId, fromMode: input.fromMode, toMode: input.toMode, historyDigest: teamBytesDigest(input.historyRaw), baselineDigest: input.targetBaselineDigest });
  }

  private bindSelection(input: TeamDirectModeBoundaryInput): void {
    // The existing durable operation journal also freezes fields not present in
    // the mode journal, especially the direct model and target/import IDs.
    this.store.prepareOperation(`mode-boundary:${teamBytesDigest(input.transitionId)}`, input.transitionId,
      canonicalJSON({ ...input, historyRaw: teamBytesDigest(input.historyRaw) }));
  }

  private finishSelection(input: TeamDirectModeBoundaryInput, local: ModeTransitionIntent): void {
    // This is the same durable operation created by bindSelection. Leaving it
    // prepared after verified completion would keep workspace recovery frozen.
    // Stable facts permit replay after a crash between these two local writes.
    this.store.finishOperation(`mode-boundary:${teamBytesDigest(input.transitionId)}`, "completed",
      canonicalJSON({ transitionId: local.transitionId, remoteIntentId: local.remoteIntentId,
        historyImportId: input.historyImportId, observedDigest: local.observedDigest }));
  }

  private historyRequest(input: TeamDirectModeBoundaryInput, intentId: string): TeamHistorySnapshotImportRequest {
    return {
      importId: input.historyImportId,
      intentId,
      teamId: input.teamId,
      projectId: input.projectId,
      sessionId: input.sessionId,
      clientInstanceId: input.clientInstanceId,
      workspaceId: this.workspaceId,
      workspaceEpoch: this.workspaceEpoch,
      sourceThreadId: input.sourceThreadId,
      targetThreadId: input.targetThreadId,
      sourceDigest: input.sourceDigest,
      sourceHistoryDigest: teamBytesDigest(input.historyRaw),
      targetBaselineDigest: input.targetBaselineDigest,
      historyRaw: input.historyRaw,
    };
  }

  private nativeApplied(input: TeamDirectModeBoundaryInput, history: HistoryImportIntent): boolean {
    const local = this.store.modeTransition(input.transitionId);
    if (!local?.remoteIntentId) return false;
    const request = this.historyRequest(input, local.remoteIntentId);
    const requestDigest = teamBytesDigest(canonicalJSON([request.importId, request.intentId, request.teamId, request.projectId, request.sessionId,
      request.clientInstanceId, request.workspaceId, request.workspaceEpoch, request.sourceThreadId, request.targetThreadId,
      request.sourceDigest, request.sourceHistoryDigest, request.targetBaselineDigest, request.historyRaw]));
    if (history.importId !== input.historyImportId || history.sessionId !== input.sessionId || history.sourceThreadId !== input.sourceThreadId
      || history.targetThreadId !== input.targetThreadId || history.sourceHistoryDigest !== request.sourceHistoryDigest
      || history.targetBaselineDigest !== input.targetBaselineDigest || history.snapshotRequestDigest !== requestDigest) {
      throw new TeamContextError("team_history_receipt_mismatch", "history import does not belong to this transition", 409);
    }
    if (history.state !== "committed") return false;
    if (!history.serverCacheConfirmed || history.remoteImportId !== input.historyImportId || history.observedDigest !== nativeDigest(input.historyRaw)) {
      throw new TeamContextError("team_history_native_unconfirmed", "native history digest does not match the complete source history", 409);
    }
    return true;
  }

  private requireCached(receipt: TeamHistorySnapshotImportReceipt): void {
    if (receipt.state !== "cached") throw new TeamContextError("team_history_not_cached", "complete history was not cached", 409);
  }

  private requirePrepared(local: ModeTransitionIntent, remote: TeamSessionBridgeReceipt): void {
    if (local.state === "committed" || local.state === "conflict") throw new TeamContextError("team_transition_terminal", "terminal mode transition cannot be prepared", 409);
    if (remote.state === "prepared") return;
    if (remote.state === "unknown" || remote.state === "conflict") this.store.recordModeTransition(local.transitionId, remote.state, remote.observed_digest);
    throw new TeamContextError("team_bridge_not_prepared", "mode transition is not prepared for history import", 409);
  }

  private validateRemote(remote: TeamSessionBridgeReceipt, input: TeamDirectModeBoundaryInput, local: ModeTransitionIntent): void {
    if (local.remoteIntentId !== null && remote.intent_id !== local.remoteIntentId || remote.intent_key !== input.transitionId
      || remote.project_id !== input.projectId || remote.session_id !== input.sessionId || remote.team_id !== input.teamId
      || remote.client_instance_id !== input.clientInstanceId || remote.workspace_id !== this.workspaceId || remote.workspace_epoch !== this.workspaceEpoch
      || remote.from_mode !== input.fromMode || remote.to_mode !== input.toMode || remote.source_receipt_id !== input.sourceReceiptId
      || remote.source_digest !== input.sourceDigest || remote.history_digest !== teamBytesDigest(input.historyRaw) || remote.target_baseline_digest !== input.targetBaselineDigest) {
      throw new TeamContextError("team_bridge_receipt_mismatch", "remote bridge receipt does not match local transition", 409);
    }
  }
}

export interface TeamDirectModeBoundaryHostOptions { enabled?: boolean }

export function createTeamDirectModeBoundaryHostAdapter(
  store: TeamContextStore,
  bridge: TeamSessionBridgeClient,
  options: TeamDirectModeBoundaryHostOptions = {},
): TeamDirectModeBoundaryHostAdapter | undefined {
  if (options.enabled !== true) return undefined;
  return new TeamDirectModeBoundaryHostAdapter(store, bridge);
}

function validateBoundaryInput(input: TeamDirectModeBoundaryInput): void {
  for (const value of [input.transitionId, input.historyImportId, input.sessionId, input.sourceThreadId, input.targetThreadId, input.clientInstanceId, input.projectId, input.sourceReceiptId]) teamIdentifier(value);
  if (!/^[1-9][0-9]{0,18}$/.test(input.teamId)) throw new TeamContextError("team_target_invalid", "team target id is invalid", 400);
  if (!["direct", "team"].includes(input.fromMode) || !["direct", "team"].includes(input.toMode) || input.fromMode === input.toMode) throw new TeamContextError("team_mode_transition_invalid", "mode transition must change mode", 400);
  if (input.toMode === "team" && input.targetModel !== `team:${input.teamId}`) throw new TeamContextError("team_target_invalid", "selected team model does not match team id", 400);
  if (input.toMode === "direct" && (typeof input.targetModel !== "string" || !input.targetModel || input.targetModel !== input.targetModel.trim()
    || input.targetModel.length > 256 || /[\u0000-\u001f\u007f]/.test(input.targetModel) || /^team:/i.test(input.targetModel))) throw new TeamContextError("team_target_invalid", "selected direct model is invalid", 400);
  teamDigest(input.sourceDigest); teamDigest(input.targetBaselineDigest);
  if (typeof input.historyRaw !== "string" || input.historyRaw.length === 0) throw new TeamContextError("team_history_invalid", "complete source history is required", 400);
  if (Buffer.byteLength(input.historyRaw) > TEAM_HISTORY_BYTE_BUDGET) throw new TeamContextError("team_history_too_large", "complete history exceeds byte budget", 413);
  let value: unknown;
  try { value = parseTeamJSON(input.historyRaw); } catch { throw new TeamContextError("team_history_invalid", "history snapshot is not valid JSON", 400); }
  if (!Array.isArray(value)) throw new TeamContextError("team_history_invalid", "history snapshot must be an array", 400);
}

function nativeDigest(historyRaw: string): string { return teamBytesDigest(canonicalJSON(parseTeamJSON(historyRaw))); }
