import { compositionPath, compositionRecipe, TEAM_VISUAL_COMPOSITION_RECIPE_REGISTRATION } from "./team-visual-composition-contract";
import { canonicalJSON, parseTeamJSON, TEAM_CONTEXT_BYTE_BUDGET, TeamContextError, teamDigest, validateTeamHandoff } from "./team-context-protocol";
import { readTeamContextFile, readTeamObjectiveFiles, type TeamCapturedContextFile } from "./team-context-files";
import type { PhysicalWorkspace } from "./team-workspace-lock";
import { pixelJSON, pixelPath, pixelShape } from "./team-visual-pixels-contract";
import { parseTeamRuntimeCaptureSpec, runtimeCapturePath, TEAM_RUNTIME_CAPTURE_SPEC_REGISTRATION } from "./team-runtime-capture-documents";
import { parseVisualCandidateDraft, visualDraftDocuments } from "./team-visual-candidate-draft";

export const TEAM_DOCUMENT_REGISTRY_BYTES = 128 * 1024;
export const TEAM_DOCUMENT_REGISTRY_ENTRIES = 64;
const SPEC_BYTES = 64 * 1024;
export const TEAM_VISUAL_COMPARISON_SPEC_REGISTRATION = Object.freeze({
  schema: "team-visual-comparison-spec-registration/v1", kind: "visual_comparison_spec",
  spec_schema: "team-visual-pixel-spec/v1", max_spec_bytes: 16384,
});
export interface RegistryEntry {
  path: string; kind: "image_verification_spec" | "visual_comparison_spec" | "visual_composition_recipe" | "runtime_capture_spec" | "visual_design_candidate_draft"; sha256: string;
  source: { run_id: string; task_id: string; plan_version: number; grant_id: string; worker_epoch: number;
    operation_id: string; operation_result_digest: string; role_result_digest: string; bundle_digest: string };
}
interface Registry { schema: "document_registry/v1"; entries: RegistryEntry[] }
function invalid(): never { throw new TeamContextError("team_context_invalid", "invalid document registry"); }
function conflict(): never { throw new TeamContextError("team_file_context_changed", "registered document or its provenance changed", 409); }
function record(value: unknown): Record<string, unknown> { if (!value || typeof value !== "object" || Array.isArray(value)) invalid(); return value as Record<string, unknown>; }
function keys(value: Record<string, unknown>, expected: readonly string[]): void {
  if (Object.keys(value).length !== expected.length || expected.some(key => !Object.hasOwn(value, key))) invalid();
}
function exactPositiveInteger(raw: string): void {
  const token = /^(-?)(\d+)(?:\.(\d+))?(?:[eE]([+-]?\d+))?$/.exec(raw);
  if (!token || raw.length > 128) invalid();
  const exponent = Number(token[4] ?? "0");
  if (!Number.isSafeInteger(exponent) || Math.abs(exponent) > 64) invalid();
  const fraction = token[3] ?? "", scale = exponent - fraction.length;
  let n = BigInt(token[2] + fraction);
  if (scale < 0) { const divisor = 10n ** BigInt(-scale); if (n % divisor) invalid(); n /= divisor; }
  else n *= 10n ** BigInt(scale);
  if (token[1] || n < 1n || n > BigInt(Number.MAX_SAFE_INTEGER)) invalid();
}
function safeSpecPath(path: unknown): path is string {
  if (typeof path !== "string" || !path.endsWith(".json") || !path || Buffer.byteLength(path) > 512
    || /[\\:\x00-\x1f\x7f*?<>|\"]/.test(path)) return false;
  return path.split("/").every(part => part && part !== "." && part !== ".." && !/[ .]$/.test(part)
    && ![".git", ".aiopentool"].includes(part.toLowerCase()) && !part.toLowerCase().startsWith(".team-")
    && !/^(CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\.|$)/i.test(part));
}

/** Metadata comes only from an already authenticated HANDOFF. This parser
 * checks structure, not server authorization, and never advertises capability. */
export function parseTeamDocumentRegistry(handoffRaw: string): Registry | undefined {
  if (Buffer.byteLength(handoffRaw) > TEAM_CONTEXT_BYTE_BUDGET) invalid();
  const handoff = record(parseTeamJSON(handoffRaw, (path, raw) => {
    if (path.length === 1 && path[0] === "document_registry" && Buffer.byteLength(raw) > TEAM_DOCUMENT_REGISTRY_BYTES)
      throw new TeamContextError("team_context_too_large", "document registry exceeds its byte budget", 413);
    if (path.length === 5 && path[0] === "document_registry" && path[1] === "entries" && path[3] === "source"
      && ["plan_version", "worker_epoch"].includes(path[4])) exactPositiveInteger(raw);
  }));
  if (!Object.hasOwn(handoff, "document_registry")) return undefined;
  const registry = record(handoff.document_registry); keys(registry, ["schema", "entries"]);
  if (registry.schema !== "document_registry/v1" || !Array.isArray(registry.entries) || registry.entries.length > TEAM_DOCUMENT_REGISTRY_ENTRIES) invalid();
  const paths = new Set<string>(), operations = new Set<string>(), tasks = new Map<string, string>();
  for (const value of registry.entries) {
    const entry = record(value); keys(entry, ["path", "kind", "sha256", "source"]);
    if (!safeSpecPath(entry.path) || !["image_verification_spec", "visual_comparison_spec", "visual_composition_recipe", "runtime_capture_spec", "visual_design_candidate_draft"].includes(entry.kind as string) || paths.has(entry.path.toLowerCase())) invalid();
    if (entry.kind === "visual_comparison_spec") { try { pixelPath(entry.path); } catch { invalid(); } }
    if (entry.kind === "visual_composition_recipe") { try { compositionPath(entry.path, ".json"); } catch { invalid(); } }
    if (entry.kind === "runtime_capture_spec") { try { runtimeCapturePath(entry.path, ".json"); } catch { invalid(); } }
    paths.add(entry.path.toLowerCase()); teamDigest(entry.sha256);
    const source = record(entry.source);
    keys(source, ["run_id", "task_id", "plan_version", "grant_id", "worker_epoch", "operation_id", "operation_result_digest", "role_result_digest", "bundle_digest"]);
    for (const key of ["run_id", "task_id", "grant_id", "operation_id"])
      if (typeof source[key] !== "string" || !/^[a-f0-9]{32}$/.test(source[key] as string)) invalid();
    for (const key of ["plan_version", "worker_epoch"]) if (!Number.isSafeInteger(source[key]) || (source[key] as number) < 1) invalid();
    for (const key of ["operation_result_digest", "role_result_digest", "bundle_digest"]) teamDigest(source[key]);
    const operation = source.operation_id as string, task = source.task_id as string;
    const identity = canonicalJSON([source.run_id, source.plan_version, source.worker_epoch, source.role_result_digest, source.bundle_digest]);
    if (operations.has(operation) || tasks.has(task) && tasks.get(task) !== identity) invalid();
    operations.add(operation); tasks.set(task, identity);
  }
  return registry as unknown as Registry;
}

/** Preserve the historical prefix exactly. Same-path later writes have their
 * own operation/submission; they cannot replace a first-registration source. */
export function assertTeamDocumentRegistryTransition(baseRaw: string, candidateRaw: string): void {
  const old = parseTeamDocumentRegistry(baseRaw)?.entries ?? [], next = parseTeamDocumentRegistry(candidateRaw)?.entries ?? [];
  if (next.length < old.length || old.some((entry, i) => canonicalJSON(entry) !== canonicalJSON(next[i]))) conflict();
}

export function readTeamDeclaredContextFiles(workspace: PhysicalWorkspace, handoffRaw: string,
  constraints: readonly TeamCapturedContextFile[], previous: readonly TeamCapturedContextFile[] = [], baseHandoffRaw?: string): TeamCapturedContextFile[] {
  const handoff = validateTeamHandoff(handoffRaw), registry = parseTeamDocumentRegistry(handoffRaw);
  if (baseHandoffRaw !== undefined) assertTeamDocumentRegistryTransition(baseHandoffRaw, handoffRaw);
  if (!registry) return readTeamObjectiveFiles(workspace, handoff.objectives, constraints, previous);
  const oldCount = baseHandoffRaw === undefined ? registry.entries.length : (parseTeamDocumentRegistry(baseHandoffRaw)?.entries.length ?? 0);
  const registered = new Set(registry.entries.map(entry => entry.path.toLowerCase()));
  if (constraints.some(file => registered.has(file.path.toLowerCase()))) invalid();
  const seen = new Set<string>();
  for (const file of previous) { if (seen.has(file.path)) invalid(); seen.add(file.path); }
  // Replaced registry bodies are not part of the fresh context budget. Drop
  // them before the objective reader accounts its intermediate result.
  const files = readTeamObjectiveFiles(workspace, handoff.objectives, constraints, previous.filter(file => !registered.has(file.path.toLowerCase())));
  const result = files.filter(file => !registered.has(file.path.toLowerCase()));
  for (const [index, entry] of registry.entries.entries()) {
    const visual = entry.kind === "visual_comparison_spec", composition = entry.kind === "visual_composition_recipe", capture = entry.kind === "runtime_capture_spec";
    let file: TeamCapturedContextFile;
    try {
      file = readTeamContextFile(workspace, entry.path, capture ? TEAM_RUNTIME_CAPTURE_SPEC_REGISTRATION.max_spec_bytes : composition ? Number(TEAM_VISUAL_COMPOSITION_RECIPE_REGISTRATION.max_spec_bytes) : visual ? TEAM_VISUAL_COMPARISON_SPEC_REGISTRATION.max_spec_bytes : SPEC_BYTES);
    } catch (error) {
      // Only historical capture-document content failures become unavailable.
      // The reader has rechecked workspace identity; path/authority/read races
      // and unknown failures still propagate. Other document kinds are unchanged.
      if (!capture || index >= oldCount || !(error instanceof TeamContextError && error.code === "team_context_too_large"
        || error instanceof TypeError && (error as NodeJS.ErrnoException).code === "ERR_ENCODING_INVALID_ENCODED_DATA")) throw error;
      file = { path: entry.path, scope: "project", state: "not_loaded", body: "", digest: "" };
    }
    if (index >= oldCount && (file.state !== "loaded" || file.digest !== entry.sha256)) conflict();
    if (visual && index >= oldCount && file.state === "loaded") {
      // A new registration proves the original specification is readable. An
      // already registered file reports current raw edits (or absence); NA
      // owns any later invalid-spec gap, never the historical source digest.
      try { const spec = pixelJSON(file.body, TEAM_VISUAL_COMPARISON_SPEC_REGISTRATION.max_spec_bytes); pixelShape(spec, "spec"); pixelPath(spec.actual.path); }
      catch { invalid(); }
    }
    if (composition && index >= oldCount && file.state === "loaded") { try { compositionRecipe(file.body); } catch { invalid(); } }
    if (capture && index >= oldCount && file.state === "loaded") { try { parseTeamRuntimeCaptureSpec(file.body); } catch { invalid(); } }
    if (entry.kind === "visual_design_candidate_draft" && index >= oldCount && file.state === "loaded") { try { parseVisualCandidateDraft(file.body); } catch { invalid(); } }
    result.push(file);
    if (Buffer.byteLength(JSON.stringify(result)) > TEAM_CONTEXT_BYTE_BUDGET)
      throw new TeamContextError("team_context_too_large", "project documents exceed the context byte budget", 413);
  }
  // Explicit references in an unchanged registered draft select these reads.
  // Missing/edited dependencies remain data for assistant follow-up. They do
  // not become valid sources until a later real context ACK contains their SHA.
  const refreshed = new Set<string>();
  for (const entry of registry.entries.filter(e => e.kind === "visual_design_candidate_draft")) {
    const file = result.find(f => f.path === entry.path);
    if (file?.state !== "loaded" || file.digest !== entry.sha256) continue;
    // Additions already passed the strict check above. A legacy draft may
    // no longer parse: keep its captured bytes, but never follow its refs.
    let draft: ReturnType<typeof parseVisualCandidateDraft>;
    try { draft = parseVisualCandidateDraft(file.body); }
    catch { continue; }
    for (const ref of visualDraftDocuments(draft)) {
      const path = ref.ref.slice(5);
      const key = path.toLowerCase();
      if (refreshed.has(key) || registered.has(key) || constraints.some(f => f.path.toLowerCase() === key)) continue;
      refreshed.add(key);
      // Previous FileContext can contain not_loaded (or stale original bytes).
      // A new ACK must observe the newly supplied dependency, never copy that
      // old observation forward indefinitely.
      for (let i = result.length - 1; i >= 0; i--) if (result[i].path.toLowerCase() === key) result.splice(i, 1);
      let dependency: TeamCapturedContextFile;
      try { dependency = readTeamContextFile(workspace, path, SPEC_BYTES); }
      catch (error) {
        if (!(error instanceof TeamContextError && error.code === "team_context_too_large"
          || error instanceof TypeError && (error as NodeJS.ErrnoException).code === "ERR_ENCODING_INVALID_ENCODED_DATA")) throw error;
        dependency = { path, scope: "project", state: "not_loaded", body: "", digest: "" };
      }
      if (Buffer.byteLength(JSON.stringify([...result, dependency])) > TEAM_CONTEXT_BYTE_BUDGET)
        dependency = { path, scope: "project", state: "not_loaded", body: "", digest: "" };
      result.push(dependency);
      if (Buffer.byteLength(JSON.stringify(result)) > TEAM_CONTEXT_BYTE_BUDGET) throw new TeamContextError("team_context_too_large", "project documents exceed the context byte budget", 413);
    }
  }
  return result;
}
