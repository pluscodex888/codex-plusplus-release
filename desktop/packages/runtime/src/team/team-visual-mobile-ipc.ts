import type { TeamVisualSourceImage } from "./team-visual-source-ipc";

export const TEAM_VISUAL_MOBILE_METHODS = ["team.visual_mobile.open", "team.visual_mobile.displayed", "team.visual_mobile.close"] as const;
export type TeamVisualMobileMethod = typeof TEAM_VISUAL_MOBILE_METHODS[number];
export interface TeamVisualMobileScope {
  expectedRuntimeInstanceId: string; expectedAppServerInstanceId: string; threadId: string; leaseId: string; galleryId: string;
}
export interface TeamVisualMobileOpenParams extends TeamVisualMobileScope { commandId: string; reviewSessionId: string; presentationId: string }
export interface TeamVisualMobileImageObservation { imageId: string; displayEventId: string; decodedWidth: number; decodedHeight: number; displayedAtMs: number }
export interface TeamVisualMobileDisplayedParams extends TeamVisualMobileScope { commandId: string; reviewSessionId: string; displayGeneration: number; images: TeamVisualMobileImageObservation[] }
export interface TeamVisualMobileCloseParams extends TeamVisualMobileScope { reviewSessionId: string }
export type TeamVisualMobileParams = TeamVisualMobileOpenParams | TeamVisualMobileDisplayedParams | TeamVisualMobileCloseParams;
export interface TeamVisualMobileOpenResult {
  schema: "team-visual-review-open/v1"; reviewSessionId: string; presentationId: string; displayGeneration: number;
  challengeId: string; candidateId: string; sourceRunId: string; manifestDigest: string; galleryDigest: string;
  expiresAtMs: number; images: TeamVisualSourceImage[]; approval: "not_approved";
}
export interface TeamVisualMobileReceiptResult {
  schema: "team-visual-review-receipt/v1"; reviewSessionId: string; displayReceiptId: string;
  challengeId: string; receiptDigest: string; manifestDigest: string; galleryDigest: string; approval: "not_approved";
}
export interface TeamVisualMobileCloseResult { schema: "team-visual-review-close/v1"; reviewSessionId: string; closed: true }
export type TeamVisualMobileResult = TeamVisualMobileOpenResult | TeamVisualMobileReceiptResult | TeamVisualMobileCloseResult;
import { canonicalJSON } from "./team-context-protocol";
import { TeamVisualSourceIPC, type TeamVisualMobileSourceCapture, type TeamVisualSourceGuard } from "./team-visual-source-ipc";
import { TeamVisualMobileDisplayClient, type TeamVisualMobileDisplayRecord } from "./team-visual-mobile-display-client";
import { TeamVisualMetadataGallery, isTeamVisualOriginalUnavailable } from "./team-visual-design-gallery";
import type { TeamVisualMobileDisplayChallenge, TeamVisualDisplayReceipt } from "./team-visual-mobile-display-client";
export interface TeamVisualMobileDecisionCapture {
  gallery: TeamVisualMobileSourceCapture["gallery"]; challenge: TeamVisualMobileDisplayChallenge; receipt?: TeamVisualDisplayReceipt;
  displayedAtMs?: number; expiresAtMs: number; presentationId: string; displayGeneration: number; assertCurrent(): void;
}

