import { createCipheriv, createDecipheriv, createHash, randomBytes } from 'node:crypto';
import * as fs from 'node:fs/promises';
import * as path from 'node:path';
import { fileURLToPath } from 'node:url';
import { Agent as UndiciAgent } from 'undici';
import type { RemoteAssetRefV1, TaskAssetCardV1 } from '@codex-mobile/protocol';
import type {
  AnswerAuthorizationIpcClient,
  AnswerAuthorizationSnapshotV1,
} from '../terminal-ipc/answer-authorization-ipc-client.js';
import type { TerminalNetworkRouteContextV1 } from '../terminal-ipc/terminal-route-registry.js';
import type { TerminalRouteEnvelopeCodecV1 } from '../terminal-ipc/terminal-ipc-host-app.js';
import { decryptAotfFileV1, encryptAotfBytesV1 } from './aotf.js';
import { HostAssetBrokerClientV1, type HostAssetUploadGrantV1 } from './asset-broker-client.js';
import { evaluateHostAssetBridgeEligibilityV1 } from './asset-eligibility.js';
import { prepareDesktopAssetImageV1 } from './image-compression.js';
import { ASSET_MAX_FILE_BYTES, ASSET_MAX_TURN_BYTES } from './limits.js';

const ASSET_TRANSFER_TIMEOUT_MS = 120_000;
// The broker is a signing/control plane only. The Host uploads every asset
// directly to OSS. A multipart grant is usable only after its uploadId and
// part state have been atomically persisted on this PC. Answer receives no
// bytes and is notified only after every OSS part has completed locally.
const MULTIPART_PART_RETRY_LIMIT = 3;
const OUTBOUND_PUBLISH_RETRY_BASE_MS = 30_000;
const OUTBOUND_PUBLISH_RETRY_MAX_MS = 5 * 60_000;
const OUTBOUND_PUBLISH_FAILURE_LIMIT = 512;
const OUTBOUND_MEMORY_LIMIT = 512;
const MAX_INLINE_GENERATED_IMAGE_BYTES = ASSET_MAX_FILE_BYTES;
const MAX_INLINE_GENERATED_IMAGE_BASE64_CHARS = Math.ceil(MAX_INLINE_GENERATED_IMAGE_BYTES / 3) * 4 + 128;
const MAX_INLINE_GENERATED_IMAGES_PER_RESULT = 20;

export interface LocalTurnAttachmentV1 {
  uploadId: string;
  filename: string;
  contentType: string;
  sizeBytes: string;
  sha256: string;
  localPath: string;
}

export interface HostAssetPublishDiagnosticV1 {
  phase: 'eligibility' | 'discovery' | 'publish' | 'result';
  status: 'ok' | 'skipped' | 'retryable_failure' | 'failure';
  code?: string;
  eligibilityReason?: string;
  httpStatus?: number;
  transportCode?: string;
  inlineCandidateCount?: number;
  discoveredCandidateCount?: number;
  uniqueCandidateCount?: number;
  publishedCount?: number;
  recoveredCount?: number;
}

interface AssetLedgerV1 {
  schemaVersion: 1;
  entries: Record<string, {
    accountHash: string;
    assetId: string;
    plaintextSha256: string;
    localPath: string;
    expiresAtMs: string;
    sizeBytes: string;
  }>;
  outbound?: Record<string, {
    accountHash: string;
    plaintextSha256: string;
    sizeBytes: string;
    mediaType: string;
    keyCiphertextBase64Url: string;
    remoteAsset: RemoteAssetRefV1;
  }>;
  multipartOutbound?: Record<string, {
    accountHash: string;
    idempotencyKey: string;
    assetId: string;
    plaintextSha256: string;
    ciphertextSha256: string;
    ciphertextSizeBytes: string;
    partSize: number;
    expiresAtMs: string;
    status: 'authorized' | 'uploading' | 'uploaded' | 'reported';
    parts: Record<string, {
      partNumber: number;
      sizeBytes: string;
      ciphertextSha256: string;
      localPath: string;
      attempts: number;
      etag?: string;
      lastErrorCode?: string;
    }>;
  }>;
}

type MultipartOutboundLedgerEntryV1 = NonNullable<AssetLedgerV1['multipartOutbound']>[string];

export class HostAssetAgentV1 {
  private readonly broker: HostAssetBrokerClientV1;
  private readonly fetchImpl: typeof fetch;
  private readonly directOssDispatcher = new UndiciAgent();
  private ledgerTail = Promise.resolve();
  private readonly outboundPublishTails = new Map<string, Promise<void>>();
  private readonly outboundMemory = new Map<
    string,
    NonNullable<AssetLedgerV1['outbound']>[string]
  >();
  private localVaultKey: Buffer | null = null;
  private readonly outboundPublishFailures = new Map<string, {
    attempts: number;
    retryAfterMs: number;
  }>();

  constructor(private readonly options: {
    dataDir: string;
    turnAttachmentRoot?: string;
    authorization: AnswerAuthorizationIpcClient;
    routeCodec: TerminalRouteEnvelopeCodecV1;
    fetchImpl?: typeof fetch;
    workspaceRoot?: string;
    trustedOutputRoots?: readonly string[];
    now?: () => number;
    reportPublishDiagnostic?: (diagnostic: HostAssetPublishDiagnosticV1) => void;
  }) {
    this.fetchImpl = options.fetchImpl ?? fetch;
    // Control requests use the shared Answer route; object bytes retain the
    // explicit direct OSS dispatcher below. Tests can inject both transports.
    this.broker = new HostAssetBrokerClientV1(options.fetchImpl);
  }

  private fetchOssDirect(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
    // An explicit plain Agent overrides both an environment proxy dispatcher
    // and any process-wide dispatcher. Signed object-storage URLs must never
    // inherit HTTP_PROXY/HTTPS_PROXY/ALL_PROXY from the desktop process.
    return this.fetchImpl(input, {
      ...init,
      dispatcher: this.directOssDispatcher,
    } as RequestInit & { dispatcher: UndiciAgent });
  }

  async start(): Promise<void> {
    await fs.mkdir(this.assetRoot, { recursive: true, mode: 0o700 });
    await fs.mkdir(this.materializedAssetRoot, { recursive: true, mode: 0o700 });
    await this.getLocalVaultKey();
    await this.cleanupExpired();
  }

  async materializeAll(input: {
    assets: readonly RemoteAssetRefV1[];
    threadId: string;
    context: TerminalNetworkRouteContextV1;
    runtimeCapabilities: unknown;
    signal?: AbortSignal;
  }): Promise<LocalTurnAttachmentV1[]> {
    const eligibility = evaluateHostAssetBridgeEligibilityV1(input.runtimeCapabilities);
    if (!eligibility.enabled) throw hostAssetError('ASSET_BRIDGE_DISABLED');
    if (!this.options.routeCodec.unprotectAssetSecret) throw hostAssetError('ASSET_BRIDGE_DISABLED');
    const attachments: LocalTurnAttachmentV1[] = [];
    let total = 0;
    for (const asset of input.assets) {
      const size = parseSafeSize(asset.sizeBytes);
      total += size;
      if (size > ASSET_MAX_FILE_BYTES || total > ASSET_MAX_TURN_BYTES) throw hostAssetError('ASSET_TOO_LARGE');
      attachments.push(await this.materialize({ ...input, asset }));
    }
    return attachments;
  }

