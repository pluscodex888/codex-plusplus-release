import { AsyncLocalStorage } from "node:async_hooks";

export interface TeamNativeConnectionFenceContract {
  fingerprintId: "chatgpt-26.911.7940" | "chatgpt-26.1007.9446";
  contract: "team-native-mutation-fence/v1";
}

type NativeMethod = (this: unknown, ...args: any[]) => any;
interface NativeConnection {
  sendInternalRequest: NativeMethod;
  internalResponseHandlers: Map<unknown, unknown>;
  clientRequestQueue: { dispatch: NativeMethod; pendingRequests: Map<unknown, unknown> };
}
interface ThreadGate {
  exclusiveCount: number;
  tail: Promise<void>;
  waiters: Array<() => void>;
  owner?: Ownership;
}
interface Ownership { threadId: string; gate: ThreadGate; active: boolean }
export interface TeamNativeDesktopDispatch {
  requestId: string | number; threadId: string; webContentsId: number;
  assertCurrent(): void; signal?: AbortSignal; timeoutMs?: number;
}
interface DispatchClaim {
  id: string; input: TeamNativeDesktopDispatch; owner: Ownership; transport: unknown;
  active: boolean; sent: boolean; reported: boolean; settled: boolean;
  resolve(): void; reject(error: unknown): void;
}
interface DesktopQueue {
  options: { sendRequest: NativeMethod };
  fail: NativeMethod;
  requestScheduler: { dropUnsentRequest: NativeMethod };
  coalescedRequestIdsByLeader: Map<unknown, unknown>;
}

const installed = new WeakMap<object, TeamNativeConnectionFence>();
const mutations = new Set([
  "turn/start", "turn/steer", "turn/addUserMessage", "thread/resume", "thread/inject_items",
  "thread/rollback", "thread/compact/start", "thread/compact",
  "thread/archive", "thread/unarchive", "thread/delete",
]);

/** One fence per verified native connection. The unprotected fast path retains
 * the native return object, this receiver and arguments without async wrapping.
 * Only an explicit team transaction can temporarily protect one thread. */
export interface TeamNativeConnectionFence {
  /** Read-only proof that all original installed hooks still own the boundary. */
  assertCurrent(): void;
  withExclusiveThread<T>(threadId: string, action: () => Promise<T>): Promise<T>;
  /** Only within the current exclusive transaction. Waits for transport send,
   * not the turn response/ACK. A queued listener return alone is insufficient. */
  waitForDesktopDispatch<T>(input: TeamNativeDesktopDispatch, dispatch: () => Promise<T>): Promise<T>;
}

class NativeConnectionFence implements TeamNativeConnectionFence {
  private readonly gates = new Map<string, ThreadGate>();
  private readonly ownership = new AsyncLocalStorage<Ownership>();
  private readonly queue: NativeConnection["clientRequestQueue"];
  private readonly originalInternal: NativeMethod;
  private readonly originalDispatch: NativeMethod;
  private readonly internalHook: NativeMethod;
  private readonly dispatchHook: NativeMethod;
  private desktop?: DesktopQueue;
  private sendHook?: NativeMethod;
  private failHook?: NativeMethod;
  private originalSend?: NativeMethod;
  private originalFail?: NativeMethod;
  private readonly dispatchClaims = new Map<string, DispatchClaim>();
  private readonly requestClaims = new WeakMap<object, DispatchClaim>();

  constructor(private readonly connection: NativeConnection) {
    this.queue = connection.clientRequestQueue;
    this.originalInternal = connection.sendInternalRequest;
    this.originalDispatch = this.queue.dispatch;
    const fence = this;
    this.internalHook = function (...args) {
      return fence.route(this, args, args[0], fence.originalInternal, fence.internalHook);
    };
    this.dispatchHook = function (...args) {
      const claim = fence.dispatchClaims.get(String(args[2]));
      if (claim) {
        const request = record(args[1]);
        if (request) fence.requestClaims.set(request, claim);
        if (!claim.active) { fence.revokeDispatch(claim, failure("dispatch_revoked")); return Promise.resolve(); }
        try { fence.assertClaim(claim); fence.assertClaimPending(claim); }
        catch (error) { fence.revokeDispatch(claim, error); return Promise.resolve(); }
        // The native scheduler may call us from another async context. Only
        // this exact owned pending request may re-enter the active transaction.
        return fence.ownership.run(claim.owner, () => fence.route(this, args, args[1], fence.originalDispatch, fence.dispatchHook));
      }
      return fence.route(this, args, args[1], fence.originalDispatch, fence.dispatchHook);
    };
  }

