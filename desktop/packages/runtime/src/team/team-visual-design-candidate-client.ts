import { typedTeamClient } from "./team-control-client";
import { TEAM_CONTROL_BODY_LIMIT, TEAM_VISUAL_DESIGN_MANIFEST_LIMIT, type TeamControlResponse, type TeamControlTransport } from "./team-control-protocol";
import { parseTeamJSON, teamBytesDigest, teamJSONDigest } from "./team-context-protocol";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";

const ID = /^[a-f0-9]{32}$/;
const SHA = /^[a-f0-9]{64}$/;
const IDENTIFIER = /^[A-Za-z0-9_.:-]{1,128}$/;

/** Original accepted run/context identity supplied by the trusted host, never
 * inferred from model arguments or a returned manifest. Historical reads keep
 * this original snapshot even when the run has moved to a newer context. */
export interface TeamVisualDesignCandidateSource {
  readonly runId: string; readonly projectId: string; readonly sessionId: string;
  readonly teamId: string; readonly configSnapshotDigest: string;
  readonly clientInstanceId: string; readonly workspaceId: string; readonly workspaceEpoch: string;
  readonly inputSnapshotId: string; readonly goalAnchorDigest: string;
}

export interface TeamVisualDesignCandidate {
  readonly candidate_id: string; readonly run_id: string; readonly baseline_id: string;
  readonly revision: number; readonly input_snapshot_id: string;
  readonly raw_sha256: string; readonly digest: string;
  readonly proof_state: "requires_trusted_source";
  readonly manifest_raw: string; readonly created_at: number;
}

/** Preserves a rejected server response for existing host error presentation. */
export class TeamVisualDesignCandidateHTTPError extends Error {
  readonly status: number;
  readonly body: Uint8Array;
  constructor(response: TeamControlResponse) {
    super(`team_visual_design_candidate_http_${response.status}`);
    this.status = response.status; this.body = Uint8Array.from(response.body);
  }
}

/** Host-only typed transport. Registration is an immutable proposal, not a
 * display receipt, approval, execution grant, or model tool. */
export class TeamVisualDesignCandidateClient {
  constructor(private readonly ports: {
    transport: () => TeamControlTransport;
    ownerScope: () => Promise<TeamOwnerScopeSnapshot>;
    assertOwnerScope: (scope: TeamOwnerScopeSnapshot) => void;
  }) {}

  async register(source: TeamVisualDesignCandidateSource, manifestRaw: string, signal?: AbortSignal): Promise<TeamVisualDesignCandidate> {
    return this.request("visual_design_candidate_register", source, undefined, manifestRaw, signal);
  }

  async read(source: TeamVisualDesignCandidateSource, candidateId: string, signal?: AbortSignal): Promise<TeamVisualDesignCandidate> {
    if (typeof candidateId !== "string" || !ID.test(candidateId)) invalid();
    return this.request("visual_design_candidate_get", source, candidateId, undefined, signal);
  }

  private async request(action: "visual_design_candidate_register" | "visual_design_candidate_get", original: TeamVisualDesignCandidateSource, candidateId: string | undefined, raw: string | undefined, signal?: AbortSignal): Promise<TeamVisualDesignCandidate> {
    // Copy before the first await: callers cannot change the expected identity
    // during capability negotiation or an in-flight request.
    const source = Object.freeze({ ...original }); validateSource(source);
    signal?.throwIfAborted();
    const owner = await this.ports.ownerScope();
    const check = () => { this.ports.assertOwnerScope(owner); signal?.throwIfAborted(); };
    check();
    const scope = expectedScope(source, owner);
    if (raw !== undefined) manifestIdentity(raw, source, scope);
    const transport = this.ports.transport();
    const guarded: TeamControlTransport = {
      teamContextCapabilities: () => transport.teamContextCapabilities(),
      teamControl: (request, abort) => { check(); return transport.teamControl(request, abort); },
    };
    const response = await typedTeamClient(guarded)(action, raw === undefined ? undefined : Buffer.from(raw, "utf8"), { runId: source.runId, ...(candidateId ? { candidateId } : {}) }, signal);
    check();
    if (response.status < 200 || response.status >= 300) throw new TeamVisualDesignCandidateHTTPError(response);
    if (response.body.byteLength > TEAM_CONTROL_BODY_LIMIT) invalid();
    let root: unknown;
    try { root = parseTeamJSON(new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(response.body)); } catch { invalid(); }
    const envelope = exact(root, ["success", "data"]);
    if (envelope.success !== true) invalid();
    return validateTeamVisualDesignCandidate(envelope.data, source, owner, candidateId, raw);
  }
}

