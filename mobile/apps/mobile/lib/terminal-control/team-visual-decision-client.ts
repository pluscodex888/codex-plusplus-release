import {
  parseTeamVisualDecisionJSON, TeamVisualReviewScopeSchema, TeamVisualReviewOpenResponseSchema,
  TeamVisualReviewReceiptResponseSchema, TeamVisualPrepareDecisionRequestSchema,
  TeamVisualPrepareDecisionResponseSchema, TeamVisualDecideInputSchema, TeamVisualDecideRequestSchema,
  TeamVisualDecisionWriteResponseSchema, TeamVisualDecisionGetRequestSchema, TeamVisualDecisionReadResponseSchema,
  TeamVisualDecisionLookupRequestSchema, TeamVisualDecisionLookupResponseSchema,
  TeamVisualPrepareRevokeRequestSchema, TeamVisualPrepareRevokeResponseSchema,
  TeamVisualRevokeInputSchema, TeamVisualRevokeRequestSchema,
  type TeamVisualDecisionAction, type TeamVisualDecisionReady, type TeamVisualRevokeReady,
  type TeamVisualReviewScope, type TeamVisualReviewOpen, type TeamVisualReviewReceipt,
} from '@codex-mobile/protocol';
import { canonicalJson, type PreparedTerminalCommand } from './command-journal';
import { TeamVisualDecisionRecoveryJournal } from './team-visual-decision-recovery-journal';
import type { TeamVisualDecisionTransport } from './team-visual-route';
import { assertTeamVisualDecisionReview } from './team-visual-review-session';

export type TeamVisualDecisionWriteAction = 'team.visual_review.decide' | 'team.visual_review.revoke';
/** Adapt the existing command journal; this client never allocates command IDs. */
export interface TeamVisualDecisionCommands {
  prepare(action: TeamVisualDecisionWriteAction, input: Record<string, unknown>): Promise<PreparedTerminalCommand>;
  markConfirmed(commandId: string): Promise<void>;
  markUnknown(commandId: string): Promise<void>;
}
export interface TeamVisualDecisionReview {
  readonly gallery: Readonly<TeamVisualReviewOpen>;
  readonly receipt?: Readonly<TeamVisualReviewReceipt>;
  /** Approve: exact displayed observation plus visible foreground surface.
   * Reject: visible foreground review; it need not have a display receipt. */
  assertCurrent(): void;
}
export interface TeamVisualDecisionPreparation { readonly ready: Readonly<TeamVisualDecisionReady> }
export interface TeamVisualRevokePreparation { readonly ready: Readonly<TeamVisualRevokeReady> }
export interface TeamVisualDecisionTap {
  readonly eventId: string;
  readonly inputText: string;
  readonly tapAtMs: number;
  readonly foregroundGeneration: number;
}
type Reason = 'stale' | 'invalid_input' | 'response_invalid' | 'preparation_used' | 'write_failed' | 'result_unknown';
export class TeamVisualDecisionClientError extends Error {
  readonly code = 'team_visual_decision_client_error';
  readonly retry = 'none';
  constructor(readonly reason: Reason, readonly dispatchOutcome: 'not_dispatched' | 'unknown' = 'not_dispatched',
    readonly commandId?: string) {
    super(dispatchOutcome === 'unknown' ? '设计决定结果尚未核实，请查询原操作，不能重发' : '设计决定当前不可提交，请重新核对');
    this.name = 'TeamVisualDecisionClientError';
  }
}
function fail(reason: Reason = 'response_invalid'): never { throw new TeamVisualDecisionClientError(reason); }
function freeze<T>(value: T): T {
  if (value && typeof value === 'object') { for (const child of Object.values(value)) freeze(child); Object.freeze(value); }
  return value;
}
function same(a: unknown, b: unknown): boolean { return canonicalJson(a) === canonicalJson(b); }
const tapSchema = TeamVisualDecideInputSchema.pick({ eventId: true, inputText: true, tapAtMs: true, foregroundGeneration: true });
type Preparation = { ready: TeamVisualDecisionReady | TeamVisualRevokeReady; check(): void; used: boolean };

/** Dedicated UI coordinator only. New writes require an in-memory, single-use
 * preparation and a later real UI tap. Unknown writes have no retry API. Reads
 * and revocation use current account/project/route, without the old review. */
