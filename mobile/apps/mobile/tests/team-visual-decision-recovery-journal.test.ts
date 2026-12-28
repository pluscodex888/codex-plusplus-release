import { describe, expect, it } from 'vitest';
import type { CommandJournalStorage } from '../lib/terminal-control/command-journal';
import { TeamVisualDecisionRecoveryJournal, TeamVisualDecisionRecoveryError } from '../lib/terminal-control/team-visual-decision-recovery-journal';

const KEY = 'teamVisualDecisionRecoveryV1';
const uuid = (value: number) => `00000000-0000-4000-8000-${value.toString().padStart(12, '0')}`;
function facts(index = 1) {
  return { accountId: 'account-1', projectId: 'a'.repeat(32), commandId: uuid(index * 2), eventId: uuid(index * 2 + 1),
    action: 'team.visual_review.decide' as const, decision: 'approve' as const, createdAtMs: 1000 };
}
const select = (value = facts()) => ({ accountId: value.accountId, projectId: value.projectId, commandId: value.commandId });
const deferred = () => { let resolve!: () => void; const promise = new Promise<void>(done => { resolve = done; }); return { promise, resolve }; };
class MemoryStorage implements CommandJournalStorage {
  values = new Map<string, string>(); writes = 0;
  readError = false; writeError: 'before' | 'after' | null = null;
  hold: ReturnType<typeof deferred> | null = null;
  async getItem(key: string) {
    if (this.readError) throw new Error('private storage detail');
    return this.values.get(key) ?? null;
  }
  async setItem(key: string, raw: string) {
    this.writes++;
    if (this.hold) await this.hold.promise;
    if (this.writeError === 'before') throw new Error('private storage detail');
    this.values.set(key, raw);
    if (this.writeError === 'after') throw new Error('private storage detail');
  }
}
const failure = (reason: string) => expect.objectContaining({ name: 'TeamVisualDecisionRecoveryError', reason });

