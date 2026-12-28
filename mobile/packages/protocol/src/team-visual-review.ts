import { z } from 'zod';
import { RemoteAssetRefSchemaV1 } from './assets.js';
import { encodeUtf8 } from './utf8.js';

// Independent dedicated UI protocol. Do not register these as general tools.
export const TEAM_VISUAL_REVIEW_ACTIONS = [
  'team.visual_review.list', 'team.visual_review.open', 'team.visual_review.image_access',
  'team.visual_review.displayed', 'team.visual_review.close',
] as const;
export type TeamVisualReviewAction = typeof TEAM_VISUAL_REVIEW_ACTIONS[number];
export const TeamVisualLabelSchema = z.string().min(1).max(128).refine(v => !/[^A-Za-z0-9._:-]/.test(v));
const registryId = z.string().length(32).regex(/^[a-f0-9]{32}$/);
const sha = z.string().length(64).regex(/^[a-f0-9]{64}$/);
const positive = z.number().int().positive().max(Number.MAX_SAFE_INTEGER);
const dimension = positive.max(16384);
const mime = z.enum(['image/png', 'image/jpeg']);
const cursor = z.union([z.literal(''), registryId]);
export const TEAM_VISUAL_MAX_IMAGE_BYTES = 60 * 1024 * 1024;
export const TEAM_VISUAL_MAX_GALLERY_BYTES = 64 * 1024 * 1024;
/** Positive per-thread UI hint from authenticated thread.read. Missing/false
 * never implies support. This is not an authorization or display receipt. */
export const TeamVisualReviewAvailabilitySchema = z.object({
  schema: z.literal('team-visual-review-availability/v1'), available: z.literal(true),
}).strict();
export const TeamVisualReviewScopeSchema = z.object({
  expectedRuntimeInstanceId: z.string().length(36).uuid(), expectedAppServerInstanceId: z.string().length(36).uuid(),
  threadId: TeamVisualLabelSchema,
}).strict();
const scope = TeamVisualReviewScopeSchema.shape;
export const TeamVisualReviewListRequestSchema = z.object({ ...scope, afterCandidateId: cursor }).strict();
export const TeamVisualReviewOpenRequestSchema = z.object({ ...scope, commandId: z.string().length(36).uuid(), sourceRunId: registryId, candidateId: registryId }).strict();
export const TeamVisualReviewImageAccessRequestSchema = z.object({ ...scope, reviewSessionId: z.string().length(36).uuid(), imageId: TeamVisualLabelSchema }).strict();
const displayedImage = z.object({
  imageId: TeamVisualLabelSchema, displayEventId: TeamVisualLabelSchema,
  decodedWidth: dimension, decodedHeight: dimension, displayedAtMs: positive,
}).strict().refine(v => v.decodedWidth * v.decodedHeight <= 16 * 1024 * 1024);
const displayedRequest = z.object({ ...scope,
  commandId: z.string().length(36).uuid(), reviewSessionId: z.string().length(36).uuid(), displayGeneration: positive,
  images: z.array(displayedImage).min(1).max(32),
}).strict();
const uniqueDisplayed = (v: { images: { imageId: string; displayEventId: string }[] }) =>
  new Set(v.images.map(i => i.imageId)).size === v.images.length
  && new Set(v.images.map(i => i.displayEventId)).size === v.images.length;
export const TeamVisualReviewDisplayedRequestSchema = displayedRequest.refine(uniqueDisplayed);
// Dedicated client input, before the existing journal injects commandId.
export const TeamVisualReviewDisplayedInputSchema = displayedRequest.omit({ commandId: true }).refine(uniqueDisplayed);
export const TeamVisualReviewCloseRequestSchema = z.object({ ...scope, reviewSessionId: z.string().length(36).uuid() }).strict();
export const TeamVisualReviewCandidateSchema = z.object({
  sourceRunId: registryId, candidateId: registryId, baselineId: TeamVisualLabelSchema,
  revision: positive, createdAt: positive, // NA CreatedAt is epoch seconds, not milliseconds.
}).strict();
export const TeamVisualReviewListResponseSchema = z.object({
  schema: z.literal('team-visual-review-list/v1'), candidates: z.array(TeamVisualReviewCandidateSchema).max(20), nextCandidateId: cursor,
}).strict().refine(v => new Set(v.candidates.map(c => c.candidateId)).size === v.candidates.length
  && (v.nextCandidateId === '' || (v.candidates.length === 20 && v.nextCandidateId === v.candidates[19].candidateId))
  && v.candidates.every((c, i) => i === 0 || v.candidates[i - 1].createdAt > c.createdAt
    || (v.candidates[i - 1].createdAt === c.createdAt && v.candidates[i - 1].candidateId > c.candidateId)));
