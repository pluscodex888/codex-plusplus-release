import { createHash } from 'node:crypto';
import { PNG } from 'pngjs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  TeamVisualReviewRequestSchemas, type TeamVisualReviewAction, type TeamVisualReviewOpen,
  type TeamVisualReviewCandidate, type RemoteAssetRefV1,
} from '@codex-mobile/protocol';
import { HostTeamVisualReviewServiceV1 } from '../src/terminal-ipc/team-visual-review-service.js';
import { HostTeamVisualOriginalPublisherV1, type TeamVisualOriginalPublishInputV1 } from '../src/assets/team-visual-original-publisher.js';
import { TerminalRouteRegistry, type TerminalNetworkRouteRegistrationV1 } from '../src/terminal-ipc/terminal-route-registry.js';
import type { TeamVisualReviewDispatchV1 } from '../src/terminal-ipc/team-visual-review-dispatch.js';

const uuid = (n: number) => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
const id = (n: number) => n.toString(16).padStart(32, '0');
const sha = (v: string | Buffer) => createHash('sha256').update(v).digest('hex');
const scope = { expectedRuntimeInstanceId: uuid(1), expectedAppServerInstanceId: uuid(2), threadId: 'team-thread' };
const leaseId = uuid(3), galleryId = uuid(4), openCommand = uuid(5), displayedCommand = uuid(6);
const services: HostTeamVisualReviewServiceV1[] = [], registries: TerminalRouteRegistry[] = [];
beforeEach(() => { vi.useFakeTimers(); vi.setSystemTime(100_000); });
afterEach(async () => {
  for (const service of services.splice(0)) service.close();
  for (const registry of registries.splice(0)) registry.close({ scope: 'all', routeSessionId: null, routeConnectionId: null, reasonCode: 'test_end' });
  await Promise.resolve(); await Promise.resolve();
  vi.useRealTimers();
});
function deferred() {
  let resolve!: () => void;
  const promise = new Promise<void>(done => { resolve = done; });
  return { promise, resolve };
}
function exactKeys(value: Record<string, unknown>, keys: string[]) {
  expect(Object.keys(value).sort()).toEqual(keys.sort());
}

/** Network/PC authority are mocked here. The service, source capability,
 * source chunk/hash verification and captured route registry are production
 * implementations. No RN display, live PC signature or NA receipt is claimed. */