describe('independent mobile decision recovery facts', () => {
  it('persists the original prepared command/event IDs before returning, with no ID generator or sensitive payload', async () => {
    const storage = new MemoryStorage(), journal = new TeamVisualDecisionRecoveryJournal(storage);
    storage.values.set('terminalPendingWriteCommandsV1', 'existing original journal bytes');
    storage.hold = deferred(); let returned = false;
    const result = journal.savePending(facts()).then(value => { returned = true; return value; });
    try {
      await Promise.resolve(); await Promise.resolve();
      expect(returned).toBe(false); expect(storage.values.has(KEY)).toBe(false);
    } finally { storage.hold.resolve(); }
    const saved = await result;
    expect(saved).toEqual({ ...facts(), status: 'pending', decisionId: null });
    expect(Object.isFrozen(saved)).toBe(true);
    expect(JSON.parse(storage.values.get(KEY)!).entries).toEqual([saved]);
    expect(storage.values.get('terminalPendingWriteCommandsV1')).toBe('existing original journal bytes');
    expect(Object.keys(saved).sort()).toEqual(['accountId', 'action', 'commandId', 'createdAtMs', 'decision', 'decisionId', 'eventId', 'projectId', 'status']);
  });

  it('captures caller facts before the queue awaits and returns immutable lookup snapshots', async () => {
    const storage = new MemoryStorage(), journal = new TeamVisualDecisionRecoveryJournal(storage), input = facts();
    const expected = { ...input }, pending = journal.savePending(input);
    input.accountId = 'account-2'; input.projectId = 'b'.repeat(32); input.commandId = uuid(90); input.eventId = uuid(91); input.createdAtMs = 999;
    expect(await pending).toMatchObject(expected);
    const list = await journal.list(expected.accountId, expected.projectId);
    expect(Object.isFrozen(list)).toBe(true); expect(Object.isFrozen(list[0])).toBe(true);
    expect(await journal.list(input.accountId, input.projectId)).toEqual([]);
  });

  it('locates unknown facts after restart by the same account/project without route or device selectors', async () => {
    const storage = new MemoryStorage(), first = new TeamVisualDecisionRecoveryJournal(storage);
    await first.savePending(facts()); await first.markUnknown(select());
    await first.savePending({ ...facts(2), accountId: 'account-2' });
    await first.savePending({ ...facts(3), projectId: 'b'.repeat(32) });
    const recovered = new TeamVisualDecisionRecoveryJournal(storage);
    expect(await recovered.list('account-1', 'a'.repeat(32))).toEqual([{ ...facts(), status: 'unknown', decisionId: null }]);
    expect(await recovered.get(select())).toMatchObject({ commandId: facts().commandId, eventId: facts().eventId, status: 'unknown', createdAtMs: 1000 });
    expect(await recovered.get({ ...select(), accountId: 'account-2' })).toBeNull();
    expect(await recovered.get({ ...select(), projectId: 'b'.repeat(32) })).toBeNull();
    expect((await recovered.list('account-2', 'a'.repeat(32)))[0].commandId).toBe(facts(2).commandId);
  });

  it('never applies the old 24-hour/128-entry pruning to unknown decisions', async () => {
    const storage = new MemoryStorage(), journal = new TeamVisualDecisionRecoveryJournal(storage);
    for (let index = 1; index <= 129; index++) {
      await journal.savePending(facts(index)); await journal.markUnknown(select(facts(index)));
    }
    const recovered = new TeamVisualDecisionRecoveryJournal(storage);
    expect(await recovered.list('account-1', 'a'.repeat(32))).toHaveLength(129);
    expect(await recovered.get(select())).toMatchObject({ createdAtMs: 1000, status: 'unknown' });
  });

  it('preserves reject/revoke facts without storing a redundant decision on revoke', async () => {
    const storage = new MemoryStorage(), journal = new TeamVisualDecisionRecoveryJournal(storage);
    await journal.savePending({ ...facts(), decision: 'reject' });
    const { decision: _decision, ...original } = facts(2);
    await journal.savePending({ ...original, action: 'team.visual_review.revoke' });
    expect(await journal.get(select())).toMatchObject({ action: 'team.visual_review.decide', decision: 'reject' });
    expect(await journal.get(select(facts(2)))).toEqual({ ...original, action: 'team.visual_review.revoke', status: 'pending', decisionId: null });
    await expect(journal.savePending({ ...facts(3), action: 'team.visual_review.revoke' } as never)).rejects.toEqual(failure('invalid_input'));
  });

  it.each(['pending', 'unknown', 'recorded'] as const)('a repeated %s command requires reconciliation and cannot authorize resend', async status => {
    const storage = new MemoryStorage(), journal = new TeamVisualDecisionRecoveryJournal(storage);
    await journal.savePending(facts());
    if (status === 'unknown') await journal.markUnknown(select());
    if (status === 'recorded') await journal.markRecorded(select(), 'c'.repeat(32));
    const previous = storage.values.get(KEY), writes = storage.writes;
    await expect(journal.savePending(facts())).rejects.toMatchObject({ reason: 'reconcile_required', entry: { status, commandId: facts().commandId } });
    expect(storage.values.get(KEY)).toBe(previous); expect(storage.writes).toBe(writes);
  });

  it('rejects the same command with changed immutable facts and reuse of an event under a new command', async () => {
    const storage = new MemoryStorage(), journal = new TeamVisualDecisionRecoveryJournal(storage);
    await journal.savePending(facts()); const previous = storage.values.get(KEY);
    for (const patch of [{ accountId: 'account-2' }, { projectId: 'b'.repeat(32) }, { eventId: uuid(999) },
      { decision: 'reject' }, { createdAtMs: 2000 }, { commandId: uuid(999) }]) {
      await expect(journal.savePending({ ...facts(), ...patch } as never)).rejects.toEqual(failure('identity_conflict'));
    }
    const { decision: _decision, ...original } = facts();
    await expect(journal.savePending({ ...original, action: 'team.visual_review.revoke' })).rejects.toEqual(failure('identity_conflict'));
    expect(storage.values.get(KEY)).toBe(previous);
  });

  it('records authoritative IDs monotonically and retains historical IDs after a delayed unknown result', async () => {
    const storage = new MemoryStorage(), journal = new TeamVisualDecisionRecoveryJournal(storage);
    await journal.savePending(facts()); await journal.markUnknown(select());
    await journal.markRecorded(select(), 'c'.repeat(32)); const writes = storage.writes, previous = storage.values.get(KEY);
    expect(await journal.markUnknown(select())).toMatchObject({ status: 'recorded', decisionId: 'c'.repeat(32) });
    expect(await journal.markRecorded(select(), 'c'.repeat(32))).toMatchObject({ status: 'recorded' });
    await expect(journal.markRecorded(select(), 'd'.repeat(32))).rejects.toEqual(failure('identity_conflict'));
    expect(storage.values.get(KEY)).toBe(previous); expect(storage.writes).toBe(writes);
    expect(await new TeamVisualDecisionRecoveryJournal(storage).get(select())).toMatchObject({ decisionId: 'c'.repeat(32) });
  });

  it('does not downgrade owner/project boundaries or convert an absent lookup into recorded', async () => {
    const storage = new MemoryStorage(), journal = new TeamVisualDecisionRecoveryJournal(storage);
    await journal.savePending(facts()); await journal.markUnknown(select()); const previous = storage.values.get(KEY);
    for (const patch of [{ accountId: 'account-2' }, { projectId: 'b'.repeat(32) }]) {
      await expect(journal.markUnknown({ ...select(), ...patch })).rejects.toEqual(failure('identity_conflict'));
      await expect(journal.markRecorded({ ...select(), ...patch }, 'c'.repeat(32))).rejects.toEqual(failure('identity_conflict'));
    }
    expect(await journal.get(select(facts(2)))).toBeNull();
    await expect(journal.markRecorded(select(facts(2)), 'c'.repeat(32))).rejects.toEqual(failure('not_found'));
    await expect(journal.markRecorded(select(), null as never)).rejects.toEqual(failure('invalid_input'));
    expect(storage.values.get(KEY)).toBe(previous);
  });

  it('serializes multiple instances sharing one storage/key and recovers its queue after failure', async () => {
    const storage = new MemoryStorage(), first = new TeamVisualDecisionRecoveryJournal(storage), second = new TeamVisualDecisionRecoveryJournal(storage);
    await Promise.all([first.savePending(facts()), second.savePending(facts(2))]);
    expect(await first.list('account-1', 'a'.repeat(32))).toHaveLength(2);
    await expect(first.savePending(facts())).rejects.toEqual(failure('reconcile_required'));
    await second.savePending(facts(3));
    const settled = await Promise.allSettled([first.markRecorded(select(), 'c'.repeat(32)), second.markUnknown(select())]);
    expect(settled.map(row => row.status)).toEqual(['fulfilled', 'fulfilled']);
    expect(await second.get(select())).toMatchObject({ status: 'recorded', decisionId: 'c'.repeat(32) });
    expect(await first.list('account-1', 'a'.repeat(32))).toHaveLength(3);
  });

  it('rejects new writes at capacity without deleting old unknown or recorded entries', async () => {
    const storage = new MemoryStorage(), journal = new TeamVisualDecisionRecoveryJournal(storage, { maxEntries: 2 });
    await journal.savePending(facts()); await journal.markUnknown(select());
    await journal.savePending(facts(2)); await journal.markRecorded(select(facts(2)), 'c'.repeat(32));
    const previous = storage.values.get(KEY);
    await expect(journal.savePending(facts(3))).rejects.toEqual(failure('capacity'));
    expect(storage.values.get(KEY)).toBe(previous);
    expect(await journal.list('account-1', 'a'.repeat(32))).toHaveLength(2);
  });

  it('enforces encoded byte capacity while preserving existing facts for read recovery', async () => {
    const storage = new MemoryStorage(), initial = new TeamVisualDecisionRecoveryJournal(storage);
    await initial.savePending(facts()); const previous = storage.values.get(KEY)!;
    const bounded = new TeamVisualDecisionRecoveryJournal(storage, { maxBytes: Buffer.byteLength(previous, 'utf8') });
    await expect(bounded.savePending(facts(2))).rejects.toEqual(failure('capacity'));
    await expect(bounded.markRecorded(select(), 'c'.repeat(32))).rejects.toEqual(failure('capacity'));
    expect(storage.values.get(KEY)).toBe(previous); expect(await bounded.get(select())).toMatchObject({ status: 'pending' });
  });

  it.each(['before', 'after'] as const)('fails closed if atomic set reports failure %s commit', async failurePoint => {
    const storage = new MemoryStorage(), journal = new TeamVisualDecisionRecoveryJournal(storage);
    await journal.savePending(facts()); const original = storage.values.get(KEY);
    storage.writeError = failurePoint;
    await expect(journal.savePending(facts(2))).rejects.toEqual(failure('persist_failed'));
    storage.writeError = null;
    expect(await journal.get(select())).toMatchObject({ status: 'pending' });
    if (failurePoint === 'before') {
      expect(storage.values.get(KEY)).toBe(original); expect(await journal.get(select(facts(2)))).toBeNull();
      await journal.savePending(facts(2));
    } else {
      await expect(journal.savePending(facts(2))).rejects.toEqual(failure('reconcile_required'));
    }
  });

  it('reports storage read failure without leaking its error or overwriting records', async () => {
    const storage = new MemoryStorage(), journal = new TeamVisualDecisionRecoveryJournal(storage);
    await journal.savePending(facts()); const previous = storage.values.get(KEY); storage.readError = true;
    const error = await journal.savePending(facts(2)).catch(value => value);
    expect(error).toBeInstanceOf(TeamVisualDecisionRecoveryError); expect(error.reason).toBe('storage_unavailable');
    expect(error.message).not.toContain('private storage detail'); expect(storage.values.get(KEY)).toBe(previous);
    storage.readError = false; expect(await journal.get(select())).toMatchObject({ status: 'pending' });
  });

  it.each(['', '{', '{}', '{"schema":"v2","entries":[]}',
    '{"schema":"team-visual-decision-recovery/v1","entries":[],"entries":[]}',
    '{"schema":"team-visual-decision-recovery/v1","entries":[],"extra":true}',
    ' '.repeat(65537)])('refuses to overwrite malformed/ambiguous persisted file %#', async raw => {
    const storage = new MemoryStorage(), journal = new TeamVisualDecisionRecoveryJournal(storage); storage.values.set(KEY, raw);
    await expect(journal.savePending(facts())).rejects.toEqual(failure('corrupt_storage'));
    await expect(journal.list('account-1', 'a'.repeat(32))).rejects.toEqual(failure('corrupt_storage'));
    expect(storage.values.get(KEY)).toBe(raw); expect(storage.writes).toBe(0);
  });

  it('rejects corrupt entries, duplicate command/event identities and unknown persisted authority fields without pruning them', async () => {
    const storage = new MemoryStorage(), journal = new TeamVisualDecisionRecoveryJournal(storage);
    const valid = { ...facts(), status: 'unknown', decisionId: null };
    for (const entries of [[valid, valid], [valid, { ...valid, commandId: uuid(20) }],
      [{ ...valid, status: 'recorded' }], [{ ...valid, status: 'approved' }], [{ ...valid, actionNonce: uuid(99) }],
      [{ ...valid, raw: 'private content' }], [{ ...valid, decisionId: 'c'.repeat(32) }],
      [{ ...valid, accountId: '\ud800' }]]) {
      const raw = JSON.stringify({ schema: 'team-visual-decision-recovery/v1', entries }); storage.values.set(KEY, raw);
      await expect(journal.savePending(facts(3))).rejects.toEqual(failure('corrupt_storage'));
      expect(storage.values.get(KEY)).toBe(raw);
    }
    expect(storage.writes).toBe(0);
  });

  it('rejects malformed facts, caller status and secrets before any storage write', async () => {
    const storage = new MemoryStorage(), journal = new TeamVisualDecisionRecoveryJournal(storage);
    for (const patch of [{ accountId: '' }, { accountId: '\ud800' }, { projectId: 'A'.repeat(32) },
      { commandId: 'new-id' }, { eventId: facts().commandId }, { createdAtMs: '1000' }, { createdAtMs: 0 },
      { createdAtMs: Number.MAX_SAFE_INTEGER + 1 }, { decision: 'revoke' }, { action: 'team.visual_review.open' },
      { actionNonce: uuid(99) }, { raw: 'private' }, { signature: 'private' }, { inputText: 'private' },
      { deviceId: 'old-device' }, { routeId: 'old-route' }, { status: 'recorded' }, { decisionId: 'c'.repeat(32) }]) {
      await expect(journal.savePending({ ...facts(), ...patch } as never)).rejects.toEqual(failure('invalid_input'));
    }
    expect(storage.writes).toBe(0); expect(storage.values.size).toBe(0);
  });
});