  async publishDesktopAssetsFromThreadResult(input: {
    result: unknown;
    threadId: string;
    context: TerminalNetworkRouteContextV1;
    runtimeCapabilities: unknown;
    signal?: AbortSignal;
  }): Promise<TaskAssetCardV1[]> {
    const eligibility = evaluateHostAssetBridgeEligibilityV1(input.runtimeCapabilities);
    if (!eligibility.enabled) {
      this.reportPublishDiagnostic({
        phase: 'eligibility',
        status: 'skipped',
        code: 'ASSET_BRIDGE_DISABLED',
        eligibilityReason: eligibility.reason,
      });
      return [];
    }
    if (!this.options.routeCodec.protectAssetSecret) {
      this.reportPublishDiagnostic({ phase: 'eligibility', status: 'skipped', code: 'ASSET_SECRET_UNAVAILABLE' });
      return [];
    }
    const inlineGeneratedPaths = await materializeInlineGeneratedImages(
      input.result,
      path.join(this.assetRoot, 'generated-output-cache'),
    );
    const runtimeCandidates = await runtimeAssetCandidateMetadataMap(input.result);
    const discoveredPaths = await discoverSafeDesktopFiles(
      input.result,
      this.options.workspaceRoot,
      this.options.trustedOutputRoots,
      runtimeCandidates,
    );
    const assetsByPath = new Map<string, DiscoveredDesktopAssetV1>();
    for (const filePath of discoveredPaths) {
      assetsByPath.set(filePath, {
        filePath,
        turnId: runtimeCandidates.get(filePath)?.turnId ?? null,
      });
    }
    for (const asset of inlineGeneratedPaths) assetsByPath.set(asset.filePath, asset);
    const assets = [...assetsByPath.values()];
    this.reportPublishDiagnostic({
      phase: 'discovery',
      status: 'ok',
      inlineCandidateCount: inlineGeneratedPaths.length,
      discoveredCandidateCount: discoveredPaths.length,
      uniqueCandidateCount: assets.length,
    });
    const cards: TaskAssetCardV1[] = [];
    let total = 0;
    let authorization: AssetBrokerAuthorizationV1 | null = null;
    let batchFailure: unknown = null;
    let publicationFailure: unknown = null;
    try {
      for (const asset of assets.slice(0, 20)) {
        const { filePath, turnId } = asset;
        const state = await fs.stat(filePath);
        total += state.size;
        if (state.size > ASSET_MAX_FILE_BYTES || total > ASSET_MAX_TURN_BYTES) continue;
        const failureKey = `${input.threadId}\0${filePath}\0${state.size}\0${state.mtimeMs}`;
        const now = (this.options.now ?? Date.now)();
        const failure = this.outboundPublishFailures.get(failureKey);
        if (failure && failure.retryAfterMs > now) {
          this.reportPublishDiagnostic({ phase: 'publish', status: 'skipped', code: 'RETRY_BACKOFF' });
          continue;
        }
        try {
          authorization ??= await this.openBrokerAuthorization();
          cards.push(await this.publishDesktopFile(filePath, { ...input, turnId }, authorization));
          this.outboundPublishFailures.delete(failureKey);
          this.reportPublishDiagnostic({ phase: 'publish', status: 'ok' });
        } catch (error) {
          publicationFailure = error;
          const code = safeAssetDiagnosticCode(error);
          const httpStatus = safeAssetDiagnosticHttpStatus(error);
          const transport = safeAssetDiagnosticTransport(error);
          if (!isRetryableOutboundPublishError(error)) {
            this.reportPublishDiagnostic({ phase: 'publish', status: 'failure', code, ...httpStatus, ...transport });
          } else {
            this.reportPublishDiagnostic({ phase: 'publish', status: 'retryable_failure', code, ...httpStatus, ...transport });
          }
          const attempts = (failure?.attempts ?? 0) + 1;
          const delayMs = Math.min(
            OUTBOUND_PUBLISH_RETRY_MAX_MS,
            OUTBOUND_PUBLISH_RETRY_BASE_MS * (2 ** Math.min(attempts - 1, 4)),
          );
          this.outboundPublishFailures.delete(failureKey);
          this.outboundPublishFailures.set(failureKey, { attempts, retryAfterMs: now + delayMs });
          while (this.outboundPublishFailures.size > OUTBOUND_PUBLISH_FAILURE_LIMIT) {
            const oldest = this.outboundPublishFailures.keys().next().value;
            if (typeof oldest !== 'string') break;
            this.outboundPublishFailures.delete(oldest);
          }
          if (isBatchScopedOutboundPublishError(error)) {
            batchFailure = error;
            break;
          }
          // One stale or malformed historical attachment must not prevent a
          // newer image/document in the same thread result from being sent.
          // The failed asset remains under bounded backoff and the loop keeps
          // walking the independently authenticated candidates.
        }
      }
      if (batchFailure && isAuthorizationBatchFailure(batchFailure)) {
        this.reportPublishDiagnostic({
          phase: 'result',
          status: isRetryableOutboundPublishError(batchFailure) ? 'retryable_failure' : 'failure',
          code: safeAssetDiagnosticCode(batchFailure),
          publishedCount: cards.length,
          recoveredCount: 0,
        });
        return cards.slice(0, 20);
      }
      let recovered: TaskAssetCardV1[] = [];
      try {
        recovered = await this.recoverOutboundCardsForThread(
          input,
          new Set(cards.map(card => card.assetId).filter((assetId): assetId is string => Boolean(assetId))),
          authorization,
        );
      } catch (error) {
        this.reportPublishDiagnostic({
          phase: 'result',
          status: isRetryableOutboundPublishError(error) ? 'retryable_failure' : 'failure',
          code: safeAssetDiagnosticCode(error),
          publishedCount: cards.length,
          recoveredCount: 0,
        });
        return cards.slice(0, 20);
      }
      const uniqueCards = [...new Map(
        cards
          .filter((card): card is TaskAssetCardV1 & { assetId: string } => Boolean(card.assetId))
          .map(card => [card.assetId, card] as const),
      ).values()];
      this.reportPublishDiagnostic({
        phase: 'result',
        status: publicationFailure ? (isRetryableOutboundPublishError(publicationFailure) ? 'retryable_failure' : 'failure') : 'ok',
        ...(publicationFailure ? {
          code: safeAssetDiagnosticCode(publicationFailure),
          ...safeAssetDiagnosticHttpStatus(publicationFailure),
          ...safeAssetDiagnosticTransport(publicationFailure),
        } : {}),
        publishedCount: uniqueCards.length,
        recoveredCount: recovered.length,
      });
      return [...uniqueCards, ...recovered].slice(0, 20);
    } finally {
      if (authorization) this.clearBrokerAuthorization(authorization);
    }
  }

  private reportPublishDiagnostic(diagnostic: HostAssetPublishDiagnosticV1): void {
    try {
      this.options.reportPublishDiagnostic?.(diagnostic);
    } catch {
      // Diagnostics must never affect the asset transfer path.
    }
  }

  private async openBrokerAuthorization(): Promise<AssetBrokerAuthorizationV1> {
    return {
      current: await this.options.authorization.getAuthorization(),
      refreshAttempted: false,
    };
  }

  private clearBrokerAuthorization(authorization: AssetBrokerAuthorizationV1): void {
    authorization.current.accessToken = '';
  }

  private async brokerRequestWithAuthorizationRefresh<T>(
    authorization: AssetBrokerAuthorizationV1,
    request: (snapshot: AnswerAuthorizationSnapshotV1) => Promise<T>,
  ): Promise<T> {
    try {
      return await request(authorization.current);
    } catch (error) {
      if (
        (error as { code?: unknown } | null)?.code !== 'ASSET_AUTHORIZATION_EXPIRED'
        || authorization.refreshAttempted
      ) throw error;
      authorization.refreshAttempted = true;
      const previous = authorization.current;
      let refreshed: AnswerAuthorizationSnapshotV1 | null = null;
      try {
        refreshed = await this.options.authorization.refreshAuthorization();
        authorization.current = refreshed;
      } finally {
        if (refreshed !== previous) previous.accessToken = '';
      }
      return request(authorization.current);
    }
  }

  private async recoverOutboundCardsForThread(input: {
    threadId: string;
    context: TerminalNetworkRouteContextV1;
  }, excludedAssetIds: ReadonlySet<string>, existingAuthorization: AssetBrokerAuthorizationV1 | null): Promise<TaskAssetCardV1[]> {
    const ledger = await this.readLedger();
    if (Object.keys(ledger.outbound ?? {}).length === 0) return [];
    const ownedAuthorization = existingAuthorization
      ? null
      : await this.openBrokerAuthorization();
    const auth = existingAuthorization?.current ?? ownedAuthorization!.current;
    try {
      const accountHash = createHash('sha256').update(auth.answerUserId, 'utf8').digest('hex');
      const now = (this.options.now ?? Date.now)();
      const cards: TaskAssetCardV1[] = [];
      let total = 0;
      for (const value of Object.values(ledger.outbound ?? {})) {
        const asset = value.remoteAsset;
        if (
          value.accountHash !== accountHash
          || excludedAssetIds.has(asset.assetId)
          || asset.state !== 'ready'
          || Number(asset.expiresAtMs) <= now
          || asset.binding.deviceId !== input.context.terminalId
          || asset.binding.threadId !== input.threadId
        ) continue;
        const size = parseSafeSize(value.sizeBytes);
        total += size;
        if (size > ASSET_MAX_FILE_BYTES || total > ASSET_MAX_TURN_BYTES) continue;
        const key = await this.unsealOutboundKey(value);
        try {
          cards.push(this.outboundCard(asset, key.toString('base64url'), asset.filename, input.context));
        } finally {
          key.fill(0);
        }
        if (cards.length >= 20) break;
      }
      return cards;
    } finally {
      if (ownedAuthorization) this.clearBrokerAuthorization(ownedAuthorization);
    }
  }

