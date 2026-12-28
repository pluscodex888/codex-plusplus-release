import { randomBytes, randomUUID } from 'node:crypto';
import { DatabaseSync } from 'node:sqlite';
import { Duplex, PassThrough } from 'node:stream';
import { finished } from 'node:stream/promises';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  TEAM_VISUAL_DECISION_DIRECTORY_ACTION as directoryAction,
  TeamVisualDecisionDirectoryRequestSchema, TeamVisualDecisionDirectoryResponseSchema,
  TeamVisualDecisionRequestSchemas, TeamVisualDecisionResponseSchemas,
  type TeamVisualDecisionRecord, type TeamVisualDecisionSummary,
} from '@codex-mobile/protocol';
import { TeamVisualMobileDecisionDirectoryIPC, TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_METHOD } from '@windows-team/team-visual-mobile-decision-directory';
import { TeamVisualMobileDecisionIPC } from '@windows-team/team-visual-mobile-decision-ipc';
import { TeamVisualDecisionJournal } from '@windows-team/team-visual-decision-journal';
import { parseTeamVisualSourceFrame, type TeamVisualSourceGuard } from '@windows-team/team-visual-source-ipc';
import type { TeamControlRequest, TeamControlTransport } from '@windows-team/team-control-protocol';
import { HostTeamVisualDecisionServiceV1 } from '../src/terminal-ipc/team-visual-decision-service.js';
import type { TeamVisualDecisionDispatchV1 } from '../src/terminal-ipc/team-visual-decision-dispatch.js';
import { DesktopRuntimeIpcAdapter } from '../src/terminal-ipc/desktop-runtime-ipc-adapter.js';
import { createPipeServerProofV1, verifyPipeProofV1 } from '../src/terminal-ipc/pipe-auth.js';
import { LengthPrefixedFrameReader, encodeLengthPrefixed } from '../src/terminal-ipc/framing.js';
import { TerminalRouteRegistry, type TerminalNetworkRouteRegistrationV1 } from '../src/terminal-ipc/terminal-route-registry.js';

/** Cross-repository source gate, intentionally outside ordinary *.test.ts.
 * Real: validated/captured Host routes, decision service, authenticated framed
 * IPC adapter, Windows directory/typed TeamControl consumer, and optional old
 * decision_get with its actual SQLite journal/client. The peer is an in-process
 * concurrent Duplex, not the installed PC dispatcher or named-pipe scheduler.
 * Fixtures: current account/project context and NA response bytes/statuses.
 * This does not prove NA SQL authorization, GW HTTP routing, UI or installation.
 * Directory-only fixtures never construct a journal, review or signer. */
const cleanup: Array<() => Promise<void>> = [];
afterEach(async () => {
  const errors: unknown[] = [];
  for (const stop of cleanup.splice(0).reverse()) {
    try { await stop(); } catch (error) { errors.push(error); }
  }
  if (errors.length) throw new AggregateError(errors, 'Directory joint cleanup failed');
});
const id = (n: number) => n.toString(16).padStart(32, '0');
const sha = (n: number) => n.toString(16).padStart(64, '0');
function deferred() {
  let resolve!: () => void;
  const promise = new Promise<void>(done => { resolve = done; });
  return { promise, resolve };
}

