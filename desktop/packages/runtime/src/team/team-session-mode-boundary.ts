import { type ModeTransitionIntent, type TeamContextStore } from "./team-context-store";
import { TeamContextError, teamIdentifier, teamDigest } from "./team-context-protocol";
import { TeamSessionBridgeClient, type TeamSessionBridgeReceipt } from "./team-session-bridge-client";

type LocalTransitionInput = Omit<ModeTransitionIntent, "ownerScope" | "workspaceEpoch" | "state" | "observedDigest" | "remoteIntentId">;

export interface TeamModeBoundaryPrepareInput {
  transition: LocalTransitionInput;
  clientInstanceId: string;
  projectId: string;
  sourceReceiptId: string;
  sourceDigest: string;
}
export interface TeamModeBoundaryReceiptExpectation {
  clientInstanceId: string;
  projectId: string;
  sourceReceiptId: string;
  sourceDigest: string;
}

/**
 * Coordinates the client-owned durable mode journal with the authenticated
 * New API acknowledgement ledger. This is intentionally separate from the
 * public Responses adapter: direct model requests never enter this class.
 */
export class TeamSessionModeBoundary {
  constructor(private readonly store: TeamContextStore, private readonly bridge: TeamSessionBridgeClient) {}

  async prepare(input: TeamModeBoundaryPrepareInput, signal?: AbortSignal): Promise<{ local: ModeTransitionIntent; remote: TeamSessionBridgeReceipt }> {
    validatePrepareInput(input);
    let local = this.store.beginModeTransition(input.transition);
    if (local.state === "conflict") throw new TeamContextError("team_transition_terminal", "conflicted mode transition cannot be resumed", 409);
    if (local.state === "unknown" && !local.remoteIntentId) throw new TeamContextError("team_transition_unknown", "unknown transition has no remote identity", 409);
    if (local.state === "prepared") local = this.store.recordModeTransition(local.transitionId, "frozen");
    let remote: TeamSessionBridgeReceipt;
    if (local.remoteIntentId) {
      remote = await this.bridge.read(local.remoteIntentId, signal);
      validateReceipt(remote, { transition: input.transition, projectId: input.projectId, sourceReceiptId: input.sourceReceiptId, sourceDigest: input.sourceDigest, clientInstanceId: input.clientInstanceId, workspaceId: this.store.registration.workspaceId, workspaceEpoch: this.store.registration.workspaceEpoch });
    } else {
      remote = await this.bridge.prepare({
        intentKey: local.transitionId,
        clientInstanceId: input.clientInstanceId,
        workspaceId: this.store.registration.workspaceId,
        workspaceEpoch: this.store.registration.workspaceEpoch,
        projectId: input.projectId,
        teamId: local.teamId,
        sessionId: local.sessionId,
        fromMode: local.fromMode,
        toMode: local.toMode,
        sourceReceiptId: input.sourceReceiptId,
        sourceDigest: input.sourceDigest,
        historyDigest: local.historyDigest,
        targetBaselineDigest: local.baselineDigest,
      }, signal);
      validateReceipt(remote, { transition: input.transition, projectId: input.projectId, sourceReceiptId: input.sourceReceiptId, sourceDigest: input.sourceDigest, clientInstanceId: input.clientInstanceId, workspaceId: this.store.registration.workspaceId, workspaceEpoch: this.store.registration.workspaceEpoch });
      local = this.store.attachModeTransitionRemote(local.transitionId, remote.intent_id);
    }
    local = syncLocalState(this.store, local, remote);
    return { local, remote };
  }

  async acknowledge(transitionId: string, applied: boolean, expected: TeamModeBoundaryReceiptExpectation, observedDigest = "", signal?: AbortSignal): Promise<{ local: ModeTransitionIntent; remote: TeamSessionBridgeReceipt }> {
    teamIdentifier(transitionId);
    teamIdentifier(expected.clientInstanceId); teamIdentifier(expected.projectId); teamIdentifier(expected.sourceReceiptId); teamDigest(expected.sourceDigest);
    if (observedDigest !== "") teamDigest(observedDigest);
    const local = this.store.modeTransition(transitionId);
    if (!local) throw new TeamContextError("team_intent_not_found", "mode transition was not found", 404);
    if (!local.remoteIntentId) throw new TeamContextError("team_bridge_not_prepared", "mode transition has no remote identity", 409);
    const remote = await this.bridge.acknowledge(local.remoteIntentId, applied, observedDigest, signal);
    validateReceipt(remote, { transition: local, projectId: expected.projectId, sourceReceiptId: expected.sourceReceiptId, sourceDigest: expected.sourceDigest, clientInstanceId: expected.clientInstanceId, workspaceId: this.store.registration.workspaceId, workspaceEpoch: this.store.registration.workspaceEpoch });
    return { local: syncLocalState(this.store, local, remote), remote };
  }
}

function validatePrepareInput(input: TeamModeBoundaryPrepareInput): void {
  teamIdentifier(input.clientInstanceId); teamIdentifier(input.projectId); teamIdentifier(input.sourceReceiptId);
  teamDigest(input.sourceDigest);
  if (!/^[1-9][0-9]{0,18}$/.test(input.transition.teamId)) throw new TeamContextError("team_bridge_invalid", "numeric team id required", 400);
}

function validateReceipt(receipt: TeamSessionBridgeReceipt, input: { transition: Pick<ModeTransitionIntent, "transitionId" | "sessionId" | "teamId" | "fromMode" | "toMode" | "historyDigest" | "baselineDigest">; projectId: string; sourceReceiptId: string; sourceDigest: string; clientInstanceId: string; workspaceId: string; workspaceEpoch: string }): void {
  if (receipt.intent_key !== input.transition.transitionId || receipt.project_id !== input.projectId || receipt.session_id !== input.transition.sessionId
    || receipt.team_id !== input.transition.teamId || receipt.client_instance_id !== input.clientInstanceId || receipt.workspace_id !== input.workspaceId || receipt.workspace_epoch !== input.workspaceEpoch
    || receipt.from_mode !== input.transition.fromMode || receipt.to_mode !== input.transition.toMode || receipt.source_receipt_id !== input.sourceReceiptId
    || receipt.source_digest !== input.sourceDigest || receipt.history_digest !== input.transition.historyDigest || receipt.target_baseline_digest !== input.transition.baselineDigest) {
    throw new TeamContextError("team_bridge_receipt_mismatch", "remote bridge receipt does not match local transition", 409);
  }
}

function syncLocalState(store: TeamContextStore, local: ModeTransitionIntent, remote: TeamSessionBridgeReceipt): ModeTransitionIntent {
  if (remote.state === "committed") return store.reconcileModeTransition(local.transitionId, { applied: true, observedDigest: remote.observed_digest || local.observedDigest });
  if (remote.state === "unknown") return store.reconcileModeTransition(local.transitionId, { applied: false, observedDigest: remote.observed_digest || local.observedDigest });
  if (remote.state === "conflict") return store.recordModeTransition(local.transitionId, "conflict", remote.observed_digest || local.observedDigest);
  if (remote.state === "prepared" && local.state === "unknown") return store.recordModeTransition(local.transitionId, "frozen");
  return local;
}

