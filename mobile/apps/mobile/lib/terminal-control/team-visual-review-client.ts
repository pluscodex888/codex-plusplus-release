import {
  parseTeamVisualReviewJSON, TeamVisualReviewScopeSchema,
  TeamVisualReviewListRequestSchema, TeamVisualReviewListResponseSchema,
  TeamVisualReviewOpenRequestSchema, TeamVisualReviewOpenResponseSchema,
  TeamVisualReviewImageAccessRequestSchema, TeamVisualReviewImageAccessResponseSchema,
  TeamVisualReviewDisplayedInputSchema, TeamVisualReviewReceiptResponseSchema,
  TeamVisualReviewCloseRequestSchema, TeamVisualReviewCloseResponseSchema,
  type TeamVisualReviewScope, type TeamVisualReviewCandidate, type TeamVisualReviewOpen,
  type RemoteAssetRefV1,
} from '@codex-mobile/protocol';
import { TeamVisualPresentation, type TeamVisualPresentationObservation } from './team-visual-presentation';
import type { TeamVisualReviewTransport } from './team-visual-route';

function freeze<T>(value: T): Readonly<T> {
  if (value && typeof value === 'object') {
    for (const item of Object.values(value)) freeze(item);
    Object.freeze(value);
  }
  return value;
}
function invalid(): never { throw new Error('设计稿审阅响应与当前会话不一致，请重新打开'); }

/** Only the dedicated verified original-byte sink may consume this capability. It
 * receives the original route fence and cannot request reconnect/key migration.
 * This is not itself a downloader, byte verifier or proof of image display. */
export interface TeamVisualOriginalAccess {
  readonly image: Readonly<TeamVisualReviewOpen['images'][number]>;
  assertCurrent(): void;
  withAsset<T>(consume: (asset: Readonly<RemoteAssetRefV1>, assertCurrent: () => void) => Promise<T>): Promise<T>;
}

const originalAccesses = new WeakSet<object>();
/** Runtime provenance, not a serializable descriptor or a caller-made URL. */
export function assertTeamVisualOriginalAccess(access: TeamVisualOriginalAccess): void {
  if (!access || !originalAccesses.has(access)) invalid();
  access.assertCurrent();
}

/** Construct only from the trusted terminal provider's captured transport and
 * current host status/account device binding. There is no generic send/sign API,
 * caller command ID, URL, local path, state selection or approval capability. */
