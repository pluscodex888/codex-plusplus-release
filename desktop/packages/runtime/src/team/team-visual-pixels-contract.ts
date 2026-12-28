import { canonicalJSON, teamBytesDigest } from "./team-context-protocol";
import { parseImageVerificationJSON, verificationPath } from "./team-native-image-verification";
import { teamVisualPixelDefinitions as definitions } from "./team-visual-pixels-schema";

export const PIXEL_PROFILE = "png-rgba8-straight-srgb/v1";
export function pixelInvalid(): never { throw Error("team_visual_pixel_input_invalid"); }
export function pixelJSON(raw: string, limit: number): any {
  if (typeof raw !== "string" || !raw || Buffer.byteLength(raw) > limit) pixelInvalid();
  return parseImageVerificationJSON(raw);
}
/** Deliberately limited evaluator for the pinned contract, never caller schemas. */
export function pixelShape(value: any, name: string): void {
  const visit = (v: any, s: any): void => {
    if (s.$ref) return visit(v, definitions[s.$ref.split("/").pop()!]);
    if (s.anyOf) { if (!s.anyOf.some((q: any) => { try { visit(v, q); return true; } catch { return false; } })) pixelInvalid(); return; }
    if (s.const !== undefined && canonicalJSON(v) !== canonicalJSON(s.const) || s.enum && !s.enum.includes(v)) pixelInvalid();
    switch (s.type) {
      case "object":
        if (!v || typeof v !== "object" || Array.isArray(v) || Object.keys(v).length !== s.required.length || s.required.some((k: string) => !Object.hasOwn(v, k))) pixelInvalid();
        for (const [k, x] of Object.entries(v)) { if (!s.properties[k]) pixelInvalid(); visit(x, s.properties[k]); } break;
      case "array": if (!Array.isArray(v) || v.length < (s.minItems ?? 0) || v.length > (s.maxItems ?? Infinity)) pixelInvalid(); for (const x of v) if (s.items) visit(x, s.items); break;
      case "string": if (typeof v !== "string" || v.length < (s.minLength ?? 0) || v.length > (s.maxLength ?? Infinity) || s.pattern && (new RegExp(s.pattern)).exec(v)?.[0] !== v) pixelInvalid(); break;
      case "integer": if (!Number.isSafeInteger(v) || v < (s.minimum ?? -Infinity) || v > (s.maximum ?? Infinity)) pixelInvalid(); break;
      case "boolean": if (typeof v !== "boolean") pixelInvalid(); break;
      case "null": if (v !== null) pixelInvalid(); break;
    }
  };
  if (!definitions[name]) pixelInvalid(); visit(value, definitions[name]);
}
export const TEAM_VISUAL_PIXEL_CAPABILITY = Object.freeze(Object.fromEntries(Object.entries(definitions.capability.properties).map(([k, v]: [string, any]) => [k, v.const])));
export function pixelPath(v: any): string { verificationPath(v); if (/[\u0080-\u009f]/u.test(v)) pixelInvalid(); return v; }
export function pixelArgs(value: unknown): { binding_digest: string } {
  const copy = pixelJSON(canonicalJSON(value), 256); pixelShape(copy, "args"); return copy;
}
export function pixelBinding(body: string): Record<string, any> {
  const b = pixelJSON(body, 32768); pixelShape(b, "binding");
  if (canonicalJSON(b) !== body) pixelInvalid();
  const s = pixelJSON(b.spec.body, 16384); pixelShape(s, "spec");
  for (const p of [b.spec.path, b.reference.path, b.actual.path, s.actual.path]) pixelPath(p);
  if (teamBytesDigest(b.spec.body) !== b.spec.sha256 || b.spec_origin.input_ref !== "file:" + b.spec.path || b.spec_origin.context_receipt_id !== b.actual.input_snapshot_id
    || s.actual.path !== b.actual.path || s.actual.source_task_key !== b.actual.task_key
    || s.reference.source_run_id !== b.reference.source_run_id || s.reference.candidate_id !== b.reference.candidate_id || s.reference.state_id !== b.reference.state_id
    || b.scope.task_id === b.actual.task_id || b.scope.role_key === b.actual.role_key || BigInt(b.scope.team_id) > 9223372036854775807n
    || b.reference.width * b.reference.height > 16777216) pixelInvalid();
  if (b.actual.access === "accepted_dependency") {
    if (b.scope.role_key !== "lead_art" || b.review_target !== null || b.replay_origin !== null || b.acceptance_rules.length) pixelInvalid();
  } else {
    const t = b.review_target;
    if (b.scope.role_key !== "regression_testing" || !t || t.task_id === b.scope.task_id || t.role_key === b.scope.role_key) pixelInvalid();
    if (b.replay_origin === null) {
      if (t.task_id !== b.actual.task_id || t.role_key !== b.actual.role_key || t.submission_id !== b.actual.submission_id
        || t.result_digest !== b.actual.result_digest || t.source_bundle_digest !== b.spec_origin.source_bundle_digest || b.actual.acceptance_owner !== "regression_testing") pixelInvalid();
    } else if (t.role_key !== "lead_art" || t.task_id === b.actual.task_id) pixelInvalid();
  }
  for (const rule of b.acceptance_rules) if (rule.spec_ref !== b.spec_origin.input_ref || rule.spec_sha256 !== b.spec.sha256) pixelInvalid();
  return b;
}
export function pixelResult(value: unknown, binding: Record<string, any>, digest: string): any {
  const r = pixelJSON(canonicalJSON(value), 262144); pixelShape(r, "result"); const f = r.facts, b = binding;
  if (f.binding_digest !== digest) pixelInvalid();
  const states = new Set(["blocked", "inconclusive"]);
  for (const key of ["reference", "actual"] as const) {
    const o = f[key], expected = b[key];
    if (o.path !== expected.path || o.expected_sha256 !== expected.sha256) pixelInvalid();
    if (o.status === "ready") {
      if (o.reason_code !== "ok" || !o.observed || o.observed.sha256 !== expected.sha256 || o.observed.size_bytes !== expected.size_bytes) pixelInvalid();
    } else {
      const allowed = o.status === "blocked" ? ["asset_missing", "asset_changed", "access_denied", "image_budget_exceeded"] : ["source_changed", "read_failed", "not_checked"];
      if (!allowed.includes(o.reason_code) || o.reason_code !== "asset_changed" && o.observed !== null
        || o.reason_code === "asset_changed" && o.observed && o.observed.sha256 === expected.sha256 && o.observed.size_bytes === expected.size_bytes) pixelInvalid();
    }
  }
  const bad = [f.reference, f.actual].filter(o => o.status !== "ready").sort((a, z) => Number(z.status === "blocked") - Number(a.status === "blocked"));
  if (bad.length) {
    if (f.comparison !== null || f.status !== bad[0].status || f.reason_code !== bad[0].reason_code || f.reason_code === "not_checked") pixelInvalid(); return r;
  }
  if (f.comparison === null) {
    if (!states.has(f.status) || f.status === "blocked" && !["dimensions_mismatch", "image_budget_exceeded"].includes(f.reason_code)
      || f.status === "inconclusive" && f.reason_code !== "invalid_or_unsupported_png") pixelInvalid(); return r;
  }
  const c = f.comparison;
  if (c.reference_sha256 !== b.reference.sha256 || c.actual_sha256 !== b.actual.sha256 || c.width !== b.reference.width || c.height !== b.reference.height
    || c.compared_pixels !== c.width * c.height || c.diff_pixels > c.compared_pixels || c.row_diff_pixels.length !== c.height
    || c.row_diff_pixels.some((n: number) => n > c.width) || c.row_diff_pixels.reduce((a: number, n: number) => a + n, 0) !== c.diff_pixels
    || c.equal !== (c.diff_pixels === 0) || (c.max_delta === 0) !== c.equal || (c.reference_pixels_sha256 === c.actual_pixels_sha256) !== c.equal
    || f.status !== (c.equal ? "equal" : "different") || f.reason_code !== (c.equal ? "ok" : "pixels_differ")) pixelInvalid();
  const rows = new Array(c.height).fill(0); let previous: any;
  for (const span of c.spans) {
    if (span.y >= c.height || span.start_x > span.end_x || span.end_x >= c.width || previous && (span.y < previous.y || span.y === previous.y && span.start_x <= previous.end_x + 1)) pixelInvalid();
    rows[span.y] += span.end_x - span.start_x + 1; previous = span;
  }
  if (c.spans_truncated ? c.spans.length !== 4096 || rows.some((n: number, i: number) => n > c.row_diff_pixels[i])
    : rows.some((n: number, i: number) => n !== c.row_diff_pixels[i])) pixelInvalid();
  if (c.equal && (c.spans.length || c.spans_truncated)) pixelInvalid(); return r;
}
