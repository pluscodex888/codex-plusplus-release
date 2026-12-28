import { createPublicKey, randomUUID, verify } from "node:crypto";
import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { typedTeamClient } from "./team-control-client";
import type { TeamControlTransport, TeamControlResponse } from "./team-control-protocol";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import { TeamPreparedVisualGallery } from "./team-visual-design-gallery";
import type { TeamVisualDisplaySession } from "./team-visual-design-browser";
import type { TeamVisualDisplayRecord } from "./team-visual-design-window";
import { TeamVisualDesignCandidateHTTPError } from "./team-visual-design-candidate-client";

const ID = /^[a-f0-9]{32}$/, SHA = /^[a-f0-9]{64}$/, LABEL = /^[A-Za-z0-9_.:-]{1,128}$/;
const BODY_LIMIT = 32768, CHALLENGE_LIMIT = 65536;
export interface TeamVisualChallengeImage {
  readonly image_id: string; readonly artifact_ref: string; readonly sha256: string; readonly size_bytes: number;
  readonly mime_type: string; readonly width_px: number; readonly height_px: number;
}
export interface TeamVisualDisplayChallengePayload {
  readonly schema: "team-visual-display-challenge/v1"; readonly challenge_id: string; readonly scope_id: string;
  readonly candidate_id: string; readonly source_run_id: string; readonly display_run_id: string; readonly project_id: string;
  readonly session_id: string; readonly client_instance_id: string; readonly workspace_id: string; readonly workspace_epoch: string;
  readonly baseline_id: string; readonly revision: number; readonly manifest_raw_sha256: string; readonly manifest_digest: string;
  readonly state_ids: readonly string[]; readonly requirement_ids: readonly string[]; readonly images: readonly TeamVisualChallengeImage[];
  readonly gallery_digest: string; readonly device_binding_digest: string; readonly surface_kind: "windows_desktop";
  readonly surface_binding_ref: string; readonly expected_decision_version: number; readonly nonce: string;
  readonly issued_at_ms: number; readonly expires_at_ms: number;
}
export interface TeamVisualDisplayChallenge {
  readonly challenge_id: string; readonly challenge_raw: string; readonly challenge_digest: string;
  readonly expires_at_ms: number; readonly replayed: boolean; readonly payload: TeamVisualDisplayChallengePayload;
}
export interface TeamVisualDisplayReceipt {
  readonly display_receipt_id: string; readonly challenge_id: string; readonly receipt_digest: string;
  readonly manifest_digest: string; readonly gallery_digest: string; readonly replayed: boolean;
}
export interface TeamVisualDisplayClientPorts {
  gallery: TeamPreparedVisualGallery; display: TeamVisualDisplaySession; owner: TeamOwnerScopeSnapshot;
  transport: TeamControlTransport; signal: AbortSignal;
  /** Host checks its original owner/session/physical binding; never renderer data. */
  assertCurrent(): void;
  /** Host must compare with its live native viewer, including focus and generation. */
  assertObservationCurrent(record: TeamVisualDisplayRecord): void;
  devicePublicKey: string;
  /** Private Host port. Invoke check immediately before signing with the existing registered Ed25519 identity. */
  sign(message: Uint8Array, check: () => void): Promise<Uint8Array>;
  now?: () => number;
}
function invalid(code = "invalid"): never { throw Error("team_visual_display_" + code); }
function object(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value)) invalid();
  return value as Record<string, unknown>;
}
function exact(value: unknown, keys: string): Record<string, unknown> {
  const result = object(value);
  if (Object.keys(result).sort().join(",") !== keys.split(",").sort().join(",")) invalid();
  return result;
}
function text(value: unknown, pattern: RegExp): string { if (typeof value !== "string" || !pattern.test(value)) invalid(); return value; }
function integer(value: unknown, minimum = 1): number { if (typeof value !== "number" || !Number.isSafeInteger(value) || value < minimum) invalid(); return value; }
function ids(value: unknown, max = 128): string[] {
  if (!Array.isArray(value) || value.length < 1 || value.length > max) invalid();
  const result = value.map(v => text(v, LABEL)); if (new Set(result).size !== result.length) invalid(); return result;
}
function freeze<T>(value: T): T {
  if (value && typeof value === "object") { for (const child of Object.values(value)) freeze(child); Object.freeze(value); } return value;
}
function base64(value: unknown, size: number): Buffer {
  if (typeof value !== "string") invalid();
  const bytes = Buffer.from(value, "base64"); if (bytes.length !== size || bytes.toString("base64") !== value) invalid(); return bytes;
}
function responseData(response: TeamControlResponse, limit: number): Record<string, unknown> {
  if (response.status !== 200) throw new TeamVisualDesignCandidateHTTPError(response);
  if (response.body.byteLength < 1 || response.body.byteLength > limit) invalid();
  const envelope = exact(parseTeamJSON(new TextDecoder("utf8", { fatal: true, ignoreBOM: true }).decode(response.body)), "success,data");
  if (envelope.success !== true) invalid(); return object(envelope.data);
}

