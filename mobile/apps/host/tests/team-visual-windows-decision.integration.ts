import { generateKeyPairSync, randomBytes, randomUUID, sign, verify } from 'node:crypto';
import { mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { join, resolve, sep } from 'node:path';
import { Duplex, PassThrough } from 'node:stream';
import { finished } from 'node:stream/promises';
import { PNG } from 'pngjs';
import { DatabaseSync } from 'node:sqlite';
import { TeamVisualMobileDecisionIPC, TEAM_VISUAL_MOBILE_DECISION_METHODS, type TeamVisualMobileDecisionMethod } from '@windows-team/team-visual-mobile-decision-ipc';
import { TeamVisualDecisionJournal } from '@windows-team/team-visual-decision-journal';
import { mobileDecisionKey } from '@windows-team/team-visual-mobile-decision-client';
import { existingTeamVisualDecisionIdentity } from '@windows-team/team-visual-decision-identity';
import { HostTeamVisualDecisionServiceV1 } from '../src/terminal-ipc/team-visual-decision-service.js';
import type { TeamVisualDecisionDispatchV1 } from '../src/terminal-ipc/team-visual-decision-dispatch.js';
import { TeamVisualDecisionRequestSchemas, TeamVisualDecisionResponseSchemas,
  type TeamVisualDecisionAction, type TeamVisualDecisionReady, type TeamVisualRevokeReady,
  type TeamVisualDecisionRecord } from '@codex-mobile/protocol';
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
 * Real: Host review/decision services, source/publisher/AOTF/IPC adapter; SQLite
 * durable decision journal and existing Ed25519 identity; Windows source/browser/
 * protected gallery/mobile IPC/display client. Fixtures: NA, OSS, account, the
 * native inspect_image result and ephemeral Ed25519 identity. Observations are
 * synthetic; this does not exercise Electron, RN display, installed IPC or NA. */
const SCRATCH = 'D:/team-scratch/team-windows-visual-decision-integration-20261003/fixtures';
const cleanup: Array<() => Promise<void>> = [];
afterEach(async () => {
  const failures: unknown[] = [];
  for (const close of cleanup.splice(0).reverse()) { try { await close(); } catch (error) { failures.push(error); } }
  if (failures.length) throw new AggregateError(failures, 'Joint fixture cleanup failed');
});
function deferred() { let resolve!: () => void; const promise = new Promise<void>(r => { resolve = r; }); return { promise, resolve }; }
const json = (value: unknown) => new Response(JSON.stringify(value));

async function fixture(metadataReviewReady = false) {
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
  const instant = Date.now(); let clock = instant; const physical = resolvePhysicalWorkspace(directory);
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
  let decisionSignHook: () => Promise<void> = async () => {};
  let decisionSignatures = 0, decisionVersion = 0, loseDecisionACK = false, postStatus = 200, lookupStatus = 200;
  const decisionRecords = new Map<string, TeamVisualDecisionRecord>();
  const response = (data: unknown) => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) });
  const unavailable = (status: number) => ({ status, body: Buffer.from(JSON.stringify({ success: false,
    error: { code: status === 404 ? 'team_visual_decision_not_found' : 'fixture_unavailable', message: 'fixture' } })) });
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
      } else if (request.action === 'visual_display_receipt_record') {
        const raw = Buffer.from(request.body!), proof = JSON.parse(raw.toString()), p = proof.display_payload;
        expect(proof.device_public_key).toBe(publicKey);
        expect(verify(null, Buffer.from('team-visual-display-event/v1\n' + teamBytesDigest(canonicalJSON(p))),
          keys.publicKey, Buffer.from(proof.device_signature, 'base64'))).toBe(true);
        expect(p.surface_kind).toBe('windows_mobile'); expect(p.images).toHaveLength(2);
        proofs.push(Buffer.from(raw));
        data = { display_receipt_id: p.display_receipt_id, challenge_id: p.challenge_id, receipt_digest: teamBytesDigest(canonicalJSON(p)),
          manifest_digest: p.manifest_digest, gallery_digest: p.gallery_digest, replayed: proofs.length > 1 };
        if (loseReceiptACK) { loseReceiptACK = false; throw Error('ACK_LOST_AFTER_NA_COMMIT'); }
      } else if (request.action === 'visual_decision_lookup') {
        if (lookupStatus !== 200) return unavailable(lookupStatus);
        const found = decisionRecords.get(request.candidateId!); return found ? response(found) : unavailable(404);
      } else if (request.action === 'visual_decision_get' || request.action === 'visual_decision_revoke_context') {
        const found = [...decisionRecords.values()].find(record => record.decision_id === request.candidateId);
        if (!found) return unavailable(404);
        return response(request.action === 'visual_decision_get' ? found : { schema: 'team-visual-revoke-context/v1',
          project_id: f.source.projectId, session_id: 'original-approval-session', device_binding_digest: sha('e'),
          issued_at_ms: clock, expires_at_ms: clock + 60000, decision: found });
      } else {
        expect(['visual_decision_submit', 'visual_decision_revoke']).toContain(request.action);
        const raw = Buffer.from(request.body!).toString('utf8'), body = JSON.parse(raw), revoke = request.action === 'visual_decision_revoke';
        const event = revoke ? body.payload : body.native_event_payload;
        expect(verify(null, Buffer.from((revoke ? 'team-visual-revoke-event/v1\n' : 'team-visual-user-event/v1\n')
          + teamBytesDigest(canonicalJSON(event))), keys.publicKey, Buffer.from(body.device_signature, 'base64'))).toBe(true);
        expect(body.device_public_key).toBe(publicKey); expect(event.surface_kind).toBe('windows_mobile');
        if (postStatus !== 200) return unavailable(postStatus);
        const value = revoke ? body.payload : body.decision === 'approve' ? JSON.parse(body.decision_raw) : body.reject_payload;
        expect(value.expected_decision_version).toBe(decisionVersion);
        const decision = revoke ? 'revoke' : body.decision, version = ++decisionVersion, decisionId = id(String(version));
        const record: TeamVisualDecisionRecord = { decision_id: decisionId, scope_id: id('7'), candidate_id: f.candidate.candidate_id,
          recorded_version: version, decision, state_ids: value.state_ids, requirement_ids: ['layout'], request_raw_sha256: teamBytesDigest(raw),
          created_at_ms: clock, replayed: false, current_scope_version: version,
          effective_states: value.state_ids.map((state: string) => ({ state_id: state, page_id: 'design-page', candidate_id: f.candidate.candidate_id,
            decision_id: decisionId, decision_version: version, manifest_digest: f.candidate.digest, state_inputs_digest: sha('f'),
            requirement_ids: ['layout'], state: decision === 'approve' ? 'approved' : decision === 'reject' ? 'rejected' : 'revoked' })) };
        if (revoke) for (const old of decisionRecords.values()) {
          old.current_scope_version = version;
          old.effective_states = old.effective_states.map(state => record.effective_states.find(next => next.state_id === state.state_id) ?? state);
        }
        decisionRecords.set(value.idempotency_key, record);
        if (loseDecisionACK) { loseDecisionACK = false; throw Error('DECISION_ACK_LOST_AFTER_NA_COMMIT'); }
        return response(record);
      }
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) };
    },
  };
  const pcSource = new TeamVisualSourceIPC({ now: () => clock, browser: async (threadId, signal) => {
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
  const pcMobile = new TeamVisualMobileIPC({ source: pcSource, now: () => clock, identity: capture => ({ devicePublicKey: publicKey,
    sign: async (message, check) => { await signHook(); capture.assertCurrent(); checkOwner(); check(); signatures++; return sign(null, message, keys.privateKey); } }) });
  const sqlitePath = join(directory, 'decision-facts.sqlite'), accountScope = sha('a');
  let database = new DatabaseSync(sqlitePath), decisionJournal = new TeamVisualDecisionJournal(database, accountScope, f.source.projectId);
  const decisionOwner = new AbortController();
  const existingIdentity = existingTeamVisualDecisionIdentity({ readExistingKey: () => Buffer.from(keys.privateKey.export({ type: 'pkcs8', format: 'pem' })), assertHost: checkOwner });
  const buildDecision = () => new TeamVisualMobileDecisionIPC({ reviews: pcMobile, now: () => clock,
    context: async (projectId, guard) => { expect(projectId).toBe(f.source.projectId); guard.assertCurrent(); checkOwner();
      return { journal: decisionJournal, transport, signal: decisionOwner.signal, assertCurrent: checkOwner }; },
    identity: () => ({ ...existingIdentity, sign: async (message, check) => {
      await decisionSignHook(); check(); checkOwner(); decisionSignatures++; return existingIdentity.sign(message, check);
    } }),
  });
  let pcDecision = buildDecision();
  cleanup.push(async () => { pcDecision.dispose(); decisionOwner.abort(); database.close(); });
  const identity = {}, lifetime: TeamVisualSourceGuard = { identity,
    assertCurrent() { if (!sessionCurrent) throw Error('IPC_SESSION_CHANGED'); }, assertCallCurrent() {} };

  // Exercise the existing adapter's serialization/framing/authentication rather
  // than a replacement call() that hands JS objects to the Windows products.
  const tx = new PassThrough(), rx = new PassThrough();
  const client = Duplex.from({ readable: rx, writable: tx }), server = Duplex.from({ readable: tx, writable: rx });
  const capability = { pipePath: '\\\\.\\pipe\\joint-visual-fixture', generation: 7n, bootstrapSecret: randomBytes(32) };
  const nonce = randomBytes(32), reader = new LengthPrefixedFrameReader();
  const wire: Array<{ method: string; params: Record<string, any>; result?: any }> = [];
  const pending = new Set<Promise<void>>(), sourceClosed = deferred(), decisionClosed = deferred();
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
          : (TEAM_VISUAL_MOBILE_DECISION_METHODS as readonly string[]).includes(value.method)
            ? await pcDecision.call(value.method as TeamVisualMobileDecisionMethod, value.params, guard)
            : await pcMobile.call(value.method, value.params, guard);
      } else {
        expect(['session.open', 'event_stream.open', 'session.close']).toContain(value.method); result = {};
      }
      seen.result = JSON.parse(JSON.stringify(result));
      server.write(encodeLengthPrefixed(Buffer.from(JSON.stringify({ schemaVersion: 1, type: 'response', ref: value.id, result }))));
      if (value.method === 'team.visual_source.close') sourceClosed.resolve();
      if (value.method === 'team.visual_mobile.decision_close') decisionClosed.resolve();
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
  cleanup.push(async () => { pcDecision.dispose(); pcMobile.dispose(); pcSource.dispose(); await Promise.allSettled([...pending]);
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
  const publisher = new HostTeamVisualOriginalPublisherV1({ authorization: { getAuthorization }, now: () => clock,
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
  const service = new HostTeamVisualReviewServiceV1({ runtime: adapter, authorization: { getAuthorization }, publisher, now: () => clock });
  const decisions = new HostTeamVisualDecisionServiceV1({ runtime: adapter, authorization: { getAuthorization },
    captureReview: input => service.captureDecisionReview(input), now: () => clock });
  cleanup.push(async () => { for (const release of releaseHolds) release();
    decisions.close();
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
      context, route, signal: abort.signal, metadataReviewReady, assertLifetime, assertHostCurrent() {},
      assertCurrent() { assertLifetime(); if (Date.now() >= Number(context.deadlineAtMs) || abort.signal.aborted) throw Error('RPC_EXPIRED'); } };
    return service.dispatch(input);
  };
  const dispatchDecision = async (action: TeamVisualDecisionAction, extra: Record<string, unknown>) => {
    const context = { ...registration, e2eSequence: String(++sequence), rpcId: randomUUID(), deadlineAtMs: String(Date.now() + 120000) };
    const params = TeamVisualDecisionRequestSchemas[action].parse({ ...scope, ...extra });
    registry.validateAndAdvance(context, { v: 1, type: 'request', id: context.rpcId, action,
      payload: JSON.stringify(params), seq: sequence, ts: Date.now() });
    const route = registry.captureCurrentRoute(context), abort = new AbortController(), assertLifetime = () => route.assertCurrent();
    const input: TeamVisualDecisionDispatchV1 = { action, params, context, route, signal: abort.signal, assertLifetime, assertHostCurrent() {},
      assertCurrent() { assertLifetime(); if (Date.now() >= Number(context.deadlineAtMs) || abort.signal.aborted) throw Error('RPC_EXPIRED'); } };
    const result = await decisions.dispatch(input);
    return TeamVisualDecisionResponseSchemas[action].parse(JSON.parse(JSON.stringify(result)));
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
  return { service, decisions, adapter, pcMobile, pcSource, registry, registration, directory, wire, naRequests, proofs, fetchMethods, uploads, assetKeys,
    dispatchDecision, decisionClosed, decisionRecords, projectId: f.source.projectId,
    decisionJournal: () => decisionJournal, decisionSignatures: () => decisionSignatures,
    tick() { clock += 10; }, clock: () => clock,
    loseDecisionACK() { loseDecisionACK = true; }, lookupStatus(value: number) { lookupStatus = value; }, postStatus(value: number) { postStatus = value; },
    holdDecisionSign(fn: typeof decisionSignHook, release: () => void) { decisionSignHook = fn; releaseHolds.add(release); },
    reopenDecisionJournal() {
      decisions.close(); pcDecision.dispose(); database.close(); database = new DatabaseSync(sqlitePath);
      decisionJournal = new TeamVisualDecisionJournal(database, accountScope, f.source.projectId); pcDecision = buildDecision();
      registry.close({ scope: 'all', routeSessionId: null, routeConnectionId: null, reasonCode: 'fixture_reconnect' });
      registration.routeSessionId = randomUUID(); registration.routeConnectionId = randomUUID(); registration.nextMobileE2eSequence = '1'; sequence = 0;
      registry.establish(registration);
    },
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


async function prepared(f: Awaited<ReturnType<typeof fixture>>, decision: 'approve' | 'reject' = 'approve') {
  const review = await opened(f);
  if (decision === 'approve') { await published(f, review); await f.dispatch('team.visual_review.displayed', f.observation(review)); }
  f.tick();
  const ready = await f.dispatchDecision('team.visual_review.prepare_decision', { reviewSessionId: review.reviewSessionId, decision }) as TeamVisualDecisionReady;
  return { review, ready, event: { projectId: ready.projectId, reviewSessionId: ready.reviewSessionId, presentationId: ready.presentationId,
    displayGeneration: ready.displayGeneration, decision, actionNonce: ready.actionNonce, commandId: randomUUID(), eventId: randomUUID(),
    inputText: decision === 'approve' ? '确认采用当前设计' : '不采用当前设计', tapAtMs: f.clock(), foregroundGeneration: 1 } };
}
const decisionRequests = (f: Awaited<ReturnType<typeof fixture>>) => f.naRequests.filter(request => request.action.startsWith('visual_decision_'));

describe('cross-repository mobile Host → Windows durable visual decisions', () => {
  it('preserves the original reject nonce when an already displayed original fails a later approval preparation', async () => {
    const f = await fixture(true), review = await opened(f);
    await published(f, review); await f.dispatch('team.visual_review.displayed', f.observation(review)); f.tick();
    const ready = await f.dispatchDecision('team.visual_review.prepare_decision', {
      reviewSessionId: review.reviewSessionId, decision: 'reject' }) as TeamVisualDecisionReady;
    const event = { projectId: ready.projectId, reviewSessionId: ready.reviewSessionId, presentationId: ready.presentationId,
      displayGeneration: ready.displayGeneration, decision: 'reject', actionNonce: ready.actionNonce,
      commandId: randomUUID(), eventId: randomUUID(), inputText: '不采用当前设计', tapAtMs: f.clock(), foregroundGeneration: 1 };
    await writeFile(join(f.directory, 'assets/design.png'), Buffer.alloc(f.original.length, 0));
    await expect(f.dispatchDecision('team.visual_review.prepare_decision', {
      reviewSessionId: review.reviewSessionId, decision: 'approve' })).rejects.toMatchObject({ code: 'VISUAL_ORIGINALS_UNAVAILABLE' });
    expect(f.wire.filter(row => row.method === 'team.visual_mobile.decision_close')).toHaveLength(0);
    await expect(f.access(review, review.images[0].imageId)).rejects.toThrow();
    await expect(f.dispatchDecision('team.visual_review.decide', event)).resolves.toMatchObject({ record: { decision: 'reject' } });
    expect(f.decisionJournal().read(mobileDecisionKey(event.commandId))?.state).toBe('recorded');
    expect(f.decisionSignatures()).toBe(1);
    expect(decisionRequests(f).map(row => row.action)).toEqual(['visual_decision_submit']);
  });

  it.each(['missing', 'corrupt'])('opens valid metadata despite %s originals and records an actual signed rejection', async fault => {
    const f = await fixture(true);
    const path = join(f.directory, 'assets/design.png');
    if (fault === 'missing') await rm(path);
    else await writeFile(path, Buffer.alloc(f.original.length, 0));
    const { review, ready, event } = await prepared(f, 'reject');
    expect(f.inspections()).toBe(0); expect(f.uploads.size).toBe(0); expect(ready.displayReceiptId).toBeNull();
    expect(f.wire.some(r => r.method === 'team.visual_source.prepare')).toBe(false);
    const metadata = f.wire.find(r => r.method === 'team.visual_source.metadata')!.result;
    expect(metadata.schema).toBe('team-visual-source-metadata/v1');
    expect(() => f.pcSource.capturePrepared({ ...f.scope, leaseId: metadata.leaseId, galleryId: metadata.galleryId }, f.lifetime)).toThrow();
    await expect(f.access(review, review.images[0].imageId)).rejects.toMatchObject({ code: 'VISUAL_ORIGINALS_UNAVAILABLE' });
    await expect(f.dispatchDecision('team.visual_review.prepare_decision', { reviewSessionId: review.reviewSessionId, decision: 'approve' })).rejects.toThrow();
    // Repairing the file cannot revive this failed byte branch or its approval.
    await writeFile(path, f.original);
    const reads = f.wire.filter(r => r.method === 'team.visual_source.read').length;
    await expect(f.access(review, review.images[1].imageId)).rejects.toThrow();
    expect(f.wire.filter(r => r.method === 'team.visual_source.read')).toHaveLength(reads);
    await expect(f.dispatchDecision('team.visual_review.decide', event)).resolves.toMatchObject({ record: { decision: 'reject' } });
    expect(f.decisionJournal().read(mobileDecisionKey(event.commandId))?.state).toBe('recorded');
    expect(f.decisionSignatures()).toBe(1); expect(f.proofs).toHaveLength(0); expect(f.uploads.size).toBe(0);
  });
  it('lazily freezes complete metadata originals, preserves the wire gallery ID, then approves normally', async () => {
    const f = await fixture(true), { event } = await prepared(f);
    const metadata = f.wire.find(r => r.method === 'team.visual_source.metadata')!.result;
    const chunks = f.wire.filter(r => r.method === 'team.visual_source.read');
    expect(chunks.length).toBeGreaterThan(2);
    expect(chunks.every(r => r.params.galleryId === metadata.galleryId && r.result.galleryId === metadata.galleryId)).toBe(true);
    expect(f.inspections()).toBe(2); expect(f.uploads.size).toBe(2); expect(f.proofs).toHaveLength(1);
    await expect(f.dispatchDecision('team.visual_review.decide', event)).resolves.toMatchObject({ record: { decision: 'approve' } });
  });
  it('recovers a missing-original rejection with lost ACK from the same durable key without preparing another gallery', async () => {
    const f = await fixture(true); await rm(join(f.directory, 'assets/design.png'));
    const { review, event } = await prepared(f, 'reject');
    await expect(f.access(review, review.images[0].imageId)).rejects.toMatchObject({ code: 'VISUAL_ORIGINALS_UNAVAILABLE' });
    f.loseDecisionACK();
    await expect(f.dispatchDecision('team.visual_review.decide', event)).rejects.toMatchObject({ dispatchOutcome: 'unknown' });
    expect(f.decisionJournal().read(mobileDecisionKey(event.commandId))?.state).toBe('sent');
    f.reopenDecisionJournal();
    await expect(f.dispatchDecision('team.visual_review.decision_lookup', { projectId: f.projectId, commandId: event.commandId }))
      .resolves.toMatchObject({ outcome: 'recorded', record: { decision: 'reject' } });
    expect(decisionRequests(f).map(r => r.action)).toEqual(['visual_decision_submit', 'visual_decision_lookup']);
    expect(f.wire.filter(r => r.method === 'team.visual_source.metadata')).toHaveLength(1);
    expect(f.decisionSignatures()).toBe(1);
  });
  it('publishes/decrypts all originals, obtains a real displayed receipt and approves through exact private DTO JSON', async () => {
    const f = await fixture(), { ready, event } = await prepared(f);
    expect(ready.displayReceiptId).not.toBeNull(); expect(f.proofs).toHaveLength(1); expect(f.uploads.size).toBe(2);
    const result = await f.dispatchDecision('team.visual_review.decide', event);
    expect(result).toMatchObject({ schema: 'team-visual-decision-recorded/v1', projectId: f.projectId,
      commandId: event.commandId, eventId: event.eventId, record: { decision: 'approve', state_ids: ['default'], requirement_ids: ['layout'] } });
    const request = decisionRequests(f).at(-1)!, raw = Buffer.from(request.body!).toString(), body = JSON.parse(raw), decision = JSON.parse(body.decision_raw);
    expect(request.runId).not.toBe(id('9')); expect(decision.idempotency_key).toBe(mobileDecisionKey(event.commandId));
    expect(decision.source_event.client_turn_id).toBe('mobile_visual:' + event.eventId);
    expect(decision.source_event.display_receipt_id).toBe(ready.displayReceiptId);
    expect(f.decisionJournal().read(mobileDecisionKey(event.commandId))).toMatchObject({ state: 'recorded', requestRaw: raw });
    const privateRequest = f.wire.find(row => row.method === 'team.visual_mobile.decide')!;
    const { routeLeaseId, ...publicFields } = privateRequest.params;
    expect(routeLeaseId).toEqual(expect.any(String)); expect(publicFields).toEqual({ ...f.scope, ...event }); expect(privateRequest.result).toEqual(result);
    expect(f.decisionSignatures()).toBe(1);
  });
  it('rejects without an original read, display observation or display receipt', async () => {
    const f = await fixture(), { ready, event } = await prepared(f, 'reject');
    expect(ready.displayReceiptId).toBeNull(); expect(f.proofs).toHaveLength(0); expect(f.uploads.size).toBe(0);
    expect(f.wire.some(row => row.method === 'team.visual_source.read')).toBe(false);
    await expect(f.dispatchDecision('team.visual_review.decide', event)).resolves.toMatchObject({ record: { decision: 'reject' } });
    const body = JSON.parse(Buffer.from(decisionRequests(f).at(-1)!.body!).toString());
    expect(body.decision_raw).toBe(''); expect(body.native_event_payload.display_receipt_id).toBe('');
    expect(body.reject_payload.state_ids).toEqual(['default']); expect(f.decisionSignatures()).toBe(1);
  });
  it('reopens the same SQLite after a lost ACK and recovers only by original-key GET on a new route', async () => {
    const f = await fixture(), { event } = await prepared(f); f.loseDecisionACK();
    await expect(f.dispatchDecision('team.visual_review.decide', event)).rejects.toMatchObject({ dispatchOutcome: 'unknown' });
    expect(f.decisionJournal().read(mobileDecisionKey(event.commandId))?.state).toBe('sent');
    await expect(f.dispatchDecision('team.visual_review.decide', event)).rejects.toMatchObject({ dispatchOutcome: 'unknown' });
    f.reopenDecisionJournal();
    const result = await f.dispatchDecision('team.visual_review.decision_lookup', { projectId: f.projectId, commandId: event.commandId });
    expect(result).toMatchObject({ outcome: 'recorded', commandId: event.commandId, record: { recorded_version: 1 } });
    expect(decisionRequests(f).map(r => r.action)).toEqual(['visual_decision_submit', 'visual_decision_lookup']);
    expect(decisionRequests(f).at(-1)?.candidateId).toBe(mobileDecisionKey(event.commandId));
    expect(f.decisionJournal().read(mobileDecisionKey(event.commandId))?.state).toBe('recorded'); expect(f.decisionSignatures()).toBe(1);
  });
  it('forwards route close during the real decision signer await and never posts', async () => {
    const f = await fixture(), { event } = await prepared(f), entered = deferred(), release = deferred();
    f.holdDecisionSign(async () => { entered.resolve(); await release.promise; }, release.resolve);
    const pending = f.dispatchDecision('team.visual_review.decide', event), rejected = expect(pending).rejects.toThrow();
    try {
      await entered.promise; f.revoke(); await f.decisionClosed.promise; release.resolve(); await rejected;
    } finally { release.resolve(); await Promise.allSettled([pending, rejected]); }
    expect(f.wire.some(row => row.method === 'team.visual_mobile.decision_close')).toBe(true);
    expect(decisionRequests(f)).toHaveLength(0); expect(f.decisionSignatures()).toBe(0);
    expect(f.decisionJournal().read(mobileDecisionKey(event.commandId))).toBeUndefined();
  });
  it('uses a fresh revoke context and the original approval session after the original review is closed', async () => {
    const f = await fixture(), { review, event } = await prepared(f);
    await f.dispatchDecision('team.visual_review.decide', event); const original = f.decisionRecords.get(mobileDecisionKey(event.commandId))!;
    await f.dispatch('team.visual_review.close', { reviewSessionId: review.reviewSessionId }); f.tick();
    const ready = await f.dispatchDecision('team.visual_review.prepare_revoke', { projectId: f.projectId,
      decisionId: original.decision_id, stateIds: ['default'] }) as TeamVisualRevokeReady;
    const revoke = { projectId: f.projectId, actionNonce: ready.actionNonce, commandId: randomUUID(), eventId: randomUUID(),
      inputText: '撤回采用当前设计', tapAtMs: f.clock(), foregroundGeneration: 2 };
    await expect(f.dispatchDecision('team.visual_review.revoke', revoke)).resolves.toMatchObject({ record: { decision: 'revoke', recorded_version: 2 } });
    const request = decisionRequests(f).at(-1)!, body = JSON.parse(Buffer.from(request.body!).toString());
    expect(request.runId).toBeUndefined(); expect(body.payload.session_id).toBe('original-approval-session');
    expect(body.payload.device_binding_digest).toBe(sha('e')); expect(body.payload.idempotency_key).toBe(mobileDecisionKey(revoke.commandId));
    expect(body.payload).not.toHaveProperty('reviewSessionId');
    const historical = await f.dispatchDecision('team.visual_review.decision_get', { projectId: f.projectId, decisionId: original.decision_id });
    expect(historical).toMatchObject({ record: { decision: 'approve', recorded_version: 1, current_scope_version: 2,
      effective_states: [{ state: 'revoked', decision_version: 2 }] } });
  });
  it('keeps failed 400/503 writes and reads unknown, accepting only the explicit 404 not-found envelope', async () => {
    for (const status of [400, 503]) {
      const f = await fixture(), { event } = await prepared(f, 'reject'); f.postStatus(status);
      await expect(f.dispatchDecision('team.visual_review.decide', event)).rejects.toMatchObject({ dispatchOutcome: 'unknown' });
      f.lookupStatus(status);
      await expect(f.dispatchDecision('team.visual_review.decision_lookup', { projectId: f.projectId, commandId: event.commandId })).rejects.toThrow();
      expect(f.decisionJournal().read(mobileDecisionKey(event.commandId))?.state).toBe('sent');
      f.lookupStatus(404);
      await expect(f.dispatchDecision('team.visual_review.decision_lookup', { projectId: f.projectId, commandId: event.commandId })).resolves.toMatchObject({ outcome: 'not_found', record: null });
      expect(f.decisionJournal().read(mobileDecisionKey(event.commandId))?.state).toBe('sent');
      expect(decisionRequests(f).map(r => r.action)).toEqual(['visual_decision_submit', 'visual_decision_lookup', 'visual_decision_lookup']);
      expect(f.decisionSignatures()).toBe(1);
    }
  });
});
