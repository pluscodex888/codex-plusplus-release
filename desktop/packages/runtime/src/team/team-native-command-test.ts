import { spawn } from "node:child_process";
import { lstatSync, mkdirSync } from "node:fs";
import { isAbsolute } from "node:path";
import { randomUUID } from "node:crypto";
import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { assertTeamCommandTestAdmission, projectTeamCommandTestIPC, teamCommandTestValue, type TeamCommandTestAdmission } from "./team-command-test-contract";
import { assertTeamCommandRuntimeExecutionTarget, type TeamCommandRuntimeExecutionTarget } from "./team-command-runtime-provider";
import { beginTeamCommandTest, commandTestStarted, commandTestHistoricalControl, type TeamCommandTestJournal } from "./team-command-test-journal";
import { TeamOwnedProcessLifecycle } from "./team-owned-process-lifecycle";
import { teamOwnedEnvironment } from "./team-owned-app-server";
import type { TeamControlTransport } from "./team-control-protocol";
import type { TeamContextStore } from "./team-context-store";
import type { PhysicalWorkspace } from "./team-workspace-lock";
import { teamOperationResultBody } from "./team-operation-fact-recovery";
import { readTeamToolResultReceipt } from "./team-tool-result-receipt";

const invalid = (): never => { throw Error("team_command_test_native_invalid"); };
function exact(v: any, keys: string, optional = ""): any {
  if (!v || typeof v !== "object" || Array.isArray(v)) invalid();
  const names = Object.keys(v), required = keys.split(","), allowed = required.concat(optional.split(","));
  if (required.some(k => !Object.hasOwn(v, k)) || names.some(k => !allowed.includes(k))) invalid(); return v;
}
function same(a: unknown, b: unknown): boolean { return canonicalJSON(a) === canonicalJSON(b); }
type Outbox = Pick<TeamContextStore, "operationResultInput" | "queueToolResult" | "acknowledgeOperationResult">;
interface Input {
  admission: TeamCommandTestAdmission; target: TeamCommandRuntimeExecutionTarget; argsRaw: string; grantToken: string;
  journal: TeamCommandTestJournal; outbox: Outbox; transport: TeamControlTransport;
  physical: PhysicalWorkspace; scratchParent: string; signal: AbortSignal;
  /** Live owner + actual workspace fence, also valid for historical facts. */
  assertScope(): void;
  /** Original grant/pre-tool gate; must never be reconstructed from admission. */
  assertExecution(): void;
}
// Hold the actual child object until exit; never reopen/kill a PID from disk.
const live = new Set<TeamOwnedProcessLifecycle>();

function physicalIdentity(p: Input) {
  p.assertScope(); const s = lstatSync(p.physical.canonicalRoot, { bigint: true });
  if (!s.isDirectory() || !s.ino || teamBytesDigest(JSON.stringify([String(s.dev), String(s.ino)])) !== p.physical.physicalId) invalid();
  return { volume: String(s.dev), file: String(s.ino) };
}
function originalOperation(p: Pick<Input, "outbox" | "admission" | "argsRaw">): void {
  const b = p.admission.binding.document, { operation: op, remoteId } = p.outbox.operationResultInput(b.operation_key);
  if (remoteId !== b.operation_id || op.operationId !== b.operation_key || op.executionId !== b.run_id
    || op.grantId !== b.grant_id || op.tool !== "command_test_v1" || op.workspaceEpoch !== b.workspace_epoch
    || op.assignmentRevision !== String(b.plan_version) || op.grantRevision !== String(b.worker_epoch) || !same(op.args, parseTeamJSON(p.argsRaw))) invalid();
}
function unknownFacts(admission: TeamCommandTestAdmission): Record<string, any> {
  const b = admission.binding.document;
  return { schema: "team-command-test-facts/v1", operation_id: b.operation_id, binding_digest: admission.binding.digest,
    spec_sha256: b.spec.sha256, source_sha256: b.source.sha256, runtime: b.runtime, source_revalidated: false, runtime_revalidated: false, cases: [], status: "unknown" };
}

/** Pure translation of the measured native worker's original frame. Native
 * numbers in observed remain exact JSON strings for the existing server DTO. */
