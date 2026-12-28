import { AsyncLocalStorage } from "node:async_hooks";
import { closeSync, openSync, readSync, realpathSync, statSync } from "node:fs";
import { isAbsolute, relative, sep } from "node:path";
import { WINDOWS_TEAM_SCHEMA_FINGERPRINT } from "./codex-team-agent-adapter";
import { canonicalJSON, parseTeamJSON, TeamContextError, teamIdentifier } from "./team-context-protocol";
import type { TeamWorkspaceRegistration } from "./team-context-store";
import { getTeamNativeConnectionFence } from "./team-native-connection-fence";
import { readTeamNativeRolloutHistory, type TeamNativeHistoryApplyPort, type TeamNativeHistoryTarget } from "./team-native-history-apply";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import { resolvePhysicalWorkspace } from "./team-workspace-lock";

/** Verified in .vite/build/src-BiETdQsO.js, SHA c7ed3890b1421ae3abe681b43c3c34f381d4f6402f6bf3d99ddebb67668a9859.
 * AppServerConnection.connection is the live transport: start assigns a new
 * object; stop/closed clears it; message callbacks reject old object identity.
 * Neither authTokenGeneration nor catalogRequestGeneration identifies it.
 * readThread returns RPC result.thread (not the result envelope). Thread shape:
 * maintenance/team-collaboration-20261001/native-history-apply/native-r3.json.
 */
export interface TeamNativeHistoryHostPortOptions {
  enabled?: boolean;
  fingerprint?: { mode: string; id: string };
  connection: object;
  /** Re-resolve the same owning window/host registry; never a global last thread. */
  currentConnection(): object | undefined;
  ownerScope: TeamOwnerScopeSnapshot;
  assertOwnerScope(scope: TeamOwnerScopeSnapshot): void;
  registration: TeamWorkspaceRegistration;
  assertWriteOwnership(): void;
  sessionId: string;
  threadId: string;
  nativeHome: string;
  /** Trusted host resolver, not a path from the renderer or model response. */
  resolveRollout(threadId: string): Promise<string | null>;
}

interface NativeConnection {
  connection: object | null;
  sendInternalRequest: unknown;
  clientRequestQueue: { dispatch: unknown };
  getConnectionState(): unknown;
  readThread(threadId: string, options: { includeTurns: true }): Promise<unknown>;
  sendAppServerRequest(method: string, params: Record<string, unknown>, beforeSend: () => void): Promise<unknown>;
}

/** Consume an already installed shared fence; never installs hooks or starts a
 * model. Callers can hold withExclusiveThread across prepare/apply/bridge ACK.
 * The applier's inner acquisition is reentrant on that same fence. */
