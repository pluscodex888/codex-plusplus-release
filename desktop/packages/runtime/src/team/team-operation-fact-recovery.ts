import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { typedTeamClient } from "./team-control-client";
import { decodeTeamControlJSON, type TeamControlTransport } from "./team-control-protocol";
import type { TeamContextStore } from "./team-context-store";
import { teamRoleOperationGrants, type TeamRoleAttempt } from "./team-role-attempt-store";
import { recoverTeamVisualOperationStarts } from "./team-visual-operation-start";
import { readTeamToolResultReceipt } from "./team-tool-result-receipt";
import { parseTeamCommandTestBinding } from "./team-command-test-contract";
import { readTeamCommandTestStart } from "./team-command-test-journal";
import { recoverTeamRuntimeCapturePublications } from "./team-runtime-capture-recovery";

export interface TeamOperationFactRecovery {
  attempt: TeamRoleAttempt; run: Record<string, unknown>; store: TeamContextStore;
  authGeneration: number; transport: TeamControlTransport; signal: AbortSignal; assertScope(): void;
  captureWorker?: string; captureProofDirectory?: string;
  /** Opening a desktop view may deliver saved terminal bytes, never recover execution/publication. */
  savedResultsOnly?: boolean;
}
const invalid = (): never => { throw Error("team_operation_fact_recovery_invalid"); };
const record = (value: unknown): Record<string, any> => {
  if (!value || typeof value !== "object" || Array.isArray(value)) return invalid();
  return value as Record<string, any>;
};

/** Original dispatcher outboxes have a fixed run-selector prefix. Removing
 * only that prefix preserves every original result byte and member order. */
export function teamOperationResultBody(raw: string, runId: string): Buffer {
  const parsed = record(parseTeamJSON(raw));
  if (Object.keys(parsed).sort().join(",") !== "client_instance_id,operation_id,result,run_id,state" || parsed.run_id !== runId) invalid();
  const prefix = JSON.stringify({ run_id: runId }).slice(0, -1) + ",";
  if (!raw.startsWith(prefix)) invalid();
  return Buffer.from("{" + raw.slice(prefix.length));
}

/** Facts only: no protected credential restore, tool mapper, process, Begin,
 * role completion, coordinator replan or logical-lock release is available. */
export async function recoverTeamOperationFacts(p: TeamOperationFactRecovery): Promise<void> {
  const errors: unknown[] = [];
  for (const grant of teamRoleOperationGrants(p.attempt)) {
    // A private facts-only view restores the original receipt's generation.
    // The stored attempt/current grant and every execution permission stay unchanged.
    const facts = { ...p, attempt: { ...p.attempt, grant, threadGeneration: grant.binding.threadGeneration } };
    try { await recoverTeamOperationResults(facts); } catch (error) { errors.push(error); }
    if (p.savedResultsOnly) continue;
    let startsVerified = false;
    try { await recoverTeamVisualOperationStarts(facts); startsVerified = true; } catch (error) { errors.push(error); }
    if (startsVerified) try { recoverTeamRuntimeCapturePublications(facts, p.captureWorker, p.captureProofDirectory); } catch (error) { errors.push(error); }
  }
  if (errors.length) throw new AggregateError(errors, "team_operation_fact_recovery_incomplete");
}