  private async publishDesktopFile(filePath: string, input: {
    threadId: string;
    turnId?: string | null;
    context: TerminalNetworkRouteContextV1;
    signal?: AbortSignal;
  }, authorization: AssetBrokerAuthorizationV1): Promise<TaskAssetCardV1> {
    const original = await fs.readFile(filePath);
    const prepared = prepareDesktopAssetImageV1(original, path.basename(filePath), inferMediaType(filePath));
    const plaintext = prepared.bytes;
    const plaintextSha256 = createHash('sha256').update(plaintext).digest('hex');
    const mediaType = prepared.mediaType;
    const filename = prepared.filename;
    try {
      const auth = authorization.current;
      const accountHash = createHash('sha256').update(auth.answerUserId, 'utf8').digest('hex');
      // A completed-turn push and a concurrent thread/read can discover the
      // same bytes before either upload is recorded. Serialize this exact reuse
      // scope, then recheck memory/ledger; preserve each caller's route/turn card.
      const releasePublish = await this.acquireOutboundPublish(JSON.stringify([
        accountHash, input.context.terminalId, input.threadId,
        plaintextSha256, String(plaintext.length), mediaType,
      ]));
      try {
        const reused = await this.findReusableOutbound(
          accountHash,
          plaintextSha256,
          String(plaintext.length),
          mediaType,
          input.threadId,
          input.context.terminalId,
        );
        if (reused) {
          const reusedKey = await this.unsealOutboundKey(reused);
          try {
            return this.outboundCard(
              reused.remoteAsset,
              reusedKey.toString('base64url'),
              filename,
              input.context,
              input.turnId,
            );
          }
          finally { reusedKey.fill(0); }
        }
        const idempotencyKey = createHash('sha256')
          .update(`${accountHash}\0${input.threadId}\0${input.turnId ?? ''}\0${plaintextSha256}`, 'utf8').digest('hex');
        const filenameCiphertext = this.options.routeCodec.protectAssetSecret!(
          input.context.routeSessionId,
          input.context.routeConnectionId,
          `asset-filename:${idempotencyKey}`,
          Buffer.from(filename, 'utf8').toString('base64url'),
        );
        const encryptedSize = 56 + plaintext.length + Math.max(1, Math.ceil(plaintext.length / (4 * 1024 * 1024))) * 32;
        const initiateInput = {
          direction: 'desktop_to_mobile',
          deviceId: input.context.terminalId,
          threadId: input.threadId,
          turnId: input.turnId ?? null,
          ownerRevision: input.context.ownershipRevision,
          filenameCiphertext,
          mediaTypeClass: previewKind(mediaType, filename),
          plaintextSize: String(plaintext.length),
          plaintextSha256,
          ciphertextSize: String(encryptedSize),
          idempotencyKey,
          // Always negotiate the resumable OSS path first. Answer may omit the
          // protocol only when it intentionally falls back to a legacy single
          // PUT grant. Without this field large desktop archives are sent down
          // the legacy route and can be rejected even though they are inside
          // the shared 60 MiB asset limit.
          transferProtocol: 's3-multipart-v1',
        };
        let grant = await this.brokerRequestWithAuthorizationRefresh(
          authorization,
          current => this.broker.initiateUpload(current.siteBaseURL, current.accessToken, initiateInput),
        );
        const encrypted = encryptAotfBytesV1({
          plaintext,
          assetId: grant.assetId,
          direction: 'desktop_to_mobile',
          mediaType,
        });
        try {
          let completedParts: Array<{ partNumber: number; etag: string }> | undefined;
          if (grant.transferProtocol === 's3-multipart-v1') {
            completedParts = await this.uploadMultipartDirectToOss({
              grant: grant as HostAssetUploadGrantV1 & {
                transferProtocol: 's3-multipart-v1';
                partSize: number;
                parts: Array<{ partNumber: number; uploadUrl: string; requiredHeaders: Record<string, string> }>;
              },
              accountHash,
              idempotencyKey,
              plaintextSha256,
              ciphertextSha256: encrypted.ciphertextSha256,
              ciphertext: encrypted.ciphertext,
              signal: input.signal,
            });
          } else {
            if (!grant.uploadUrl) throw hostAssetError('ASSET_BROKER_INVALID');
            const response = await this.fetchOssDirect(grant.uploadUrl, {
              method: 'PUT', headers: grant.requiredHeaders,
              body: encrypted.ciphertext as unknown as BodyInit,
              signal: boundedTransferSignal(input.signal), redirect: 'error',
            });
            if (!response.ok) throw hostAssetError('ASSET_UPLOAD_FAILED');
          }
          const completeInput = {
            completeToken: grant.completeToken,
            ciphertextSize: String(encrypted.ciphertext.length),
            ciphertextSha256: encrypted.ciphertextSha256,
            plaintextSize: String(plaintext.length),
            plaintextSha256,
            ...(completedParts ? { parts: completedParts } : {}),
          };
          const completed = await this.brokerRequestWithAuthorizationRefresh(
            authorization,
            current => this.broker.completeUpload(
              current.siteBaseURL,
              current.accessToken,
              grant.assetId,
              completeInput,
            ),
          );
          if (completedParts) await this.markMultipartReported(accountHash, idempotencyKey);
          const remoteAsset: RemoteAssetRefV1 = {
            schema: 'remote-asset-v1', assetId: grant.assetId, direction: 'desktop_to_mobile', filename, mediaType,
            sizeBytes: String(plaintext.length), plaintextSha256, ciphertextSizeBytes: String(encrypted.ciphertext.length),
            ciphertextSha256: encrypted.ciphertextSha256,
            encryption: { format: 'aotf-chunked-aes-256-gcm-v1', chunkSize: encrypted.chunkSize, wrappedKey: '' },
            previewKind: previewKind(mediaType, filename), createdAtMs: completed.createdAtMs, expiresAtMs: completed.expiresAtMs,
            binding: {
              deviceId: input.context.terminalId,
              threadId: input.threadId,
              turnId: input.turnId ?? null,
              ownerRevision: input.context.ownershipRevision,
            },
            state: 'ready',
          };
          const keyCiphertextBase64Url = await this.sealOutboundKey(accountHash, plaintextSha256, encrypted.key);
          const outboundEntry: NonNullable<AssetLedgerV1['outbound']>[string] = {
            accountHash,
            plaintextSha256,
            sizeBytes: String(plaintext.length),
            mediaType,
            keyCiphertextBase64Url,
            remoteAsset,
          };
          const outboundKey = outboundLedgerKey(outboundEntry);
          // The object is already complete at this point. Keep the wrapped key
          // in process before touching the local cache so a transient ledger
          // failure can never turn a successful one-time OSS upload into a
          // missing card or a second upload on the next thread.read.
          this.rememberOutbound(outboundKey, outboundEntry);
          try {
            await this.recordOutbound(outboundEntry);
          } catch {
            this.reportPublishDiagnostic({
              phase: 'publish',
              status: 'retryable_failure',
              code: 'ASSET_LEDGER_WRITE_FAILED',
            });
          }
          return this.outboundCard(remoteAsset, encrypted.key.toString('base64url'), filename, input.context, input.turnId);
        } finally {
          encrypted.key.fill(0);
          encrypted.ciphertext.fill(0);
        }
      } finally {
        releasePublish();
      }
    } finally {
      plaintext.fill(0);
      if (plaintext !== original) original.fill(0);
    }
  }

  private outboundCard(
    asset: RemoteAssetRefV1,
    keyBase64Url: string,
    filename: string,
    context: TerminalNetworkRouteContextV1,
    turnIdOverride?: string | null,
  ): TaskAssetCardV1 {
    const wrappedKey = this.options.routeCodec.protectAssetSecret!(
      context.routeSessionId, context.routeConnectionId,
      `asset-key:${asset.assetId}:desktop_to_mobile`, keyBase64Url,
    );
    const remoteAsset = { ...asset, filename, encryption: { ...asset.encryption, wrappedKey } };
    return {
      schema: 'task-asset-card-v1', artifactId: asset.assetId, assetId: asset.assetId,
      filename, mediaType: asset.mediaType, sizeBytes: asset.sizeBytes, previewKind: asset.previewKind,
      state: Number(asset.expiresAtMs) <= (this.options.now ?? Date.now)() ? 'expired' : asset.state,
      turnId: turnIdOverride === undefined ? asset.binding.turnId : turnIdOverride, remoteAsset,
    };
  }