function fixture(options: { count?: number; realPublisher?: boolean; metadataReviewReady?: boolean } = {}) {
  const display = { runId: id(900), projectId: id(901), teamId: '7', threadId: scope.threadId,
    workspaceId: 'workspace', workspaceEpoch: 'epoch-1', clientInstanceId: 'current-client' };
  const source = { runId: id(902), projectId: display.projectId, sessionId: 'historic-thread', teamId: display.teamId,
    configSnapshotDigest: sha('config'), clientInstanceId: 'historic-client', workspaceId: display.workspaceId,
    workspaceEpoch: display.workspaceEpoch, inputSnapshotId: id(903), goalAnchorDigest: sha('goal') };
  const rows = Array.from({ length: options.count ?? 1 }, (_, index) => {
    const manifest = JSON.stringify({ verified: 'PC fixture', candidate: index });
    return { candidateId: id(index + 1), baselineId: `baseline-${index}`, revision: index + 1, createdAt: 1000 - index,
      rawSHA256: sha(manifest), digest: sha(`canonical-${index}`), source, manifest };
  });
  const originals = [0, 1].map(index => { const png = new PNG({ width: 2 + index, height: 3 }); png.data.fill(100 + index); return PNG.sync.write(png); });
  const images = originals.map((bytes, index) => ({ imageId: `image-${index}`, sha256: sha(bytes), sizeBytes: bytes.length,
    mimeType: 'image/png' as const, widthPx: index + 2, heightPx: 3 }));
  const authorization = { siteBaseURL: 'https://answer.test', accessToken: 'fixture-token', answerUserId: 'owner-1', authGeneration: '1' };
  let authCalls = 0, hostCurrent = true, pcClosed = false;
  let hook: (stage: string) => void | Promise<void> = () => {};
  let mutate: (method: string, reply: Record<string, any>) => void = () => {};
  let mutateAsset: (asset: RemoteAssetRefV1) => void = () => {};
  let currentPage = rows.slice(0, 20), prepared: typeof rows[number] | undefined, opened: TeamVisualReviewOpen | undefined;
  let displayedRaw: string | undefined;
  const calls: { method: string; params: Record<string, any> }[] = [], events: string[] = [], published: TeamVisualOriginalPublishInputV1[] = [];
  const event = async (stage: string) => { events.push(stage); await hook(stage); };
  const getAuthorization = vi.fn(async () => { await event(`auth-${++authCalls}`); return { ...authorization }; });
  const call = vi.fn(async (method: string, params: Record<string, any>) => {
    calls.push({ method, params: structuredClone(params) }); await event(method);
    const commonKeys = ['expectedRuntimeInstanceId', 'expectedAppServerInstanceId', 'threadId', 'leaseId'];
    expect(params).toMatchObject(scope);
    const common = { threadId: scope.threadId, leaseId };
    let reply: Record<string, any>;
    if (method === 'team.visual_source.close') {
      exactKeys(params, commonKeys); expect(params.leaseId).toBe(leaseId); pcClosed = true;
      reply = { schema: 'team-visual-source-close/v1', ...common, closed: true };
    } else {
      if (pcClosed) throw new Error('PC_LEASE_CLOSED');
      if (method === 'team.visual_source.list') {
        exactKeys(params, [...commonKeys, 'afterCandidateId']); expect(['', leaseId]).toContain(params.leaseId);
        const offset = params.afterCandidateId === '' ? 0 : rows.findIndex(r => r.candidateId === params.afterCandidateId) + 1;
        if (params.afterCandidateId && offset <= 0) throw new Error('BAD_PC_CURSOR');
        currentPage = rows.slice(offset, offset + 20);
        reply = { schema: 'team-visual-source-list/v1', ...common, expiresAtMs: 400_000, display,
          candidates: currentPage.map(({ manifest: _manifest, ...row }) => row),
          nextCandidateId: offset + 20 < rows.length ? currentPage.at(-1)!.candidateId : '' };
      } else if (method === 'team.visual_source.prepare' || method === 'team.visual_source.metadata') {
        exactKeys(params, [...commonKeys, 'candidateId']); expect(params.leaseId).toBe(leaseId);
        prepared = currentPage.find(r => r.candidateId === params.candidateId);
        if (!prepared) throw new Error('PC_CANDIDATE_NOT_IN_CURRENT_PAGE');
        reply = { schema: method === 'team.visual_source.metadata' ? 'team-visual-source-metadata/v1' : 'team-visual-source-prepare/v1', ...common, expiresAtMs: 400_000, galleryId, display, source,
          candidate: { candidate_id: prepared.candidateId, run_id: source.runId, baseline_id: prepared.baselineId,
            revision: prepared.revision, input_snapshot_id: source.inputSnapshotId, raw_sha256: prepared.rawSHA256,
            digest: prepared.digest, proof_state: 'requires_trusted_source', manifest_raw: prepared.manifest, created_at: prepared.createdAt }, images };
      } else if (method === 'team.visual_source.read') {
        exactKeys(params, [...commonKeys, 'galleryId', 'imageId', 'offset']); expect(params.leaseId).toBe(leaseId); expect(params.galleryId).toBe(galleryId);
        if (!prepared) throw new Error('PC_NOT_PREPARED');
        const index = images.findIndex(i => i.imageId === params.imageId); if (index < 0) throw new Error('PC_IMAGE_INVALID');
        const bytes = originals[index], image = images[index], offset = params.offset, end = Math.min(offset + 262144, bytes.length), chunk = bytes.subarray(offset, end);
        reply = { schema: 'team-visual-source-read/v1', ...common, galleryId, imageId: image.imageId, offset,
          nextOffset: end === bytes.length ? null : end, sizeBytes: image.sizeBytes, sha256: image.sha256,
          chunkSHA256: sha(chunk), dataBase64: chunk.toString('base64') };
      } else if (method === 'team.visual_mobile.open') {
        exactKeys(params, [...commonKeys, 'galleryId', 'commandId', 'reviewSessionId', 'presentationId']);
        expect(params.leaseId).toBe(leaseId); expect(params.galleryId).toBe(galleryId); if (!prepared) throw new Error('PC_NOT_PREPARED');
        if (opened && (params.reviewSessionId !== opened.reviewSessionId || params.presentationId !== opened.presentationId)) throw new Error('PC_OPEN_REBOUND');
        opened ??= { schema: 'team-visual-review-open/v1', reviewSessionId: params.reviewSessionId, presentationId: params.presentationId,
          displayGeneration: 1, challengeId: id(904), candidateId: prepared.candidateId, sourceRunId: source.runId,
          manifestDigest: prepared.digest, galleryDigest: sha('gallery'), expiresAtMs: 350_000, images, approval: 'not_approved' };
        reply = opened;
      } else if (method === 'team.visual_mobile.displayed') {
        exactKeys(params, [...commonKeys, 'galleryId', 'commandId', 'reviewSessionId', 'displayGeneration', 'images']);
        expect(params.leaseId).toBe(leaseId); expect(params.galleryId).toBe(galleryId); if (!opened) throw new Error('PC_NO_CHALLENGE');
        expect(params.reviewSessionId).toBe(opened.reviewSessionId); expect(params.displayGeneration).toBe(1);
        if (params.images.length !== images.length || params.images.some((value: any, index: number) => value.imageId !== images[index].imageId
          || value.decodedWidth !== images[index].widthPx || value.decodedHeight !== images[index].heightPx)) throw new Error('PC_OBSERVATION_INVALID');
        const raw = JSON.stringify(params); if (displayedRaw && raw !== displayedRaw) throw new Error('PC_OBSERVATION_CHANGED'); displayedRaw = raw;
        reply = { schema: 'team-visual-review-receipt/v1', reviewSessionId: opened.reviewSessionId, displayReceiptId: id(905),
          challengeId: opened.challengeId, receiptDigest: sha('receipt'), manifestDigest: opened.manifestDigest,
          galleryDigest: opened.galleryDigest, approval: 'not_approved' };
      } else throw new Error(`Unexpected private method ${method}`);
    }
    reply = structuredClone(reply); mutate(method, reply); return reply;
  });
  const fetchImpl = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
    if (init?.method === 'PUT') return new Response(null, { status: 200 });
    return new Response(JSON.stringify(String(url).endsWith('/complete') ? { createdAtMs: '100000', expiresAtMs: '400000' }
      : { assetId: 'real-asset', uploadUrl: 'https://oss.test/original', requiredHeaders: {}, expiresAtMs: '300000', completeToken: 'fixture-complete' }));
  });
  const realPublisher = new HostTeamVisualOriginalPublisherV1({ authorization: { getAuthorization },
    routeCodec: { protectAssetSecret: () => 'fixture-wrapped-key' }, fetchImpl: fetchImpl as typeof fetch });
  const publish = vi.fn(async (input: TeamVisualOriginalPublishInputV1): Promise<RemoteAssetRefV1> => {
    published.push(input); await event('publish'); input.assertCurrent();
    expect(input.expectedAuthorization).toEqual({ siteBaseURL: 'https://answer.test', accessToken: 'fixture-token', answerUserId: 'owner-1', authGeneration: '1' });
    if (options.realPublisher) return realPublisher.publish(input);
    const bytes = originals[images.findIndex(i => i.imageId === input.image.imageId)]; expect(input.plaintext.equals(bytes)).toBe(true);
    const asset: RemoteAssetRefV1 = { schema: 'remote-asset-v1', assetId: input.image.imageId, direction: 'desktop_to_mobile',
      filename: 'original.png', mediaType: input.image.mimeType, sizeBytes: String(input.image.sizeBytes), plaintextSha256: input.image.sha256,
      ciphertextSizeBytes: String(56 + input.image.sizeBytes + Math.ceil(input.image.sizeBytes / 4194304) * 32), ciphertextSha256: sha('cipher'),
      encryption: { format: 'aotf-chunked-aes-256-gcm-v1', chunkSize: 4194304, wrappedKey: 'fixture-wrapped-key' }, previewKind: 'image',
      createdAtMs: '100000', expiresAtMs: String(input.expiresAtMs), state: 'ready',
      binding: { deviceId: input.context.terminalId, threadId: input.threadId, turnId: null, ownerRevision: input.context.ownershipRevision } };
    mutateAsset(asset); return asset;
  });
  const service = new HostTeamVisualReviewServiceV1({ runtime: { call } as any, authorization: { getAuthorization }, publisher: { publish } });
  services.push(service);
  const registry = new TerminalRouteRegistry('7', { revision: '1', enabled: true, auditState: 'ready' }); registries.push(registry);
  const registration: TerminalNetworkRouteRegistrationV1 = { terminalId: '7', routeSessionId: uuid(10), routeConnectionId: uuid(11), mobileClientInstanceId: uuid(12),
    desktopBindId: uuid(13), connectionEpoch: '1', ownershipRevision: '1', localControlPolicyRevision: '1', authorizationProfile: 'read_write',
    routeAuthorizationExpiresAtMs: '600000', nextMobileE2eSequence: '1' };
  registry.establish(registration);
  let sequence = 0;
  const dispatch = (action: TeamVisualReviewAction, extra: Record<string, unknown>, alternate?: TerminalNetworkRouteRegistrationV1) => {
    const reg = alternate ?? registration, rpcId = uuid(100 + ++sequence);
    const context = { ...reg, e2eSequence: String(sequence), rpcId, deadlineAtMs: String(Date.now() + 120_000) };
    // This fixture exercises the production service and route capability. The
    // authenticated envelope/sequence gate has separate dispatcher tests.
    const route = registry.captureCurrentRoute(context), abort = new AbortController();
    const assertHostCurrent = () => { if (!hostCurrent) throw new Error('HOST_GENERATION_REVOKED'); };
    const assertLifetime = () => { assertHostCurrent(); route.assertCurrent(); };
    const input: TeamVisualReviewDispatchV1 = { action, params: TeamVisualReviewRequestSchemas[action].parse({ ...scope, ...extra }),
      context, route, signal: abort.signal, assertHostCurrent, assertLifetime, metadataReviewReady: options.metadataReviewReady,
      assertCurrent() { assertLifetime(); if (abort.signal.aborted || Date.now() >= Number(context.deadlineAtMs)) throw new Error('RPC_EXPIRED'); } };
    return service.dispatch(input);
  };
  const list = (afterCandidateId = '') => dispatch('team.visual_review.list', { afterCandidateId }) as Promise<{ candidates: TeamVisualReviewCandidate[]; nextCandidateId: string }>;
  const open = (candidate: TeamVisualReviewCandidate, commandId = openCommand) => dispatch('team.visual_review.open', { sourceRunId: candidate.sourceRunId, candidateId: candidate.candidateId, commandId }) as Promise<TeamVisualReviewOpen>;
  const access = (review: TeamVisualReviewOpen, imageId = images[0].imageId) => dispatch('team.visual_review.image_access', { reviewSessionId: review.reviewSessionId, imageId });
  const capture = (review: TeamVisualReviewOpen) => {
    const context = { ...registration, e2eSequence: String(++sequence), rpcId: uuid(100 + sequence), deadlineAtMs: String(Date.now() + 120_000) };
    const route = registry.captureCurrentRoute(context);
    const assertCurrent = () => { if (!hostCurrent) throw new Error('HOST_GENERATION_REVOKED'); route.assertCurrent(); };
    return service.captureDecisionReview({ action: 'team.visual_review.prepare_decision',
      params: { ...scope, reviewSessionId: review.reviewSessionId }, context, route, signal: new AbortController().signal,
      assertCurrent, assertLifetime: assertCurrent, assertHostCurrent: assertCurrent });
  };
  const observeParams = (review: TeamVisualReviewOpen) => ({ reviewSessionId: review.reviewSessionId, commandId: displayedCommand, displayGeneration: 1,
    images: images.map((image, index) => ({ imageId: image.imageId, displayEventId: `observed-${index}`, decodedWidth: image.widthPx, decodedHeight: image.heightPx, displayedAtMs: Date.now() })) });
  return { service, registry, registration, dispatch, list, open, access, capture, observeParams, calls, events, published, publish, fetchImpl, getAuthorization, originals, images, rows, authorization,
    setHook(value: typeof hook) { hook = value; }, setMutate(value: typeof mutate) { mutate = value; }, setAssetMutation(value: typeof mutateAsset) { mutateAsset = value; },
    revoke() { registry.close({ scope: 'route', routeSessionId: registration.routeSessionId, routeConnectionId: registration.routeConnectionId, reasonCode: 'revoked' }); },
    revokeHost() { hostCurrent = false; } };
}
async function opened(f: ReturnType<typeof fixture>) { const page = await f.list(); return f.open(page.candidates[0]); }
async function allImages(f: ReturnType<typeof fixture>, review: TeamVisualReviewOpen) { for (const image of review.images) await f.access(review, image.imageId); }

