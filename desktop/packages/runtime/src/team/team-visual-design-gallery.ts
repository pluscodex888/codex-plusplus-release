import { openSync, closeSync, readSync, fstatSync, lstatSync, statSync, realpathSync, type BigIntStats } from "node:fs";
import { join, relative, isAbsolute } from "node:path";
import { randomUUID } from "node:crypto";
import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { resolvePhysicalWorkspace, type PhysicalWorkspace } from "./team-workspace-lock";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import { TeamNativeImageTools, teamImageToolPath } from "./team-native-image-tools";
import type { OwnedTeamToolResult } from "./team-owned-tool-dispatcher";
import { validateTeamVisualDesignCandidate, type TeamVisualDesignCandidate, type TeamVisualDesignCandidateSource } from "./team-visual-design-candidate-client";
import { validateTeamVisualDesignSources, type TeamVisualDesignSources, type TeamVisualDesignImageSource } from "./team-visual-design-sources-client";

export const TEAM_VISUAL_GALLERY_LIMITS = Object.freeze({ images: 32, bytes: 64 * 1024 * 1024, side: 16384, pixels: 16 * 1024 * 1024 });
export interface TeamVisualGalleryPorts {
  ownerScope(): Promise<TeamOwnerScopeSnapshot>;
  assertOwnerScope(scope: TeamOwnerScopeSnapshot): void;
  /** Checks the currently held host binding, including workspace epoch. */
  assertContext(source: TeamVisualDesignCandidateSource, physical: PhysicalWorkspace): void;
  inspect(image: TeamVisualDesignImageSource, signal: AbortSignal, check: () => void): Promise<OwnedTeamToolResult>;
}
/** Real existing fixed Worker decoder. Its scaled preview is deliberately not
 * used. The gallery keeps original file bytes matching the decoded source SHA. */
export function nativeTeamVisualGalleryInspector(worker: string, physical: PhysicalWorkspace, proofDirectory: string): TeamVisualGalleryPorts["inspect"] {
  const native = new TeamNativeImageTools(worker, Object.freeze({ ...physical }), proofDirectory);
  return (image, signal, check) => native.execute("inspect_image", { path: image.path, expected_sha256: image.sha256 },
    teamBytesDigest(randomUUID()), [], signal, check, () => {});
}

interface PinnedImage { image: TeamVisualDesignImageSource; bytes: Buffer; assertUnchanged(): void; close(): void }
class OriginalUnavailable extends Error {}
export function isTeamVisualOriginalUnavailable(error: unknown): boolean { return error instanceof OriginalUnavailable; }
function failure(code: string, originalUnavailable = false): never {
  throw originalUnavailable ? new OriginalUnavailable("team_visual_gallery_" + code) : new Error("team_visual_gallery_" + code);
}
function knownInspectionFailure(result: OwnedTeamToolResult): boolean {
  if (result.success !== false || result.operationFacts !== undefined || result.contentItems.length !== 1) return false;
  const item = result.contentItems[0];
  if (!item || typeof item !== "object" || Array.isArray(item) || !("type" in item) || item.type !== "inputText"
    || !("text" in item) || typeof item.text !== "string") return false;
  try {
    const failure = parseTeamJSON(item.text) as Record<string, unknown>;
    return Object.keys(failure).sort().join(",") === "error_code,may_have_written,state" && failure.state === "failed" && failure.may_have_written === false
      && ["team_image_bytes_limit", "team_image_format_unsupported", "team_image_pixel_limit", "team_image_decode_failed",
        "team_image_animation_unsupported", "team_image_source_changed", "team_image_preview_limit"].includes(String(failure.error_code));
  } catch { return false; }
}

type VisualGalleryInput = { source: TeamVisualDesignCandidateSource; candidate: TeamVisualDesignCandidate;
  sources: TeamVisualDesignSources; physical: PhysicalWorkspace; signal: AbortSignal; ports: TeamVisualGalleryPorts };

/** Trusted candidate/source metadata, not verified original bytes. The private
 * fields are the capability brand; neither a plain object nor a forged prototype
 * can become a mobile review source. Original failures do not revoke metadata. */
