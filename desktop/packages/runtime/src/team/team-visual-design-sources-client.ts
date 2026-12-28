import { typedTeamClient } from "./team-control-client";
import { TEAM_CONTROL_BODY_LIMIT, type TeamControlTransport } from "./team-control-protocol";
import { canonicalJSON, parseTeamJSON } from "./team-context-protocol";
import { teamImageToolPath } from "./team-native-image-tools";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import { TeamVisualDesignCandidateHTTPError, validateTeamVisualDesignCandidate, type TeamVisualDesignCandidate, type TeamVisualDesignCandidateSource } from "./team-visual-design-candidate-client";

interface ProducerBase {
  readonly run_id: string; readonly task_id: string; readonly grant_id: string;
  readonly client_instance_id: string; readonly plan_version: number; readonly worker_epoch: number;
  readonly input_snapshot_id: string; readonly bundle_digest: string;
}
export type TeamVisualSourceProducer = ProducerBase & (
  { readonly kind: "images"; readonly model_step_id: string; readonly response_digest: string; readonly source_kind: "base64" | "url"; readonly source_digest: string; readonly local_commit_id: string }
  | { readonly kind: "crop" | "resize" | "local_inspection"; readonly operation_id: string; readonly request_digest: string; readonly result_digest: string }
);
export interface TeamVisualDesignImageSource {
  readonly image_id: string; readonly artifact_ref: string; readonly path: string; readonly sha256: string;
  readonly size_bytes: number; readonly mime_type: "image/png" | "image/jpeg";
  readonly expected_width_px: number; readonly expected_height_px: number; readonly producer: TeamVisualSourceProducer;
}
export interface TeamVisualDesignSources {
  readonly schema: "team-visual-design-sources/v1"; readonly candidate_id: string;
  readonly manifest_raw_sha256: string; readonly manifest_digest: string;
  readonly input_snapshot_id: string; readonly goal_anchor_digest: string;
  readonly scope: Readonly<Record<string, unknown>>; readonly images: readonly TeamVisualDesignImageSource[];
}
const ID = /^[a-f0-9]{32}$/, SHA = /^[a-f0-9]{64}$/, IDENTIFIER = /^[A-Za-z0-9_.:-]{1,128}$/;
const invalid = (): never => { throw new Error("team_visual_design_sources_invalid"); };
const matches = (value: unknown, pattern: RegExp) => typeof value === "string" && pattern.test(value);
const positive = (value: unknown, max = Number.MAX_SAFE_INTEGER): value is number => typeof value === "number" && Number.isSafeInteger(value) && value > 0 && value <= max;
function exact(value: unknown, names: string): Record<string, any> {
  if (!value || typeof value !== "object" || Array.isArray(value) || Object.keys(value).sort().join(",") !== names.split(",").sort().join(",")) invalid();
  return value as Record<string, any>;
}
function freeze<T>(value: T): T {
  if (value && typeof value === "object") { for (const child of Object.values(value)) freeze(child); Object.freeze(value); }
  return value;
}

