import { canonicalJSON, TeamContextError, teamBytesDigest } from "./team-context-protocol";
import { parseImageVerificationJSON, verificationPath } from "./team-native-image-verification";

export const TASK_FILE_LIMITS = Object.freeze({ spec: 32768, file: 65536, total: 131072, result: 262144 });
export const taskFileSHA = (value: unknown): value is string => typeof value === "string" && /^[a-f0-9]{64}$/.test(value);
export const taskFileID = (value: unknown): value is string => typeof value === "string" && /^[a-f0-9]{32}$/.test(value);
export const taskFileIdentifier = (value: unknown): value is string => typeof value === "string" && /^[A-Za-z0-9_.:-]{1,128}$/.test(value);
export function taskFileInvalid(): never { throw new TeamContextError("team_task_file_invalid", "fixed file verification authority or evidence changed", 409); }
export function taskFileExact(value: any, fields: string): Record<string, any> {
  if (!value || typeof value !== "object" || Array.isArray(value) || Object.keys(value).sort().join(",") !== fields.split(",").sort().join(",")) taskFileInvalid();
  return value;
}
export function taskFileJSON(raw: string, limit: number): any {
  if (typeof raw !== "string" || Buffer.byteLength(raw) > limit) taskFileInvalid();
  const value = parseImageVerificationJSON(raw);
  const visit = (item: any): void => {
    if (item === null || typeof item === "string" && /[\uD800-\uDFFF]/u.test(item)) taskFileInvalid();
    if (item && typeof item === "object") for (const [key, child] of Object.entries(item)) { if (/[\uD800-\uDFFF]/u.test(key)) taskFileInvalid(); visit(child); }
  };
  visit(value); return value;
}
export interface TeamTaskFileArgs { policy_digest: string; spec_path: string; spec_sha256: string; submission_id: string }
export interface TeamTaskFileSpec {
  schema: "team-task-file-spec/v1"; files: Array<{ file_id: string; path: string }>;
  checks: Array<{ check_id: string; file_id: string; kind: "sha256"; expected_sha256: string }
    | { check_id: string; file_id: string; kind: "utf8_exact" | "utf8_contains"; expected_text: string }>;
  coverage: Array<{ coverage_id: string; check_ids: string[] }>;
}
export interface TeamTaskFileAuthority { task_id: string; acceptance_id: string; coverage_id: string; check_ids: string[] }
export interface TeamTaskFileSource { file_id: string; path: string; source_artifact_ref: string; source_operation_id: string; source_sha256: string }
export interface TeamTaskFileTarget { task_id: string; submission_id: string; result_digest: string; source_bundle_digest: string }
export interface TeamTaskFilePolicyDocument {
  schema: "team-task-file-policy/v1"; authority: "accepted_plan"; mode: "review";
  project_id: string; run_id: string; task_id: string; plan_version: number; workspace_epoch: string; input_snapshot_id: string;
  spec_origin: { input_key: string; input_ref: string; context_receipt_id: string };
  spec: { path: string; sha256: string; body: string }; target: TeamTaskFileTarget;
  files: TeamTaskFileSource[]; source_coverage: TeamTaskFileAuthority[]; reviewer_coverage: TeamTaskFileAuthority[];
}
export interface TeamTaskFileBinding {
  schema: "team-task-file-binding/v1"; operation_id: string; operation_key: string; grant_id: string;
  project_id: string; run_id: string; task_id: string; client_instance_id: string; workspace_id: string; workspace_epoch: string;
  plan_version: number; worker_epoch: number; input_snapshot_id: string; bundle_digest: string; policy_digest: string; spec_sha256: string;
  target: TeamTaskFileTarget; files: TeamTaskFileSource[]; source_coverage: TeamTaskFileAuthority[]; reviewer_coverage: TeamTaskFileAuthority[];
}
export type TeamTaskFileObservation = { file_id: string; path: string; state: "loaded"; raw_base64: string; byte_count: number; sha256: string }
  | { file_id: string; path: string; state: "missing" | "too_large"; error_code: "file_missing" | "file_too_large" };
export interface TeamTaskFileFacts {
  schema: "team-task-file-verification/v1"; operation_id: string; binding_digest: string; policy_digest: string; spec_sha256: string;
  files: TeamTaskFileObservation[]; checks: Array<{ check_id: string; status: "pass" | "fail" }>; status: "pass" | "fail";
}
export interface TeamTaskFileContext {
  operationKey: string; authGeneration: string; projectId: string; runId: string; taskId: string; grantId: string;
  clientInstanceId: string; workspaceId: string; workspaceEpoch: string; planVersion: number; workerEpoch: number;
  bundleDigest: string; policyDigest: string; policy: TeamTaskFilePolicyDocument;
}
export interface TeamTaskFileAdmission { operationId: string; operationKey: string; bindingJSON: string; bindingSHA256: string; binding: TeamTaskFileBinding }
export type TeamTaskFileRemoteState = "admitted" | "completed" | "failed" | "unknown" | "canceled";