  /** Installer only; the verified contract is supplied by the fingerprint
   * adapter, never by model input or a public RPC. */
  install(): boolean {
    const connectionDescriptor = Object.getOwnPropertyDescriptor(this.connection, "sendInternalRequest");
    const queueDescriptor = Object.getOwnPropertyDescriptor(this.queue, "dispatch");
    try {
      this.connection.sendInternalRequest = this.internalHook;
      this.queue.dispatch = this.dispatchHook;
      this.installDesktopSendObservation();
      this.assertInstalled();
      return true;
    } catch {
      if (this.desktop && this.desktop.options.sendRequest === this.sendHook) this.desktop.options.sendRequest = this.originalSend!;
      if (this.desktop && this.desktop.fail === this.failHook) this.desktop.fail = this.originalFail!;
      if (this.connection.sendInternalRequest === this.internalHook) {
        if (connectionDescriptor) Object.defineProperty(this.connection, "sendInternalRequest", connectionDescriptor);
        else delete (this.connection as Partial<NativeConnection>).sendInternalRequest;
      }
      if (this.queue.dispatch === this.dispatchHook) {
        if (queueDescriptor) Object.defineProperty(this.queue, "dispatch", queueDescriptor);
        else delete (this.queue as Partial<NativeConnection["clientRequestQueue"]>).dispatch;
      }
      return false;
    }
  }

  assertCurrent(): void { this.assertInstalled(); }

  private installDesktopSendObservation(): void {
    const q = this.queue as unknown as DesktopQueue;
    if (typeof q.options?.sendRequest !== "function" || typeof q.fail !== "function"
      || typeof q.requestScheduler?.dropUnsentRequest !== "function" || !(q.coalescedRequestIdsByLeader instanceof Map)) return;
    const fence = this;
    this.desktop = q; this.originalSend = q.options.sendRequest; this.originalFail = q.fail;
    this.sendHook = function (...args) {
      const pending = record(args[3]), request = record(args[0]);
      const claim = (record(pending?.request) && fence.requestClaims.get(pending!.request))
        || (request && fence.requestClaims.get(request)) || fence.dispatchClaims.get(String(request?.id));
      if (!claim) return Reflect.apply(fence.originalSend!, this, args);
      try {
        fence.assertClaim(claim); fence.assertClaimPending(claim);
        if (request?.method !== "turn/start" || String(request.id) !== claim.id || requestThread(request.params) !== claim.input.threadId) throw failure("dispatch_identity");
        const result = Reflect.apply(fence.originalSend!, this, args);
        if (result != null) throw failure("dispatch_send_unverified");
        claim.sent = true; claim.resolve();
        return result;
      } catch (error) { fence.revokeDispatch(claim, error); throw error; }
    };
    this.failHook = function (...args) {
      const claim = fence.dispatchClaims.get(String(args[0]));
      const result = Reflect.apply(fence.originalFail!, this, args);
      if (claim && !claim.sent) { claim.reported = true; claim.active = false; claim.reject(Object.assign(failure("dispatch_failed"), { nativeResponseReported: true })); }
      return result;
    };
    q.options.sendRequest = this.sendHook; q.fail = this.failHook;
  }

  async waitForDesktopDispatch<T>(input: TeamNativeDesktopDispatch, dispatch: () => Promise<T>): Promise<T> {
    this.assertInstalled();
    const owner = this.ownership.getStore(), id = String(input.requestId), timeout = input.timeoutMs ?? 15_000;
    if (!this.desktop || !owner?.active || owner !== owner.gate.owner || owner.threadId !== input.threadId
      || !id || id.length > 256 || (typeof input.requestId !== "string" && !Number.isSafeInteger(input.requestId)) || !Number.isInteger(input.webContentsId) || input.webContentsId < 0
      || !Number.isFinite(timeout) || timeout < 1 || timeout > 30_000 || this.dispatchClaims.size >= 128 || this.dispatchClaims.has(id) || this.queue.pendingRequests.has(id)) throw failure("dispatch_unverified");
    input.signal?.throwIfAborted(); input.assertCurrent();
    let resolve!: () => void, reject!: (error: unknown) => void;
    const sent = new Promise<void>((a, b) => { resolve = a; reject = b; });
    const claim: DispatchClaim = { id, input, owner, transport: (this.connection as unknown as { connection: unknown }).connection,
      active: true, sent: false, reported: false, settled: false, resolve, reject };
    if (!record(claim.transport)) throw failure("dispatch_connection_unverified");
    this.dispatchClaims.set(id, claim);
    const abort = () => this.revokeDispatch(claim, input.signal?.reason ?? failure("dispatch_aborted"));
    input.signal?.addEventListener("abort", abort, { once: true });
    const timer = setTimeout(() => this.revokeDispatch(claim, failure("dispatch_timeout")), timeout);
    const dispatched = Promise.resolve().then(() => { this.assertClaim(claim); return dispatch(); });
    void dispatched.finally(() => {
      claim.settled = true;
      if (!claim.active && !claim.sent) { this.revokeDispatch(claim, failure("dispatch_revoked")); this.dispatchClaims.delete(id); }
    }).catch(() => {});
    try { const [result] = await Promise.all([dispatched, sent]); this.assertClaim(claim); return result; }
    catch (error) { this.revokeDispatch(claim, error); throw Object.assign(error instanceof Error ? error : failure("dispatch_failed"), { nativeResponseReported: claim.reported }); }
    finally {
      clearTimeout(timer); input.signal?.removeEventListener("abort", abort);
      claim.active = false;
      if (claim.settled) this.dispatchClaims.delete(id);
    }
  }