async function fixture(withDecisionGet = false) {
  const scope = { expectedRuntimeInstanceId: randomUUID(), expectedAppServerInstanceId: randomUUID(), threadId: 'directory-joint' };
  const projectId = id(1), first: TeamVisualDecisionSummary[] = Array.from({ length: 20 }, (_, index) => ({
    decision_id: id(40 - index), scope_id: id(2), candidate_id: id(3), recorded_version: 1,
    decision: index === 0 ? 'approve' : 'reject', created_at_ms: 100,
  }));
  const last: TeamVisualDecisionSummary = { ...first[0], decision_id: id(20), created_at_ms: 99 };
  const original: TeamVisualDecisionRecord = {
    ...first[0], state_ids: ['default'], requirement_ids: ['layout'], request_raw_sha256: sha(4),
    replayed: false, current_scope_version: 2,
    effective_states: [{ state_id: 'default', page_id: 'page', candidate_id: id(3), decision_id: id(50),
      decision_version: 2, manifest_digest: sha(5), state_inputs_digest: sha(6), requirement_ids: ['layout'], state: 'revoked' }],
  };
  const response = (data: unknown) => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) });
  const notFound = () => ({ status: 404, body: Buffer.from(JSON.stringify({ success: false,
    error: { code: 'team_visual_decision_not_found', message: 'fixture owner/project/cursor not found' } })) });
  const naRequests: TeamControlRequest[] = [];
  let ownerGeneration = 1, sessionCurrent = true;
  let beforeResponse: () => Promise<void> = async () => {};
  let rewritePage: (page: Record<string, unknown>) => unknown = page => page;
  const releaseHolds = new Set<() => void>();
  const transport: TeamControlTransport = {
    teamContextCapabilities: async () => ['team-context/v1'],
    teamControl: async request => {
      naRequests.push({ ...request, body: request.body && Uint8Array.from(request.body) });
      expect(request.body).toBeUndefined();
      expect(Object.keys(request).sort()).toEqual(['action', 'body', 'candidateId', 'projectId']);
      await beforeResponse();
      // NA ownership/cursor decisions are explicit fixtures. The production
      // consumer must preserve their failures instead of inventing an empty page.
      if (request.projectId !== projectId) return notFound();
      if (request.action === 'visual_decision_directory') {
        if (request.candidateId === '') return response(rewritePage({ schema: 'team-visual-decision-directory/v1',
          project_id: projectId, decisions: structuredClone(first), next_decision_id: first.at(-1)!.decision_id }));
        if (request.candidateId === first.at(-1)!.decision_id) return response(rewritePage({ schema: 'team-visual-decision-directory/v1',
          project_id: projectId, decisions: [structuredClone(last)], next_decision_id: '' }));
        return notFound();
      }
      expect(request.action).toBe('visual_decision_get');
      return request.candidateId === original.decision_id ? response(original) : notFound();
    },
  };
  const account = new AbortController();
  const context = async (_project: string, guard: TeamVisualSourceGuard) => {
    guard.assertCurrent(); guard.assertCallCurrent();
    const capturedOwner = ownerGeneration;
    return { transport, signal: account.signal, assertCurrent() {
      guard.assertCurrent(); guard.assertCallCurrent();
      if (capturedOwner !== ownerGeneration) throw Error('PC_OWNER_CHANGED');
    } };
  };
  const pcDirectory = new TeamVisualMobileDecisionDirectoryIPC({ context });
  // The optional existing detail API retains its current context contract. Its
  // signer and review ports are tripwires; listing does not instantiate it.
  const database = withDecisionGet ? new DatabaseSync(':memory:') : undefined;
  const journal = database && new TeamVisualDecisionJournal(database, sha(7), projectId);
  const sign = vi.fn((): never => { throw Error('SIGNER_MUST_NOT_BE_USED'); });
  const captureReview = vi.fn((): never => { throw Error('REVIEW_MUST_NOT_BE_CAPTURED'); });
  const pcDecision = journal && new TeamVisualMobileDecisionIPC({ reviews: { captureDecision: captureReview },
    context: async (project, guard) => ({ ...await context(project, guard), journal }), identity: sign });
  const lifetime: TeamVisualSourceGuard = { identity: {}, assertCallCurrent() {},
    assertCurrent() { if (!sessionCurrent) throw Error('IPC_SESSION_CHANGED'); } };
  const tx = new PassThrough(), rx = new PassThrough();
  const client = Duplex.from({ readable: rx, writable: tx }), server = Duplex.from({ readable: tx, writable: rx });
  const capability = { pipePath: '\\\\.\\pipe\\joint-directory-fixture', generation: 7n, bootstrapSecret: randomBytes(32) };
  const nonce = randomBytes(32), reader = new LengthPrefixedFrameReader();
  const pending = new Set<Promise<void>>(), peerErrors: unknown[] = [];
  const wire: Array<{ method: string; params: Record<string, unknown>; result?: unknown }> = [];
  let authenticated = false;
  server.on('data', chunk => reader.push(chunk));
  const serve = async (frame: Buffer) => {
    const raw = frame.toString('utf8'), value = JSON.parse(raw);
    if (!authenticated) {
      expect(value).toMatchObject({ v: 1, type: 'proof', generation: '7' });
      expect(verifyPipeProofV1(capability, 'mobilecodex/desktop-runtime-ipc-v1', nonce, Buffer.from(value.proof, 'base64url'))).toBe(true);
      authenticated = true; return;
    }
    const seen: typeof wire[number] = { method: value.method, params: value.params }; wire.push(seen);
    try {
      let result: unknown;
      if (value.method.startsWith('team.visual_')) {
        parseTeamVisualSourceFrame(raw);
        expect(value.params).toMatchObject(scope);
        const guard: TeamVisualSourceGuard = { ...lifetime, assertCallCurrent() {
          if (Date.now() >= Number(value.deadlineAtMs)) throw Error('IPC_DEADLINE');
        } };
        if (value.method === TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_METHOD) result = await pcDirectory.call(value.params, guard);
        else {
          expect(value.method).toBe('team.visual_mobile.decision_get');
          if (!pcDecision) throw Error('SIGNED_DECISION_PROVIDER_UNAVAILABLE');
          result = await pcDecision.call('team.visual_mobile.decision_get', value.params, guard);
        }
      } else { expect(['session.open', 'event_stream.open', 'session.close']).toContain(value.method); result = {}; }
      seen.result = JSON.parse(JSON.stringify(result));
      server.write(encodeLengthPrefixed(Buffer.from(JSON.stringify({ schemaVersion: 1, type: 'response', ref: value.id, result }))));
    } catch (error) {
      server.write(encodeLengthPrefixed(Buffer.from(JSON.stringify({ schemaVersion: 1, type: 'error', ref: value.id,
        error: { code: (error as { code?: string }).code ?? 'DIRECTORY_REJECTED', message: (error as Error).message } }))));
    }
  };
  reader.on('frame', frame => {
    const work = serve(frame); pending.add(work);
    void work.then(() => pending.delete(work), error => { pending.delete(work); peerErrors.push(error); client.destroy(error as Error); });
  });
  server.write(encodeLengthPrefixed(Buffer.from(JSON.stringify({ v: 1, type: 'challenge', nonce: nonce.toString('base64url'),
    proof: createPipeServerProofV1(capability, 'mobilecodex/desktop-runtime-ipc-v1', nonce).toString('base64url') }))));
  const adapter = new DesktopRuntimeIpcAdapter({ capability, hostClientInstanceId: randomUUID(), connector: async () => client });
  cleanup.push(async () => {
    for (const release of releaseHolds) release();
    await Promise.allSettled([...pending]);
    await Promise.all([finished(client), finished(server), adapter.stop('host_stop').then(() => {
      sessionCurrent = false; server.end();
    })]);
    pcDecision?.dispose(); account.abort(); database?.close();
    expect(peerErrors).toEqual([]); expect(sign).not.toHaveBeenCalled(); expect(captureReview).not.toHaveBeenCalled();
  });
  await adapter.start();
  const auth = { siteBaseURL: 'https://answer.test', accessToken: 'synthetic-directory-fixture', answerUserId: 'owner', authGeneration: '1' };
  const registry = new TerminalRouteRegistry('7', { revision: '1', enabled: true, auditState: 'ready' });
  const registration: TerminalNetworkRouteRegistrationV1 = { terminalId: '7', routeSessionId: randomUUID(), routeConnectionId: randomUUID(),
    mobileClientInstanceId: randomUUID(), desktopBindId: randomUUID(), connectionEpoch: '1', ownershipRevision: '1',
    localControlPolicyRevision: '1', authorizationProfile: 'read_only', routeAuthorizationExpiresAtMs: String(Date.now() + 600000), nextMobileE2eSequence: '1' };
  registry.establish(registration);
  const service = new HostTeamVisualDecisionServiceV1({ runtime: adapter,
    authorization: { getAuthorization: async () => ({ ...auth }) }, captureReview });
  cleanup.push(async () => { for (const release of releaseHolds) release(); service.close();
    registry.close({ scope: 'all', routeSessionId: null, routeConnectionId: null, reasonCode: 'fixture_done' }); });
  let sequence = 0;
  const dispatch = async (action: typeof directoryAction | 'team.visual_review.decision_get', extra: Record<string, unknown>) => {
    const params = action === directoryAction ? TeamVisualDecisionDirectoryRequestSchema.parse({ ...scope, ...extra })
      : TeamVisualDecisionRequestSchemas[action].parse({ ...scope, ...extra });
    const routeContext = { ...registration, e2eSequence: String(++sequence), rpcId: randomUUID(), deadlineAtMs: String(Date.now() + 30000) };
    registry.validateAndAdvance(routeContext, { v: 1, type: 'request', id: routeContext.rpcId, action,
      payload: JSON.stringify(params), seq: sequence, ts: Date.now() });
    const route = registry.captureCurrentRoute(routeContext), abort = new AbortController();
    const input: TeamVisualDecisionDispatchV1 = { action, params, context: routeContext, route, signal: abort.signal,
      assertHostCurrent: () => lifetime.assertCurrent(), assertLifetime: () => route.assertCurrent(),
      assertCurrent() { route.assertCurrent(); abort.signal.throwIfAborted();
        if (Date.now() >= Number(routeContext.deadlineAtMs)) throw Error('RPC_EXPIRED'); } };
    return service.dispatch(input);
  };
  return { scope, projectId, first, last, original, wire, naRequests, auth, journal, sign, captureReview,
    async list(afterDecisionId = '', requestedProject = projectId) {
      return TeamVisualDecisionDirectoryResponseSchema.parse(await dispatch(directoryAction, { projectId: requestedProject, afterDecisionId }));
    },
    async get(decisionId: string) {
      return TeamVisualDecisionResponseSchemas['team.visual_review.decision_get'].parse(await dispatch('team.visual_review.decision_get', { projectId, decisionId }));
    },
    rewrite(fn: typeof rewritePage) { rewritePage = fn; },
    hold(fn: typeof beforeResponse, release: () => void) { beforeResponse = fn; releaseHolds.add(release); },
    changePCOwner() { ownerGeneration++; },
    replaceSameRoute() {
      registry.close({ scope: 'all', routeSessionId: null, routeConnectionId: null, reasonCode: 'fixture_reconnect' });
      registry.establish(registration); sequence = 0;
    },
  };
}

