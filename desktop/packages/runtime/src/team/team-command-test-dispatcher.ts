import { resolve } from "node:path";
import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { verifyTeamRoleBundle, type TeamModelGrant } from "./team-owned-provider";
import { TEAM_COMMAND_TEST_BUDGET, parseTeamCommandTestArgs, parseTeamCommandTestSpec, parseTeamCommandTestAdmission } from "./team-command-test-contract";
import { assertTeamCommandRuntimeExecutionTarget, type TeamCommandRuntimeExecutionTarget } from "./team-command-runtime-provider";
import type { TeamCommandTestJournal } from "./team-command-test-journal";
import { executeTeamCommandTestOperation, deliverTeamCommandTestResult } from "./team-native-command-test";
import { typedTeamClient } from "./team-control-client";
import type { TeamControlTransport } from "./team-control-protocol";
import type { PhysicalWorkspace } from "./team-workspace-lock";
import { TeamToolExecutionUnknown, type TeamToolOperation } from "./team-pre-tool-gate";
import type { OwnedTeamToolCall, OwnedTeamToolResult, TeamOwnedToolDispatcherPorts } from "./team-owned-tool-dispatcher";
import { teamToolReplyWithReceipt } from "./team-tool-result-receipt";

function invalid(): never { throw Error("team_command_test_policy_invalid"); }
const same = (a: unknown, b: unknown) => canonicalJSON(a) === canonicalJSON(b);
const scopeKeys = "registration_id,owner_key,team_id,project_id,binding_id,session_id,run_id,task_id,client_instance_id,workspace_id,workspace_epoch,plan_version,worker_epoch,capabilities_digest";
const policies = new WeakSet<TeamCommandTestPolicy>();

/** Reads a digest-verified loaded role bundle, before any admission response.
 * The caller's expected scope comes from the current owner/run/workspace and
 * frozen context receipt, never from model arguments or returned binding. */