  private assertClaim(claim: DispatchClaim): void {
    this.assertInstalled(); claim.input.signal?.throwIfAborted(); claim.input.assertCurrent();
    if (!claim.active || !claim.owner.active || claim.owner.gate.owner !== claim.owner
      || (this.connection as unknown as { connection: unknown }).connection !== claim.transport) throw failure("dispatch_revoked");
  }

  private assertClaimPending(claim: DispatchClaim): void {
    const p = record(this.queue.pendingRequests.get(claim.id)), destination = record(p?.destination), sender = record(destination?.sender);
    if (!p || String(p.id) !== claim.id || p.method !== "turn/start" || p.conversationId !== claim.input.threadId
      || record(p.request)?.method !== "turn/start" || requestThread(p.params) !== claim.input.threadId
      || requestThread(record(p.request)?.params) !== claim.input.threadId
      || destination?.type !== "window" || sender?.id !== claim.input.webContentsId
      || this.desktop!.coalescedRequestIdsByLeader.has(claim.id)) throw failure("dispatch_identity");
    this.requestClaims.set(p.request, claim);
  }

  private revokeDispatch(claim: DispatchClaim, error: unknown): void {
    if (claim.sent) return;
    claim.active = false;
    const pending = record(this.queue.pendingRequests.get(claim.id));
    if (pending) {
      try {
        this.assertClaimPending(claim);
        this.desktop!.requestScheduler.dropUnsentRequest(claim.id);
        Reflect.apply(this.originalFail!, this.desktop, [claim.id, "team_native_dispatch_revoked", -32603, "failed"]);
        claim.reported = true;
      } catch { /* An unrelated/unknown pending entry cannot be cancelled here. */ }
    }
    claim.reject(Object.assign(error instanceof Error ? error : failure("dispatch_failed"), { nativeResponseReported: claim.reported }));
  }

  withExclusiveThread<T>(threadId: string, action: () => Promise<T>): Promise<T> {
    try {
      this.assertInstalled();
      if (!validThread(threadId) || typeof action !== "function") throw failure("thread_invalid");
      const inherited = this.ownership.getStore();
      if (inherited?.active && inherited.gate.owner === inherited) {
        if (inherited.threadId !== threadId) throw failure("nested_thread");
        return Promise.resolve().then(action);
      }
      let gate = this.gates.get(threadId);
      if (!gate) {
        gate = { exclusiveCount: 0, tail: Promise.resolve(), waiters: [] };
        this.gates.set(threadId, gate);
      }
      // Synchronous reservation closes the interval before the promise starts.
      gate.exclusiveCount++;
      const prior = gate.tail;
      let release!: () => void;
      gate.tail = new Promise<void>(resolve => { release = resolve; });
      return this.runExclusive(threadId, gate, prior, release, action);
    } catch (error) { return Promise.reject(error); }
  }

  private async runExclusive<T>(threadId: string, gate: ThreadGate, prior: Promise<void>, release: () => void, action: () => Promise<T>): Promise<T> {
    let token: Ownership | undefined;
    try {
      await prior;
      this.assertInstalled();
      this.assertNoPendingMutation(threadId);
      token = { threadId, gate, active: true };
      gate.owner = token;
      const result = await this.ownership.run(token, action);
      this.assertInstalled();
      return result;
    } finally {
      // Descendant promises/timers retain their ALS store. Revoke that store
      // before releasing, so work escaping the callback cannot bypass a fence.
      if (token) token.active = false;
      gate.owner = undefined;
      gate.exclusiveCount--;
      release();
      if (gate.exclusiveCount === 0) {
        this.gates.delete(threadId);
        for (const resume of gate.waiters) resume();
      }
    }
  }