describe('cross-repository Host to Windows read-only decision directory', () => {
  it('reads both ordered pages through exact private DTO JSON without a signer, review or journal', async () => {
    const f = await fixture(), one = await f.list(), two = await f.list(one.nextDecisionId);
    expect(f.journal).toBeUndefined(); expect(one.decisions).toEqual(f.first); expect(two.decisions).toEqual([f.last]);
    expect(one.nextDecisionId).toBe(f.first.at(-1)!.decision_id); expect(two.nextDecisionId).toBe('');
    expect(f.naRequests).toEqual([
      { action: 'visual_decision_directory', projectId: f.projectId, candidateId: '', body: undefined },
      { action: 'visual_decision_directory', projectId: f.projectId, candidateId: one.nextDecisionId, body: undefined },
    ]);
    const calls = f.wire.filter(row => row.method === TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_METHOD);
    expect(calls.map(row => row.params)).toEqual([{ ...f.scope, projectId: f.projectId, afterDecisionId: '' },
      { ...f.scope, projectId: f.projectId, afterDecisionId: one.nextDecisionId }]);
    expect(calls.map(row => row.result)).toEqual([one, two]);
    expect(Object.keys(one.decisions[0]).sort()).toEqual(['candidate_id', 'created_at_ms', 'decision', 'decision_id', 'recorded_version', 'scope_id']);
  });
  it.each(['project', 'cursor'])('preserves NA %s ownership failure rather than presenting an empty page', async kind => {
    const f = await fixture();
    await expect(f.list(kind === 'cursor' ? id(999) : '', kind === 'project' ? id(999) : f.projectId)).rejects.toThrow();
    expect(f.naRequests).toHaveLength(1);
    expect(f.wire.find(row => row.method === TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_METHOD)).not.toHaveProperty('result');
  });
  it('rejects a misbound project, cursor row, reordered page and extra current-state/raw authority', async () => {
    for (const kind of ['project', 'cursor', 'order', 'projection', 'raw']) {
      const f = await fixture();
      f.rewrite(page => {
        if (kind === 'project') page.project_id = id(999);
        const rows = page.decisions as Array<Record<string, unknown>>;
        if (kind === 'cursor') rows[0].decision_id = f.first.at(-1)!.decision_id;
        if (kind === 'order') [rows[0], rows[1]] = [rows[1], rows[0]];
        if (kind === 'projection') rows[0].effective_states = [{ state: 'approved' }];
        if (kind === 'raw') rows[0].decision_raw = '{}';
        return page;
      });
      await expect(f.list(kind === 'cursor' ? f.first.at(-1)!.decision_id : '')).rejects.toThrow();
    }
  });
  it.each(['host_account', 'pc_owner', 'route_aba'])('discards a late page after %s changes across the real IPC await', async kind => {
    const f = await fixture(), entered = deferred(), release = deferred();
    f.hold(async () => { entered.resolve(); await release.promise; }, release.resolve);
    const pending = f.list(), rejected = expect(pending).rejects.toThrow();
    try {
      await entered.promise;
      if (kind === 'host_account') f.auth.authGeneration = '2';
      if (kind === 'pc_owner') f.changePCOwner();
      if (kind === 'route_aba') f.replaceSameRoute();
      release.resolve(); await rejected;
    } finally { release.resolve(); await Promise.allSettled([pending, rejected]); }
    expect(f.naRequests).toHaveLength(1);
  });
  it('keeps a historical approval summary and obtains its revoked projection only through the original decision_get', async () => {
    const f = await fixture(true), page = await f.list(), row = page.decisions[0];
    expect(row.decision).toBe('approve'); expect(row).not.toHaveProperty('effective_states');
    const read = await f.get(row.decision_id);
    expect(read).toEqual({ schema: 'team-visual-decision-read/v1', projectId: f.projectId, record: f.original });
    expect(read.record).toMatchObject({ decision: 'approve', recorded_version: 1, current_scope_version: 2,
      effective_states: [{ state: 'revoked', decision_version: 2, decision_id: id(50) }] });
    expect(f.naRequests.map(row => row.action)).toEqual(['visual_decision_directory', 'visual_decision_get']);
    expect(f.wire.filter(row => row.method.startsWith('team.visual_')).map(row => row.method)).toEqual([
      TEAM_VISUAL_MOBILE_DECISION_DIRECTORY_METHOD, 'team.visual_mobile.decision_get',
    ]);
    expect(f.journal!.recent(id(3))).toEqual([]); expect(f.sign).not.toHaveBeenCalled();
  });
});