export function createTeamVisualReviewClient(options: {
  transport: TeamVisualReviewTransport;
  scope: TeamVisualReviewScope;
  deviceId: string;
  ownerRevision: string;
  now(): number;
  eventId(): string;
}) {
  const transport = options.transport, now = options.now, eventId = options.eventId;
  const scope = freeze(TeamVisualReviewScopeSchema.parse(options.scope));
  const deviceId = options.deviceId, ownerRevision = options.ownerRevision;
  for (const value of [deviceId, ownerRevision]) {
    if (typeof value !== 'string' || value.length < 1 || value.length > 256 || /[\x00-\x1f\x7f]/.test(value)) invalid();
  }
  const candidates = new WeakSet<object>();
  let nextCursor = '', closed = false, openAttempted = false, recordAttempted = false;
  let gallery: Readonly<TeamVisualReviewOpen> | null = null;
  let presentation: TeamVisualPresentation | null = null;
  const accessed = new Set<string>();
  const check = () => {
    transport.assertCurrent();
    const time = now();
    if (closed || !Number.isSafeInteger(time) || time <= 0 || (gallery && time >= gallery.expiresAtMs)) {
      closed = true; presentation?.close(); invalid();
    }
  };
  const currentGallery = () => { check(); if (!gallery) return invalid(); return gallery; };
  check();
  return Object.freeze({
    assertCurrent: check,
    async list(afterCandidateId = '') {
      check();
      if (openAttempted || (afterCandidateId !== '' && afterCandidateId !== nextCursor)) invalid();
      const request = TeamVisualReviewListRequestSchema.parse({ ...scope, afterCandidateId });
      const result = await transport.send('team.visual_review.list', request);
      check();
      const reply = freeze(TeamVisualReviewListResponseSchema.parse(parseTeamVisualReviewJSON(result)));
      // The server orders by (createdAt seconds, candidateId) DESC. A cursor
      // is never fabricated or extracted from model prose.
      for (const entry of reply.candidates) candidates.add(entry);
      nextCursor = reply.nextCandidateId;
      return reply;
    },
    async open(candidate: Readonly<TeamVisualReviewCandidate>) {
      check();
      if (!candidate || !candidates.has(candidate) || openAttempted) invalid();
      // commandId is deliberately absent: the real journal injects its UUID.
      const request = TeamVisualReviewOpenRequestSchema.omit({ commandId: true }).parse({
        ...scope, sourceRunId: candidate.sourceRunId, candidateId: candidate.candidateId,
      });
      openAttempted = true;
      const result = await transport.send('team.visual_review.open', request);
      check();
      const reply = TeamVisualReviewOpenResponseSchema.parse(parseTeamVisualReviewJSON(result));
      if (reply.candidateId !== candidate.candidateId || reply.sourceRunId !== candidate.sourceRunId
        || reply.expiresAtMs <= now() || reply.expiresAtMs > now() + 360000) invalid();
      gallery = freeze(reply);
      presentation = new TeamVisualPresentation({ presentationId: reply.presentationId,
        displayGeneration: reply.displayGeneration, expiresAtMs: reply.expiresAtMs,
        images: reply.images.map(image => ({ imageId: image.imageId, sha256: image.sha256, widthPx: image.widthPx, heightPx: image.heightPx })),
      }, { assertCurrent: check, now, eventId });
      return Object.freeze({ gallery, presentation });
    },
    async imageAccess(imageId: string): Promise<TeamVisualOriginalAccess> {
      const current = currentGallery();
      const expected = current.images.find(image => image.imageId === imageId);
      if (!expected) return invalid();
      const request = TeamVisualReviewImageAccessRequestSchema.parse({ ...scope, reviewSessionId: current.reviewSessionId, imageId });
      const raw = await transport.send('team.visual_review.image_access', request);
      check();
      const reply = TeamVisualReviewImageAccessResponseSchema.parse(parseTeamVisualReviewJSON(raw));
      const asset = reply.remoteAsset;
      if (reply.reviewSessionId !== current.reviewSessionId || reply.imageId !== imageId
        || asset.plaintextSha256 !== expected.sha256 || asset.sizeBytes !== String(expected.sizeBytes)
        || asset.mediaType !== expected.mimeType || asset.binding.deviceId !== deviceId
        || asset.binding.threadId !== scope.threadId || asset.binding.ownerRevision !== ownerRevision
        || Number(asset.expiresAtMs) <= now() || Number(asset.createdAtMs) > now() + 60000) invalid();
      freeze(asset); accessed.add(imageId);
      const assertCurrent = () => {
        check();
        if (gallery !== current || Number(asset.expiresAtMs) <= now()) invalid();
      };
      const access = Object.freeze({ assertCurrent, image: expected,
        async withAsset<T>(consume: (value: Readonly<RemoteAssetRefV1>, guard: () => void) => Promise<T>): Promise<T> {
          assertCurrent(); const result = await consume(asset, assertCurrent); assertCurrent(); return result;
        },
      });
      originalAccesses.add(access);
      return access;
    },
    async recordDisplayed(observation: TeamVisualPresentationObservation, assertSurfaceCurrent: () => void) {
      const current = currentGallery();
      if (!presentation || typeof assertSurfaceCurrent !== 'function' || recordAttempted) invalid();
      const livePresentation = presentation;
      const assertObservationCurrent = () => {
        check(); assertSurfaceCurrent(); livePresentation.assertObservationCurrent(observation);
      };
      assertObservationCurrent(); // before any asynchronous journal or frame work
      if (observation.presentationId !== current.presentationId || observation.displayGeneration !== current.displayGeneration
        || observation.images.length !== current.images.length) invalid();
      const images = observation.images.map((image, i) => {
        const expected = current.images[i];
        if (!accessed.has(expected.imageId) || image.imageId !== expected.imageId || image.sha256 !== expected.sha256
          || image.widthPx !== expected.widthPx || image.heightPx !== expected.heightPx
          || image.presentedAtMs >= current.expiresAtMs || image.presentedAtMs > now() + 60000) invalid();
        return { imageId: image.imageId, displayEventId: image.displayEventId, decodedWidth: image.widthPx,
          decodedHeight: image.heightPx, displayedAtMs: image.presentedAtMs };
      });
      // A separate pre-journal schema rejects caller command IDs while retaining
      // the exact same image/event constraints as the complete wire schema.
      const request = TeamVisualReviewDisplayedInputSchema.parse({ ...scope,
        reviewSessionId: current.reviewSessionId, displayGeneration: current.displayGeneration, images });
      recordAttempted = true;
      const raw = await transport.send('team.visual_review.displayed', request, assertObservationCurrent);
      assertObservationCurrent();
      const reply = freeze(TeamVisualReviewReceiptResponseSchema.parse(parseTeamVisualReviewJSON(raw)));
      if (reply.reviewSessionId !== current.reviewSessionId || reply.challengeId !== current.challengeId
        || reply.manifestDigest !== current.manifestDigest || reply.galleryDigest !== current.galleryDigest) invalid();
      return reply; // Display report only; approval is always not_approved.
    },
    async close() {
      const current = gallery;
      closed = true; presentation?.close();
      try {
        if (!current) return;
        const request = TeamVisualReviewCloseRequestSchema.parse({ ...scope, reviewSessionId: current.reviewSessionId });
        const raw = await transport.send('team.visual_review.close', request);
        const reply = TeamVisualReviewCloseResponseSchema.parse(parseTeamVisualReviewJSON(raw));
        if (reply.reviewSessionId !== current.reviewSessionId) invalid();
        return freeze(reply);
      } finally { transport.close(); }
    },
  });
}
