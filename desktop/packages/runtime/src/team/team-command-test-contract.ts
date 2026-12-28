import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamDigest, teamIdentifier } from "./team-context-protocol";
import { assertTeamCommandRuntimeExecutionTarget, type TeamCommandRuntimeExecutionTarget } from "./team-command-runtime-provider";
import { teamReadId } from "./team-read-protocol";

// Mirrors frozen New API dto/team_command_contract.go and
// service/team_command_test_contract.go. No tool/capability is exported here.
export const TEAM_COMMAND_TEST_BUDGET = Object.freeze({ spec_bytes: 32768, source_bytes: 262144, case_count: 16,
  value_bytes: 16384, output_bytes: 262144, frame_bytes: 32768, case_pipe_bytes: 131072, case_ms: 2000,
  operation_ms: 30000, cleanup_ms: 2000, memory_bytes: 268435456, processes: 1, facts_bytes: 1048576 });
const bindingKeys = "schema,runner_profile,operation_id,operation_key,grant_id,owner_key,project_id,run_id,task_id,reviewer_role_key,client_instance_id,workspace_id,workspace_epoch,plan_version,worker_epoch,input_snapshot_id,bundle_digest,policy_digest,admitted_at_ms,expires_at_ms,grant_expires_at_ms,task_deadline_ms,source,spec,runtime,budget";
const runtimeKeys = "platform,candidate_id,node_version,node_sha256,runner_sha256,worker_sha256,isolation_evidence_digest";
const correlationKeys = "operation_key,grant_id,owner_key,project_id,run_id,task_id,reviewer_role_key,client_instance_id,workspace_id,workspace_epoch,plan_version,worker_epoch,input_snapshot_id,bundle_digest,policy_digest";
function invalid(): never { throw Error("team_command_test_contract_invalid"); }
function exact(v: unknown, keys: string): Record<string, any> {
  if (!v || typeof v !== "object" || Array.isArray(v) || Object.keys(v).sort().join(",") !== keys.split(",").sort().join(",")) invalid();
  return v as Record<string, any>;
}
function integer(v: unknown): number { if (!Number.isSafeInteger(v) || Number(v) < 1) invalid(); return Number(v); }
function id(v: unknown): void { if (typeof v !== "string" || !/^[a-f0-9]{32}$/.test(v)) invalid(); }
function rawJSON(raw: string, limit: number, numbers?: (token: string) => void, tokens?: (path: readonly string[], raw: string) => void): any {
  if (typeof raw !== "string" || !Buffer.byteLength(raw) || Buffer.byteLength(raw) > limit) invalid();
  return parseTeamJSON(raw, tokens, numbers);
}
function controlNumber(token: string): void { if (!/^(?:0|[1-9][0-9]*)$/.test(token) || !Number.isSafeInteger(Number(token))) invalid(); }
function finiteValueNumber(token: string): void {
  if (!Number.isFinite(Number(token))) invalid();
  const [mantissa, exponent = "0"] = token.toLowerCase().split("e");
  const digits = mantissa.replace(/[-.]/g, "").replace(/^0+/, "");
  if (!digits) return; // Go short-circuits zero before exponent expansion.
  const e = BigInt(exponent), bound = BigInt(token.length + 400);
  if (e > bound || e < -bound) invalid();
  const scale = Number(e) - (mantissa.split(".")[1]?.length ?? 0);
  const integral = scale >= 0 || -scale <= digits.length && digits.endsWith("0".repeat(-scale));
  if (integral && Math.abs(Number(token)) > Number.MAX_SAFE_INTEGER) invalid();
}
/** Returns original JSON value bytes. Never roundtrip these through Number or JCS. */
export function teamCommandTestValue(raw: string): string {
  rawJSON(raw, 16384, finiteValueNumber); return raw;
}
function path(v: unknown, suffix: string): string {
  if (typeof v !== "string" || !v || Buffer.byteLength(v) > 4096 || !v.endsWith(suffix)
    || /[\\:\x00-\x1f\x7f-\x9f*?<>"|]/u.test(v)) invalid();
  for (const part of v.split("/")) {
    if (!part || part === "." || part === ".." || [".git", ".aiopentool"].includes(part.toLowerCase())
      || part.toLowerCase().startsWith(".team-new-") || /[. ]$/.test(part)
      || /^(?:CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\.|$)/i.test(part)) invalid();
  }
  return v;
}
export interface TeamCommandTestRawCase { readonly caseId: string; readonly inputRaw: string; readonly expectedRaw: string }
export interface TeamCommandTestSpec { readonly rawBody: string; readonly document: Readonly<Record<string, any>>; readonly cases: readonly TeamCommandTestRawCase[] }
function freeze<T>(v: T): T { if (v && typeof v === "object") { for (const x of Object.values(v)) freeze(x); Object.freeze(v); } return v; }
export function parseTeamCommandTestSpec(raw: string): TeamCommandTestSpec {
  const tokens = new Map<string, string>();
  const spec = exact(rawJSON(raw, 32768, finiteValueNumber, (p, token) => {
    if (p.length === 3 && p[0] === "cases" && ["input", "expected"].includes(p[2])) tokens.set(p.join("."), token);
  }), "schema,runner_profile,entry_file_id,export,cases,coverage");
  if (spec.schema !== "team-command-test-spec/v1" || spec.runner_profile !== "node-json-function/v1" || spec.export !== "run"
    || !Array.isArray(spec.cases) || spec.cases.length < 1 || spec.cases.length > 16
    || !Array.isArray(spec.coverage) || spec.coverage.length < 1 || spec.coverage.length > 128) invalid();
  teamIdentifier(spec.entry_file_id); const ids = new Set<string>(), covered = new Set<string>(), acceptance = new Set<string>();
  const cases = spec.cases.map((v: unknown, i: number) => {
    const c = exact(v, "case_id,input,expected"), caseId = teamIdentifier(c.case_id);
    if (ids.has(caseId)) invalid(); ids.add(caseId);
    return Object.freeze({ caseId, inputRaw: teamCommandTestValue(tokens.get(`cases.${i}.input`)!), expectedRaw: teamCommandTestValue(tokens.get(`cases.${i}.expected`)!) });
  });
  for (const value of spec.coverage) {
    const c = exact(value, "acceptance_id,case_ids"), key = teamIdentifier(c.acceptance_id);
    if (acceptance.has(key) || !Array.isArray(c.case_ids) || !c.case_ids.length || c.case_ids.length > 16 || new Set(c.case_ids).size !== c.case_ids.length) invalid();
    acceptance.add(key); for (const caseId of c.case_ids) { if (!ids.has(caseId)) invalid(); covered.add(caseId); }
  }
  if (covered.size !== ids.size) invalid();
  return Object.freeze({ rawBody: raw, document: freeze(spec), cases: Object.freeze(cases) });
}
export function parseTeamCommandTestArgs(raw: string): Readonly<Record<string, any>> {
  const a = exact(rawJSON(raw, 4096, controlNumber), "policy_digest,spec_path,spec_sha256,submission_id");
  teamDigest(a.policy_digest); teamDigest(a.spec_sha256); path(a.spec_path, ".json"); id(a.submission_id); return freeze(a);
}
export interface TeamCommandTestBinding { readonly rawBody: string; readonly digest: string; readonly document: Readonly<Record<string, any>>; readonly spec: TeamCommandTestSpec }
const bindings = new WeakSet<TeamCommandTestBinding>();
/** Historical shape validation only. No server grant or launch right follows. */
export function parseTeamCommandTestBinding(raw: string): TeamCommandTestBinding {
  const b = exact(rawJSON(raw, 65536, controlNumber), bindingKeys), s = exact(b.source, "task_id,role_key,submission_id,receipt_id,result_digest,bundle_digest,file_id,path,artifact_ref,operation_id,sha256"),
    spec = exact(b.spec, "context_receipt_id,input_key,input_ref,path,sha256,body"), runtime = exact(b.runtime, runtimeKeys);
  if (b.schema !== "team-command-test-binding/v1" || b.runner_profile !== "node-json-function/v1"
    || canonicalJSON(b.budget) !== canonicalJSON(TEAM_COMMAND_TEST_BUDGET)) invalid();
  for (const v of [b.operation_id,b.grant_id,b.project_id,b.run_id,b.task_id,b.input_snapshot_id,s.task_id,s.submission_id,s.receipt_id,s.operation_id,spec.context_receipt_id]) id(v);
  for (const v of [b.reviewer_role_key,s.role_key,b.client_instance_id,b.workspace_id,b.workspace_epoch,s.file_id,runtime.candidate_id]) teamIdentifier(v);
  for (const v of [b.operation_key,b.owner_key,b.bundle_digest,b.policy_digest,s.result_digest,s.bundle_digest,s.sha256,spec.sha256,
    runtime.node_sha256,runtime.runner_sha256,runtime.worker_sha256,runtime.isolation_evidence_digest]) teamDigest(v);
  integer(b.plan_version); integer(b.worker_epoch);
  if (s.task_id === b.task_id || s.role_key === b.reviewer_role_key || s.artifact_ref !== "artifact:" + s.operation_id + ":" + path(s.path, ".cjs")
    || spec.input_ref !== "file:" + path(spec.path, ".json") || spec.input_key !== "command_test_spec" || typeof spec.body !== "string" || teamBytesDigest(spec.body) !== spec.sha256
    || !["windows","linux"].includes(runtime.platform) || typeof runtime.node_version !== "string" || runtime.node_version.length > 128
    || !/^v[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$/.test(runtime.node_version)) invalid();
  for (const v of [b.admitted_at_ms,b.expires_at_ms,b.grant_expires_at_ms,b.task_deadline_ms]) integer(v);
  if (b.expires_at_ms <= b.admitted_at_ms || b.expires_at_ms - b.admitted_at_ms > 30000 || b.expires_at_ms > b.grant_expires_at_ms || b.expires_at_ms > b.task_deadline_ms) invalid();
  const parsed = parseTeamCommandTestSpec(spec.body); if (parsed.document.entry_file_id !== s.file_id) invalid();
  const value = Object.freeze({ rawBody: raw, digest: teamBytesDigest(raw), document: freeze(b), spec: parsed }); bindings.add(value); return value;
}
export interface TeamCommandTestAdmission { readonly binding: TeamCommandTestBinding; readonly registrationId: string; readonly teamId: string; readonly sessionId: string }
const admissions = new WeakSet<TeamCommandTestAdmission>();
export function assertTeamCommandTestAdmission(value: TeamCommandTestAdmission): void {
  if (!admissions.has(value) || !bindings.has(value.binding)) invalid();
}
export function parseTeamCommandTestAdmission(raw: string, expected: Readonly<Record<string, unknown>>, argsRaw: string, policyRaw: string): TeamCommandTestAdmission {
  const response = exact(rawJSON(raw, 131072, controlNumber), "success,data");
  const data = exact(response.data, "operation_id,operation_key,state,command_test_admission");
  const admission = exact(data.command_test_admission, "schema,binding_json,binding_sha256");
  if (response.success !== true || data.state !== "admitted" || admission.schema !== "team-command-test-admission/v1"
    || typeof admission.binding_json !== "string" || teamBytesDigest(admission.binding_json) !== admission.binding_sha256) invalid();
  const binding = parseTeamCommandTestBinding(admission.binding_json), b = binding.document, a = parseTeamCommandTestArgs(argsRaw);
  exact(expected, correlationKeys);
  for (const key of correlationKeys.split(",")) if (expected[key] !== b[key]) invalid();
  if (data.operation_id !== b.operation_id || data.operation_key !== b.operation_key || a.policy_digest !== b.policy_digest
    || a.spec_path !== b.spec.path || a.spec_sha256 !== b.spec.sha256 || a.submission_id !== b.source.submission_id) invalid();
  // The caller supplies this exact loaded role-bundle body, whose digest was
  // frozen before admission. Runtime registration ID comes from that policy.
  const policy = exact(rawJSON(policyRaw, 131072, controlNumber), "schema,authority,runner_profile,scope,input_snapshot_id,reviewer_role_key,source,spec,runtime,runtime_valid_until_ms,budget");
  const scope = exact(policy.scope, "registration_id,owner_key,team_id,project_id,binding_id,session_id,run_id,task_id,client_instance_id,workspace_id,workspace_epoch,plan_version,worker_epoch,capabilities_digest");
  if (teamBytesDigest(policyRaw) !== b.policy_digest || policy.schema !== "team-command-test-policy/v1" || policy.authority !== "accepted_plan"
    || policy.runner_profile !== b.runner_profile || policy.input_snapshot_id !== b.input_snapshot_id || policy.reviewer_role_key !== b.reviewer_role_key
    || integer(policy.runtime_valid_until_ms) < b.expires_at_ms) invalid();
  for (const key of ["source", "spec", "runtime", "budget"]) if (canonicalJSON(policy[key]) !== canonicalJSON(b[key])) invalid();
  for (const key of ["owner_key", "project_id", "run_id", "task_id", "client_instance_id", "workspace_id", "workspace_epoch", "plan_version", "worker_epoch"]) if (scope[key] !== b[key]) invalid();
  id(scope.registration_id); teamReadId(scope.team_id); teamIdentifier(scope.session_id); teamDigest(scope.binding_id); teamDigest(scope.capabilities_digest);
  const parsed = Object.freeze({ binding, registrationId: scope.registration_id, teamId: scope.team_id, sessionId: scope.session_id });
  admissions.add(parsed); return parsed;
}
/** A pure private projection. The future dispatcher must still own original
 * Begin + single-use durable launch claim; this function starts no process. */
export function projectTeamCommandTestIPC(admission: TeamCommandTestAdmission, target: TeamCommandRuntimeExecutionTarget,
  start: { operation_id: string; start_id: string; started_at_ms: number }, now: number): Readonly<{ bindingBody: string; bindingDigest: string; nodeExecutable: string; workerExecutable: string }> {
  assertTeamCommandTestAdmission(admission);
  const binding = admission.binding; assertTeamCommandRuntimeExecutionTarget(target); integer(now);
  exact(start, "operation_id,start_id,started_at_ms"); id(start.start_id); integer(start.started_at_ms);
  const b = binding.document, r = target.registration;
  if (start.operation_id !== b.operation_id || start.started_at_ms < b.admitted_at_ms || start.started_at_ms >= b.expires_at_ms || start.started_at_ms > now
    || now >= b.expires_at_ms || b.expires_at_ms > r.valid_until_ms || b.runtime.platform !== "windows"
    || canonicalJSON(b.runtime) !== canonicalJSON(r.runtime) || r.registration_id !== admission.registrationId
    || r.scope.team_id !== admission.teamId || r.scope.session_id !== admission.sessionId || r.scope.client_instance_id !== b.client_instance_id
    || r.scope.workspace_id !== b.workspace_id || r.scope.workspace_epoch !== b.workspace_epoch) invalid();
  const projection = { schema: "windows-team-command-test-input/v1", operation_id: b.operation_id, operation_key: b.operation_key,
    server_binding_digest: binding.digest, start_id: start.start_id, registration_id: r.registration_id,
    source_path: b.source.path, source_sha256: b.source.sha256, node_sha256: b.runtime.node_sha256,
    runner_sha256: b.runtime.runner_sha256, worker_sha256: b.runtime.worker_sha256, expires_at_ms: b.expires_at_ms };
  const cases = binding.spec.cases.map(c => '{"case_id":' + JSON.stringify(c.caseId) + ',"input":' + c.inputRaw + ',"expected":' + c.expectedRaw + '}').join(",");
  const bindingBody = JSON.stringify(projection).slice(0,-1) + ',"cases":[' + cases + ']}';
  assertTeamCommandRuntimeExecutionTarget(target);
  return Object.freeze({ bindingBody, bindingDigest: teamBytesDigest(bindingBody), nodeExecutable: target.nodeExecutable, workerExecutable: target.workerExecutable });
}
