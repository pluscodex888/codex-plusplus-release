import { canonicalJSON, parseTeamJSON, teamBytesDigest, TeamContextError } from "./team-context-protocol";
import { verificationPath } from "./team-native-image-verification";

export const TEAM_IMAGE_SELF_BINDING_LIMIT = 64 * 1024;
export interface TeamImageSelfArgs { mode: "self"; spec_path: string; spec_sha256: string; policy_digest: string }
export type TeamImageSelfProducer =
  | { kind: "crop_operation" | "resize_operation"; task_id: string; operation_id: string; grant_id: string; result_digest: string }
  | { kind: "image_artifact"; task_id: string; artifact_id: string; model_step_id: string; source_digest: string; local_commit_id: string };
export interface TeamImageSelfArtifact {
  asset_id: string; path: string; sha256: string; evidence_ref: string; producer: TeamImageSelfProducer;
}
export interface TeamImageSelfBinding {
  schema: "team-image-self-binding/v1"; mode: "self"; operation_id: string; operation_key: string;
  project_id: string; run_id: string; task_id: string; grant_id: string; client_instance_id: string;
  workspace_id: string; workspace_epoch: string; plan_version: number; worker_epoch: number;
  input_snapshot_id: string; bundle_digest: string; policy_digest: string; spec_sha256: string;
  artifacts: TeamImageSelfArtifact[];
}
export interface TeamImageSelfAdmission {
  schema: "team-image-self-admission/v1"; binding_json: string; binding_sha256: string;
}
export type TeamImageSelfResultState = "completed" | "failed" | "unknown" | "canceled";
export interface TeamImageSelfReceipt {
  schema: "team-image-self-receipt/v1"; operation_id: string; operation_key: string;
  binding_digest: string; result_digest: string; state: TeamImageSelfResultState;
}
/** The caller obtains this identity and complete asset list from an authenticated
 * grant and frozen policy. Model arguments and server paths cannot choose the
 * local owner generation or replace its physical workspace registration. */
export interface TeamImageSelfAdmissionContext {
  operationKey: string; authGeneration: string; projectId: string; runId: string; taskId: string; grantId: string;
  clientInstanceId: string; workspaceId: string; workspaceEpoch: string; planVersion: number; workerEpoch: number;
  inputSnapshotId: string; bundleDigest: string; policyDigest: string; specPath: string; specSHA256: string;
  assets: ReadonlyArray<{ assetId: string; path: string }>;
}
export interface TeamImageSelfFrozenAdmission {
  operationId: string; operationKey: string; bindingJSON: string; bindingSHA256: string; binding: TeamImageSelfBinding;
}
export type TeamImageSelfRemoteState = "admitted" | TeamImageSelfResultState;
export interface TeamImageSelfAdmissionObservation extends TeamImageSelfFrozenAdmission { remoteState: TeamImageSelfRemoteState }

const sha = (v: unknown): v is string => typeof v === "string" && /^[a-f0-9]{64}$/.test(v);
const id = (v: unknown): v is string => typeof v === "string" && /^[a-f0-9]{32}$/.test(v);
const contextId = (v: unknown): v is string => typeof v === "string" && /^[A-Za-z0-9_.:-]{1,128}$/.test(v);
const positive = (v: unknown): v is number => typeof v === "number" && Number.isSafeInteger(v) && v > 0;
function object(v: unknown): Record<string, any> {
  if (!v || typeof v !== "object" || Array.isArray(v)) imageSelfConflict();
  return v as Record<string, any>;
}
function exact(v: unknown, keys: string): Record<string, any> {
  const value = object(v);
  if (Object.keys(value).sort().join(",") !== keys.split(",").sort().join(",")) imageSelfConflict();
  return value;
}
function json(raw: string, limit: number): unknown {
  if (typeof raw !== "string" || Buffer.byteLength(raw, "utf8") > limit || /[\uD800-\uDFFF]/u.test(raw)) imageSelfConflict();
  return parseTeamJSON(raw, (_path, token) => {
    if (!/^-?\d/.test(token)) return;
    if (token.length > 128) imageSelfConflict();
    const parts = /^(-?)(\d+)(?:\.(\d+))?(?:[eE]([+-]?\d+))?$/.exec(token);
    if (!parts) imageSelfConflict();
    const exponent = Number(parts![4] ?? 0);
    if (!Number.isInteger(exponent) || Math.abs(exponent) > 64) imageSelfConflict();
    let value = BigInt(parts![1] + parts![2] + (parts![3] ?? ""));
    const scale = (parts![3]?.length ?? 0) - exponent;
    if (scale > 0) {
      const divisor = 10n ** BigInt(scale);
      if (value % divisor) imageSelfConflict();
      value /= divisor;
    } else value *= 10n ** BigInt(-scale);
    if (value < -9007199254740991n || value > 9007199254740991n) imageSelfConflict();
  });
}

