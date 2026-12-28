import {
  encodeUtf8, parseTeamVisualReviewJSON, TeamVisualDecideRequestSchema,
} from '@codex-mobile/protocol';
import type { CommandJournalStorage } from './command-journal';

export type TeamVisualDecisionRecoveryFacts = {
  readonly accountId: string;
  readonly projectId: string;
  /** Already allocated and persisted by the existing terminal command journal. */
  readonly commandId: string;
  readonly eventId: string;
  readonly createdAtMs: number;
} & ({ readonly action: 'team.visual_review.decide'; readonly decision: 'approve' | 'reject' }
  | { readonly action: 'team.visual_review.revoke' });
type DecisionFacts = TeamVisualDecisionRecoveryFacts;
export type TeamVisualDecisionRecoveryEntry = DecisionFacts & (
  { readonly status: 'pending' | 'unknown'; readonly decisionId: null }
  | { readonly status: 'recorded'; readonly decisionId: string }
);
export type TeamVisualDecisionRecoverySelector = { readonly accountId: string; readonly projectId: string; readonly commandId: string };
type Selector = TeamVisualDecisionRecoverySelector;
type File = { schema: 'team-visual-decision-recovery/v1'; entries: TeamVisualDecisionRecoveryEntry[] };
type Reason = 'invalid_input' | 'corrupt_storage' | 'storage_unavailable' | 'persist_failed'
  | 'capacity' | 'identity_conflict' | 'reconcile_required' | 'not_found';
export class TeamVisualDecisionRecoveryError extends Error {
  readonly code = 'team_visual_decision_recovery_error';
  constructor(readonly reason: Reason, readonly entry?: Readonly<TeamVisualDecisionRecoveryEntry>) {
    super('设计决定记录不可用：' + reason);
    this.name = 'TeamVisualDecisionRecoveryError';
  }
}

const DEFAULT_KEY = 'teamVisualDecisionRecoveryV1';
const MAX_ENTRIES = 256, MAX_BYTES = 65536;
const queues = new WeakMap<CommandJournalStorage, Map<string, Promise<void>>>();
const idSchema = TeamVisualDecideRequestSchema.shape.projectId;
const uuidSchema = TeamVisualDecideRequestSchema.shape.commandId;
function invalid(reason: Reason = 'invalid_input'): never { throw new TeamVisualDecisionRecoveryError(reason); }
function exact(value: unknown, keys: string[]): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return invalid();
  const record = { ...value } as Record<string, unknown>;
  if (Reflect.ownKeys(value).length !== keys.length || keys.some(key => !Object.prototype.hasOwnProperty.call(record, key))) return invalid();
  return record;
}
function account(value: unknown): string {
  if (typeof value !== 'string' || !value.trim() || value.length > 256 || /[\x00-\x1f\x7f-\x9f]/.test(value)) return invalid();
  // The existing strict reader rejects unmatched surrogate pairs before any
  // persistence. Preserve the authenticated account string exactly.
  try { parseTeamVisualReviewJSON(JSON.stringify(value)); } catch { return invalid(); }
  return value;
}
function selector(value: unknown): Selector {
  const row = exact(value, ['accountId', 'projectId', 'commandId']);
  if (!idSchema.safeParse(row.projectId).success || !uuidSchema.safeParse(row.commandId).success) return invalid();
  return { accountId: account(row.accountId), projectId: row.projectId as string, commandId: row.commandId as string };
}
function facts(value: unknown): DecisionFacts {
  const action = (value as { action?: unknown } | null)?.action;
  const row = exact(value, ['accountId', 'projectId', 'commandId', 'eventId', 'action', 'createdAtMs',
    ...(action === 'team.visual_review.decide' ? ['decision'] : [])]);
  const selected = selector({ accountId: row.accountId, projectId: row.projectId, commandId: row.commandId });
  if (!uuidSchema.safeParse(row.eventId).success || row.eventId === row.commandId
    || !Number.isSafeInteger(row.createdAtMs) || (row.createdAtMs as number) <= 0) return invalid();
  const base = { ...selected, eventId: row.eventId as string, createdAtMs: row.createdAtMs as number };
  if (row.action === 'team.visual_review.decide' && (row.decision === 'approve' || row.decision === 'reject')) {
    return Object.freeze({ ...base, action: row.action, decision: row.decision });
  }
  if (row.action === 'team.visual_review.revoke') return Object.freeze({ ...base, action: row.action });
  return invalid();
}
function entry(value: unknown): TeamVisualDecisionRecoveryEntry {
  const record = value as Record<string, unknown> | null;
  const row = exact(value, ['accountId', 'projectId', 'commandId', 'eventId', 'action', 'createdAtMs', 'status', 'decisionId',
    ...(record?.action === 'team.visual_review.decide' ? ['decision'] : [])]);
  const { status, decisionId, ...input } = row, original = facts(input);
  if (status === 'recorded' && idSchema.safeParse(decisionId).success) {
    return Object.freeze({ ...original, status, decisionId: decisionId as string });
  }
  if ((status === 'pending' || status === 'unknown') && decisionId === null) return Object.freeze({ ...original, status, decisionId });
  return invalid();
}
function sameFacts(a: DecisionFacts, b: DecisionFacts): boolean {
  return a.accountId === b.accountId && a.projectId === b.projectId && a.commandId === b.commandId
    && a.eventId === b.eventId && a.action === b.action && a.createdAtMs === b.createdAtMs
    && (a.action !== 'team.visual_review.decide' || b.action === 'team.visual_review.decide' && a.decision === b.decision);
}