  private async materialize(input: {
    asset: RemoteAssetRefV1;
    threadId: string;
    context: TerminalNetworkRouteContextV1;
    signal?: AbortSignal;
  }): Promise<LocalTurnAttachmentV1> {
    const { asset, context } = input;
    const now = (this.options.now ?? Date.now)();
    if (
      asset.direction !== 'mobile_to_desktop'
      || asset.state !== 'ready'
      || Number(asset.expiresAtMs) <= now
      || asset.binding.deviceId !== context.terminalId
      || asset.binding.threadId !== input.threadId
      || asset.binding.ownerRevision !== context.ownershipRevision
    ) throw hostAssetError(Number(asset.expiresAtMs) <= now ? 'ASSET_EXPIRED' : 'ASSET_BINDING_MISMATCH');

    const authorization = await this.openBrokerAuthorization();
    try {
      const auth = authorization.current;
      const accountHash = createHash('sha256').update(auth.answerUserId, 'utf8').digest('hex');
      const existing = await this.findReusable(accountHash, asset);
      if (existing) return attachment(asset, existing);
      const issueDownloadTicket = () => this.brokerRequestWithAuthorizationRefresh(
        authorization,
        current => this.broker.downloadTicket(current.siteBaseURL, current.accessToken, asset.assetId),
      );
      const ticket = await issueDownloadTicket();
      if (Number(ticket.expiresAtMs) <= now) throw hostAssetError('ASSET_EXPIRED');
      const directoryKey = createHash('sha256')
        .update(accountHash, 'utf8')
        .update('\0')
        .update(asset.assetId, 'utf8')
        .digest('hex')
        .slice(0, 32);
      const directory = this.options.turnAttachmentRoot
        ? path.join(this.materializedAssetRoot, directoryKey)
        : path.join(this.assetRoot, accountHash, safeSegment(asset.assetId));
      await fs.mkdir(directory, { recursive: true, mode: 0o700 });
      const ciphertextPart = path.join(directory, 'payload.aotf.part');
      const physicalFilename = safeTurnAttachmentFilename(asset);
      const plaintextPart = path.join(directory, `${physicalFilename}.part`);
      const finalPath = path.join(directory, physicalFilename);
      await fs.rm(plaintextPart, { force: true });
      const keyText = this.options.routeCodec.unprotectAssetSecret!(
        context.routeSessionId,
        context.routeConnectionId,
        `asset-key:${asset.assetId}:mobile_to_desktop`,
        asset.encryption.wrappedKey,
      );
      const key = decodeBase64Url32(keyText);
      let ciphertextReady = false;
      try {
        let lastDownloadError: unknown = hostAssetError('ASSET_DOWNLOAD_FAILED');
        for (let attempt = 0; attempt < 5; attempt++) {
          const currentTicket = attempt === 0
            ? ticket
            : await issueDownloadTicket();
          try {
            await downloadCiphertext(this.fetchOssDirect.bind(this) as typeof fetch, currentTicket.downloadUrl, currentTicket.requiredHeaders, ciphertextPart, {
              expectedSize: parseSafeSize(asset.ciphertextSizeBytes),
              expectedSha256: asset.ciphertextSha256,
              signal: input.signal,
            });
            ciphertextReady = true;
            break;
          } catch (error) {
            lastDownloadError = error;
            if (input.signal?.aborted || (error as { code?: string }).code === 'ASSET_INTEGRITY_FAILED') break;
          }
        }
        if (!ciphertextReady) throw lastDownloadError;
        await decryptAotfFileV1({
          ciphertextPath: ciphertextPart,
          plaintextPartPath: plaintextPart,
          assetId: asset.assetId,
          direction: asset.direction,
          mediaType: asset.mediaType,
          key,
          expectedChunkSize: asset.encryption.chunkSize,
          expectedPlaintextSize: parseSafeSize(asset.sizeBytes),
          expectedPlaintextSha256: asset.plaintextSha256,
        });
        await fs.rename(plaintextPart, finalPath);
        await this.record({
          accountHash,
          assetId: asset.assetId,
          plaintextSha256: asset.plaintextSha256,
          localPath: finalPath,
          expiresAtMs: asset.expiresAtMs,
          sizeBytes: asset.sizeBytes,
        });
        return attachment(asset, finalPath);
      } finally {
        key.fill(0);
        if (ciphertextReady) await fs.rm(ciphertextPart, { force: true }).catch(() => undefined);
        await fs.rm(plaintextPart, { force: true }).catch(() => undefined);
      }
    } finally {
      this.clearBrokerAuthorization(authorization);
    }
  }

  private async findReusable(accountHash: string, asset: RemoteAssetRefV1): Promise<string | null> {
    const ledger = await this.readLedger();
    const now = (this.options.now ?? Date.now)();
    for (const value of Object.values(ledger.entries)) {
      if (
        value.accountHash === accountHash
        && value.plaintextSha256 === asset.plaintextSha256
        && value.sizeBytes === asset.sizeBytes
        && Number(value.expiresAtMs) > now
        && this.isMaterializedPath(value.localPath)
      ) {
        const stat = await fs.stat(value.localPath).catch(() => null);
        if (stat?.isFile() && String(stat.size) === asset.sizeBytes) return value.localPath;
      }
    }
    return null;
  }

  private async acquireOutboundPublish(key: string): Promise<() => void> {
    const previous = this.outboundPublishTails.get(key) ?? Promise.resolve();
    let release!: () => void;
    const current = new Promise<void>(resolve => { release = resolve; });
    this.outboundPublishTails.set(key, current);
    await previous;
    return () => {
      if (this.outboundPublishTails.get(key) === current) this.outboundPublishTails.delete(key);
      release();
    };
  }

  private async findReusableOutbound(
    accountHash: string,
    sha256: string,
    sizeBytes: string,
    mediaType: string,
    threadId: string,
    terminalId: string,
  ) {
    const now = (this.options.now ?? Date.now)();
    const inMemory = [...this.outboundMemory.values()].find(value =>
      reusableOutboundMatches(value, {
        accountHash, sha256, sizeBytes, mediaType, threadId, terminalId, now,
      })
    );
    if (inMemory) return inMemory;
    const ledger = await this.readLedger();
    const persisted = Object.values(ledger.outbound ?? {}).find(value =>
      reusableOutboundMatches(value, {
        accountHash, sha256, sizeBytes, mediaType, threadId, terminalId, now,
      })
    ) ?? null;
    if (persisted) this.rememberOutbound(outboundLedgerKey(persisted), persisted);
    return persisted;
  }

  private rememberOutbound(
    key: string,
    entry: NonNullable<AssetLedgerV1['outbound']>[string],
  ): void {
    const now = (this.options.now ?? Date.now)();
    for (const [candidateKey, candidate] of this.outboundMemory) {
      if (Number(candidate.remoteAsset.expiresAtMs) <= now) this.outboundMemory.delete(candidateKey);
    }
    this.outboundMemory.delete(key);
    this.outboundMemory.set(key, entry);
    while (this.outboundMemory.size > OUTBOUND_MEMORY_LIMIT) {
      const oldest = this.outboundMemory.keys().next().value;
      if (typeof oldest !== 'string') break;
      this.outboundMemory.delete(oldest);
    }
  }

  private async recordOutbound(entry: NonNullable<AssetLedgerV1['outbound']>[string]): Promise<void> {
    await this.enqueueLedgerMutation(async () => {
      const ledger = await this.readLedger();
      ledger.outbound ??= {};
      ledger.outbound[outboundLedgerKey(entry)] = entry;
      await this.writeLedgerAtomically(ledger);
    });
  }

