import { parseTeamJSON, teamJSONDigest } from "./team-context-protocol";
import { teamImageToolPath } from "./team-native-image-tools";

export const TEAM_VISUAL_CANDIDATE_REGISTRATION = Object.freeze({ schema: "team-visual-design-candidate-registration/v1",
  kind: "visual_design_candidate_draft", draft_schema: "team-visual-design-candidate-draft/v1", max_spec_bytes: 65536 });
export interface VisualDraftDocument { ref: string; sha256: string }
export interface VisualDraftImage { image_id: string; artifact_ref: string; sha256: string; width_px: number; height_px: number }
export interface VisualCandidateDraft {
  schema: "team-visual-design-candidate-draft/v1"; baseline_id: string; revision: number; requirement_ids: string[];
  images: VisualDraftImage[]; states: Array<Record<string, any>>;
}
const label = /^[A-Za-z0-9_.:-]{1,128}$/, digest = /^[a-f0-9]{64}$/;
const fail = (): never => { throw Error("team_visual_candidate_draft_invalid"); };
function shape(value: unknown, keys: string): Record<string, any> {
  if (!value || typeof value !== "object" || Array.isArray(value) || Object.keys(value).sort().join(",") !== keys.split(",").sort().join(",")) fail();
  return value as Record<string, any>;
}
function ids(value: unknown, max: number): Set<string> {
  if (!Array.isArray(value) || !value.length || value.length > max || value.some(v => typeof v !== "string" || !label.test(v))) fail();
  const result = new Set(value as string[]); if (result.size !== (value as string[]).length) fail(); return result;
}
function integer(n: unknown, max = Number.MAX_SAFE_INTEGER): void { if (!Number.isSafeInteger(n) || Number(n) < 1 || Number(n) > max) fail(); }
function doc(value: unknown): VisualDraftDocument {
  const r = shape(value, "ref,sha256");
  if (typeof r.ref !== "string" || !r.ref.startsWith("file:") || typeof r.sha256 !== "string" || !digest.test(r.sha256)) fail();
  teamImageToolPath(r.ref.slice(5)); return r as VisualDraftDocument;
}
/** The draft contains no owner, receipt or approval. All design fields remain
 * proposals; actual sources are checked independently before registration. */
export function parseVisualCandidateDraft(raw: string): VisualCandidateDraft {
  if (!raw || Buffer.byteLength(raw) > TEAM_VISUAL_CANDIDATE_REGISTRATION.max_spec_bytes) fail();
  teamJSONDigest(raw);
  const d = shape(parseTeamJSON(raw), "schema,baseline_id,revision,requirement_ids,images,states");
  if (d.schema !== TEAM_VISUAL_CANDIDATE_REGISTRATION.draft_schema || typeof d.baseline_id !== "string" || !label.test(d.baseline_id)) fail();
  integer(d.revision); const requirements = ids(d.requirement_ids, 128);
  if (!Array.isArray(d.images) || !d.images.length || d.images.length > 32 || !Array.isArray(d.states) || !d.states.length || d.states.length > 32) fail();
  const images = new Set<string>(), artifacts = new Set<string>(); let pixels = 0;
  for (const rawImage of d.images) {
    const image = shape(rawImage, "image_id,artifact_ref,sha256,width_px,height_px");
    if (typeof image.image_id !== "string" || !label.test(image.image_id) || images.has(image.image_id)
      || typeof image.artifact_ref !== "string" || artifacts.has(image.artifact_ref.toLowerCase()) || typeof image.sha256 !== "string" || !digest.test(image.sha256)) fail();
    if (!/^image-artifact:[a-f0-9]{32}$/.test(image.artifact_ref)) {
      const match = /^artifact:([a-f0-9]{32}):(.+)$/.exec(image.artifact_ref); if (!match) fail(); teamImageToolPath(match![2]);
    }
    integer(image.width_px, 16384); integer(image.height_px, 16384);
    pixels += image.width_px * image.height_px; if (image.width_px * image.height_px > 64 * 1024 * 1024 || pixels > 64 * 1024 * 1024) fail();
    images.add(image.image_id); artifacts.add(image.artifact_ref.toLowerCase());
  }
  const states = new Set<string>(), used = new Set<string>(), covered = new Set<string>(), documents = new Map<string, string>();
  for (const rawState of d.states) {
    const state = shape(rawState, "state_id,page_id,requirement_ids,reference_image_id,environment,data_fixture,data_layout_contract,layer_specification");
    if (typeof state.state_id !== "string" || !label.test(state.state_id) || states.has(state.state_id)
      || typeof state.page_id !== "string" || !label.test(state.page_id) || !images.has(state.reference_image_id)) fail();
    for (const id of ids(state.requirement_ids, 128)) { if (!requirements.has(id)) fail(); covered.add(id); }
    const env = shape(state.environment, "document,os_build,browser_build,font_set_sha256,viewport_width,viewport_height,dpr,zoom,color_profile,locale,theme");
    integer(env.viewport_width, 16384); integer(env.viewport_height, 16384);
    for (const n of [env.dpr, env.zoom]) if (typeof n !== "number" || !Number.isFinite(n) || n < 0.1 || n > 8) fail();
    if (env.color_profile !== "srgb" || typeof env.font_set_sha256 !== "string" || !digest.test(env.font_set_sha256)) fail();
    for (const text of [env.os_build, env.browser_build, env.locale, env.theme]) if (typeof text !== "string" || !text.trim() || Buffer.byteLength(text) > 256 || /[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]/.test(text)) fail();
    for (const value of [env.document, state.data_fixture, state.data_layout_contract, state.layer_specification]) {
      const ref = doc(value), key = ref.ref.toLowerCase(), identity = JSON.stringify(ref);
      if (documents.has(key) && documents.get(key) !== identity) fail(); documents.set(key, identity);
    }
    states.add(state.state_id); used.add(state.reference_image_id);
  }
  if (used.size !== images.size || covered.size !== requirements.size) fail();
  return d as VisualCandidateDraft;
}
export function visualDraftDocuments(draft: VisualCandidateDraft): VisualDraftDocument[] {
  const refs = new Map<string, VisualDraftDocument>();
  for (const state of draft.states) for (const value of [state.environment.document, state.data_fixture, state.data_layout_contract, state.layer_specification]) {
    const ref = doc(value); refs.set(ref.ref, ref);
  }
  return [...refs.values()];
}
