import { spawn, spawnSync } from "node:child_process";
import { lstatSync } from "node:fs";
import { isAbsolute } from "node:path";
import { randomUUID } from "node:crypto";
import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { verifyTeamRoleBundle, type TeamModelGrant, type TeamDynamicTool } from "./team-owned-provider";
import { teamOwnedEnvironment } from "./team-owned-app-server";
import { TeamOwnedProcessLifecycle } from "./team-owned-process-lifecycle";
import type { PhysicalWorkspace } from "./team-workspace-lock";
import type { OwnedTeamToolResult } from "./team-owned-tool-dispatcher";

const primitive = "windows-team-image-verification/v1", digest = /^[a-f0-9]{64}$/, id = /^[a-f0-9]{32}$/;
const error = (): never => { throw new Error("team_image_verification_input_invalid"); };
const rec = (v: any): Record<string, any> => v && typeof v === "object" && !Array.isArray(v) ? v : error();
const exact = (v: any, keys: string): void => { if (Object.keys(rec(v)).sort().join(",") !== keys.split(",").sort().join(",")) error(); };
const same = (a: unknown, b: unknown) => canonicalJSON(a) === canonicalJSON(b);
const sha = (v: any) => typeof v === "string" && v.length === 64 && digest.test(v);
const control = (v: any) => typeof v === "string" && v.length === 32 && id.test(v);
const ctxid = (v: any) => typeof v === "string" && v.length > 0 && v.length <= 128 && /^[A-Za-z0-9_.:-]+$/.test(v);
const integer = (v: any, min: number, max: number) => Number.isSafeInteger(v) && v >= min && v <= max;

export const TEAM_IMAGE_VERIFICATION_TOOL: TeamDynamicTool = { type: "function", name: "team_verify_image_assets", logicalName: "verify_image_assets",
  description: "Read all PNG/JPEG assets against one server-frozen review specification and candidate submission. Returns pass/fail/blocked/inconclusive measurements. Does not modify files or establish semantic/project acceptance. No shell, network, preview or image generation.",
  inputSchema: { type: "object", properties: { spec_path: { type: "string" }, spec_sha256: { type: "string", pattern: "^[a-f0-9]{64}$" }, submission_id: { type: "string", pattern: "^[a-f0-9]{32}$" } }, required: ["spec_path", "spec_sha256", "submission_id"], additionalProperties: false } };