  private async uploadMultipartDirectToOss(input: {
    grant: HostAssetUploadGrantV1 & {
      transferProtocol: 's3-multipart-v1';
      partSize: number;
      parts: Array<{ partNumber: number; uploadUrl: string; requiredHeaders: Record<string, string> }>;
    };
    accountHash: string;
    idempotencyKey: string;
    plaintextSha256: string;
    ciphertextSha256: string;
    ciphertext: Buffer;
    signal?: AbortSignal;
  }): Promise<Array<{ partNumber: number; etag: string }>> {
    const { grant } = input;
    if (
      !Number.isSafeInteger(grant.partSize)
      || grant.partSize < 1
      || grant.parts.length < 1
      || grant.parts.length !== Math.ceil(input.ciphertext.length / grant.partSize)
    ) throw hostAssetError('ASSET_BROKER_INVALID');

    const key = multipartLedgerKey(input.accountHash, input.idempotencyKey);
    const multipartRoot = path.join(
      this.assetRoot,
      'multipart-outbound',
      safeSegment(grant.assetId),
      safeSegment(input.idempotencyKey),
    );
    await fs.mkdir(multipartRoot, { recursive: true, mode: 0o700 });
    const requestedParts: MultipartOutboundLedgerEntryV1['parts'] = {};
    for (const part of grant.parts) {
      const start = (part.partNumber - 1) * grant.partSize;
      const bytes = input.ciphertext.subarray(start, Math.min(start + grant.partSize, input.ciphertext.length));
      const localPath = path.join(multipartRoot, `part-${part.partNumber}.bin`);
      const ciphertextSha256 = createHash('sha256').update(bytes).digest('hex');
      await persistMultipartPartAtomically(localPath, bytes, ciphertextSha256);
      requestedParts[String(part.partNumber)] = {
        partNumber: part.partNumber,
        sizeBytes: String(bytes.length),
        ciphertextSha256,
        localPath,
        attempts: 0,
      };
    }
    let entry = await this.prepareMultipartLedger(key, {
      accountHash: input.accountHash,
      idempotencyKey: input.idempotencyKey,
      assetId: grant.assetId,
      plaintextSha256: input.plaintextSha256,
      ciphertextSha256: input.ciphertextSha256,
      ciphertextSizeBytes: String(input.ciphertext.length),
      partSize: grant.partSize,
      expiresAtMs: grant.expiresAtMs,
      status: 'authorized',
      parts: requestedParts,
    });

    for (const part of grant.parts) {
      const partKey = String(part.partNumber);
      if (entry.parts[partKey]?.etag) continue;
      const localPart = entry.parts[partKey];
      if (!localPart) throw hostAssetError('ASSET_LEDGER_INVALID');
      const body = await readVerifiedMultipartPart(localPart);
      let uploaded = false;
      for (let attempt = 0; attempt < MULTIPART_PART_RETRY_LIMIT; attempt++) {
        entry = await this.updateMultipartPart(key, part.partNumber, current => ({
          ...current,
          attempts: current.attempts + 1,
          lastErrorCode: undefined,
        }), 'uploading');
        try {
          const response = await this.fetchOssDirect(part.uploadUrl, {
            method: 'PUT',
            headers: part.requiredHeaders,
            body: body as unknown as BodyInit,
            signal: boundedTransferSignal(input.signal),
            redirect: 'error',
          });
          if (!response.ok) throw hostAssetError('ASSET_UPLOAD_FAILED');
          const etag = normalizeMultipartEtag(response.headers.get('etag'));
          entry = await this.updateMultipartPart(key, part.partNumber, current => ({
            ...current,
            etag,
            lastErrorCode: undefined,
          }), 'uploading');
          uploaded = true;
          break;
        } catch (error) {
          const code = safeAssetDiagnosticCode(error);
          entry = await this.updateMultipartPart(key, part.partNumber, current => ({
            ...current,
            lastErrorCode: code,
          }), 'uploading');
          if (input.signal?.aborted || attempt + 1 >= MULTIPART_PART_RETRY_LIMIT) throw error;
        }
      }
      if (!uploaded) throw hostAssetError('ASSET_UPLOAD_FAILED');
    }

    entry = await this.setMultipartStatus(key, 'uploaded');
    return Object.values(entry.parts)
      .sort((left, right) => left.partNumber - right.partNumber)
      .map(part => ({ partNumber: part.partNumber, etag: normalizeMultipartEtag(part.etag) }));
  }

  private async prepareMultipartLedger(
    key: string,
    requested: MultipartOutboundLedgerEntryV1,
  ): Promise<MultipartOutboundLedgerEntryV1> {
    let result = requested;
    await this.enqueueLedgerMutation(async () => {
      const ledger = await this.readLedger();
      ledger.multipartOutbound ??= {};
      const existing = ledger.multipartOutbound[key];
      result = existing
        && existing.assetId === requested.assetId
        && existing.plaintextSha256 === requested.plaintextSha256
        && existing.ciphertextSha256 === requested.ciphertextSha256
        && existing.ciphertextSizeBytes === requested.ciphertextSizeBytes
        && existing.partSize === requested.partSize
        && multipartPartsCompatible(existing.parts, requested.parts)
          ? existing
          : requested;
      ledger.multipartOutbound[key] = result;
      await this.writeLedgerAtomically(ledger);
    });
    return structuredClone(result);
  }

  private async updateMultipartPart(
    key: string,
    partNumber: number,
    update: (current: MultipartOutboundLedgerEntryV1['parts'][string]) => MultipartOutboundLedgerEntryV1['parts'][string],
    status: MultipartOutboundLedgerEntryV1['status'],
  ): Promise<MultipartOutboundLedgerEntryV1> {
    let result: MultipartOutboundLedgerEntryV1 | null = null;
    await this.enqueueLedgerMutation(async () => {
      const ledger = await this.readLedger();
      const entry = ledger.multipartOutbound?.[key];
      const part = entry?.parts[String(partNumber)];
      if (!entry || !part) throw hostAssetError('ASSET_LEDGER_INVALID');
      entry.parts[String(partNumber)] = update(part);
      entry.status = status;
      await this.writeLedgerAtomically(ledger);
      result = entry;
    });
    return structuredClone(result!);
  }

  private async setMultipartStatus(
    key: string,
    status: MultipartOutboundLedgerEntryV1['status'],
  ): Promise<MultipartOutboundLedgerEntryV1> {
    let result: MultipartOutboundLedgerEntryV1 | null = null;
    await this.enqueueLedgerMutation(async () => {
      const ledger = await this.readLedger();
      const entry = ledger.multipartOutbound?.[key];
      if (!entry) throw hostAssetError('ASSET_LEDGER_INVALID');
      entry.status = status;
      await this.writeLedgerAtomically(ledger);
      result = entry;
    });
    return structuredClone(result!);
  }

  private async markMultipartReported(accountHash: string, idempotencyKey: string): Promise<void> {
    const entry = await this.setMultipartStatus(multipartLedgerKey(accountHash, idempotencyKey), 'reported');
    const directories = new Set(Object.values(entry.parts).map(part => path.dirname(part.localPath)));
    for (const directory of directories) {
      await fs.rm(directory, { recursive: true, force: true }).catch(() => undefined);
    }
  }

  private async sealOutboundKey(accountHash: string, plaintextSha256: string, key: Buffer): Promise<string> {
    const vaultKey = await this.getLocalVaultKey();
    const nonce = randomBytes(12);
    const cipher = createCipheriv('aes-256-gcm', vaultKey, nonce);
    cipher.setAAD(Buffer.from(`host-asset-vault-v1|${accountHash}|${plaintextSha256}`, 'utf8'));
    return Buffer.concat([nonce, cipher.update(key), cipher.final(), cipher.getAuthTag()]).toString('base64url');
  }

  private async unsealOutboundKey(entry: NonNullable<AssetLedgerV1['outbound']>[string]): Promise<Buffer> {
    const payload = Buffer.from(entry.keyCiphertextBase64Url, 'base64url');
    if (payload.length !== 60) throw hostAssetError('ASSET_SECRET_INVALID');
    const vaultKey = await this.getLocalVaultKey();
    const decipher = createDecipheriv('aes-256-gcm', vaultKey, payload.subarray(0, 12));
    decipher.setAAD(Buffer.from(`host-asset-vault-v1|${entry.accountHash}|${entry.plaintextSha256}`, 'utf8'));
    decipher.setAuthTag(payload.subarray(44));
    try {
      const key = Buffer.concat([decipher.update(payload.subarray(12, 44)), decipher.final()]);
      if (key.length !== 32) throw hostAssetError('ASSET_SECRET_INVALID');
      return key;
    } catch {
      throw hostAssetError('ASSET_SECRET_INVALID');
    }
  }

  private async getLocalVaultKey(): Promise<Buffer> {
    if (this.localVaultKey) return this.localVaultKey;
    const keyPath = path.join(this.assetRoot, 'asset-vault.key');
    let key = await fs.readFile(keyPath).catch(() => null);
    if (!key) {
      const created = randomBytes(32);
      try {
        await fs.writeFile(keyPath, created, { flag: 'wx', mode: 0o600 });
        key = created;
      } catch (error) {
        created.fill(0);
        if ((error as NodeJS.ErrnoException).code !== 'EEXIST') throw error;
        key = await fs.readFile(keyPath);
      }
    }
    if (key.length !== 32) { key.fill(0); throw hostAssetError('ASSET_SECRET_INVALID'); }
    this.localVaultKey = Buffer.from(key);
    key.fill(0);
    return this.localVaultKey;
  }