  private route(receiver: unknown, args: any[], request: unknown, original: NativeMethod, hook: NativeMethod): any {
    const thread = mutationThread(request);
    const gate = thread === undefined ? undefined : this.gates.get(thread);
    if (!gate) return Reflect.apply(original, receiver, args);
    this.assertInstalled();
    const token = this.ownership.getStore();
    if (token?.active && token.gate === gate && token === gate.owner && token.threadId === thread) {
      return Reflect.apply(original, receiver, args);
    }
    return new Promise((resolve, reject) => {
      gate.waiters.push(() => {
        try {
          // Re-enter the gate: a subsequent transaction may have reserved the
          // same thread before these queued native writes are resumed.
          resolve(Reflect.apply(hook, receiver, args));
        } catch (error) { reject(error); }
      });
    });
  }

  private assertInstalled(): void {
    if (this.connection.sendInternalRequest !== this.internalHook || this.connection.clientRequestQueue !== this.queue || this.queue.dispatch !== this.dispatchHook) throw failure("hook_changed");
    if (!(this.queue.pendingRequests instanceof Map) || !(this.connection.internalResponseHandlers instanceof Map)) throw failure("pending_unknown");
    if (this.desktop && (this.desktop.options.sendRequest !== this.sendHook || this.desktop.fail !== this.failHook)) throw failure("hook_changed");
  }

  private assertNoPendingMutation(threadId: string): void {
    // Verified 7940 rG queue entries retain the full original request, params,
    // conversationId, queuedAtMs and nullable startedAtMs. Queued requests also
    // count: dispatch() completion only proves send, not native acknowledgement.
    for (const value of this.queue.pendingRequests.values()) {
      const pending = record(value);
      if (!pending || typeof pending.method !== "string") throw failure("pending_unknown");
      if (!mutations.has(pending.method)) continue;
      const request = record(pending.request);
      const thread = requestThread(pending.params);
      if (!request || request.method !== pending.method || !validThread(thread) || pending.conversationId !== thread
        || requestThread(request.params) !== thread || !(pending.startedAtMs === null || validTime(pending.startedAtMs))) throw failure("pending_unknown");
      if (thread === threadId) throw failure("pending_mutation");
    }
    // sendInternalRequest entries do not retain params/request. Their verified
    // identity fields are method, conversationId and startedAtMs.
    for (const value of this.connection.internalResponseHandlers.values()) {
      const pending = record(value);
      if (!pending || typeof pending.method !== "string") throw failure("pending_unknown");
      if (!mutations.has(pending.method)) continue;
      if (!validThread(pending.conversationId) || !validTime(pending.startedAtMs)) throw failure("pending_unknown");
      if (pending.conversationId === threadId) throw failure("pending_mutation");
    }
  }
}

export function installTeamNativeConnectionFence(connection: object, options: { enabled: boolean; contract?: TeamNativeConnectionFenceContract }): TeamNativeConnectionFence | undefined {
  if (!options.enabled || !options.contract
    || !["chatgpt-26.911.7940", "chatgpt-26.1007.9446"].includes(options.contract.fingerprintId)
    || options.contract.contract !== "team-native-mutation-fence/v1") return undefined;
  const previous = installed.get(connection);
  if (previous) return previous;
  const native = connection as NativeConnection;
  if (typeof native.sendInternalRequest !== "function" || !native.clientRequestQueue || typeof native.clientRequestQueue.dispatch !== "function"
    || !(native.internalResponseHandlers instanceof Map) || !(native.clientRequestQueue.pendingRequests instanceof Map)) return undefined;
  const fence = new NativeConnectionFence(native);
  if (!fence.install()) return undefined;
  installed.set(connection, fence);
  return fence;
}

export function getTeamNativeConnectionFence(connection: object): TeamNativeConnectionFence | undefined { return installed.get(connection); }

function record(value: unknown): Record<string, any> | undefined { return value !== null && typeof value === "object" && !Array.isArray(value) ? value as Record<string, any> : undefined; }
function requestThread(params: unknown): unknown {
  const value = record(params);
  // Same order as the verified native eG() helper.
  return typeof value?.conversationId === "string" ? value.conversationId : value?.threadId;
}
function validThread(value: unknown): value is string { return typeof value === "string" && value.length > 0 && value.length <= 256 && !value.includes("\0"); }
function mutationThread(request: unknown): string | undefined {
  const value = record(request);
  if (!value || !mutations.has(value.method)) return undefined;
  const thread = requestThread(value.params);
  return validThread(thread) ? thread : undefined;
}
function validTime(value: unknown): boolean { return typeof value === "number" && Number.isFinite(value) && value >= 0; }
function failure(code: string): Error { return new Error(`team_native_fence_${code}`); }
