import type { TeamCompositionExecution } from "./team-visual-composition-contract";
import type { TeamRuntimeCandidateAdmission } from "./team-runtime-candidate-contract";
import { typedTeamClient } from "./team-control-client";
import { decodeTeamControlJSON, type TeamControlTransport } from "./team-control-protocol";
import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { TeamPreToolGate, TeamToolExecutionUnknown, type TeamToolOperation } from "./team-pre-tool-gate";
import type { TeamModelGrant } from "./team-owned-provider";
import { TeamImageSelfDispatcher, type TeamImageSelfDispatcherOptions, type TeamImageSelfReconciliation } from "./team-image-self-dispatcher";
import { TeamTaskFileDispatcher, type TeamTaskFileDispatcherOptions } from "./team-task-file-dispatcher";
import { beginTeamVisualOperation, readTeamVisualOperationStart, teamVisualExecution, type TeamVisualOperationStartJournal } from "./team-visual-operation-start";
import { teamOperationResultBody } from "./team-operation-fact-recovery";
import { readTeamToolResultReceipt, teamToolReplyWithReceipt, type TeamToolResultReceipt } from "./team-tool-result-receipt";
import { TeamCommandTestDispatcher, type TeamCommandTestDispatcherOptions } from "./team-command-test-dispatcher";
import { commandTestHistoricalControl } from "./team-command-test-journal";

export interface OwnedTeamToolCall { threadId: string; turnId: string; callId: string; tool: string; args: unknown }
export interface OwnedTeamToolResult {
  success: boolean; contentItems: unknown[];
  /** Trusted feature exit after its original result is acknowledged. This is
   * execution completion, not acceptance or authorization for another tool.
   * The runtime consumes it locally and does not expose it on native RPC. */
  completion?: Readonly<{ state: "completed"; outcome: "pass" | "fail" }>;
  exit_code?: number;
  artifacts?: { path: string; digest: string; state: "completed" }[];
  /** Trusted fixed-handler evidence for the server; image bytes remain only
   * in the durable native reply, never duplicated in the control envelope. */
  operationFacts?: unknown;
}
/** Shared wire projection of the exact durable native reply. */
export function teamOwnedToolResultPayload(result: OwnedTeamToolResult): unknown {
  return result.operationFacts === undefined ? result
    : { success: result.success, facts: result.operationFacts, ...(result.artifacts ? { artifacts: result.artifacts } : {}) };
}
export interface TeamOwnedToolDispatcherPorts {
  grant: TeamModelGrant; transport: TeamControlTransport; gate: TeamPreToolGate;
  toolAliases?: Readonly<Record<string, string>>;
  imageSelf?: TeamImageSelfDispatcherOptions;
  taskFiles?: TeamTaskFileDispatcherOptions;
  commandTest?: TeamCommandTestDispatcherOptions;
  visualStarts?: TeamVisualOperationStartJournal;
  signal?: AbortSignal;
  /** Classifies actual effects/canonical paths using a registered local handler.
   * The model's claimed effect/path never supplies authority. */
  operation(call: OwnedTeamToolCall, operationKey: string): TeamToolOperation;
  execute(call: OwnedTeamToolCall, execution?: TeamCompositionExecution, candidateAdmission?: TeamRuntimeCandidateAdmission): Promise<OwnedTeamToolResult>;
  assertOwnerScope(): void;
  journal: {
    recordOperationAdmission(operationKey: string, remoteId: string): void;
    queueToolResult(eventId: string, rawPayload: string): void;
    acknowledgeOutbox(eventId: string): void;
    operationResultInput(eventId: string): { operation: TeamToolOperation; remoteId: string };
    acknowledgeOperationResult(eventId: string, payload: string, receipt?: TeamToolResultReceipt): void;
  };
}

/** Exactly one durable local dispatch, bracketed by server admission and a
 * separately retryable fact outbox. Grant credentials are never journaled. */
