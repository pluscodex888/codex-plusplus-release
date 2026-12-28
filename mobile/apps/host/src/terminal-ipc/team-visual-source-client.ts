import { createHash } from 'node:crypto';
import {
  TeamVisualReviewScopeSchema, TeamVisualReviewImageSchema,
  TeamVisualReviewListResponseSchema, TEAM_VISUAL_MAX_GALLERY_BYTES,
  type TeamVisualReviewScope, type TeamVisualReviewCandidate,
} from '@codex-mobile/protocol';

export type TeamVisualSourceMethod =
  | 'team.visual_source.list' | 'team.visual_source.prepare'
  | 'team.visual_source.metadata'
  | 'team.visual_source.read' | 'team.visual_source.close';
export interface TeamVisualSourceImage {
  imageId: string; sha256: string; sizeBytes: number;
  mimeType: 'image/png' | 'image/jpeg'; widthPx: number; heightPx: number;
}
interface Source {
  runId: string; projectId: string; sessionId: string; teamId: string;
  configSnapshotDigest: string; clientInstanceId: string; workspaceId: string;
  workspaceEpoch: string; inputSnapshotId: string; goalAnchorDigest: string;
}
interface Display {
  runId: string; projectId: string; teamId: string; threadId: string;
  workspaceId: string; workspaceEpoch: string; clientInstanceId: string;
}
interface Candidate {
  candidate_id: string; run_id: string; baseline_id: string; revision: number;
  input_snapshot_id: string; raw_sha256: string; digest: string;
  proof_state: 'requires_trusted_source'; manifest_raw: string; created_at: number;
}
interface DirectoryEntry {
  candidate: Readonly<TeamVisualReviewCandidate>; source: Readonly<Source>;
  rawSHA256: string; digest: string;
}
interface TeamVisualSourceIdentity {
  readonly leaseId: string; readonly galleryId: string; readonly expiresAtMs: number;
  readonly display: Readonly<Display>; readonly source: Readonly<Source>;
  readonly candidate: Readonly<Candidate>; readonly images: readonly Readonly<TeamVisualSourceImage>[];
}
export interface TeamVisualPreparedSource extends TeamVisualSourceIdentity { readonly kind: 'prepared' }
/** Metadata carries the same immutable source identity, but promises no local
 * original bytes. Only readOriginal can yield a verified full image. */
export interface TeamVisualMetadataSource extends TeamVisualSourceIdentity { readonly kind: 'metadata' }
export type TeamVisualCapturedSource = TeamVisualPreparedSource | TeamVisualMetadataSource;
const ID = /^[a-f0-9]{32}$/, SHA = /^[a-f0-9]{64}$/;
const LABEL = /^[A-Za-z0-9_.:-]{1,128}$/, UUID = /^[a-f0-9]{8}-[a-f0-9]{4}-[1-8][a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/;
const CHUNK = 262144;
function invalid(): never { throw Object.assign(new Error('TEAM_VISUAL_SOURCE_INVALID'), { code: 'TEAM_VISUAL_SOURCE_INVALID' }); }
// Locally verified metadata remains useful for rejection when only the bytes
// are corrupt. Do not classify transport/identity errors by their text.
class OriginalBytesError extends Error { readonly code = 'TEAM_VISUAL_SOURCE_INVALID'; constructor() { super('TEAM_VISUAL_SOURCE_INVALID'); } }
function record(value: unknown, fields: string): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) invalid();
  const descriptors = Object.getOwnPropertyDescriptors(value);
  const keys = fields.split(',').sort();
  if (Object.keys(descriptors).sort().join(',') !== keys.join(',')
    || Object.values(descriptors).some(d => !Object.hasOwn(d, 'value'))) invalid();
  return Object.fromEntries(keys.map(key => [key, descriptors[key].value]));
}
function text(value: unknown, re: RegExp): string {
  if (typeof value !== 'string' || !re.test(value) || /[\r\n]/.test(value)) invalid();
  return value;
}
function positive(value: unknown): number {
  if (typeof value !== 'number' || !Number.isSafeInteger(value) || value <= 0) invalid();
  return value;
}
function display(value: unknown): Readonly<Display> {
  const d = record(value, 'runId,projectId,teamId,threadId,workspaceId,workspaceEpoch,clientInstanceId');
  for (const key of Object.keys(d)) text(d[key], key === 'runId' || key === 'projectId' ? ID : key === 'teamId' ? /^[1-9][0-9]{0,15}$/ : LABEL);
  return Object.freeze(d) as unknown as Readonly<Display>;
}
function source(value: unknown): Readonly<Source> {
  const s = record(value, 'runId,projectId,sessionId,teamId,configSnapshotDigest,clientInstanceId,workspaceId,workspaceEpoch,inputSnapshotId,goalAnchorDigest');
  for (const key of Object.keys(s)) text(s[key], ['runId', 'projectId', 'inputSnapshotId'].includes(key) ? ID
    : ['configSnapshotDigest', 'goalAnchorDigest'].includes(key) ? SHA : key === 'teamId' ? /^[1-9][0-9]{0,15}$/ : LABEL);
  return Object.freeze(s) as unknown as Readonly<Source>;
}
function sameScope(a: Readonly<Display>, b: Readonly<Source>): boolean {
  return a.projectId === b.projectId && a.teamId === b.teamId && a.workspaceId === b.workspaceId
    && a.workspaceEpoch === b.workspaceEpoch;
}

