import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { createHash, randomUUID } from "node:crypto";
import { readFileSync, writeFileSync, mkdirSync, statSync } from "node:fs";
import { isAbsolute, relative, join, toNamespacedPath } from "node:path";
import { teamCLIForDigest, buildTeamTurnStart } from "./codex-team-agent-adapter";
import { teamOwnedNativeCatalog, OWNED_NATIVE_HISTORY_SCHEDULING_LIMIT } from "./team-owned-native-catalog";
import { TeamOwnedProvider, verifyTeamRoleBundle, type TeamOwnedProviderPorts } from "./team-owned-provider";
import { canonicalJSON, parseTeamJSON, teamBytesDigest, TeamContextError, TEAM_HISTORY_BYTE_BUDGET } from "./team-context-protocol";
import { TeamOwnedToolDispatcher, type OwnedTeamToolCall } from "./team-owned-tool-dispatcher";
import { TeamOwnedProcessLifecycle, type TeamOwnedProcessExit } from "./team-owned-process-lifecycle";
import { readTeamRetainedReportInput, type TeamRetainedReportInput } from "./team-report-preparation-input";

export interface OwnedTeamAppServerOptions {
  executable: string; accountHome: string; cwd: string;
  provider: TeamOwnedProviderPorts;
  assertOwnerScope(): void;
  historyJournal: {
    registerOwnedThread(threadId: string, rolloutPath: string, historyRaw: string): void;
    ownedThread(threadId: string): { path: string; historyRaw: string } | undefined;
    appendOwnedHistory(threadId: string, rawItem: string): void;
    appendOwnedTurnHistory(threadId: string, turnId: string, rawItems: readonly string[]): void;
  };
  toolDispatcher: TeamOwnedToolDispatcher;
  onNotification?(method: string, params: Record<string, unknown>, raw: string): void;
  onFailure?(code:string, diagnostic?:TeamOwnedToolRejection):void;
  onRPCRejection?(fact: TeamOwnedRPCRejection): void;
}
const RPC_DIAGNOSTIC_METHODS = new Set(["initialize", "config/read", "thread/start", "thread/resume", "thread/read", "thread/rollback", "thread/revert", "turn/start", "turn/interrupt", "unknown"]);
export interface TeamOwnedRPCRejection { method: string; code: number | null; reason: "method_unavailable" | "request_rejected"; observedAtMs: number }
export function validTeamOwnedRPCRejection(fact: TeamOwnedRPCRejection): boolean {
  return Object.keys(fact).sort().join(",") === "code,method,observedAtMs,reason" && RPC_DIAGNOSTIC_METHODS.has(fact.method)
    && (fact.code === null || Number.isSafeInteger(fact.code)) && ["method_unavailable", "request_rejected"].includes(fact.reason)
    && Number.isSafeInteger(fact.observedAtMs) && fact.observedAtMs > 0;
}
const DISABLED = ["shell_tool", "unified_exec", "multi_agent", "multi_agent_v2", "code_mode", "code_mode_host", "apps", "plugins", "browser_use", "computer_use", "in_app_browser", "image_generation", "view_image", "skill_search", "goals", "sleep_tool", "request_permissions_tool", "hooks"];
const TOOL_QUEUE_MAX_CALLS = 32, TOOL_QUEUE_MAX_BYTES = 1024 * 1024, TOOL_TURN_MAX_IDENTITIES = 4096;
// The owned history journal is authoritative. The native process must not
// start its own summary turn or replace this task's history. These are local
// scheduling limits, not the upstream model's advertised context capacity.
type QueuedToolCall = { id: unknown; call: OwnedTeamToolCall; bytes: number; resolve(): void };
export interface TeamOwnedToolRejection { phase:"enqueue"|"dispatch"|"post_dispatch"|"reply"; reason:string }
const TOOL_REJECTION_REASONS=new Set(["team_task_file_invalid","team_task_file_policy_digest_mismatch","team_tool_permission_denied",
  "team_operation_admission_denied","team_operation_result_pending","team_operation_reconcile_required","team_app_server_closed",
  "team_tool_identity_invalid","team_tool_queue_budget_exceeded","team_tool_duplicate_requires_reconciliation","team_tool_turn_budget_exceeded",
  "team_completed_response_activation_required","team_not_forwarded_activation_required","team_role_grant_expired","team_role_cleanup_started"]);
