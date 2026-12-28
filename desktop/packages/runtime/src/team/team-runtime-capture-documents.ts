import { parseTeamJSON, teamBytesDigest, TeamContextError } from "./team-context-protocol";
import { pixelPath } from "./team-visual-pixels-contract";

export const TEAM_RUNTIME_CAPTURE_SPEC_REGISTRATION = Object.freeze({
  schema: "team-runtime-capture-spec-registration/v1", kind: "runtime_capture_spec",
  spec_schema: "team-runtime-capture-spec/v1", max_spec_bytes: 16384,
});
export interface TeamRuntimeCaptureSpec {
  schema: "team-runtime-capture-spec/v1";
  reference: { source_run_id: string; candidate_id: string; state_id: string };
  candidate: { source_task_key: string; manifest_path: string };
  environment_profile_id: string;
  viewport: { width_css: number; height_css: number; dpr: number };
  observations: { id: string; test_id: string; expected_text: string }[];
  output: { png_path: string; evidence_path: string };
}
export interface TeamRuntimeCandidateManifest {
  schema: "team-runtime-candidate/v1"; entry_resource_id: string;
  resources: { id: string; path: string; request_path: string; kind: string; mime_type: string;
    sha256: string; size_bytes: number; required: boolean }[];
}
export interface TeamRuntimeDocument<T> { readonly body: string; readonly sha256: string; readonly document: T }
type Raw = string | Uint8Array;
function invalid(): never { throw new TeamContextError("team_context_invalid", "invalid runtime capture document"); }
function object(value: unknown, keys: string): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value)) invalid();
  const expected = keys.split(","), result = value as Record<string, unknown>;
  if (Object.keys(result).length !== expected.length || expected.some(key => !Object.hasOwn(result, key))) invalid();
  return result;
}
function pattern(value: unknown, expression: RegExp): string {
  if (typeof value !== "string" || expression.exec(value)?.[0] !== value) invalid(); return value;
}
const identifier = (value: unknown) => pattern(value, /^[A-Za-z0-9_.:-]{1,128}$/);
const observationID = (value: unknown) => pattern(value, /^[A-Za-z0-9_-]{1,128}$/);
function integer(value: unknown, maximum: number): number {
  if (typeof value !== "number" || !Number.isSafeInteger(value) || value < 1 || value > maximum) invalid(); return value;
}
export function runtimeCapturePath(value: unknown, suffix = ""): string {
  const path = pixelPath(value); if (!path.endsWith(suffix)) invalid(); return path;
}
function rawDocument(input: Raw, maximum: number): { body: string; value: unknown } {
  if (typeof input !== "string" && !(input instanceof Uint8Array)) invalid();
  if ((typeof input === "string" ? Buffer.byteLength(input) : input.byteLength) > maximum) invalid();
  let body: string;
  try { body = typeof input === "string" ? input : new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(input); }
  catch { return invalid(); }
  // The callback sees original tokens, before shape checks can accept rounded
  // decimal/exponent values. This document family has only unsigned integers.
  const value = parseTeamJSON(body, undefined, token => {
    if (!/^(?:0|[1-9][0-9]*)$/.test(token) || token.length > 16 || BigInt(token) > BigInt(Number.MAX_SAFE_INTEGER)) invalid();
  });
  return { body, value };
}
function unique(set: Set<string>, value: string): void { if (set.has(value)) invalid(); set.add(value); }

