import { createHash, randomUUID } from 'node:crypto';
import { Agent as UndiciAgent } from 'undici';
import {
  TeamVisualLabelSchema, TeamVisualReviewImageSchema, TeamVisualReviewRemoteAssetSchema,
  type RemoteAssetRefV1,
} from '@codex-mobile/protocol';
import type { AnswerAuthorizationIpcClient, AnswerAuthorizationSnapshotV1 } from '../terminal-ipc/answer-authorization-ipc-client.js';
import type { TerminalNetworkRouteContextV1 } from '../terminal-ipc/terminal-route-registry.js';
import type { TerminalRouteEnvelopeCodecV1 } from '../terminal-ipc/terminal-ipc-host-app.js';
import { encryptAotfBytesV1 } from './aotf.js';
import { HostAssetBrokerClientV1 } from './asset-broker-client.js';

export interface TeamVisualOriginalPublishInputV1 {
  // Only bytes assembled by the validated visual-source IPC may enter here.
  // This port deliberately has no path, URL, compression or cache lookup.
  plaintext: Buffer;
  image: { imageId: string; sha256: string; sizeBytes: number; mimeType: 'image/png' | 'image/jpeg'; widthPx: number; heightPx: number };
  threadId: string;
  reviewSessionId: string;
  expiresAtMs: number;
  context: TerminalNetworkRouteContextV1;
  assertCurrent(): void;
  expectedAuthorization?: Readonly<AnswerAuthorizationSnapshotV1>;
  signal?: AbortSignal;
}

const TRANSFER_TIMEOUT_MS = 120_000;
const CHUNK_SIZE = 4 * 1024 * 1024;
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;
function invalid(code = 'TEAM_VISUAL_ORIGINAL_INVALID'): never {
  throw Object.assign(new Error(code), { code });
}
function time(value: string | number): number {
  const number = Number(value);
  if (!Number.isSafeInteger(number) || number <= 0 || String(number) !== String(value)) invalid();
  return number;
}

/** One captured route, account and review per publication. Completion means
 * uploaded bytes only; it never creates a display receipt or approval. */
export class HostTeamVisualOriginalPublisherV1 {
  constructor(private readonly options: {
    authorization: Pick<AnswerAuthorizationIpcClient, 'getAuthorization'>;
    routeCodec: Pick<TerminalRouteEnvelopeCodecV1, 'protectAssetSecret'>;
    fetchImpl?: typeof fetch;
    now?: () => number;
  }) {}