const UUID = /^[a-f0-9]{8}-[a-f0-9]{4}-[1-8][a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/, LABEL = /^[A-Za-z0-9_.:-]{1,128}$/;
function invalid(code = "INVALID_INPUT"): never { throw Object.assign(Error(code), { code }); }
function object(value: unknown, keys: readonly string[]): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value)) invalid();
  const ds = Object.getOwnPropertyDescriptors(value);
  if (Object.keys(ds).sort().join(",") !== [...keys].sort().join(",") || Object.values(ds).some(d => !Object.hasOwn(d, "value"))) invalid();
  return Object.fromEntries(keys.map(k => [k, ds[k].value]));
}
function text(value: unknown, pattern: RegExp): void { if (typeof value !== "string" || !pattern.test(value) || /[\r\n]/.test(value)) invalid(); }
function positive(value: unknown): void { if (typeof value !== "number" || !Number.isSafeInteger(value) || value < 1) invalid(); }
export function isTeamVisualMobileMethod(method: unknown): method is TeamVisualMobileMethod { return TEAM_VISUAL_MOBILE_METHODS.includes(method as TeamVisualMobileMethod); }
export function validateTeamVisualMobileParams(method: TeamVisualMobileMethod, value: unknown): TeamVisualMobileParams {
  if (!isTeamVisualMobileMethod(method)) invalid();
  const common = ["expectedRuntimeInstanceId", "expectedAppServerInstanceId", "threadId", "leaseId", "galleryId", "reviewSessionId"];
  const p = object(value, [...common, ...(method.endsWith(".open") ? ["commandId", "presentationId"] : method.endsWith(".displayed") ? ["commandId", "displayGeneration", "images"] : [])]);
  for (const k of common) text(p[k], k === "threadId" ? LABEL : UUID);
  if (method !== "team.visual_mobile.close") text(p.commandId, UUID);
  if (method === "team.visual_mobile.open") text(p.presentationId, UUID);
  if (method === "team.visual_mobile.displayed") {
    positive(p.displayGeneration);
    if (!Array.isArray(p.images) || p.images.length < 1 || p.images.length > 32) invalid();
    p.images = p.images.map(value => {
      const image = object(value, ["imageId", "displayEventId", "decodedWidth", "decodedHeight", "displayedAtMs"]);
      text(image.imageId, LABEL); text(image.displayEventId, LABEL);
      positive(image.decodedWidth); positive(image.decodedHeight); positive(image.displayedAtMs);
      if (Number(image.decodedWidth) > 16384 || Number(image.decodedHeight) > 16384 || Number(image.decodedWidth) * Number(image.decodedHeight) > 16 * 1024 * 1024) invalid();
      return image as unknown as TeamVisualMobileImageObservation;
    });
    const images = p.images as TeamVisualMobileImageObservation[];
    if (new Set(images.map(i => i.imageId)).size !== images.length || new Set(images.map(i => i.displayEventId)).size !== images.length) invalid();
  }
  return p as unknown as TeamVisualMobileParams;
}
function sourceScope(p: TeamVisualMobileScope): TeamVisualMobileScope {
  return { expectedRuntimeInstanceId: p.expectedRuntimeInstanceId, expectedAppServerInstanceId: p.expectedAppServerInstanceId,
    threadId: p.threadId, leaseId: p.leaseId, galleryId: p.galleryId };
}
interface Review {
  original: TeamVisualMobileOpenParams; identity: object; capture: TeamVisualMobileSourceCapture; client: TeamVisualMobileDisplayClient;
  open?: TeamVisualMobileOpenResult; receipt?: TeamVisualMobileReceiptResult; displayedRaw?: string; observation?: TeamVisualMobileDisplayRecord;
  recordStarted: boolean; busy: boolean; pending?: TeamVisualSourceGuard; removeAbort(): void;
}
/** Same private desktop session + source lease. No generic sign/NA raw or native
 * window record is accepted. The trusted mobile Host supplies authenticated RN
 * observations only after its own route-fenced original AOTF publication. */
