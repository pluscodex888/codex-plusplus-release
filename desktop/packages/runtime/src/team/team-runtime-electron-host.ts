import type { Readable, Writable } from "node:stream";
import { parseTeamJSON } from "./team-context-protocol";
import { TeamRuntimeElectronTarget, type TeamElectronCaptureInput } from "./team-runtime-electron-target";

// Dedicated host assembly only. No model/CDP socket, existing user tab or
// installed capability calls this entry. The owning Worker supplies both pipe
// endpoints and pins the executable/compiled entry before creating the process.
export async function runTeamRuntimeElectronHost(input: Readable, output: Writable, trace?: (kind: string, method: string, details?: { status: number; mimeType: string; statusText?: string; protocol?: string; responseKeys?: string[] }) => void): Promise<void> {
  const fail = (code: string): never => { throw Error("team_runtime_electron_host_" + code); };
  const object = (v: unknown): Record<string, any> => {
    if (!v || typeof v !== "object" || Array.isArray(v)) return fail("object");
    return v as Record<string, any>;
  };
  const exact = (v: Record<string, any>, keys: string[]) => {
    if (Object.keys(v).sort().join(",") !== keys.sort().join(",")) fail("shape");
  };
  let pending = Buffer.alloc(0), incoming = 0, outgoing = 0, received = 0, sent = 0;
  let target: TeamRuntimeElectronTarget | undefined, identity: ReturnType<TeamRuntimeElectronTarget["identity"]>;
  let key = "", initialized = false, closing = false, terminal: Error | undefined;
  let lastCommand = 0, lastRendererRequest = 0;
  const outstanding = new Set<number>();
  let rejectDone!: (error: Error) => void, resolveDone!: () => void;
  const done = new Promise<void>((resolve, reject) => { resolveDone = resolve; rejectDone = reject; });
  const abort = new AbortController();
  let writes = Promise.resolve(), commands = Promise.resolve();
  const stop = (error: Error) => { if (terminal) return; terminal = error; abort.abort(error); rejectDone(error); };
  const write = (value: unknown) => {
    const raw = Buffer.from(JSON.stringify(value) + "\0"); sent += raw.length;
    if (raw.length > 90 * 1024 * 1024 || sent > 256 * 1024 * 1024) fail("write_budget");
    writes = writes.then(() => new Promise<void>((resolve, reject) => {
      output.write(raw, error => error ? reject(error) : resolve());
    }));
    void writes.catch(stop); return writes;
  };
  const emit = (kind: string, payload: unknown) => {
    const event = payload as any;
    trace?.(kind, typeof event?.method === "string" ? event.method : "", event?.method === "Network.responseReceived" ? { status: event.params?.response?.status, mimeType: event.params?.response?.mimeType,
      statusText: String(event.params?.response?.statusText ?? '').slice(0, 64), protocol: String(event.params?.response?.protocol ?? '').slice(0, 32), responseKeys: Object.keys(event.params?.response ?? {}).slice(0, 64) } : undefined);
    if (!identity || ++outgoing > 32768) fail("event_budget");
    return write({ schema: "team-runtime-electron-cdp/v1", operation_key: key, kind, sequence: outgoing,
      target_id: identity.targetId, session_id: identity.sessionId, payload });
  };
  const startup = setTimeout(() => stop(Error("team_runtime_electron_host_init_deadline")), 5000);
  const dispatch = async (raw: Buffer) => {
    if (terminal || closing) fail("closed");
    if (!initialized && raw.length > 262144) fail("init_budget");
    const text = raw.toString("utf8"); if (!Buffer.from(text).equals(raw)) fail("utf8");
    const frame = object(parseTeamJSON(text));
    if (!initialized) {
      exact(frame, ["schema", "operation_key", "input"]);
      if (frame.schema !== "team-runtime-electron-init/v1" || !/^[a-f0-9]{64}$/.test(frame.operation_key)) fail("init");
      const seed = object(frame.input);
      exact(seed, ["deadline", "entryPath", "viewport", "environment", "resources"]);
      exact(object(seed.viewport), ["width", "height", "dpr"]);
      exact(object(seed.environment), ["locale", "timezone", "colorScheme"]);
      if (!Array.isArray(seed.resources)) fail("resources");
      for (const resource of seed.resources) exact(object(resource), ["path", "sha256", "size", "mime"]);
      key = frame.operation_key;
      // Initialization events precede external ownership. The target already
      // verifies its real self-attachment; no synthetic Target event is sent.
      target = await TeamRuntimeElectronTarget.open({ ...seed, purpose: "internal-electron-capture/v1", operationKey: key,
        signal: abort.signal, onFailure: stop, onEvent: event => { if (initialized && !closing) void emit("message", event); } } as TeamElectronCaptureInput);
      identity = target.identity(); initialized = true; clearTimeout(startup);
      await write({ schema: "team-runtime-electron-ready/v1", operation_key: key, identity,
        versions: { electron: process.versions.electron, chrome: process.versions.chrome, node: process.versions.node } });
      return;
    }
    exact(frame, ["schema", "operation_key", "kind", "sequence", "target_id", "session_id", "payload"]);
    if (frame.schema !== "team-runtime-electron-cdp/v1" || frame.operation_key !== key || frame.target_id !== identity.targetId
      || frame.session_id !== identity.sessionId || frame.sequence !== ++incoming || incoming > 8193) fail("scope_or_sequence");
    const payload = object(frame.payload);
    trace?.(frame.kind, typeof payload.method === "string" ? payload.method : "");
    if (frame.kind === "renderer_identity") {
      exact(payload, ["request"]);
      if (payload.request !== lastRendererRequest + 1 || payload.request > 4) fail("renderer_request");
      lastRendererRequest = payload.request;
      // Fixed native-owner observation, never a Chromium command or model
      // method. PID is only a hint until the owner authenticates its held Job.
      const renderer = target!.nativeProcessIdentity();
      if (renderer.targetId !== identity.targetId || renderer.webContentsId !== identity.webContentsId) fail("renderer_target_changed");
      await emit("renderer_identity", { request: payload.request, identity: renderer });
      return;
    }
    if (frame.kind === "close") {
      exact(payload, []); closing = true;
      const proof = await target!.close();
      await emit("closed", { web_contents_destroyed: proof.webContentsDestroyed, debugger_detached: proof.debuggerDetached, session_cleared: proof.sessionCleared });
      resolveDone(); return;
    }
    if (frame.kind !== "command") fail("kind");
    exact(payload, ["id", "method", "params", "sessionId"]);
    if (!Number.isSafeInteger(payload.id) || payload.id <= lastCommand || outstanding.size >= 64 || typeof payload.method !== "string" || payload.sessionId !== identity.sessionId) fail("command");
    lastCommand = payload.id; outstanding.add(payload.id);
    // Admission/order is serialized, execution must not be: Page.navigate may
    // wait for a paused request fulfilled by a later private command.
    void target!.command(payload.method, object(payload.params)).then(result => {
      if (!closing && !terminal) return emit("message", { id: payload.id, result, sessionId: identity.sessionId });
    }).catch(error => { if (!closing) stop(error); }).finally(() => outstanding.delete(payload.id));
  };
  const onData = (chunk: Buffer) => {
    received += chunk.length; if (received > 256 * 1024 * 1024) { stop(Error("team_runtime_electron_host_read_budget")); return; }
    pending = Buffer.concat([pending, chunk]);
    if (pending.length > 90 * 1024 * 1024) { stop(Error("team_runtime_electron_host_frame_budget")); return; }
    for (;;) {
      const boundary = pending.indexOf(0); if (boundary < 0) break;
      const raw = pending.subarray(0, boundary); pending = pending.subarray(boundary + 1);
      if (!raw.length) { stop(Error("team_runtime_electron_host_empty")); return; }
      commands = commands.then(() => dispatch(raw)); void commands.catch(stop);
    }
  };
  const ended = () => { if (!closing) stop(Error("team_runtime_electron_host_eof")); };
  input.on("data", onData); input.once("end", ended); input.once("error", stop); output.once("error", stop);
  try { await done; }
  finally {
    clearTimeout(startup); input.off("data", onData); input.off("end", ended); input.off("error", stop); output.off("error", stop);
    input.pause(); abort.abort(); await target?.close();
  }
}
