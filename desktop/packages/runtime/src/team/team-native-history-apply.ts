import { TeamContextError, canonicalJSON, parseTeamJSON, teamBytesDigest, TEAM_HISTORY_BYTE_BUDGET } from "./team-context-protocol";
import { readEffectiveTeamRolloutHistory } from "./team-effective-rollout-history";
import type { HistoryImportIntent, TeamContextStore } from "./team-context-store";
import { WINDOWS_TEAM_SCHEMA_FINGERPRINT } from "./codex-team-agent-adapter";

export interface TeamNativeHistoryTarget {
  accountScope: string; workspaceId: string; workspaceEpoch: string;
  sessionId: string; threadId: string; fingerprintId: string;
  status: "idle" | "active" | "unknown";
  /** Complete raw Responses items, not thread/read display items. */
  historyRaw: string;
}
export interface TeamNativeHistoryApplyPort {
  /** The host must hold its shared turn/start, steer and inject arbiter until
   * this callback ends. An idle status observation alone is not a lock. */
  withExclusiveThread<T>(threadId: string, action: () => Promise<T>): Promise<T>;
  readTarget(threadId: string): Promise<TeamNativeHistoryTarget>;
  injectItems(threadId: string, items: readonly unknown[]): Promise<unknown>;
  assertOwner(): void;
}

/** Applies a COMPLETE cached snapshot to an idle native thread by appending
 * only its missing suffix. The entire baseline must match the prefix; this is
 * not truncation, windowing, or replacement of the user's existing history.
 * Empty RPC ACKs are ignored. Only full readback establishes completion. */
export class TeamNativeHistoryApplier {
  constructor(private readonly store: TeamContextStore, private readonly port: TeamNativeHistoryApplyPort) {}

  apply(importId: string, historyRaw: string): Promise<HistoryImportIntent> {
    const local = this.store.historyImport(importId);
    if (!local?.serverCacheConfirmed || local.state === "conflict") throw failure("team_history_native_unconfirmed");
    if (teamBytesDigest(historyRaw) !== local.sourceHistoryDigest) throw failure("team_history_digest_mismatch");
    const expected = parseHistory(historyRaw);
    const digest = teamBytesDigest(canonicalJSON(expected));
    const claimDigest = teamBytesDigest(canonicalJSON([local.importId, local.targetThreadId, local.targetBaselineDigest, local.sourceHistoryDigest, digest]));
    return this.port.withExclusiveThread(local.targetThreadId, async () => {
      const read = async () => {
        this.port.assertOwner();
        const target = await this.port.readTarget(local.targetThreadId);
        this.port.assertOwner(); this.validateTarget(target, local);
        return { target, items: parseHistory(target.historyRaw) };
      };
      let observed = await read();
      const isComplete = () => nativeHistoryMatchesSnapshot(expected, observed.items);
      if (isComplete()) return this.store.recordNativeHistoryApplied(importId, digest);
      if (local.state === "committed") throw failure("team_history_native_changed");
      // A changed baseline must never receive a best-effort suffix or a full
      // snapshot appended twice. Caller has to resolve the actual divergence.
      if (teamBytesDigest(observed.target.historyRaw) !== local.targetBaselineDigest
        || observed.items.length > expected.length
        || !nativeHistoryMatchesSnapshot(expected.slice(0, observed.items.length), observed.items)) throw failure("team_history_baseline_conflict");
      if (!this.store.claimNativeHistoryApply(importId, claimDigest)) throw failure("team_history_native_unknown");
      this.port.assertOwner();
      // Retain the first RPC error, but still inspect actual durable state: the
      // server might have applied the items before its response was lost.
      let rpcFailure: unknown;
      // Encoders may normalize their input in place. The expected snapshot
      // must remain independent, otherwise a corrupt write can validate itself.
      try { await this.port.injectItems(local.targetThreadId, structuredClone(expected.slice(observed.items.length))); }
      catch (error) { rpcFailure = error; }
      try { observed = await read(); }
      catch (readFailure) {
        if (rpcFailure !== undefined) throw new AggregateError([rpcFailure, readFailure], "team_history_native_rpc_and_readback_failed", { cause: rpcFailure });
        throw readFailure;
      }
      if (isComplete()) return this.store.recordNativeHistoryApplied(importId, digest);
      if (rpcFailure !== undefined) throw rpcFailure;
      throw failure("team_history_native_unconfirmed");
    });
  }

  private validateTarget(target: TeamNativeHistoryTarget, local: HistoryImportIntent): void {
    const r = this.store.registration;
    if (target.accountScope !== r.accountScope || target.workspaceId !== r.workspaceId || target.workspaceEpoch !== r.workspaceEpoch
      || target.sessionId !== local.sessionId || target.threadId !== local.targetThreadId) throw failure("team_history_native_identity_mismatch");
    if (target.fingerprintId !== WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId) throw failure("team_runtime_unverified");
    if (target.status !== "idle") throw failure("team_history_native_not_idle");
  }
}

/** Fingerprint 7940 adds runtime bookkeeping and IDs where the source omitted
 * them. These additions are not model content. Existing non-empty item IDs,
 * call IDs, output IDs, arguments, results and order must still match exactly.
 * No unknown extra field or changed source field is accepted. */
export function nativeHistoryMatchesSnapshot(expected: readonly unknown[], actual: readonly unknown[]): boolean {
  if (expected.length !== actual.length) return false;
  return expected.every((value, index) => {
    if (!value || typeof value !== "object" || !actual[index] || typeof actual[index] !== "object") return false;
    const source = { ...value as Record<string, unknown> }, observed = { ...actual[index] as Record<string, unknown> };
    delete source.internal_chat_message_metadata_passthrough;
    delete observed.internal_chat_message_metadata_passthrough;
    if ((source.id === undefined || source.id === null) && typeof observed.id === "string" && /^(msg|fc|fco|ctc|ctco|rs)_[A-Za-z0-9-]+$/.test(observed.id)) {
      delete observed.id; delete source.id;
    }
    return canonicalJSON(source) === canonicalJSON(observed);
  });
}

/** Read the caller-resolved, owned rollout using the same pinned effective
 * history rules as public direct-to-team adoption. Never writes the file. */
export function readTeamNativeRolloutHistory(path: string, threadId: string): string {
  return readEffectiveTeamRolloutHistory({ path, threadId, errorScope: "native" });
}

function parseHistory(raw: string): unknown[] {
  if (Buffer.byteLength(raw) > TEAM_HISTORY_BYTE_BUDGET) throw failure("team_history_too_large", 413);
  const parsed = parseTeamJSON(raw);
  if (!Array.isArray(parsed) || parsed.some(item => item === null || typeof item !== "object" || Array.isArray(item))) throw failure("team_history_invalid", 400);
  return parsed;
}
function failure(code: string, status = 409): TeamContextError { return new TeamContextError(code, code, status); }