/** Revalidates an original candidate before another host-only operation. */
export function validateTeamVisualDesignCandidate(input: unknown, source: TeamVisualDesignCandidateSource, owner: TeamOwnerScopeSnapshot, candidateId?: string, raw?: string): TeamVisualDesignCandidate {
    validateSource(source);
    const scope = expectedScope(source, owner);
    const value = exact(input, ["candidate_id", "run_id", "baseline_id", "revision", "input_snapshot_id", "raw_sha256", "digest", "proof_state", "manifest_raw", "created_at"]);
    if (typeof value.candidate_id !== "string" || !ID.test(value.candidate_id) || candidateId !== undefined && value.candidate_id !== candidateId
      || value.run_id !== source.runId || value.proof_state !== "requires_trusted_source" || !positiveSafe(value.created_at)) invalid();
    const manifest = manifestIdentity(value.manifest_raw, source, scope);
    if (value.baseline_id !== manifest.baseline_id || value.revision !== manifest.revision || value.input_snapshot_id !== source.inputSnapshotId
      || value.raw_sha256 !== teamBytesDigest(value.manifest_raw as string) || value.digest !== teamJSONDigest(value.manifest_raw as string)
      || raw !== undefined && value.manifest_raw !== raw) invalid();
    return Object.freeze({ ...value }) as unknown as TeamVisualDesignCandidate;
}

function invalid(): never { throw new Error("team_visual_design_candidate_invalid"); }
function positiveSafe(value: unknown): value is number { return typeof value === "number" && Number.isSafeInteger(value) && value > 0; }
function exact(value: unknown, keys: readonly string[]): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value)) invalid();
  const object = value as Record<string, unknown>;
  if (Object.keys(object).length !== keys.length || keys.some(key => !Object.hasOwn(object, key))) invalid();
  return object;
}
function validateSource(source: TeamVisualDesignCandidateSource): void {
  for (const value of [source.runId, source.projectId, source.inputSnapshotId]) if (typeof value !== "string" || !ID.test(value)) invalid();
  for (const value of [source.sessionId, source.clientInstanceId, source.workspaceId, source.workspaceEpoch]) if (typeof value !== "string" || !IDENTIFIER.test(value)) invalid();
  for (const value of [source.configSnapshotDigest, source.goalAnchorDigest]) if (typeof value !== "string" || !SHA.test(value)) invalid();
  // NA validTeamVisualDesignScope uses teamVisualSafeInteger, not int64 max.
  if (typeof source.teamId !== "string" || !/^[1-9][0-9]{0,15}$/.test(source.teamId) || !Number.isSafeInteger(Number(source.teamId))) invalid();
}
function expectedScope(source: TeamVisualDesignCandidateSource, owner: TeamOwnerScopeSnapshot): Record<string, unknown> {
  const userId = Number(owner.owner.relayUserId);
  if (!positiveSafe(userId) || userId > 2147483647 || String(userId) !== owner.owner.relayUserId || typeof owner.owner.answerUserId !== "string" || !IDENTIFIER.test(owner.owner.answerUserId)) invalid();
  return { user_id: userId, answer_user_id: owner.owner.answerUserId, team_id: source.teamId, template_key: "heavy",
    config_snapshot_digest: source.configSnapshotDigest, project_id: source.projectId, run_id: source.runId,
    session_id: source.sessionId, client_instance_id: source.clientInstanceId, workspace_id: source.workspaceId, workspace_epoch: source.workspaceEpoch };
}
function manifestIdentity(raw: unknown, source: TeamVisualDesignCandidateSource, expected: Record<string, unknown>): Record<string, unknown> {
  if (typeof raw !== "string" || Buffer.byteLength(raw, "utf8") === 0 || Buffer.byteLength(raw, "utf8") > TEAM_VISUAL_DESIGN_MANIFEST_LIMIT) invalid();
  let parsed: unknown;
  try { parsed = parseTeamJSON(raw); } catch { invalid(); }
  const manifest = exact(parsed, ["schema", "scope", "baseline_id", "revision", "input_snapshot_id", "goal_anchor_digest", "requirement_ids", "images", "states"]);
  const scope = exact(manifest.scope, Object.keys(expected));
  if (Object.keys(expected).some(key => scope[key] !== expected[key]) || manifest.schema !== "team-visual-design-manifest/v1"
    || typeof manifest.baseline_id !== "string" || !IDENTIFIER.test(manifest.baseline_id) || !positiveSafe(manifest.revision)
    || manifest.input_snapshot_id !== source.inputSnapshotId || manifest.goal_anchor_digest !== source.goalAnchorDigest
    || !Array.isArray(manifest.requirement_ids) || !Array.isArray(manifest.images) || !Array.isArray(manifest.states)) invalid();
  // NA owns complete image/layout/environment semantics. JCS validates the
  // entire JSON value while preserving legitimate fractional DPR and zoom.
  teamJSONDigest(raw);
  return manifest;
}
