import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import { mkdtempSync, mkdirSync, writeFileSync, rmSync, unlinkSync, renameSync, symlinkSync } from "node:fs";
import { join, resolve } from "node:path";
import { deflateSync } from "node:zlib";
import test from "node:test";
import { TeamVisualSourceIPC, TEAM_VISUAL_SOURCE_LIMITS, validateTeamVisualSourceParams, parseTeamVisualSourceFrame, type TeamVisualSourceGuard, type TeamVisualSourceResult } from "../src/team/team-visual-source-ipc";
import { TeamVisualDesignBrowser, type TeamVisualDisplaySession } from "../src/team/team-visual-design-browser";
import { nativeTeamVisualGalleryInspector, TeamVisualMetadataGallery } from "../src/team/team-visual-design-gallery";
import { resolvePhysicalWorkspace } from "../src/team/team-workspace-lock";
import { teamBytesDigest } from "../src/team/team-context-protocol";
import { visualFixture, owner, id } from "./team-visual-design-sources-fixture";
import type { TeamControlRequest } from "../src/team/team-control-protocol";

function png(): Buffer {
  const chunk = (type: string, data: Buffer) => {
    const payload = Buffer.concat([Buffer.from(type), data]); let crc = 0xffffffff;
    for (const b of payload) { crc ^= b; for (let i = 0; i < 8; i++) crc = (crc >>> 1) ^ (crc & 1 ? 0xedb88320 : 0); }
    const out = Buffer.alloc(data.length + 12); out.writeUInt32BE(data.length); payload.copy(out, 4); out.writeUInt32BE((crc ^ 0xffffffff) >>> 0, out.length - 4); return out;
  };
  const head = Buffer.alloc(13); head.writeUInt32BE(512); head.writeUInt32BE(256, 4); head[8] = 8; head[9] = 6;
  const pixels = Buffer.alloc(256 * 2049); // deterministic synthetic image; uncompressed for multiple bounded chunks
  for (let y = 0; y < 256; y++) for (let x = 1; x < 2049; x++) pixels[y * 2049 + x] = (x + y) % 256;
  return Buffer.concat([Buffer.from("89504e470d0a1a0a", "hex"), chunk("IHDR", head), chunk("IDAT", deflateSync(pixels, { level: 0 })), chunk("IEND", Buffer.alloc(0))]);
}
function fixture(t: { after(fn: () => void): void }) {
  const temp = resolve(process.env.TEMP ?? ""); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "visual-ipc-")), bytes = png(), f = visualFixture(Buffer.from(bytes), 512, 256), physical = resolvePhysicalWorkspace(root);
  mkdirSync(join(root, "assets")); writeFileSync(join(root, "assets/design.png"), bytes);
  const display: TeamVisualDisplaySession = { runId: id("9"), projectId: f.source.projectId, teamId: f.source.teamId, threadId: "current-thread",
    workspaceId: f.source.workspaceId, workspaceEpoch: f.source.workspaceEpoch, clientInstanceId: f.source.clientInstanceId };
  const source = { run_id: f.source.runId, project_id: f.source.projectId, session_id: f.source.sessionId, team_id: f.source.teamId,
    config_snapshot_digest: f.source.configSnapshotDigest, client_instance_id: f.source.clientInstanceId, workspace_id: f.source.workspaceId,
    workspace_epoch: f.source.workspaceEpoch, input_snapshot_id: f.source.inputSnapshotId, goal_anchor_digest: f.source.goalAnchorDigest };
  const item = { candidate_id: f.candidate.candidate_id, baseline_id: f.candidate.baseline_id, revision: 1, created_at: f.candidate.created_at,
    raw_sha256: f.candidate.raw_sha256, digest: f.candidate.digest, source };
  const calls: TeamControlRequest[] = []; let valid = true, connected = true, callValid = true, now = Date.now(), factories = 0, inspections = 0;
  let beforeReply = async () => {}, beforeInspect = async () => {}, afterPrepare = async (_gallery: import("../src/team/team-visual-design-gallery").TeamPreparedVisualGallery) => {};
  const guard: TeamVisualSourceGuard = { identity: {}, assertCurrent: () => { if (!connected) throw Error("disconnected"); }, assertCallCurrent: () => { if (!callValid) throw Error("deadline"); } };
  const inspect = nativeTeamVisualGalleryInspector("D:/team-scratch/team-windows-operation-begin-control-20261002/operation-begin-worker.exe", physical, join(root, "proof"));
  const ipc = new TeamVisualSourceIPC({ now: () => now, browser: async (threadId, signal) => { factories++; assert.equal(threadId, display.threadId);
    const browser = new TeamVisualDesignBrowser({ owner, physical, display, signal,
      assertCurrent: () => { if (!valid) throw Error("owner_changed"); }, inspect: async (...args) => { inspections++; await beforeInspect(); return inspect(...args); },
      transport: { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
        calls.push(request); await beforeReply();
        const data = request.action === "visual_design_candidates_list" ? { candidates: [item], next_candidate_id: "" }
          : request.action === "visual_design_candidate_get" ? f.candidate : f.sources;
        return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) };
      } },
    });
    const prepare = browser.prepare.bind(browser); browser.prepare = async id => { const gallery = await prepare(id); await afterPrepare(gallery); return gallery; };
    return browser;
  } });
  t.after(() => { ipc.dispose(); rmSync(root, { recursive: true, force: true }); });
  const base = { expectedRuntimeInstanceId: randomUUID(), expectedAppServerInstanceId: randomUUID(), threadId: display.threadId, leaseId: "" };
  const list = async () => { const result = await ipc.call("team.visual_source.list", { ...base, afterCandidateId: "" }, guard); assert.equal(result.schema, "team-visual-source-list/v1"); return result as Extract<TeamVisualSourceResult, { schema: "team-visual-source-list/v1" }>; };
  const prepare = async (leaseId: string) => { const result = await ipc.call("team.visual_source.prepare", { ...base, leaseId, candidateId: f.candidate.candidate_id }, guard); assert.equal(result.schema, "team-visual-source-prepare/v1"); return result as Extract<TeamVisualSourceResult, { schema: "team-visual-source-prepare/v1" }>; };
  const metadata = async (leaseId: string) => { const result = await ipc.call("team.visual_source.metadata", { ...base, leaseId, candidateId: f.candidate.candidate_id }, guard); assert.equal(result.schema, "team-visual-source-metadata/v1"); return result as Extract<TeamVisualSourceResult, { schema: "team-visual-source-metadata/v1" }>; };
  return { ipc, guard, base, list, prepare, metadata, f, root, bytes, calls, factories: () => factories, inspections: () => inspections,
    expire: () => { now += TEAM_VISUAL_SOURCE_LIMITS.leaseMs; }, revoke: () => { valid = false; }, disconnect: () => { connected = false; }, deadline: () => { callValid = false; },
    hold: (fn: () => Promise<void>) => { beforeReply = fn; }, holdInspection: (fn: () => Promise<void>) => { beforeInspect = fn; }, holdPrepared: (fn: typeof afterPrepare) => { afterPrepare = fn; } };
}

