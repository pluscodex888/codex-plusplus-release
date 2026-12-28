import { canonicalJSON, TeamContextError } from "./team-context-protocol";
import { typedTeamClient } from "./team-control-client";
import { imageSelfConflict, type TeamImageSelfAdmissionContext, type TeamImageSelfAdmissionObservation } from "./team-image-self-journal";
import type { TeamContextStore } from "./team-context-store";
import type { TeamImageSelfPolicy } from "./team-image-self-policy";
import type { TeamModelGrant } from "./team-owned-provider";
import type { OwnedTeamToolCall, OwnedTeamToolResult, TeamOwnedToolDispatcherPorts } from "./team-owned-tool-dispatcher";
import { teamToolReplyWithReceipt } from "./team-tool-result-receipt";

export interface TeamImageSelfDispatcherOptions {
  policy: TeamImageSelfPolicy;
  journal: Pick<TeamContextStore, "registration" | "imageSelfOperation" | "imageSelfRequest" | "imageSelfAdmission"
    | "recordImageSelfAdmissionObservation" | "imageSelfResult" | "queueToolResult" | "acknowledgeImageSelfReceipt" | "imageSelfAcknowledgedReceipt">;
  authGeneration: string; projectId: string; workspaceId: string; workspaceEpoch: string; planVersion: number; workerEpoch: number;
}
export function imageSelfDispatcherContext(options: TeamImageSelfDispatcherOptions, grant: TeamModelGrant, key: string, args: unknown): TeamImageSelfAdmissionContext {
  const selected = options.policy.select(args), p = selected.policy;
  if (p.run_id !== grant.run_id || p.task_id !== grant.task_id || p.workspace_epoch !== options.workspaceEpoch || p.plan_version !== options.planVersion) imageSelfConflict();
  return { operationKey: key, authGeneration: options.authGeneration, projectId: options.projectId, runId: grant.run_id, taskId: grant.task_id,
    grantId: grant.grant_id, clientInstanceId: grant.client_instance_id, workspaceId: options.workspaceId, workspaceEpoch: options.workspaceEpoch,
    planVersion: options.planVersion, workerEpoch: options.workerEpoch, inputSnapshotId: p.input_snapshot_id, bundleDigest: grant.bundle_digest,
    policyDigest: selected.digest, specPath: p.spec.path, specSHA256: p.spec.sha256,
    assets: selected.spec.asset_list.map((a: any) => ({ assetId: a.asset_id, path: a.path })) };
}
export interface TeamImageSelfReconciliation {
  remoteState: TeamImageSelfAdmissionObservation["remoteState"]; localState: string; started: boolean | null;
  reply?: OwnedTeamToolResult;
}
function reconcileRequired(): never { throw new TeamContextError("team_image_self_reconcile_required", "self operation requires its original durable result or a proven first execution", 409); }
const nativeReply = teamToolReplyWithReceipt;

/** Self-only protocol. Its recovery path never calls a local tool mapper or
 * handler, renews a grant, or infers never_started from a legacy NULL. */
export class TeamImageSelfDispatcher {
  private readonly options: TeamImageSelfDispatcherOptions;
  private readonly recovery: TeamImageSelfReconciler;
  constructor(private readonly ports: TeamOwnedToolDispatcherPorts) {
    if (!ports.imageSelf) reconcileRequired(); this.options = ports.imageSelf!;
    this.recovery = new TeamImageSelfReconciler({ ...ports, imageSelf: this.options });
  }
  async execute(call: OwnedTeamToolCall, key: string): Promise<OwnedTeamToolResult> {
    const p = this.ports, j = this.options.journal, context = imageSelfDispatcherContext(this.options, p.grant, key, call.args);
    p.assertOwnerScope();
    const original = j.imageSelfOperation(context);
    let observed: TeamImageSelfAdmissionObservation | undefined;
    if (original) {
      observed = await this.recovery.admit(context, call.args);
      const recovered = await this.recovery.flush(context);
      if (recovered?.reply) return nativeReply(recovered.reply, recovered.receipt);
      if (original.state !== "prepared" || original.started !== false || observed.remoteState !== "admitted") reconcileRequired();
      // This check precedes mapping paths or touching the native handler cache.
      p.gate.assertAuthorized(original.operation);
    }
    const operation = p.operation(call, key);
    if (operation.operationId !== key || operation.tool !== "verify_image_assets" || canonicalJSON(operation.args) !== canonicalJSON(call.args)
      || original && canonicalJSON(operation) !== canonicalJSON(original.operation)) imageSelfConflict();
    let enteredExecution = false;
    let result: OwnedTeamToolResult;
    try {
      result = await p.gate.runImageSelf(operation, async () => {
        const admission = observed ?? await this.recovery.admit(context, call.args);
        if (admission.remoteState !== "admitted") reconcileRequired(); return admission;
      }, async () => {
        enteredExecution = true; p.assertOwnerScope(); p.gate.assertAuthorized(operation);
        return p.execute(call);
      }, value => value);
    } catch (error) {
      // Admission failures and CAS losers never manufacture a terminal state.
      // After a claimed handler throws, only the gate's persisted facts may send.
      if (enteredExecution) await this.recovery.flush(context);
      throw error;
    }
    const acknowledged = await this.recovery.flush(context); if (!acknowledged) reconcileRequired();
    return nativeReply(result!, acknowledged!.receipt);
  }
  async reconcile(call: OwnedTeamToolCall, key: string): Promise<TeamImageSelfReconciliation> {
    return this.recovery.reconcile(key, call.args);
  }
  async deliver(eventId: string, payload: string): Promise<void> { return this.recovery.deliver(eventId, payload); }
}