export function teamCommandTestNativeFacts(raw: string, admission: TeamCommandTestAdmission,
  recorded: readonly { fact: ReturnType<typeof commandTestStarted> }[], sourceCurrent: boolean): Record<string, any> {
  const observed = new Map<number, string>();
  const frame = parseTeamJSON(raw, (path, token) => { if (path.length === 4 && path[0] === "result" && path[1] === "cases" && path[3] === "observed") observed.set(Number(path[2]), token); }) as any;
  const r = exact(frame.result, "profile,operation_id,binding_digest,source_sha256,node_sha256,runner_sha256,source_file_identity,scratch_directory,status,cases"), b = admission.binding.document;
  if (r.profile !== "node-json-function/v1" || r.operation_id !== b.operation_id || r.binding_digest !== admission.binding.digest
    || r.source_sha256 !== b.source.sha256 || r.node_sha256 !== b.runtime.node_sha256 || r.runner_sha256 !== b.runtime.runner_sha256
    || typeof r.source_file_identity !== "string" || Buffer.byteLength(r.source_file_identity) > 1024
    || !Array.isArray(r.cases) || r.cases.length > admission.binding.spec.cases.length) invalid();
  const facts = unknownFacts(admission), seen = new Set<string>(); let total = 0, complete = true;
  facts.cases = r.cases.map((v: unknown, i: number) => {
    const c = exact(v, "case_id,input_sha256,reply_kind,observed,output_sha256,started_at,duration_ms,process_created_at_100ns,sid,filter_ids,status,exit"), want = admission.binding.spec.cases[i];
    if (c.case_id !== want.caseId || c.input_sha256 !== teamBytesDigest(want.inputRaw) || seen.has(c.case_id)) invalid(); seen.add(c.case_id);
    const start = recorded.find(s => s.fact.case_id === c.case_id)?.fact;
    if (!start) return invalid();
    if (c.process_created_at_100ns !== start.process_created_at_100ns || c.sid !== start.sid || !same(c.filter_ids, start.filter_ids)) invalid();
    const exit = exact(c.exit, "pid,exit_code,terminated,active_processes,network_rules_removed"), time = Date.parse(c.started_at);
    if (exit.pid !== start.pid || !Number.isSafeInteger(exit.exit_code) || exit.exit_code < 0 || exit.exit_code > 4294967295
      || typeof exit.terminated !== "boolean" || !Number.isSafeInteger(exit.active_processes) || exit.active_processes < 0 || typeof exit.network_rules_removed !== "boolean"
      || typeof c.started_at !== "string" || !Number.isSafeInteger(time) || time < b.admitted_at_ms || time > b.expires_at_ms
      || !Number.isSafeInteger(c.duration_ms) || c.duration_ms < 0 || c.duration_ms > 32000 || c.duration_ms > b.expires_at_ms + 2000 - time) invalid();
    const validExit = !exit.terminated && exit.active_processes === 0 && exit.network_rules_removed && c.duration_ms <= 4000;
    let status = "unknown", value: string | undefined;
    if (c.reply_kind === "value") {
      value = teamCommandTestValue(observed.get(i)!); total += Buffer.byteLength(value);
      if (teamBytesDigest(value) !== c.output_sha256) invalid();
      if (validExit && exit.exit_code === 0 && ["pass", "fail"].includes(c.status)) status = c.status;
    } else {
      if (c.output_sha256 !== "" || c.observed !== null) invalid();
      if (c.reply_kind === "exception" && validExit && exit.exit_code === 1) status = "fail";
    }
    if (status !== c.status) invalid(); if (status === "unknown") complete = false;
    return { case_id: c.case_id, input_sha256: c.input_sha256, ...(value === undefined ? {} : { observed_json: value, output_sha256: c.output_sha256 }),
      ...(c.reply_kind ? { reply_kind: c.reply_kind } : {}), started_at_ms: time, duration_ms: c.duration_ms, status,
      windows: { started: { pid: start.pid, process_created_at_100ns: start.process_created_at_100ns, sid: start.sid, filter_ids: start.filter_ids }, exit } };
  });
  if (total > 262144) invalid();
  const all = complete && sourceCurrent && frame.state === "completed" && frame.cleanup_pending === false
    && facts.cases.length === admission.binding.spec.cases.length && recorded.length === facts.cases.length && r.source_file_identity.trim() !== "";
  if (all) {
    facts.source_revalidated = true; facts.runtime_revalidated = true; facts.snapshot_sha256 = b.source.sha256; facts.source_file_identity = r.source_file_identity;
    facts.status = facts.cases.some((c: any) => c.status === "fail") ? "fail" : "pass";
    if (r.status !== facts.status) invalid();
  }
  return facts;
}

/** Closed execution entry: caller must already have an original prepared
 * operation and authenticated admission. This exports no tool/capability. */
