import { strict as assert } from "node:assert";
import { PassThrough, Writable } from "node:stream";
import { test } from "node:test";
import { TeamRuntimeElectronTarget, type TeamElectronCaptureInput } from "./team-runtime-electron-target";
import { runTeamRuntimeElectronHost } from "./team-runtime-electron-host";

const key = "a".repeat(64);
const identity = { profile: "internal-electron-capture/v1", partition: "team-internal-capture-test", webContentsId: 1,
  targetId: "target", browserContextId: "context", sessionId: "session", frameId: "frame", captureBackend: "electron-offscreen-paint" };
const init = { schema: "team-runtime-electron-init/v1", operation_key: key, input: { deadline: Date.now() + 30000, entryPath: "/index.html",
  viewport: { width: 64, height: 48, dpr: 1 }, environment: { locale: "en-US", timezone: "UTC", colorScheme: "light" },
  resources: [{ path: "/index.html", sha256: "b".repeat(64), size: 1, mime: "text/html" }] } };
const frame = (sequence: number, kind: string, payload: unknown) => ({ schema: "team-runtime-electron-cdp/v1", operation_key: key, kind,
  sequence, target_id: "target", session_id: "session", payload });

test("private host keeps navigation progress and reports close failures", { timeout: 4000 }, async t => {
  for (const mode of ["navigation", "close-reject", "close-write-error", "bad-scope"] as const) await t.test(mode, { timeout: 800 }, async () => {
    const input = new PassThrough(), frames: any[] = [], original = TeamRuntimeElectronTarget.open;
    let seed!: TeamElectronCaptureInput, navigation!: (value: {}) => void, closes = 0;
    const output = new Writable({ write(chunk, _encoding, callback) {
      const value = JSON.parse(chunk.toString().slice(0, -1)); frames.push(value);
      callback(mode === "close-write-error" && value.kind === "closed" ? Error("write-broken") : undefined);
    } });
    TeamRuntimeElectronTarget.open = async value => {
      seed = value;
      return { identity: () => identity, command: async (method: string) => {
        if (method === "Page.navigate") {
          const pending = new Promise<{}>(resolve => { navigation = resolve; });
          seed.onEvent({ method: "Fetch.requestPaused", sessionId: "session", params: {} }); return pending;
        }
        assert.equal(method, "Fetch.fulfillRequest"); navigation({}); return {};
      }, close: async () => { closes++; if (mode === "close-reject") throw Error("close-broken");
        return { webContentsDestroyed: true, debuggerDetached: true, sessionCleared: true }; } } as unknown as TeamRuntimeElectronTarget;
    };
    const finished = runTeamRuntimeElectronHost(input, output); void finished.catch(() => {});
    const send = (value: unknown) => input.write(JSON.stringify(value) + "\0");
    const until = async (check: () => boolean) => {
      const end = Date.now() + 400;
      while (!check()) { if (Date.now() > end) throw Error("host progress deadline"); await new Promise(resolve => setTimeout(resolve, 1)); }
    };
    try {
      send(init); await until(() => frames.some(v => v.schema === "team-runtime-electron-ready/v1"));
      if (mode === "navigation") {
        send(frame(1, "command", { id: 1, method: "Page.navigate", params: {}, sessionId: "session" }));
        await until(() => frames.some(v => v.payload?.method === "Fetch.requestPaused"));
        send(frame(2, "command", { id: 2, method: "Fetch.fulfillRequest", params: {}, sessionId: "session" }));
        await until(() => frames.filter(v => v.payload?.id).length === 2);
        send(frame(3, "close", {})); await finished;
        assert.equal(frames.at(-1).kind, "closed"); assert.deepEqual(frames.filter(v => v.sequence).map(v => v.sequence), [1, 2, 3, 4]);
      } else if (mode === "bad-scope") {
        send({ ...frame(1, "close", {}), operation_key: "f".repeat(64) });
        await assert.rejects(finished, /scope_or_sequence/); assert.equal(frames.some(v => v.kind === "closed"), false);
      } else {
        send(frame(1, "close", {})); await assert.rejects(finished, mode === "close-reject" ? /close-broken/ : /write-broken/);
      }
      assert.ok(closes >= 1);
    } finally { TeamRuntimeElectronTarget.open = original; input.destroy(); output.destroy(); }
  });
});

test("native renderer identity is scoped, fixed and never forwarded as CDP", { timeout: 2000 }, async () => {
  const input = new PassThrough(), frames: any[] = [], original = TeamRuntimeElectronTarget.open;
  let commands = 0, observations = 0;
  const output = new Writable({ write(chunk, _encoding, cb) { frames.push(JSON.parse(chunk.toString().slice(0, -1))); cb(); } });
  TeamRuntimeElectronTarget.open = async () => ({ identity: () => identity,
    nativeProcessIdentity: () => { observations++; return { pid: 123, webContentsId: 1, targetId: "target" }; },
    command: async () => { commands++; throw Error("identity forwarded to Chromium"); },
    close: async () => ({ webContentsDestroyed: true, debuggerDetached: true, sessionCleared: true }) } as unknown as TeamRuntimeElectronTarget);
  const done = runTeamRuntimeElectronHost(input, output); void done.catch(() => {});
  const until = async (check: () => boolean) => { const end = Date.now() + 500;
    while (!check()) { if (Date.now() > end) throw Error("identity host deadline"); await new Promise(r => setTimeout(r, 1)); } };
  try {
    input.write(JSON.stringify(init) + "\0"); await until(() => frames.length === 1);
    input.write(JSON.stringify(frame(1, "renderer_identity", { request: 1 })) + "\0");
    await until(() => frames.length === 2);
    assert.equal(frames[1].kind, "renderer_identity");
    assert.deepEqual(frames[1].payload, { request: 1, identity: { pid: 123, webContentsId: 1, targetId: "target" } });
    assert.equal(commands, 0); assert.equal(observations, 1);
    input.write(JSON.stringify(frame(2, "renderer_identity", { request: 1 })) + "\0");
    await assert.rejects(done, /renderer_request/); assert.equal(observations, 1);
  } finally { TeamRuntimeElectronTarget.open = original; input.destroy(); output.destroy(); }
});