export class TeamVisualMobileIPC {
  private readonly reviews = new Map<string, Review>();
  private timer?: ReturnType<typeof setInterval>;
  private disposed = false;
  constructor(private readonly ports: {
    source: Pick<TeamVisualSourceIPC, "captureMobileSource">;
    identity(capture: TeamVisualMobileSourceCapture): { devicePublicKey: string; sign(message: Uint8Array, check: () => void): Promise<Uint8Array> };
    now?(): number;
  }) {}
  private now(): number { const n = this.ports.now?.() ?? Date.now(); positive(n); return n; }
  private check(review: Review): void {
    if (this.disposed || this.reviews.get(review.original.reviewSessionId) !== review || this.now() >= (review.open?.expiresAtMs ?? review.capture.expiresAtMs)) invalid("STALE_SNAPSHOT");
    review.capture.assertCurrent(); review.pending?.assertCurrent(); review.pending?.assertCallCurrent();
  }
  private remove(review: Review): void {
    this.reviews.delete(review.original.reviewSessionId); review.removeAbort(); review.client.dispose(); review.capture.close();
    if (!this.reviews.size && this.timer) { clearInterval(this.timer); this.timer = undefined; }
  }
  dispose(): void { this.disposed = true; for (const review of this.reviews.values()) this.remove(review); }
  /** Not a wire method: only the sibling dedicated decision consumer receives
   * this original review capability; it cannot replace gallery or observation. */
  captureDecision(params: { expectedRuntimeInstanceId: string; expectedAppServerInstanceId: string; threadId: string; reviewSessionId: string },
    guard: TeamVisualSourceGuard, approve: boolean): TeamVisualMobileDecisionCapture {
    guard.assertCurrent(); guard.assertCallCurrent(); this.sweep();
    const review = this.reviews.get(params.reviewSessionId);
    if (!review || !review.open || review.busy || review.identity !== guard.identity
      || review.original.threadId !== params.threadId || review.original.expectedRuntimeInstanceId !== params.expectedRuntimeInstanceId
      || review.original.expectedAppServerInstanceId !== params.expectedAppServerInstanceId) invalid("STALE_SNAPSHOT");
    const check = () => {
      guard.assertCurrent(); this.check(review);
      try { review.client.decisionContext(approve); }
      catch (error) {
        if (approve && TeamVisualMetadataGallery.is(review.capture.gallery) && isTeamVisualOriginalUnavailable(error)) {
          // Only a classified byte failure with retained authority can preserve
          // an earlier reject nonce. Unknown/authority failures keep their error.
          guard.assertCurrent(); guard.assertCallCurrent(); this.check(review);
          invalid("VISUAL_ORIGINALS_UNAVAILABLE");
        }
        throw error;
      }
    };
    check(); const snapshot = review.client.decisionContext(approve);
    return { gallery: review.capture.gallery, ...snapshot, expiresAtMs: review.open.expiresAtMs,
      presentationId: review.original.presentationId, displayGeneration: 1, assertCurrent: check };
  }
  private sweep(): void { for (const review of this.reviews.values()) { try { this.check(review); } catch { this.remove(review); } } }
  async call(method: TeamVisualMobileMethod, value: unknown, guard: TeamVisualSourceGuard): Promise<TeamVisualMobileResult> {
    const p = validateTeamVisualMobileParams(method, value); guard.assertCurrent(); guard.assertCallCurrent(); this.sweep();
    if (this.disposed) invalid("BRIDGE_DISPOSED");
    let review = this.reviews.get(p.reviewSessionId);
    if (method === "team.visual_mobile.open" && !review) {
      if (this.reviews.size >= 1) invalid("CAPABILITY_UNAVAILABLE");
      const open = p as TeamVisualMobileOpenParams, capture = this.ports.source.captureMobileSource(sourceScope(p), guard);
      try {
        const identity = this.ports.identity(capture);
        const client = new TeamVisualMobileDisplayClient({ ...capture, ...identity, reviewSessionId: open.reviewSessionId,
          presentationId: open.presentationId, commandId: open.commandId, now: () => this.now(), assertCurrent: () => { capture.assertCurrent(); guard.assertCurrent(); if (review) this.check(review); },
          assertObservationCurrent: observation => { this.check(review!); if (!review!.observation || canonicalJSON(review!.observation) !== canonicalJSON(observation)) invalid("STALE_SNAPSHOT"); } });
        review = { original: open, identity: guard.identity, capture, client, recordStarted: false, busy: false, removeAbort: () => {} };
        this.reviews.set(open.reviewSessionId, review);
        const current = review, onAbort = () => this.remove(current);
        capture.signal.addEventListener("abort", onAbort, { once: true }); current.removeAbort = () => capture.signal.removeEventListener("abort", onAbort);
        this.timer ??= setInterval(() => this.sweep(), 100); this.timer.unref();
      } catch (error) { capture.close(); throw error; }
    }
    if (!review || review.identity !== guard.identity || canonicalJSON(sourceScope(p)) !== canonicalJSON(sourceScope(review.original))) invalid("STALE_SNAPSHOT");
    const current = review;
    if (method === "team.visual_mobile.close") { this.remove(current); return { schema: "team-visual-review-close/v1", reviewSessionId: p.reviewSessionId, closed: true }; }
    if (current.busy) invalid("CAPABILITY_UNAVAILABLE");
    current.busy = true; current.pending = guard;
    try {
      this.check(current);
      if (method === "team.visual_mobile.open") {
        if (canonicalJSON(p) !== canonicalJSON(current.original)) invalid("STALE_SNAPSHOT");
        const c = await current.client.begin(); this.check(current);
        current.open ??= { schema: "team-visual-review-open/v1", reviewSessionId: current.original.reviewSessionId, presentationId: current.original.presentationId,
          displayGeneration: 1, challengeId: c.challenge_id, candidateId: c.payload.candidate_id, sourceRunId: c.payload.source_run_id,
          manifestDigest: c.payload.manifest_digest, galleryDigest: c.payload.gallery_digest, expiresAtMs: Math.min(c.expires_at_ms, current.capture.expiresAtMs),
          images: c.payload.images.map(i => ({ imageId: i.image_id, sha256: i.sha256, sizeBytes: i.size_bytes, mimeType: i.mime_type as "image/png" | "image/jpeg", widthPx: i.width_px, heightPx: i.height_px })), approval: "not_approved" };
        return structuredClone(current.open);
      }
      if (!current.open) invalid("STALE_SNAPSHOT");
      const event = p as TeamVisualMobileDisplayedParams, raw = canonicalJSON(event);
      if (current.displayedRaw && current.displayedRaw !== raw) invalid("STALE_SNAPSHOT");
      current.capture.assertOriginalsRead();
      current.displayedRaw ??= raw;
      current.observation ??= { reviewSessionId: event.reviewSessionId, presentationId: current.original.presentationId, displayGeneration: event.displayGeneration, images: structuredClone(event.images) };
      if (current.receipt) return structuredClone(current.receipt);
      const retry = current.recordStarted; current.recordStarted = true;
      const receipt = await (retry ? current.client.retryReceipt() : current.client.record(current.observation)); this.check(current);
      current.receipt = { schema: "team-visual-review-receipt/v1", reviewSessionId: event.reviewSessionId, displayReceiptId: receipt.display_receipt_id,
        challengeId: receipt.challenge_id, receiptDigest: receipt.receipt_digest, manifestDigest: receipt.manifest_digest, galleryDigest: receipt.gallery_digest, approval: "not_approved" };
      return structuredClone(current.receipt);
    } finally { current.busy = false; current.pending = undefined; }
  }
}