export function teamImageVerificationAvailable(worker?: string): boolean {
  if (process.platform !== "win32" || !worker || !isAbsolute(worker)) return false;
  try { const r = spawnSync(worker, ["--team-verify-image-assets"], { input: '{"version":1,"action":"probe"}\n', encoding: "utf8", windowsHide: true, shell: false, timeout: 2000, maxBuffer: 8192 });
    const v = parseTeamJSON(r.stdout) as any; exact(v, "version,primitive,state");
    return !r.error && r.status === 0 && !r.signal && !r.stderr && v.version === 1 && v.primitive === primitive && v.state === "available";
  } catch { return false; }
}
export function verificationPath(v: any): string {
  if (typeof v !== "string" || !v || Buffer.byteLength(v) > 512 || isAbsolute(v) || /[\\:\x00-\x1f\x7f*?<>|"\uD800-\uDFFF]/u.test(v)
    || v.split("/").some(p => !p || p === "." || p === ".." || /[. ]$/.test(p) || /^(?:\.git|\.aiopentool)$/i.test(p) || /^\.team-/i.test(p) || /^(?:CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\.|$)/i.test(p))) error();
  return v;
}
export function parseImageVerificationArgs(v: unknown): Record<string, any> {
  exact(v, "spec_path,spec_sha256,submission_id"); const a = rec(v); verificationPath(a.spec_path); if (!sha(a.spec_sha256) || !control(a.submission_id)) error(); return a;
}
// Preserve exact integer semantics before JSON.parse can round a fraction.
function exactJSON(raw: string): any {
  return parseTeamJSON(raw, (_path, token) => {
    if (!/^-?\d/.test(token)) return;
    if (token.length > 128) error();
    const m = /^(-?)(\d+)(?:\.(\d+))?(?:[eE]([+-]?\d+))?$/.exec(token); if (!m) error();
    const exp = Number(m![4] ?? 0); if (!Number.isInteger(exp) || Math.abs(exp) > 64) error();
    let n = BigInt(m![1] + m![2] + (m![3] ?? "")), scale = (m![3]?.length ?? 0) - exp;
    if (scale > 0) { const divisor = 10n ** BigInt(scale); if (n % divisor) error(); n /= divisor; } else n *= 10n ** BigInt(-scale);
    if (n < -9007199254740991n || n > 9007199254740991n) error();
  });
}
function visualScopePath(v: any): void {
  if (typeof v !== "string" || !v || Buffer.byteLength(v) > 1024 || isAbsolute(v) || /[\\:\x00-\x1f\x7f-\x9f*?<>|"\uD800-\uDFFF]/u.test(v)
    || v.split("/").some(p => !p || p === "." || p === ".." || /[. ]$/.test(p) || /^(?:\.git|\.aiopentool)$/i.test(p) || /^\.team-new-/i.test(p) || /^(?:CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\.|$)/i.test(p))) error();
}
function visualScopeRules(scope: any): void {
  // Match Go's per-code-point simple lowercase, not JS contextual/full folding.
  const pathKey = (v: string) => Array.from(v, c => c === "\u0130" ? "i" : c.toLowerCase()).join("");
  const scopeID = (v: any) => ctxid(v) && !/[^A-Za-z0-9_.:-]/.test(v);
  exact(scope, "baseline_id,revision,states");
  if (!scopeID(scope.baseline_id) || !integer(scope.revision, 1, Number.MAX_SAFE_INTEGER) || !Array.isArray(scope.states) || !integer(scope.states.length, 1, 32)) error();
  const docs = new Map<string, string>(), refs = new Map<string, string>(); let totalDocs = 0, totalPaths = 0, previousState = "";
  for (const state of scope.states) {
    exact(state, "state_id,page_id,requirement_documents,implementation_paths");
    if (!scopeID(state.state_id) || !scopeID(state.page_id) || state.state_id <= previousState || !Array.isArray(state.requirement_documents) || !integer(state.requirement_documents.length, 1, 32) || !Array.isArray(state.implementation_paths) || !integer(state.implementation_paths.length, 1, 32)) error();
    previousState = state.state_id; let previousDoc = "";
    for (const doc of state.requirement_documents) {
      exact(doc, "requirement_id,ref,sha256");
      if (!scopeID(doc.requirement_id) || doc.requirement_id <= previousDoc || typeof doc.ref !== "string" || !doc.ref.startsWith("file:") || !sha(doc.sha256)) error();
      previousDoc = doc.requirement_id; visualScopePath(doc.ref.slice(5));
      const value = canonicalJSON(doc), refValue = doc.ref + ":" + doc.sha256, key = pathKey(doc.ref);
      if ((docs.has(doc.requirement_id) && docs.get(doc.requirement_id) !== value) || (refs.has(key) && refs.get(key) !== refValue)) error();
      docs.set(doc.requirement_id, value); refs.set(key, refValue);
    }
    const seen = new Set<string>(); let previousPath = "";
    for (const path of state.implementation_paths) {
      visualScopePath(path);
      if (seen.has(pathKey(path)) || Buffer.compare(Buffer.from(previousPath), Buffer.from(path)) >= 0) error();
      seen.add(pathKey(path)); previousPath = path;
    }
    totalDocs += state.requirement_documents.length; totalPaths += state.implementation_paths.length;
    if (totalDocs > 128 || totalPaths > 128) error();
  }
}
function specRules(body: string): any {
  if (typeof body !== "string" || !body || Buffer.byteLength(body) > 65536) error(); const s = exactJSON(body);
  if (s?.schema === "team-image-verification-spec/v1") exact(s, "schema,asset_list,checks,coverage");
  else if (s?.schema === "team-image-verification-spec/v2") { exact(s, "schema,asset_list,checks,coverage,visual_scope"); visualScopeRules(s.visual_scope); }
  else error();
  if (!Array.isArray(s.asset_list) || !integer(s.asset_list.length, 1, 32) || !Array.isArray(s.checks) || !integer(s.checks.length, 1, 128) || !Array.isArray(s.coverage) || !integer(s.coverage.length, 1, 128)) error();
  const assets = new Set<string>(), paths = new Set<string>(), checks = new Set<string>(), used = new Set<string>(), covered = new Set<string>(), coverage = new Set<string>();
  for (const a of s.asset_list) { exact(a, "asset_id,path"); verificationPath(a.path); if (!ctxid(a.asset_id) || assets.has(a.asset_id) || paths.has(a.path.toLowerCase())) error(); assets.add(a.asset_id); paths.add(a.path.toLowerCase()); }
  for (const c of s.checks) { exact(c, "check_id,asset_id,kind,expected"); if (!ctxid(c.check_id) || checks.has(c.check_id) || !assets.has(c.asset_id)) error(); checks.add(c.check_id); used.add(c.asset_id);
    const e = rec(c.expected); switch (c.kind) {
      case "dimensions": exact(e, "width,height"); if (!integer(e.width, 1, 16384) || !integer(e.height, 1, 16384) || e.width * e.height > 16 * 1024 * 1024) error(); break;
      case "mime": exact(e, "mime_type"); if (!["image/png", "image/jpeg"].includes(e.mime_type)) error(); break;
      case "max_bytes": exact(e, "max_bytes"); if (!integer(e.max_bytes, 1, 64 * 1024 * 1024)) error(); break;
      case "alpha": exact(e, "mode"); if (!["opaque", "has_transparency"].includes(e.mode)) error(); break;
      default: error();
    }
  }
  for (const c of s.coverage) { exact(c, "acceptance_id,kind,check_ids"); if (!ctxid(c.acceptance_id) || coverage.has(c.acceptance_id) || c.kind !== "machine_image_v1" || !Array.isArray(c.check_ids) || !c.check_ids.length || new Set(c.check_ids).size !== c.check_ids.length || c.check_ids.some((v: string) => !checks.has(v))) error(); coverage.add(c.acceptance_id); c.check_ids.forEach((v: string) => covered.add(v)); }
  if (used.size !== assets.size || covered.size !== checks.size) error(); return s;
}
export interface SelectedImageVerification { readonly body: string; readonly digest: string; readonly binding: Record<string, any>; readonly spec: Record<string, any> }
/** The policy copies frozen authenticated inputs; model arguments only select an exact tuple. */
export class TeamImageVerificationPolicy {
  private readonly bindings = new Map<string, SelectedImageVerification>();
  constructor(bundle: Record<string, unknown>, grant: TeamModelGrant, epoch: string, authorizedRunVersion: number) {
    verifyTeamRoleBundle(bundle, grant);
    // Supplied from the authenticated execution grant after comparison with
    // run.version. The model's selector and binding cannot choose this value.
    if (!integer(authorizedRunVersion, 1, Number.MAX_SAFE_INTEGER) || !control(grant.run_id) || !control(grant.task_id) || !ctxid(epoch) || bundle.workspace_epoch !== epoch || !control(bundle.input_snapshot_id) || !Array.isArray(bundle.inputs) || !Array.isArray(bundle.review_targets)) error();
    const keys = new Set<string>();
    for (const input of bundle.inputs as any[]) {
      if (typeof input?.key !== "string" || keys.has(input.key)) error(); keys.add(input.key); if (!input.key.startsWith("image_verification_")) continue;
      if (typeof input.body !== "string" || Buffer.byteLength(input.body) > 256 * 1024) error(); const b = exactJSON(input.body);
      if (b?.schema === "team-image-verification-evidence/v1") continue;
      if (input.state !== "loaded" || !sha(input.digest) || teamBytesDigest(input.body) !== input.digest) error();
      exact(b, "schema,authority,mode,run_id,task_id,plan_version,workspace_epoch,input_snapshot_id,spec_origin,spec,target,coverage_ids,artifacts");
      exact(b.spec_origin, "input_key,input_ref,context_receipt_id"); exact(b.spec, "path,sha256,body"); exact(b.target, "task_id,submission_id,result_digest,source_bundle_digest");
      if (b.schema !== "team-image-verification-binding/v1" || b.authority !== "delegated_plan" || b.mode !== "review" || b.run_id !== grant.run_id || b.task_id !== grant.task_id || b.workspace_epoch !== epoch || b.input_snapshot_id !== bundle.input_snapshot_id || !integer(b.plan_version, 1, Number.MAX_SAFE_INTEGER) || b.plan_version !== authorizedRunVersion
        || !["asset_specification", "visual_specification", "asset_manifest"].includes(b.spec_origin.input_key) || !control(b.spec_origin.context_receipt_id) || b.spec_origin.input_ref !== "file:" + b.spec.path || !sha(b.spec.sha256) || typeof b.spec.body !== "string" || teamBytesDigest(b.spec.body) !== b.spec.sha256
        || !control(b.target.task_id) || b.target.task_id === grant.task_id || !control(b.target.submission_id) || !sha(b.target.result_digest) || !sha(b.target.source_bundle_digest)) error();
      verificationPath(b.spec.path); const s = specRules(b.spec.body);
      if (!Array.isArray(b.coverage_ids) || !same([...b.coverage_ids].sort(), s.coverage.map((c: any) => c.acceptance_id).sort()) || !Array.isArray(b.artifacts) || b.artifacts.length !== s.asset_list.length) error();
      const targets = (bundle.review_targets as any[]).filter(t => t.submission_id === b.target.submission_id);
      if (targets.length !== 1 || targets[0].task_id !== b.target.task_id || targets[0].result_digest !== b.target.result_digest || !Array.isArray(targets[0].acceptance_ids) || b.coverage_ids.some((v: string) => !targets[0].acceptance_ids.includes(v))) error();
      const seen = new Set<string>();
      for (const a of b.artifacts) { exact(a, "asset_id,path,sha256,evidence_ref"); if (seen.has(a.asset_id) || !sha(a.sha256) || typeof a.evidence_ref !== "string" || !a.evidence_ref || Buffer.byteLength(a.evidence_ref) > 1024 || !s.asset_list.some((v: any) => v.asset_id === a.asset_id && v.path === a.path)) error(); seen.add(a.asset_id); }
      const key = JSON.stringify([b.spec.path, b.spec.sha256, b.target.submission_id]); if (this.bindings.has(key)) error();
      this.bindings.set(key, { body: input.body, digest: input.digest, binding: b, spec: s });
    }
    if (!this.bindings.size) error();
  }
  select(args: unknown): SelectedImageVerification {
    const a = parseImageVerificationArgs(args), v = this.bindings.get(JSON.stringify([a.spec_path, a.spec_sha256, a.submission_id])); if (!v) error();
    // Keep the policy immutable even if a caller inspects the selected value.
    return { body: v!.body, digest: v!.digest, binding: exactJSON(v!.body), spec: specRules(v!.binding.spec.body) };
  }
}

export class TeamNativeImageVerification {
  private readonly live = new Set<TeamOwnedProcessLifecycle>();
  constructor(private readonly worker: string, private readonly physical: PhysicalWorkspace) { if (!isAbsolute(worker)) error(); }
  private identity() {
    const s = lstatSync(this.physical.canonicalRoot, { bigint: true });
    if (!s.isDirectory() || s.isSymbolicLink() || s.ino === 0n || teamBytesDigest(JSON.stringify([String(s.dev), String(s.ino)])) !== this.physical.physicalId) throw Error("team_image_workspace_changed");
    return { volume: String(s.dev), file: String(s.ino) };
  }
  async execute(selected: SelectedImageVerification, args: unknown, key: string, signal: AbortSignal, check: () => void, expires: number): Promise<OwnedTeamToolResult> {
    check(); signal.throwIfAborted(); if (!sha(key) || !Number.isSafeInteger(expires) || expires <= Date.now()) error();
    const b = selected.binding, command = { version: 1, action: "verify_image_assets", operation_key: key, root: this.physical.canonicalRoot, root_identity: this.identity(), expires_at_ms: Math.min(expires, Date.now() + 30000), run_id: b.run_id, task_id: b.task_id, workspace_epoch: b.workspace_epoch, input_snapshot_id: b.input_snapshot_id, binding_body: selected.body, binding_digest: selected.digest, arguments: parseImageVerificationArgs(args) };
    const child = spawn(this.worker, ["--team-verify-image-assets"], { windowsHide: true, shell: false, stdio: "pipe", env: teamOwnedEnvironment(process.env) });
    const life = new TeamOwnedProcessLifecycle(child, randomUUID()); this.live.add(life);
    const chunks: Buffer[] = []; let bytes = 0, failure: unknown;
    let closed!: () => void, reject!: (e: unknown) => void; const done = new Promise<void>(r => { closed = r; }), failed = new Promise<never>((_, r) => { reject = r; });
    const fail = (e: unknown) => { if (failure) return; failure = e; life.terminate(); void life.stop(0, 2000).then(() => reject(e), reject); };
    child.once("close", closed); child.once("error", fail); child.stdin.on("error", fail); child.stderr.on("data", () => fail(Error("team_image_verification_worker_failed")));
    child.stdout.on("data", (chunk: Buffer) => { bytes += chunk.length; if (bytes > 272 * 1024) fail(Error("team_image_verification_output_limit")); else chunks.push(chunk); });
    const cancel = () => fail(signal.reason ?? Error("team_image_verification_canceled")); signal.addEventListener("abort", cancel, { once: true }); if (signal.aborted) cancel();
    const timer = setTimeout(() => fail(Error("team_image_verification_timeout")), Math.max(1, command.expires_at_ms - Date.now())); child.stdin.end(JSON.stringify(command) + "\n");
    try {
      await Promise.race([done, failed]); if (failure) throw failure; const exit = life.observedExit(); check(); signal.throwIfAborted(); this.identity();
      if (!exit || exit.exitCode !== 0 || exit.signal !== null) throw Error("team_image_verification_result_unknown");
      const frame = parseTeamJSON(new TextDecoder("utf8", { fatal: true }).decode(Buffer.concat(chunks))) as any; exact(frame, "version,primitive,operation_key,state,result");
      if (frame.version !== 1 || frame.primitive !== primitive || frame.operation_key !== key || frame.state !== "completed") error();
      validateImageVerificationResult(frame.result, selected);
      return { success: true, contentItems: [{ type: "inputText", text: JSON.stringify(frame.result) }], operationFacts: frame.result.facts };
    } finally { clearTimeout(timer); signal.removeEventListener("abort", cancel); child.stdin.destroy(); this.live.delete(life); }
  }
  async stop() { await Promise.all([...this.live].map(v => v.stop())); }
}

function validateImageVerificationResult(result: any, selected: SelectedImageVerification): void {
  exact(result, "success,facts"); if (result.success !== true || Buffer.byteLength(JSON.stringify(result)) > 256 * 1024) error(); const f = result.facts, b = selected.binding, s = selected.spec;
  exact(f, "schema,binding_digest,spec_path,spec_sha256,submission_id,coverage_ids,files,checks,status");
  if (f.schema !== "team-image-verification/v1" || f.binding_digest !== selected.digest || f.spec_path !== b.spec.path || f.spec_sha256 !== b.spec.sha256 || f.submission_id !== b.target.submission_id || !same(f.coverage_ids, b.coverage_ids) || !Array.isArray(f.files) || f.files.length !== s.asset_list.length || !Array.isArray(f.checks) || f.checks.length !== s.checks.length) error();
  validateImageMeasurements(f, s, b.artifacts);
}

/** Pure measurement checks; callers must validate their distinct authority and
 * facts envelope before calling this shared validator. */
export function validateImageMeasurements(f: any, s: any, artifacts: readonly any[]): void {
  if (!Array.isArray(f.files) || f.files.length !== s.asset_list.length || !Array.isArray(f.checks) || f.checks.length !== s.checks.length) error();
  const ranks: Record<string, number> = { pass: 0, inconclusive: 1, blocked: 2, fail: 3 }; let overall = "pass";
  const reasons: Record<string, string[]> = { pass: ["ok"], blocked: ["spec_missing", "spec_changed", "asset_missing", "asset_changed", "access_denied", "budget_exceeded"], inconclusive: ["unsupported_format", "decode_failed", "source_changed", "not_checked"] };
  for (let i = 0; i < f.files.length; i++) { const v = f.files[i], a = s.asset_list[i]; exact(v, "asset_id,path,status,reason_code,observed"); if (v.asset_id !== a.asset_id || v.path !== a.path || !reasons[v.status]?.includes(v.reason_code)) error();
    if (v.status !== "pass") { if (v.observed !== null) error(); continue; }
    const o = v.observed; exact(o, "path,sha256,mime_type,size_bytes,width,height,has_transparency,alpha_min,alpha_max,color_space");
    if (o.path !== a.path || o.sha256 !== artifacts.find((x: any) => x.asset_id === a.asset_id)?.sha256 || !["image/png", "image/jpeg"].includes(o.mime_type) || !integer(o.size_bytes, 1, 64 * 1024 * 1024) || !integer(o.width, 1, 16384) || !integer(o.height, 1, 16384) || o.width * o.height > 16 * 1024 * 1024 || !integer(o.alpha_min, 0, 255) || !integer(o.alpha_max, o.alpha_min, 255) || o.has_transparency !== (o.alpha_min < 255) || o.color_space !== "unknown") error();
  }
  for (let i = 0; i < f.checks.length; i++) { const v = f.checks[i], c = s.checks[i], file = f.files.find((x: any) => x.asset_id === c.asset_id); exact(v, "check_id,asset_id,kind,expected,actual,status,reason_code");
    if (v.check_id !== c.check_id || v.asset_id !== c.asset_id || v.kind !== c.kind || !same(v.expected, c.expected)) error();
    if (file.status !== "pass") { if (v.status !== file.status || v.reason_code !== file.reason_code || v.actual !== null) error(); }
    else { const o = file.observed, a = c.kind === "dimensions" ? { width: o.width, height: o.height } : c.kind === "mime" ? { mime_type: o.mime_type } : c.kind === "max_bytes" ? { max_bytes: o.size_bytes } : { mode: o.has_transparency ? "has_transparency" : "opaque" };
      const pass = c.kind === "max_bytes" ? o.size_bytes <= c.expected.max_bytes : same(a, c.expected); if (!same(v.actual, a) || v.status !== (pass ? "pass" : "fail") || v.reason_code !== (pass ? "ok" : "rule_mismatch")) error(); }
    if (ranks[v.status] > ranks[overall]) overall = v.status;
  }
  if (f.status !== overall) error();
}

export { exactJSON as parseImageVerificationJSON, specRules as parseImageVerificationSpec };