export async function executeTeamCommandTestOperation(p: Input): Promise<{ facts: Record<string, any>; payload: string }> {
  p = Object.freeze({ ...p, physical: Object.freeze({ ...p.physical }) }); assertTeamCommandTestAdmission(p.admission);
  const b = p.admission.binding.document, key = b.operation_key;
  const scope = () => { p.assertScope(); physicalIdentity(p); originalOperation(p); };
  const execute = () => { scope(); p.signal.throwIfAborted(); p.assertExecution(); assertTeamCommandRuntimeExecutionTarget(p.target); if (Date.now() >= b.expires_at_ms) invalid(); };
  execute(); if (!isAbsolute(p.scratchParent) || !isAbsolute(p.physical.canonicalRoot)) invalid();
  const lease = await beginTeamCommandTest({ ...p, check: execute }); execute();
  const projection = projectTeamCommandTestIPC(p.admission, p.target, lease.start, Date.now());
  execute(); p.journal.claimWorker(lease); execute();
  mkdirSync(p.scratchParent, { recursive: true }); execute();
  const child = spawn(projection.workerExecutable, ["--team-command-test"], { windowsHide: true, shell: false, stdio: "pipe", env: teamOwnedEnvironment(process.env) });
  const life = new TeamOwnedProcessLifecycle(child, randomUUID()); live.add(life);
  child.once("exit", () => live.delete(life)); child.once("error", () => { if (child.pid === undefined) live.delete(life); });
  let buffer = "", total = 0, frames = 0, controls = 0, terminal = "", revoked = false, closed = false, failure: unknown;
  const decoder = new TextDecoder("utf8", { fatal: true }), deadline = performance.now() + Math.max(0, b.expires_at_ms - Date.now());
  let cleanupTimer: ReturnType<typeof setTimeout> | undefined;
  let resolveDone!: () => void; const done = new Promise<void>(resolve => { resolveDone = resolve; });
  const control = (action: string, challenge = "") => {
    if (closed || controls >= 100 || child.stdin.destroyed) return;
    if (action === "launch" || action === "started_ack") execute();
    controls++; child.stdin.write(JSON.stringify({ version: 1, action, operation_key: key, binding_digest: projection.bindingDigest, challenge }) + "\n");
  };
  const revoke = (error: unknown) => {
    if (revoked) return; revoked = true; failure = error;
    try { control("cancel"); } catch { child.stdin.destroy(); }
    cleanupTimer = setTimeout(() => { life.terminate(); resolveDone(); }, 4000);
  };
  const frame = (raw: string) => {
    if (++frames > 130 || Buffer.byteLength(raw) > 600 * 1024 || terminal) invalid();
    const f = exact(parseTeamJSON(raw), "version,primitive,operation_key,operation_id,binding_digest,server_binding_digest,state,challenge,started,started_events,result,cleanup_pending,cleanup_deadline_ms", "error_code");
    if (f.version !== 1 || f.primitive !== "windows-team-command-test-ipc/v1" || f.operation_key !== key || f.operation_id !== b.operation_id
      || f.binding_digest !== projection.bindingDigest || f.server_binding_digest !== p.admission.binding.digest || typeof f.cleanup_pending !== "boolean"
      || !Number.isSafeInteger(f.cleanup_deadline_ms) || f.cleanup_deadline_ms < 0 || !Array.isArray(f.started_events) || f.started_events.length > 16) invalid();
    const prior = p.journal.read(key)!.started;
    for (let i = 0; i < prior.length; i++) if (!same(f.started_events[i], prior[i].fact)) invalid();
    if (f.state === "launch_required") {
      if (revoked || f.result !== null || f.started !== null || f.started_events.length !== 0) return;
      execute(); if (p.journal.claimLaunch(key, f.challenge)) { execute(); control("launch", f.challenge); }
    } else if (f.state === "started") {
      if (revoked) return;
      if (f.result !== null || !same(f.started_events.at(-1), f.started)) invalid();
      execute(); if (p.journal.recordStarted(key, f.challenge, f.started)) { execute(); control("started_ack", f.challenge); }
    } else if (f.state === "running" || f.state === "stopping") {
      if (f.result !== null || f.challenge !== "") invalid();
    } else if (f.state === "completed" || f.state === "unknown") {
      if (f.challenge !== "" || f.result === null) invalid(); terminal = raw;
    } else invalid();
  };
  child.stdin.on("error", revoke); child.on("error", error => { revoke(error); if (child.pid === undefined) resolveDone(); });
  child.once("close", () => { closed = true; try { buffer += decoder.decode(); } catch (e) { failure ??= e; } resolveDone(); }); child.stderr.on("data", () => revoke(Error("team_command_test_worker_stderr")));
  child.stdout.on("data", (chunk: Buffer) => {
    try {
      total += chunk.length; if (total > 8 * 1024 * 1024) invalid(); buffer += decoder.decode(chunk, { stream: true });
      if (Buffer.byteLength(buffer) > 600 * 1024 + 1 && !buffer.includes("\n")) invalid();
      let at: number; while ((at = buffer.indexOf("\n")) >= 0) { const raw = buffer.slice(0, at); buffer = buffer.slice(at + 1); frame(raw); }
    } catch (error) { revoke(error); }
  });
  const abort = () => revoke(p.signal.reason ?? Error("team_command_test_canceled")); p.signal.addEventListener("abort", abort, { once: true });
  const timeout = setTimeout(() => revoke(Error("team_command_test_timeout")), Math.max(0, deadline - performance.now()));
  const query = setInterval(() => { try { if (!terminal) { if (!revoked) execute(); control("query"); } } catch (e) { revoke(e); } }, 500);
  try {
    execute(); p.journal.recordWorker(key, life.runtimeInstanceId, child.pid ?? null); execute();
    child.stdin.write(JSON.stringify({ version: 1, action: "prepare", operation_key: key, binding_body: projection.bindingBody,
      binding_digest: projection.bindingDigest, root: p.physical.canonicalRoot, root_identity: physicalIdentity(p), scratch_parent: p.scratchParent,
      node_executable: projection.nodeExecutable }) + "\n");
    await done;
  } catch (e) { revoke(e); await done; }
  finally { clearTimeout(timeout); clearInterval(query); if (cleanupTimer) clearTimeout(cleanupTimer); p.signal.removeEventListener("abort", abort); }
  let exit = life.observedExit();
  if (!exit) { try { exit = await life.stop(0, 2000); } catch (e) { failure ??= e; } }
  scope();
  let facts = unknownFacts(p.admission), current = false;
  try { assertTeamCommandRuntimeExecutionTarget(p.target); current = true; } catch { /* Historical facts remain reportable; no new launch. */ }
  if (terminal && exit && exit.exitCode === 0 && !exit.signal && !buffer.trim()) {
    try { facts = teamCommandTestNativeFacts(terminal, p.admission, p.journal.read(key)!.started, current && !failure); } catch { /* Preserve original terminal bytes, report unknown. */ }
  }
  const payload = JSON.stringify({ run_id: b.run_id, operation_id: b.operation_id, client_instance_id: b.client_instance_id,
    // Completion of a measured check is distinct from its pass/fail verdict.
    // The server records a known failed assertion as completed observations.
    state: facts.status === "unknown" ? "unknown" : "completed", result: { success: facts.status !== "unknown", facts } });
  scope(); p.journal.finish(key, terminal, exit ?? null, payload); scope();
  queueTeamCommandTestRecordedResult(p); return { facts, payload };
}