function toolRejection(error:unknown,phase:TeamOwnedToolRejection["phase"]):TeamOwnedToolRejection{
  try{if(error instanceof Error)for(const key of ["code","message"]){const reason=Object.getOwnPropertyDescriptor(error,key)?.value;
    if(typeof reason==="string"&&TOOL_REJECTION_REASONS.has(reason))return{phase,reason};}}catch{/* Never inspect arbitrary error content. */}
  return{phase,reason:"team_tool_dispatch_rejected"};
}

// A native image operation can reject an argument before it writes anything.
// That is a model-correctable tool result: return it to the provider so it can
// issue a corrected call in the same turn. Authority, transport and unknown
// failures still stop the turn through the existing exception path.
function isRecoverableToolResult(result: { success?: unknown; contentItems?: unknown }): boolean {
  if (result.success === true || !Array.isArray(result.contentItems)) return false;
  const contentItems=result.contentItems;
  return contentItems.some(item => {
    if (!item || typeof item !== "object" || (item as Record<string, unknown>).type !== "inputText") return false;
    const text = (item as Record<string, unknown>).text;
    if (typeof text !== "string") return false;
    try {
      const failure = JSON.parse(text) as Record<string, unknown>;
      if(failure.schema==="team-task-file-argument-rejection/v1")return result.success===false&&contentItems.length===1
        &&Object.keys(failure).sort().join(",")==="admitted,error_code,executed,expected_policy_digest,instruction,may_have_written,schema,state"
        && failure.state==="failed"&&failure.admitted===false&&failure.executed===false&&failure.may_have_written===false
        &&failure.error_code==="team_task_file_policy_digest_mismatch"&&typeof failure.expected_policy_digest==="string"&&/^[a-f0-9]{64}$/.test(failure.expected_policy_digest)
        &&failure.instruction==="Use the frozen task_file_policy input digest, not its input key suffix. Submit a new corrected tool call; the rejected call was not executed.";
      return failure.state === "failed" && failure.may_have_written === false
        && typeof failure.error_code === "string" && /^team_image_[a-z_]+$/.test(failure.error_code);
    } catch { return false; }
  });
}

