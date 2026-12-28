import { generateKeyPairSync, randomBytes, randomUUID, sign, verify } from 'node:crypto';
import { mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { join, resolve, sep } from 'node:path';
import { Duplex, PassThrough } from 'node:stream';
import { finished } from 'node:stream/promises';
import { PNG } from 'pngjs';
import { afterEach, describe, expect, it } from 'vitest';
import { TeamVisualReviewRequestSchemas, type TeamVisualReviewAction, type TeamVisualReviewOpen,
  type TeamVisualReviewCandidate, type RemoteAssetRefV1 } from '@codex-mobile/protocol';
import { TeamVisualSourceIPC, parseTeamVisualSourceFrame, type TeamVisualSourceGuard } from '@windows-team/team-visual-source-ipc';
import { TeamVisualMobileIPC } from '@windows-team/team-visual-mobile-ipc';
import { TeamVisualDesignBrowser } from '@windows-team/team-visual-design-browser';
import { resolvePhysicalWorkspace } from '@windows-team/team-workspace-lock';
import { canonicalJSON, teamBytesDigest } from '@windows-team/team-context-protocol';
import type { TeamControlRequest, TeamControlTransport } from '@windows-team/team-control-protocol';
import { visualFixture, rehash, owner, id, sha } from '@windows-visual-fixture';
import { HostTeamVisualReviewServiceV1 } from '../src/terminal-ipc/team-visual-review-service.js';
import { HostTeamVisualOriginalPublisherV1 } from '../src/assets/team-visual-original-publisher.js';
import { decryptAotfFileV1 } from '../src/assets/aotf.js';
import { DesktopRuntimeIpcAdapter } from '../src/terminal-ipc/desktop-runtime-ipc-adapter.js';
import { createPipeServerProofV1, verifyPipeProofV1 } from '../src/terminal-ipc/pipe-auth.js';
import { LengthPrefixedFrameReader, encodeLengthPrefixed } from '../src/terminal-ipc/framing.js';
import { TerminalRouteRegistry, type TerminalNetworkRouteRegistrationV1 } from '../src/terminal-ipc/terminal-route-registry.js';
import type { TeamVisualReviewDispatchV1 } from '../src/terminal-ipc/team-visual-review-dispatch.js';

/** Explicit cross-repository source gate; the D-only runner resolves the two
 * Windows aliases at a recorded, frozen HEAD. This file is deliberately outside
 * ordinary *.test.ts discovery. No product algorithm is copied here.
 * Real: Host service/source/publisher/AOTF/IPC adapter and Windows source/browser/
 * protected gallery/mobile IPC/display client. Fixtures: NA, OSS, account, the
 * native inspect_image result and ephemeral Ed25519 identity. Observations are
 * synthetic; this does not exercise Electron, RN display, installed IPC or NA. */
const SCRATCH = 'D:/team-scratch/team-windows-visual-integration-20261003/fixtures';
const cleanup: Array<() => Promise<void>> = [];
afterEach(async () => { for (const close of cleanup.splice(0).reverse()) await close(); });
function deferred() { let resolve!: () => void; const promise = new Promise<void>(r => { resolve = r; }); return { promise, resolve }; }
const json = (value: unknown) => new Response(JSON.stringify(value));

async function fixture() {
  await mkdir(SCRATCH, { recursive: true });
  const directory = await mkdtemp(join(SCRATCH, 'joint-'));
  cleanup.push(async () => {
    if (!resolve(directory).startsWith(resolve(SCRATCH) + sep)) throw Error('Unexpected fixture cleanup path');
    await rm(directory, { recursive: true, force: true });
  });
  await mkdir(join(directory, 'assets'));
  const png = new PNG({ width: 384, height: 256 }); randomBytes(png.data.length).copy(png.data);
  const original = Buffer.from(PNG.sync.write(png));
  expect(original.length).toBeGreaterThan(262144);
  const f = visualFixture(original, 384, 256);
  const second = { ...f.sources.images[0], image_id: 'other', artifact_ref: `artifact:${id('f')}:assets/other.png`, path: 'assets/other.png' };
  (f.sources.images as typeof second[]).push(second);
  rehash(f, manifest => {
    manifest.images.push({ ...manifest.images[0], image_id: 'other', artifact_ref: second.artifact_ref });
    manifest.states = [{ state_id: 'default', requirement_ids: ['layout'] }];
  });
  await writeFile(join(directory, 'assets/design.png'), original);
  await writeFile(join(directory, 'assets/other.png'), original);
  const instant = Date.now(), physical = resolvePhysicalWorkspace(directory);
  const scope = { expectedRuntimeInstanceId: randomUUID(), expectedAppServerInstanceId: randomUUID(), threadId: 'joint-team-thread' };
  const display = { runId: id('9'), projectId: f.source.projectId, teamId: f.source.teamId, threadId: scope.threadId,
    workspaceId: f.source.workspaceId, workspaceEpoch: f.source.workspaceEpoch, clientInstanceId: 'current-client' };
  const sourceDTO = { run_id: f.source.runId, project_id: f.source.projectId, session_id: f.source.sessionId, team_id: f.source.teamId,
    config_snapshot_digest: f.source.configSnapshotDigest, client_instance_id: f.source.clientInstanceId,
    workspace_id: f.source.workspaceId, workspace_epoch: f.source.workspaceEpoch,
    input_snapshot_id: f.source.inputSnapshotId, goal_anchor_digest: f.source.goalAnchorDigest };
  const row = { candidate_id: f.candidate.candidate_id, baseline_id: f.candidate.baseline_id, revision: f.candidate.revision,
    created_at: f.candidate.created_at, raw_sha256: f.candidate.raw_sha256, digest: f.candidate.digest, source: sourceDTO };
  const challengeImages = f.sources.images.map(i => ({ image_id: i.image_id, artifact_ref: i.artifact_ref, sha256: i.sha256,
    size_bytes: i.size_bytes, mime_type: i.mime_type, width_px: i.expected_width_px, height_px: i.expected_height_px }));
  const keys = generateKeyPairSync('ed25519');
  const publicKey = keys.publicKey.export({ format: 'der', type: 'spki' }).subarray(-32).toString('base64');
  let ownerCurrent = true, sessionCurrent = true, signatures = 0, inspections = 0, loseReceiptACK = false;
  let signHook: () => Promise<void> = async () => {};
  const releaseHolds = new Set<() => void>();
  const checkOwner = () => { if (!ownerCurrent) throw Error('OWNER_CHANGED'); };
  const naRequests: TeamControlRequest[] = [], proofs: Buffer[] = [];
  const transport: TeamControlTransport = {
    teamContextCapabilities: async () => { checkOwner(); return ['team-context/v1']; },
    teamControl: async request => {
      checkOwner(); naRequests.push({ ...request, body: request.body && Uint8Array.from(request.body) });
      let data: unknown;
      if (request.action === 'visual_design_candidates_list') data = { candidates: [row], next_candidate_id: '' };
      else if (request.action === 'visual_design_candidate_get') data = f.candidate;
      else if (request.action === 'visual_design_candidate_sources_get') data = f.sources;
      else if (request.action === 'visual_display_challenge_create') {
        const p = JSON.parse(Buffer.from(request.body!).toString());
        expect(p.surface_kind).toBe('windows_mobile');
        const challenge = { schema: 'team-visual-display-challenge/v1', challenge_id: id('6'), scope_id: id('7'),
          candidate_id: f.candidate.candidate_id, source_run_id: f.source.runId, display_run_id: display.runId,
          project_id: display.projectId, session_id: display.threadId, client_instance_id: display.clientInstanceId,
          workspace_id: display.workspaceId, workspace_epoch: display.workspaceEpoch, baseline_id: f.candidate.baseline_id,
          revision: f.candidate.revision, manifest_raw_sha256: f.candidate.raw_sha256, manifest_digest: f.candidate.digest,
          state_ids: ['default'], requirement_ids: ['layout'], images: challengeImages,
          gallery_digest: teamBytesDigest('team-visual-review-gallery/v1\n' + canonicalJSON(challengeImages)),
          device_binding_digest: sha('5'), surface_kind: 'windows_mobile', surface_binding_ref: p.surface_binding_ref,
          expected_decision_version: 0, nonce: Buffer.alloc(32, 9).toString('base64url'), issued_at_ms: instant, expires_at_ms: instant + 300000 };
        const raw = canonicalJSON(challenge);
        data = { challenge_id: challenge.challenge_id, challenge_raw: raw, challenge_digest: teamBytesDigest(raw),
          expires_at_ms: challenge.expires_at_ms, replayed: false };
      } else {
        expect(request.action).toBe('visual_display_receipt_record');
        const raw = Buffer.from(request.body!), proof = JSON.parse(raw.toString()), p = proof.display_payload;
        expect(proof.device_public_key).toBe(publicKey);
        expect(verify(null, Buffer.from('team-visual-display-event/v1\n' + teamBytesDigest(canonicalJSON(p))),
          keys.publicKey, Buffer.from(proof.device_signature, 'base64'))).toBe(true);
        expect(p.surface_kind).toBe('windows_mobile'); expect(p.images).toHaveLength(2);
        proofs.push(Buffer.from(raw));
        data = { display_receipt_id: p.display_receipt_id, challenge_id: p.challenge_id, receipt_digest: teamBytesDigest(canonicalJSON(p)),
          manifest_digest: p.manifest_digest, gallery_digest: p.gallery_digest, replayed: proofs.length > 1 };
        if (loseReceiptACK) { loseReceiptACK = false; throw Error('ACK_LOST_AFTER_NA_COMMIT'); }
      }
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) };
    },
  };
  const pcSource = new TeamVisualSourceIPC({ now: () => instant, browser: async (threadId, signal) => {
    expect(threadId).toBe(scope.threadId);
    return new TeamVisualDesignBrowser({ owner, display, physical, signal, transport, assertCurrent: checkOwner,
      // Native Worker is deliberately not launched. Decode the same real PNG
      // with pngjs and supply its inspect_image facts at that explicit boundary.
      inspect: async image => {
        checkOwner(); inspections++;
        const bytes = await readFile(join(directory, image.path)), decoded = PNG.sync.read(bytes);
        return { success: true, contentItems: [], operationFacts: { schema: 'team-image-operation/v1', operation: 'inspect_image',
          source: { path: image.path, sha256: teamBytesDigest(bytes), size_bytes: bytes.length, mime_type: 'image/png', width: decoded.width, height: decoded.height } } };
      } });
  } });
  const pcMobile = new TeamVisualMobileIPC({ source: pcSource, now: () => instant, identity: capture => ({ devicePublicKey: publicKey,
    sign: async (message, check) => { await signHook(); capture.assertCurrent(); checkOwner(); check(); signatures++; return sign(null, message, keys.privateKey); } }) });
  const identity = {}, lifetime: TeamVisualSourceGuard = { identity,
    assertCurrent() { if (!sessionCurrent) throw Error('IPC_SESSION_CHANGED'); }, assertCallCurrent() {} };

  // Exercise the existing adapter's serialization/framing/authentication rather
  // than a replacement call() that hands JS objects to the Windows products.
  const tx = new PassThrough(), rx = new PassThrough();
  const client = Duplex.from({ readable: rx, writable: tx }), server = Duplex.from({ readable: tx, writable: rx });
  const capability = { pipePath: '\\\\.\\pipe\\joint-visual-fixture', generation: 7n, bootstrapSecret: randomBytes(32) };
  const nonce = randomBytes(32), reader = new LengthPrefixedFrameReader();
  const wire: Array<{ method: string; params: Record<string, any>; result?: any }> = [];
  const pending = new Set<Promise<void>>(), sourceClosed = deferred();
  let authenticated = false;
  server.on('data', chunk => reader.push(chunk));
  const serve = async (frame: Buffer) => {
    const raw = frame.toString('utf8'), value = JSON.parse(raw);
    if (!authenticated) {
      expect(value).toMatchObject({ v: 1, type: 'proof', generation: '7' });
      expect(verifyPipeProofV1(capability, 'mobilecodex/desktop-runtime-ipc-v1', nonce, Buffer.from(value.proof, 'base64url'))).toBe(true);
      authenticated = true; return;
    }
    const seen = { method: value.method, params: value.params } as typeof wire[number]; wire.push(seen);
    try {
      let result: unknown;
      const guard = { ...lifetime, assertCallCurrent() { if (Date.now() >= Number(value.deadlineAtMs)) throw Error('IPC_DEADLINE'); } };
      if (value.method.startsWith('team.visual_')) {
        parseTeamVisualSourceFrame(raw);
        result = value.method.startsWith('team.visual_source.')
          ? await pcSource.call(value.method, value.params, guard)
          : await pcMobile.call(value.method, value.params, guard);
      } else {
        expect(['session.open', 'event_stream.open', 'session.close']).toContain(value.method); result = {};
      }
      seen.result = JSON.parse(JSON.stringify(result));
      server.write(encodeLengthPrefixed(Buffer.from(JSON.stringify({ schemaVersion: 1, type: 'response', ref: value.id, result }))));
      if (value.method === 'team.visual_source.close') sourceClosed.resolve();
    } catch (error) {
      server.write(encodeLengthPrefixed(Buffer.from(JSON.stringify({ schemaVersion: 1, type: 'error', ref: value.id,
        error: { code: (error as { code?: string }).code ?? 'SOURCE_REJECTED', message: (error as Error).message } }))));
    }
  };
  const peerErrors: unknown[] = [];
  reader.on('frame', frame => { const work = serve(frame); pending.add(work);
    void work.then(() => pending.delete(work), error => { pending.delete(work); peerErrors.push(error); client.destroy(error as Error); }); });
  server.write(encodeLengthPrefixed(Buffer.from(JSON.stringify({ v: 1, type: 'challenge', nonce: nonce.toString('base64url'),
    proof: createPipeServerProofV1(capability, 'mobilecodex/desktop-runtime-ipc-v1', nonce).toString('base64url') }))));
  const adapter = new DesktopRuntimeIpcAdapter({ capability, hostClientInstanceId: randomUUID(), connector: async () => client });
  cleanup.push(async () => { pcMobile.dispose(); pcSource.dispose(); await Promise.allSettled([...pending]);
    // Duplex.from owns the paired streams. Destroying both immediately after
    // stop() races their normal half-close and manufactures ABORT_ERR. Observe
    // both completions before ending either side; any stream error still fails.
    await Promise.all([finished(client), finished(server), adapter.stop('host_stop').then(() => {
      sessionCurrent = false; server.end();
    })]);
    expect(peerErrors).toEqual([]); });
  await adapter.start();

  const authorization = { siteBaseURL: 'https://answer.test', accessToken: 'synthetic-joint-fixture', answerUserId: 'answer', authGeneration: '1' };
  const getAuthorization = async () => { checkOwner(); return { ...authorization }; };
  const uploads = new Map<string, Buffer>(), assetKeys = new Map<string, Buffer>(), fetchMethods: string[] = [];
  let nextAsset = 0;
  let putHook: () => Promise<void> = async () => {};
  const publisher = new HostTeamVisualOriginalPublisherV1({ authorization: { getAuthorization }, now: () => instant,
    routeCodec: { protectAssetSecret: (_session, _connection, context, value) => {
      if (context.startsWith('asset-key:')) assetKeys.set(context.split(':')[1], Buffer.from(value, 'base64url'));
      return 'fixture-wrapped-original-route';
    } }, fetchImpl: (async (url, init) => {
      fetchMethods.push(init!.method!);
      if (init?.method === 'PUT') { uploads.set(new URL(String(url)).pathname.slice(1), Buffer.from(init.body as Buffer)); await putHook(); return new Response(null, { status: 200 }); }
      if (String(url).endsWith('/complete')) return json({ createdAtMs: String(instant), expiresAtMs: String(instant + 300000) });
      const assetId = 'joint-' + ++nextAsset;
      return json({ assetId, uploadUrl: 'https://oss.test/' + assetId, requiredHeaders: {}, expiresAtMs: String(instant + 250000), completeToken: 'fixture-complete' });
    }) as typeof fetch });
  const registry = new TerminalRouteRegistry('7', { revision: '1', enabled: true, auditState: 'ready' });
  const registration: TerminalNetworkRouteRegistrationV1 = { terminalId: '7', routeSessionId: randomUUID(), routeConnectionId: randomUUID(),
    mobileClientInstanceId: randomUUID(), desktopBindId: randomUUID(), connectionEpoch: '1', ownershipRevision: '1',
    localControlPolicyRevision: '1', authorizationProfile: 'read_write', routeAuthorizationExpiresAtMs: String(instant + 600000), nextMobileE2eSequence: '1' };
  registry.establish(registration);
  const service = new HostTeamVisualReviewServiceV1({ runtime: adapter, authorization: { getAuthorization }, publisher, now: () => instant });
  cleanup.push(async () => { for (const release of releaseHolds) release();
    service.close(); registry.close({ scope: 'all', routeSessionId: null, routeConnectionId: null, reasonCode: 'fixture_done' });
    await Promise.allSettled([...pending]); for (const key of assetKeys.values()) key.fill(0); });
  let sequence = 0;
  const dispatch = (action: TeamVisualReviewAction, extra: Record<string, unknown>) => {
    const context = { ...registration, e2eSequence: String(++sequence), rpcId: randomUUID(), deadlineAtMs: String(Date.now() + 120000) };
    const params = TeamVisualReviewRequestSchemas[action].parse({ ...scope, ...extra });
    registry.validateAndAdvance(context, { v: 1, type: 'request', id: context.rpcId, action,
      payload: JSON.stringify(params), seq: sequence, ts: Date.now() });
    const route = registry.captureCurrentRoute(context), abort = new AbortController();
    const assertLifetime = () => route.assertCurrent();
    const input: TeamVisualReviewDispatchV1 = { action, params,
      context, route, signal: abort.signal, assertLifetime, assertHostCurrent() {},
      assertCurrent() { assertLifetime(); if (Date.now() >= Number(context.deadlineAtMs) || abort.signal.aborted) throw Error('RPC_EXPIRED'); } };
    return service.dispatch(input);
  };
  const list = () => dispatch('team.visual_review.list', { afterCandidateId: '' }) as Promise<{ candidates: TeamVisualReviewCandidate[] }>;
  const commandId = randomUUID(), displayCommand = randomUUID();
  const open = (candidate: TeamVisualReviewCandidate, command = commandId) => dispatch('team.visual_review.open', {
    sourceRunId: candidate.sourceRunId, candidateId: candidate.candidateId, commandId: command }) as Promise<TeamVisualReviewOpen>;
  const access = (review: TeamVisualReviewOpen, imageId: string) => dispatch('team.visual_review.image_access', {
    reviewSessionId: review.reviewSessionId, imageId }) as Promise<{ remoteAsset: RemoteAssetRefV1 }>;
  const observation = (review: TeamVisualReviewOpen) => ({ commandId: displayCommand, reviewSessionId: review.reviewSessionId,
    displayGeneration: 1, images: review.images.map((image, index) => ({ imageId: image.imageId, displayEventId: 'joint-observed-' + index,
      decodedWidth: image.widthPx, decodedHeight: image.heightPx, displayedAtMs: instant + 1 })) });
  const capture = () => {
    const prepared = wire.find(v => v.method === 'team.visual_source.prepare')!.result;
    return pcSource.capturePrepared({ ...scope, leaseId: prepared.leaseId, galleryId: prepared.galleryId }, lifetime);
  };
  return { service, adapter, pcMobile, pcSource, registry, registration, directory, wire, naRequests, proofs, fetchMethods, uploads, assetKeys,
    list, open, access, dispatch, observation, capture, original, sourceClosed, scope, lifetime,
    signatures: () => signatures, inspections: () => inspections,
    loseACK() { loseReceiptACK = true; }, changeOwner() { ownerCurrent = false; },
    holdPUT(fn: typeof putHook, release: () => void) { putHook = fn; releaseHolds.add(release); },
    holdSign(fn: typeof signHook, release: () => void) { signHook = fn; releaseHolds.add(release); },
    revoke() { registry.close({ scope: 'route', routeSessionId: registration.routeSessionId, routeConnectionId: registration.routeConnectionId, reasonCode: 'mobile_disconnected' }); },
  };
}
async function opened(f: Awaited<ReturnType<typeof fixture>>) { return f.open((await f.list()).candidates[0]); }
async function published(f: Awaited<ReturnType<typeof fixture>>, review: TeamVisualReviewOpen) {
  for (const image of review.images) {
    const { remoteAsset: asset } = await f.access(review, image.imageId);
    const cipherPath = join(f.directory, asset.assetId + '.aotf'), plaintextPath = join(f.directory, asset.assetId + '.png');
    await writeFile(cipherPath, f.uploads.get(asset.assetId)!);
    await decryptAotfFileV1({ ciphertextPath: cipherPath, plaintextPartPath: plaintextPath, assetId: asset.assetId,
      direction: 'desktop_to_mobile', mediaType: asset.mediaType, key: f.assetKeys.get(asset.assetId)!,
      expectedChunkSize: asset.encryption.chunkSize, expectedPlaintextSize: image.sizeBytes, expectedPlaintextSha256: image.sha256 });
    const plain = await readFile(plaintextPath); expect(plain.equals(f.original)).toBe(true);
    expect(PNG.sync.read(plain)).toMatchObject({ width: image.widthPx, height: image.heightPx });
  }
}