test("visual source metadata does not read missing originals and retains only the live metadata capture after a classified failure", async t => {
  const f = fixture(t), page = await f.list(); unlinkSync(join(f.root, "assets/design.png"));
  const ready = await f.metadata(page.leaseId), p = { ...f.base, leaseId: page.leaseId, galleryId: ready.galleryId };
  assert.equal(f.inspections(), 0); assert.equal(f.calls.length, 3); assert.equal(ready.source.runId, id("a")); assert.equal(ready.display.runId, id("9"));
  assert.throws(() => f.ipc.capturePrepared(p, f.guard));
  const capture = f.ipc.captureMobileSource(p, f.guard); assert.equal(TeamVisualMetadataGallery.is(capture.gallery), true);
  assert.throws(() => capture.assertOriginalsRead());
  await assert.rejects(f.ipc.call("team.visual_source.read", { ...p, imageId: "design", offset: 0 }, f.guard), { code: "VISUAL_ORIGINALS_UNAVAILABLE" });
  capture.assertCurrent(); assert.equal(capture.signal.aborted, false); assert.throws(() => capture.assertOriginalsRead());
  writeFileSync(join(f.root, "assets/design.png"), f.bytes);
  await assert.rejects(f.ipc.call("team.visual_source.read", { ...p, imageId: "design", offset: 0 }, f.guard), { code: "VISUAL_ORIGINALS_UNAVAILABLE" });
  assert.equal(f.inspections(), 0); capture.assertCurrent();
  f.revoke(); assert.throws(() => capture.assertCurrent());
});