export class TeamCommandTestPolicy {
  readonly raw: string;
  readonly digest: string;
  readonly paths: readonly string[];
  private readonly expected: Readonly<Record<string, unknown>>;
  private readonly document: Record<string, any>;
  constructor(bundle: Record<string, unknown>, grant: TeamModelGrant, expectedScope: Readonly<Record<string, unknown>>, target: TeamCommandRuntimeExecutionTarget) {
    verifyTeamRoleBundle(bundle, grant); assertTeamCommandRuntimeExecutionTarget(target);
    if (Object.keys(expectedScope).sort().join(",") !== scopeKeys.split(",").sort().join(",") || !Array.isArray(bundle.inputs)
      || !Array.isArray(bundle.allowed_tools) || !bundle.allowed_tools.includes("command_test_v1") || !Array.isArray(bundle.review_targets) || bundle.review_targets.length !== 1
      || expectedScope.run_id !== grant.run_id || expectedScope.task_id !== grant.task_id || expectedScope.client_instance_id !== grant.client_instance_id
      || expectedScope.project_id !== bundle.project_id || expectedScope.workspace_epoch !== bundle.workspace_epoch
      || expectedScope.registration_id !== target.registration.registration_id || expectedScope.team_id !== target.registration.scope.team_id
      || expectedScope.session_id !== target.registration.scope.session_id || expectedScope.workspace_id !== target.registration.scope.workspace_id
      || expectedScope.client_instance_id !== target.registration.scope.client_instance_id || expectedScope.workspace_epoch !== target.registration.scope.workspace_epoch) invalid();
    const keys = new Set<string>(); let selected: Record<string, any> | undefined;
    for (const value of bundle.inputs as Record<string, any>[]) {
      if (!value || typeof value.key !== "string" || keys.has(value.key)) invalid(); keys.add(value.key);
      if (!value.key.startsWith("command_test_policy_")) continue;
      if (selected || typeof value.body !== "string" || !value.body || Buffer.byteLength(value.body) > 131072
        || value.state !== "loaded" || value.digest !== teamBytesDigest(value.body) || value.version !== value.digest || value.key !== "command_test_policy_" + value.digest) invalid();
      selected = value;
    }
    if (!selected) invalid();
    const p = parseTeamJSON(selected.body) as Record<string, any>, review = bundle.review_targets[0] as Record<string, unknown>;
    if (!same(p.scope, expectedScope) || p.schema !== "team-command-test-policy/v1" || p.authority !== "accepted_plan" || p.runner_profile !== "node-json-function/v1"
      || p.input_snapshot_id !== bundle.input_snapshot_id || p.reviewer_role_key !== (bundle.role_snapshot as any)?.role_key
      || p.reviewer_role_key === review.role_key || !same(p.runtime, target.registration.runtime) || p.runtime_valid_until_ms !== target.registration.valid_until_ms
      || !same(p.budget, TEAM_COMMAND_TEST_BUDGET) || !p.spec || !p.source || p.spec.context_receipt_id !== bundle.input_snapshot_id || p.spec.input_key !== "command_test_spec"
      || p.spec.input_ref !== "file:" + p.spec.path || selected.source !== p.spec.input_ref || p.source.task_id !== review.task_id || p.source.role_key !== review.role_key
      || p.source.submission_id !== review.submission_id || p.source.result_digest !== review.result_digest
      || review.source_bundle_digest !== undefined && p.source.bundle_digest !== review.source_bundle_digest) invalid();
    const spec = parseTeamCommandTestSpec(p.spec.body); if (spec.document.entry_file_id !== p.source.file_id) invalid();
    for (const [key, path, sha, body] of [["command_test_spec", p.spec.path, p.spec.sha256, p.spec.body], ["command_test_entry", p.source.path, p.source.sha256, undefined]]) {
      const values = (bundle.inputs as Record<string, any>[]).filter(x => x.key === key); if (values.length !== 1) invalid(); const v = values[0];
      if (v.source !== "file:" + path || v.state !== "loaded" || v.version !== bundle.input_digest || v.digest !== sha || typeof v.body !== "string"
        || teamBytesDigest(v.body) !== sha || Buffer.byteLength(v.body) > 262144 || body !== undefined && v.body !== body) invalid();
    }
    this.raw = selected.body; this.digest = selected.digest; this.document = p;
    this.paths = Object.freeze([p.source.path, p.spec.path]);
    this.expected = Object.freeze({ grant_id: grant.grant_id, owner_key: expectedScope.owner_key, project_id: expectedScope.project_id,
      run_id: grant.run_id, task_id: grant.task_id, reviewer_role_key: p.reviewer_role_key, client_instance_id: grant.client_instance_id,
      workspace_id: expectedScope.workspace_id, workspace_epoch: expectedScope.workspace_epoch, plan_version: expectedScope.plan_version,
      worker_epoch: expectedScope.worker_epoch, input_snapshot_id: bundle.input_snapshot_id, bundle_digest: grant.bundle_digest, policy_digest: this.digest });
    policies.add(this); Object.freeze(this);
  }
  select(raw: string): ReturnType<typeof parseTeamCommandTestArgs> {
    if (!policies.has(this)) invalid(); const args = parseTeamCommandTestArgs(raw), p = this.document;
    if (args.policy_digest !== this.digest || args.spec_path !== p.spec.path || args.spec_sha256 !== p.spec.sha256 || args.submission_id !== p.source.submission_id) invalid();
    return args;
  }
  accept(raw: string, key: string, argsRaw: string) {
    this.select(argsRaw); return parseTeamCommandTestAdmission(raw, { operation_key: key, ...this.expected }, argsRaw, this.raw);
  }
}
export interface TeamCommandTestDispatcherOptions {
  policy: TeamCommandTestPolicy; target: TeamCommandRuntimeExecutionTarget; journal: TeamCommandTestJournal;
  physical: PhysicalWorkspace; scratchParent: string;
}

/** Project only already-validated native observations. Internal runtime and
 * evidence validation stay in this feature; callers receive usable outputs,
 * not its binding, source manifest, OS identity or process-control handles.
 * Each case is a process: never invent an aggregate exit code or raw stdout. */
export function teamCommandTestReply(facts: Record<string, any>): OwnedTeamToolResult {
  return { success: facts.status === "pass", operationFacts: facts,
    contentItems: [{ type: "inputText", text: JSON.stringify({
      schema: "team-command-result/v1", operation_ref: "operation:" + facts.operation_id,
      status: facts.status,
      checks: facts.cases.map((c: Record<string, any>) => ({
        name: c.case_id, status: c.status,
        output_json: c.observed_json ?? null,
        reply_kind: c.reply_kind || null,
        exit_code: c.windows?.exit?.exit_code ?? null,
        terminated: c.windows?.exit?.terminated ?? null,
      })),
      note: "Observed command results only. output_json is the returned JSON value, not raw stdout/stderr. Task acceptance and Git archival are separate.",
    }) }] };
}

/** Exact original operation and authority identity; never selects a process
 * executable from a model call or the legacy executor Node path. */
export function commandTestOperation(policy: TeamCommandTestPolicy, physical: PhysicalWorkspace, operation: TeamToolOperation): TeamToolOperation {
  if (!policies.has(policy) || operation.tool !== "command_test_v1") invalid();
  const args = policy.select(canonicalJSON(operation.args));
  return { ...operation, args, effect: "read", executionBackend: "windows-team-command-test/v1", canonicalPaths: policy.paths.map(p => resolve(physical.canonicalRoot, p)) };
}