describe('cross-repository Windows source → Host publication → mobile display receipt', () => {
  it('runs the real components through exact IPC JSON and decrypts every full original before displayed and close', async () => {
    const f = await fixture(), review = await opened(f), capture = f.capture();
    expect(review.sourceRunId).not.toBe(id('9')); expect(review.approval).toBe('not_approved');
    expect(f.signatures()).toBe(0); expect(f.uploads.size).toBe(0); expect(f.inspections()).toBe(2);
    await published(f, review); capture.assertOriginalsRead();
    expect(f.fetchMethods).toEqual(['POST', 'PUT', 'POST', 'POST', 'PUT', 'POST']);
    expect(f.wire.filter(v => v.method === 'team.visual_source.read').map(v => [v.params.imageId, v.params.offset]))
      .toEqual([['design', 0], ['design', 262144], ['other', 0], ['other', 262144]]);
    const observations = f.observation(review), receipt = await f.dispatch('team.visual_review.displayed', observations);
    expect(receipt).toMatchObject({ schema: 'team-visual-review-receipt/v1', reviewSessionId: review.reviewSessionId,
      challengeId: review.challengeId, manifestDigest: review.manifestDigest, galleryDigest: review.galleryDigest, approval: 'not_approved' });
    expect(f.wire.find(v => v.method === 'team.visual_mobile.open')!.result).toEqual(review);
    expect(f.wire.find(v => v.method === 'team.visual_mobile.displayed')!.params.images).toEqual(observations.images);
    expect(f.wire.find(v => v.method === 'team.visual_mobile.displayed')!.result).toEqual(receipt);
    expect(f.signatures()).toBe(1); expect(f.proofs).toHaveLength(1);
    expect(f.wire.every(v => !('path' in v.params) && !('url' in v.params) && !('owner' in v.params))).toBe(true);
    const close = { reviewSessionId: review.reviewSessionId };
    await expect(f.dispatch('team.visual_review.close', close)).resolves.toMatchObject({ closed: true });
    await expect(f.dispatch('team.visual_review.close', close)).resolves.toMatchObject({ closed: true });
    expect(capture.signal.aborted).toBe(true); expect(() => capture.assertOriginalsRead()).toThrow();
    expect(f.wire.filter(v => v.method === 'team.visual_source.close')).toHaveLength(1);
  });

  it('rejects a displayed report at Host and Windows until every contiguous original byte has been read', async () => {
    const f = await fixture(), review = await opened(f), capture = f.capture(), event = f.observation(review);
    await expect(f.dispatch('team.visual_review.displayed', event)).rejects.toThrow();
    const common = f.wire.find(v => v.method === 'team.visual_mobile.open')!.params;
    const privateScope = { ...f.scope, leaseId: common.leaseId, galleryId: common.galleryId };
    await f.adapter.call('team.visual_source.read', { ...privateScope, imageId: 'design', offset: 262144 }, 1000);
    expect(() => capture.assertOriginalsRead()).toThrow();
    await expect(f.adapter.call('team.visual_mobile.displayed', { ...privateScope, ...event }, 1000)).rejects.toThrow();
    expect(f.signatures()).toBe(0); expect(f.proofs).toHaveLength(0);
    await published(f, review); capture.assertOriginalsRead();
    await expect(f.dispatch('team.visual_review.displayed', event)).resolves.toMatchObject({ approval: 'not_approved' });
  });

  it('replays identical commands and lost ACK with the same signed proof, rejecting different bodies', async () => {
    const f = await fixture(), candidate = (await f.list()).candidates[0], review = await f.open(candidate);
    expect(await f.open(candidate)).toEqual(review);
    await expect(f.open(candidate, randomUUID())).rejects.toThrow();
    expect(f.naRequests.filter(v => v.action === 'visual_display_challenge_create')).toHaveLength(1);
    await published(f, review); const event = f.observation(review); f.loseACK();
    await expect(f.dispatch('team.visual_review.displayed', event)).rejects.toThrow('ACK_LOST_AFTER_NA_COMMIT');
    const receipt = await f.dispatch('team.visual_review.displayed', event);
    expect(await f.dispatch('team.visual_review.displayed', event)).toEqual(receipt);
    expect(f.proofs).toHaveLength(2); expect(f.proofs[1].equals(f.proofs[0])).toBe(true); expect(f.signatures()).toBe(1);
    await expect(f.dispatch('team.visual_review.displayed', { ...event, images: event.images.map((i, n) => n ? i : { ...i, displayEventId: 'changed' }) })).rejects.toThrow();
    expect(f.proofs).toHaveLength(2);
  });

  it('closes the actual Windows source and display while a revoked mobile route has an upload in flight', async () => {
    const f = await fixture(), review = await opened(f), capture = f.capture(), entered = deferred(), release = deferred();
    f.holdPUT(async () => { entered.resolve(); await release.promise; }, release.resolve);
    const pending = f.access(review, review.images[0].imageId), rejected = expect(pending).rejects.toThrow();
    try {
      await entered.promise; f.revoke(); await f.sourceClosed.promise;
      expect(capture.signal.aborted).toBe(true); expect(() => capture.assertCurrent()).toThrow();
      release.resolve(); await rejected;
    } finally { release.resolve(); await Promise.allSettled([pending, rejected]); }
    expect(f.signatures()).toBe(0); expect(f.proofs).toHaveLength(0); expect(f.assetKeys.size).toBe(0);
    expect(f.fetchMethods).toEqual(['POST', 'PUT']);
    const common = f.wire.find(v => v.method === 'team.visual_mobile.open')!.params;
    await expect(f.adapter.call('team.visual_mobile.displayed', { ...f.scope, leaseId: common.leaseId, galleryId: common.galleryId,
      ...f.observation(review) }, 1000)).rejects.toThrow();
  });

  it('rejects owner changes after publication before any new signature or receipt', async () => {
    const f = await fixture(), review = await opened(f); await published(f, review); f.changeOwner();
    await expect(f.dispatch('team.visual_review.displayed', f.observation(review))).rejects.toThrow();
    expect(f.signatures()).toBe(0); expect(f.proofs).toHaveLength(0);
  });

  it('carries source close over the real adapter while the Windows displayed request is busy signing', async () => {
    const f = await fixture(), review = await opened(f); await published(f, review);
    const capture = f.capture(), entered = deferred(), release = deferred();
    f.holdSign(async () => { entered.resolve(); await release.promise; }, release.resolve);
    const pending = f.dispatch('team.visual_review.displayed', f.observation(review)), rejected = expect(pending).rejects.toThrow();
    try {
      await entered.promise;
      await expect(f.dispatch('team.visual_review.close', { reviewSessionId: review.reviewSessionId })).resolves.toMatchObject({ closed: true });
      expect(capture.signal.aborted).toBe(true);
      release.resolve(); await rejected;
    } finally { release.resolve(); await Promise.allSettled([pending, rejected]); }
    expect(f.signatures()).toBe(0); expect(f.proofs).toHaveLength(0);
    expect(f.wire.filter(v => v.method === 'team.visual_source.close')).toHaveLength(1);
  });
});