test("visual source metadata first read freezes once while its wire gallery ID and contiguous ledger remain stable", async t => {
  const f = fixture(t), page = await f.list(), ready = await f.metadata(page.leaseId), p = { ...f.base, leaseId: page.leaseId, galleryId: ready.galleryId };
  const capture = f.ipc.captureMobileSource(p, f.guard); assert.equal(f.inspections(), 0);
  const parts: Buffer[] = []; let offset: number | null = 0;
  while (offset !== null) {
    const r = await f.ipc.call("team.visual_source.read", { ...p, imageId: "design", offset }, f.guard);
    if (r.schema !== "team-visual-source-read/v1") throw Error("shape");
    assert.equal(r.galleryId, ready.galleryId); parts.push(Buffer.from(r.dataBase64, "base64")); offset = r.nextOffset;
    if (offset !== null) assert.throws(() => capture.assertOriginalsRead());
  }
  assert.deepEqual(Buffer.concat(parts), f.bytes); capture.assertOriginalsRead(); assert.equal(f.inspections(), 1); assert.equal(f.calls.length, 3);
  assert.ok(TeamVisualMetadataGallery.is(capture.gallery)); const prepared = await capture.gallery.prepareOriginals();
  assert.notEqual(prepared.handle, ready.galleryId); assert.throws(() => f.ipc.capturePrepared(p, f.guard));
  writeFileSync(join(f.root, "assets/design.png"), Buffer.from("changed"));
  assert.throws(() => capture.assertOriginalsRead()); capture.assertCurrent();
  await assert.rejects(f.ipc.call("team.visual_source.read", { ...p, imageId: "design", offset: 0 }, f.guard), { code: "VISUAL_ORIGINALS_UNAVAILABLE" });
  capture.assertCurrent(); assert.equal(f.inspections(), 1);
});

test("visual source metadata rejects forged selection and closes authority, path-escape and unknown failures", async t => {
  for (const kind of ["owner", "route", "expiry", "path", "parent_missing", "unknown"] as const) await t.test(kind, async t => {
    const f = fixture(t), page = await f.list(), ready = await f.metadata(page.leaseId), p = { ...f.base, leaseId: page.leaseId, galleryId: ready.galleryId };
    const capture = f.ipc.captureMobileSource(p, f.guard);
    if (kind === "owner") f.revoke(); if (kind === "route") f.disconnect(); if (kind === "expiry") f.expire();
    if (kind === "unknown") f.holdInspection(async () => { throw Error("unclassified inspector failure"); });
    if (kind === "parent_missing") renameSync(join(f.root, "assets"), join(f.root, "removed-assets"));
    if (kind === "path") {
      const outside = mkdtempSync(join(resolve(process.env.TEMP!), "visual-outside-"));
      t.after(() => rmSync(outside, { recursive: true, force: true })); writeFileSync(join(outside, "design.png"), f.bytes);
      renameSync(join(f.root, "assets"), join(f.root, "old-assets")); symlinkSync(outside, join(f.root, "assets"), "junction");
    }
    await assert.rejects(f.ipc.call("team.visual_source.read", { ...p, imageId: "design", offset: 0 }, f.guard), error => {
      assert.notEqual((error as { code?: string }).code, "VISUAL_ORIGINALS_UNAVAILABLE"); return true;
    });
    assert.throws(() => capture.assertCurrent());
    if (kind === "route" && !capture.signal.aborted) await new Promise<void>((resolve, reject) => {
      // A disconnected call fails its entry guard before reaching the lease;
      // the existing bounded sweep performs cleanup without another RPC.
      const timeout = setTimeout(() => reject(Error("Disconnected lease did not close")), 1000);
      capture.signal.addEventListener("abort", () => { clearTimeout(timeout); resolve(); }, { once: true });
    });
    assert.equal(capture.signal.aborted, true);
  });
  const f = fixture(t), page = await f.list();
  assert.notEqual(f.f.candidate.candidate_id,id("2"));
  await assert.rejects(f.ipc.call("team.visual_source.metadata", { ...f.base, leaseId: page.leaseId, candidateId: id("2") }, f.guard));
  assert.equal(f.calls.length, 1); assert.equal(f.inspections(), 0);
});

