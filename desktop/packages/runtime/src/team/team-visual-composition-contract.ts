import { canonicalJSON, teamBytesDigest } from "./team-context-protocol";
import { pixelJSON, pixelPath } from "./team-visual-pixels-contract";
import { teamVisualCompositionDefinitions as definitions } from "./team-visual-composition-schema";

export const COMPOSITION_PRIMITIVE = "windows-team-visual-composition/v1";
export function compositionInvalid(): never { throw Error("team_visual_composition_input_invalid"); }
export const compositionJSON = pixelJSON;
export function compositionShape(value: any, name: string): void {
  const visit = (v: any, s: any): void => {
    if (!s) compositionInvalid();
    if (s.$ref) return visit(v, definitions[s.$ref.split("/").pop()!]);
    const union = s.oneOf ?? s.anyOf;
    if (union) { const count = union.filter((q: any) => { try { visit(v, q); return true; } catch { return false; } }).length;
      if (s.oneOf ? count !== 1 : count === 0) compositionInvalid(); return; }
    if (Object.hasOwn(s, "const") && canonicalJSON(v) !== canonicalJSON(s.const) || s.enum && !s.enum.includes(v)) compositionInvalid();
    switch (s.type) {
      case "object":
        if (!v || typeof v !== "object" || Array.isArray(v) || Object.keys(v).length !== s.required.length || s.required.some((k: string) => !Object.hasOwn(v, k))) compositionInvalid();
        for (const [k, x] of Object.entries(v)) { if (!s.properties[k]) compositionInvalid(); visit(x, s.properties[k]); } break;
      case "array": if (!Array.isArray(v) || v.length < (s.minItems ?? 0) || v.length > (s.maxItems ?? Infinity)) compositionInvalid(); for (const x of v) if (s.items) visit(x, s.items); break;
      case "string": if (typeof v !== "string" || [...v].length < (s.minLength ?? 0) || [...v].length > (s.maxLength ?? Infinity) || s.pattern && (new RegExp(s.pattern)).exec(v)?.[0] !== v) compositionInvalid(); break;
      case "integer": if (!Number.isSafeInteger(v) || v < (s.minimum ?? -Infinity) || v > (s.maximum ?? Infinity)) compositionInvalid(); break;
      case "boolean": if (typeof v !== "boolean") compositionInvalid(); break;
      case "null": if (v !== null) compositionInvalid(); break;
    }
  };
  visit(value, definitions[name]);
}
const capability = (name: string) => Object.freeze(Object.fromEntries(Object.entries(definitions[name].properties).map(([k, v]: [string, any]) => [k, v.const])));
export const TEAM_VISUAL_COMPOSITION_CAPABILITY = capability("capability");
export const TEAM_VISUAL_COMPOSITION_RECIPE_REGISTRATION = capability("registrationCapability");
export function compositionPath(v: any, extension: ".png" | ".json" = ".png"): string {
  pixelPath(v); if (Buffer.byteLength(v) > 512 || !v.endsWith(extension)) compositionInvalid(); return v;
}
export function compositionArgs(v: unknown): { binding_digest: string } {
  const a = compositionJSON(canonicalJSON(v), 256); compositionShape(a, "args"); return a;
}
export function compositionRecipe(raw: string): Record<string, any> {
  const r = compositionJSON(raw, 32768); compositionShape(r, "recipe"); compositionPath(r.output_path);
  if (r.canvas.width * r.canvas.height > 16777216) compositionInvalid();
  const ids = new Set();
  for (const l of r.layers) {
    compositionPath(l.path);
    if (ids.has(l.layer_id) || l.path.toLowerCase() === r.output_path.toLowerCase()
      || l.clip.x + l.clip.width > r.canvas.width || l.clip.y + l.clip.height > r.canvas.height) compositionInvalid();
    ids.add(l.layer_id);
  }
  return r;
}
export function compositionBinding(body: string): Record<string, any> {
  const b = compositionJSON(body, 131072); compositionShape(b, "binding");
  if (canonicalJSON(b) !== body) compositionInvalid();
  const r = compositionRecipe(b.recipe.body), ref = b.reference;
  compositionPath(b.recipe.path, ".json"); compositionPath(ref.path);
  if (teamBytesDigest(b.recipe.body) !== b.recipe.sha256 || b.recipe_origin.input_ref !== "file:" + b.recipe.path
    || b.recipe_origin.context_receipt_id !== b.scope.input_snapshot_id || BigInt(b.scope.team_id) > 9223372036854775807n
    || canonicalJSON(r.canvas) !== canonicalJSON(b.canvas) || r.output_path !== b.output_path || r.layers.length !== b.layers.length
    || ref.width !== b.canvas.width || ref.height !== b.canvas.height || ref.path.toLowerCase() === b.output_path.toLowerCase()
    || ["source_run_id", "candidate_id", "state_id"].some(k => r.reference[k] !== ref[k])) compositionInvalid();
  let bytes = 0, pixels = 0;
  for (const [i, l] of b.layers.entries()) {
    const s = l.source, o = s.origin, rl = r.layers[i]; compositionPath(s.path);
    if (l.index !== i || l.layer_id !== rl.layer_id || s.path !== rl.path || o.task_key !== rl.source_task_key
      || ["x", "y", "opacity"].some(k => l[k] !== rl[k]) || canonicalJSON(l.clip) !== canonicalJSON(rl.clip)
      || o.task_id === b.scope.task_id || o.access === "assigned_review" && o.acceptance_owner !== "lead_art"
      || s.width * s.height > 16777216) compositionInvalid();
    bytes += s.size_bytes; pixels += s.width * s.height;
  }
  if (bytes > 268435456 || pixels > 67108864) compositionInvalid(); return b;
}
export interface TeamCompositionExecution { operation_id: string; grant_id: string; visual_binding_digest: string; start_id: string }
export function compositionResult(value: unknown, b: Record<string, any>, digest: string, execution: TeamCompositionExecution): any {
  const r = compositionJSON(canonicalJSON(value), 131072); compositionShape(r, "result"); const f = r.facts;
  if (f.binding_digest !== digest || f.recipe_sha256 !== b.recipe.sha256 || canonicalJSON(f.scope) !== canonicalJSON(b.scope)
    || canonicalJSON(f.execution) !== canonicalJSON(execution) || f.files.length !== b.layers.length) compositionInvalid();
  for (const [i, o] of f.files.entries()) {
    const l = b.layers[i], s = l.source;
    if (o.index !== i || o.layer_id !== l.layer_id || o.path !== s.path || o.expected_sha256 !== s.sha256) compositionInvalid();
    if (o.status === "verified" && (o.reason_code !== "none" || !o.observed || o.observed.sha256 !== s.sha256 || o.observed.size_bytes !== s.size_bytes)) compositionInvalid();
    if (o.status !== "verified" && o.reason_code === "none" || o.status === "not_read" && (o.reason_code !== "not_attempted" || o.observed !== null)
      || o.status === "unavailable" && o.observed !== null) compositionInvalid();
  }
  if (f.status === "blocked") {
    if (r.success || f.reason_code === "none" || f.composition !== null || r.artifacts.length) compositionInvalid(); return r;
  }
  const c = f.composition;
  if (!r.success || f.reason_code !== "none" || f.files.some((o: any) => o.status !== "verified") || !c || c.width !== b.canvas.width
    || c.height !== b.canvas.height || c.layers.length !== b.layers.length || r.artifacts.length !== 1
    || r.artifacts[0].path !== b.output_path || r.artifacts[0].digest !== c.png_sha256) compositionInvalid();
  for (const [i, l] of c.layers.entries()) {
    const bl = b.layers[i], s = bl.source;
    const x = Math.max(0, bl.x, bl.clip.x), y = Math.max(0, bl.y, bl.clip.y);
    const right = Math.min(c.width, bl.x + s.width, bl.clip.x + bl.clip.width), bottom = Math.min(c.height, bl.y + s.height, bl.clip.y + bl.clip.height);
    const coverage = right <= x || bottom <= y ? { x: 0, y: 0, width: 0, height: 0 } : { x, y, width: right - x, height: bottom - y };
    if (l.index !== i || l.source_sha256 !== s.sha256 || l.source_size !== s.size_bytes || l.source_width !== s.width || l.source_height !== s.height
      || ["x", "y", "opacity"].some(k => l[k] !== bl[k]) || canonicalJSON(l.clip) !== canonicalJSON(bl.clip)
      || canonicalJSON(l.coverage) !== canonicalJSON(coverage) || l.sampled_pixels !== coverage.width * coverage.height) compositionInvalid();
  }
  return r;
}