export class TeamOwnedToolDispatcher {
  constructor(private readonly ports: TeamOwnedToolDispatcherPorts) {}
  async execute(call: OwnedTeamToolCall): Promise<OwnedTeamToolResult> {
    const p = this.ports, grant = p.grant;
    p.assertOwnerScope();
    const visual = teamVisualExecution(grant.visual_execution);
    // Preserve the exact admitted/Begin bytes through both network awaits.
    // The caller's object must never become new input to the native writer.
    if (visual || ["compare_image_pixels", "collect_runtime_candidate"].includes(p.toolAliases?.[call.tool] ?? call.tool)) call = { ...call, args: parseTeamJSON(canonicalJSON(call.args)) };
    const logicalName = p.toolAliases?.[call.tool] ?? call.tool;
    const logicalCall = { ...call, tool: logicalName };
    const key = teamBytesDigest(canonicalJSON([grant.run_id, grant.task_id, call.threadId, call.turnId, call.callId]));
    if (logicalName === "command_test_v1") return new TeamCommandTestDispatcher(p).execute(logicalCall, key);
    if (logicalName === "verify_task_files") return new TeamTaskFileDispatcher(p).execute(logicalCall,key);
    if (logicalName === "verify_image_assets" && (call.args as any)?.mode === "self") return new TeamImageSelfDispatcher(p).execute(logicalCall, key);
    const operation = p.operation(logicalCall, key);
    if (operation.operationId !== key || operation.tool !== logicalName || canonicalJSON(operation.args) !== canonicalJSON(call.args)) throw new Error("team_operation_mapping_invalid");
    const protectedWrite = !!visual && operation.effect !== "read";
    if (["compose_image_assets", "capture_runtime_page"].includes(logicalName) && !protectedWrite
      || protectedWrite && (!p.visualStarts || !(logicalName === "write_file" && operation.executionBackend === "windows-team-fixed-write/v1"
        || logicalName === "compose_image_assets" && operation.executionBackend === "windows-team-visual-composition/v1"
        || logicalName === "capture_runtime_page" && operation.executionBackend === "windows-team-runtime-page-capture/v1")))
      throw new Error("team_visual_fixed_write_required");
    let remoteId: string | undefined, dispatched = false;
    let result: OwnedTeamToolResult;
    try {
      result = await p.gate.run(operation, async () => {
        p.assertOwnerScope();
        const response = await typedTeamClient(p.transport)("operation_admit", Buffer.from(JSON.stringify({ grant_id: grant.grant_id,
          grant_token: grant.grant_token, client_instance_id: grant.client_instance_id, operation_key: key, tool_name: logicalName, arguments: call.args })), { runId: grant.run_id });
        const payload = decodeTeamControlJSON(response), data = payload.data as Record<string, unknown> | undefined;
        if (response.status !== 200 || payload.success !== true || data?.operation_key !== key || data.state !== "admitted"
          || typeof data.operation_id !== "string" || !/^[a-f0-9]{32}$/.test(data.operation_id)) throw new Error("team_operation_admission_denied");
        remoteId = data.operation_id;
        p.journal.recordOperationAdmission(key, remoteId);
        const admittedVisual = teamVisualExecution(data.visual_execution);
        if (canonicalJSON(admittedVisual ?? null) !== canonicalJSON(protectedWrite ? visual : null)) throw new Error("team_visual_admission_binding_changed");
        p.assertOwnerScope(); p.gate.assertAuthorized(operation);
        let execution: TeamCompositionExecution | undefined;
        if (protectedWrite) { const start = await beginTeamVisualOperation({ context: { operationKey: key, operationId: remoteId, runId: grant.run_id,
          taskId: grant.task_id, grantId: grant.grant_id, clientInstanceId: grant.client_instance_id, bindingDigest: visual!.binding_digest,
          requestDigest: teamBytesDigest(canonicalJSON(call.args)) }, grantToken: grant.grant_token, journal: p.visualStarts!, transport: p.transport,
          signal: p.signal, check: () => { p.assertOwnerScope(); p.gate.assertAuthorized(operation); } });
          execution = Object.freeze({ operation_id: start.operation_id, grant_id: grant.grant_id, visual_binding_digest: visual!.binding_digest, start_id: start.start_id });
        }
        p.signal?.throwIfAborted(); p.assertOwnerScope(); p.gate.assertAuthorized(operation);
        dispatched = true;
        return p.execute(logicalCall, execution, logicalName === "collect_runtime_candidate"
          ? Object.freeze({ operation_id: remoteId, grant_id: grant.grant_id }) : undefined);
      }, value => value);
    } catch (error) {
      if (remoteId) await this.report(key, remoteId, dispatched ? "unknown" : protectedWrite ? "canceled" : "failed", { dispatch: dispatched ? "may_have_started" : "not_started",
        ...(error instanceof TeamToolExecutionUnknown ? { result: error.result } : {}) });
      throw error;
    }
    const receipt = await this.report(key, remoteId!, result.success ? "completed" : "failed", teamOwnedToolResultPayload(result));
    return teamToolReplyWithReceipt(result, receipt);
  }
  private async report(key: string, remoteId: string, state: string, result: unknown): Promise<TeamToolResultReceipt | undefined> {
    const p = this.ports;
    const payload = JSON.stringify({ run_id: p.grant.run_id, operation_id: remoteId, client_instance_id: p.grant.client_instance_id, state, result });
    p.journal.queueToolResult(key, payload);
    return this.deliverResult(key, payload);
  }
  async deliverResult(eventId: string, payload: string): Promise<TeamToolResultReceipt | undefined> {
    const p = this.ports; p.assertOwnerScope();
    if (p.taskFiles?.journal.request(eventId)) { await new TeamTaskFileDispatcher(p).deliver(eventId,payload); return; }
    if (p.imageSelf?.journal.imageSelfRequest(eventId)) { await new TeamImageSelfDispatcher(p).deliver(eventId, payload); return; }
    const { run_id: runId } = parseTeamJSON(payload) as { run_id: string };
    if (runId !== p.grant.run_id) throw new Error("team_operation_scope_changed");
    const original = p.journal.operationResultInput(eventId), operation = original.operation;
    if (operation.executionId !== runId || operation.grantId !== p.grant.grant_id) throw new Error("team_operation_scope_changed");
    if (operation.tool === "command_test_v1" && p.commandTest?.journal.read(eventId)?.terminal?.payload !== payload) throw Error("team_command_test_reconcile_required");
    if (operation.tool === "command_test_v1" && !p.signal) throw Error("team_command_test_reconcile_required");
    const response = operation.tool === "command_test_v1"
      ? await commandTestHistoricalControl({ action: "operation_result", body: teamOperationResultBody(payload, runId), runId,
        transport: p.transport, signal: p.signal!, check: () => { p.assertOwnerScope();
          if (p.commandTest?.journal.read(eventId)?.terminal?.payload !== payload) throw Error("team_command_test_reconcile_required"); } })
      : await typedTeamClient(p.transport)("operation_result", teamOperationResultBody(payload, runId), { runId });
    if (response.status !== 200 || decodeTeamControlJSON(response).success !== true) throw new Error("team_operation_result_pending");
    p.assertOwnerScope();
    const receipt = readTeamToolResultReceipt(new TextDecoder("utf8", { fatal: true }).decode(response.body), {
      operation_id: original.remoteId, operation_key: eventId, run_id: runId, task_id: p.grant.task_id,
      grant_id: p.grant.grant_id, client_instance_id: p.grant.client_instance_id, tool_name: operation.tool,
    }, payload);
    if (operation.tool === "command_test_v1" && !receipt) throw Error("team_operation_receipt_required");
    p.journal.acknowledgeOperationResult(eventId, payload, receipt);
    return receipt;
  }
  async reconcileImageSelf(call: OwnedTeamToolCall): Promise<TeamImageSelfReconciliation> {
    const p = this.ports, logicalName = p.toolAliases?.[call.tool] ?? call.tool;
    if (logicalName !== "verify_image_assets" || (call.args as any)?.mode !== "self") throw new Error("team_image_self_reconcile_required");
    const key = teamBytesDigest(canonicalJSON([p.grant.run_id, p.grant.task_id, call.threadId, call.turnId, call.callId]));
    return new TeamImageSelfDispatcher(p).reconcile({ ...call, tool: logicalName }, key);
  }
  async reconcileTaskFiles(call:OwnedTeamToolCall){const p=this.ports,logical=p.toolAliases?.[call.tool]??call.tool;if(logical!=="verify_task_files")throw Error("team_task_file_invalid");
    const key=teamBytesDigest(canonicalJSON([p.grant.run_id,p.grant.task_id,call.threadId,call.turnId,call.callId]));return new TeamTaskFileDispatcher(p).reconcile(key,call.args);}
  async reconcileVisualOperation(call: OwnedTeamToolCall) {
    const p = this.ports;
    if (!p.visualStarts) throw Error("team_operation_start_reconcile_required");
    const key = teamBytesDigest(canonicalJSON([p.grant.run_id, p.grant.task_id, call.threadId, call.turnId, call.callId]));
    return readTeamVisualOperationStart({ operationKey: key, journal: p.visualStarts, transport: p.transport,
      check: p.assertOwnerScope, signal: p.signal });
  }
}
