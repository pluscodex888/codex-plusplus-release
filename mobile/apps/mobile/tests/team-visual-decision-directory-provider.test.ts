import { randomUUID } from 'node:crypto';
import { readFileSync } from 'node:fs';
import ts from 'typescript';
import { describe, expect, it, vi } from 'vitest';
import { createTeamVisualDecisionDirectoryClient } from '../lib/terminal-control/team-visual-decision-directory-client';
import { createTeamVisualDecisionDirectoryTransport, TeamVisualRouteChangedError, type TeamVisualRequestGuard } from '../lib/terminal-control/team-visual-route';

// Execute the actual provider callback, actual directory client and route
// transport. RN, socket and account fence state are explicit boundary mocks.
function fixture() {
  const text = readFileSync(new URL('../lib/terminal-control/context.tsx', import.meta.url), 'utf8');
  const ast = ts.createSourceFile('context.tsx', text, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  let expression: ts.Node | undefined;
  const visit = (node: ts.Node) => {
    if (ts.isVariableDeclaration(node) && node.name.getText(ast) === 'captureTeamVisualDecisionDirectory'
      && node.initializer && ts.isCallExpression(node.initializer)) expression = node.initializer.arguments[0];
    ts.forEachChild(node, visit);
  }; visit(ast); if (!expression) throw Error('actual provider directory callback missing');
  let account = true, terminal = true, workspace = true, generation = 1;
  const devices = [{ deviceId: 'pc', ownershipRevision: '1' }];
  const send = vi.fn(async (action: string, _payload: unknown, key: undefined, bypass: boolean, guard: TeamVisualRequestGuard) => {
    expect(action).toBe('team.visual_review.decision_directory'); expect(key).toBeUndefined(); expect(bypass).toBe(false);
    guard.markDispatched(); return JSON.stringify({ schema: 'team-visual-decision-directory/v1', projectId: 'a'.repeat(32), decisions: [], nextDecisionId: '' });
  });
  const bindings = { session: { userId: 'owner' }, selectedDeviceId: 'pc',
    accountSessionFenceRef: { current: { capture: () => ({}), isCurrent: () => account } },
    terminalConnectionFenceRef: { current: { capture: () => ({}), isCurrent: () => terminal } },
    terminalsRef: { current: devices }, routeRef: { current: { isReady: true } },
    socketRef: { current: { isConnected: () => true } }, routeGenerationRef: { get current() { return generation; } },
    routeSynchronizedRef: { current: true }, createTeamVisualDecisionDirectoryTransport, createTeamVisualDecisionDirectoryClient,
    TeamVisualRouteChangedError, sendRouteRequest: send };
  const js = ts.transpileModule(`const capture = ${expression.getText(ast)};`, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.None } }).outputText;
  const capture = new Function(...Object.keys(bindings), `${js}\nreturn capture;`)(...Object.values(bindings));
  const client = capture({ expectedRuntimeInstanceId: randomUUID(), expectedAppServerInstanceId: randomUUID(), threadId: 'thread' }, 'a'.repeat(32), () => workspace) as ReturnType<typeof createTeamVisualDecisionDirectoryClient>;
  return { client, send, change(kind: string) { if (kind === 'account') account = false; if (kind === 'terminal') terminal = false;
    if (kind === 'workspace') workspace = false; if (kind === 'owner_revision') devices[0].ownershipRevision = '2'; if (kind === 'route') generation++; } };
}
describe('actual provider capture of project decision directory', () => {
  it('passes raw strict results via captured socket guard without constructing a journal', async () => {
    const f = fixture(); await expect(f.client.list()).resolves.toMatchObject({ decisions: [] }); expect(f.send).toHaveBeenCalledTimes(1);
  });
  it.each(['account', 'terminal', 'workspace', 'owner_revision', 'route'])('blocks %s changes before a directory read', async kind => {
    const f = fixture(); f.change(kind); await expect(f.client.list()).rejects.toThrow(); expect(f.send).not.toHaveBeenCalled();
  });
});
