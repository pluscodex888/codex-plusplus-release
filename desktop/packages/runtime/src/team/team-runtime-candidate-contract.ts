import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { pixelPath } from "./team-visual-pixels-contract";
import { parseTeamRuntimeCapturePair } from "./team-runtime-capture-documents";
import { runtimeCandidateDefinitions as definitions } from "./team-runtime-candidate-schema";

export const RUNTIME_CANDIDATE_PRIMITIVE = "windows-team-runtime-candidate/v1";
export function candidateInvalid(): never { throw Error("team_runtime_candidate_input_invalid"); }
export function candidateJSON(raw: string | Uint8Array, budget = 262144): any {
  if (typeof raw !== "string" && !(raw instanceof Uint8Array)) candidateInvalid();
  if ((typeof raw === "string" ? Buffer.byteLength(raw) : raw.byteLength) > budget) candidateInvalid();
  let body: string;
  try { body = typeof raw === "string" ? raw : new TextDecoder("utf8", { fatal: true, ignoreBOM: true }).decode(raw); }
  catch { return candidateInvalid(); }
  return parseTeamJSON(body, undefined, token => {
    if (!/^(?:0|[1-9][0-9]*)$/.test(token) || token.length > 16 || BigInt(token) > BigInt(Number.MAX_SAFE_INTEGER)) candidateInvalid();
  });
}
export function candidateShape(value: any, name: string): void {
  const visit = (v: any, s: any): void => {
    if (!s) candidateInvalid();
    if (s.$ref) return visit(v, definitions[s.$ref.split("/").pop()!]);
    if (s.oneOf) { if (s.oneOf.filter((q: any) => { try { visit(v, q); return true; } catch { return false; } }).length !== 1) candidateInvalid(); return; }
    if (s.anyOf) { if (!s.anyOf.some((q: any) => { try { visit(v, q); return true; } catch { return false; } })) candidateInvalid(); return; }
    if (s.const !== undefined && canonicalJSON(v) !== canonicalJSON(s.const) || s.enum && !s.enum.includes(v)) candidateInvalid();
    switch (s.type) {
      case "object":
        if (!v || typeof v !== "object" || Array.isArray(v) || Object.keys(v).length !== s.required.length || s.required.some((k: string) => !Object.hasOwn(v, k))) candidateInvalid();
        for (const [k, x] of Object.entries(v)) { if (!s.properties[k]) candidateInvalid(); visit(x, s.properties[k]); } break;
      case "array": if (!Array.isArray(v) || v.length < (s.minItems ?? 0) || v.length > (s.maxItems ?? Infinity)) candidateInvalid(); for (const x of v) if (s.items) visit(x, s.items); break;
      case "string": if (typeof v !== "string" || [...v].length < (s.minLength ?? 0) || [...v].length > (s.maxLength ?? Infinity) || s.pattern && new RegExp(s.pattern).exec(v)?.[0] !== v) candidateInvalid(); break;
      case "integer": if (!Number.isSafeInteger(v) || v < (s.minimum ?? -Infinity) || v > (s.maximum ?? Infinity)) candidateInvalid(); break;
      case "boolean": if (typeof v !== "boolean") candidateInvalid(); break;
      case "null": if (v !== null) candidateInvalid(); break;
    }
  };
  visit(value, definitions[name]);
}
export const TEAM_RUNTIME_CANDIDATE_CAPABILITY = Object.freeze(Object.fromEntries(Object.entries(definitions.capability.properties).map(([k, v]: [string, any]) => [k, v.const])));
export function candidateDomainDigest(domain: string, value: unknown): string { return teamBytesDigest(domain + "\n" + canonicalJSON(value)); }
export function candidateArgs(value: unknown): { binding_digest: string } {
  const copy = candidateJSON(canonicalJSON(value), 256); candidateShape(copy, "args"); return copy;
}
export function candidateBinding(body: string): Record<string, any> {
  const b = candidateJSON(body); candidateShape(b, "binding");
  if (canonicalJSON(b) !== body || BigInt(b.scope.team_id) > 9223372036854775807n) candidateInvalid();
  for (const [d, o] of [[b.spec, b.spec_origin], [b.manifest, b.manifest_origin]]) {
    pixelPath(d.path);
    if (teamBytesDigest(d.body) !== d.sha256 || o.input_ref !== "file:" + d.path || o.context_receipt_id !== b.scope.input_snapshot_id) candidateInvalid();
  }
  const { spec: { document: s }, manifest: { document: m } } = parseTeamRuntimeCapturePair(b.spec.body, b.manifest.body);
  if (b.spec.path === b.manifest.path || b.manifest.path !== s.candidate.manifest_path || b.spec_origin.context_digest !== b.manifest_origin.context_digest
    || candidateDomainDigest("team-runtime-candidate-resource-set/v1", { entry_resource_id: m.entry_resource_id, resources: m.resources }) !== b.resource_set_digest) candidateInvalid();
  const o = b.source, p = o.manifest_producer;
  if (o.run_id !== b.scope.run_id || o.task_id === b.scope.task_id || o.task_key !== s.candidate.source_task_key || o.plan_version > b.scope.plan_version
    || o.access === "assigned_review" && o.acceptance_owner !== b.scope.role_key) candidateInvalid();
  if (o.input_ref.startsWith("task:")) { if (o.input_ref !== "task:" + o.task_key || o.plan_version !== b.scope.plan_version) candidateInvalid(); }
  else if (o.input_ref.startsWith("accepted:")) { if (o.input_ref !== "accepted:" + o.task_id || o.access !== "accepted_dependency" || o.plan_version >= b.scope.plan_version) candidateInvalid(); }
  else if (!/^continuation:[a-f0-9]{32}$/.test(o.input_ref)) candidateInvalid();
  if (p.artifact_ref !== "artifact:" + p.operation_id + ":" + b.manifest.path || Buffer.byteLength(p.artifact_ref) > 1024
    || p.sha256 !== b.manifest.sha256 || p.size_bytes !== Buffer.byteLength(b.manifest.body)) candidateInvalid();
  return b;
}
export interface TeamRuntimeCandidateAdmission { readonly operation_id: string; readonly grant_id: string }
export function candidateAdmission(value: unknown): TeamRuntimeCandidateAdmission {
  const v = value as TeamRuntimeCandidateAdmission;
  if (!v || Object.keys(v).sort().join(",") !== "grant_id,operation_id" || !/^[a-f0-9]{32}$/.test(v.operation_id) || !/^[a-f0-9]{32}$/.test(v.grant_id)) candidateInvalid();
  return Object.freeze({ operation_id: v.operation_id, grant_id: v.grant_id });
}
export function candidateResult(value: unknown, b: Record<string, any>, digest: string, admission?: TeamRuntimeCandidateAdmission): any {
  const r = candidateJSON(canonicalJSON(value)); candidateShape(r, "result"); const f = r.facts;
  if (f.binding_digest !== digest || admission && (f.operation_id !== admission.operation_id || f.grant_id !== admission.grant_id)) candidateInvalid();
  const m = parseTeamRuntimeCapturePair(b.spec.body, b.manifest.body).manifest.document;
  if (!r.success) {
    if (f.status !== "blocked" || f.reason_code === "ok" || f.collection !== null || f.collection_digest !== null || !f.failure || f.failure.reason_code !== f.reason_code) candidateInvalid();
    const e = f.failure;
    if (e.resource_index !== null && e.resource_index >= m.resources.length || ["spec", "manifest"].includes(e.stage) && e.resource_index !== null
      || e.stage === "resource" && e.resource_index === null) candidateInvalid();
    return r;
  }
  if (f.status !== "collected" || f.reason_code !== "ok" || f.failure !== null || !f.collection || f.collection_digest === null) candidateInvalid();
  const c = f.collection;
  if (c.spec_sha256 !== b.spec.sha256 || c.manifest_sha256 !== b.manifest.sha256 || c.manifest_size_bytes !== Buffer.byteLength(b.manifest.body)
    || c.resource_set_digest !== b.resource_set_digest || c.resources.length !== m.resources.length) candidateInvalid();
  let total = 0;
  c.resources.forEach((v: any, i: number) => {
    const want = m.resources[i];
    if (v.index !== i || v.resource_id !== want.id || v.path !== want.path || v.sha256 !== want.sha256 || v.size_bytes !== want.size_bytes) candidateInvalid();
    total += v.size_bytes;
  });
  if (c.total_size_bytes !== total || f.collection_digest !== candidateDomainDigest("team-runtime-candidate-observation/v1", c)) candidateInvalid();
  return r;
}