  async publish(input: TeamVisualOriginalPublishInputV1): Promise<RemoteAssetRefV1> {
    const image = Object.freeze(TeamVisualReviewImageSchema.parse(input.image));
    const threadId = TeamVisualLabelSchema.parse(input.threadId);
    const reviewSessionId = input.reviewSessionId;
    if (!UUID.test(reviewSessionId) || !Buffer.isBuffer(input.plaintext) || input.plaintext.length !== image.sizeBytes) invalid();
    const context = Object.freeze({ ...input.context });
    const reviewExpires = time(input.expiresAtMs), routeExpires = time(context.routeAuthorizationExpiresAtMs);
    const now = this.options.now ?? Date.now;
    let deadline = Math.min(reviewExpires, routeExpires, time(context.deadlineAtMs), now() + TRANSFER_TIMEOUT_MS);
    const assertCurrent = input.assertCurrent;
    const protect = this.options.routeCodec.protectAssetSecret?.bind(this.options.routeCodec);
    if (!protect) invalid('ASSET_ROUTE_UNAVAILABLE');
    const controller = new AbortController();
    const signal = input.signal;
    const cancel = () => controller.abort();
    signal?.addEventListener('abort', cancel, { once: true });
    if (signal?.aborted) cancel();
    let finished = false;
    const check = () => {
      assertCurrent();
      if (now() >= deadline) invalid('TEAM_VISUAL_ORIGINAL_EXPIRED');
      if (finished || controller.signal.aborted) invalid('TEAM_VISUAL_ORIGINAL_CANCELLED');
    };
    let timer: ReturnType<typeof setTimeout> | undefined;
    const armDeadline = () => {
      clearTimeout(timer);
      timer = setTimeout(cancel, Math.max(0, deadline - now()));
      timer.unref?.();
    };
    // Race even non-cooperative IPC/fetch mocks and implementations. A late
    // completion must pass check again before any subsequent effect.
    const guarded = async <T>(work: () => Promise<T>): Promise<T> => {
      check();
      let abort: (() => void) | undefined;
      const aborted = new Promise<never>((_, reject) => {
        abort = () => reject(Object.assign(new Error('TEAM_VISUAL_ORIGINAL_CANCELLED'), { code: 'TEAM_VISUAL_ORIGINAL_CANCELLED' }));
        controller.signal.addEventListener('abort', abort, { once: true });
      });
      try {
        const result = await Promise.race([work(), aborted]);
        check();
        return result;
      } catch (error) {
        check();
        throw error;
      } finally {
        if (abort) controller.signal.removeEventListener('abort', abort);
      }
    };
    let plaintext: Buffer | undefined;
    let encrypted: ReturnType<typeof encryptAotfBytesV1> | undefined;
    let authorization: AnswerAuthorizationSnapshotV1 | undefined = input.expectedAuthorization
      ? { ...input.expectedAuthorization } : undefined;
    let dispatcher: UndiciAgent | undefined;
    // authorization.get only: a refreshed token or owner is a different
    // identity, even when another ordinary asset operation refreshed it.
    const verifyAuthorization = async () => {
      const current = await guarded(() => this.options.authorization.getAuthorization());
      if (!authorization) authorization = { ...current };
      else if (current.siteBaseURL !== authorization.siteBaseURL || current.accessToken !== authorization.accessToken
        || current.answerUserId !== authorization.answerUserId || current.authGeneration !== authorization.authGeneration) {
        invalid('AUTHORIZATION_CHANGED');
      }
      check();
    };
    const fetchImpl = this.options.fetchImpl ?? fetch;
    const guardedFetch: typeof fetch = async (url, init) => {
      await verifyAuthorization();
      const response = await guarded(() => fetchImpl(url, { ...init, signal: controller.signal, redirect: 'error' }));
      // The existing broker awaits text after fetch. Fence that internal
      // boundary without changing ordinary asset broker behavior.
      return new Proxy(response, {
        get(target, property) {
          if (property === 'text') return () => guarded(() => target.text());
          const value = Reflect.get(target, property, target);
          return typeof value === 'function' ? value.bind(target) : value;
        },
      });
    };
    const broker = new HostAssetBrokerClientV1(guardedFetch);
    try {
      check();
      armDeadline();
      // Copy synchronously before the first await: callers retain their own
      // buffer and cannot replace the reviewed original during authorization.
      plaintext = Buffer.from(input.plaintext);
      if (createHash('sha256').update(plaintext).digest('hex') !== image.sha256) invalid('ASSET_INTEGRITY_FAILED');
      check();
      await verifyAuthorization();
      check();
      const auth = authorization!;
      const filename = `design-${image.imageId}.${image.mimeType === 'image/png' ? 'png' : 'jpg'}`;
      // A fresh upload must not overwrite another review's object or reuse
      // old ciphertext/key material after a failed publication.
      const idempotencyKey = createHash('sha256').update(JSON.stringify([
        auth.answerUserId, auth.authGeneration, context.terminalId, context.ownershipRevision,
        context.routeSessionId, context.routeConnectionId, threadId, reviewSessionId, image.imageId, image.sha256, randomUUID(),
      ])).digest('hex');
      const filenameCiphertext = protect(context.routeSessionId, context.routeConnectionId,
        `asset-filename:${idempotencyKey}`, Buffer.from(filename).toString('base64url'));
      check();
      const grant = await guarded(() => broker.initiateUpload(auth.siteBaseURL, auth.accessToken, {
        direction: 'desktop_to_mobile', deviceId: context.terminalId, threadId, turnId: null,
        ownerRevision: context.ownershipRevision, filenameCiphertext, mediaTypeClass: 'image',
        plaintextSize: String(image.sizeBytes), plaintextSha256: image.sha256,
        ciphertextSize: String(56 + image.sizeBytes + Math.ceil(image.sizeBytes / CHUNK_SIZE) * 32), idempotencyKey,
      }));
      if (grant.transferProtocol || !grant.uploadUrl || !grant.assetId || grant.assetId.length > 256) invalid('ASSET_BROKER_INVALID');
      deadline = Math.min(deadline, time(grant.expiresAtMs));
      check();
      armDeadline();
      encrypted = encryptAotfBytesV1({ plaintext, assetId: grant.assetId, direction: 'desktop_to_mobile', mediaType: image.mimeType });
      if (encrypted.plaintextSha256 !== image.sha256) invalid('ASSET_INTEGRITY_FAILED');
      check();
      dispatcher = new UndiciAgent();
      const response = await guarded(() => guardedFetch(grant.uploadUrl!, {
        method: 'PUT', headers: grant.requiredHeaders, body: encrypted!.ciphertext as unknown as BodyInit,
        dispatcher,
      } as RequestInit & { dispatcher: UndiciAgent }));
      if (!response.ok) invalid('ASSET_UPLOAD_FAILED');
      if (response.body) await guarded(() => response.body!.cancel());
      check();
      const completed = await guarded(() => broker.completeUpload(auth.siteBaseURL, auth.accessToken, grant.assetId, {
        completeToken: grant.completeToken, ciphertextSize: String(encrypted!.ciphertext.length),
        ciphertextSha256: encrypted!.ciphertextSha256, plaintextSize: String(image.sizeBytes), plaintextSha256: image.sha256,
      }));
      await guarded(() => dispatcher!.destroy());
      dispatcher = undefined;
      await verifyAuthorization();
      const expiresAtMs = Math.min(time(completed.expiresAtMs), reviewExpires, routeExpires);
      if (expiresAtMs <= now()) invalid('TEAM_VISUAL_ORIGINAL_EXPIRED');
      const wrappedKey = protect(context.routeSessionId, context.routeConnectionId,
        `asset-key:${grant.assetId}:desktop_to_mobile`, encrypted.key.toString('base64url'));
      check();
      return TeamVisualReviewRemoteAssetSchema.parse({
        schema: 'remote-asset-v1', assetId: grant.assetId, direction: 'desktop_to_mobile', filename,
        mediaType: image.mimeType, sizeBytes: String(image.sizeBytes), plaintextSha256: image.sha256,
        ciphertextSizeBytes: String(encrypted.ciphertext.length), ciphertextSha256: encrypted.ciphertextSha256,
        encryption: { format: 'aotf-chunked-aes-256-gcm-v1', chunkSize: encrypted.chunkSize, wrappedKey },
        previewKind: 'image', createdAtMs: completed.createdAtMs, expiresAtMs: String(expiresAtMs),
        binding: { deviceId: context.terminalId, threadId, turnId: null, ownerRevision: context.ownershipRevision }, state: 'ready',
      });
    } finally {
      finished = true;
      controller.abort();
      clearTimeout(timer);
      signal?.removeEventListener('abort', cancel);
      plaintext?.fill(0);
      encrypted?.key.fill(0);
      encrypted?.ciphertext.fill(0);
      if (authorization) authorization.accessToken = '';
      // Cleanup must also run after revocation and never use the route guard.
      if (dispatcher) await dispatcher.destroy();
    }
  }
}
