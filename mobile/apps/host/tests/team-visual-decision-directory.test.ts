import { randomUUID } from 'node:crypto';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { TEAM_VISUAL_DECISION_DIRECTORY_ACTION as action } from '@codex-mobile/protocol';
import { HostTeamVisualDecisionServiceV1 } from '../src/terminal-ipc/team-visual-decision-service.js';
import { TerminalRouteRegistry } from '../src/terminal-ipc/terminal-route-registry.js';
import type { TeamVisualDecisionDispatchV1 } from '../src/terminal-ipc/team-visual-decision-dispatch.js';

const stops: Array<() => void> = [];
afterEach(() => { stops.splice(0).forEach(stop => stop()); });
const id = (n: number) => n.toString(16).padStart(32, '0');
function fixture() {
  const registry = new TerminalRouteRegistry('7', { revision: '1', enabled: true, auditState: 'ready' });
  const registration = { terminalId: '7', routeSessionId: randomUUID(), routeConnectionId: randomUUID(),
    mobileClientInstanceId: randomUUID(), desktopBindId: randomUUID(), connectionEpoch: '1', ownershipRevision: '1',
    localControlPolicyRevision: '1', authorizationProfile: 'read_only' as const,
    routeAuthorizationExpiresAtMs: String(Date.now() + 300000), nextMobileE2eSequence: '1' as const };
  registry.establish(registration);
  const params = { expectedRuntimeInstanceId: randomUUID(), expectedAppServerInstanceId: randomUUID(), threadId: 'thread', projectId: id(1), afterDecisionId: '' };
  const context = { ...registration, e2eSequence: '1', rpcId: randomUUID(), deadlineAtMs: String(Date.now() + 10000) };
  registry.validateAndAdvance(context, { v: 1, type: 'request', id: context.rpcId, action, payload: JSON.stringify(params), seq: 1, ts: Date.now() });
  const route = registry.captureCurrentRoute(context), abort = new AbortController();
  const input: TeamVisualDecisionDispatchV1 = { action, params, context, route, signal: abort.signal,
    assertCurrent() { abort.signal.throwIfAborted(); route.assertCurrent(); }, assertLifetime: () => route.assertCurrent(), assertHostCurrent() {} };
  const auth = { siteBaseURL: 'https://answer.test', accessToken: 'fixture-only', answerUserId: 'owner', authGeneration: '1' };
  const reply: Record<string, any> = { schema: 'team-visual-decision-directory/v1', projectId: id(1),
    decisions: [{ decision_id: id(9), scope_id: id(2), candidate_id: id(3), recorded_version: 1, decision: 'approve', created_at_ms: 10 }], nextDecisionId: '' };
  let hook: (stage: string) => void | Promise<void> = () => {};
  const getAuthorization = vi.fn(async () => { await hook('auth'); return { ...auth }; });
  const call = vi.fn(async (method: string, supplied: Record<string, unknown>) => {
    expect(method).toBe('team.visual_mobile.decision_directory'); expect(supplied).toEqual(params);
    await hook('ipc'); return structuredClone(reply);
  });
  const captureReview = vi.fn(() => { throw Error('must not capture review'); });
  const service = new HostTeamVisualDecisionServiceV1({ runtime: { call }, authorization: { getAuthorization }, captureReview });
  stops.push(() => { service.close(); registry.close({ scope: 'all', routeSessionId: null, routeConnectionId: null, reasonCode: 'test_finished' }); });
  return { registry, registration, params, input, reply, call, auth, captureReview, service,
    setHook(value: typeof hook) { hook = value; }, read: () => service.dispatch(input), abort };
}
describe('actual Host project decision directory consumer', () => {
  it('forwards only the fixed read method and scope with no source lease, nonce or journal', async () => {
    const f = fixture(); await expect(f.read()).resolves.toEqual(f.reply);
    expect(f.call).toHaveBeenCalledTimes(1); expect(f.captureReview).not.toHaveBeenCalled();
    f.service.close(); expect(f.call).toHaveBeenCalledTimes(1);
  });
  it.each(['project', 'extra', 'duplicate', 'order', 'cursor', 'raw'])('rejects %s misbinding', async kind => {
    const f = fixture();
    if (kind === 'project') f.reply.projectId = id(99);
    if (kind === 'extra') f.reply.signature = 'not accepted';
    if (kind === 'duplicate') f.reply.decisions.push({ ...f.reply.decisions[0] });
    if (kind === 'order') f.reply.decisions.push({ ...f.reply.decisions[0], decision_id: id(10) });
    if (kind === 'cursor') f.params.afterDecisionId = id(9);
    if (kind === 'raw') f.reply.decisions[0].raw = '{}';
    await expect(f.read()).rejects.toThrow();
  });
  it('freezes request facts before authorization yields', async () => {
    const f = fixture(); const original = structuredClone(f.params);
    f.setHook(stage => { if (stage === 'auth') f.params.projectId = id(99); });
    f.call.mockImplementation(async (_method, params) => { expect(params).toEqual(original); return f.reply; });
    await expect(f.read()).resolves.toEqual(f.reply);
  });
  it.each(['account', 'route_aba', 'deadline', 'service_close'])('rejects %s across IPC await', async kind => {
    const f = fixture(); f.setHook(stage => {
      if (stage !== 'ipc') return;
      if (kind === 'account') f.auth.authGeneration = '2';
      if (kind === 'route_aba') { f.registry.close({ scope: 'all', routeSessionId: null, routeConnectionId: null, reasonCode: 'test_replaced' }); f.registry.establish(f.registration); }
      if (kind === 'deadline') f.abort.abort();
      if (kind === 'service_close') f.service.close();
    });
    await expect(f.read()).rejects.toThrow(); expect(f.call).toHaveBeenCalledTimes(1);
  });
  it('rejects extra request authority before calling either dependency', async () => {
    const f = fixture(); f.input.params = { ...f.params, owner: 'other' };
    await expect(f.read()).rejects.toThrow(); expect(f.call).not.toHaveBeenCalled();
  });
});