export type TeamImageSelfReadOnlyPorts = Pick<TeamOwnedToolDispatcherPorts, "grant" | "transport" | "assertOwnerScope">
  & { imageSelf: TeamImageSelfDispatcherOptions; signal?: AbortSignal };

/** Original-key reconciliation has no tool mapper, executable or execution
 * gate port. It may persist evidence and ACK only an already frozen result. */
export class TeamImageSelfReconciler {
  private readonly options: TeamImageSelfDispatcherOptions;
  constructor(private readonly ports: TeamImageSelfReadOnlyPorts) { this.options = ports.imageSelf; }
  async reconcile(key: string, args: unknown): Promise<TeamImageSelfReconciliation> {
    const context = imageSelfDispatcherContext(this.options, this.ports.grant, key, args);
    this.ports.assertOwnerScope();
    const local = this.options.journal.imageSelfOperation(context); if (!local) reconcileRequired();
    const observed = await this.admit(context, args), outcome = await this.flush(context);
    return { remoteState: observed.remoteState, localState: local!.state, started: local!.started,
      ...(outcome?.reply ? { reply: nativeReply(outcome.reply, outcome.receipt) } : {}) };
  }
  async admit(context: TeamImageSelfAdmissionContext, args: unknown): Promise<TeamImageSelfAdmissionObservation> {
    const p = this.ports; p.assertOwnerScope();
    const response = await typedTeamClient(p.transport)("operation_admit", Buffer.from(JSON.stringify({ grant_id: p.grant.grant_id,
      grant_token: p.grant.grant_token, client_instance_id: p.grant.client_instance_id, operation_key: context.operationKey,
      tool_name: "verify_image_assets", arguments: args })), { runId: p.grant.run_id }, p.signal);
    if (response.status !== 200) throw new Error("team_operation_admission_denied");
    p.assertOwnerScope();
    return this.options.journal.recordImageSelfAdmissionObservation(context, new TextDecoder("utf8", { fatal: true }).decode(response.body));
  }
  async flush(context: TeamImageSelfAdmissionContext) {
    this.ports.assertOwnerScope();
    const outcome = this.options.journal.imageSelfResult(context); if (!outcome) return undefined;
    this.options.journal.queueToolResult(context.operationKey, outcome.payload);
    await this.deliver(context.operationKey, outcome.payload);
    return { ...outcome, receipt: this.options.journal.imageSelfAcknowledgedReceipt(context) };
  }
  async deliver(eventId: string, payload: string): Promise<void> {
    const p = this.ports, j = this.options.journal; p.assertOwnerScope();
    const request = j.imageSelfRequest(eventId); if (!request) reconcileRequired();
    const context = imageSelfDispatcherContext(this.options, p.grant, eventId, request!.args);
    const expected = j.imageSelfResult(context); if (!expected || expected.payload !== payload) imageSelfConflict();
    const { run_id: runId, ...body } = JSON.parse(payload);
    if (runId !== p.grant.run_id) imageSelfConflict();
    const response = await typedTeamClient(p.transport)("operation_result", Buffer.from(JSON.stringify(body)), { runId }, p.signal);
    if (response.status !== 200) throw new Error("team_operation_result_pending");
    p.assertOwnerScope(); j.acknowledgeImageSelfReceipt(context, new TextDecoder("utf8", { fatal: true }).decode(response.body));
  }
}