test("visual source metadata clears an allocated original buffer when read or post-read identity checks fail", async t => {
  const { default: fs } = await import("node:fs"), { syncBuiltinESMExports } = await import("node:module");
  for (const phase of ["read", "owner", "file"] as const) await t.test(phase, async t => {
    const f = fixture(t), page = await f.list(), ready = await f.metadata(page.leaseId);
    const originalRead = fs.readSync; let allocated: Buffer | undefined;
    const mocked = t.mock.method(fs, "readSync", (...args: Parameters<typeof fs.readSync>) => {
      const count = Reflect.apply(originalRead, fs, args); allocated = args[1] as Buffer;
      assert.ok(allocated.some(byte => byte !== 0));
      if (phase === "read") throw Error("synthetic read failure after bytes copied");
      if (phase === "owner") f.revoke();
      if (phase === "file") writeFileSync(join(f.root, "assets/design.png"), Buffer.from("changed"));
      return count;
    }); syncBuiltinESMExports();
    try {
      await assert.rejects(f.ipc.call("team.visual_source.read", { ...f.base, leaseId: page.leaseId, galleryId: ready.galleryId, imageId: "design", offset: 0 }, f.guard));
      assert.ok(allocated); assert.equal(allocated.every(byte => byte === 0), true); assert.equal(f.inspections(), 0);
    } finally { mocked.mock.restore(); syncBuiltinESMExports(); }
  });
});

test("visual source metadata close cancels lazy preparation and disposes its late originals without reviving a capture", async t => {
  const f = fixture(t), page = await f.list(), ready = await f.metadata(page.leaseId), p = { ...f.base, leaseId: page.leaseId, galleryId: ready.galleryId };
  const capture = f.ipc.captureMobileSource(p, f.guard); let release!: () => void, entered!: () => void;
  const held = new Promise<void>(r => { release = r; }), started = new Promise<void>(r => { entered = r; });
  f.holdInspection(async () => { entered(); await held; });
  const pending = f.ipc.call("team.visual_source.read", { ...p, imageId: "design", offset: 0 }, f.guard), rejected = assert.rejects(pending);
  try {
    await started;
    await assert.rejects(f.ipc.call("team.visual_source.read", { ...p, imageId: "design", offset: 0 }, f.guard), /CAPABILITY_UNAVAILABLE/);
    await f.ipc.call("team.visual_source.close", { ...f.base, leaseId: page.leaseId }, f.guard);
    assert.equal(capture.signal.aborted, true); assert.throws(() => capture.assertCurrent());
  } finally { release(); await rejected; }
  assert.equal(f.inspections(), 1); assert.throws(() => f.ipc.captureMobileSource(p, f.guard));
});

test("visual source IPC returns verified originals in bounded chunks, with historical source distinct from current display", async t => {
  const f = fixture(t), page = await f.list(), ready = await f.prepare(page.leaseId);
  assert.equal(ready.display.runId, id("9")); assert.equal(ready.source.runId, id("a")); assert.equal(ready.candidate.manifest_raw, f.f.candidate.manifest_raw);
  assert.deepEqual(ready.images, [{ imageId: "design", sha256: teamBytesDigest(f.bytes), sizeBytes: f.bytes.length, mimeType: "image/png", widthPx: 512, heightPx: 256 }]);
  assert.equal("path" in ready.images[0], false); assert.equal(f.inspections(), 1);
  const parts: Buffer[] = []; let offset: number | null = 0;
  while (offset !== null) {
    const result = await f.ipc.call("team.visual_source.read", { ...f.base, leaseId: page.leaseId, galleryId: ready.galleryId, imageId: "design", offset }, f.guard);
    assert.equal(result.schema, "team-visual-source-read/v1"); if (result.schema !== "team-visual-source-read/v1") throw Error("shape");
    const chunk = Buffer.from(result.dataBase64, "base64"); assert.ok(chunk.length <= 262144); assert.equal(teamBytesDigest(chunk), result.chunkSHA256);
    assert.equal(result.sha256, teamBytesDigest(f.bytes)); assert.equal(result.sizeBytes, f.bytes.length); assert.equal(result.offset, offset);
    parts.push(chunk); offset = result.nextOffset;
  }
  assert.ok(parts.length > 1); assert.deepEqual(Buffer.concat(parts), f.bytes); assert.equal(f.inspections(), 1); assert.equal(f.calls.length, 3);
  assert.equal((await f.ipc.call("team.visual_source.close", { ...f.base, leaseId: page.leaseId }, f.guard)).schema, "team-visual-source-close/v1");
  await assert.rejects(f.ipc.call("team.visual_source.read", { ...f.base, leaseId: page.leaseId, galleryId: ready.galleryId, imageId: "design", offset: 0 }, f.guard));
});