  private async record(entry: AssetLedgerV1['entries'][string]): Promise<void> {
    await this.enqueueLedgerMutation(async () => {
      const ledger = await this.readLedger();
      ledger.entries[`${entry.accountHash}:${entry.assetId}`] = entry;
      await this.writeLedgerAtomically(ledger);
    });
  }

  private async enqueueLedgerMutation(mutation: () => Promise<void>): Promise<void> {
    const operation = this.ledgerTail.catch(() => undefined).then(mutation);
    this.ledgerTail = operation.then(() => undefined, () => undefined);
    await operation;
  }

  private async writeLedgerAtomically(ledger: AssetLedgerV1): Promise<void> {
    const part = `${this.ledgerPath}.part-${process.pid}-${randomBytes(8).toString('hex')}`;
    try {
      await fs.writeFile(part, JSON.stringify(ledger), { encoding: 'utf8', mode: 0o600 });
      await fs.rename(part, this.ledgerPath);
    } finally {
      await fs.rm(part, { force: true }).catch(() => undefined);
    }
  }

  private async cleanupExpired(): Promise<void> {
    const ledger = await this.readLedger();
    const now = (this.options.now ?? Date.now)();
    let changed = false;
    for (const [key, value] of Object.entries(ledger.entries)) {
      if (Number(value.expiresAtMs) > now) continue;
      delete ledger.entries[key];
      changed = true;
      await fs.rm(path.dirname(value.localPath), { recursive: true, force: true }).catch(() => undefined);
    }
    for (const [key, value] of Object.entries(ledger.outbound ?? {})) {
      if (Number(value.remoteAsset.expiresAtMs) > now) continue;
      delete ledger.outbound![key];
      changed = true;
    }
    for (const [key, value] of Object.entries(ledger.multipartOutbound ?? {})) {
      if (Number(value.expiresAtMs) > now) continue;
      delete ledger.multipartOutbound![key];
      changed = true;
    }
    if (changed) await this.writeLedgerAtomically(ledger);
  }

  private async readLedger(): Promise<AssetLedgerV1> {
    try {
      const value = JSON.parse(await fs.readFile(this.ledgerPath, 'utf8')) as AssetLedgerV1;
      if (value?.schemaVersion === 1 && value.entries && typeof value.entries === 'object') return value;
    } catch {}
    return { schemaVersion: 1, entries: {}, outbound: {}, multipartOutbound: {} };
  }

  private get assetRoot(): string { return path.join(this.options.dataDir, 'assets-v1'); }
  private get materializedAssetRoot(): string {
    return path.resolve(this.options.turnAttachmentRoot ?? this.assetRoot);
  }
  private isMaterializedPath(candidate: string): boolean {
    const relative = path.relative(this.materializedAssetRoot, path.resolve(candidate));
    return relative !== '' && !relative.startsWith(`..${path.sep}`) && relative !== '..' && !path.isAbsolute(relative);
  }
  private get ledgerPath(): string { return path.join(this.assetRoot, 'mapping-ledger.json'); }
}

interface DiscoveredDesktopAssetV1 {
  filePath: string;
  turnId: string | null;
}

interface AssetBrokerAuthorizationV1 {
  current: AnswerAuthorizationSnapshotV1;
  refreshAttempted: boolean;
}

function outboundLedgerKey(
  entry: Pick<
    NonNullable<AssetLedgerV1['outbound']>[string],
    'accountHash' | 'plaintextSha256' | 'remoteAsset'
  >,
): string {
  return `${entry.accountHash}:${entry.remoteAsset.binding.threadId}:${entry.plaintextSha256}`;
}

function multipartLedgerKey(accountHash: string, idempotencyKey: string): string {
  return `${accountHash}:${idempotencyKey}`;
}

function normalizeMultipartEtag(value: string | undefined | null): string {
  const etag = value?.trim() ?? '';
  if (!etag || etag.length > 256 || /[\r\n\0]/.test(etag)) {
    throw hostAssetError('ASSET_UPLOAD_ETAG_MISSING');
  }
  return etag;
}

function multipartPartsCompatible(
  existing: MultipartOutboundLedgerEntryV1['parts'],
  requested: MultipartOutboundLedgerEntryV1['parts'],
): boolean {
  const keys = Object.keys(requested);
  return keys.length === Object.keys(existing).length && keys.every(key => {
    const left = existing[key];
    const right = requested[key];
    return Boolean(
      left
      && right
      && left.partNumber === right.partNumber
      && left.sizeBytes === right.sizeBytes
      && left.ciphertextSha256 === right.ciphertextSha256
      && left.localPath === right.localPath,
    );
  });
}

async function persistMultipartPartAtomically(
  destination: string,
  bytes: Buffer,
  expectedSha256: string,
): Promise<void> {
  const existing = await fs.lstat(destination).catch(() => null);
  if (existing?.isFile() && !existing.isSymbolicLink() && String(existing.size) === String(bytes.length)) {
    const current = await fs.readFile(destination);
    if (createHash('sha256').update(current).digest('hex') === expectedSha256) return;
  }
  const temporary = `${destination}.part-${process.pid}-${randomBytes(8).toString('hex')}`;
  let handle: Awaited<ReturnType<typeof fs.open>> | null = null;
  try {
    handle = await fs.open(temporary, 'wx', 0o600);
    await handle.writeFile(bytes);
    await handle.sync();
    await handle.close();
    handle = null;
    await fs.rm(destination, { force: true });
    await fs.rename(temporary, destination);
  } finally {
    if (handle) await handle.close().catch(() => undefined);
    await fs.rm(temporary, { force: true }).catch(() => undefined);
  }
}

async function readVerifiedMultipartPart(
  part: MultipartOutboundLedgerEntryV1['parts'][string],
): Promise<Buffer> {
  const state = await fs.lstat(part.localPath).catch(() => null);
  if (!state?.isFile() || state.isSymbolicLink() || String(state.size) !== part.sizeBytes) {
    throw hostAssetError('ASSET_LEDGER_INVALID');
  }
  const bytes = await fs.readFile(part.localPath);
  if (createHash('sha256').update(bytes).digest('hex') !== part.ciphertextSha256) {
    throw hostAssetError('ASSET_LEDGER_INVALID');
  }
  return bytes;
}

function reusableOutboundMatches(
  value: NonNullable<AssetLedgerV1['outbound']>[string],
  expected: {
    accountHash: string;
    sha256: string;
    sizeBytes: string;
    mediaType: string;
    threadId: string;
    terminalId: string;
    now: number;
  },
): boolean {
  return value.accountHash === expected.accountHash
    && value.plaintextSha256 === expected.sha256
    && value.sizeBytes === expected.sizeBytes
    && value.mediaType === expected.mediaType
    && value.remoteAsset.binding.threadId === expected.threadId
    && value.remoteAsset.binding.deviceId === expected.terminalId
    && typeof value.keyCiphertextBase64Url === 'string'
    && value.remoteAsset.state === 'ready'
    && Number(value.remoteAsset.expiresAtMs) > expected.now;
}

function boundedTransferSignal(parent?: AbortSignal): AbortSignal {
  const timeout = AbortSignal.timeout(ASSET_TRANSFER_TIMEOUT_MS);
  return parent
    ? (AbortSignal as typeof AbortSignal & { any(signals: AbortSignal[]): AbortSignal }).any([parent, timeout])
    : timeout;
}