/** Private named-pipe consumer. It accepts only directory-owned candidates and
 * verified fixed-size original chunks. No local file path or caller URL exists
 * in this API; downloading originals is not a display observation or approval. */
export class TeamVisualSourceClient {
  readonly scope: Readonly<TeamVisualReviewScope>;
  private leaseId = '';
  private expiresAtMs = 0;
  private display?: Readonly<Display>;
  private entries: DirectoryEntry[] = [];
  private cursor = '';
  private prepared?: Readonly<TeamVisualCapturedSource>;
  private busy = false;
  private closed = false;
  private metadataOnly = false;
  private originalFailure: unknown;
  private originalFailed = false;
  constructor(private readonly ports: {
    scope: TeamVisualReviewScope;
    call(method: TeamVisualSourceMethod, params: Record<string, unknown>): Promise<unknown>;
    assertCurrent(): void;
    /** Only release this authenticated source lease after the mobile route
     * ends; still checks the original Host/IPC generation. Never used to read. */
    assertCleanupCurrent?(): void;
    now?(): number;
  }) {
    this.scope = Object.freeze(TeamVisualReviewScopeSchema.parse(ports.scope));
    this.assertCurrent();
  }
  assertCurrent(): void {
    this.ports.assertCurrent();
    const now = this.ports.now?.() ?? Date.now();
    if (this.closed || !Number.isSafeInteger(now) || now <= 0 || this.expiresAtMs && now >= this.expiresAtMs) invalid();
  }
  private async call(method: TeamVisualSourceMethod, extra: Record<string, unknown>): Promise<unknown> {
    this.assertCurrent();
    const result = await this.ports.call(method, { ...this.scope, leaseId: this.leaseId, ...extra });
    // close() may run before the first directory call reveals its lease. Retain
    // no candidate or gallery; clean up only that authenticated late response.
    if (this.closed && !this.leaseId && method === 'team.visual_source.list') {
      const r = record(result, 'schema,threadId,leaseId,expiresAtMs,display,candidates,nextCandidateId');
      this.identity(r, 'team-visual-source-list/v1');
      await this.releaseLease(r.leaseId as string);
    }
    this.assertCurrent();
    return result;
  }
  private identity(r: Record<string, unknown>, schema: string): void {
    if (r.schema !== schema || r.threadId !== this.scope.threadId) invalid();
    text(r.leaseId, UUID);
    if (this.leaseId && r.leaseId !== this.leaseId) invalid();
  }
  async list(afterCandidateId = '') {
    this.assertCurrent();
    if (this.busy || this.prepared || afterCandidateId !== '' && afterCandidateId !== this.cursor) invalid();
    this.busy = true;
    try {
      const r = record(await this.call('team.visual_source.list', { afterCandidateId }), 'schema,threadId,leaseId,expiresAtMs,display,candidates,nextCandidateId');
      this.identity(r, 'team-visual-source-list/v1');
      const d = display(r.display), expiry = positive(r.expiresAtMs), now = this.ports.now?.() ?? Date.now();
      if (d.threadId !== this.scope.threadId || expiry <= now || expiry > now + 300000
        || this.display && (JSON.stringify(d) !== JSON.stringify(this.display) || expiry !== this.expiresAtMs)) invalid();
      if (!Array.isArray(r.candidates) || r.candidates.length > 20) invalid();
      const entries = r.candidates.map(value => {
        const row = record(value, 'candidateId,baselineId,revision,createdAt,rawSHA256,digest,source');
        const s = source(row.source);
        if (!sameScope(d, s)) invalid();
        return { source: s, rawSHA256: text(row.rawSHA256, SHA), digest: text(row.digest, SHA), candidate: {
          sourceRunId: s.runId, candidateId: row.candidateId, baselineId: row.baselineId, revision: row.revision, createdAt: row.createdAt,
        } };
      });
      const page = TeamVisualReviewListResponseSchema.parse({ schema: 'team-visual-review-list/v1', candidates: entries.map(e => e.candidate), nextCandidateId: r.nextCandidateId });
      this.entries = entries.map((e, i) => Object.freeze({ ...e, candidate: Object.freeze(page.candidates[i]) }));
      this.display = d; this.leaseId = r.leaseId as string; this.expiresAtMs = expiry; this.cursor = page.nextCandidateId;
      return Object.freeze({ ...page, candidates: Object.freeze(this.entries.map(e => e.candidate)) });
    } finally { this.busy = false; }
  }
  async prepare(candidate: Readonly<TeamVisualReviewCandidate>): Promise<Readonly<TeamVisualPreparedSource>> {
    return this.prepareSource(candidate, false);
  }
  async prepareMetadata(candidate: Readonly<TeamVisualReviewCandidate>): Promise<Readonly<TeamVisualMetadataSource>> {
    return this.prepareSource(candidate, true);
  }
  private prepareSource(candidate: Readonly<TeamVisualReviewCandidate>, metadataOnly: false): Promise<Readonly<TeamVisualPreparedSource>>;
  private prepareSource(candidate: Readonly<TeamVisualReviewCandidate>, metadataOnly: true): Promise<Readonly<TeamVisualMetadataSource>>;
  private async prepareSource(candidate: Readonly<TeamVisualReviewCandidate>, metadataOnly: boolean): Promise<Readonly<TeamVisualCapturedSource>> {
    this.assertCurrent();
    const selected = this.entries.find(e => e.candidate === candidate);
    if (this.busy || this.prepared || !selected) invalid();
    this.busy = true;
    try {
      const method = metadataOnly ? 'team.visual_source.metadata' : 'team.visual_source.prepare';
      const r = record(await this.call(method, { candidateId: candidate.candidateId }), 'schema,threadId,leaseId,expiresAtMs,galleryId,display,source,candidate,images');
      this.identity(r, metadataOnly ? 'team-visual-source-metadata/v1' : 'team-visual-source-prepare/v1');
      const d = display(r.display), s = source(r.source);
      if (r.expiresAtMs !== this.expiresAtMs || JSON.stringify(d) !== JSON.stringify(this.display)
        || JSON.stringify(s) !== JSON.stringify(selected.source)) invalid();
      const c = record(r.candidate, 'candidate_id,run_id,baseline_id,revision,input_snapshot_id,raw_sha256,digest,proof_state,manifest_raw,created_at');
      if (c.candidate_id !== candidate.candidateId || c.run_id !== s.runId || c.baseline_id !== candidate.baselineId
        || c.revision !== candidate.revision || c.input_snapshot_id !== s.inputSnapshotId || c.raw_sha256 !== selected.rawSHA256
        || c.digest !== selected.digest || c.proof_state !== 'requires_trusted_source' || c.created_at !== candidate.createdAt
        || typeof c.manifest_raw !== 'string' || Buffer.byteLength(c.manifest_raw) > 64 * 1024
        || createHash('sha256').update(c.manifest_raw).digest('hex') !== c.raw_sha256) invalid();
      if (!Array.isArray(r.images) || r.images.length < 1 || r.images.length > 32) invalid();
      const images = r.images.map(i => Object.freeze(TeamVisualReviewImageSchema.parse(i)));
      if (new Set(images.map(i => i.imageId)).size !== images.length
        || images.reduce((n, i) => n + i.sizeBytes, 0) > TEAM_VISUAL_MAX_GALLERY_BYTES) invalid();
      this.metadataOnly = metadataOnly;
      return this.prepared = Object.freeze({ kind: metadataOnly ? 'metadata' as const : 'prepared' as const,
        leaseId: this.leaseId, galleryId: text(r.galleryId, UUID), expiresAtMs: this.expiresAtMs,
        display: d, source: s, candidate: Object.freeze(c) as unknown as Readonly<Candidate>, images: Object.freeze(images) });
    } finally { this.busy = false; }
  }
  candidateFingerprint(candidate: Readonly<TeamVisualReviewCandidate>): string {
    this.assertCurrent();
    const entry = this.entries.find(e => e.candidate === candidate);
    if (!entry) invalid();
    return JSON.stringify(entry);
  }
  async readOriginal(imageId: string): Promise<Buffer> {
    this.assertCurrent();
    if (this.originalFailed) throw this.originalFailure;
    const gallery = this.prepared, image = gallery?.images.find(i => i.imageId === imageId);
    if (this.busy || !gallery || !image) invalid();
    this.busy = true;
    const output = Buffer.alloc(image.sizeBytes), digest = createHash('sha256');
    try {
      for (let offset = 0; offset < output.length;) {
        const r = record(await this.call('team.visual_source.read', { galleryId: gallery.galleryId, imageId, offset }),
          'schema,threadId,leaseId,galleryId,imageId,offset,nextOffset,sizeBytes,sha256,chunkSHA256,dataBase64');
        this.identity(r, 'team-visual-source-read/v1');
        const length = Math.min(CHUNK, output.length - offset), next = offset + length;
        if (r.galleryId !== gallery.galleryId || r.imageId !== imageId || r.offset !== offset || r.sizeBytes !== image.sizeBytes
          || r.sha256 !== image.sha256 || r.nextOffset !== (next === output.length ? null : next)
          || typeof r.dataBase64 !== 'string' || r.dataBase64.length !== Math.ceil(length / 3) * 4) invalid();
        const bytes = Buffer.from(r.dataBase64, 'base64');
        try {
          if (bytes.length !== length || bytes.toString('base64') !== r.dataBase64
            || createHash('sha256').update(bytes).digest('hex') !== r.chunkSHA256) throw new OriginalBytesError();
          bytes.copy(output, offset); digest.update(bytes); offset = next;
        } finally { bytes.fill(0); }
      }
      this.assertCurrent();
      if (digest.digest('hex') !== image.sha256) throw new OriginalBytesError();
      return output;
    } catch (error) {
      output.fill(0);
      // A metadata lease retains the issued reject context. This never turns a
      // failed image into a usable original or permits another read attempt.
      if (this.metadataOnly) {
        this.originalFailed = true; this.originalFailure = error;
        const recoverable = error instanceof OriginalBytesError || (error instanceof Error
          && 'code' in error && error.code === 'VISUAL_ORIGINALS_UNAVAILABLE');
        if (!recoverable) {
          // Never preserve a writable review on unknown IPC failure or changed
          // scope. Cleanup failure must not replace the first read error.
          try { await this.close(); } catch { /* original error remains */ }
        }
      }
      throw error;
    }
    finally { this.busy = false; }
  }
  async close(): Promise<void> {
    if (this.closed) return;
    this.closed = true;
    try {
      (this.ports.assertCleanupCurrent ?? this.ports.assertCurrent)();
      if (this.leaseId) await this.releaseLease(this.leaseId);
    } finally { this.prepared = undefined; this.entries = []; }
  }
  private async releaseLease(leaseId: string): Promise<void> {
    (this.ports.assertCleanupCurrent ?? this.ports.assertCurrent)();
    const r = record(await this.ports.call('team.visual_source.close', { ...this.scope, leaseId }), 'schema,threadId,leaseId,closed');
    this.identity(r, 'team-visual-source-close/v1');
    if (r.leaseId !== leaseId || r.closed !== true) invalid();
  }
}