/** Document acceptance is not source, environment, approval or runner proof. */
export function parseTeamRuntimeCaptureSpec(input: Raw): TeamRuntimeDocument<TeamRuntimeCaptureSpec> {
  const { body, value } = rawDocument(input, TEAM_RUNTIME_CAPTURE_SPEC_REGISTRATION.max_spec_bytes);
  const spec = object(value, "schema,reference,candidate,environment_profile_id,viewport,observations,output");
  if (spec.schema !== "team-runtime-capture-spec/v1") invalid();
  const reference = object(spec.reference, "source_run_id,candidate_id,state_id");
  for (const key of ["source_run_id", "candidate_id"]) pattern(reference[key], /^[a-f0-9]{32}$/);
  identifier(reference.state_id);
  const candidate = object(spec.candidate, "source_task_key,manifest_path");
  identifier(candidate.source_task_key); runtimeCapturePath(candidate.manifest_path, ".json"); identifier(spec.environment_profile_id);
  const viewport = object(spec.viewport, "width_css,height_css,dpr");
  const width = integer(viewport.width_css, 4096), height = integer(viewport.height_css, 4096), dpr = integer(viewport.dpr, 3);
  if (width > Math.floor(8192 / dpr) || height > Math.floor(8192 / dpr)) invalid();
  const physicalWidth = width * dpr, physicalHeight = height * dpr;
  if (physicalWidth > Math.floor(16777216 / physicalHeight)) invalid();
  if (!Array.isArray(spec.observations) || spec.observations.length > 128) invalid();
  const ids = new Set<string>(), testIDs = new Set<string>();
  for (const item of spec.observations) {
    const observation = object(item, "id,test_id,expected_text");
    unique(ids, observationID(observation.id)); unique(testIDs, observationID(observation.test_id));
    if (typeof observation.expected_text !== "string" || Buffer.byteLength(observation.expected_text) > 4096
      || /[\x00-\x08\x0b\x0c\x0e-\x1f\x7f-\x9f]/u.test(observation.expected_text)) invalid();
  }
  const output = object(spec.output, "png_path,evidence_path");
  runtimeCapturePath(output.png_path, ".png"); runtimeCapturePath(output.evidence_path, ".json");
  if (output.png_path === output.evidence_path || output.evidence_path === candidate.manifest_path) invalid();
  return { body, sha256: teamBytesDigest(body), document: spec as unknown as TeamRuntimeCaptureSpec };
}

const mimeTypes: Readonly<Record<string, readonly string[]>> = Object.freeze({
  document: ["text/html"], script: ["text/javascript", "application/javascript"], stylesheet: ["text/css"],
  image: ["image/png", "image/jpeg", "image/webp"], font: ["font/woff2", "font/woff", "font/ttf", "font/otf"], fixture: ["application/json"],
});
export function parseTeamRuntimeCandidateManifest(input: Raw): TeamRuntimeDocument<TeamRuntimeCandidateManifest> {
  const { body, value } = rawDocument(input, 65536), manifest = object(value, "schema,entry_resource_id,resources");
  if (manifest.schema !== "team-runtime-candidate/v1") invalid(); identifier(manifest.entry_resource_id);
  if (!Array.isArray(manifest.resources) || manifest.resources.length < 1 || manifest.resources.length > 128) invalid();
  const ids = new Set<string>(), paths = new Set<string>(), routes = new Set<string>();
  let total = 0, documents = 0;
  for (const item of manifest.resources) {
    const resource = object(item, "id,path,request_path,kind,mime_type,sha256,size_bytes,required");
    unique(ids, identifier(resource.id)); unique(paths, runtimeCapturePath(resource.path));
    const route = pattern(resource.request_path, /^\/[A-Za-z0-9._~/-]{1,511}$/);
    if (route.slice(1).split("/").some(part => !part || part === "." || part === "..")) invalid(); unique(routes, route);
    if (typeof resource.kind !== "string" || !Object.hasOwn(mimeTypes, resource.kind) || typeof resource.mime_type !== "string"
      || !mimeTypes[resource.kind].includes(resource.mime_type)) invalid();
    pattern(resource.sha256, /^[a-f0-9]{64}$/);
    const size = integer(resource.size_bytes, 16777216); if (size > 134217728 - total) invalid(); total += size;
    if (typeof resource.required !== "boolean") invalid();
    if (resource.kind === "document") { documents++; if (resource.id !== manifest.entry_resource_id || !resource.required) invalid(); }
  }
  if (documents !== 1) invalid();
  return { body, sha256: teamBytesDigest(body), document: manifest as unknown as TeamRuntimeCandidateManifest };
}

/** Parse both raw documents; never trust a caller-supplied parsed DTO. Path
 * equality here is original bytes, not a claim of physical file identity. */
export function parseTeamRuntimeCapturePair(specRaw: Raw, manifestRaw: Raw): {
  spec: TeamRuntimeDocument<TeamRuntimeCaptureSpec>; manifest: TeamRuntimeDocument<TeamRuntimeCandidateManifest>;
} {
  const spec = parseTeamRuntimeCaptureSpec(specRaw), manifest = parseTeamRuntimeCandidateManifest(manifestRaw);
  const { png_path, evidence_path } = spec.document.output;
  if (manifest.document.resources.some(resource => [png_path, evidence_path, spec.document.candidate.manifest_path].includes(resource.path))) invalid();
  return { spec, manifest };
}