/** Owns only its dedicated process. It never adopts the desktop UI connection. */
export class OwnedTeamAppServer {
  readonly runtimeInstanceId = randomUUID();
  private child?: ChildProcessWithoutNullStreams;
  private cliProfile?: NonNullable<ReturnType<typeof teamCLIForDigest>>;
  private lifecycle?: TeamOwnedProcessLifecycle;
  private closed = false;
  private stopping = false;
  private stopResult?: Promise<TeamOwnedProcessExit | undefined>;
  private stopCallbacks?: Promise<PromiseSettledResult<void>[]>;
  private joinResult?: Promise<TeamOwnedProcessExit | undefined>;
  private provider: TeamOwnedProvider;
  private nextID = 0;
  private pending = new Map<number, { method: string; resolve(value: Record<string, unknown>): void; reject(error: Error): void; timer: ReturnType<typeof setTimeout> }>();
  private threads = new Map<string, { turnId?: string; importing?: boolean; toolsStopped?: boolean; toolCallIds?: Set<string> }>();
  private toolQueue: QueuedToolCall[] = [];
  private toolQueueRunning = false;
  private toolDrains = new Set<Promise<void>>();
  private toolQueueCalls = 0;
  private toolQueueBytes = 0;
  private get runtimeCwd(): string { return join(this.options.accountHome, "runtime"); }
  constructor(private readonly options: OwnedTeamAppServerOptions) { this.provider = new TeamOwnedProvider(options.provider, () => this.assertModelRequestReady()); }
  async start(): Promise<void> {
    if (this.child || this.closed) throw new Error("team_app_server_already_started");
    if (this.options.provider.grant.execution_lifetime) this.options.provider.assertAuthority();
    this.options.assertOwnerScope();
    for (const path of [this.options.executable, this.options.accountHome, this.options.cwd]) if (!isAbsolute(path)) throw new Error("team_owned_path_invalid");
    const executableBytes = readFileSync(this.options.executable);
    const sha = createHash("sha256").update(executableBytes).digest("hex");
    const cliProfile = teamCLIForDigest(sha);
    if (!cliProfile) throw new TeamContextError("team_runtime_unverified", "owned team runtime fingerprint differs", 409);
    this.cliProfile = cliProfile;
    mkdirSync(this.options.accountHome, { recursive: true });
    mkdirSync(this.runtimeCwd, { recursive: true });
    // The catalog is only a scheduling hint for native compaction. It must
    // never become a prerequisite for bringing up the provider or connecting
    // the desktop client. Older/variant official executables may not expose a
    // recoverable catalog, and a read/write failure must retain the ordinary
    // team bridge path instead of failing startup before provider.listen().
    let nativeCatalogConfig: string[] = [];
    try {
      const nativeCatalog = join(this.options.accountHome, "owned-native-model-catalog.json");
      writeFileSync(nativeCatalog, teamOwnedNativeCatalog(executableBytes), { mode: 0o600 });
      nativeCatalogConfig = [
        `model_catalog_json=${JSON.stringify(nativeCatalog)}`,
        `model_context_window=${OWNED_NATIVE_HISTORY_SCHEDULING_LIMIT}`,
        `model_auto_compact_token_limit=${OWNED_NATIVE_HISTORY_SCHEDULING_LIMIT}`,
      ];
    } catch {
      // Optional optimization only; keep the bridge startup path available.
    }
    const baseURL = await this.provider.listen();
    if (this.closed) { this.provider.close(); throw new Error("team_app_server_closed"); }
    if (this.options.provider.grant.execution_lifetime) this.options.provider.assertAuthority();
    const config = ['windows.sandbox="unelevated"', 'web_search="disabled"',
      ...nativeCatalogConfig,
      'model_provider="team_bridge"', 'model_providers.team_bridge.name="Team Owned Bridge"',
      `model_providers.team_bridge.base_url=${JSON.stringify(baseURL)}`, 'model_providers.team_bridge.wire_api="responses"',
      'model_providers.team_bridge.requires_openai_auth=false', 'model_providers.team_bridge.env_key="CODEXPP_TEAM_LOCAL_TOKEN"',
      'model_providers.team_bridge.request_max_retries=0', 'model_providers.team_bridge.stream_max_retries=0'];
    // The isolated home and explicit feature config prevent user MCP/plugins
    // being attached. The provider boundary remains authoritative for tools.
    const child = this.child = spawn(this.options.executable, ["app-server", ...cliProfile.stdioArgs, "--strict-config",
      ...DISABLED.flatMap(feature => ["--disable", feature]), ...config.flatMap(value => ["-c", value])], {
      // Account/run/task/generation isolation can exceed Windows MAX_PATH.
      // Preserve the physical home and all journal paths; only the native
      // process boundary needs the extended-length spelling of the same cwd.
      cwd: process.platform === "win32" ? toNamespacedPath(this.runtimeCwd) : this.runtimeCwd,
      windowsHide: true, shell: false, stdio: "pipe",
      env: { ...teamOwnedEnvironment(process.env), CODEX_HOME: this.options.accountHome, CODEXPP_TEAM_LOCAL_TOKEN: this.provider.token },
    });
    this.lifecycle = new TeamOwnedProcessLifecycle(child, this.runtimeInstanceId);
    let buffered = "";
    child.stdout.setEncoding("utf8"); child.stdout.on("data", (chunk: string) => {
      buffered += chunk;
      if (Buffer.byteLength(buffered) > 8 * 1024 * 1024) { this.close(); return; }
      for (;;) { const newline = buffered.indexOf("\n"); if (newline < 0) break; const line = buffered.slice(0, newline); buffered = buffered.slice(newline + 1); void this.receive(line).catch(() => this.close()); }
    });
    child.stderr.resume(); // Never log model/grant material from process diagnostics.
    child.once("error", () => this.close()); child.once("exit", () => this.close());
    try {
      const initialized = await this.call("initialize", { clientInfo: { name: "aiopentool-team", version: "1" }, capabilities: { experimentalApi: true } });
      if (!String(initialized.userAgent).includes(cliProfile.cliVersion)) throw new Error("team_runtime_version_mismatch");
      this.send({ method: "initialized" });
      await this.assertIsolatedConfiguration();
    } catch (error) { this.close(); throw error; }
  }
  async createRoleThread(bundle: Record<string, unknown>, historyRaw: string): Promise<string> {
    if (this.options.provider.grant.execution_lifetime) this.options.provider.assertAuthority();
    verifyTeamRoleBundle(bundle, this.options.provider.grant);
    const history = parseRawTeamHistory(historyRaw);
    await this.assertIsolatedConfiguration();
    if (this.options.provider.grant.execution_lifetime) this.options.provider.assertAuthority();
    const created = await this.call("thread/start", { cwd: this.runtimeCwd, model: this.options.provider.grant.model,
      approvalPolicy: "never", sandbox: "read-only", environments: [], historyMode: "legacy", experimentalRawEvents: true,
      dynamicTools: this.options.provider.tools.map(({ logicalName: _logical, ...tool }) => tool), developerInstructions: JSON.stringify(bundle) });
    if (this.options.provider.grant.execution_lifetime) this.options.provider.assertAuthority();
    const thread = created.thread as Record<string, unknown>, id = String(thread?.id ?? "");
    if (!/^[a-f0-9-]{36}$/.test(id)) throw new Error("team_thread_identity_invalid");
    const path = typeof thread.path === "string" ? thread.path : undefined;
    if (path) { const suffix = relative(this.options.accountHome, path); if (isAbsolute(suffix) || suffix.startsWith("..")) throw new Error("team_thread_home_mismatch"); }
    if (!path) throw new Error("team_durable_thread_path_missing");
    this.options.historyJournal.registerOwnedThread(id, path, historyRaw);
    const state = { importing: true }; this.threads.set(id, state);
    try { if (history.items.length) await this.call("thread/inject_items", { threadId: id, items: history.items }); }
    finally { state.importing = false; }
    return id;
  }
  async startTurn(threadId: string, text: string): Promise<string> {
    return this.startTurnInput(threadId, [{ type: "text", text }]);
  }
  /** Verified empty-input continuation: never invent another user/tool item. */
  async startBudgetResumeTurn(threadId: string): Promise<string> { return this.startTurnInput(threadId, []); }
  verifiedFingerprintId(): string { if (!this.cliProfile) throw Error("team_runtime_unverified"); return this.cliProfile.fingerprintId; }
  currentTurnId(threadId: string): string | undefined { return this.requireThread(threadId).turnId; }
  private async startTurnInput(threadId: string, input: Array<{ type: "text"; text: string }>): Promise<string> {
    if (this.options.provider.grant.execution_lifetime) this.options.provider.assertAuthority();
    const thread = this.requireThread(threadId); if (thread.turnId || this.toolQueueCalls) throw new Error("team_turn_already_active");
    thread.toolsStopped = false;
    thread.toolCallIds = new Set();
    const grant = this.options.provider.grant;
    if (!this.cliProfile) throw new Error("team_runtime_unverified");
    const response = await this.call("turn/start", { ...buildTeamTurnStart(this.cliProfile.fingerprintId, {
      threadId, model: grant.model, effort: grant.reasoning_effort, cwd: this.runtimeCwd,
      input, approvalPolicy: "never", sandboxPolicy: { type: "readOnly" },
    }), environments: [] });
    if (this.options.provider.grant.execution_lifetime) this.options.provider.assertAuthority();
    const turn = response.turn as Record<string, unknown>;
    if (typeof turn?.id !== "string") throw new Error("team_turn_identity_invalid");
    thread.turnId = turn.id; return turn.id;
  }
  async interrupt(threadId: string): Promise<void> { const state = this.requireThread(threadId); state.toolsStopped = true;
    if (state.turnId) await this.call("turn/interrupt", { threadId, turnId: state.turnId }); }
  async resume(threadId: string): Promise<void> {
    this.options.assertOwnerScope();
    await this.assertIsolatedConfiguration();
    if (!this.options.historyJournal.ownedThread(threadId)) throw new Error("team_thread_not_owned");
    this.refreshHistory(threadId);
    this.threads.set(threadId, {}); await this.call("thread/resume", { threadId, model: this.options.provider.grant.model,
      cwd: this.runtimeCwd, approvalPolicy: "never", sandbox: "read-only", environments: [] });
  }
  /** Reconcile only an unsent, stopped report-preparation turn. Admission and
   * zero-send proof are required from the attempt journal and current server
   * grant before this method is called. Native rollback is append-only; the
   * provider's committed raw history is never shortened or rewritten. */
  async reconcileUnsentReportPreparation(threadId: string, committedTurnId: string, prompt: string): Promise<{ committedTurnId: string; discardedTurnId: string | null; retainedTurnId?: string; retainedInput?: TeamRetainedReportInput; beforeSha256: string; afterSha256: string }> {
    this.options.assertOwnerScope(); this.options.provider.assertAuthority();
    if (this.requireThread(threadId).turnId || this.toolQueueCalls) throw Error("team_report_preparation_active");
    const read = async () => (await this.call("thread/read", { threadId, includeTurns: true })).thread as Record<string, any>;
    const before = await read(), turns = before?.turns;
    if (before?.id !== threadId || !Array.isArray(turns)) throw Error("team_report_preparation_changed");
    const at = turns.findIndex(turn => turn.id === committedTurnId);
    if (at < 0 || at < turns.length - 2 || turns[at].status !== "completed") throw Error("team_report_preparation_changed");
    const beforeSha256 = teamBytesDigest(canonicalJSON(turns));
    if (at === turns.length - 1) return { committedTurnId, discardedTurnId: null, beforeSha256, afterSha256: beforeSha256 };
    const failed = turns[at + 1];
    if (failed.status !== "failed" || typeof failed.id !== "string" || !failed.id || failed.id === committedTurnId
      || !Array.isArray(failed.items) || failed.items.length !== 1 || failed.items[0].type !== "userMessage"
      || canonicalJSON(failed.items[0].content) !== canonicalJSON([{ type: "text", text: prompt, text_elements: [] }]))
      throw Error("team_report_preparation_changed");
    this.options.provider.assertAuthority();
    // 0.162 removed rollback; revert applies only to paginated threads. Keep
    // this verified unsent legacy turn and resume with empty input instead of
    // appending a duplicate correction or rewriting the persisted history.
    if (this.cliProfile?.fingerprintId === "chatgpt-26.1007.9446")
      return { committedTurnId, discardedTurnId: null, retainedTurnId: failed.id,
        retainedInput: readTeamRetainedReportInput(this.readRollout(threadId), threadId, failed.id, prompt), beforeSha256, afterSha256: beforeSha256 };
    if (this.cliProfile?.fingerprintId !== "chatgpt-26.911.7940") throw Error("team_report_preparation_runtime_unverified");
    await this.call("thread/rollback", { threadId, numTurns: 1 });
    const after = await read();
    if (after?.id !== threadId || canonicalJSON(after.turns) !== canonicalJSON(turns.slice(0, -1))) throw Error("team_report_preparation_rollback_unverified");
    return { committedTurnId, discardedTurnId: failed.id, beforeSha256, afterSha256: teamBytesDigest(canonicalJSON(after.turns)) };
  }
  private async assertIsolatedConfiguration(): Promise<void> {
    const result = await this.call("config/read", { cwd: this.runtimeCwd, includeLayers: false });
    const config = result.config as Record<string, unknown> | undefined;
    if (!config || (config.mcp_servers && (typeof config.mcp_servers !== "object" || Object.keys(config.mcp_servers).length > 0))) throw new Error("team_owned_mcp_configuration_denied");
    const features = config.features as Record<string, unknown> | undefined;
    if (["hooks", "plugins", "apps", "multi_agent", "code_mode"].some(key => features?.[key] !== false)) throw new Error("team_owned_hooks_configuration_denied");
  }
  async executeSandboxCommand(command: readonly string[], writableRoots: readonly string[], timeoutMs: number, signal?: AbortSignal): Promise<Record<string, unknown>> {
    this.options.assertOwnerScope(); this.options.provider.assertAuthority();
    if (!command.length || command.some(value => typeof value !== "string" || value.includes("\0")) || writableRoots.some(value => !isAbsolute(value)) || timeoutMs < 1 || timeoutMs > 120_000) throw new Error("team_command_invalid");
    const processId = "team-command-" + (++this.nextID);
    if (signal?.aborted) throw signal.reason;
    // This fingerprint's WindowsRestrictedToken backend explicitly rejects
    // command/exec/terminate. Closing our private runtime closes its native job
    // handles and stops descendants. No exit status is invented: the pending
    // operation rejects and remains unknown until facts are reconciled.
    const abort = () => this.close();
    signal?.addEventListener("abort", abort, { once: true });
    try { return await this.call("command/exec", { command, processId, cwd: this.runtimeCwd, timeoutMs, outputBytesCap: 1024 * 1024,
      sandboxPolicy: writableRoots.length ? { type: "workspaceWrite", writableRoots, networkAccess: false, excludeSlashTmp: true, excludeTmpdirEnvVar: true } : { type: "readOnly", networkAccess: false },
      env: { CODEXPP_TEAM_LOCAL_TOKEN: null }, streamStdin: false }, timeoutMs + 5000); }
    finally { signal?.removeEventListener("abort", abort); }
  }
  exportHistory(threadId: string): string {
    this.requireThread(threadId);
    this.refreshHistory(threadId);
    const raw = this.options.historyJournal.ownedThread(threadId)?.historyRaw;
    if (raw === undefined) throw new Error("team_thread_history_missing");
    parseRawTeamHistory(raw); return raw;
  }
  stop(): Promise<TeamOwnedProcessExit | undefined> {
    if (this.stopResult) return this.stopResult;
    this.stopping = true;
    for (const thread of this.threads.values()) thread.toolsStopped = true;
    for (const queued of this.toolQueue.splice(0)) { this.releaseToolCall(queued); queued.resolve(); }
    this.provider.close();
    this.stopCallbacks = Promise.allSettled([this.provider.join(), ...this.toolDrains]);
    // Freeze admission synchronously, then join the original callbacks as well
    // as the child. The executor owns the single absolute cleanup deadline.
    return this.stopResult = (async () => {
      try {
        const [child, callbacks] = await Promise.allSettled([Promise.resolve().then(() => this.lifecycle?.stop()),
          this.stopCallbacks!] as const);
        if (child.status === "rejected") throw child.reason;
        if (callbacks.status === "rejected") throw callbacks.reason;
        for (const callback of callbacks.value) if (callback.status === "rejected") throw callback.reason;
        return child.value;
      } finally { this.close(); }
    })();
  }
  /** Separate physical resource observation from the bounded stop verdict.
   * Both paths retain the same callbacks and the same original child handle. */
  joinStopped(): Promise<TeamOwnedProcessExit | undefined> {
    if (!this.stopping || !this.stopCallbacks) return Promise.reject(new Error("team_app_server_stop_not_started"));
    return this.joinResult ??= (async () => {
      const [child, callbacks] = await Promise.allSettled([this.lifecycle?.join(), this.stopCallbacks!] as const);
      if (child.status === "rejected") throw child.reason;
      if (callbacks.status === "rejected") throw callbacks.reason;
      for (const callback of callbacks.value) if (callback.status === "rejected") throw callback.reason;
      return child.value;
    })();
  }
  observedExit(): TeamOwnedProcessExit | undefined { return this.lifecycle?.observedExit(); }
  private readRollout(threadId: string): string {
    this.options.assertOwnerScope();
    const record = this.options.historyJournal.ownedThread(threadId); if (!record) throw new Error("team_thread_not_owned");
    const suffix = relative(this.options.accountHome, record.path);
    if (isAbsolute(suffix) || suffix.startsWith("..") || statSync(record.path).size > 64 * 1024 * 1024) throw new Error("team_rollout_unavailable");
    const raw = new TextDecoder("utf8", { fatal: true }).decode(readFileSync(record.path));
    const lines = raw.split("\n");
    if (lines.at(-1)?.trim()) throw new Error("team_rollout_write_in_progress");
    return raw;
  }
  private refreshHistory(threadId: string): void {
    const lines = this.readRollout(threadId).split("\n");
    let turnId: string | undefined; let items: string[] = [];
    const save = () => { if (turnId) this.options.historyJournal.appendOwnedTurnHistory(threadId, turnId, items); };
    for (const line of lines) {
      if (!line.trim()) continue;
      let payloadRaw = "";
      const entry = parseTeamJSON(line, (path, value) => { if (path.length === 1 && path[0] === "payload") payloadRaw = value; }) as Record<string, unknown>;
      const payload = entry.payload as Record<string, unknown>;
      if (entry.type === "session_meta" && payload.id !== threadId && payload.session_id !== threadId) throw new Error("team_rollout_thread_mismatch");
      if (entry.type === "event_msg" && payload.type === "task_started") { save(); turnId = String(payload.turn_id); items = []; }
      else if (entry.type === "response_item" && turnId) items.push(payloadRaw);
    }
    save();
  }
  close(): void {
    if (this.closed) return;
    this.closed = true;
    for (const thread of this.threads.values()) thread.toolsStopped = true;
    for (const queued of this.toolQueue.splice(0)) { this.releaseToolCall(queued); queued.resolve(); }
    this.provider.close(); this.lifecycle?.terminate();
    for (const entry of this.pending.values()) { clearTimeout(entry.timer); entry.reject(new Error("team_app_server_closed")); } this.pending.clear();
    if(this.child)this.options.onFailure?.("team_app_server_closed");
  }
  private requireThread(id: string) { this.options.assertOwnerScope(); const thread = this.threads.get(id); if (!thread) throw new Error("team_thread_not_owned"); return thread; }
  private call(method: string, params: Record<string, unknown>, timeoutMs = 15_000): Promise<Record<string, unknown>> {
    this.options.assertOwnerScope(); const id = ++this.nextID;
    return new Promise((resolve, reject) => { const timer = setTimeout(() => { this.pending.delete(id); reject(new Error("team_app_server_timeout")); }, timeoutMs);
      this.pending.set(id, { method, resolve, reject, timer }); try { this.send({ id, method, params }); } catch (error) { clearTimeout(timer); this.pending.delete(id); reject(error); } });
  }
  private send(value: unknown): void { if (this.closed || !this.child || this.child.killed) throw new Error("team_app_server_unavailable"); this.child.stdin.write(JSON.stringify(value) + "\n"); }
  private assertModelRequestReady(): void {
    if (this.closed || this.stopping || this.toolQueueCalls || [...this.threads.values()].some(thread => thread.toolsStopped)) throw new Error("team_tool_queue_not_ready");
    this.options.assertOwnerScope(); this.options.provider.assertAuthority();
  }
  private assertToolCall(call: OwnedTeamToolCall): void {
    if (this.closed || this.stopping) throw new Error("team_app_server_closed");
    const thread = this.requireThread(call.threadId);
    if (thread.toolsStopped || thread.importing || thread.turnId !== call.turnId || !call.callId
      || !this.options.provider.tools.some(tool => tool.name === call.tool)) throw new Error("team_tool_identity_invalid");
    this.options.provider.assertAuthority();
  }
  private stopToolTurn(call: OwnedTeamToolCall): void {
    const thread = this.threads.get(call.threadId);
    if (thread?.turnId === call.turnId) thread.toolsStopped = true;
  }
  private denyToolCall(id: unknown): void {
    if (!this.closed) this.send({ id, result: { success: false, contentItems: [{ type: "inputText", text: "Team tool authority denied or result requires reconciliation" }] } });
  }
  private releaseToolCall(queued: QueuedToolCall): void { this.toolQueueCalls--; this.toolQueueBytes -= queued.bytes; }
  private enqueueToolCall(id: unknown, params: Record<string, unknown>): Promise<void> {
    let call: OwnedTeamToolCall | undefined;
    try {
      if ([params.threadId, params.turnId, params.callId, params.tool].some(value => typeof value !== "string" || !value)) throw new Error("team_tool_identity_invalid");
      // Own the original parsed argument bytes before any admission await.
      call = { threadId: params.threadId as string, turnId: params.turnId as string, callId: params.callId as string,
        tool: params.tool as string, args: params.arguments };
      if (params.namespace != null) throw new Error("team_tool_identity_invalid");
      const raw = JSON.stringify(call), bytes = Buffer.byteLength(raw);
      call = parseTeamJSON(raw) as unknown as OwnedTeamToolCall;
      this.assertToolCall(call);
      if (this.toolQueueCalls >= TOOL_QUEUE_MAX_CALLS || bytes > TOOL_QUEUE_MAX_BYTES - this.toolQueueBytes) throw new Error("team_tool_queue_budget_exceeded");
      // The durable dispatcher owns reconciliation; a repeated native call ID
      // is never a second execution permit, including changed arguments.
      const thread = this.threads.get(call.threadId)!, seen = thread.toolCallIds ??= new Set<string>();
      const identity = teamBytesDigest(JSON.stringify([call.turnId, call.callId]));
      if (seen.has(identity)) throw new Error("team_tool_duplicate_requires_reconciliation");
      if (seen.size >= TOOL_TURN_MAX_IDENTITIES) throw new Error("team_tool_turn_budget_exceeded");
      seen.add(identity);
      const frozenCall = call;
      return new Promise(resolve => {
        this.toolQueueCalls++; this.toolQueueBytes += bytes;
        this.toolQueue.push({ id, call: frozenCall, bytes, resolve });
        const drain = this.drainToolCalls(); this.toolDrains.add(drain);
        void drain.finally(() => this.toolDrains.delete(drain)).catch(() => this.close());
      });
    } catch(error) {
      if (call) this.stopToolTurn(call);
      else for (const thread of this.threads.values()) thread.toolsStopped = true;
      this.denyToolCall(id);
      this.options.onFailure?.("team_tool_queue_stopped",toolRejection(error,"enqueue"));
      return Promise.resolve();
    }
  }
  private async drainToolCalls(): Promise<void> {
    if (this.toolQueueRunning) return;
    this.toolQueueRunning = true;
    try {
      for (let queued; (queued = this.toolQueue.shift());) {
        let phase:TeamOwnedToolRejection["phase"]="dispatch";
        try {
          this.assertToolCall(queued.call);
          const result = await this.options.toolDispatcher.execute(queued.call);
          phase="post_dispatch";
          this.assertToolCall(queued.call);
          phase="reply";
          // A feature's acknowledged failed check is consumable data. Unknown
          // execution/receipt/authority failures still take the stop path.
          // Do not inspect a feature's private facts or receipt schema here.
          const { completion, ...nativeReply } = result;
          this.send({ id: queued.id, result: nativeReply });
          const completedFailure = result.success === false && completion?.state === "completed" && completion.outcome === "fail";
          if (result.success !== true && !completedFailure && !isRecoverableToolResult(result)) { this.stopToolTurn(queued.call); this.options.onFailure?.("team_tool_queue_stopped"); }
        } catch(error) {
          this.stopToolTurn(queued.call);
          try { this.denyToolCall(queued.id); } catch { this.close(); }
          if (!this.closed) this.options.onFailure?.("team_tool_queue_stopped",toolRejection(error,phase));
        } finally { this.releaseToolCall(queued); queued.resolve(); }
      }
    } finally { this.toolQueueRunning = false; }
  }
  private async receive(raw: string): Promise<void> {
    if (this.closed || this.stopping) return;
    const message = parseTeamJSON(raw) as Record<string, unknown>;
    if (typeof message.method !== "string") { const pending = this.pending.get(message.id as number); if (!pending) return;
      this.pending.delete(message.id as number); clearTimeout(pending.timer);
      if (message.error) {
        const error = message.error as Record<string, unknown>, method = RPC_DIAGNOSTIC_METHODS.has(pending.method) ? pending.method : "unknown";
        const fact: TeamOwnedRPCRejection = { method, code: Number.isSafeInteger(error.code) ? Number(error.code) : null,
          reason: error.code === -32601 || typeof error.message === "string" && error.message.startsWith(`Invalid request: unknown variant \`${pending.method}\`, expected `)
            ? "method_unavailable" : "request_rejected", observedAtMs: Date.now() };
        try { this.options.onRPCRejection?.(fact); } catch { /* Keep the original failure; no raw error text escapes. */ }
        pending.reject(Object.assign(new Error("team_app_server_rpc_failed"), { rpcRejection: fact }));
      } else pending.resolve(message.result as Record<string, unknown>); return; }
    const params = message.params as Record<string, unknown> ?? {};
    if (message.id !== undefined) {
      if (message.method !== "item/tool/call") { this.send({ id: message.id, error: { code: -32601, message: "Owned team request denied" } }); return; }
      return this.enqueueToolCall(message.id, params);
    }
    const thread = typeof params.threadId === "string" ? this.threads.get(params.threadId) : undefined;
    // Raw notifications are still forwarded to the UI, but the persistent
    // source is this owned thread's rollout: resume does not emit raw events.
    if (message.method === "turn/started" && thread) {
      const id = String((params.turn as Record<string, unknown>)?.id ?? "");
      if (thread.turnId !== id) { thread.toolsStopped = false; thread.toolCallIds = new Set(); }
      thread.turnId = id;
    }
    if (message.method === "turn/completed" && thread) {
      const terminal = params.turn as Record<string, unknown> | undefined;
      if(!thread.turnId || terminal?.id !== thread.turnId) throw new Error("team_native_terminal_identity_changed");
      if (this.toolQueueCalls || thread.toolsStopped) { thread.toolsStopped = true; throw new Error("team_tool_terminal_before_results"); }
      this.refreshHistory(String(params.threadId)); thread.turnId = undefined;
      if (Buffer.byteLength(this.options.historyJournal.ownedThread(String(params.threadId))?.historyRaw ?? "") > TEAM_HISTORY_BYTE_BUDGET) this.close();
    }
    this.options.onNotification?.(message.method, params, raw);
  }
}

export function parseRawTeamHistory(raw: string): { items: unknown[]; rawItems: string[] } {
  if (Buffer.byteLength(raw) > TEAM_HISTORY_BYTE_BUDGET) throw new TeamContextError("team_history_too_large", "complete team history exceeds negotiated budget", 413);
  const rawItems: string[] = [];
  const items = parseTeamJSON(raw, (path, value) => { if (path.length === 1) rawItems.push(value); });
  if (!Array.isArray(items)) throw new Error("team_history_array_required");
  return { items, rawItems };
}

export function teamOwnedEnvironment(source: NodeJS.ProcessEnv): NodeJS.ProcessEnv {
  const names = new Set(["systemroot", "windir", "path", "pathext", "comspec", "temp", "tmp", "localappdata", "appdata", "userprofile", "homedrive", "homepath", "programdata", "programfiles", "programfiles(x86)", "os", "number_of_processors", "processor_architecture"]);
  // The owned provider is loopback-only; do not route it through a system proxy.
  return { ...Object.fromEntries(Object.entries(source).filter(([key, value]) => names.has(key.toLowerCase()) && typeof value === "string")),
    NO_PROXY: "127.0.0.1,localhost,::1" };
}