/** Replays only a previously frozen terminal payload across the journal/outbox
 * crash window. No fresh target, grant, Begin or native worker is involved. */
export function queueTeamCommandTestRecordedResult(p: Pick<Input, "admission" | "journal" | "outbox" | "argsRaw" | "assertScope">): string {
  p.assertScope(); assertTeamCommandTestAdmission(p.admission); originalOperation(p);
  const row = p.journal.read(p.admission.binding.document.operation_key);
  if (!row?.terminal || row.state !== "terminal" || row.bindingRaw !== p.admission.binding.rawBody || row.argsRaw !== p.argsRaw
    || row.registrationId !== p.admission.registrationId || teamBytesDigest(row.terminal.raw) !== row.terminal.sha256) return invalid();
  p.assertScope(); p.outbox.queueToolResult(p.admission.binding.document.operation_key, row.terminal.payload); return row.terminal.payload;
}

/** Reuses the original result outbox and endpoint; missing/changed receipt
 * stays pending. No result retry can call Begin or spawn a process. */
export async function deliverTeamCommandTestResult(p: Pick<Input, "admission" | "argsRaw" | "outbox" | "transport" | "assertScope" | "signal">, payload: string) {
  const b = p.admission.binding.document, check = () => { p.signal.throwIfAborted(); p.assertScope(); originalOperation(p); };
  check(); const body = parseTeamJSON(payload) as any;
  if (body.run_id !== b.run_id || body.operation_id !== b.operation_id || body.client_instance_id !== b.client_instance_id) invalid();
  const response = await commandTestHistoricalControl({ ...p, check, action: "operation_result", body: teamOperationResultBody(payload, b.run_id), runId: b.run_id }); check();
  if (response.status !== 200) throw Error("team_operation_result_pending");
  const receipt = readTeamToolResultReceipt(new TextDecoder("utf8", { fatal: true }).decode(response.body), { operation_id: b.operation_id,
    operation_key: b.operation_key, run_id: b.run_id, task_id: b.task_id, grant_id: b.grant_id, client_instance_id: b.client_instance_id, tool_name: "command_test_v1" }, payload);
  if (!receipt) throw Error("team_operation_receipt_required"); check(); p.outbox.acknowledgeOperationResult(b.operation_key, payload, receipt); return receipt;
}