test("visual source IPC rejects arbitrary selectors and mutable input before creating any browser or Worker", async t => {
  const f = fixture(t), p = { ...f.base, afterCandidateId: "" };
  for (const extra of [{ path: "C:/private" }, { url: "https://fixture.invalid/x" }, { owner: "other" }, { candidateId: id("1") }, { threadId: "thread\n" }]) {
    await assert.rejects(f.ipc.call("team.visual_source.list", { ...p, ...extra }, f.guard));
  }
  const getter = { ...p }; Object.defineProperty(getter, "threadId", { get: () => { throw Error("getter invoked"); } });
  assert.throws(() => validateTeamVisualSourceParams("team.visual_source.list", getter), /INVALID_INPUT/);
  for (const raw of ['{"offset":1.0000000000000001}', '{"offset":9007199254740993}', '{"offset":0,"offset":1}', '{"offset":1e0}', '{"offset":-0}']) assert.throws(() => parseTeamVisualSourceFrame(raw));
  assert.equal(f.factories(), 0); assert.equal(f.inspections(), 0); assert.equal(f.calls.length, 0);
});

test("visual source IPC closes stale original leases and never revives handles", async t => {
  for (const kind of ["owner", "disconnect", "expiry", "file"] as const) await t.test(kind, async t => {
    const f = fixture(t), page = await f.list(), ready = await f.prepare(page.leaseId);
    if (kind === "owner") f.revoke(); if (kind === "disconnect") f.disconnect(); if (kind === "expiry") f.expire();
    if (kind === "file") writeFileSync(join(f.root, "assets/design.png"), Buffer.from("changed"));
    const p = { ...f.base, leaseId: page.leaseId, galleryId: ready.galleryId, imageId: "design", offset: 0 };
    await assert.rejects(f.ipc.call("team.visual_source.read", p, f.guard));
    if (kind === "file") writeFileSync(join(f.root, "assets/design.png"), f.bytes);
    await assert.rejects(f.ipc.call("team.visual_source.read", p, f.guard)); assert.equal(f.inspections(), 1);
  });
});

test("visual source IPC bounds leases/gallery memory and isolates session/thread/runtime tuples", async t => {
  const f = fixture(t), pages = [await f.list(), await f.list(), await f.list(), await f.list()]; await assert.rejects(f.list(), /CAPABILITY_UNAVAILABLE/);
  for (const extra of [{ threadId: "other" }, { expectedRuntimeInstanceId: randomUUID() }, { expectedAppServerInstanceId: randomUUID() }]) {
    await assert.rejects(f.ipc.call("team.visual_source.close", { ...f.base, leaseId: pages[0].leaseId, ...extra }, f.guard));
  }
  await assert.rejects(f.ipc.call("team.visual_source.close", { ...f.base, leaseId: pages[0].leaseId }, { ...f.guard, identity: {} }));
  await f.prepare(pages[0].leaseId); await assert.rejects(f.prepare(pages[1].leaseId), /CAPABILITY_UNAVAILABLE/); assert.equal(f.inspections(), 1);
  await f.ipc.call("team.visual_source.close", { ...f.base, leaseId: pages[0].leaseId }, f.guard); await f.prepare(pages[2].leaseId); assert.equal(f.inspections(), 2);
});

test("visual source IPC snapshots before await and cancels pending owner/transport/deadline changes", async t => {
  for (const kind of ["owner", "disconnect", "deadline"] as const) await t.test(kind, async t => {
    const f = fixture(t); let release!: () => void, started!: () => void;
    const held = new Promise<void>(r => { release = r; }), entered = new Promise<void>(r => { started = r; });
    f.hold(async () => { started(); await held; });
    const params = { ...f.base, afterCandidateId: "" }, pending = f.ipc.call("team.visual_source.list", params, f.guard), rejected = assert.rejects(pending);
    params.threadId = "tampered-after-call"; await entered;
    if (kind === "owner") f.revoke(); if (kind === "disconnect") f.disconnect(); if (kind === "deadline") f.deadline();
    release(); await rejected; assert.equal(f.calls.length, 1); assert.equal(f.factories(), 1); assert.equal(f.inspections(), 0);
  });
});