export function validateTeamImageSelfContext(context: TeamImageSelfAdmissionContext): void {
  for (const value of [context.projectId, context.runId, context.taskId, context.grantId, context.inputSnapshotId]) if (!id(value)) imageSelfConflict();
  for (const value of [context.operationKey, context.bundleDigest, context.policyDigest, context.specSHA256]) if (!sha(value)) imageSelfConflict();
  for (const value of [context.authGeneration, context.clientInstanceId, context.workspaceId, context.workspaceEpoch]) if (!contextId(value)) imageSelfConflict();
  if (!positive(context.planVersion) || !positive(context.workerEpoch)) imageSelfConflict();
  verificationPath(context.specPath);
  if (!context.specPath.endsWith(".json") || !Array.isArray(context.assets) || context.assets.length < 1 || context.assets.length > 32) imageSelfConflict();
  const ids = new Set<string>(), paths = new Set<string>();
  for (const asset of context.assets) {
    if (!contextId(asset.assetId) || ids.has(asset.assetId) || paths.has(asset.path.toLowerCase())) imageSelfConflict();
    verificationPath(asset.path); ids.add(asset.assetId); paths.add(asset.path.toLowerCase());
  }
}

export function parseTeamImageSelfArgs(value: unknown): TeamImageSelfArgs {
  const args = exact(value, "mode,spec_path,spec_sha256,policy_digest");
  verificationPath(args.spec_path);
  if (args.mode !== "self" || !args.spec_path.endsWith(".json") || !sha(args.spec_sha256) || !sha(args.policy_digest)) imageSelfConflict();
  return args as TeamImageSelfArgs;
}

/** SHA is over the original decoded UTF-8 body, never JSON.stringify(binding). */
export function parseTeamImageSelfBinding(raw: string, digest: string, context: TeamImageSelfAdmissionContext, remoteId: string): TeamImageSelfBinding {
  validateTeamImageSelfContext(context);
  if (!id(remoteId) || !sha(digest) || typeof raw !== "string" || teamBytesDigest(raw) !== digest) imageSelfConflict();
  const b = exact(json(raw, TEAM_IMAGE_SELF_BINDING_LIMIT), "schema,mode,operation_id,operation_key,project_id,run_id,task_id,grant_id,client_instance_id,workspace_id,workspace_epoch,plan_version,worker_epoch,input_snapshot_id,bundle_digest,policy_digest,spec_sha256,artifacts");
  if (b.schema !== "team-image-self-binding/v1" || b.mode !== "self" || b.operation_id !== remoteId
    || b.operation_key !== context.operationKey || b.project_id !== context.projectId || b.run_id !== context.runId
    || b.task_id !== context.taskId || b.grant_id !== context.grantId || b.client_instance_id !== context.clientInstanceId
    || b.workspace_id !== context.workspaceId || b.workspace_epoch !== context.workspaceEpoch || b.plan_version !== context.planVersion
    || b.worker_epoch !== context.workerEpoch || b.input_snapshot_id !== context.inputSnapshotId || b.bundle_digest !== context.bundleDigest
    || b.policy_digest !== context.policyDigest || b.spec_sha256 !== context.specSHA256
    || !Array.isArray(b.artifacts) || b.artifacts.length !== context.assets.length) imageSelfConflict();
  for (let i = 0; i < b.artifacts.length; i++) {
    const a = exact(b.artifacts[i], "asset_id,path,sha256,evidence_ref,producer"), expected = context.assets[i];
    if (a.asset_id !== expected.assetId || a.path !== expected.path || !sha(a.sha256)) imageSelfConflict();
    const p = object(a.producer);
    if (!id(p.task_id)) imageSelfConflict();
    if (p.kind === "crop_operation" || p.kind === "resize_operation") {
      exact(p, "kind,task_id,operation_id,grant_id,result_digest");
      if (!id(p.operation_id) || !id(p.grant_id) || !sha(p.result_digest) || a.evidence_ref !== "operation:" + p.operation_id) imageSelfConflict();
      if (p.task_id === b.task_id && p.grant_id !== b.grant_id) imageSelfConflict();
    } else if (p.kind === "image_artifact") {
      exact(p, "kind,task_id,artifact_id,model_step_id,source_digest,local_commit_id");
      if (p.task_id === b.task_id || !id(p.artifact_id) || !id(p.model_step_id) || !sha(p.source_digest) || !contextId(p.local_commit_id) || a.evidence_ref !== "image-artifact:" + p.artifact_id) imageSelfConflict();
    } else imageSelfConflict();
  }
  return b as TeamImageSelfBinding;
}

