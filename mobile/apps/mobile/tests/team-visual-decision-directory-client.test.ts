import { randomUUID } from 'node:crypto';
import { describe, expect, it, vi } from 'vitest';
import { TEAM_VISUAL_DECISION_DIRECTORY_ACTION as action, type TeamVisualDecisionDirectory } from '@codex-mobile/protocol';
import { createTeamVisualDecisionDirectoryClient } from '../lib/terminal-control/team-visual-decision-directory-client';
import { createTeamVisualDecisionDirectoryTransport, createTeamVisualDecisionTransport, type TeamVisualRequestGuard } from '../lib/terminal-control/team-visual-route';

const id = (n: number) => n.toString(16).padStart(32, '0');
const scope = { expectedRuntimeInstanceId: randomUUID(), expectedAppServerInstanceId: randomUUID(), threadId: 'thread' };
const page = (start: number, count = 20, more = true): TeamVisualDecisionDirectory => ({
  schema: 'team-visual-decision-directory/v1', projectId: id(1), decisions: Array.from({ length: count }, (_, i) => ({
    decision_id: id(start - i), scope_id: id(2), candidate_id: id(3), recorded_version: start - i,
    decision: 'approve', created_at_ms: 1000,
  })), nextDecisionId: more ? id(start - count + 1) : '',
});
function fixture() {
  let owner = true, generation = 1;
  const state = { route: {}, socket: {}, ready: true };
  let reply: unknown = page(60), hook = async () => {};
  const send = vi.fn(async (name: string, payload: unknown, guard: TeamVisualRequestGuard) => {
    expect(name).toBe(action); expect(payload).toMatchObject({ ...scope, projectId: id(1) });
    expect(Object.keys(payload as object).sort()).toEqual([...Object.keys(scope), 'projectId', 'afterDecisionId'].sort());
    guard.markDispatched(); await hook(); return reply;
  });
  const options = { readState: () => ({ ...state, generation }), isCurrentOwner: () => owner, send };
  const transport = createTeamVisualDecisionDirectoryTransport(options);
  const client = createTeamVisualDecisionDirectoryClient({ scope, projectId: id(1), transport });
  return { client, transport, send, options, setReply(value: unknown) { reply = value; }, setHook(value: typeof hook) { hook = value; },
    ownerChanged() { owner = false; }, restoreOwner() { owner = true; }, rotate() { generation++; } };
}
describe('actual read-only captured decision directory', () => {
  it('uses 20-row pages and current scoped transport, independently of the six actions', async () => {
    const f = fixture(), first = await f.client.list();
    expect(first.decisions).toHaveLength(20); expect(Object.isFrozen(first.decisions[0])).toBe(true);
    f.setReply(page(40, 4, false));
    expect((await f.client.list(first.nextDecisionId)).decisions).toHaveLength(4);
    expect(f.send).toHaveBeenCalledTimes(2);
    const six = createTeamVisualDecisionTransport(f.options);
    await expect(six.send(action as never, {})).rejects.toThrow();
    await expect(f.transport.send('team.visual_review.decide' as never, {})).rejects.toThrow();
  });
  it.each(['wrong_project', 'duplicate', 'reverse', 'extra', 'bad_cursor', 'duplicate_json'])('rejects %s response', async kind => {
    const f = fixture(), reply = page(60) as any;
    if (kind === 'wrong_project') reply.projectId = id(9);
    if (kind === 'duplicate') reply.decisions[1] = reply.decisions[0];
    if (kind === 'reverse') reply.decisions.reverse();
    if (kind === 'extra') reply.decisions[0].signature = 'injected';
    if (kind === 'bad_cursor') reply.nextDecisionId = id(99);
    f.setReply(kind === 'duplicate_json' ? JSON.stringify(reply).replace('"projectId":', '"projectId":"'+id(1)+'","projectId":') : reply);
    await expect(f.client.list()).rejects.toThrow();
  });
  it.each(['repeated', 'newer'])('rejects %s row across pages without accepting the cursor', async kind => {
    const f = fixture(), first = await f.client.list();
    f.setReply(kind === 'repeated' ? page(60, 1, false) : { ...page(40, 1, false), decisions: [{ ...page(40, 1, false).decisions[0], created_at_ms: 1001 }] });
    await expect(f.client.list(first.nextDecisionId)).rejects.toThrow();
    f.setReply(page(40, 1, false)); await expect(f.client.list(first.nextDecisionId)).resolves.toMatchObject({ nextDecisionId: '' });
  });
  it('rejects arbitrary cursors before sending, allows explicit fresh refresh', async () => {
    const f = fixture(); await expect(f.client.list(id(99))).rejects.toThrow(); expect(f.send).not.toHaveBeenCalled();
    await f.client.list(); f.setReply(page(80)); await expect(f.client.list()).resolves.toMatchObject({ nextDecisionId: id(61) });
  });
  it.each(['owner', 'route', 'close'])('rejects late response after %s change and never restores old capture', async kind => {
    const f = fixture(); f.setHook(async () => { if (kind === 'owner') f.ownerChanged(); if (kind === 'route') f.rotate(); if (kind === 'close') f.client.close(); });
    await expect(f.client.list()).rejects.toThrow(); f.restoreOwner();
    await expect(f.client.list()).rejects.toThrow(); expect(f.send).toHaveBeenCalledTimes(1);
  });
  it('serializes pages while the real transport awaits its response', async () => {
    const f = fixture(); let release!: () => void;
    f.setHook(() => new Promise<void>(done => { release = done; }));
    const pending = f.client.list();
    try { await expect(f.client.list()).rejects.toThrow(); } finally { release(); }
    await pending; expect(f.send).toHaveBeenCalledTimes(1);
  });
});