async function recoverTeamOperationResults(p: TeamOperationFactRecovery): Promise<void> {
  const a = p.attempt, b = a.grant?.binding;
  if (!b) return;
  const commandJournal = p.store.commandTestJournal(), commands = commandJournal.forGrant(a.seed.runId, b.grantId);
  if (!commands.length && !p.store.operationResultOutboxForGrant(a.seed.runId, b.grantId).length) return;
  const r = p.store.registration, run = p.run;
  const check = () => { p.assertScope(); p.signal.throwIfAborted(); };
  check();
  if (a.grant!.reference.bindingDigest !== teamBytesDigest(canonicalJSON(b))
    || b.accountScope !== r.accountScope || b.workspaceId !== r.workspaceId || b.workspaceEpoch !== r.workspaceEpoch
    || b.physicalWorkspaceId !== r.physical.physicalId || b.projectKey !== r.projectKey
    || b.runId !== a.seed.runId || b.taskId !== a.seed.taskId || b.runVersion !== a.seed.runVersion || b.workerEpoch !== a.seed.workerEpoch
    || b.threadGeneration !== a.threadGeneration || b.role !== a.seed.role
    || run.id !== b.runId || run.client_instance_id !== b.clientInstanceId || run.workspace_id !== b.workspaceId || run.workspace_epoch !== b.workspaceEpoch
    || !Number.isSafeInteger(run.version) || Number(run.version) < b.runVersion || !Number.isSafeInteger(run.worker_epoch) || Number(run.worker_epoch) < b.workerEpoch
    || !Array.isArray(run.tasks) || !run.tasks.some(task => task?.id === b.taskId && task.role_key === b.role)) invalid();
  for (const key of Object.keys(a.scope) as (keyof typeof a.scope)[]) if (a.scope[key] !== b[key]) invalid();
  for (const { key, row } of commands) {
    check(); const command = parseTeamCommandTestBinding(row.bindingRaw).document, original = p.store.operationResultInput(key), op = original.operation;
    const bundle = record(parseTeamJSON(a.seed.bundleRaw)), { bundle_digest: digest, ...content } = bundle;
    if (digest !== b.bundleDigest || teamBytesDigest(canonicalJSON(content)) !== digest || command.bundle_digest !== digest
      || command.operation_id !== original.remoteId || command.operation_key !== key || command.run_id !== b.runId || command.task_id !== b.taskId
      || command.grant_id !== b.grantId || command.client_instance_id !== b.clientInstanceId || command.workspace_id !== b.workspaceId || command.workspace_epoch !== b.workspaceEpoch
      || command.plan_version !== b.runVersion || command.worker_epoch !== b.workerEpoch || command.reviewer_role_key !== b.role
      || command.input_snapshot_id !== bundle.input_snapshot_id || op.tool !== "command_test_v1" || !b.allowedTools.includes(op.tool)
      || op.ownerScope !== b.accountScope || op.authGeneration !== "scope-" + b.authGeneration || op.executionId !== b.runId || op.grantId !== b.grantId
      || op.workspaceEpoch !== b.workspaceEpoch || op.grantRevision !== String(b.workerEpoch) || op.assignmentRevision !== String(b.runVersion)
      || canonicalJSON(op.args) !== canonicalJSON(parseTeamJSON(row.argsRaw))) invalid();
    const policies = Array.isArray(bundle.inputs) ? bundle.inputs.filter(v => v.key === "command_test_policy_" + command.policy_digest) : [];
    if (policies.length !== 1 || policies[0].state !== "loaded" || policies[0].digest !== command.policy_digest || policies[0].version !== command.policy_digest
      || typeof policies[0].body !== "string" || teamBytesDigest(policies[0].body) !== command.policy_digest) invalid();
    const policy = record(parseTeamJSON(policies[0].body));
    if (policy.scope?.registration_id !== row.registrationId || policy.scope?.owner_key !== command.owner_key || policy.scope?.run_id !== b.runId
      || policy.scope?.task_id !== b.taskId || policy.scope?.client_instance_id !== b.clientInstanceId || !["source", "spec", "runtime", "budget"].every(k => canonicalJSON(policy[k]) === canonicalJSON(command[k]))) invalid();
    if (row.terminal) {
      if (row.state !== "terminal" || teamBytesDigest(row.terminal.raw) !== row.terminal.sha256) invalid();
      const payload = record(parseTeamJSON(row.terminal.payload));
      if (payload.run_id !== b.runId || payload.operation_id !== original.remoteId || payload.client_instance_id !== b.clientInstanceId) invalid();
      check(); p.store.queueToolResult(key, row.terminal.payload);
    } else if (!p.savedResultsOnly) {
      // Unknown/authorized state never produces a new permit, even if lookup
      // says not_started. Keep original claimed bytes and observations.
      await readTeamCommandTestStart({ key, journal: commandJournal, transport: p.transport, signal: p.signal, check }); check();
    }
  }
  const generic = p.store.operationResultOutboxForGrant(a.seed.runId, b.grantId).filter(row => {
    if (teamBytesDigest(row.inputRaw) !== row.inputDigest) invalid();
    const input = record(parseTeamJSON(row.inputRaw));
    return input.tool !== "verify_task_files" && !(input.tool === "verify_image_assets" && input.args?.mode === "self");
  });
  for (const row of generic) {
    check(); const input = record(parseTeamJSON(row.inputRaw)), payload = record(parseTeamJSON(row.payload));
    if (!/^[a-f0-9]{64}$/.test(row.eventId) || !/^[a-f0-9]{32}$/.test(row.remoteId)
      || input.operationId !== row.eventId || input.executionId !== b.runId || input.ownerScope !== b.accountScope
      || input.authGeneration !== "scope-" + b.authGeneration || input.workspaceEpoch !== b.workspaceEpoch || input.grantId !== b.grantId
      || input.grantRevision !== String(b.workerEpoch) || input.assignmentRevision !== String(b.runVersion) || !b.allowedTools.includes(input.tool)
      || payload.operation_id !== row.remoteId || payload.client_instance_id !== b.clientInstanceId
      || ![...(input.tool === "command_test_v1" ? ["prepared"] : []), "completed", "failed", "unknown"].includes(row.localState) || !["completed", "failed", "canceled", "unknown"].includes(payload.state)) invalid();
    const local = row.resultRaw ? record(parseTeamJSON(row.resultRaw)) : {};
    if (input.tool === "command_test_v1") {
      const saved = commands.find(v => v.key === row.eventId)?.row.terminal;
      if (!saved || saved.payload !== row.payload) invalid();
    } else if (row.localState === "completed") {
      const facts = local.operationFacts === undefined ? local : { success: local.success, facts: local.operationFacts, ...(local.artifacts ? { artifacts: local.artifacts } : {}) };
      if (payload.state !== (local.success === true ? "completed" : "failed") || canonicalJSON(payload.result) !== canonicalJSON(facts)) invalid();
    } else if (payload.state === "unknown") {
      if (canonicalJSON(payload.result) !== canonicalJSON(local)) invalid();
    } else if (!["failed", "canceled"].includes(payload.state) || canonicalJSON(payload.result) !== canonicalJSON({ dispatch: "not_started" })
      || local.result !== undefined) invalid();
    const body = teamOperationResultBody(row.payload, b.runId), abort = new AbortController(), cancel = () => abort.abort(p.signal.reason);
    p.signal.addEventListener("abort", cancel, { once: true });
    const timer = setTimeout(() => abort.abort(Error("team_operation_fact_recovery_timeout")), 5000);
    let rejectAbort!: () => void;
    const stop = new Promise<never>((_, reject) => { rejectAbort = () => reject(abort.signal.reason); abort.signal.addEventListener("abort", rejectAbort, { once: true }); });
    const assertCurrent = () => { check(); abort.signal.throwIfAborted(); };
    const transport: TeamControlTransport = {
      teamContextCapabilities: async () => { assertCurrent(); const result = await p.transport.teamContextCapabilities(); assertCurrent(); return result; },
      teamControl: async (request, signal) => { assertCurrent(); const result = await p.transport.teamControl(request, signal); assertCurrent(); return result; },
    };
    try {
      if (p.signal.aborted) cancel();
      const response = await Promise.race([typedTeamClient(transport)("operation_result", body, { runId: b.runId }, abort.signal), stop]);
      assertCurrent();
      if (response.status !== 200 || decodeTeamControlJSON(response).success !== true) throw Error("team_operation_result_pending");
      const receipt = readTeamToolResultReceipt(new TextDecoder("utf8", { fatal: true }).decode(response.body), {
        operation_id: row.remoteId, operation_key: row.eventId, run_id: b.runId, task_id: b.taskId,
        grant_id: b.grantId, client_instance_id: b.clientInstanceId, tool_name: input.tool,
      }, row.payload);
      if (input.tool === "command_test_v1" && !receipt) throw Error("team_operation_receipt_required");
      p.store.acknowledgeOperationResult(row.eventId, row.payload, receipt);
    } finally { clearTimeout(timer); p.signal.removeEventListener("abort", cancel); abort.signal.removeEventListener("abort", rejectAbort); }
  }
}