/** Query locators only. No nonce, source text, signature, route/device binding,
 * execution permission, ID generator, resend, expiration or deletion API.
 * Provider wiring must savePending after the original command journal prepare
 * and before dispatch. An existing fact only permits reconciliation reads.
 * AsyncStorage setItem atomically replaces this one independent key. */
export class TeamVisualDecisionRecoveryJournal {
  private readonly key: string;
  private readonly maxEntries: number;
  private readonly maxBytes: number;
  constructor(private readonly storage: CommandJournalStorage, options: {
    storageKey?: string; maxEntries?: number; maxBytes?: number;
  } = {}) {
    this.key = options.storageKey ?? DEFAULT_KEY;
    this.maxEntries = options.maxEntries ?? MAX_ENTRIES;
    this.maxBytes = options.maxBytes ?? MAX_BYTES;
    if (!this.key || !Number.isSafeInteger(this.maxEntries) || this.maxEntries < 1 || this.maxEntries > MAX_ENTRIES
      || !Number.isSafeInteger(this.maxBytes) || this.maxBytes < 1 || this.maxBytes > MAX_BYTES) invalid();
  }

  async savePending(input: DecisionFacts): Promise<Readonly<TeamVisualDecisionRecoveryEntry>> {
    const original = facts(input); // capture before queuing or awaiting storage
    return this.enqueue(async () => {
      const state = await this.load();
      const existing = state.entries.find(row => row.commandId === original.commandId);
      if (existing) {
        if (!sameFacts(existing, original)) return invalid('identity_conflict');
        throw new TeamVisualDecisionRecoveryError('reconcile_required', existing);
      }
      if (state.entries.some(row => row.eventId === original.eventId)) return invalid('identity_conflict');
      if (state.entries.length >= this.maxEntries) return invalid('capacity');
      const pending = entry({ ...original, status: 'pending', decisionId: null });
      state.entries.push(pending);
      await this.save(state);
      return pending;
    });
  }

  async markUnknown(input: Selector): Promise<Readonly<TeamVisualDecisionRecoveryEntry>> {
    const selected = selector(input);
    return this.update(selected, previous => previous.status !== 'pending' ? previous
      : entry({ ...previous, status: 'unknown', decisionId: null }));
  }

  /** Call only after validating an authoritative recorded response or lookup;
   * this storage module does not authenticate a server response itself. */
  async markRecorded(input: Selector, decisionId: string): Promise<Readonly<TeamVisualDecisionRecoveryEntry>> {
    const selected = selector(input);
    if (!idSchema.safeParse(decisionId).success) return invalid();
    return this.update(selected, previous => {
      if (previous.status === 'recorded') {
        if (previous.decisionId !== decisionId) return invalid('identity_conflict');
        return previous;
      }
      return entry({ ...previous, status: 'recorded', decisionId });
    });
  }

  async list(accountId: string, projectId: string): Promise<readonly Readonly<TeamVisualDecisionRecoveryEntry>[]> {
    const owner = account(accountId);
    if (!idSchema.safeParse(projectId).success) return invalid();
    return this.enqueue(async () => Object.freeze((await this.load()).entries
      .filter(row => row.accountId === owner && row.projectId === projectId)));
  }

  async get(input: Selector): Promise<Readonly<TeamVisualDecisionRecoveryEntry> | null> {
    const selected = selector(input);
    return this.enqueue(async () => (await this.load()).entries.find(row => row.accountId === selected.accountId
      && row.projectId === selected.projectId && row.commandId === selected.commandId) ?? null);
  }

  private update(selected: Selector, transform: (previous: TeamVisualDecisionRecoveryEntry) => TeamVisualDecisionRecoveryEntry) {
    return this.enqueue(async () => {
      const state = await this.load(), index = state.entries.findIndex(row => row.commandId === selected.commandId);
      if (index < 0) return invalid('not_found');
      const previous = state.entries[index];
      if (previous.accountId !== selected.accountId || previous.projectId !== selected.projectId) return invalid('identity_conflict');
      const next = transform(previous);
      if (next !== previous) { state.entries[index] = next; await this.save(state); }
      return next;
    });
  }

  private enqueue<T>(operation: () => Promise<T>): Promise<T> {
    let keys = queues.get(this.storage);
    if (!keys) { keys = new Map(); queues.set(this.storage, keys); }
    const result = (keys.get(this.key) ?? Promise.resolve()).then(operation);
    keys.set(this.key, result.then(() => undefined, () => undefined));
    return result;
  }

  private async load(): Promise<File> {
    let raw: string | null;
    try { raw = await this.storage.getItem(this.key); } catch { return invalid('storage_unavailable'); }
    if (raw === null) return { schema: 'team-visual-decision-recovery/v1', entries: [] };
    try {
      const file = exact(parseTeamVisualReviewJSON(raw), ['schema', 'entries']);
      if (file.schema !== 'team-visual-decision-recovery/v1' || !Array.isArray(file.entries) || file.entries.length > MAX_ENTRIES) return invalid();
      const entries = file.entries.map(entry);
      if (new Set(entries.map(row => row.commandId)).size !== entries.length
        || new Set(entries.map(row => row.eventId)).size !== entries.length) return invalid();
      return { schema: 'team-visual-decision-recovery/v1', entries };
    } catch { return invalid('corrupt_storage'); }
  }

  private async save(file: File): Promise<void> {
    const raw = JSON.stringify(file);
    if (encodeUtf8(raw).length > this.maxBytes) return invalid('capacity');
    try { await this.storage.setItem(this.key, raw); } catch { return invalid('persist_failed'); }
  }
}
