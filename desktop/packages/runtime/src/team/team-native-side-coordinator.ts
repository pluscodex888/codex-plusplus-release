import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamIdentifier, TEAM_HISTORY_BYTE_BUDGET } from "./team-context-protocol";
import { readTeamWorkstreamTurnReply } from "./team-public-run-session";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import type { CapturedPublicTeamSideTurn, PublicTeamSideTurnInput } from "./team-public-runtime";
import { decodeTeamControlJSON, TEAM_CONTROL_BODY_LIMIT, type TeamControlResponse } from "./team-control-protocol";
import { committedTeamSideHistory, type CommittedTeamSideHistory, type CommittedTeamSidePair } from "./team-side-context-history";

export type NativeSideState = "queued" | "dispatching" | "accepted" | "completed" | "failed" | "needs_recovery";
export interface NativeSideCorrelation {
  requestId: string | number; connectionId: string; hostId: "local";
  webContentsId?: number; commandId?: string;
}
export interface NativeSideAdmission {
  ownerScope: TeamOwnerScopeSnapshot; threadId: string; parentRunId: string;
  expectedNativeTurnId: string; messageId: string; input: readonly unknown[];
  origin: "desktop" | "mobile"; correlation: NativeSideCorrelation; fingerprintId: string;
}
export interface NativeSideReceipt {
  clientTurnId: string; accountScope: string; threadId: string; parentRunId: string;
  nativeTurnId: string; messageId: string; admissionSequence: number; state: NativeSideState;
  sideTurnId: string; responseId: string; userMessageId: string; assistantMessageId: string;
  childRunId?: string; reply?: string; replyDigest?: string; completionScope?: "turn"; failureCode?: string;
}
interface StoredSideMessage extends NativeSideReceipt {
  inputRaw: string; inputDigest: string; model: string; originalOwnerScope: TeamOwnerScopeSnapshot;
  origin: NativeSideAdmission["origin"]; correlation: NativeSideCorrelation; fingerprintId: string;
  startBodyRaw?: string; startBodyDigest?: string;
}
export interface NativeSideCoordinatorPorts {
  /** Dedicated host-owned journal; separate from the workspace context database. */
  database: TeamSqliteDatabase;
  assertScope(scope: TeamOwnerScopeSnapshot): void;
  capture(input: PublicTeamSideTurnInput & { expectedNativeTurnId: string }): CapturedPublicTeamSideTurn;
  execute(input: PublicTeamSideTurnInput & { onRunStartPrepared(rawBody: string): void; onRunAccepted(runId: string): void }): Promise<Response>;
  /** Read-only run_lookup with the original frozen body; never run_start/retry. */
  lookupRun(scope: TeamOwnerScopeSnapshot, rawBody: string): Promise<TeamControlResponse>;
  readRun(scope: TeamOwnerScopeSnapshot, runId: string): Promise<Record<string, unknown>>;
  notify?(change: Pick<NativeSideReceipt, "accountScope" | "threadId" | "clientTurnId" | "admissionSequence" | "state">): void | Promise<void>;
}
interface ExecutionRequest {
  scope: TeamOwnerScopeSnapshot; record: StoredSideMessage; promise: Promise<NativeSideReceipt>; resolve(value: NativeSideReceipt): void;
}
const terminal = (state: NativeSideState) => state === "completed" || state === "failed";

/** Durable intake and UI history, independent of native model/turn state.
 * admit never executes. The host calls execute only after sending its ACK.
 * Unknown dispatches are queried, never automatically reissued.
 * One active host/coordinator must exclusively own this journal database. */