describe('dedicated visual service with real source and captured route', () => {
  it('negotiates metadata opening without reading originals and preserves normal read/display receipt flow', async () => {
    const f = fixture({ metadataReviewReady: true }), review = await opened(f);
    expect(review.approval).toBe('not_approved');
    expect(f.calls.filter(c => c.method === 'team.visual_source.metadata')).toHaveLength(1);
    expect(f.calls.some(c => c.method === 'team.visual_source.prepare' || c.method === 'team.visual_source.read')).toBe(false);
    expect(f.capture(review).receipt).toBeUndefined();
    await allImages(f, review);
    const receipt = await f.dispatch('team.visual_review.displayed', f.observeParams(review));
    expect(f.capture(review).receipt).toEqual(receipt);
  });
  it.each(['missing-original', 'bad-chunk', 'publish-failure', 'asset-binding'])('retains only live reject context after %s', async fault => {
    const f = fixture({ metadataReviewReady: true }), review = await opened(f);
    if (fault === 'missing-original' || fault === 'publish-failure') f.setHook(stage => {
      if (stage === (fault === 'missing-original' ? 'team.visual_source.read' : 'publish')) {
        throw Object.assign(new Error(fault), { code: fault === 'missing-original' ? 'VISUAL_ORIGINALS_UNAVAILABLE' : 'UPLOAD_FAILED' });
      }
    });
    else if (fault === 'bad-chunk') f.setMutate((method, reply) => { if (method === 'team.visual_source.read') reply.chunkSHA256 = sha('wrong'); });
    else f.setAssetMutation(asset => { asset.binding.threadId = 'other-thread'; });
    await expect(f.access(review)).rejects.toThrow();
    const before = f.calls.length, publishes = f.publish.mock.calls.length;
    f.setHook(() => {}); f.setMutate(() => {}); f.setAssetMutation(() => {});
    const capture = f.capture(review); expect(capture.open).toEqual(review); expect(capture.receipt).toBeUndefined(); capture.assertCurrent();
    capture.assertAuthorization(f.authorization);
    await expect(f.access(review, f.images[1].imageId)).rejects.toThrow('TEAM_VISUAL_ORIGINAL_UNAVAILABLE');
    await expect(f.dispatch('team.visual_review.displayed', f.observeParams(review))).rejects.toThrow('TEAM_VISUAL_ORIGINAL_UNAVAILABLE');
    expect(f.calls).toHaveLength(before); expect(f.publish).toHaveBeenCalledTimes(publishes);
    expect(f.published.every(p => p.plaintext.every(byte => byte === 0))).toBe(true);
  });
  it.each(['route', 'host', 'expiry', 'account'])('does not preserve a reject context across %s invalidation after original failure', async fault => {
    const f = fixture({ metadataReviewReady: true }), review = await opened(f);
    f.setHook(stage => { if (stage === 'team.visual_source.read') throw Object.assign(new Error('ORIGINAL_MISSING'), { code: 'VISUAL_ORIGINALS_UNAVAILABLE' }); });
    await expect(f.access(review)).rejects.toThrow('ORIGINAL_MISSING');
    const capture = f.capture(review);
    if (fault === 'route') f.revoke();
    else if (fault === 'host') f.revokeHost();
    else if (fault === 'expiry') vi.setSystemTime(review.expiresAtMs);
    else {
      f.authorization.answerUserId = 'other-owner';
      await expect(f.access(review)).rejects.toThrow('AUTHORIZATION_CHANGED');
    }
    expect(() => capture.assertCurrent()).toThrow(); expect(() => f.capture(review)).toThrow();
  });
  it('does not create a mobile challenge from invalid source metadata', async () => {
    const f = fixture({ metadataReviewReady: true });
    f.setMutate((method, reply) => { if (method === 'team.visual_source.metadata') reply.candidate.manifest_raw += 'changed'; });
    await expect(opened(f)).rejects.toThrow();
    expect(f.calls.some(c => c.method === 'team.visual_mobile.open')).toBe(false);
    expect(f.calls.some(c => c.method === 'team.visual_source.close')).toBe(true);
  });
  it('lists, opens, publishes every verified original, then forwards actual observation fields for a receipt', async () => {
    const f = fixture(), review = await opened(f);
    expect(f.publish).not.toHaveBeenCalled();
    await allImages(f, review);
    expect(f.calls.filter(c => c.method === 'team.visual_mobile.displayed')).toHaveLength(0);
    const observations = f.observeParams(review);
    const receipt = await f.dispatch('team.visual_review.displayed', observations);
    expect(receipt).toMatchObject({ schema: 'team-visual-review-receipt/v1', reviewSessionId: review.reviewSessionId, approval: 'not_approved' });
    expect(f.calls.at(-1)?.params.images).toEqual(observations.images);
    expect(f.publish).toHaveBeenCalledTimes(2);
    expect(f.published.every(p => p.plaintext.every(byte => byte === 0))).toBe(true);
    expect(f.originals.every(b => b.some(byte => byte !== 0))).toBe(true);
    expect(f.calls.every(c => !('path' in c.params) && !('url' in c.params))).toBe(true);
  });

  it('reuses an already published original only inside the same live review', async () => {
    const f = fixture(), review = await opened(f);
    const first = await f.access(review); expect(await f.access(review)).toEqual(first); expect(f.publish).toHaveBeenCalledTimes(1);
  });

  it('serializes concurrent access to one original without duplicate uploads', async () => {
    const f = fixture(), review = await opened(f), gate = deferred(), entered = deferred();
    f.setHook(stage => { if (stage === 'publish') { entered.resolve(); return gate.promise; } return undefined; });
    const first = f.access(review); await entered.promise; const second = f.access(review);
    gate.resolve(); expect(await second).toEqual(await first); expect(f.publish).toHaveBeenCalledTimes(1);
  });

  it('serializes concurrent retries of the same open without preparing twice', async () => {
    const f = fixture(), page = await f.list();
    const [first, second] = await Promise.all([f.open(page.candidates[0]), f.open(page.candidates[0])]);
    expect(second).toEqual(first);
    expect(f.calls.filter(c => c.method === 'team.visual_source.prepare')).toHaveLength(1);
    expect(f.calls.filter(c => c.method === 'team.visual_mobile.open')).toHaveLength(2);
  });

  it('reselects a candidate from an older page using a fresh matching source fingerprint', async () => {
    const f = fixture({ count: 21 }), first = await f.list(); await f.list(first.nextCandidateId);
    expect((await f.open(first.candidates[0])).candidateId).toBe(first.candidates[0].candidateId);
    expect(f.calls.filter(c => c.method === 'team.visual_source.list').map(c => c.params.afterCandidateId)).toEqual(['', first.nextCandidateId, '']);
  });

  it.each(['digest', 'rawSHA256', 'workspaceEpoch', 'runId'])('rejects an old-page candidate whose %s fingerprint changed', async field => {
    const f = fixture({ count: 21 }), first = await f.list(); await f.list(first.nextCandidateId);
    f.setMutate((method, reply) => {
      if (method !== 'team.visual_source.list') return;
      if (field === 'workspaceEpoch' || field === 'runId') reply.candidates[0].source[field] = field === 'runId' ? id(999) : 'epoch-2';
      else reply.candidates[0][field] = sha('changed');
    });
    await expect(f.open(first.candidates[0])).rejects.toThrow();
    expect(f.calls.some(c => c.method === 'team.visual_source.prepare')).toBe(false);
    expect(f.publish).not.toHaveBeenCalled();
  });

  it('returns an explicit empty directory and cannot open a fabricated candidate', async () => {
    const f = fixture({ count: 0 }); expect((await f.list()).candidates).toEqual([]);
    await expect(f.open({ sourceRunId: id(902), candidateId: id(1), baselineId: 'invented', revision: 1, createdAt: 1 })).rejects.toThrow();
    expect(f.calls.some(c => c.method === 'team.visual_source.prepare')).toBe(false);
  });

  it('fails closed when the private source is unavailable', async () => {
    const f = fixture(); f.setHook(stage => { if (stage === 'team.visual_source.list') throw new Error('CAPABILITY_UNAVAILABLE'); });
    await expect(f.list()).rejects.toThrow('CAPABILITY_UNAVAILABLE'); expect(f.publish).not.toHaveBeenCalled();
  });

  it.each(['siteBaseURL', 'accessToken', 'answerUserId', 'authGeneration'] as const)('rejects changed account field %s after listing', async field => {
    const f = fixture(), first = await f.list(); f.authorization[field] += '-changed';
    await expect(f.open(first.candidates[0])).rejects.toThrow('AUTHORIZATION_CHANGED');
    expect(f.publish).not.toHaveBeenCalled();
    expect(f.calls.some(c => c.method === 'team.visual_source.close')).toBe(true);
  });

  it('rejects an account switch after original read before publication', async () => {
    const f = fixture(), review = await opened(f);
    f.setHook(stage => { if (stage === 'team.visual_source.read') f.authorization.answerUserId = 'owner-2'; });
    await expect(f.access(review)).rejects.toThrow('AUTHORIZATION_CHANGED'); expect(f.publish).not.toHaveBeenCalled();
  });

  it('does not expose a completed publication after its account changed in flight', async () => {
    const f = fixture(), review = await opened(f);
    f.setHook(stage => { if (stage === 'publish') f.authorization.authGeneration = '2'; });
    await expect(f.access(review)).rejects.toThrow('AUTHORIZATION_CHANGED');
    expect(f.published[0].plaintext.every(byte => byte === 0)).toBe(true);
    expect(f.calls.some(c => c.method === 'team.visual_mobile.displayed')).toBe(false);
  });

  it('pins the original directory account across the real publisher first-authorization window', async () => {
    const f = fixture({ realPublisher: true }), review = await opened(f);
    f.setHook(stage => { if (stage === 'publish') f.authorization.answerUserId = 'owner-2'; });
    await expect(f.access(review)).rejects.toThrow('AUTHORIZATION_CHANGED');
    expect(f.fetchImpl).not.toHaveBeenCalled(); expect(f.published[0].plaintext.every(byte => byte === 0)).toBe(true);
  });

  it.each(['chunkSHA', 'wholeSHA', 'imageId'])('rejects a %s source error before publisher or receipt', async fault => {
    const f = fixture(), review = await opened(f);
    f.setMutate((method, reply) => {
      if (method !== 'team.visual_source.read') return;
      if (fault === 'chunkSHA') reply.chunkSHA256 = sha('bad');
      if (fault === 'wholeSHA') { const b = Buffer.alloc(Number(reply.sizeBytes), 42); reply.dataBase64 = b.toString('base64'); reply.chunkSHA256 = sha(b); }
      if (fault === 'imageId') reply.imageId = 'another-image';
    });
    await expect(f.access(review)).rejects.toThrow('TEAM_VISUAL_SOURCE_INVALID'); expect(f.publish).not.toHaveBeenCalled();
  });

  it.each(['candidateId', 'sourceRunId', 'manifestDigest', 'images', 'reviewSessionId', 'presentationId', 'expiresAtMs'])('rejects a substituted PC open %s', async field => {
    const f = fixture(), page = await f.list();
    f.setMutate((method, reply) => {
      if (method !== 'team.visual_mobile.open') return;
      if (field === 'images') reply.images[0].sha256 = sha('different original');
      else if (field === 'expiresAtMs') reply.expiresAtMs = 450_000;
      else if (field === 'manifestDigest') reply[field] = sha('different manifest');
      else reply[field] = field.endsWith('SessionId') || field === 'presentationId' ? uuid(999) : id(999);
    });
    await expect(f.open(page.candidates[0])).rejects.toThrow(); expect(f.publish).not.toHaveBeenCalled();
  });

  it.each(['sha', 'size', 'mime', 'device', 'thread', 'owner', 'expired', 'expiry-extension'])('rejects publisher %s mismatch', async field => {
    const f = fixture(), review = await opened(f);
    f.setAssetMutation(asset => {
      if (field === 'sha') asset.plaintextSha256 = sha('other');
      if (field === 'size') asset.sizeBytes = String(Number(asset.sizeBytes) + 1);
      if (field === 'mime') asset.mediaType = 'image/jpeg';
      if (field === 'device') asset.binding.deviceId = '999';
      if (field === 'thread') asset.binding.threadId = 'another-thread';
      if (field === 'owner') asset.binding.ownerRevision = '99';
      if (field === 'expired') asset.expiresAtMs = String(Date.now());
      if (field === 'expiry-extension') asset.expiresAtMs = '500000';
    });
    await expect(f.access(review)).rejects.toThrow();
    expect(f.calls.some(c => c.method === 'team.visual_mobile.displayed')).toBe(false);
  });

  it('requires all original publications before sending display observations to PC', async () => {
    const f = fixture(), review = await opened(f); await f.access(review);
    await expect(f.dispatch('team.visual_review.displayed', f.observeParams(review))).rejects.toThrow('INVALID_INPUT');
    expect(f.calls.some(c => c.method === 'team.visual_mobile.displayed')).toBe(false);
  });

  it('rejects expired publication capabilities even while the review is still live', async () => {
    const f = fixture(), review = await opened(f);
    f.setAssetMutation(asset => { asset.expiresAtMs = '101000'; }); await allImages(f, review);
    vi.setSystemTime(101_000);
    await expect(f.dispatch('team.visual_review.displayed', f.observeParams(review))).rejects.toThrow();
    expect(f.calls.some(c => c.method === 'team.visual_mobile.displayed')).toBe(false);
  });

  it('does not confuse a repeated open command with a new command or altered body', async () => {
    const f = fixture(), page = await f.list(), review = await f.open(page.candidates[0]);
    expect(await f.open(page.candidates[0])).toEqual(review);
    expect(f.calls.filter(c => c.method === 'team.visual_mobile.open')).toHaveLength(2);
    await expect(f.open({ ...page.candidates[0], candidateId: id(99) })).rejects.toThrow('IDEMPOTENCY_CONFLICT');
    await expect(f.open(page.candidates[0], uuid(99))).rejects.toThrow();
    expect(f.calls.filter(c => c.method === 'team.visual_mobile.open')).toHaveLength(2);
  });

  it('rechecks PC on same displayed command, rejecting changed observations', async () => {
    const f = fixture(), review = await opened(f); await allImages(f, review);
    const observations = f.observeParams(review), first = await f.dispatch('team.visual_review.displayed', observations);
    expect(await f.dispatch('team.visual_review.displayed', observations)).toEqual(first);
    const changed = { ...observations, images: observations.images.map((i, index) => ({ ...i, displayEventId: `different-${index}` })) };
    await expect(f.dispatch('team.visual_review.displayed', changed)).rejects.toThrow('IDEMPOTENCY_CONFLICT');
    expect(f.calls.filter(c => c.method === 'team.visual_mobile.displayed')).toHaveLength(2);
  });

  it('rejects wrong display dimensions at the strict PC boundary', async () => {
    const f = fixture(), review = await opened(f); await allImages(f, review);
    const observations = f.observeParams(review); observations.images[0].decodedWidth++;
    await expect(f.dispatch('team.visual_review.displayed', observations)).rejects.toThrow();
  });

  it('rejects a substituted receipt challenge', async () => {
    const f = fixture(), review = await opened(f); await allImages(f, review);
    f.setMutate((method, reply) => { if (method === 'team.visual_mobile.displayed') reply.challengeId = id(999); });
    await expect(f.dispatch('team.visual_review.displayed', f.observeParams(review))).rejects.toThrow();
  });

  it('rejects review TTL expiry without entering publisher', async () => {
    const f = fixture(), review = await opened(f); vi.setSystemTime(review.expiresAtMs);
    await expect(f.access(review)).rejects.toThrow(); expect(f.publish).not.toHaveBeenCalled();
    expect(f.calls.some(c => c.method === 'team.visual_source.close')).toBe(true);
  });

  it('revokes in-flight original reads and closes only the original private source lease', async () => {
    const f = fixture(), review = await opened(f), gate = deferred(), entered = deferred();
    f.setHook(stage => { if (stage === 'team.visual_source.read') { entered.resolve(); return gate.promise; } return undefined; });
    const reading = f.access(review).then(value => ({ value }), error => ({ error })); await entered.promise;
    f.revoke(); gate.resolve(); expect(await reading).toHaveProperty('error');
    expect(f.publish).not.toHaveBeenCalled();
    expect(f.calls.filter(c => c.method === 'team.visual_source.close')).toEqual([{ method: 'team.visual_source.close', params: { ...scope, leaseId } }]);
  });

  it('releases a late directory lease after the mobile route was revoked', async () => {
    const f = fixture(), gate = deferred(), entered = deferred();
    f.setHook(stage => { if (stage === 'team.visual_source.list') { entered.resolve(); return gate.promise; } return undefined; });
    const listing = f.list().then(value => ({ value }), error => ({ error })); await entered.promise;
    f.revoke(); gate.resolve(); expect(await listing).toHaveProperty('error');
    expect(f.calls.filter(c => c.method === 'team.visual_source.close')).toEqual([{ method: 'team.visual_source.close', params: { ...scope, leaseId } }]);
    expect(f.publish).not.toHaveBeenCalled();
  });

  it('never accepts an existing review from another live mobile route', async () => {
    const f = fixture(), review = await opened(f);
    const alternate = { ...f.registration, routeSessionId: uuid(40), routeConnectionId: uuid(41), mobileClientInstanceId: uuid(42) };
    f.registry.establish(alternate);
    await expect(f.dispatch('team.visual_review.image_access', { reviewSessionId: review.reviewSessionId, imageId: 'image-0' }, alternate)).rejects.toThrow();
    expect(f.publish).not.toHaveBeenCalled();
  });

  it('closes during upload without waiting for the upload queue, and rejects its late completion', async () => {
    const f = fixture(), review = await opened(f), gate = deferred(), entered = deferred();
    f.setHook(stage => { if (stage === 'publish') { entered.resolve(); return gate.promise; } return undefined; });
    const uploading = f.access(review).then(value => ({ value }), error => ({ error })); await entered.promise;
    expect(await f.dispatch('team.visual_review.close', { reviewSessionId: review.reviewSessionId })).toMatchObject({ closed: true });
    expect(f.published[0].signal?.aborted).toBe(true);
    gate.resolve(); expect(await uploading).toHaveProperty('error');
    expect(f.published[0].plaintext.every(byte => byte === 0)).toBe(true);
    expect(f.calls.filter(c => c.method === 'team.visual_source.close')).toHaveLength(1);
  });

  it('waits for owned lease cleanup before reporting close success', async () => {
    const f = fixture(), review = await opened(f), gate = deferred(), entered = deferred();
    f.setHook(stage => { if (stage === 'team.visual_source.close') { entered.resolve(); return gate.promise; } return undefined; });
    let settled = false; const closing = f.dispatch('team.visual_review.close', { reviewSessionId: review.reviewSessionId }).then(value => { settled = true; return value; });
    await entered.promise; await Promise.resolve(); expect(settled).toBe(false);
    gate.resolve(); expect(await closing).toMatchObject({ closed: true });
  });

  it('does not retry an upload whose result is unknown', async () => {
    const f = fixture(), review = await opened(f);
    f.setHook(stage => { if (stage === 'publish') throw new Error('NETWORK_OUTCOME_UNKNOWN'); });
    await expect(f.access(review)).rejects.toThrow('NETWORK_OUTCOME_UNKNOWN');
    await expect(f.access(review)).rejects.toThrow('IDEMPOTENCY_RESULT_UNKNOWN'); expect(f.publish).toHaveBeenCalledTimes(1);
  });

  it('does not issue source or publication calls merely by constructing the service', () => {
    const f = fixture(); expect(f.calls).toHaveLength(0); expect(f.getAuthorization).not.toHaveBeenCalled(); expect(f.publish).not.toHaveBeenCalled();
  });
});