export class TeamVisualMetadataGallery {
  readonly handle = randomUUID();
  readonly candidate: TeamVisualDesignCandidate;
  readonly sources: TeamVisualDesignSources;
  readonly #input: VisualGalleryInput;
  readonly #check: () => void;
  readonly #removeAbort: () => void;
  #disposed = false;
  #prepared?: TeamPreparedVisualGallery;
  #pending?: Promise<TeamPreparedVisualGallery>;
  #originalFailed = false;
  #originalFailure: unknown;
  private constructor(input: VisualGalleryInput, check: () => void) {
    this.#input = input; this.candidate = input.candidate; this.sources = input.sources; this.#check = check;
    const abort = () => this.dispose(); this.#removeAbort = () => input.signal.removeEventListener("abort", abort);
    input.signal.addEventListener("abort", abort, { once: true }); if (input.signal.aborted) abort();
    Object.freeze(this);
  }
  static is(value: unknown): value is TeamVisualMetadataGallery {
    return !!value && typeof value === "object" && #input in value;
  }
  static async create(input: VisualGalleryInput): Promise<TeamVisualMetadataGallery> {
    const source = Object.freeze({ ...input.source }), physical = Object.freeze({ ...input.physical });
    const candidateSnapshot = parseTeamJSON(canonicalJSON(input.candidate)), projection = parseTeamJSON(canonicalJSON(input.sources));
    const { ports, signal } = input; signal.throwIfAborted(); const owner = await ports.ownerScope();
    const check = () => {
      signal.throwIfAborted(); ports.assertOwnerScope(owner); ports.assertContext(source, physical);
      const actual = resolvePhysicalWorkspace(physical.canonicalRoot);
      if (actual.canonicalRoot !== physical.canonicalRoot || actual.physicalId !== physical.physicalId) failure("root_changed");
    };
    check(); const candidate = validateTeamVisualDesignCandidate(candidateSnapshot, source, owner);
    const sources = validateTeamVisualDesignSources(projection, candidate);
    let bytes = 0;
    for (const image of sources.images) {
      bytes += image.size_bytes;
      if (bytes > TEAM_VISUAL_GALLERY_LIMITS.bytes || image.expected_width_px * image.expected_height_px > TEAM_VISUAL_GALLERY_LIMITS.pixels) failure("budget_exceeded");
    }
    return new TeamVisualMetadataGallery({ source, physical, candidate, sources, ports, signal }, check);
  }
  assertCurrent(handle: string): void {
    if (this.#disposed || handle !== this.handle) failure("metadata_stale");
    try { this.#check(); } catch (error) { this.dispose(); throw error; }
  }
  /** One whole-gallery freeze, using the exact retained metadata. No network
   * reread, replacement source, repeated hash/decoder or byte retry after failure. */
  async prepareOriginals(): Promise<TeamPreparedVisualGallery> {
    this.assertCurrent(this.handle);
    if (this.#originalFailed) throw this.#originalFailure;
    if (this.#prepared) { this.assertOriginalsCurrent(); return this.#prepared; }
    this.#pending ??= (async () => {
      try {
        const gallery = await TeamPreparedVisualGallery.prepare(this.#input);
        this.#prepared = gallery; this.assertCurrent(this.handle); gallery.assertCurrent(gallery.handle); return gallery;
      } catch (error) { this.invalidateOriginals(error); throw error; }
    })();
    return this.#pending;
  }
  assertOriginalsCurrent(): void {
    this.assertCurrent(this.handle);
    if (this.#originalFailed) throw this.#originalFailure;
    if (!this.#prepared) failure("originals_unprepared");
    try { this.#prepared.assertCurrent(this.#prepared.handle); }
    catch (error) { this.invalidateOriginals(error); throw error; }
  }
  invalidateOriginals(error: unknown): void {
    if (!this.#originalFailed) { this.#originalFailed = true; this.#originalFailure = error; }
    this.#prepared?.dispose();
    // Only classified local-original failures keep metadata. Unknown decoder,
    // path/authority and cancellation errors cannot retain a reject capability.
    if (!(error instanceof OriginalUnavailable)) this.dispose();
    else { try { this.#check(); } catch { this.dispose(); } }
  }
  dispose(): void { if (this.#disposed) return; this.#disposed = true; this.#removeAbort(); this.#prepared?.dispose(); }
}

/** Host-private prepared originals. This is neither a display receipt nor user
 * approval. A renderer cannot supply an arbitrary path or substitute bytes. */
export class TeamPreparedVisualGallery {
  readonly #images: readonly PinnedImage[];
  readonly #checkAuthority: () => void;
  #firstFailure: unknown;
  #failed = false;
  #disposed = false;
  readonly #removeAbort: () => void;
  readonly handle: string;
  readonly candidate: TeamVisualDesignCandidate;
  readonly sources: TeamVisualDesignSources;
  static is(value: unknown): value is TeamPreparedVisualGallery {
    return !!value && typeof value === "object" && #images in value;
  }
  private constructor(candidate: TeamVisualDesignCandidate, sources: TeamVisualDesignSources, images: PinnedImage[], check: () => void, signal: AbortSignal) {
    this.candidate = candidate; this.sources = sources; this.#images = images; this.#checkAuthority = check; this.handle = randomUUID();
    const abort = () => { if (this.#failed || this.#disposed) return; this.#failed = true; this.#firstFailure = signal.reason ?? new Error("team_visual_gallery_canceled"); this.dispose(); };
    this.#removeAbort = () => signal.removeEventListener("abort", abort);
    signal.addEventListener("abort", abort, { once: true }); if (signal.aborted) abort();
    Object.freeze(this);
  }
  static async prepare(input: { source: TeamVisualDesignCandidateSource; candidate: TeamVisualDesignCandidate;
    sources: TeamVisualDesignSources; physical: PhysicalWorkspace; signal: AbortSignal; ports: TeamVisualGalleryPorts }): Promise<TeamPreparedVisualGallery> {
    // Every external value is snapshotted before owner discovery can yield.
    const source = Object.freeze({ ...input.source }), physical = Object.freeze({ ...input.physical }), candidate = Object.freeze({ ...input.candidate });
    const projection = parseTeamJSON(canonicalJSON(input.sources));
    const { ports, signal } = input;
    signal.throwIfAborted(); const owner = await ports.ownerScope();
    const check = () => {
      signal.throwIfAborted(); ports.assertOwnerScope(owner); ports.assertContext(source, physical);
      const actual = resolvePhysicalWorkspace(physical.canonicalRoot);
      if (actual.canonicalRoot !== physical.canonicalRoot || actual.physicalId !== physical.physicalId) failure("root_changed");
    };
    check(); validateTeamVisualDesignCandidate(candidate, source, owner);
    const sources = validateTeamVisualDesignSources(projection, candidate);
    let size = 0;
    for (const image of sources.images) {
      size += image.size_bytes;
      if (size > TEAM_VISUAL_GALLERY_LIMITS.bytes || image.expected_width_px * image.expected_height_px > TEAM_VISUAL_GALLERY_LIMITS.pixels) failure("budget_exceeded");
    }
    const images: PinnedImage[] = [];
    try {
      for (const image of sources.images) {
        check(); const pinned = readOriginal(physical, image, check); images.push(pinned);
        const result = await ports.inspect(image, signal, () => { check(); for (const row of images) row.assertUnchanged(); });
        check(); for (const row of images) row.assertUnchanged();
        const facts = result.operationFacts as any, decoded = facts?.source;
        if (knownInspectionFailure(result)) failure("inspection_mismatch", true);
        if (result.success !== true || facts?.schema !== "team-image-operation/v1" || facts?.operation !== "inspect_image" || facts.output !== undefined
          || decoded?.path !== image.path || decoded?.sha256 !== teamBytesDigest(pinned.bytes) || decoded?.sha256 !== image.sha256
          || decoded?.size_bytes !== pinned.bytes.length) failure("inspection_mismatch");
        if (decoded?.mime_type !== image.mime_type || decoded?.width !== image.expected_width_px || decoded?.height !== image.expected_height_px) failure("inspection_mismatch", true);
      }
      check(); for (const row of images) row.assertUnchanged();
      return new TeamPreparedVisualGallery(candidate, sources, images, check, signal);
    } catch (error) { for (const row of images) { row.bytes.fill(0); row.close(); } throw error; }
  }
  /** Returns a copy of exactly the prepared full bytes, never a path or preview.
   * Intended for the future host-owned native display transport only. */
  readImage(handle: string, imageId: string): { mimeType: string; sha256: string; width: number; height: number; bytes: Buffer } {
    this.assertCurrent(handle);
    const row = this.#images.find(value => value.image.image_id === imageId);
    if (!row) { const error = new Error("team_visual_gallery_image_missing"); this.#failed = true; this.#firstFailure = error; this.dispose(); throw error; }
    return { mimeType: row.image.mime_type, sha256: row.image.sha256, width: row.image.expected_width_px, height: row.image.expected_height_px, bytes: Buffer.from(row.bytes) };
  }
  /** Private IPC reads copy only one bounded slice of the already inspected
   * original. Authority/file identity checks remain; no rehash or reinspection. */
  readImageChunk(handle: string, imageId: string, offset: number, length: number): { sha256: string; sizeBytes: number; bytes: Buffer } {
    this.assertCurrent(handle);
    const row = this.#images.find(value => value.image.image_id === imageId);
    if (!row || !Number.isSafeInteger(offset) || offset < 0 || offset >= row.bytes.length
      || !Number.isSafeInteger(length) || length < 1 || length > 262144) failure("chunk_invalid");
    return { sha256: row.image.sha256, sizeBytes: row.bytes.length, bytes: Buffer.from(row.bytes.subarray(offset, offset + length)) };
  }
  /** Rechecks the retained source binding without copying full images on each
   * native-window lifecycle/ownership observation. First failure stays final. */
  assertCurrent(handle: string): void {
    if (this.#failed) throw this.#firstFailure;
    try {
      if (this.#disposed) failure("disposed");
      if (handle !== this.handle) failure("handle_invalid");
      this.#checkAuthority(); for (const row of this.#images) row.assertUnchanged();
    } catch (error) {
      this.#failed = true; this.#firstFailure = error; this.dispose(); throw error;
    }
  }
  dispose(): void {
    if (this.#disposed) return;
    this.#disposed = true; this.#removeAbort(); for (const row of this.#images) { row.bytes.fill(0); row.close(); }
  }
}

function readOriginal(physical: PhysicalWorkspace, image: TeamVisualDesignImageSource, check: () => void): PinnedImage {
  teamImageToolPath(image.path); check();
  const parts = image.path.split("/"), parents: Array<() => void> = [];
  let descriptor: number | undefined;
  let unownedBytes: Buffer | undefined;
  try {
    for (let i = 0; i < parts.length; i++) {
      const name = join(physical.canonicalRoot, ...parts.slice(0, i + 1)), leaf = i === parts.length - 1;
      let link: BigIntStats;
      try { link = lstatSync(name, { bigint: true }); }
      catch (error) {
        check(); for (const parent of parents) parent();
        if (leaf && (error as NodeJS.ErrnoException)?.code === "ENOENT") failure("file_missing", true);
        throw error;
      }
      const canonical = realpathSync.native(name), before = statSync(name, { bigint: true });
      const inside = relative(physical.canonicalRoot, canonical);
      if (isAbsolute(inside) || inside === ".." || inside.startsWith("..\\") || inside.startsWith("../")) failure("path_escaped");
      if (leaf ? !before.isFile() : !before.isDirectory()) failure("file_invalid");
      const stable = () => {
        check(); let currentLink: BigIntStats;
        try { currentLink = lstatSync(name, { bigint: true }); }
        catch (error) { if (leaf && (error as NodeJS.ErrnoException)?.code === "ENOENT") failure("file_missing", true); throw error; }
        const now = statSync(name, { bigint: true });
        if (currentLink.dev !== link.dev || currentLink.ino !== link.ino || now.dev !== before.dev || now.ino !== before.ino || realpathSync.native(name) !== canonical
          || (leaf ? !now.isFile() : !now.isDirectory())) failure("file_changed");
        if (leaf && (now.size !== before.size || now.mtimeNs !== before.mtimeNs || now.ctimeNs !== before.ctimeNs)) failure("file_changed", true);
      };
      if (!leaf) { parents.push(stable); continue; }
      if (before.size !== BigInt(image.size_bytes)) failure("file_changed", true);
      descriptor = openSync(canonical, "r");
      const opened = fstatSync(descriptor, { bigint: true });
      if (opened.dev !== before.dev || opened.ino !== before.ino || !opened.isFile()) failure("file_changed");
      const bytes = Buffer.alloc(image.size_bytes);
      unownedBytes = bytes;
      let position = 0;
      while (position < bytes.length) { check(); const count = readSync(descriptor, bytes, position, bytes.length - position, position); if (!count) { bytes.fill(0); failure("file_changed", true); } position += count; }
      const assertUnchanged = () => {
        for (const parent of parents) parent(); stable();
        if (descriptor !== undefined) {
          const after = fstatSync(descriptor, { bigint: true });
          if (after.size !== before.size || after.mtimeNs !== before.mtimeNs || after.ctimeNs !== before.ctimeNs) failure("file_changed", true);
        }
      };
      assertUnchanged(); if (teamBytesDigest(bytes) !== image.sha256) { bytes.fill(0); failure("file_changed", true); }
      // Do not retain a file handle that prevents the user from renaming their
      // workspace. Later checks pin root/ancestors/leaf identity and timestamps;
      // a successful replacement is rejected, while display uses frozen bytes.
      closeSync(descriptor); descriptor = undefined;
      unownedBytes = undefined; // The returned pinned image now owns cleanup.
      return { image, bytes, assertUnchanged, close: () => { if (descriptor !== undefined) { closeSync(descriptor); descriptor = undefined; } } };
    }
    return failure("file_invalid");
  } catch (error) { unownedBytes?.fill(0); if (descriptor !== undefined) closeSync(descriptor); throw error; }
}