export class TeamNativeSideCoordinator {
  private requested = new Map<string, ExecutionRequest>();
  private recovering = new Map<string, Promise<NativeSideReceipt>>();
  private draining = new Set<string>();
  constructor(private readonly ports: NativeSideCoordinatorPorts) {
    const db = ports.database;
    db.exec(`PRAGMA busy_timeout=1500; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL;
      CREATE TABLE IF NOT EXISTS team_native_side_messages (
        sequence INTEGER PRIMARY KEY AUTOINCREMENT, client_turn_id TEXT NOT NULL UNIQUE,
        account_scope TEXT NOT NULL, thread_id TEXT NOT NULL, parent_run_id TEXT NOT NULL, record_json TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS team_native_side_correlations (correlation_key TEXT PRIMARY KEY, client_turn_id TEXT NOT NULL);
      CREATE INDEX IF NOT EXISTS team_native_side_parent ON team_native_side_messages(account_scope,thread_id,parent_run_id,sequence);
      CREATE INDEX IF NOT EXISTS team_native_side_history ON team_native_side_messages(account_scope,thread_id,sequence);`);
    sqliteTransaction(db, () => {
      for (const row of db.prepare("SELECT record_json FROM team_native_side_messages").all()) {
        const record = JSON.parse(String(row.record_json)) as StoredSideMessage;
        if (record.state === "dispatching" || record.state === "accepted") this.save({ ...record, state: "needs_recovery", failureCode: "host_restarted_during_dispatch" });
      }
    });
  }
  admit(input: NativeSideAdmission): NativeSideReceipt {
    this.ports.assertScope(input.ownerScope); validateAdmission(input);
    const inputRaw = canonicalJSON(input.input);
    if (Buffer.byteLength(inputRaw) > TEAM_HISTORY_BYTE_BUDGET) throw new Error("team_history_too_large");
    const id = teamBytesDigest(canonicalJSON(["team-workstream/v1", input.ownerScope.accountScope, input.threadId, input.parentRunId, input.messageId]));
    const correlationKey = canonicalJSON([input.ownerScope.accountScope, input.ownerScope.generation, input.correlation.connectionId,
      input.correlation.hostId, input.correlation.webContentsId ?? null, input.correlation.requestId, input.correlation.commandId ?? null]);
    const value = sqliteTransaction(this.ports.database, () => {
      const alias = this.ports.database.prepare("SELECT client_turn_id FROM team_native_side_correlations WHERE correlation_key=?").get(correlationKey);
      if (alias && alias.client_turn_id !== id) throw new Error("team_side_request_correlation_conflict");
      let record = this.load(id);
      if (record) {
        if (record.accountScope !== input.ownerScope.accountScope || record.threadId !== input.threadId || record.parentRunId !== input.parentRunId
          || record.nativeTurnId !== input.expectedNativeTurnId || record.messageId !== input.messageId || record.inputRaw !== inputRaw
          || record.inputDigest !== teamBytesDigest(inputRaw)) throw new Error("team_side_message_conflict");
      } else {
        const captured = this.ports.capture({ ...input, signal: new AbortController().signal });
        this.ports.assertScope(input.ownerScope);
        if (captured.clientTurnId !== id || captured.inputRaw !== inputRaw || captured.threadId !== input.threadId
          || captured.parentRunId !== input.parentRunId || captured.nativeTurnId !== input.expectedNativeTurnId || captured.messageId !== input.messageId
          || !/^team:[1-9][0-9]*$/.test(captured.model)) throw new Error("team_side_capture_identity_mismatch");
        record = { clientTurnId: id, accountScope: input.ownerScope.accountScope, threadId: input.threadId, parentRunId: input.parentRunId,
          nativeTurnId: input.expectedNativeTurnId, messageId: input.messageId, admissionSequence: 0, state: "queued",
          sideTurnId: "turn_team_side_" + id, responseId: "resp_team_" + id, userMessageId: "msg_team_side_user_" + id, assistantMessageId: "msg_team_" + id,
          inputRaw, inputDigest: teamBytesDigest(inputRaw), model: captured.model, originalOwnerScope: structuredClone(input.ownerScope),
          origin: input.origin, correlation: structuredClone(input.correlation), fingerprintId: input.fingerprintId };
        this.ports.database.prepare("INSERT INTO team_native_side_messages(client_turn_id,account_scope,thread_id,parent_run_id,record_json) VALUES(?,?,?,?,?)")
          .run(id, record.accountScope, record.threadId, record.parentRunId, JSON.stringify(record));
        record.admissionSequence = Number(this.ports.database.prepare("SELECT sequence FROM team_native_side_messages WHERE client_turn_id=?").get(id)!.sequence);
        this.save(record);
      }
      this.ports.database.prepare("INSERT OR IGNORE INTO team_native_side_correlations VALUES(?,?)").run(correlationKey, id);
      return record;
    });
    this.changed(value); return receipt(value);
  }
  get(scope: TeamOwnerScopeSnapshot, clientTurnId: string): NativeSideReceipt | undefined {
    this.ports.assertScope(scope); const record = this.load(teamIdentifier(clientTurnId));
    return record?.accountScope === scope.accountScope ? receipt(record) : undefined;
  }
  readMessage(scope: TeamOwnerScopeSnapshot, clientTurnId: string): (NativeSideReceipt & { inputRaw: string }) | undefined {
    this.ports.assertScope(scope); const record = this.load(teamIdentifier(clientTurnId));
    return record?.accountScope === scope.accountScope ? { ...receipt(record), inputRaw: record.inputRaw } : undefined;
  }
  /** Model-context snapshot, not the UI's bounded page. Never executes or
   * reconciles a receipt. A side's sequence excludes itself and later input. */
  committedHistory(scope: TeamOwnerScopeSnapshot, threadId: string, beforeClientTurnId?: string): CommittedTeamSideHistory {
    this.ports.assertScope(scope); teamIdentifier(threadId);
    return sqliteTransaction(this.ports.database, () => {
      let watermark: number;
      if (beforeClientTurnId !== undefined) {
        const anchor = this.owned(scope, beforeClientTurnId);
        const indexed = this.ports.database.prepare("SELECT sequence,account_scope,thread_id FROM team_native_side_messages WHERE client_turn_id=?").get(beforeClientTurnId);
        if (anchor.threadId !== threadId || !Number.isSafeInteger(anchor.admissionSequence) || anchor.admissionSequence < 1
          || indexed?.account_scope !== scope.accountScope || indexed.thread_id !== threadId || Number(indexed.sequence) !== anchor.admissionSequence) throw new Error("team_side_history_identity_invalid");
        watermark = anchor.admissionSequence - 1;
      } else watermark = Number(this.ports.database.prepare("SELECT COALESCE(MAX(sequence),0) AS watermark FROM team_native_side_messages WHERE account_scope=? AND thread_id=?").get(scope.accountScope, threadId)!.watermark);
      const entries: CommittedTeamSidePair[] = []; let cursor = 0, bytes = 0;
      while (cursor < watermark) {
        const rows = this.ports.database.prepare("SELECT sequence,client_turn_id,record_json FROM team_native_side_messages WHERE account_scope=? AND thread_id=? AND sequence>? AND sequence<=? ORDER BY sequence LIMIT 10")
          .all(scope.accountScope, threadId, cursor, watermark);
        if (!rows.length) break;
        for (const row of rows) {
          const record = JSON.parse(String(row.record_json)) as StoredSideMessage;
          if (record.accountScope !== scope.accountScope || record.threadId !== threadId || record.clientTurnId !== row.client_turn_id
            || record.admissionSequence !== Number(row.sequence)) throw new Error("team_side_history_identity_invalid");
          cursor = record.admissionSequence;
          if (record.state !== "completed") continue;
          if (record.completionScope !== "turn" || !record.childRunId || !/^[a-f0-9]{32}$/.test(record.childRunId)
            || record.childRunId === record.parentRunId || !record.reply || !record.replyDigest) throw new Error("team_side_reply_missing");
          const entry = { clientTurnId: record.clientTurnId, sequence: record.admissionSequence, nativeTurnId: record.nativeTurnId, userMessageId: record.userMessageId,
            assistantMessageId: record.assistantMessageId, inputRaw: record.inputRaw, inputDigest: record.inputDigest,
            reply: record.reply, replyDigest: record.replyDigest };
          bytes += Buffer.byteLength(canonicalJSON(entry));
          if (bytes > TEAM_HISTORY_BYTE_BUDGET) throw new Error("team_history_too_large");
          entries.push(entry);
        }
      }
      this.ports.assertScope(scope);
      return committedTeamSideHistory(scope.accountScope, threadId, watermark, entries, beforeClientTurnId);
    });
  }
  /** Local boolean routing hint only: an old side receipt owns its native
   * turn, not every future direct turn in the same thread. This reads no
   * message content and grants no ownership; readThread/admit still check the
   * authenticated scope after ingress decides to handle a potential ACK retry. */
  hasNativeTurn(threadId: string, nativeTurnId: string): boolean {
    try { teamIdentifier(threadId); teamIdentifier(nativeTurnId); }
    catch { return false; }
    return !!this.ports.database.prepare("SELECT 1 FROM team_native_side_messages WHERE thread_id=? AND json_extract(record_json,'$.nativeTurnId')=? LIMIT 1")
      .get(threadId, nativeTurnId);
  }
  readThread(scope: TeamOwnerScopeSnapshot, threadId: string): Array<NativeSideReceipt & { inputRaw: string }> {
    this.ports.assertScope(scope); teamIdentifier(threadId);
    return this.ports.database.prepare("SELECT record_json FROM team_native_side_messages WHERE account_scope=? AND thread_id=? ORDER BY sequence")
      .all(scope.accountScope, threadId).map(row => { const record = JSON.parse(String(row.record_json)) as StoredSideMessage; return { ...receipt(record), inputRaw: record.inputRaw }; });
  }
  readPage(scope: TeamOwnerScopeSnapshot, threadId: string, before?: number): {
    records: Array<NativeSideReceipt & { inputRaw: string }>; olderThan: number | null;
  } {
    this.ports.assertScope(scope); teamIdentifier(threadId);
    if (before !== undefined && (!Number.isSafeInteger(before) || before <= 0)) throw new Error("team_side_history_cursor_invalid");
    const limit = 10;
    const rows = this.ports.database.prepare("SELECT record_json FROM team_native_side_messages WHERE account_scope=? AND thread_id=? AND sequence<? ORDER BY sequence DESC LIMIT ?")
      .all(scope.accountScope, threadId, before ?? Number.MAX_SAFE_INTEGER, limit + 1);
    const hasOlder = rows.length > limit;
    const records = rows.slice(0, limit).reverse().map(row => {
      const record = JSON.parse(String(row.record_json)) as StoredSideMessage; return { ...receipt(record), inputRaw: record.inputRaw };
    });
    return { records, olderThan: hasOlder ? records[0].admissionSequence : null };
  }
  /** Explicitly called after ACK. Completion/unknown barriers never send again. */
  execute(scope: TeamOwnerScopeSnapshot, clientTurnId: string): Promise<NativeSideReceipt> {
    const record = this.owned(scope, clientTurnId), existing = this.requested.get(clientTurnId);
    if (existing) return existing.promise;
    if (record.state !== "queued") return Promise.resolve(receipt(record));
    let resolve!: (value: NativeSideReceipt) => void;
    const promise = new Promise<NativeSideReceipt>(done => resolve = done);
    this.requested.set(clientTurnId, { scope, record, promise, resolve });
    void this.drain(record); return promise;
  }
  /** This read-only recovery cannot issue run_start, model or tool requests. */
  async recover(scope: TeamOwnerScopeSnapshot, clientTurnId: string): Promise<NativeSideReceipt> {
    const record = this.owned(scope, clientTurnId), existing = this.recovering.get(clientTurnId);
    if (existing) return existing;
    if (terminal(record.state) || record.state === "queued" || this.requested.has(clientTurnId)) return receipt(record);
    const recovery = this.recoverRecord(scope, record);
    this.recovering.set(clientTurnId, recovery);
    try { return await recovery; } finally { this.recovering.delete(clientTurnId); }
  }
  private async recoverRecord(scope: TeamOwnerScopeSnapshot, record: StoredSideMessage): Promise<NativeSideReceipt> {
    try {
      if (!record.childRunId) {
        // Old rows cannot be rebuilt from current context, capabilities or budgets.
        if (record.startBodyRaw === undefined) return receipt(record);
        validateStartBody(record, record.startBodyRaw);
        if (record.startBodyDigest !== teamBytesDigest(record.startBodyRaw)) throw new Error("team_side_start_digest_mismatch");
        const response = await this.ports.lookupRun(scope, record.startBodyRaw); this.ports.assertScope(scope);
        if (response.status !== 200) {
          record = { ...record, state: "needs_recovery", failureCode: "side_lookup_http_" + response.status };
          this.save(record); this.changed(record); return receipt(record);
        }
        const envelope = decodeTeamControlJSON(response), accepted = envelope.data as Record<string, unknown> | undefined;
        if (envelope.success !== true || !accepted || typeof accepted !== "object" || Array.isArray(accepted)
          || typeof accepted.run_id !== "string" || !/^[a-f0-9]{32}$/.test(accepted.run_id) || accepted.run_id === record.parentRunId
          || accepted.parent_run_id !== record.parentRunId || accepted.workstream_id !== accepted.run_id
          || accepted.workstream_kind !== "intake") throw new Error("team_side_lookup_identity_mismatch");
        record = { ...record, state: "needs_recovery", childRunId: accepted.run_id };
        this.save(record); // Bind the validated receipt before another network read.
      }
      const childRunId = record.childRunId;
      if (!childRunId) throw new Error("team_side_acceptance_missing");
      const run = await this.ports.readRun(scope, childRunId); this.ports.assertScope(scope);
      record = this.fromSnapshot(record, run);
    } catch {
      this.ports.assertScope(scope);
      record = { ...record, state: "needs_recovery", failureCode: "side_recovery_unverified" };
      delete record.reply; delete record.replyDigest; delete record.completionScope;
    }
    this.save(record); this.changed(record); return receipt(record);
  }
  private async drain(anchor: StoredSideMessage): Promise<void> {
    const key = canonicalJSON([anchor.accountScope, anchor.threadId, anchor.parentRunId]);
    if (this.draining.has(key)) return;
    this.draining.add(key);
    try {
      for (;;) {
        const records = this.ports.database.prepare("SELECT record_json FROM team_native_side_messages WHERE account_scope=? AND thread_id=? AND parent_run_id=? ORDER BY sequence")
          .all(anchor.accountScope, anchor.threadId, anchor.parentRunId).map(row => JSON.parse(String(row.record_json)) as StoredSideMessage);
        const first = records.find(record => !terminal(record.state));
        if (!first) break;
        if (first.state !== "queued") {
          // A prior unknown dispatch is an execution barrier, not permission to
          // start later effects. Callers receive the truthful queued receipt.
          for (const record of records) this.finishRequest(record);
          break;
        }
        const request = this.requested.get(first.clientTurnId);
        if (!request) break; // An earlier admission has not yet been ACKed.
        await this.dispatch(first, request.scope);
        this.finishRequest(this.load(first.clientTurnId)!);
      }
    } catch {
      // A journal failure must not leave an ACKed host request hanging or
      // permit a native fallback. Durable dispatch markers remain available.
      for (const [id, request] of this.requested) {
        let record = request.record;
        try { record = this.load(id) ?? record; } catch { /* Retain the admitted identity if the database is unavailable. */ }
        if (record?.accountScope === anchor.accountScope && record.threadId === anchor.threadId && record.parentRunId === anchor.parentRunId) {
          this.requested.delete(id); request.resolve({ ...receipt(record), state: "needs_recovery", failureCode: "side_journal_unavailable" });
        }
      }
    } finally { this.draining.delete(key); }
  }
  private async dispatch(record: StoredSideMessage, scope: TeamOwnerScopeSnapshot): Promise<void> {
    let sent = false, claimed = false;
    try {
      this.ports.assertScope(scope);
      claimed = sqliteTransaction(this.ports.database, () => {
        const current = this.load(record.clientTurnId);
        if (!current || current.state !== "queued") return false;
        record = { ...current, state: "dispatching" }; this.save(record); return true;
      });
      if (!claimed) return;
      const input = { ownerScope: scope, threadId: record.threadId, parentRunId: record.parentRunId, expectedNativeTurnId: record.nativeTurnId,
        messageId: record.messageId, input: parseTeamJSON(record.inputRaw) as unknown[], signal: new AbortController().signal };
      const capture = this.ports.capture(input);
      if (capture.clientTurnId !== record.clientTurnId || capture.nativeTurnId !== record.nativeTurnId || capture.inputRaw !== record.inputRaw
        || capture.model !== record.model || teamBytesDigest(record.inputRaw) !== record.inputDigest) throw new Error("team_side_capture_identity_mismatch");
      this.ports.assertScope(scope);
      sent = true;
      const response = await this.ports.execute({ ...input, onRunStartPrepared: rawBody => {
        this.ports.assertScope(scope); validateStartBody(record, rawBody);
        record = sqliteTransaction(this.ports.database, () => {
          const current = this.load(record.clientTurnId);
          if (!current || current.state !== "dispatching") throw new Error("team_side_start_state_invalid");
          const digest = teamBytesDigest(rawBody);
          if ((current.startBodyRaw !== undefined || current.startBodyDigest !== undefined)
            && (current.startBodyRaw !== rawBody || current.startBodyDigest !== digest)) throw new Error("team_side_start_body_conflict");
          const next = { ...current, startBodyRaw: rawBody, startBodyDigest: digest }; this.save(next); return next;
        });
      }, onRunAccepted: runId => {
        if (record.startBodyRaw === undefined || record.startBodyDigest !== teamBytesDigest(record.startBodyRaw)) throw new Error("team_side_start_body_missing");
        if (!/^[a-f0-9]{32}$/.test(runId) || runId === record.parentRunId || record.childRunId && record.childRunId !== runId) throw new Error("team_side_run_identity_mismatch");
        this.ports.assertScope(scope);
        record = { ...record, state: "accepted", childRunId: runId }; this.save(record); this.changed(record);
      } });
      this.ports.assertScope(scope);
      if (!response.ok) {
        await response.body?.cancel();
        record = { ...record, state: record.childRunId || response.status >= 500 ? "needs_recovery" : "failed", failureCode: "side_http_" + response.status };
      } else {
        const projected = await readSideResponse(response, record); this.ports.assertScope(scope);
        if (!record.childRunId) throw new Error("team_side_acceptance_missing");
        const run = await this.ports.readRun(scope, record.childRunId); this.ports.assertScope(scope);
        record = this.fromSnapshot(record, run);
        if (projected.status === "completed" && (record.state !== "completed" || record.reply !== projected.text)
          || projected.status !== "completed" && record.state === "completed") throw new Error("team_side_reply_snapshot_mismatch");
      }
    } catch {
      if (!claimed) return;
      // Never fall back to native or issue a second run/model/tool dispatch.
      record = { ...record, state: sent ? "needs_recovery" : "failed", failureCode: sent ? "side_dispatch_outcome_unknown" : "side_source_unavailable" };
      delete record.reply; delete record.replyDigest; delete record.completionScope;
    }
    this.save(record); this.changed(record);
  }
  private fromSnapshot(record: StoredSideMessage, run: Record<string, unknown>): StoredSideMessage {
    if (run.id !== record.childRunId || run.session_id !== record.threadId || run.parent_run_id !== record.parentRunId
      || run.workstream_id !== record.childRunId || run.workstream_kind !== "intake") throw new Error("team_side_run_identity_mismatch");
    if (run.state === "completed") {
      const result = readTeamWorkstreamTurnReply(run);
      if (!result) throw new Error("team_side_reply_missing");
      const next = { ...record, state: "completed" as const, reply: result.assistant_reply, replyDigest: result.assistant_reply_digest, completionScope: "turn" as const };
      delete next.failureCode; return next;
    }
    return { ...record, state: ["failed", "canceled"].includes(String(run.state)) ? "failed" : "needs_recovery", failureCode: "side_run_" + String(run.state) };
  }
  private finishRequest(record: StoredSideMessage): void {
    const request = this.requested.get(record.clientTurnId);
    if (request) { this.requested.delete(record.clientTurnId); request.resolve(receipt(record)); }
  }
  private owned(scope: TeamOwnerScopeSnapshot, id: string): StoredSideMessage {
    this.ports.assertScope(scope); const record = this.load(teamIdentifier(id));
    if (!record || record.accountScope !== scope.accountScope) throw new Error("team_side_message_not_found"); return record;
  }
  private load(id: string): StoredSideMessage | undefined {
    const row = this.ports.database.prepare("SELECT record_json FROM team_native_side_messages WHERE client_turn_id=?").get(id);
    return row ? JSON.parse(String(row.record_json)) as StoredSideMessage : undefined;
  }
  private save(record: StoredSideMessage): void {
    this.ports.database.prepare("UPDATE team_native_side_messages SET record_json=? WHERE client_turn_id=?").run(JSON.stringify(record), record.clientTurnId);
  }
  private changed(record: StoredSideMessage): void {
    const value = { accountScope: record.accountScope, threadId: record.threadId, clientTurnId: record.clientTurnId,
      admissionSequence: record.admissionSequence, state: record.state };
    void Promise.resolve().then(() => this.ports.notify?.(value)).catch(() => {});
  }
}

