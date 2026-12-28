import { randomUUID } from 'node:crypto';
import {
  TeamVisualReviewScopeSchema, TeamVisualReviewOpenResponseSchema, TeamVisualReviewReceiptResponseSchema,
  TeamVisualReviewImageAccessResponseSchema, TeamVisualReviewRemoteAssetSchema, type TeamVisualReviewCandidate, type TeamVisualReviewScope,
  type TeamVisualReviewOpen, type TeamVisualReviewReceipt, type RemoteAssetRefV1,
} from '@codex-mobile/protocol';
import { TeamVisualSourceClient, type TeamVisualCapturedSource } from './team-visual-source-client.js';
import type { DesktopRuntimeIpcAdapter } from './desktop-runtime-ipc-adapter.js';
import type { AnswerAuthorizationIpcClient, AnswerAuthorizationSnapshotV1 } from './answer-authorization-ipc-client.js';
import type { HostTeamVisualOriginalPublisherV1 } from '../assets/team-visual-original-publisher.js';
import type { TeamVisualReviewDispatchV1, TeamVisualReviewServicePortV1 } from './team-visual-review-dispatch.js';
import { TerminalRouteError, type TerminalCapturedRouteV1 } from './terminal-route-registry.js';
import type { TeamVisualDecisionDispatchV1 } from './team-visual-decision-dispatch.js';
import type { TeamVisualDecisionReviewCaptureV1 } from './team-visual-decision-service.js';

interface Directory {
  key: string; scope: Readonly<TeamVisualReviewScope>; route: TerminalCapturedRouteV1;
  hostCheck(): void; source: TeamVisualSourceClient; authorization?: Readonly<AnswerAuthorizationSnapshotV1>;
  selected: Map<string, { candidate: Readonly<TeamVisualReviewCandidate>; fingerprint: string }>;
  expiresAtMs: number; closed: boolean; abort: AbortController; tail: Promise<unknown>;
  current?: TeamVisualReviewDispatchV1; prepared?: Readonly<TeamVisualCapturedSource>;
  reviewId?: string; presentationId?: string; openCommand?: string; open?: TeamVisualReviewOpen;
  receipt?: TeamVisualReviewReceipt;
  metadataOnly: boolean; originalFailed: boolean;
  cleanup?: Promise<void>;
  assets: Map<string, RemoteAssetRefV1>; uploads: Set<string>; observation?: string;
  detachRoute(): void;
}
interface OpenRecord { raw: string; directory: Directory }
function fail(code = 'TEAM_VISUAL_REVIEW_STALE'): never { throw new TerminalRouteError(code); }
function sameAuthorization(a: Readonly<AnswerAuthorizationSnapshotV1>, b: Readonly<AnswerAuthorizationSnapshotV1>): boolean {
  return a.siteBaseURL === b.siteBaseURL && a.accessToken === b.accessToken
    && a.answerUserId === b.answerUserId && a.authGeneration === b.authGeneration;
}

/** Five dedicated UI actions. Retained source/receipt state is scoped to the
 * original authenticated route, runtime generation, account and thread. No
 * filesystem selector, general model tool, approval or signing API is exposed. */