export function parseTeamTaskFileArgs(value: unknown): TeamTaskFileArgs {
  const v = taskFileExact(value, "policy_digest,spec_path,spec_sha256,submission_id");
  verificationPath(v.spec_path);
  if (!v.spec_path.endsWith(".json") || !taskFileSHA(v.policy_digest) || !taskFileSHA(v.spec_sha256) || !taskFileID(v.submission_id)) taskFileInvalid();
  return v as TeamTaskFileArgs;
}
export function parseTeamTaskFileSpec(raw: string): TeamTaskFileSpec {
  const s = taskFileExact(taskFileJSON(raw, TASK_FILE_LIMITS.spec), "schema,files,checks,coverage");
  if (s.schema !== "team-task-file-spec/v1" || !Array.isArray(s.files) || s.files.length < 1 || s.files.length > 8
    || !Array.isArray(s.checks) || s.checks.length < 1 || s.checks.length > 32 || !Array.isArray(s.coverage) || s.coverage.length < 1 || s.coverage.length > 32) taskFileInvalid();
  const ids = new Set<string>(), paths = new Set<string>(), checks = new Set<string>(), used = new Set<string>(), coverage = new Set<string>();
  for (const f of s.files) {
    taskFileExact(f, "file_id,path"); verificationPath(f.path);
    if (!taskFileIdentifier(f.file_id) || ids.has(f.file_id) || paths.has(f.path.toLowerCase())) taskFileInvalid();
    ids.add(f.file_id); paths.add(f.path.toLowerCase());
  }
  for (const c of s.checks) {
    if (c.kind === "sha256") { taskFileExact(c, "check_id,file_id,kind,expected_sha256"); if (!taskFileSHA(c.expected_sha256)) taskFileInvalid(); }
    else if (["utf8_exact", "utf8_contains"].includes(c.kind)) {
      taskFileExact(c, "check_id,file_id,kind,expected_text");
      if (typeof c.expected_text !== "string" || Buffer.byteLength(c.expected_text) > TASK_FILE_LIMITS.spec || c.kind === "utf8_contains" && !c.expected_text) taskFileInvalid();
    } else taskFileInvalid();
    if (!taskFileIdentifier(c.check_id) || checks.has(c.check_id) || !ids.has(c.file_id)) taskFileInvalid();
    checks.add(c.check_id); used.add(c.file_id);
  }
  if (used.size !== ids.size) taskFileInvalid();
  for (const c of s.coverage) {
    taskFileExact(c, "coverage_id,check_ids");
    if (!taskFileIdentifier(c.coverage_id) || coverage.has(c.coverage_id) || !Array.isArray(c.check_ids) || !c.check_ids.length
      || c.check_ids.length > 32 || new Set(c.check_ids).size !== c.check_ids.length || c.check_ids.some((id: string) => !checks.has(id))) taskFileInvalid();
    coverage.add(c.coverage_id);
  }
  return s as TeamTaskFileSpec;
}
export function parseTeamTaskFileBinding(raw: string, digest: string, context: TeamTaskFileContext, operationId: string): TeamTaskFileBinding {
  if (!taskFileID(operationId) || !taskFileSHA(digest) || teamBytesDigest(raw) !== digest) taskFileInvalid();
  const v = taskFileExact(taskFileJSON(raw, TASK_FILE_LIMITS.result), "schema,operation_id,operation_key,grant_id,project_id,run_id,task_id,client_instance_id,workspace_id,workspace_epoch,plan_version,worker_epoch,input_snapshot_id,bundle_digest,policy_digest,spec_sha256,target,files,source_coverage,reviewer_coverage");
  const p = context.policy;
  const expected = { schema: "team-task-file-binding/v1", operation_id: operationId, operation_key: context.operationKey, grant_id: context.grantId,
    project_id: context.projectId, run_id: context.runId, task_id: context.taskId, client_instance_id: context.clientInstanceId,
    workspace_id: context.workspaceId, workspace_epoch: context.workspaceEpoch, plan_version: context.planVersion, worker_epoch: context.workerEpoch,
    input_snapshot_id: p.input_snapshot_id, bundle_digest: context.bundleDigest, policy_digest: context.policyDigest, spec_sha256: p.spec.sha256,
    target: p.target, files: p.files, source_coverage: p.source_coverage, reviewer_coverage: p.reviewer_coverage };
  if (canonicalJSON(v) !== canonicalJSON(expected)) taskFileInvalid();
  return v as TeamTaskFileBinding;
}
export function parseTeamTaskFileAdmission(raw: string, context: TeamTaskFileContext): TeamTaskFileAdmission & { remoteState: TeamTaskFileRemoteState } {
  const value = taskFileExact(taskFileJSON(raw, TASK_FILE_LIMITS.result), "success,data");
  const d = taskFileExact(value.data, "operation_id,operation_key,state,task_file_admission");
  const a = taskFileExact(d.task_file_admission, "schema,binding_json,binding_sha256");
  if (value.success !== true || d.operation_key !== context.operationKey || !["admitted", "completed", "failed", "unknown", "canceled"].includes(d.state)
    || a.schema !== "team-task-file-admission/v1") taskFileInvalid();
  return { operationId: d.operation_id, operationKey: d.operation_key, bindingJSON: a.binding_json, bindingSHA256: a.binding_sha256,
    binding: parseTeamTaskFileBinding(a.binding_json, a.binding_sha256, context, d.operation_id), remoteState: d.state };
}