async function downloadCiphertext(
  fetchImpl: typeof fetch,
  url: string,
  headers: Record<string, string>,
  destination: string,
  expected: { expectedSize: number; expectedSha256: string; signal?: AbortSignal },
): Promise<void> {
  let existingSize = (await fs.stat(destination).catch(() => null))?.size ?? 0;
  if (!Number.isSafeInteger(existingSize) || existingSize < 0 || existingSize > expected.expectedSize) {
    await fs.rm(destination, { force: true }).catch(() => undefined);
    existingSize = 0;
  }
  const requestHeaders = { ...headers };
  if (existingSize > 0) requestHeaders.Range = `bytes=${existingSize}-`;
  const response = await fetchImpl(url, { method: 'GET', headers: requestHeaders, signal: boundedTransferSignal(expected.signal), redirect: 'error' });
  if (!response.ok || !response.body) throw hostAssetError('ASSET_DOWNLOAD_FAILED');
  let append = existingSize > 0 && response.status === 206;
  if (existingSize > 0 && response.status === 200) {
    existingSize = 0;
    append = false;
  } else if (existingSize > 0) {
    const range = response.headers.get('content-range') ?? '';
    const match = range.match(/^bytes (\d+)-(\d+)\/(\d+)$/);
    if (!match || Number(match[1]) !== existingSize || Number(match[2]) !== expected.expectedSize - 1 || Number(match[3]) !== expected.expectedSize) {
      throw hostAssetError('ASSET_INTEGRITY_FAILED');
    }
  } else if (response.status !== 200) {
    throw hostAssetError('ASSET_DOWNLOAD_FAILED');
  }
  const file = await fs.open(destination, append ? 'a' : 'w', 0o600);
  let size = existingSize;
  try {
    for await (const raw of response.body as any) {
      const chunk = Buffer.from(raw);
      size += chunk.length;
      if (size > expected.expectedSize) throw hostAssetError('ASSET_INTEGRITY_FAILED');
      await file.write(chunk);
    }
    await file.sync();
  } finally {
    await file.close();
  }
  if (size !== expected.expectedSize) throw hostAssetError('ASSET_DOWNLOAD_FAILED');
  const payload = await fs.readFile(destination);
  if (createHash('sha256').update(payload).digest('hex') !== expected.expectedSha256) {
    await fs.rm(destination, { force: true }).catch(() => undefined);
    throw hostAssetError('ASSET_INTEGRITY_FAILED');
  }
}

function attachment(asset: RemoteAssetRefV1, localPath: string): LocalTurnAttachmentV1 {
  return {
    uploadId: asset.assetId,
    filename: asset.filename,
    contentType: asset.mediaType,
    sizeBytes: asset.sizeBytes,
    sha256: asset.plaintextSha256,
    localPath,
  };
}

function decodeBase64Url32(value: string): Buffer {
  if (!/^[A-Za-z0-9_-]{43}$/.test(value)) throw hostAssetError('ASSET_SECRET_INVALID');
  const result = Buffer.from(value, 'base64url');
  if (result.length !== 32) throw hostAssetError('ASSET_SECRET_INVALID');
  return result;
}

function parseSafeSize(value: string): number {
  const parsed = Number(value);
  if (!Number.isSafeInteger(parsed) || parsed < 0) throw hostAssetError('ASSET_INTEGRITY_FAILED');
  return parsed;
}

function safeSegment(value: string): string {
  return value.replace(/[^A-Za-z0-9_-]/g, '_').slice(0, 128) || 'asset';
}

function safeFilename(value: string): string {
  return value.replace(/[\\/:*?"<>|\u0000-\u001f]/g, '_').replace(/[. ]+$/g, '').slice(0, 180) || 'file';
}

function safeTurnAttachmentFilename(asset: RemoteAssetRefV1): string {
  // Keep the physical path ASCII-only. The official 820/825 composer retains
  // the original filename as the display label, while the agent may later use
  // cmd.exe to read localPath. cmd's active code page cannot reliably address
  // a Unicode filename even under danger-full-access, so a Chinese attachment
  // could be visible in the composer yet fail with "path not found".
  const extension = path.extname(safeFilename(asset.filename));
  const asciiExtension = /^\.[A-Za-z0-9]{1,16}$/.test(extension)
    ? extension.toLowerCase()
    : '';
  return `attachment-${asset.plaintextSha256.slice(0, 16)}${asciiExtension}`;
}

async function materializeInlineGeneratedImages(
  value: unknown,
  outputRoot: string,
): Promise<DiscoveredDesktopAssetV1[]> {
  const payloads: Array<{ payload: string; turnId: string | null }> = [];
  const visited = new Set<object>();
  const visit = (entry: unknown): void => {
    if (payloads.length >= MAX_INLINE_GENERATED_IMAGES_PER_RESULT || !entry || typeof entry !== 'object') return;
    if (visited.has(entry)) return;
    visited.add(entry);
    if (Array.isArray(entry)) {
      for (const item of entry) visit(item);
      return;
    }
    const record = entry as Record<string, unknown>;
    if (
      (
        record.type === 'image_generation_call'
        || (record.type === 'image_generation_end' && record.status === 'completed')
      )
      && typeof record.result === 'string'
      && record.result.trim()
    ) payloads.push({ payload: record.result, turnId: inlineGeneratedImageTurnId(record) });
    for (const child of Object.values(record)) visit(child);
  };
  visit(value);
  if (payloads.length === 0) return [];

  await fs.mkdir(outputRoot, { recursive: true, mode: 0o700 });
  const results: DiscoveredDesktopAssetV1[] = [];
  for (const { payload, turnId } of payloads) {
    const decoded = decodeInlineGeneratedImage(payload);
    if (!decoded) continue;
    const digest = createHash('sha256').update(decoded.bytes).digest('hex');
    const outputPath = path.join(outputRoot, `generated-${digest}.${decoded.extension}`);
    const temporaryPath = `${outputPath}.${process.pid}.${randomBytes(8).toString('hex')}.part`;
    try {
      const current = await fs.stat(outputPath).catch(() => null);
      if (!current?.isFile() || current.size !== decoded.bytes.length) {
        await fs.writeFile(temporaryPath, decoded.bytes, { flag: 'wx', mode: 0o600 });
        await fs.rename(temporaryPath, outputPath);
      }
      results.push({ filePath: outputPath, turnId });
    } finally {
      decoded.bytes.fill(0);
      await fs.rm(temporaryPath, { force: true }).catch(() => undefined);
    }
  }
  return results;
}

function inlineGeneratedImageTurnId(record: Record<string, unknown>): string | null {
  const metadata = record.internal_chat_message_metadata_passthrough;
  if (metadata && typeof metadata === 'object' && !Array.isArray(metadata)) {
    const value = (metadata as Record<string, unknown>).turn_id;
    if (typeof value === 'string' && value.trim()) return value;
  }
  for (const value of [record.turnId, record.turn_id]) {
    if (typeof value === 'string' && value.trim()) return value;
  }
  return null;
}

function decodeInlineGeneratedImage(value: string): {
  bytes: Buffer;
  extension: 'png' | 'jpg' | 'gif' | 'webp';
} | null {
  const raw = value
    .trim()
    .replace(/^data:image\/(?:png|jpe?g|gif|webp);base64,/i, '')
    .replace(/\s+/g, '');
  if (
    raw.length === 0
    || raw.length > MAX_INLINE_GENERATED_IMAGE_BASE64_CHARS
    || raw.length % 4 === 1
    || !/^[A-Za-z0-9+/]+={0,2}$/.test(raw)
  ) return null;
  const normalized = raw + '='.repeat((4 - raw.length % 4) % 4);
  const bytes = Buffer.from(normalized, 'base64');
  if (
    bytes.length === 0
    || bytes.length > MAX_INLINE_GENERATED_IMAGE_BYTES
    || bytes.toString('base64').replace(/=+$/g, '') !== raw.replace(/=+$/g, '')
  ) {
    bytes.fill(0);
    return null;
  }
  const extension = inlineGeneratedImageExtension(bytes);
  if (!extension) {
    bytes.fill(0);
    return null;
  }
  return { bytes, extension };
}

function inlineGeneratedImageExtension(bytes: Buffer): 'png' | 'jpg' | 'gif' | 'webp' | null {
  if (bytes.length >= 8 && bytes.subarray(0, 8).equals(Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]))) return 'png';
  if (bytes.length >= 3 && bytes[0] === 0xff && bytes[1] === 0xd8 && bytes[2] === 0xff) return 'jpg';
  if (bytes.length >= 6 && /^GIF8[79]a$/.test(bytes.subarray(0, 6).toString('ascii'))) return 'gif';
  if (bytes.length >= 12 && bytes.subarray(0, 4).toString('ascii') === 'RIFF' && bytes.subarray(8, 12).toString('ascii') === 'WEBP') return 'webp';
  return null;
}

