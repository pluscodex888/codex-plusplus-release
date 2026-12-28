import { randomUUID } from "node:crypto";
import { parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import type { TeamVisualDesignBrowser, TeamVisualDesignListItem, TeamVisualDisplaySession } from "./team-visual-design-browser";
import { TeamVisualMetadataGallery, isTeamVisualOriginalUnavailable, type TeamPreparedVisualGallery } from "./team-visual-design-gallery";
import type { TeamVisualDesignCandidate, TeamVisualDesignCandidateSource } from "./team-visual-design-candidate-client";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import type { TeamControlTransport } from "./team-control-protocol";

export const TEAM_VISUAL_SOURCE_METHODS = ["team.visual_source.list", "team.visual_source.prepare", "team.visual_source.metadata", "team.visual_source.read", "team.visual_source.close"] as const;
export type TeamVisualSourceMethod = typeof TEAM_VISUAL_SOURCE_METHODS[number];
export const TEAM_VISUAL_SOURCE_LIMITS = Object.freeze({ leases: 4, leaseMs: 300000, chunkBytes: 262144,
  images: 32, imageBytes: 60 * 1024 * 1024, galleryBytes: 64 * 1024 * 1024 });
export interface TeamVisualSourceParams {
  expectedRuntimeInstanceId: string; expectedAppServerInstanceId: string; threadId: string; leaseId: string;
  afterCandidateId?: string; candidateId?: string; galleryId?: string; imageId?: string; offset?: number;
}
/** Process-local session identity and lifetime fence, never serialized. The
 * deadline applies to this call only, not the retained source lease. */
export interface TeamVisualSourceGuard { identity: object; assertCurrent(): void; assertCallCurrent(): void }
export interface TeamVisualSourceImage { imageId: string; sha256: string; sizeBytes: number; mimeType: "image/png" | "image/jpeg"; widthPx: number; heightPx: number }
export type TeamVisualSourceResult =
  | { schema: "team-visual-source-list/v1"; threadId: string; leaseId: string; expiresAtMs: number; display: TeamVisualDisplaySession;
      candidates: readonly TeamVisualDesignListItem[]; nextCandidateId: string }
  | { schema: "team-visual-source-prepare/v1"; threadId: string; leaseId: string; expiresAtMs: number; galleryId: string;
      display: TeamVisualDisplaySession; source: TeamVisualDesignCandidateSource; candidate: TeamVisualDesignCandidate; images: TeamVisualSourceImage[] }
  | { schema: "team-visual-source-metadata/v1"; threadId: string; leaseId: string; expiresAtMs: number; galleryId: string;
      display: TeamVisualDisplaySession; source: TeamVisualDesignCandidateSource; candidate: TeamVisualDesignCandidate; images: TeamVisualSourceImage[] }
  | { schema: "team-visual-source-read/v1"; threadId: string; leaseId: string; galleryId: string; imageId: string;
      offset: number; nextOffset: number | null; sizeBytes: number; sha256: string; chunkSHA256: string; dataBase64: string }
  | { schema: "team-visual-source-close/v1"; threadId: string; leaseId: string; closed: true };
const UUID = /^[a-f0-9]{8}-[a-f0-9]{4}-[1-8][a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/, ID = /^[a-f0-9]{32}$/, LABEL = /^[A-Za-z0-9_.:-]{1,128}$/;
function invalid(code = "INVALID_INPUT"): never { throw Object.assign(Error(code), { code }); }
function matches(value: unknown, pattern: RegExp): boolean { return typeof value === "string" && pattern.test(value) && !/[\r\n]/.test(value); }
export function isTeamVisualSourceMethod(method: unknown): method is TeamVisualSourceMethod { return TEAM_VISUAL_SOURCE_METHODS.includes(method as TeamVisualSourceMethod); }
/** No paths, URLs, owner claims, unknown fields or getter/toJSON input. */
export function validateTeamVisualSourceParams(method: TeamVisualSourceMethod, value: unknown): TeamVisualSourceParams {
  if (!isTeamVisualSourceMethod(method) || !value || typeof value !== "object" || Array.isArray(value)) invalid();
  const descriptors = Object.getOwnPropertyDescriptors(value), extra = method.endsWith(".list") ? ["afterCandidateId"]
    : method.endsWith(".prepare") || method.endsWith(".metadata") ? ["candidateId"] : method.endsWith(".read") ? ["galleryId", "imageId", "offset"] : [];
  const keys = ["expectedRuntimeInstanceId", "expectedAppServerInstanceId", "threadId", "leaseId", ...extra].sort();
  if (Object.keys(descriptors).sort().join(",") !== keys.join(",") || Object.values(descriptors).some(d => !Object.hasOwn(d, "value"))) invalid();
  const p = Object.fromEntries(keys.map(key => [key, descriptors[key].value])) as unknown as TeamVisualSourceParams;
  if (!matches(p.expectedRuntimeInstanceId, UUID) || !matches(p.expectedAppServerInstanceId, UUID) || !matches(p.threadId, LABEL)
    || !(method.endsWith(".list") && p.leaseId === "") && !matches(p.leaseId, UUID)) invalid();
  if (method.endsWith(".list") && (p.afterCandidateId !== "" && !matches(p.afterCandidateId, ID) || p.leaseId === "" && p.afterCandidateId !== "")) invalid();
  if ((method.endsWith(".prepare") || method.endsWith(".metadata")) && !matches(p.candidateId, ID)) invalid();
  if (method.endsWith(".read") && (!matches(p.galleryId, UUID) || !matches(p.imageId, LABEL) || !Number.isSafeInteger(p.offset) || p.offset! < 0)) invalid();
  return p;
}
/** New wire methods require exact integer tokens and duplicate-key rejection;
 * ordinary desktop requests retain their existing decoder behavior. */
export function parseTeamVisualSourceFrame(raw: string): void {
  parseTeamJSON(raw, (_path, token) => { if (/^-?\d/.test(token) && (!/^(?:0|[1-9][0-9]*)$/.test(token) || !Number.isSafeInteger(Number(token)))) invalid(); });
}
interface Lease { id: string; params: TeamVisualSourceParams; guard: TeamVisualSourceGuard; abort: AbortController; expiresAtMs: number;
  browser?: TeamVisualDesignBrowser; page?: readonly TeamVisualDesignListItem[]; gallery?: TeamPreparedVisualGallery; metadata?: TeamVisualMetadataGallery; source?: TeamVisualDesignCandidateSource;
  busy: boolean; pendingGuard?: TeamVisualSourceGuard; readThrough: Map<string, number> }
export interface TeamVisualPreparedSourceCapture {
  gallery: TeamPreparedVisualGallery; display: TeamVisualDisplaySession; owner: TeamOwnerScopeSnapshot; transport: TeamControlTransport;
  expiresAtMs: number; signal: AbortSignal; assertCurrent(): void; assertOriginalsRead(): void; close(): void;
}
export interface TeamVisualMobileSourceCapture extends Omit<TeamVisualPreparedSourceCapture, "gallery"> {
  gallery: TeamVisualMetadataGallery | TeamPreparedVisualGallery;
}

/** Host-private source lease. No display observation, signing, approval, grant,
 * model tool, arbitrary file path or renderer-supplied identity is accepted. */
export class TeamVisualSourceIPC {
  private readonly leases = new Map<string, Lease>();
  private preparing?: string;
  private timer?: ReturnType<typeof setInterval>;
  private disposed = false;
  constructor(private readonly ports: { browser(threadId: string, signal: AbortSignal): Promise<TeamVisualDesignBrowser>; now?(): number }) {}
  private now(): number { return this.ports.now?.() ?? Date.now(); }
  private check(lease: Lease): void {
    lease.abort.signal.throwIfAborted(); lease.guard.assertCurrent();
    // A metadata lease outlives a failed bytes RPC. Its caller still checks that
    // RPC's deadline before and after each await; the retained review does not.
    if (!lease.metadata) lease.pendingGuard?.assertCallCurrent();
    if (this.disposed || this.leases.get(lease.id) !== lease || this.now() >= lease.expiresAtMs) invalid("STALE_SNAPSHOT");
    lease.browser?.assertCurrent();
    if (lease.metadata) lease.metadata.assertCurrent(lease.metadata.handle);
    else lease.gallery?.assertCurrent(lease.gallery.handle);
  }
  private remove(lease: Lease): void {
    this.leases.delete(lease.id); lease.abort.abort(Error("team_visual_source_closed")); lease.gallery?.dispose(); lease.metadata?.dispose();
    if (!this.leases.size && this.timer) { clearInterval(this.timer); this.timer = undefined; }
  }
  private sweep(): void { for (const lease of this.leases.values()) { try { this.check(lease); } catch { this.remove(lease); } } }
  dispose(): void { this.disposed = true; for (const lease of this.leases.values()) this.remove(lease); }
  /** Private main-process capability. Only the fixed mobile reporter receives
   * it; it is never serialized or exposed to a renderer/model/signing API. */
  capturePrepared(params: { expectedRuntimeInstanceId: string; expectedAppServerInstanceId: string; threadId: string; leaseId: string; galleryId: string },
    guard: TeamVisualSourceGuard): TeamVisualPreparedSourceCapture {
    const p = validateTeamVisualSourceParams("team.visual_source.read", { ...params, imageId: "capture", offset: 0 });
    guard.assertCurrent(); guard.assertCallCurrent(); this.sweep();
    const lease = this.leases.get(p.leaseId);
    if (!lease || lease.busy || lease.guard.identity !== guard.identity || lease.params.threadId !== p.threadId
      || lease.params.expectedRuntimeInstanceId !== p.expectedRuntimeInstanceId || lease.params.expectedAppServerInstanceId !== p.expectedAppServerInstanceId
      || lease.metadata || !lease.gallery || lease.gallery.handle !== p.galleryId || !lease.browser) invalid("STALE_SNAPSHOT");
    const check = () => { guard.assertCurrent(); this.check(lease); };
    check(); const gallery = lease.gallery, context = lease.browser.mobileDisplayContext();
    return { gallery, display: lease.browser.display, ...context, expiresAtMs: lease.expiresAtMs, signal: lease.abort.signal, assertCurrent: check,
      assertOriginalsRead: () => { check(); if (gallery.sources.images.some(i => lease.readThrough.get(i.image_id) !== i.size_bytes)) invalid("STALE_SNAPSHOT"); },
      close: () => { this.remove(lease); } };
  }
  /** Explicit mobile union. The metadata capability never satisfies the legacy
   * prepared-only capture, even after its internally mapped originals freeze. */
  captureMobileSource(params: { expectedRuntimeInstanceId: string; expectedAppServerInstanceId: string; threadId: string; leaseId: string; galleryId: string },
    guard: TeamVisualSourceGuard): TeamVisualMobileSourceCapture {
    const p = validateTeamVisualSourceParams("team.visual_source.read", { ...params, imageId: "capture", offset: 0 });
    guard.assertCurrent(); guard.assertCallCurrent(); this.sweep();
    const lease = this.leases.get(p.leaseId);
    if (!lease || lease.busy || lease.guard.identity !== guard.identity || lease.params.threadId !== p.threadId
      || lease.params.expectedRuntimeInstanceId !== p.expectedRuntimeInstanceId || lease.params.expectedAppServerInstanceId !== p.expectedAppServerInstanceId
      || !lease.browser) invalid("STALE_SNAPSHOT");
    if (!lease.metadata) return this.capturePrepared(params, guard);
    const gallery = lease.metadata;
    if (!TeamVisualMetadataGallery.is(gallery) || gallery.handle !== p.galleryId) invalid("STALE_SNAPSHOT");
    const check = () => { guard.assertCurrent(); this.check(lease); };
    check(); const context = lease.browser.mobileDisplayContext();
    return { gallery, display: lease.browser.display, ...context, expiresAtMs: lease.expiresAtMs, signal: lease.abort.signal, assertCurrent: check,
      assertOriginalsRead: () => { check(); gallery.assertOriginalsCurrent();
        if (!lease.gallery || gallery.sources.images.some(i => lease.readThrough.get(i.image_id) !== i.size_bytes)) invalid("STALE_SNAPSHOT"); },
      close: () => this.remove(lease) };
  }
  async call(method: TeamVisualSourceMethod, value: unknown, guard: TeamVisualSourceGuard): Promise<TeamVisualSourceResult> {
    const p = validateTeamVisualSourceParams(method, value); guard.assertCallCurrent(); guard.assertCurrent(); this.sweep();
    if (this.disposed) invalid("BRIDGE_DISPOSED");
    let lease = this.leases.get(p.leaseId);
    if (!p.leaseId && method === "team.visual_source.list") {
      if (this.leases.size >= TEAM_VISUAL_SOURCE_LIMITS.leases) invalid("CAPABILITY_UNAVAILABLE");
      lease = { id: randomUUID(), params: p, guard, abort: new AbortController(), expiresAtMs: this.now() + TEAM_VISUAL_SOURCE_LIMITS.leaseMs, busy: false, readThrough: new Map() };
      this.leases.set(lease.id, lease);
      this.timer ??= setInterval(() => this.sweep(), 100); this.timer.unref();
    }
    if (!lease || lease.guard.identity !== guard.identity || p.threadId !== lease.params.threadId
      || p.expectedRuntimeInstanceId !== lease.params.expectedRuntimeInstanceId || p.expectedAppServerInstanceId !== lease.params.expectedAppServerInstanceId) invalid("STALE_SNAPSHOT");
    const current = lease;
    const check = () => { guard.assertCallCurrent(); guard.assertCurrent(); this.check(current); };
    // Closing the same private lease must interrupt an in-flight prepare/read;
    // it must never wait for a busy operation or its absolute expiry.
    if (method === "team.visual_source.close") { this.remove(current); return { schema: "team-visual-source-close/v1", threadId: p.threadId, leaseId: current.id, closed: true }; }
    if (current.busy) invalid("CAPABILITY_UNAVAILABLE");
    current.busy = true; current.pendingGuard = guard;
    let readingOriginals = false;
    try {
      check();
      if (!current.browser) { current.browser = await this.ports.browser(p.threadId, current.abort.signal); check(); }
      const browser = current.browser;
      if (browser.display.threadId !== p.threadId) invalid("THREAD_NOT_FOUND");
      if (method === "team.visual_source.list") {
        if (current.gallery || current.metadata) invalid("STALE_SNAPSHOT");
        const page = await browser.readPage(p.afterCandidateId); check(); current.page = page.candidates;
        return { schema: "team-visual-source-list/v1", threadId: p.threadId, leaseId: current.id, expiresAtMs: current.expiresAtMs,
          display: browser.display, ...page };
      }
      if (method === "team.visual_source.prepare" || method === "team.visual_source.metadata") {
        if (current.gallery || current.metadata || method === "team.visual_source.prepare" && (this.preparing || [...this.leases.values()].some(l => l.gallery))) invalid("CAPABILITY_UNAVAILABLE");
        const selected = current.page?.find(item => item.candidateId === p.candidateId); if (!selected) invalid("STALE_SNAPSHOT");
        if (method === "team.visual_source.metadata") { current.metadata = await browser.metadata(p.candidateId!); check(); }
        else {
          this.preparing = current.id;
          try { current.gallery = await browser.prepare(p.candidateId!); check(); }
          finally { if (this.preparing === current.id) this.preparing = undefined; }
        }
        current.source = selected.source;
        const gallery = (current.metadata ?? current.gallery)!, images: TeamVisualSourceImage[] = gallery.sources.images.map(i => ({ imageId: i.image_id, sha256: i.sha256,
          sizeBytes: i.size_bytes, mimeType: i.mime_type, widthPx: i.expected_width_px, heightPx: i.expected_height_px }));
        if (images.length > TEAM_VISUAL_SOURCE_LIMITS.images || images.some(i => i.sizeBytes > TEAM_VISUAL_SOURCE_LIMITS.imageBytes)
          || images.reduce((n, i) => n + i.sizeBytes, 0) > TEAM_VISUAL_SOURCE_LIMITS.galleryBytes) invalid();
        return { schema: method === "team.visual_source.metadata" ? "team-visual-source-metadata/v1" : "team-visual-source-prepare/v1", threadId: p.threadId, leaseId: current.id, expiresAtMs: current.expiresAtMs,
          galleryId: gallery.handle, display: browser.display, source: selected.source, candidate: gallery.candidate, images };
      }
      const mobileSource = current.metadata ?? current.gallery;
      if (!mobileSource || mobileSource.handle !== p.galleryId) invalid("STALE_SNAPSHOT");
      // Validate all selectors before touching an original. The wire gallery ID
      // belongs to metadata for its entire lifetime, never the prepared handle.
      const selectedImage = mobileSource.sources.images.find(i => i.image_id === p.imageId);
      if (!selectedImage || p.offset! >= selectedImage.size_bytes) invalid();
      if (current.metadata && !current.gallery) {
        if (this.preparing || [...this.leases.values()].some(l => l.gallery)) invalid("CAPABILITY_UNAVAILABLE");
        this.preparing = current.id; readingOriginals = true;
        try { current.gallery = await current.metadata.prepareOriginals(); check(); }
        finally { if (this.preparing === current.id) this.preparing = undefined; }
      }
      const gallery = current.gallery!; readingOriginals = true;
      const image = gallery.readImageChunk(gallery.handle, p.imageId!, p.offset!, TEAM_VISUAL_SOURCE_LIMITS.chunkBytes);
      try { check();
        // Bounded one-counter-per-image coverage, not a caller-supplied ACK.
        // Repeated/random offsets cannot create gaps or unbounded interval sets.
        if (p.offset === (current.readThrough.get(p.imageId!) ?? 0)) current.readThrough.set(p.imageId!, p.offset! + image.bytes.length);
        return { schema: "team-visual-source-read/v1", threadId: p.threadId, leaseId: current.id, galleryId: mobileSource.handle, imageId: p.imageId!,
        offset: p.offset!, nextOffset: p.offset! + image.bytes.length === image.sizeBytes ? null : p.offset! + image.bytes.length,
        sizeBytes: image.sizeBytes, sha256: image.sha256, chunkSHA256: teamBytesDigest(image.bytes), dataBase64: image.bytes.toString("base64") }; }
      finally { image.bytes.fill(0); }
    } catch (error) {
      if (current.metadata && readingOriginals) {
        current.metadata.invalidateOriginals(error); current.gallery?.dispose(); current.gallery = undefined; current.readThrough.clear();
        try { this.check(current); } catch { this.remove(current); throw error; }
        if (isTeamVisualOriginalUnavailable(error)) invalid("VISUAL_ORIGINALS_UNAVAILABLE");
      } else this.remove(current);
      throw error;
    }
    finally { current.busy = false; current.pendingGuard = undefined; }
  }
}