export const TeamVisualReviewImageSchema = z.object({
  imageId: TeamVisualLabelSchema, sha256: sha, sizeBytes: positive.max(TEAM_VISUAL_MAX_IMAGE_BYTES),
  mimeType: mime, widthPx: dimension, heightPx: dimension,
}).strict().refine(v => v.widthPx * v.heightPx <= 16 * 1024 * 1024);
export const TeamVisualReviewOpenResponseSchema = z.object({
  schema: z.literal('team-visual-review-open/v1'), reviewSessionId: z.string().length(36).uuid(), presentationId: z.string().length(36).uuid(),
  displayGeneration: positive, challengeId: registryId, candidateId: registryId, sourceRunId: registryId,
  manifestDigest: sha, galleryDigest: sha, expiresAtMs: positive,
  images: z.array(TeamVisualReviewImageSchema).min(1).max(32), approval: z.literal('not_approved'),
}).strict().refine(v => new Set(v.images.map(i => i.imageId)).size === v.images.length
  && v.images.reduce((n, i) => n + i.sizeBytes, 0) <= TEAM_VISUAL_MAX_GALLERY_BYTES);
// The original AOTF descriptor stays intact. No URL, path or plaintext key is
// added. A future verified sink must decrypt using the captured route only.
export const TeamVisualReviewRemoteAssetSchema = RemoteAssetRefSchemaV1.extend({
  direction: z.literal('desktop_to_mobile'), previewKind: z.literal('image'), state: z.literal('ready'),
  plaintextSha256: sha, ciphertextSha256: sha,
  mediaType: mime,
  filename: z.string().min(1).max(512).refine(v => !/[\\/\x00-\x1f\x7f]/.test(v) && !/^\.+$/.test(v)),
}).strict().refine(v => {
  const size = Number(v.sizeBytes), created = Number(v.createdAtMs), expires = Number(v.expiresAtMs);
  return Number.isSafeInteger(size) && size > 0 && size <= TEAM_VISUAL_MAX_IMAGE_BYTES
    && String(size) === v.sizeBytes && String(created) === v.createdAtMs && String(expires) === v.expiresAtMs
    && String(Number(v.ciphertextSizeBytes)) === v.ciphertextSizeBytes
    && v.encryption.chunkSize === 4 * 1024 * 1024
    && Number(v.ciphertextSizeBytes) === 56 + size + Math.ceil(size / v.encryption.chunkSize) * 32
    && Number.isSafeInteger(created) && created > 0 && Number.isSafeInteger(expires) && expires > created;
});
export const TeamVisualReviewImageAccessResponseSchema = z.object({
  schema: z.literal('team-visual-review-image-access/v1'), reviewSessionId: z.string().length(36).uuid(), imageId: TeamVisualLabelSchema,
  remoteAsset: TeamVisualReviewRemoteAssetSchema,
}).strict();
export const TeamVisualReviewReceiptResponseSchema = z.object({
  schema: z.literal('team-visual-review-receipt/v1'), reviewSessionId: z.string().length(36).uuid(), displayReceiptId: registryId,
  challengeId: registryId, receiptDigest: sha, manifestDigest: sha, galleryDigest: sha, approval: z.literal('not_approved'),
}).strict();
export const TeamVisualReviewCloseResponseSchema = z.object({
  schema: z.literal('team-visual-review-close/v1'), reviewSessionId: z.string().length(36).uuid(), closed: z.literal(true),
}).strict();
export const TeamVisualReviewRequestSchemas = {
  'team.visual_review.list': TeamVisualReviewListRequestSchema,
  'team.visual_review.open': TeamVisualReviewOpenRequestSchema,
  'team.visual_review.image_access': TeamVisualReviewImageAccessRequestSchema,
  'team.visual_review.displayed': TeamVisualReviewDisplayedRequestSchema,
  'team.visual_review.close': TeamVisualReviewCloseRequestSchema,
} as const;
export const TeamVisualReviewResponseSchemas = {
  'team.visual_review.list': TeamVisualReviewListResponseSchema,
  'team.visual_review.open': TeamVisualReviewOpenResponseSchema,
  'team.visual_review.image_access': TeamVisualReviewImageAccessResponseSchema,
  'team.visual_review.displayed': TeamVisualReviewReceiptResponseSchema,
  'team.visual_review.close': TeamVisualReviewCloseResponseSchema,
} as const;
export type TeamVisualReviewScope = z.infer<typeof TeamVisualReviewScopeSchema>;
export type TeamVisualReviewCandidate = z.infer<typeof TeamVisualReviewCandidateSchema>;
export type TeamVisualReviewOpen = z.infer<typeof TeamVisualReviewOpenResponseSchema>;
export type TeamVisualReviewReceipt = z.infer<typeof TeamVisualReviewReceiptResponseSchema>;