async function discoverSafeDesktopFiles(
  value: unknown,
  workspaceRoot?: string,
  trustedOutputRoots: readonly string[] = [],
  runtimeCandidates: ReadonlyMap<string, RuntimeAssetCandidateMetadataV1> = new Map(),
): Promise<string[]> {
  const roots = (
    await Promise.all(
      [workspaceRoot, ...trustedOutputRoots]
        .filter((entry): entry is string => Boolean(entry))
        .map(entry => fs.realpath(entry).catch(() => null)),
    )
  ).filter((entry): entry is string => Boolean(entry));
  const candidates = new Set<string>();
  const visit = (entry: unknown, key = ''): void => {
    if (typeof entry === 'string') {
      if (/^(?:localPath|filePath|outputPath|path|saved_path)$/i.test(key) && path.isAbsolute(entry)) candidates.add(entry);
      for (const match of entry.matchAll(/(?:`|\(|\[)([A-Za-z]:[\\/][^`\r\n)\]]+)(?:`|\)|\])/g)) candidates.add(match[1]);
      for (const match of entry.matchAll(/file:\/\/\/[A-Za-z]:\/[^)\]\r\n]+/g)) {
        try { candidates.add(fileURLToPath(match[0])); } catch { /* Ignore malformed file URLs. */ }
      }
      for (const match of entry.matchAll(/sandbox:\/([^)\]\r\n]+)/g)) {
        try {
          const decoded = decodeURIComponent(match[1]).replaceAll('/', path.sep);
          if (path.isAbsolute(decoded) || path.win32.isAbsolute(decoded)) {
            candidates.add(decoded);
          } else {
            for (const root of roots) candidates.add(path.resolve(root, decoded));
          }
        } catch { /* Ignore malformed sandbox URLs. */ }
      }
      return;
    }
    if (!entry || typeof entry !== 'object') return;
    if (Array.isArray(entry)) { for (const item of entry) visit(item); return; }
    for (const [childKey, child] of Object.entries(entry as Record<string, unknown>)) visit(child, childKey);
  };
  visit(value);
  const result: string[] = [];
  for (const candidate of candidates) {
    const canonical = await fs.realpath(candidate).catch(() => null);
    if (!canonical) continue;
    const insideTrustedRoot = roots.some(root => pathInsideCanonicalRoot(root, canonical));
    const runtimeAuthorityRoot = runtimeCandidates.get(canonical)?.authorityRoot ?? null;
    const insideRuntimeAuthority = runtimeAuthorityRoot !== null
      && pathInsideCanonicalRoot(runtimeAuthorityRoot, canonical);
    if (!insideTrustedRoot && !insideRuntimeAuthority) continue;
    const state = await fs.stat(canonical).catch(() => null);
    if (state?.isFile()) result.push(canonical);
  }
  return result;
}

type RuntimeAssetCandidateMetadataV1 = {
  turnId: string | null;
  authorityRoot: string | null;
};

async function runtimeAssetCandidateMetadataMap(
  value: unknown,
): Promise<Map<string, RuntimeAssetCandidateMetadataV1>> {
  const result = new Map<string, RuntimeAssetCandidateMetadataV1>();
  if (!value || typeof value !== 'object' || Array.isArray(value)) return result;
  const candidates = (value as Record<string, unknown>).assetCandidates;
  if (!Array.isArray(candidates) || candidates.length > 20) return result;
  for (const candidate of candidates) {
    if (!candidate || typeof candidate !== 'object' || Array.isArray(candidate)) continue;
    const record = candidate as Record<string, unknown>;
    const keys = Object.keys(record).sort();
    if (
      keys.some(key => !['authorityRoot', 'localPath', 'turnId'].includes(key))
      || !keys.includes('localPath')
      || typeof record.localPath !== 'string'
      || !path.isAbsolute(record.localPath)
    ) continue;
    let turnId: string | null = null;
    if (record.turnId !== undefined && record.turnId !== null) {
      if (
        typeof record.turnId !== 'string'
        || Buffer.byteLength(record.turnId, 'utf8') < 1
        || Buffer.byteLength(record.turnId, 'utf8') > 1024
      ) continue;
      turnId = record.turnId;
    }
    const canonical = await fs.realpath(record.localPath).catch(() => null);
    if (!canonical) continue;
    let authorityRoot: string | null = null;
    if (record.authorityRoot !== undefined) {
      if (
        typeof record.authorityRoot !== 'string'
        || !path.isAbsolute(record.authorityRoot)
        || Buffer.byteLength(record.authorityRoot, 'utf8') > 4096
      ) continue;
      const canonicalRoot = await fs.realpath(record.authorityRoot).catch(() => null);
      if (!canonicalRoot || path.dirname(canonicalRoot) === canonicalRoot) continue;
      const rootState = await fs.stat(canonicalRoot).catch(() => null);
      if (!rootState?.isDirectory() || !pathInsideCanonicalRoot(canonicalRoot, canonical)) continue;
      authorityRoot = canonicalRoot;
    }
    result.set(canonical, { turnId, authorityRoot });
  }
  return result;
}

function pathInsideCanonicalRoot(root: string, candidate: string): boolean {
  const relativePath = path.relative(root, candidate);
  return Boolean(relativePath)
    && relativePath !== '..'
    && !relativePath.startsWith(`..${path.sep}`)
    && !path.isAbsolute(relativePath);
}

function inferMediaType(filePath: string): string {
  const extension = path.extname(filePath).toLowerCase();
  return ({
    '.png': 'image/png', '.jpg': 'image/jpeg', '.jpeg': 'image/jpeg', '.gif': 'image/gif', '.webp': 'image/webp',
    '.svg': 'image/svg+xml',
    '.html': 'text/html', '.htm': 'text/html', '.css': 'text/css', '.js': 'application/javascript',
    '.pdf': 'application/pdf', '.txt': 'text/plain', '.md': 'text/markdown', '.json': 'application/json',
    '.csv': 'text/csv', '.xml': 'application/xml', '.zip': 'application/zip',
    '.rar': 'application/vnd.rar',
  } as Record<string, string>)[extension] ?? 'application/octet-stream';
}

function previewKind(mediaType: string, filename: string): RemoteAssetRefV1['previewKind'] {
  const extension = path.extname(filename).toLowerCase();
  if (mediaType.startsWith('image/')) return 'image';
  if (mediaType === 'application/pdf') return 'pdf';
  if (extension === '.md' || mediaType === 'text/markdown') return 'document';
  if (mediaType.startsWith('text/') || ['.json', '.xml', '.csv'].includes(extension)) return 'text';
  if (['.doc', '.docx', '.xls', '.xlsx', '.ppt', '.pptx'].includes(extension)) return 'document';
  return 'file';
}

function hostAssetError(code: string): Error {
  return Object.assign(new Error(code), { code });
}

function safeAssetDiagnosticCode(error: unknown): string {
  const code = (error as { code?: unknown } | null)?.code;
  return typeof code === 'string' && /^[A-Z][A-Z0-9_]{0,63}$/.test(code)
    ? code
    : 'ASSET_UNKNOWN_FAILURE';
}

function safeAssetDiagnosticHttpStatus(error: unknown): { httpStatus?: number } {
  const status = (error as { httpStatus?: unknown } | null)?.httpStatus;
  return Number.isInteger(status) && Number(status) >= 100 && Number(status) <= 599
    ? { httpStatus: Number(status) }
    : {};
}

function safeAssetDiagnosticTransport(error: unknown): { transportCode?: string } {
  const code = (error as { transportCode?: unknown } | null)?.transportCode;
  return typeof code === 'string' && [
    'UND_ERR_CONNECT_TIMEOUT', 'ECONNREFUSED', 'ENETUNREACH', 'EHOSTUNREACH',
    'ENOTFOUND', 'EAI_AGAIN', 'ETIMEDOUT',
  ].includes(code) ? { transportCode: code } : {};
}

function isAssetAuthorizationFailure(error: unknown): boolean {
  const code = (error as { code?: unknown } | null)?.code;
  return code === 'ASSET_AUTHORIZATION_EXPIRED'
    || typeof code === 'string' && code.startsWith('AUTHORIZATION_');
}

function isRetryableOutboundPublishError(error: unknown): boolean {
  const code = (error as { code?: unknown } | null)?.code;
  return code === 'ASSET_BROKER_UNAVAILABLE' || code === 'ASSET_UPLOAD_FAILED';
}

function isAuthorizationBatchFailure(error: unknown): boolean {
  const code = (error as { code?: unknown } | null)?.code;
  return code === 'ASSET_AUTHORIZATION_EXPIRED'
    || typeof code === 'string' && code.startsWith('AUTHORIZATION_');
}

function isBatchScopedOutboundPublishError(error: unknown): boolean {
  return safeAssetDiagnosticCode(error) === 'ASSET_BROKER_UNAVAILABLE'
    || isAuthorizationBatchFailure(error);
}
