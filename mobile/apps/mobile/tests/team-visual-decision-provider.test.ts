import { createHash, randomUUID } from 'node:crypto';
import { readFileSync } from 'node:fs';
import ts from 'typescript';
import { describe, expect, it, vi } from 'vitest';
import { TerminalCommandJournal } from '../lib/terminal-control/command-journal';
import { TeamVisualDecisionRecoveryJournal } from '../lib/terminal-control/team-visual-decision-recovery-journal';
import { createTeamVisualDecisionTransport, TeamVisualRouteChangedError, isTeamVisualDecisionAction, isTeamVisualDecisionDirectoryAction,
  type TeamVisualRequestGuard } from '../lib/terminal-control/team-visual-route';
import type { createTeamVisualDecisionClient } from '../lib/terminal-control/team-visual-decision-client';

// Execute the actual provider capture/entry callbacks without importing RN.
// Coordinator algorithms have separate tests using the real journal/transport;
// here the factory is intercepted only to inspect provider-owned ports.
type Options = Parameters<typeof createTeamVisualDecisionClient>[0];
const source = readFileSync(new URL('../lib/terminal-control/context.tsx', import.meta.url), 'utf8');
const ast = ts.createSourceFile('context.tsx', source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
function callback(name: string, bindings: Record<string, unknown>): (...args: any[]) => any {
  let found: ts.Node | undefined;
  const visit = (node: ts.Node) => {
    if (ts.isVariableDeclaration(node) && node.name.getText(ast) === name
      && node.initializer && ts.isCallExpression(node.initializer)) found = node.initializer.arguments[0];
    ts.forEachChild(node, visit);
  };
  visit(ast); if (!found) throw Error(`missing callback ${name}`);
  const js = ts.transpileModule(`const result = ${found.getText(ast)};`, {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.None },
  }).outputText;
  return new Function(...Object.keys(bindings), `${js}\nreturn result;`)(...Object.values(bindings));
}
function fixture() {
  const data = new Map<string, string>();
  const storage = { getItem: async (key: string) => data.get(key) ?? null,
    setItem: async (key: string, value: string) => { data.set(key, value); } };
  let ownerCurrent = true, terminalCurrent = true, workspaceCurrent = true, generation = 1;
  const commandJournal = new TerminalCommandJournal(storage, {
    createCommandId: randomUUID, hash: async value => createHash('sha256').update(value).digest('hex'),
  });
  const recovery = new TeamVisualDecisionRecoveryJournal(storage);
  const send = vi.fn(async (_action: string, _payload: unknown, _key: string | undefined, bypass: boolean, guard: TeamVisualRequestGuard) => {
    expect(bypass).toBe(false); guard.markDispatched(); return 'raw-result';
  });
  const devices = [{ deviceId: 'pc', ownershipRevision: '1' }];
  const capture = callback('captureTeamVisualDecisions', {
    session: { userId: 'owner' }, selectedDeviceId: 'pc',
    accountSessionFenceRef: { current: { capture: () => ({}), isCurrent: () => ownerCurrent } },
    terminalConnectionFenceRef: { current: { capture: () => ({}), isCurrent: () => terminalCurrent } },
    terminalsRef: { current: devices }, routeRef: { current: { isReady: true } },
    socketRef: { current: { isConnected: () => true } }, routeGenerationRef: { get current() { return generation; } },
    routeSynchronizedRef: { current: true }, createTeamVisualDecisionTransport, TeamVisualRouteChangedError,
    createTeamVisualDecisionClient: (options: Options) => options,
    visualDecisionRecovery: recovery, commandJournal, sendRouteRequest: send,
  });
  const scope = { expectedRuntimeInstanceId: randomUUID(), expectedAppServerInstanceId: randomUUID(), threadId: 'thread' };
  const ports = capture(scope, 'a'.repeat(32), () => workspaceCurrent) as Options;
  return { ports, send, commandJournal, devices, scope, data,
    ownerChanged: () => { ownerCurrent = false; }, terminalChanged: () => { terminalCurrent = false; },
    workspaceChanged: () => { workspaceCurrent = false; }, rotate: () => { generation++; } };
}
describe('actual provider visual decision wiring', () => {
  it('prepares exactly one existing identity, sends raw once, and leaves confirmation to the coordinator', async () => {
    const f = fixture();
    const prepared = await f.ports.commands.prepare('team.visual_review.decide', { eventId: randomUUID() });
    expect(prepared.reused).toBe(false);
    await expect(f.ports.transport.send('team.visual_review.decide', prepared.payload, () => {}, prepared.idempotencyKey)).resolves.toBe('raw-result');
    expect(f.send).toHaveBeenCalledTimes(1);
    expect(f.send.mock.calls[0]?.[2]).toBe(prepared.idempotencyKey);
    expect(await f.commandJournal.pending('owner', 'pc')).toEqual([expect.objectContaining({ commandId: prepared.commandId, status: 'pending' })]);
    await f.ports.commands.markUnknown(prepared.commandId);
    await expect(f.ports.commands.prepare('team.visual_review.decide', { eventId: prepared.payload.eventId })).rejects.toMatchObject({ commandId: prepared.commandId });
    await f.ports.commands.markConfirmed(prepared.commandId);
    expect(await f.commandJournal.pending('owner', 'pc')).toEqual([]);
  });
  it.each(['ownerChanged', 'terminalChanged', 'workspaceChanged', 'rotate'] as const)('does not transfer a captured port across %s', async event => {
    const f = fixture(); f[event]();
    await expect(f.ports.commands.prepare('team.visual_review.revoke', {})).rejects.toBeInstanceOf(TeamVisualRouteChangedError);
    await expect(f.ports.transport.send('team.visual_review.decision_lookup', {})).rejects.toBeInstanceOf(TeamVisualRouteChangedError);
    expect(f.send).not.toHaveBeenCalled(); expect(f.data.size).toBe(0);
  });
  it('rejects changed device ownership while the socket and IDs stay the same', async () => {
    const f = fixture(); f.devices[0].ownershipRevision = '2';
    await expect(f.ports.transport.send('team.visual_review.decision_get', {})).rejects.toBeInstanceOf(TeamVisualRouteChangedError);
    expect(f.send).not.toHaveBeenCalled();
  });
  it.each(['team.visual_review.prepare_decision', 'team.visual_review.decide', 'team.visual_review.decision_get',
    'team.visual_review.decision_lookup', 'team.visual_review.prepare_revoke', 'team.visual_review.revoke', 'team.visual_review.decision_directory'])('rejects %s in the generic writer before any journal or network operation', async action => {
    const generic = callback('sendTerminalRequestInternal', { isTeamVisualDecisionAction, isTeamVisualDecisionDirectoryAction });
    await expect(generic(action, {}, undefined, { visualGuard: { assertCurrent() { throw Error('should not enter'); } } })).rejects.toThrow('专用决定入口');
  });
});