// Bound raw JSON before parsing and reject duplicate decoded keys, including
// escaped spellings. Ordinary network parsing is intentionally unchanged.
export function parseTeamVisualReviewJSON(raw: unknown): unknown {
  return parseTeamVisualJSON(raw, 4096);
}

/** Decision projections may legally repeat 128 requirements over 32 states.
 * They keep the same 64 KiB byte bound without inheriting the smaller gallery
 * observation node budget. The existing five-action parser stays unchanged. */
export function parseTeamVisualDecisionJSON(raw: unknown): unknown {
  return parseTeamVisualJSON(raw, 16384);
}

function parseTeamVisualJSON(raw: unknown, maxNodes: number): unknown {
  const invalid = () => { throw new Error('Invalid team visual review response'); };
  if (typeof raw !== 'string' || raw.length > 65536 || encodeUtf8(raw).length > 65536) return invalid();
  let at = 0, nodes = 0;
  const space = () => { while (/[ \t\r\n]/.test(raw[at] ?? 'x')) at++; };
  const string = (): string => {
    if (raw[at] !== '"') return invalid();
    const start = at++;
    while (at < raw.length) {
      if (raw[at] === '\\') { at += 2; continue; }
      if (raw[at++] === '"') {
        const value: string = JSON.parse(raw.slice(start, at));
        for (let i = 0; i < value.length; i++) {
          const c = value.charCodeAt(i);
          if (c >= 0xd800 && c <= 0xdbff) { const d = value.charCodeAt(++i); if (!(d >= 0xdc00 && d <= 0xdfff)) return invalid(); }
          else if (c >= 0xdc00 && c <= 0xdfff) return invalid();
        }
        return value;
      }
    }
    return invalid();
  };
  const value = (depth: number): void => {
    if (++nodes > maxNodes || depth > 16) return invalid();
    space(); const token = raw[at];
    if (token === '"') { string(); return; }
    if (token === '{' || token === '[') {
      at++; space(); const end = token === '{' ? '}' : ']'; const keys = new Set<string>();
      if (raw[at] === end) { at++; return; }
      for (;;) {
        if (token === '{') {
          space(); const key = string(); if (keys.has(key)) return invalid(); keys.add(key);
          space(); if (raw[at++] !== ':') return invalid();
        }
        value(depth + 1); space(); const separator = raw[at++];
        if (separator === end) return;
        if (separator !== ',') return invalid();
      }
    }
    const start = at;
    while (at < raw.length && !/[\s,\]}]/.test(raw[at])) at++;
    if (start === at) return invalid();
    const primitive = raw.slice(start, at);
    // Host fields are Go integers. Reject decimal/exponent spellings before
    // JSON.parse can round 1.0000000000000001 to 1 or lose an unsafe integer.
    if (!['true', 'false', 'null'].includes(primitive)
      && (!/^-?(0|[1-9][0-9]*)$/.test(primitive) || !Number.isSafeInteger(Number(primitive)))) return invalid();
  };
  try { value(0); space(); if (at !== raw.length) return invalid(); return JSON.parse(raw); }
  catch { return invalid(); }
}