export function createTeamVisualDecisionClient(options: {
  scope: TeamVisualReviewScope;
  accountId: string;
  projectId: string;
  transport: TeamVisualDecisionTransport;
  commands: TeamVisualDecisionCommands;
  recovery: TeamVisualDecisionRecoveryJournal;
  now(): number;
}) {
  const scope = freeze(TeamVisualReviewScopeSchema.parse(options.scope));
  const projectId = TeamVisualDecisionGetRequestSchema.shape.projectId.parse(options.projectId);
  const accountId = options.accountId, transport = options.transport, commands = options.commands;
  const recovery = options.recovery, now = options.now;
  if (typeof accountId !== 'string' || !accountId.trim() || accountId.length > 256
    || /[\x00-\x1f\x7f-\x9f]/.test(accountId)) fail('invalid_input');
  // The strict reader also rejects unmatched UTF-16 before any journal write.
  parseTeamVisualDecisionJSON(JSON.stringify(accountId));
  const preparations = new WeakMap<object, Preparation>();
  let closed = false, writeStarted = false;
  const check = () => {
    if (closed) fail('stale');
    try { transport.assertCurrent(); } catch { closed = true; fail('stale'); }
    if (!Number.isSafeInteger(now()) || now() <= 0) { closed = true; fail('stale'); }
  };
  const canPrepare = () => { check(); if (writeStarted) fail('preparation_used'); };
  const surfaceGuard = (assertSurfaceCurrent: () => void, expiresAtMs?: number) => {
    if (typeof assertSurfaceCurrent !== 'function') fail('invalid_input');
    let invalid = false;
    return () => {
      check();
      if (invalid) fail('stale');
      try {
        assertSurfaceCurrent();
        if (expiresAtMs !== undefined && now() >= expiresAtMs) fail('stale');
      } catch { invalid = true; fail('stale'); }
    };
  };
  const liveReady = (ready: TeamVisualDecisionReady | TeamVisualRevokeReady) => {
    if (ready.projectId !== projectId || ready.issuedAtMs > now() || ready.expiresAtMs <= now()) fail('stale');
  };
  const nonceGuard = (visible: () => void, ready: TeamVisualDecisionReady | TeamVisualRevokeReady) => {
    let invalid = false;
    return () => {
      if (invalid) fail('stale');
      try { visible(); liveReady(ready); }
      catch { invalid = true; fail('stale'); }
    };
  };
  const request = async (action: TeamVisualDecisionAction, payload: Record<string, unknown>, guardCheck: () => void,
    state = { attempted: false, received: false }, idempotencyKey?: string): Promise<unknown> => {
    guardCheck();
    state.attempted = true;
    const raw = await transport.send(action, freeze(payload), guardCheck, idempotencyKey);
    state.received = true;
    guardCheck();
    return raw;
  };
  const selector = (commandId: string) => ({ accountId, projectId, commandId });
  const write = async (capability: object, expected: 'decision' | 'revoke', input: TeamVisualDecisionTap) => {
    check();
    const prepared = preparations.get(capability);
    if (!prepared || (prepared.ready.schema === 'team-visual-decision-ready/v1') !== (expected === 'decision')) fail('invalid_input');
    if (prepared.used || writeStarted) fail('preparation_used');
    prepared.check();
    const ready = prepared.ready, tap = freeze(tapSchema.parse(input));
    if (tap.tapAtMs < ready.issuedAtMs || tap.tapAtMs > now() || tap.tapAtMs >= ready.expiresAtMs) fail('invalid_input');
    const action: TeamVisualDecisionWriteAction = expected === 'decision' ? 'team.visual_review.decide' : 'team.visual_review.revoke';
    const payload = freeze(ready.schema === 'team-visual-decision-ready/v1'
      ? TeamVisualDecideInputSchema.parse({ ...scope, ...tap, projectId, reviewSessionId: ready.reviewSessionId,
        presentationId: ready.presentationId, displayGeneration: ready.displayGeneration, decision: ready.decision, actionNonce: ready.actionNonce })
      : TeamVisualRevokeInputSchema.parse({ ...scope, ...tap, projectId, actionNonce: ready.actionNonce }));
    prepared.used = true; writeStarted = true; // Synchronous, before the first persistence await or a second tap.
    const state = { attempted: false, received: false };
    let commandId: string | undefined, pendingAttempted = false;
    try {
      const command = await commands.prepare(action, payload);
      commandId = TeamVisualDecideRequestSchema.shape.commandId.parse(command.commandId);
      const wire = freeze((action === 'team.visual_review.decide' ? TeamVisualDecideRequestSchema : TeamVisualRevokeRequestSchema).parse(command.payload));
      const { commandId: wireCommandId, ...originalInput } = wire;
      const idempotencyKey = command.idempotencyKey;
      if (command.reused || command.commandId !== wire.commandId || command.commandId === tap.eventId
        || command.idempotencyKey !== `${action === 'team.visual_review.decide' ? 'team_visual_review_decide' : 'team_visual_review_revoke'}:${wire.commandId}`
        || !same(originalInput, payload)) fail('invalid_input');
      commandId = wireCommandId;
      prepared.check();
      pendingAttempted = true;
      const facts = { ...selector(commandId), eventId: tap.eventId, createdAtMs: tap.tapAtMs };
      await recovery.savePending(action === 'team.visual_review.decide' && ready.schema === 'team-visual-decision-ready/v1'
        ? { ...facts, action, decision: ready.decision } : { ...facts, action: 'team.visual_review.revoke' });
      prepared.check();
      const raw = await request(action, wire, prepared.check, state, idempotencyKey);
      const result = freeze(TeamVisualDecisionWriteResponseSchema.parse(parseTeamVisualDecisionJSON(raw)));
      const states = ready.schema === 'team-visual-decision-ready/v1' ? ready.stateIds : [...ready.stateIds].sort();
      const requirements = ready.schema === 'team-visual-decision-ready/v1' ? ready.requirementIds
        : [...new Set(ready.record.effective_states.filter(s => ready.stateIds.includes(s.state_id)).flatMap(s => s.requirement_ids))].sort();
      if (result.projectId !== projectId || result.commandId !== commandId || result.eventId !== tap.eventId
        || result.record.decision !== (ready.schema === 'team-visual-decision-ready/v1' ? ready.decision : 'revoke')
        || result.record.candidate_id !== (ready.schema === 'team-visual-decision-ready/v1' ? ready.candidateId : ready.record.candidate_id)
        || result.record.recorded_version !== ready.expectedDecisionVersion + 1 || !same(result.record.state_ids, states)
        || !same(result.record.requirement_ids, requirements)
        || ready.schema === 'team-visual-revoke-ready/v1' && result.record.scope_id !== ready.record.scope_id) fail();
      prepared.check();
      await recovery.markRecorded(selector(commandId), result.record.decision_id); prepared.check();
      await commands.markConfirmed(commandId); prepared.check();
      return result;
    } catch (cause) {
      // Bookkeeping belongs to the captured account even after route/account loss.
      // A failed setItem may have committed: attempt the monotonic transition,
      // never erase/recreate the fact, and never mask the original failure.
      if (commandId) {
        if (pendingAttempted) { try { await recovery.markUnknown(selector(commandId)); } catch { /* Existing fact remains queryable. */ } }
        try { await commands.markUnknown(commandId); } catch { /* Recovery fact is independent of the old journal. */ }
      }
      const notDispatched = cause && typeof cause === 'object' && 'retry' in cause && cause.retry === 'none'
        && 'dispatchOutcome' in cause && cause.dispatchOutcome === 'not_dispatched';
      const unknown = state.attempted && (state.received || !notDispatched);
      const error = new TeamVisualDecisionClientError(unknown ? 'result_unknown' : 'write_failed',
        unknown ? 'unknown' : 'not_dispatched', commandId);
      Object.defineProperty(error, 'cause', { value: cause });
      throw error;
    }
  };
  check();
  return Object.freeze({
    assertCurrent: check,
    close: () => { closed = true; },
    async prepareDecision(review: TeamVisualDecisionReview, decision: 'approve' | 'reject'): Promise<TeamVisualDecisionPreparation> {
      canPrepare();
      assertTeamVisualDecisionReview(review);
      const gallery = freeze(TeamVisualReviewOpenResponseSchema.parse(review.gallery));
      const receipt = decision === 'approve' ? freeze(TeamVisualReviewReceiptResponseSchema.parse(review.receipt)) : null;
      if (receipt && (receipt.reviewSessionId !== gallery.reviewSessionId || receipt.challengeId !== gallery.challengeId
        || receipt.manifestDigest !== gallery.manifestDigest || receipt.galleryDigest !== gallery.galleryDigest)) fail('invalid_input');
      const visible = surfaceGuard(() => { assertTeamVisualDecisionReview(review); review.assertCurrent(); }, gallery.expiresAtMs);
      const preparing = () => { canPrepare(); visible(); };
      const payload = TeamVisualPrepareDecisionRequestSchema.parse({ ...scope, reviewSessionId: gallery.reviewSessionId, decision });
      const raw = await request('team.visual_review.prepare_decision', payload, preparing);
      const ready = freeze(TeamVisualPrepareDecisionResponseSchema.parse(parseTeamVisualDecisionJSON(raw))); liveReady(ready);
      if (ready.decision !== decision || ready.reviewSessionId !== gallery.reviewSessionId || ready.presentationId !== gallery.presentationId
        || ready.displayGeneration !== gallery.displayGeneration || ready.candidateId !== gallery.candidateId || ready.sourceRunId !== gallery.sourceRunId
        || ready.challengeId !== gallery.challengeId || ready.manifestDigest !== gallery.manifestDigest || ready.galleryDigest !== gallery.galleryDigest
        || ready.expiresAtMs > gallery.expiresAtMs || decision === 'approve' && ready.displayReceiptId !== receipt?.displayReceiptId) fail();
      const capability = Object.freeze({ ready });
      preparations.set(capability, { ready, used: false, check: nonceGuard(visible, ready) });
      return capability;
    },
    decide: (prepared: TeamVisualDecisionPreparation, tap: TeamVisualDecisionTap) => write(prepared, 'decision', tap),
    async prepareRevoke(decisionId: string, stateIds: readonly string[], assertSurfaceCurrent: () => void): Promise<TeamVisualRevokePreparation> {
      canPrepare();
      const visible = surfaceGuard(assertSurfaceCurrent), preparing = () => { canPrepare(); visible(); };
      const payload = TeamVisualPrepareRevokeRequestSchema.parse({ ...scope, projectId, decisionId, stateIds: [...stateIds] });
      const raw = await request('team.visual_review.prepare_revoke', payload, preparing);
      const ready = freeze(TeamVisualPrepareRevokeResponseSchema.parse(parseTeamVisualDecisionJSON(raw))); liveReady(ready);
      if (ready.record.decision_id !== decisionId || !same([...ready.stateIds].sort(), [...payload.stateIds].sort())) fail();
      const capability = Object.freeze({ ready });
      preparations.set(capability, { ready, used: false, check: nonceGuard(visible, ready) });
      return capability;
    },
    revoke: (prepared: TeamVisualRevokePreparation, tap: TeamVisualDecisionTap) => write(prepared, 'revoke', tap),
    async get(decisionId: string) {
      check();
      const payload = TeamVisualDecisionGetRequestSchema.parse({ ...scope, projectId, decisionId });
      const raw = await request('team.visual_review.decision_get', payload, check);
      const result = freeze(TeamVisualDecisionReadResponseSchema.parse(parseTeamVisualDecisionJSON(raw)));
      if (result.projectId !== projectId || result.record.decision_id !== decisionId) fail();
      return result;
    },
    async lookup(commandId: string) {
      check();
      const payload = TeamVisualDecisionLookupRequestSchema.parse({ ...scope, projectId, commandId });
      const raw = await request('team.visual_review.decision_lookup', payload, check);
      const result = freeze(TeamVisualDecisionLookupResponseSchema.parse(parseTeamVisualDecisionJSON(raw)));
      if (result.projectId !== projectId || result.commandId !== commandId) fail();
      if (result.outcome === 'recorded') {
        const original = await recovery.get(selector(commandId)); check();
        if (original) {
          if (result.record.decision !== (original.action === 'team.visual_review.decide' ? original.decision : 'revoke')) fail();
          await recovery.markRecorded(selector(commandId), result.record.decision_id); check();
          await commands.markConfirmed(commandId); check();
        }
      }
      // not_found preserves pending/unknown; it is never permission to POST.
      return result;
    },
    async listRecovery() { check(); const result = await recovery.list(accountId, projectId); check(); return result; },
  });
}
export type TeamVisualDecisionClient = ReturnType<typeof createTeamVisualDecisionClient>;