export function createTeamNativeHistoryHostPort(options: TeamNativeHistoryHostPortOptions): TeamNativeHistoryApplyPort | undefined {
  if (options.enabled !== true || options.fingerprint?.mode !== "exact"
    || options.fingerprint.id !== WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId) return undefined;
  const { connection, currentConnection, ownerScope, assertOwnerScope, assertWriteOwnership, resolveRollout } = options;
  const fence = getTeamNativeConnectionFence(connection);
  if (!fence) throw failure("team_history_native_fence_unavailable");
  const raw = connection as NativeConnection;
  if (typeof raw.readThread !== "function" || typeof raw.sendAppServerRequest !== "function" || typeof raw.getConnectionState !== "function"
    || !object(raw.connection)) throw failure("team_history_native_connection_unverified");
  const transport = raw.connection, readThread = raw.readThread, request = raw.sendAppServerRequest, state = raw.getConnectionState;
  const internalHook = raw.sendInternalRequest, queue = raw.clientRequestQueue, dispatchHook = queue.dispatch;
  const scopeIdentity = canonicalJSON(ownerScope), registration = structuredClone(options.registration);
  const sessionId = teamIdentifier(options.sessionId), threadId = teamIdentifier(options.threadId);
  if (registration.accountScope !== ownerScope.accountScope) throw failure("team_history_native_identity_mismatch");
  if (!isAbsolute(options.nativeHome)) throw failure("team_history_native_path_invalid");
  const nativeHome = realpathSync.native(options.nativeHome);
  const transactions = new AsyncLocalStorage<{ active: boolean }>();

  const assertOwner = () => {
    assertOwnerScope(ownerScope); assertWriteOwnership();
    if (canonicalJSON(ownerScope) !== scopeIdentity || currentConnection() !== connection || raw.connection !== transport
      || raw.readThread !== readThread || raw.sendAppServerRequest !== request || raw.getConnectionState !== state
      || raw.sendInternalRequest !== internalHook || raw.clientRequestQueue !== queue || queue.dispatch !== dispatchHook
      || state.call(raw) !== "connected" || getTeamNativeConnectionFence(connection) !== fence) throw failure("team_history_native_connection_changed");
    assertPhysical(registration.physical.canonicalRoot);
  };
  const assertPhysical = (cwd: unknown) => {
    if (typeof cwd !== "string" || !isAbsolute(cwd)) throw failure("team_history_native_workspace_mismatch");
    const physical = resolvePhysicalWorkspace(cwd);
    if (physical.physicalId !== registration.physical.physicalId
      || !samePath(physical.canonicalRoot, registration.physical.canonicalRoot)) throw failure("team_history_native_workspace_mismatch");
  };
  const assertTransaction = (id: string) => {
    if (id !== threadId) throw failure("team_history_native_identity_mismatch");
    if (!transactions.getStore()?.active) throw failure("team_history_native_transaction_required");
    assertOwner();
  };
  const readTarget = async (id: string): Promise<TeamNativeHistoryTarget> => {
    assertTransaction(id);
    const thread = object(await readThread.call(raw, id, { includeTurns: true }));
    assertTransaction(id);
    const status = object(thread?.status);
    // Extra data in a display thread is never used as history or permissions.
    // Unknown status/turn states must not be interpreted as idle.
    if (!thread
      || thread.id !== id || thread.sessionId !== sessionId || thread.cliVersion !== WINDOWS_TEAM_SCHEMA_FINGERPRINT.cliVersion
      || Object.keys(thread).some(key => !THREAD_FIELDS.has(key))) throw failure("team_history_native_identity_mismatch");
    if (!status || status.type !== "idle" || Object.keys(status).some(key => key !== "type")
      || !Array.isArray(thread.turns) || thread.turns.some(value => {
        const turn = object(value); return !turn || typeof turn.id !== "string" || !turn.id
          || typeof turn.status !== "string" || !["completed", "interrupted", "failed"].includes(turn.status);
      })) throw failure("team_history_native_not_idle");
    assertPhysical(thread.cwd);
    const resolved = await resolveRollout(id);
    assertTransaction(id);
    if (typeof resolved !== "string" || !isAbsolute(resolved) || typeof thread.path !== "string" || !isAbsolute(thread.path)) throw failure("team_history_native_path_invalid");
    const path = realpathSync.native(resolved), reportedPath = realpathSync.native(thread.path), suffix = relative(nativeHome, path);
    if (!suffix || isAbsolute(suffix) || suffix === ".." || suffix.startsWith(".." + sep) || !samePath(path, reportedPath)) throw failure("team_history_native_path_invalid");
    const before = statSync(path, { bigint: true });
    if (!before.isFile()) throw failure("team_history_native_path_invalid");
    assertPhysical(rolloutMeta(path).cwd);
    const historyRaw = readTeamNativeRolloutHistory(path, id);
    const after = statSync(path, { bigint: true });
    if (before.dev !== after.dev || before.ino !== after.ino || before.size !== after.size
      || before.mtimeNs !== after.mtimeNs || before.ctimeNs !== after.ctimeNs) throw failure("team_history_write_in_progress");
    assertTransaction(id);
    return { accountScope: registration.accountScope, workspaceId: registration.workspaceId, workspaceEpoch: registration.workspaceEpoch,
      sessionId, threadId: id, fingerprintId: WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId, status: "idle", historyRaw };
  };
  assertOwner();
  return {
    assertOwner,
    withExclusiveThread: async <T>(id: string, action: () => Promise<T>): Promise<T> => {
      if (id !== threadId) throw failure("team_history_native_identity_mismatch");
      assertOwner();
      return fence.withExclusiveThread(id, async () => {
        assertOwner();
        const token = { active: true };
        try { return await transactions.run(token, async () => { const result = await action(); assertOwner(); return result; }); }
        finally { token.active = false; }
      });
    },
    readTarget,
    injectItems: async (id, items) => {
      assertTransaction(id);
      if (!Array.isArray(items) || !items.length || items.some(item => !object(item))) throw failure("team_history_invalid");
      // Check live identity/idle again even when a host calls the port directly.
      await readTarget(id);
      assertTransaction(id);
      // 7940 calls the third argument after its await ensureReady(), immediately
      // before synchronous sendInternalRequest. Guard that reconnect interval.
      const result = await request.call(raw, WINDOWS_TEAM_SCHEMA_FINGERPRINT.historyImportMethod,
        { threadId: id, items: structuredClone(items) }, () => assertTransaction(id));
      assertTransaction(id);
      return result;
    },
  };
}

function rolloutMeta(path: string): Record<string, unknown> {
  const fd = openSync(path, "r");
  try {
    const buffer = Buffer.alloc(64 * 1024), length = readSync(fd, buffer, 0, buffer.length, 0), end = buffer.subarray(0, length).indexOf(10);
    if (end < 0) throw failure("team_history_native_metadata_invalid");
    const row = object(parseTeamJSON(new TextDecoder("utf8", { fatal: true }).decode(buffer.subarray(0, end))));
    const payload = object(row?.payload);
    if (row?.type !== "session_meta" || !payload) throw failure("team_history_native_metadata_invalid");
    return payload;
  } finally { closeSync(fd); }
}
function object(value: unknown): Record<string, unknown> | undefined { return value !== null && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : undefined; }
function samePath(a: string, b: string): boolean { return process.platform === "win32" ? a.toLowerCase() === b.toLowerCase() : a === b; }
function failure(code: string): TeamContextError { return new TeamContextError(code, code, 409); }
const THREAD_FIELDS = new Set(["id", "environments", "extra", "sessionId", "forkedFromId", "parentThreadId", "preview", "ephemeral", "section", "sectionEnteredAt", "projectId", "historyMode", "modelProvider", "model", "reasoningEffort", "createdAt", "updatedAt", "recencyAt", "status", "path", "cwd", "cliVersion", "originator", "source", "canAcceptDirectInput", "threadSource", "agentNickname", "agentRole", "gitInfo", "name", "daybreakEnabled", "turns"]);