/** This validates a projection of journal facts, never display or approval. */
export function validateTeamVisualDesignSources(value: unknown, candidate: TeamVisualDesignCandidate): TeamVisualDesignSources {
  const data = exact(value, "schema,candidate_id,manifest_raw_sha256,manifest_digest,input_snapshot_id,goal_anchor_digest,scope,images");
  const manifest = parseTeamJSON(candidate.manifest_raw) as Record<string, any>;
  if (data.schema !== "team-visual-design-sources/v1" || data.candidate_id !== candidate.candidate_id
    || data.manifest_raw_sha256 !== candidate.raw_sha256 || data.manifest_digest !== candidate.digest
    || data.input_snapshot_id !== candidate.input_snapshot_id || data.goal_anchor_digest !== manifest.goal_anchor_digest
    || canonicalJSON(data.scope) !== canonicalJSON(manifest.scope) || !Array.isArray(data.images)
    || !Array.isArray(manifest.images) || data.images.length !== manifest.images.length || data.images.length < 1 || data.images.length > 32) invalid();
  const seen = new Set<string>();
  for (let i = 0; i < data.images.length; i++) {
    const image = exact(data.images[i], "image_id,artifact_ref,path,sha256,size_bytes,mime_type,expected_width_px,expected_height_px,producer"), original = manifest.images[i];
    if (!matches(image.image_id, IDENTIFIER) || seen.has(image.image_id) || image.image_id !== original.image_id
      || image.artifact_ref !== original.artifact_ref || image.sha256 !== original.sha256 || !matches(image.sha256, SHA)
      || image.expected_width_px !== original.width_px || image.expected_height_px !== original.height_px
      || !positive(image.expected_width_px, 16384) || !positive(image.expected_height_px, 16384)
      || image.expected_width_px * image.expected_height_px > 64 * 1024 * 1024
      || !positive(image.size_bytes, 64 * 1024 * 1024) || !["image/png", "image/jpeg"].includes(image.mime_type)) invalid();
    seen.add(image.image_id); teamImageToolPath(image.path);
    const kind = image.producer?.kind;
    if (!["images", "crop", "resize", "local_inspection"].includes(kind)) invalid();
    const producer = exact(image.producer, "kind,run_id,task_id,grant_id,client_instance_id,plan_version,worker_epoch,input_snapshot_id,bundle_digest," + (kind === "images"
      ? "model_step_id,response_digest,source_kind,source_digest,local_commit_id" : "operation_id,request_digest,result_digest"));
    for (const field of ["run_id", "task_id", "grant_id", "input_snapshot_id"]) if (!matches(producer[field], ID)) invalid();
    if (!matches(producer.client_instance_id, IDENTIFIER) || !matches(producer.bundle_digest, SHA) || !positive(producer.plan_version) || !positive(producer.worker_epoch)) invalid();
    // Historical producers retain their own run/client/snapshot tuple. NA binds
    // that tuple to this owned project and physical workspace epoch.
    if (kind === "images") {
      if (!/^image-artifact:[a-f0-9]{32}$/.test(image.artifact_ref) || !matches(producer.model_step_id, ID)
        || !matches(producer.response_digest, SHA) || !matches(producer.source_digest, SHA)
        || !matches(producer.local_commit_id, IDENTIFIER) || !["base64", "url"].includes(producer.source_kind)
        || producer.source_kind === "base64" && producer.source_digest !== image.sha256) invalid();
    } else if (image.artifact_ref !== `artifact:${producer.operation_id}:${image.path}` || !matches(producer.operation_id, ID)
      || !matches(producer.request_digest, SHA) || !matches(producer.result_digest, SHA)) invalid();
  }
  return freeze(data) as unknown as TeamVisualDesignSources;
}

export class TeamVisualDesignSourcesClient {
  constructor(private readonly ports: {
    transport(): TeamControlTransport;
    ownerScope(): Promise<TeamOwnerScopeSnapshot>;
    assertOwnerScope(scope: TeamOwnerScopeSnapshot): void;
  }) {}
  async read(original: TeamVisualDesignCandidateSource, input: TeamVisualDesignCandidate, signal?: AbortSignal): Promise<TeamVisualDesignSources> {
    const source = Object.freeze({ ...original }), candidate = Object.freeze({ ...input });
    signal?.throwIfAborted();
    const owner = await this.ports.ownerScope();
    const check = () => { this.ports.assertOwnerScope(owner); signal?.throwIfAborted(); };
    check(); validateTeamVisualDesignCandidate(candidate, source, owner);
    const transport = this.ports.transport();
    const response = await typedTeamClient({ teamContextCapabilities: () => transport.teamContextCapabilities(),
      teamControl: (request, abort) => { check(); return transport.teamControl(request, abort); } })(
      "visual_design_candidate_sources_get", undefined, { runId: source.runId, candidateId: candidate.candidate_id }, signal);
    check();
    if (response.status < 200 || response.status >= 300) throw new TeamVisualDesignCandidateHTTPError(response);
    if (response.body.byteLength > TEAM_CONTROL_BODY_LIMIT) invalid();
    const envelope = exact(parseTeamJSON(new TextDecoder("utf8", { fatal: true, ignoreBOM: true }).decode(response.body), (_path, token) => {
      if (/^-?\d/.test(token) && (!/^[1-9][0-9]*$/.test(token) || !Number.isSafeInteger(Number(token)))) invalid();
    }), "success,data");
    if (envelope.success !== true) invalid();
    return validateTeamVisualDesignSources(envelope.data, candidate);
  }
}