export class HostTeamVisualReviewServiceV1 implements TeamVisualReviewServicePortV1 {
  private readonly directories = new Map<string, Directory>();
  private readonly sessions = new Map<string, Directory>();
  private readonly opens = new Map<string, OpenRecord>();
  private timer?: ReturnType<typeof setInterval>;
  constructor(private readonly options: {
    runtime: Pick<DesktopRuntimeIpcAdapter, 'call'>;
    authorization: Pick<AnswerAuthorizationIpcClient, 'getAuthorization'>;
    publisher: Pick<HostTeamVisualOriginalPublisherV1, 'publish'>;
    now?(): number;
  }) {}
  private now(): number { return this.options.now?.() ?? Date.now(); }
  private key(input: Pick<TeamVisualReviewDispatchV1, 'route'>, scope: TeamVisualReviewScope): string {
    return JSON.stringify([input.route.registration, scope]);
  }
  private check(d: Directory): void {
    d.hostCheck(); d.route.assertCurrent();
    if (d.closed || d.abort.signal.aborted || this.now() >= d.expiresAtMs) fail();
    d.source.assertCurrent();
  }
  private async auth(d: Directory, input: TeamVisualReviewDispatchV1): Promise<void> {
    this.check(d); input.assertCurrent();
    const current = await this.options.authorization.getAuthorization();
    this.check(d); input.assertCurrent();
    if (!d.authorization) d.authorization = Object.freeze({ ...current });
    else if (!sameAuthorization(d.authorization, current)) {
      this.dispose(d); fail('AUTHORIZATION_CHANGED');
    }
  }
  private create(input: TeamVisualReviewDispatchV1, scope: TeamVisualReviewScope, key: string): Directory {
    if (this.directories.size >= 4) fail('CAPABILITY_UNAVAILABLE');
    let d: Directory;
    const source = new TeamVisualSourceClient({ scope,
      assertCurrent: () => { input.assertLifetime(); if (d?.closed) fail(); },
      assertCleanupCurrent: input.assertHostCurrent,
      now: () => this.now(),
      call: (method, params) => {
        if (method === 'team.visual_source.close') {
          input.assertHostCurrent(); return this.options.runtime.call(method, params, 5000);
        }
        const call = d.current; if (!call) fail();
        call.assertCurrent();
        return this.options.runtime.call(method, params, Math.max(1, Math.min(120000, Number(call.context.deadlineAtMs) - this.now())));
      },
    });
    const onAbort = () => this.dispose(d);
    d = { key, scope: source.scope, route: input.route, hostCheck: input.assertHostCurrent, source,
      selected: new Map(), expiresAtMs: this.now() + 300000, closed: false, abort: new AbortController(),
      metadataOnly: input.metadataReviewReady === true, originalFailed: false,
      tail: Promise.resolve(), assets: new Map(), uploads: new Set(),
      detachRoute: () => input.route.signal.removeEventListener('abort', onAbort) };
    input.route.signal.addEventListener('abort', onAbort, { once: true });
    if (input.route.signal.aborted) { this.dispose(d); fail(); }
    this.directories.set(key, d);
    this.timer ??= setInterval(() => this.sweep(), 1000); this.timer.unref?.();
    return d;
  }
  private sweep(): void {
    for (const d of this.directories.values()) {
      try { this.check(d); } catch { this.dispose(d); }
    }
    // Command tombstones last for the original route, including an explicit
    // close. A new connection can never revive a closed open command.
    for (const [key, item] of this.opens) {
      try { item.directory.route.assertCurrent(); item.directory.hostCheck(); }
      catch { this.opens.delete(key); if (item.directory.reviewId) this.sessions.delete(item.directory.reviewId); }
    }
    if (!this.directories.size && !this.opens.size && this.timer) { clearInterval(this.timer); this.timer = undefined; }
  }
  private dispose(d: Directory): void {
    if (d.closed) return;
    d.closed = true; d.abort.abort(); d.detachRoute();
    if (this.directories.get(d.key) === d) this.directories.delete(d.key);
    d.selected.clear(); d.assets.clear(); d.uploads.clear();
    d.authorization = undefined; d.prepared = undefined;
    // Only a fixed close for the original private source lease survives route
    // cancellation; it cannot read bytes, refresh a challenge or create proof.
    d.cleanup = d.source.close();
    void d.cleanup.catch(() => undefined);
  }
  close(): void {
    for (const d of this.directories.values()) this.dispose(d);
    this.opens.clear();
    this.sessions.clear();
    if (this.timer) clearInterval(this.timer); this.timer = undefined;
  }
  captureDecisionReview(input: TeamVisualDecisionDispatchV1): TeamVisualDecisionReviewCaptureV1 {
    input.assertCurrent();
    const p = input.params;
    const scope = TeamVisualReviewScopeSchema.parse({ expectedRuntimeInstanceId: p.expectedRuntimeInstanceId,
      expectedAppServerInstanceId: p.expectedAppServerInstanceId, threadId: p.threadId });
    const d = this.sessions.get(p.reviewSessionId as string);
    if (!d || !d.open || !d.prepared || !d.authorization || d.key !== this.key(input, scope)
      || d.route.signal !== input.route.signal) fail();
    this.check(d);
    return Object.freeze({ projectId: d.prepared.source.projectId,
      open: Object.freeze(structuredClone(d.open)),
      ...(d.receipt && !d.originalFailed ? { receipt: Object.freeze(structuredClone(d.receipt)) } : {}),
      assertCurrent: () => { input.assertLifetime(); this.check(d); },
      ...(d.metadataOnly ? { assertApprovalCurrent: () => {
        input.assertLifetime(); this.check(d);
        if (d.originalFailed) fail('VISUAL_ORIGINALS_UNAVAILABLE');
      }, originalsUnavailable: () => {
        input.assertLifetime(); this.check(d);
        d.originalFailed = true; d.receipt = undefined;
      } } : {}),
      assertAuthorization: (authorization: Readonly<AnswerAuthorizationSnapshotV1>) => {
        if (!d.authorization || !sameAuthorization(d.authorization, authorization)) fail('AUTHORIZATION_CHANGED');
      },
    });
  }
  private async serialized<T>(d: Directory, input: TeamVisualReviewDispatchV1, work: () => Promise<T>): Promise<T> {
    const run = d.tail.catch(() => undefined).then(async () => {
      this.check(d); input.assertCurrent(); d.current = input;
      const abort = () => this.dispose(d);
      input.signal.addEventListener('abort', abort, { once: true });
      if (input.signal.aborted) abort();
      try {
        await this.auth(d, input);
        const result = await work();
        await this.auth(d, input);
        return result;
      } finally {
        input.signal.removeEventListener('abort', abort);
        if (d.current === input) d.current = undefined;
      }
    });
    d.tail = run;
    return run;
  }
  private common(d: Directory) {
    if (!d.prepared) fail();
    return { ...d.scope, leaseId: d.prepared.leaseId, galleryId: d.prepared.galleryId };
  }
  private async mobile(d: Directory, method: 'team.visual_mobile.open' | 'team.visual_mobile.displayed', extra: Record<string, unknown>) {
    const input = d.current; if (!input) fail();
    await this.auth(d, input);
    const result = await this.options.runtime.call(method, { ...this.common(d), ...extra },
      Math.max(1, Math.min(120000, Number(input.context.deadlineAtMs) - this.now())));
    await this.auth(d, input);
    return result;
  }
  async dispatch(input: TeamVisualReviewDispatchV1): Promise<unknown> {
    input.assertCurrent(); this.sweep();
    const p = input.params;
    const scope = TeamVisualReviewScopeSchema.parse({ expectedRuntimeInstanceId: p.expectedRuntimeInstanceId,
      expectedAppServerInstanceId: p.expectedAppServerInstanceId, threadId: p.threadId });
    const key = this.key(input, scope);
    if (input.action === 'team.visual_review.list') {
      const d = this.directories.get(key) ?? (p.afterCandidateId === '' ? this.create(input, scope, key) : fail());
      return this.serialized(d, input, async () => {
        if (d.prepared) fail();
        const page = await d.source.list(p.afterCandidateId as string);
        for (const c of page.candidates) d.selected.set(c.candidateId, { candidate: c, fingerprint: d.source.candidateFingerprint(c) });
        return page;
      }).catch(error => { this.dispose(d); throw error; });
    }
    if (input.action === 'team.visual_review.open') {
      const openKey = `${key}\0${p.commandId}`, raw = JSON.stringify(p);
      let record = this.opens.get(openKey);
      if (record && record.raw !== raw) fail('IDEMPOTENCY_CONFLICT');
      const d = record?.directory ?? this.directories.get(key);
      if (!d) fail();
      if (d.openCommand && d.openCommand !== p.commandId) fail('IDEMPOTENCY_CONFLICT');
      if (!record) {
        if (this.opens.size >= 4096) fail('CAPABILITY_UNAVAILABLE');
        record = { raw, directory: d }; this.opens.set(openKey, record); d.openCommand = p.commandId as string;
      }
      return this.serialized(d, input, async () => {
        if (d.open) {
          const replay = await this.mobile(d, 'team.visual_mobile.open', {
            commandId: p.commandId, reviewSessionId: d.reviewId, presentationId: d.presentationId });
          const parsed = TeamVisualReviewOpenResponseSchema.parse(replay);
          if (JSON.stringify(parsed) !== JSON.stringify(d.open)) fail();
          return parsed;
        }
        const selected = d.selected.get(p.candidateId as string);
        if (!selected || selected.candidate.sourceRunId !== p.sourceRunId) fail();
        // Mobile accumulates pages. Re-read the exact source directory from its
        // beginning; only the original fingerprint can become a prepared item.
        let cursor = ''; const seen = new Set<string>();
        let chosen: Readonly<TeamVisualReviewCandidate> | undefined;
        do {
          if (seen.has(cursor)) fail(); seen.add(cursor);
          const page = await d.source.list(cursor); input.assertCurrent(); this.check(d);
          chosen = page.candidates.find(c => c.candidateId === selected.candidate.candidateId);
          if (chosen) {
            if (d.source.candidateFingerprint(chosen) !== selected.fingerprint) fail();
            break;
          }
          cursor = page.nextCandidateId;
        } while (cursor);
        if (!chosen) fail();
        d.prepared = d.metadataOnly ? await d.source.prepareMetadata(chosen) : await d.source.prepare(chosen);
        d.expiresAtMs = Math.min(d.expiresAtMs, d.prepared.expiresAtMs);
        d.reviewId = randomUUID(); d.presentationId = randomUUID();
        const result = TeamVisualReviewOpenResponseSchema.parse(await this.mobile(d, 'team.visual_mobile.open', {
          commandId: p.commandId, reviewSessionId: d.reviewId, presentationId: d.presentationId }));
        if (result.reviewSessionId !== d.reviewId || result.presentationId !== d.presentationId || result.displayGeneration !== 1
          || result.candidateId !== chosen.candidateId || result.sourceRunId !== chosen.sourceRunId
          || result.manifestDigest !== d.prepared.candidate.digest || result.expiresAtMs > d.expiresAtMs
          || result.expiresAtMs <= this.now() || JSON.stringify(result.images) !== JSON.stringify(d.prepared.images)) fail();
        d.expiresAtMs = result.expiresAtMs; d.open = result; this.sessions.set(d.reviewId, d);
        return result;
      }).catch(error => { this.dispose(d); throw error; });
    }
    const d = this.sessions.get(p.reviewSessionId as string);
    if (!d || d.key !== key || !d.open) fail();
    if (input.action === 'team.visual_review.close') {
      // This path is intentionally outside the per-gallery queue.
      this.dispose(d);
      input.assertHostCurrent();
      // Source close is sufficient to invalidate the private display too.
      await d.cleanup;
      input.assertCurrent();
      return { schema: 'team-visual-review-close/v1', reviewSessionId: p.reviewSessionId, closed: true };
    }
    this.check(d);
    return this.serialized(d, input, async () => {
      const opened = d.open!;
      if (input.action === 'team.visual_review.image_access') {
        const image = opened.images.find(i => i.imageId === p.imageId); if (!image) fail('INVALID_INPUT');
        if (d.originalFailed) fail('TEAM_VISUAL_ORIGINAL_UNAVAILABLE');
        let asset = d.assets.get(image.imageId);
        if (asset && Number(asset.expiresAtMs) <= this.now()) fail();
        if (!asset) {
          // After an unknown upload do not blindly upload a second time.
          if (d.uploads.has(image.imageId)) fail('IDEMPOTENCY_RESULT_UNKNOWN');
          d.uploads.add(image.imageId);
          let bytes: Buffer | undefined;
          try {
            bytes = await d.source.readOriginal(image.imageId);
            await this.auth(d, input);
            asset = TeamVisualReviewRemoteAssetSchema.parse(await this.options.publisher.publish({ plaintext: bytes, image, threadId: d.scope.threadId,
              reviewSessionId: opened.reviewSessionId, expiresAtMs: d.expiresAtMs, context: input.context,
              expectedAuthorization: d.authorization, assertCurrent: () => { this.check(d); input.assertCurrent(); },
              signal: AbortSignal.any([d.abort.signal, input.signal]) }));
            await this.auth(d, input);
            if (asset.plaintextSha256 !== image.sha256 || asset.sizeBytes !== String(image.sizeBytes)
              || asset.mediaType !== image.mimeType || Number(asset.expiresAtMs) > d.expiresAtMs || Number(asset.expiresAtMs) <= this.now()
              || asset.binding.deviceId !== input.context.terminalId || asset.binding.threadId !== d.scope.threadId
              || asset.binding.ownerRevision !== input.context.ownershipRevision || asset.binding.turnId !== null) fail();
          } catch (error) {
            if (d.metadataOnly) { d.originalFailed = true; d.receipt = undefined; }
            try { this.check(d); } catch { this.dispose(d); }
            throw error;
          } finally { bytes?.fill(0); }
          d.assets.set(image.imageId, asset);
        }
        return TeamVisualReviewImageAccessResponseSchema.parse({ schema: 'team-visual-review-image-access/v1',
          reviewSessionId: opened.reviewSessionId, imageId: image.imageId, remoteAsset: asset });
      }
      if (input.action !== 'team.visual_review.displayed') fail('ACTION_NOT_ALLOWED');
      if (d.originalFailed) fail('TEAM_VISUAL_ORIGINAL_UNAVAILABLE');
      if (p.displayGeneration !== opened.displayGeneration || d.assets.size !== opened.images.length
        || [...d.assets.values()].some(a => Number(a.expiresAtMs) <= this.now())) fail('INVALID_INPUT');
      const observation = JSON.stringify(p);
      if (d.observation && d.observation !== observation) fail('IDEMPOTENCY_CONFLICT');
      d.observation = observation;
      const result = TeamVisualReviewReceiptResponseSchema.parse(await this.mobile(d, 'team.visual_mobile.displayed', {
        commandId: p.commandId, reviewSessionId: opened.reviewSessionId, displayGeneration: p.displayGeneration, images: p.images }));
      if (result.reviewSessionId !== opened.reviewSessionId || result.challengeId !== opened.challengeId
        || result.manifestDigest !== opened.manifestDigest || result.galleryDigest !== opened.galleryDigest) fail();
      d.receipt = result;
      return result;
    });
  }
}
