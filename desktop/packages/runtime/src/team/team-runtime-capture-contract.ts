import { canonicalJSON, teamBytesDigest } from "./team-context-protocol";
import { candidateArgs, candidateBinding, candidateJSON, candidateShape } from "./team-runtime-candidate-contract";
import { parseTeamRuntimeCapturePair } from "./team-runtime-capture-documents";
import { compositionShape, type TeamCompositionExecution } from "./team-visual-composition-contract";
import { pixelPath } from "./team-visual-pixels-contract";

export const RUNTIME_CAPTURE_PRIMITIVE = "windows-team-runtime-page-capture/v1";
export const TEAM_RUNTIME_CAPTURE_CAPABILITY = Object.freeze({ schema: "team-runtime-page-capture/v1", mode: "fixed_page", read_only: false,
  max_binding_bytes: 262144, max_result_bytes: 131072, max_resources: 128, max_png_bytes: 67108864, max_evidence_bytes: 131072 });
export function captureInvalid(): never { throw Error("team_runtime_page_capture_invalid"); }
function exact(value: any, keys: string): any {
  if (!value || typeof value !== "object" || Array.isArray(value) || Object.keys(value).sort().join(",") !== keys.split(",").sort().join(",")) captureInvalid();
  return value;
}
const sha = (v: unknown) => typeof v === "string" && /^[a-f0-9]{64}$/.test(v);
const identifier = (v: unknown) => typeof v === "string" && /^[A-Za-z0-9_.:-]{1,128}$/.test(v);
export const captureArgs = candidateArgs;
export function captureBinding(body: string, candidateBody?: string): Record<string, any> {
  const b = exact(candidateJSON(body), "schema,authority,mode,scope,candidate_binding_sha256,spec,manifest");
  candidateShape(b.scope, "scope");
  if (canonicalJSON(b) !== body || b.schema !== "team-runtime-page-capture-binding/v1" || b.authority !== "delegated_plan" || b.mode !== "fixed_page"
    || !sha(b.candidate_binding_sha256) || !["lead_art", "regression_testing"].includes(b.scope.role_key)) captureInvalid();
  for (const d of [b.spec, b.manifest]) { exact(d, "path,sha256,body"); pixelPath(d.path);
    if (typeof d.body !== "string" || d.sha256 !== teamBytesDigest(d.body)) captureInvalid(); }
  const pair = parseTeamRuntimeCapturePair(b.spec.body, b.manifest.body);
  if (b.spec.path === b.manifest.path || pair.spec.document.candidate.manifest_path !== b.manifest.path
    || [pair.spec.document.output.png_path, pair.spec.document.output.evidence_path].includes(b.spec.path)) captureInvalid();
  if (candidateBody !== undefined) {
    const candidate = candidateBinding(candidateBody);
    if (b.candidate_binding_sha256 !== teamBytesDigest(candidateBody) || canonicalJSON(b.scope) !== canonicalJSON(candidate.scope)
      || canonicalJSON(b.spec) !== canonicalJSON(candidate.spec) || canonicalJSON(b.manifest) !== canonicalJSON(candidate.manifest)) captureInvalid();
  }
  return b;
}
export function captureResult(value: unknown, b: Record<string, any>, digest: string, execution: TeamCompositionExecution): any {
  const r = exact(candidateJSON(canonicalJSON(value), 131072), "success,facts,artifacts");
  const f = exact(r.facts, "schema,binding_digest,scope,execution,environment,status,reason_code,screenshot,evidence,coverage");
  compositionShape(execution, "execution");
  if (typeof r.success !== "boolean" || !Array.isArray(r.artifacts) || f.schema !== "team-runtime-page-capture/v1" || f.binding_digest !== digest
    || canonicalJSON(f.scope) !== canonicalJSON(b.scope) || canonicalJSON(f.execution) !== canonicalJSON(execution)) captureInvalid();
  const spec = parseTeamRuntimeCapturePair(b.spec.body, b.manifest.body).spec.document;
  if (f.environment !== null) {
    const e = exact(f.environment, "profile_id,browser,browser_sha256,runner,runner_sha256,font_set_sha256,os,render_backend,cdp_protocol,locale,timezone,color_scheme,width_css,height_css,dpr");
    if (![e.browser_sha256, e.runner_sha256, e.font_set_sha256].every(sha)
      || ![e.profile_id, e.browser, e.runner, e.os, e.render_backend, e.cdp_protocol, e.locale, e.timezone].every(identifier)
      || !["light", "dark", "no-preference"].includes(e.color_scheme) || e.profile_id !== spec.environment_profile_id
      || e.width_css !== spec.viewport.width_css || e.height_css !== spec.viewport.height_css || e.dpr !== spec.viewport.dpr) captureInvalid();
  }
  const coverage = { capture: r.success ? "complete" : "not_run", layout: r.success ? "observed" : "not_run", contrast: "inconclusive", function: "not_run" };
  if (canonicalJSON(f.coverage) !== canonicalJSON(coverage)) captureInvalid();
  if (!r.success) {
    if (f.status !== "blocked" || f.screenshot !== null || f.evidence !== null || r.artifacts.length
      || !["browser_unavailable", "resource_missing", "resource_changed", "resource_request_unregistered", "page_load_failed", "font_unavailable", "budget_exceeded",
        "screenshot_failed", "evidence_failed", "observation_failed", "viewport_mismatch", "environment_mismatch"].includes(f.reason_code)) captureInvalid();
    return r;
  }
  const s = exact(f.screenshot, "path,raw_sha256,size_bytes,width,height,rgba_sha256"), e = exact(f.evidence, "path,raw_sha256,size_bytes");
  if (f.status !== "captured" || f.reason_code !== "ok" || f.environment === null || s.path !== spec.output.png_path || e.path !== spec.output.evidence_path
    || ![s.raw_sha256, s.rgba_sha256, e.raw_sha256].every(sha) || !Number.isSafeInteger(s.size_bytes) || s.size_bytes < 1 || s.size_bytes > 67108864
    || !Number.isSafeInteger(e.size_bytes) || e.size_bytes < 1 || e.size_bytes > 131072 || s.width !== spec.viewport.width_css * spec.viewport.dpr
    || s.height !== spec.viewport.height_css * spec.viewport.dpr || canonicalJSON(r.artifacts) !== canonicalJSON([
      { path: s.path, digest: s.raw_sha256, state: "completed" }, { path: e.path, digest: e.raw_sha256, state: "completed" }])) captureInvalid();
  return r;
}