/** Host-only display reporting. It neither exposes a generic signer nor accepts
 * renderer events. The signed event is a controlled-client report, not approval
 * or proof that a physical human was present. No keys are created here. */
export class TeamVisualDisplayClient {
  readonly #ports: TeamVisualDisplayClientPorts;
  readonly #display: TeamVisualDisplaySession;
  readonly #owner: TeamOwnerScopeSnapshot;
  readonly #images: readonly TeamVisualChallengeImage[];
  readonly #stateIDs: readonly string[];
  readonly #requirementIDs: readonly string[];
  readonly #galleryDigest: string;
  readonly #publicKey: ReturnType<typeof createPublicKey>;
  readonly #abort = new AbortController();
  readonly #removeAbort: () => void;
  #disposed = false;
  #busy = false;
  #requestRaw?: string;
  #challenge?: TeamVisualDisplayChallenge;
  #observation?: TeamVisualDisplayRecord;
  #proof?: { raw: string; digest: string; receiptID: string };
  #receipt?: TeamVisualDisplayReceipt;

  constructor(ports: TeamVisualDisplayClientPorts) {
    this.#ports = { ...ports }; this.#display = Object.freeze({ ...ports.display });
    this.#owner = freeze(structuredClone(ports.owner));
    const abort = () => this.dispose(); this.#removeAbort = () => ports.signal.removeEventListener("abort", abort);
    ports.signal.addEventListener("abort", abort, { once: true });
    if (!(ports.gallery instanceof TeamPreparedVisualGallery)) invalid();
    const d = this.#display, scope = ports.gallery.sources.scope;
    text(d.runId, ID); text(d.projectId, ID); text(d.teamId, /^[1-9][0-9]*$/); integer(Number(d.teamId));
    for (const value of [d.threadId, d.workspaceId, d.workspaceEpoch, d.clientInstanceId]) text(value, LABEL);
    if (scope.user_id !== Number(this.#owner.owner.relayUserId) || scope.answer_user_id !== this.#owner.owner.answerUserId
      || scope.project_id !== d.projectId || scope.workspace_id !== d.workspaceId || scope.workspace_epoch !== d.workspaceEpoch) invalid();
    this.#publicKey = createPublicKey({ key: Buffer.concat([Buffer.from("302a300506032b6570032100", "hex"), base64(ports.devicePublicKey, 32)]), format: "der", type: "spki" });
    const manifest = object(parseTeamJSON(ports.gallery.candidate.manifest_raw));
    if (!Array.isArray(manifest.states) || manifest.states.length < 1 || manifest.states.length > 32) invalid();
    this.#stateIDs = freeze(ids(manifest.states.map(v => object(v).state_id), 32));
    const required = new Set(manifest.states.flatMap(v => ids(object(v).requirement_ids)));
    this.#requirementIDs = freeze(ids(manifest.requirement_ids).filter(id => required.has(id)));
    if (!this.#requirementIDs.length || this.#requirementIDs.length !== required.size) invalid();
    this.#images = freeze(ports.gallery.sources.images.map(v => ({ image_id: v.image_id, artifact_ref: v.artifact_ref,
      sha256: v.sha256, size_bytes: v.size_bytes, mime_type: v.mime_type, width_px: v.expected_width_px, height_px: v.expected_height_px })));
    this.#galleryDigest = teamBytesDigest("team-visual-review-gallery/v1\n" + canonicalJSON(this.#images));
    this.check();
  }
  dispose(): void {
    if (this.#disposed) return; this.#disposed = true; this.#removeAbort(); this.#abort.abort(Error("team_visual_display_disposed"));
  }
  /** A native blur/hide/generation change cancels an already-started receipt.
   * The gallery and viewer remain usable. Cancellation cannot undo a report
   * that the server has already committed. An untouched viewer may resume. */
  invalidateObservation(): void { if (this.#observation) this.dispose(); }
  /** Read-only menu hint. Does not create or renew a challenge, sign, or grant
   * permission; decisionContext still checks the live native observation. */
  decisionAvailable(): boolean {
    if (this.#disposed || !this.#challenge || this.#ports.signal.aborted) return false;
    try { return this.now() < this.#challenge.expires_at_ms; } catch { return false; }
  }
  private check(): void {
    if (this.#disposed) invalid("disposed");
    try { this.#ports.signal.throwIfAborted(); this.#ports.assertCurrent(); this.#ports.gallery.assertCurrent(this.#ports.gallery.handle); }
    catch (error) { this.dispose(); throw error; }
  }
  private now(): number { return integer((this.#ports.now ?? Date.now)()); }
  private checkChallenge(): TeamVisualDisplayChallenge {
    this.check(); if (!this.#challenge) invalid("challenge_required");
    if (this.now() >= this.#challenge.expires_at_ms) invalid("expired"); return this.#challenge;
  }
  private guarded(check: () => void): TeamControlTransport {
    const transport = this.#ports.transport;
    return { teamContextCapabilities: async () => { check(); const value = await transport.teamContextCapabilities(); check(); return value; },
      teamControl: async (request, signal) => { check(); const value = await transport.teamControl(request, signal); check(); return value; } };
  }
  /** A repeated explicit call after transport failure reuses the same raw
   * request/idempotency key. It never silently creates another challenge. */
  async begin(surfaceBindingRef = this.#ports.gallery.handle): Promise<TeamVisualDisplayChallenge> {
    this.check(); if (this.#busy) invalid("busy");
    if (surfaceBindingRef !== this.#ports.gallery.handle) invalid();
    if (this.#challenge) return this.checkChallenge();
    this.#requestRaw ??= canonicalJSON({ schema: "team-visual-display-request/v1", display_run_id: this.#display.runId,
      state_ids: this.#stateIDs, surface_kind: "windows_desktop", surface_binding_ref: text(surfaceBindingRef, LABEL), idempotency_key: randomUUID() });
    if (Buffer.byteLength(this.#requestRaw) > BODY_LIMIT) invalid();
    this.#busy = true;
    try {
      const response = await typedTeamClient(this.guarded(() => this.check()))("visual_display_challenge_create", Buffer.from(this.#requestRaw),
        { runId: this.#ports.gallery.candidate.run_id, candidateId: this.#ports.gallery.candidate.candidate_id }, this.#abort.signal);
      this.check(); const reply = exact(responseData(response, 2 * CHALLENGE_LIMIT + 2048), "challenge_id,challenge_raw,challenge_digest,expires_at_ms,replayed");
      const raw = reply.challenge_raw;
      if (typeof raw !== "string" || Buffer.byteLength(raw) < 1 || Buffer.byteLength(raw) > CHALLENGE_LIMIT || typeof reply.replayed !== "boolean") invalid();
      const p = exact(parseTeamJSON(raw), "schema,challenge_id,scope_id,candidate_id,source_run_id,display_run_id,project_id,session_id,client_instance_id,workspace_id,workspace_epoch,baseline_id,revision,manifest_raw_sha256,manifest_digest,state_ids,requirement_ids,images,gallery_digest,device_binding_digest,surface_kind,surface_binding_ref,expected_decision_version,nonce,issued_at_ms,expires_at_ms");
      if (canonicalJSON(p) !== raw || teamBytesDigest(raw) !== text(reply.challenge_digest, SHA)) invalid();
      const candidate = this.#ports.gallery.candidate, d = this.#display;
      const expected = { schema: "team-visual-display-challenge/v1", candidate_id: candidate.candidate_id, source_run_id: candidate.run_id,
        display_run_id: d.runId, project_id: d.projectId, session_id: d.threadId, client_instance_id: d.clientInstanceId,
        workspace_id: d.workspaceId, workspace_epoch: d.workspaceEpoch, baseline_id: candidate.baseline_id, revision: candidate.revision,
        manifest_raw_sha256: candidate.raw_sha256, manifest_digest: candidate.digest, state_ids: this.#stateIDs, requirement_ids: this.#requirementIDs,
        images: this.#images, gallery_digest: this.#galleryDigest, surface_kind: "windows_desktop", surface_binding_ref: surfaceBindingRef };
      for (const [key, value] of Object.entries(expected)) if (canonicalJSON(p[key]) !== canonicalJSON(value)) invalid();
      if (text(p.challenge_id, ID) !== text(reply.challenge_id, ID) || p.expires_at_ms !== reply.expires_at_ms) invalid();
      text(p.scope_id, ID); text(p.device_binding_digest, SHA); integer(p.expected_decision_version, 0);
      const nonce = text(p.nonce, /^[A-Za-z0-9_-]{43}$/);
      if (Buffer.from(nonce, "base64url").length !== 32 || Buffer.from(nonce, "base64url").toString("base64url") !== nonce) invalid();
      const issued = integer(p.issued_at_ms), expires = integer(p.expires_at_ms), now = this.now();
      if (expires - issued !== 300000 || issued > now + 60000 || expires <= now) invalid("expired");
      this.#challenge = freeze({ ...reply, payload: p }) as unknown as TeamVisualDisplayChallenge;
      return this.checkChallenge();
    } finally { this.#busy = false; }
  }
  private checkObservation(record: TeamVisualDisplayRecord): void {
    const challenge = this.checkChallenge(), gallery = this.#ports.gallery;
    this.#ports.assertObservationCurrent(record);
    if (record.schema !== "team-visual-gallery-display/v1" || record.capability !== "display_only" || record.approval !== "not_approved"
      || record.status !== "display_ready" || record.firstFailure !== undefined || record.galleryHandle !== gallery.handle
      || record.candidateId !== gallery.candidate.candidate_id || record.rawSHA256 !== gallery.candidate.raw_sha256 || record.digest !== gallery.candidate.digest
      || canonicalJSON(record.scope) !== canonicalJSON(gallery.sources.scope) || record.owner.accountScope !== this.#owner.accountScope
      || record.owner.generation !== this.#owner.generation) invalid("observation_invalid");
    text(record.displayId, LABEL); integer(record.displayGeneration);
    for (const id of [record.parentWindowId, record.parentWebContentsId, record.windowId, record.webContentsId]) integer(id);
    if (!Array.isArray(record.presentedImages) || !Array.isArray(record.images) || record.presentedImages.length !== this.#images.length || record.images.length !== this.#images.length) invalid("gallery_incomplete");
    const events = new Set<string>();
    for (let i = 0; i < this.#images.length; i++) {
      const expected = this.#images[i], image = record.images[i], presented = record.presentedImages.find(v => v.imageId === expected.image_id);
      if (image.imageId !== expected.image_id || image.sha256 !== expected.sha256 || image.mimeType !== expected.mime_type
        || image.width !== expected.width_px || image.height !== expected.height_px || !presented || presented.sha256 !== expected.sha256
        || presented.width !== expected.width_px || presented.height !== expected.height_px || presented.generation !== record.displayGeneration) invalid("gallery_incomplete");
      text(presented.displayEventId, LABEL); if (events.has(presented.displayEventId)) invalid("event_duplicate"); events.add(presented.displayEventId);
      const time = Date.parse(presented.presentedAt);
      if (!Number.isSafeInteger(time) || new Date(time).toISOString() !== presented.presentedAt || time < challenge.payload.issued_at_ms
        || time >= challenge.expires_at_ms || time > this.now() + 60000) invalid("event_time_invalid");
    }
    if (new Set(record.presentedImages.map(v => v.imageId)).size !== this.#images.length || !this.#images.some(v => v.image_id === record.currentImageId)) invalid();
  }
  async record(observation: TeamVisualDisplayRecord): Promise<TeamVisualDisplayReceipt> {
    this.check(); if (this.#busy) invalid("busy");
    const record = freeze(structuredClone(observation)); this.checkObservation(record);
    if (this.#observation && canonicalJSON(this.#observation) !== canonicalJSON(record)) invalid("observation_changed");
    if (this.#receipt) return this.#receipt;
    if (this.#proof) invalid("receipt_retry_required");
    this.#observation = record; this.#busy = true;
    const check = () => this.checkObservation(record);
    try {
      const c = this.checkChallenge(), payload = { schema: "team-visual-display-event/v1", challenge_id: c.challenge_id,
        challenge_digest: c.challenge_digest, device_binding_digest: c.payload.device_binding_digest, surface_kind: "windows_desktop",
        surface_binding_ref: c.payload.surface_binding_ref, manifest_digest: c.payload.manifest_digest, gallery_digest: c.payload.gallery_digest,
        state_ids: this.#stateIDs, requirement_ids: this.#requirementIDs, presentation_id: record.displayId, display_generation: record.displayGeneration,
        images: this.#images.map(v => { const p = record.presentedImages.find(p => p.imageId === v.image_id)!;
          return { image_id: v.image_id, sha256: v.sha256, width_px: v.width_px, height_px: v.height_px, display_event_id: p.displayEventId }; }),
        displayed_at_ms: Math.max(...record.presentedImages.map(v => Date.parse(v.presentedAt))), display_receipt_id: randomUUID().replace(/-/g, "") };
      const digest = teamBytesDigest(canonicalJSON(payload)), message = Buffer.from("team-visual-display-event/v1\n" + digest);
      check(); const signature = Uint8Array.from(await this.#ports.sign(Uint8Array.from(message), check)); check();
      if (signature.byteLength !== 64 || !verify(null, message, this.#publicKey, signature)) invalid("signature_invalid");
      const raw = canonicalJSON({ schema: "team-visual-display-proof/v1", display_payload: payload,
        device_public_key: this.#ports.devicePublicKey, device_signature: Buffer.from(signature).toString("base64") });
      if (Buffer.byteLength(raw) > BODY_LIMIT) invalid();
      this.#proof = { raw, digest, receiptID: payload.display_receipt_id };
      return await this.sendReceipt();
    } finally { this.#busy = false; }
  }
  /** Explicit retry of the exact signed bytes, only while the same live display
   * observation and challenge remain admissible. No automatic polling. */
  async retryReceipt(): Promise<TeamVisualDisplayReceipt> {
    this.check(); if (this.#busy) invalid("busy"); if (!this.#proof || !this.#observation) invalid("receipt_required");
    this.checkObservation(this.#observation); this.#busy = true;
    try { return await this.sendReceipt(); } finally { this.#busy = false; }
  }
  /** Host-only original native action adapter. Current display and historical
   * candidate remain distinct. A returned receipt alone is never approval. */
  decisionContext(record: TeamVisualDisplayRecord, approve: boolean): { challenge: TeamVisualDisplayChallenge; receipt?: TeamVisualDisplayReceipt } {
    const challenge = this.checkChallenge(); this.#ports.assertObservationCurrent(record);
    if (approve) {
      this.checkObservation(record);
      if (!this.#receipt || !this.#observation) invalid("receipt_required");
      this.#ports.assertObservationCurrent(this.#observation);
    }
    return { challenge, ...(approve ? { receipt: this.#receipt } : {}) };
  }
  private async sendReceipt(): Promise<TeamVisualDisplayReceipt> {
    const proof = this.#proof!, record = this.#observation!, check = () => this.checkObservation(record);
    check(); const c = this.checkChallenge();
    const response = await typedTeamClient(this.guarded(check))("visual_display_receipt_record", Buffer.from(proof.raw), { candidateId: c.challenge_id }, this.#abort.signal);
    check(); const r = exact(responseData(response, 4096), "display_receipt_id,challenge_id,receipt_digest,manifest_digest,gallery_digest,replayed");
    if (r.display_receipt_id !== proof.receiptID || r.challenge_id !== c.challenge_id || r.receipt_digest !== proof.digest
      || r.manifest_digest !== c.payload.manifest_digest || r.gallery_digest !== c.payload.gallery_digest || typeof r.replayed !== "boolean") invalid("receipt_invalid");
    this.#receipt = freeze(r) as unknown as TeamVisualDisplayReceipt; return this.#receipt;
  }
}