function receipt(record: StoredSideMessage): NativeSideReceipt {
  const { inputRaw: _input, inputDigest: _digest, originalOwnerScope: _owner, correlation: _correlation, fingerprintId: _fingerprint,
    origin: _origin, model: _model, startBodyRaw: _start, startBodyDigest: _startDigest, ...value } = record;
  return structuredClone(value);
}
function validateStartBody(record: StoredSideMessage, rawBody: string): void {
  if (typeof rawBody !== "string" || Buffer.byteLength(rawBody) > TEAM_CONTROL_BODY_LIMIT) throw new Error("team_side_start_body_invalid");
  const value = parseTeamJSON(rawBody) as Record<string, unknown>;
  if (!value || typeof value !== "object" || Array.isArray(value) || value.client_turn_id !== record.clientTurnId
    || value.idempotency_key !== record.clientTurnId || value.model !== record.model || value.parent_run_id !== record.parentRunId
    || value.workstream_protocol !== "team-workstream/v1" || typeof value.context_receipt_id !== "string" || !value.context_receipt_id
    || !Array.isArray(value.input) || canonicalJSON(value.input) !== record.inputRaw) throw new Error("team_side_start_body_identity_mismatch");
}
function validateAdmission(input: NativeSideAdmission): void {
  [input.threadId, input.expectedNativeTurnId, input.messageId, input.fingerprintId, input.correlation.connectionId].forEach(teamIdentifier);
  if (!/^[a-f0-9]{64}$/.test(input.ownerScope.accountScope) || !Number.isSafeInteger(input.ownerScope.generation)
    || !/^[a-f0-9]{32}$/.test(input.parentRunId) || !Array.isArray(input.input) || !["desktop", "mobile"].includes(input.origin)
    || input.correlation.hostId !== "local" || typeof input.correlation.requestId !== "string" && !Number.isSafeInteger(input.correlation.requestId)
    || typeof input.correlation.requestId === "string" && (!input.correlation.requestId || Buffer.byteLength(input.correlation.requestId) > 256)
    || input.correlation.webContentsId !== undefined && (!Number.isSafeInteger(input.correlation.webContentsId) || input.correlation.webContentsId <= 0)) throw new Error("team_side_admission_invalid");
  if (input.correlation.commandId !== undefined) teamIdentifier(input.correlation.commandId);
}
async function readSideResponse(response: Response, identity: StoredSideMessage): Promise<{ status: string; text: string }> {
  if (!response.body || !response.headers.get("content-type")?.includes("text/event-stream")) throw new Error("team_side_stream_invalid");
  const reader = response.body.getReader(), decoder = new TextDecoder("utf-8", { fatal: true });
  let buffer = "", bytes = 0, result: { status: string; text: string } | undefined;
  const consume = (frame: string) => {
    const raw = frame.split("\n").filter(line => line.startsWith("data:")).map(line => line.slice(5).trimStart()).join("\n");
    if (!raw || raw === "[DONE]") return;
    const event = parseTeamJSON(raw) as Record<string, unknown>;
    if (!["response.completed", "response.failed", "response.incomplete"].includes(String(event.type))) return;
    if (result) throw new Error("team_side_terminal_duplicated");
    const value = event.response as Record<string, unknown>;
    if (!value || value.id !== identity.responseId || value.model !== identity.model) throw new Error("team_side_response_identity_mismatch");
    if (event.type !== "response.completed") { result = { status: String(event.type), text: "" }; return; }
    const output = value.output as Array<Record<string, unknown>>;
    if (value.status !== "completed" || !Array.isArray(output) || output.length !== 1 || output[0].id !== identity.assistantMessageId
      || output[0].type !== "message" || output[0].role !== "assistant" || output[0].status !== "completed" || !Array.isArray(output[0].content)) throw new Error("team_side_reply_invalid");
    const content = output[0].content as Array<Record<string, unknown>>;
    if (content.length !== 1 || content[0].type !== "output_text" || typeof content[0].text !== "string" || !content[0].text.trim()) throw new Error("team_side_reply_invalid");
    result = { status: "completed", text: content[0].text };
  };
  try {
    for (;;) {
      const part = await reader.read();
      if (part.done) { buffer += decoder.decode(); break; }
      bytes += part.value.byteLength; if (bytes > 16 * TEAM_HISTORY_BYTE_BUDGET) throw new Error("team_side_stream_too_large");
      buffer += decoder.decode(part.value, { stream: true }); buffer = buffer.replace(/\r\n/g, "\n");
      for (;;) { const end = buffer.indexOf("\n\n"); if (end < 0) break; consume(buffer.slice(0, end)); buffer = buffer.slice(end + 2); }
    }
    if (buffer.trim()) consume(buffer);
    if (!result) throw new Error("team_side_stream_interrupted"); return result;
  } catch (error) { await reader.cancel(error).catch(() => {}); throw error; }
  finally { reader.releaseLock(); }
}