test("visual source main assembly performs no owner or Worker access for ordinary threads and fences async owner capture", async () => {
  const { readFileSync } = await import("node:fs"), { runInNewContext } = await import("node:vm"), ts = await import("typescript");
  const raw = readFileSync("packages/runtime/src/main.ts", "utf8"), ast = ts.createSourceFile("main.ts", raw, ts.ScriptTarget.Latest, true);
  const declaration = ast.statements.find(n => ts.isFunctionDeclaration(n) && n.name?.text === "currentTeamVisualSourceIPC"); assert.ok(declaration);
  let accesses = 0, browsers = 0, current = true, primary = false, release: (() => void) | undefined;
  const ownerPending = new Promise<void>(r => { release = r; });
  const client = { teamAccountScope: async () => { accesses++; await ownerPending; return owner; } };
  const runtime = { hasPrimaryThread: () => primary, visualDesignBrowser: () => { browsers++; return {}; } };
  const context = { TeamVisualSourceIPC: class { constructor(readonly ports: unknown) {} }, teamVisualSourceIPC: undefined, publicTeamRuntime: runtime,
    currentAiOpenToolBridgeClient: () => current ? client : {}, currentOfficialClientRuntimeFingerprintSelection: () => ({ mode: "exact", rule: { id: "chatgpt-26.911.7940" } }),
    TEAM_VISUAL_SOURCE_IPC_ENABLED: true, TEAM_CONTEXT_TRANSPORT_ENABLED: true, WINDOWS_TEAM_SCHEMA_FINGERPRINT: { fingerprintId: "chatgpt-26.911.7940" },
    getActiveAgentProvider: () => "relay", isAiOpenToolBenefitRelayConfig: () => true, getAgentProviderConfigForBridge: () => ({}) };
  const compiled = ts.transpileModule(declaration.getText(ast), { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS } }).outputText;
  const adapter = runInNewContext(compiled + '\ncurrentTeamVisualSourceIPC()', context) as { ports: { browser(thread: string, signal: AbortSignal): Promise<unknown> } };
  assert.equal(accesses, 0); assert.equal(browsers, 0);
  await assert.rejects(adapter.ports.browser("ordinary", new AbortController().signal), /team_visual_current_host_unavailable/); assert.equal(accesses, 0);
  primary = true; const pending = adapter.ports.browser("team", new AbortController().signal), rejected = assert.rejects(pending, /team_visual_current_host_unavailable/);
  current = false; release!(); await rejected; assert.equal(accesses, 1); assert.equal(browsers, 0);
  current = true; await adapter.ports.browser("team", new AbortController().signal); assert.equal(browsers, 1);
});


test("visual source IPC close aborts a busy prepare and disposes a gallery returning after cancellation", async t => {
  const f = fixture(t), page = await f.list(); let release!: () => void, entered!: () => void;
  const wait = new Promise<void>(r => { release = r; }), started = new Promise<void>(r => { entered = r; });
  let gallery: import("../src/team/team-visual-design-gallery").TeamPreparedVisualGallery | undefined;
  f.holdPrepared(async value => { gallery = value; entered(); await wait; });
  const pending = f.prepare(page.leaseId), rejected = assert.rejects(pending); await started;
  assert.ok(gallery); gallery.assertCurrent(gallery.handle);
  assert.equal((await f.ipc.call("team.visual_source.close", { ...f.base, leaseId: page.leaseId }, f.guard)).schema, "team-visual-source-close/v1");
  assert.throws(() => gallery!.assertCurrent(gallery!.handle)); release(); await rejected;
  await assert.rejects(f.prepare(page.leaseId)); assert.equal(f.inspections(), 1);
});

test("visual source private mobile capture requires the same session and complete contiguous original reads", async t => {
  const f = fixture(t), page = await f.list(), ready = await f.prepare(page.leaseId);
  const p = { ...f.base, leaseId: page.leaseId, galleryId: ready.galleryId }, capture = f.ipc.capturePrepared(p, f.guard);
  assert.equal(capture.gallery.handle, ready.galleryId); assert.equal(capture.display.runId, id("9")); assert.equal(capture.owner.accountScope, owner.accountScope);
  assert.throws(() => f.ipc.capturePrepared(p, { ...f.guard, identity: {} })); assert.throws(() => capture.assertOriginalsRead());
  await f.ipc.call("team.visual_source.read", { ...p, imageId: "design", offset: 262144 }, f.guard); assert.throws(() => capture.assertOriginalsRead(), "later interval cannot manufacture full coverage");
  let offset: number | null = 0; while (offset !== null) { const r = await f.ipc.call("team.visual_source.read", { ...p, imageId: "design", offset }, f.guard); if (r.schema !== "team-visual-source-read/v1") throw Error("shape"); offset = r.nextOffset; }
  capture.assertOriginalsRead(); assert.equal(f.inspections(), 1); capture.close(); assert.throws(() => capture.assertCurrent()); assert.equal(capture.signal.aborted, true);
});