export function parseTeamImageSelfAdmission(raw: string, context: TeamImageSelfAdmissionContext): TeamImageSelfFrozenAdmission {
  const observed = parseTeamImageSelfAdmissionObservation(raw, context);
  if (observed.remoteState !== "admitted") imageSelfConflict();
  const { remoteState: _state, ...admission } = observed; return admission;
}

/** Historical state is returned for reconciliation, never execution authority. */
export function parseTeamImageSelfAdmissionObservation(raw: string, context: TeamImageSelfAdmissionContext): TeamImageSelfAdmissionObservation {
  const response = exact(json(raw, 256 * 1024), "success,data");
  const data = exact(response.data, "operation_id,operation_key,state,self_admission");
  const admission = exact(data.self_admission, "schema,binding_json,binding_sha256");
  if (response.success !== true || data.operation_key !== context.operationKey || !["admitted", "completed", "failed", "unknown", "canceled"].includes(data.state) || admission.schema !== "team-image-self-admission/v1") imageSelfConflict();
  const binding = parseTeamImageSelfBinding(admission.binding_json, admission.binding_sha256, context, data.operation_id);
  return { operationId: data.operation_id, operationKey: data.operation_key, bindingJSON: admission.binding_json, bindingSHA256: admission.binding_sha256, binding, remoteState: data.state };
}

/** Optional coordinator metadata is not receipt authority. Preserve the exact
 * first receipt bytes while allowing metadata to differ on an ACK retry. */
export function parseTeamImageSelfReceipt(raw: string, admission: TeamImageSelfFrozenAdmission, resultDigest: string, state: TeamImageSelfResultState): { receipt: TeamImageSelfReceipt; raw: string } {
  if (typeof raw !== "string" || Buffer.byteLength(raw) > 256 * 1024) imageSelfConflict();
  let receiptRaw: string | undefined;
  const response = object(parseTeamJSON(raw, (path, token) => { if (path.length === 1 && path[0] === "self_receipt") receiptRaw = token; }));
  if (response.success !== true || Object.keys(response).some(key => !["success", "issue_observation", "issue_observation_deferred", "self_receipt"].includes(key))
    || !receiptRaw || !sha(resultDigest) || !["completed", "failed", "unknown", "canceled"].includes(state)) imageSelfConflict();
  const receipt = exact(json(receiptRaw!, 4096), "schema,operation_id,operation_key,binding_digest,result_digest,state");
  if (receipt.schema !== "team-image-self-receipt/v1" || receipt.operation_id !== admission.operationId || receipt.operation_key !== admission.operationKey
    || receipt.binding_digest !== admission.bindingSHA256 || receipt.result_digest !== resultDigest || receipt.state !== state) imageSelfConflict();
  return { receipt: receipt as TeamImageSelfReceipt, raw: receiptRaw! };
}

export function sameTeamImageSelfReceipt(a: string, b: string): boolean { return canonicalJSON(parseTeamJSON(a)) === canonicalJSON(parseTeamJSON(b)); }
export function imageSelfConflict(): never { throw new TeamContextError("team_image_self_binding_conflict", "image self verification identity or immutable evidence changed", 409); }