/** Existing method82 admission -> original Begin -> fixed IPC -> original
 * result receipt. Installing this dispatcher does not advertise the tool. */
export class TeamCommandTestDispatcher {
  private readonly options: TeamCommandTestDispatcherOptions;
  constructor(private readonly p: TeamOwnedToolDispatcherPorts) {
    if (!p.commandTest || !policies.has(p.commandTest.policy) || !p.signal) invalid();
    this.options = Object.freeze({ ...p.commandTest, physical: Object.freeze({ ...p.commandTest.physical }) });
  }
  async execute(call: OwnedTeamToolCall, key: string): Promise<OwnedTeamToolResult> {
    const p = this.p, o = this.options, argsRaw = canonicalJSON(call.args), args = o.policy.select(argsRaw);
    call = { ...call, args }; const operation = p.operation(call, key);
    if (call.tool !== "command_test_v1" || operation.operationId !== key || operation.tool !== call.tool || operation.effect !== "read"
      || operation.executionBackend !== "windows-team-command-test/v1" || !same(operation.args, args)
      || !same(operation.canonicalPaths, o.policy.paths.map(path => resolve(o.physical.canonicalRoot, path)))) invalid();
    const scope = () => { p.assertOwnerScope(); };
    const check = () => { scope(); p.signal!.throwIfAborted(); p.gate.assertAuthorized(operation); assertTeamCommandRuntimeExecutionTarget(o.target); };
    let admitted: ReturnType<TeamCommandTestPolicy["accept"]> | undefined, payload: string | undefined;
    let result: OwnedTeamToolResult;
    try { result = await p.gate.run(operation, async () => {
      check();
      const abort = new AbortController(), deadline = performance.now() + 15000, cancel = () => abort.abort(p.signal!.reason);
      const timer = setTimeout(() => abort.abort(Error("team_command_test_admit_timeout")), 15000);
      let listener!: () => void;
      const stopped = new Promise<never>((_, reject) => { listener = () => reject(abort.signal.reason); abort.signal.addEventListener("abort", listener, { once: true }); });
      const fenced = () => { check(); abort.signal.throwIfAborted(); if (performance.now() >= deadline) invalid(); };
      const transport: TeamControlTransport = {
        teamContextCapabilities: async () => { fenced(); const v = await p.transport.teamContextCapabilities(); fenced(); return v; },
        teamControl: async (r, s) => { fenced(); const v = await p.transport.teamControl(r, s); fenced(); return v; },
      };
      p.signal!.addEventListener("abort", cancel, { once: true });
      try {
        const response = await Promise.race([typedTeamClient(transport)("operation_admit", Buffer.from(JSON.stringify({ grant_id: p.grant.grant_id,
          grant_token: p.grant.grant_token, client_instance_id: p.grant.client_instance_id, operation_key: key, tool_name: "command_test_v1", arguments: args })), { runId: p.grant.run_id }, abort.signal), stopped]);
        fenced(); if (response.status !== 200) throw Error("team_operation_admission_denied");
        admitted = o.policy.accept(new TextDecoder("utf8", { fatal: true }).decode(response.body), key, argsRaw);
        fenced(); p.journal.recordOperationAdmission(key, admitted.binding.document.operation_id);
      } finally { clearTimeout(timer); p.signal!.removeEventListener("abort", cancel); abort.signal.removeEventListener("abort", listener); }
      check(); const native = await executeTeamCommandTestOperation({ admission: admitted!, target: o.target, argsRaw, grantToken: p.grant.grant_token,
        journal: o.journal, outbox: p.journal, transport: p.transport, physical: o.physical, scratchParent: o.scratchParent, signal: p.signal!, assertScope: scope, assertExecution: check });
      payload = native.payload;
      const result = teamCommandTestReply(native.facts);
      if (native.facts.status === "unknown") throw new TeamToolExecutionUnknown(result);
      return result;
    }, value => value); } catch (error) {
      // Execution unknown still owns one immutable original fact payload. A
      // failed send stays in the original outbox; it cannot retry admission.
      if (admitted && payload) await deliverTeamCommandTestResult({ admission: admitted, argsRaw, outbox: p.journal,
        transport: p.transport, assertScope: scope, signal: p.signal! }, payload).catch(() => {});
      throw error;
    }
    scope();
    const receipt = await deliverTeamCommandTestResult({ admission: admitted!, argsRaw, outbox: p.journal, transport: p.transport, assertScope: scope, signal: p.signal! }, payload!);
    if (receipt.schema !== "team-command-test-receipt/v1" || receipt.state !== "completed"
      || receipt.status !== "pass" && receipt.status !== "fail") throw Error("team_command_test_reconcile_required");
    return { ...teamToolReplyWithReceipt(result, receipt), completion: { state: "completed", outcome: receipt.status } };
  }
}
