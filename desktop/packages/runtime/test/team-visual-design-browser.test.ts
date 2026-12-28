import assert from "node:assert/strict";
import test from "node:test";
import { mkdirSync, mkdtempSync, writeFileSync, rmSync } from "node:fs";
import { deflateSync } from "node:zlib";
import { resolve, join } from "node:path";
import { TeamVisualDesignBrowser, type TeamVisualDisplaySession } from "../src/team/team-visual-design-browser";
import { encodeTeamControl, validateTeamControl, type TeamControlRequest } from "../src/team/team-control-protocol";
import { resolvePhysicalWorkspace } from "../src/team/team-workspace-lock";
import { nativeTeamVisualGalleryInspector, type TeamVisualGalleryPorts } from "../src/team/team-visual-design-gallery";
import { visualFixture, owner, id } from "./team-visual-design-sources-fixture";

const testTemp = resolve(process.env.CODEX_TEST_TEMP_ROOT ?? "D:\\team-scratch\\runtime-test-temp");
mkdirSync(testTemp, { recursive: true });

function originalPNG(): Buffer {
  const chunk = (type: string, data: Buffer) => {
    const payload = Buffer.concat([Buffer.from(type), data]); let crc = 0xffffffff;
    for (const b of payload) { crc ^= b; for (let i = 0; i < 8; i++) crc = (crc >>> 1) ^ (crc & 1 ? 0xedb88320 : 0); }
    const bytes = Buffer.alloc(data.length + 12); bytes.writeUInt32BE(data.length); payload.copy(bytes, 4); bytes.writeUInt32BE((crc ^ 0xffffffff) >>> 0, bytes.length - 4); return bytes;
  };
  const head = Buffer.alloc(13); head.writeUInt32BE(32); head.writeUInt32BE(24, 4); head[8] = 8; head[9] = 6;
  return Buffer.concat([Buffer.from("89504e470d0a1a0a", "hex"), chunk("IHDR", head), chunk("IDAT", deflateSync(Buffer.alloc(24 * (1 + 32 * 4)))), chunk("IEND", Buffer.alloc(0))]);
}

function fixture() {
  const f = visualFixture();
  const source = { run_id: f.source.runId, project_id: f.source.projectId, session_id: f.source.sessionId, team_id: f.source.teamId,
    config_snapshot_digest: f.source.configSnapshotDigest, client_instance_id: f.source.clientInstanceId, workspace_id: f.source.workspaceId,
    workspace_epoch: f.source.workspaceEpoch, input_snapshot_id: f.source.inputSnapshotId, goal_anchor_digest: f.source.goalAnchorDigest };
  const item = { candidate_id: f.candidate.candidate_id, baseline_id: f.candidate.baseline_id, revision: f.candidate.revision,
    created_at: f.candidate.created_at, raw_sha256: f.candidate.raw_sha256, digest: f.candidate.digest, source };
  const display: TeamVisualDisplaySession = { runId: id("9"), projectId: f.source.projectId, teamId: f.source.teamId,
    threadId: "current-thread", workspaceId: f.source.workspaceId, workspaceEpoch: f.source.workspaceEpoch, clientInstanceId: "current-client" };
  let valid = true;
  const abort = new AbortController(), calls: TeamControlRequest[] = [];
  const ports = { display, owner, physical: { canonicalRoot: "D:\\team-scratch", physicalId: "unused" }, signal: abort.signal,
    assertCurrent: () => { if (!valid) throw Error("stale_run"); }, inspect: (async () => { throw Error("unexpected_inspection"); }) as TeamVisualGalleryPorts["inspect"],
    transport: { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async (request: TeamControlRequest) => {
      calls.push(request);
      const data = request.action === "visual_design_candidates_list" ? { candidates: [item], next_candidate_id: "" }
        : request.action === "visual_design_candidate_get" ? f.candidate : f.sources;
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) };
    } } };
  return { f, item, ports, calls, abort, revoke: () => { valid = false; }, browser: () => new TeamVisualDesignBrowser(ports) };
}
test("visual list uses current run and retains historical candidate identity", async () => {
  const f = fixture(), browser = f.browser(), page = await browser.readPage();
  assert.equal(f.calls[0].action, "visual_design_candidates_list"); assert.equal(f.calls[0].runId, id("9"));
  assert.equal(f.calls[0].body, undefined); assert.ok(encodeTeamControl(f.calls[0]).length > 0);
  assert.deepEqual(page.candidates[0].source, f.f.source);
  assert.notEqual(page.candidates[0].source.sessionId, browser.display.threadId);
  assert.equal(Object.isFrozen(page.candidates[0].source), true);
  await assert.rejects(browser.prepare(id("2")), /selection_stale/); assert.equal(f.calls.length, 1);
});
test("visual list strictly permits only run and optional candidate cursor", () => {
  const base: TeamControlRequest = { action: "visual_design_candidates_list", runId: id("a") };
  validateTeamControl(base); validateTeamControl({ ...base, candidateId: id("b") });
  for (const extra of [{ runId: undefined }, { body: Buffer.from("{}") }, { projectId: id("a") }, { taskId: id("a") },
    { candidateId: "../../other" }, { artifactId: id("a") }, { contextReceiptId: id("a") }, { afterSequence: "1" }, { bridgeId: "fake" }]) {
    assert.throws(() => validateTeamControl({ ...base, ...extra }));
  }
});
test("visual list rejects foreign scope, malformed pages and inflated budget", async t => {
  const changes: Array<[string, (data: any) => void]> = [
    ["project", d => { d.candidates[0].source.project_id = id("e"); }],
    ["team", d => { d.candidates[0].source.team_id = "8"; }],
    ["epoch", d => { d.candidates[0].source.workspace_epoch = "other"; }],
    ["workspace", d => { d.candidates[0].source.workspace_id = "other"; }],
    ["unknown", d => { d.candidates[0].trusted = true; }], ["missing", d => { delete d.candidates[0].digest; }],
    ["duplicate", d => { d.candidates.push(d.candidates[0]); }], ["too_many", d => { d.candidates = Array(21).fill(d.candidates[0]); }],
    ["bad_cursor", d => { d.next_candidate_id = id("a"); }], ["empty_cursor_page", d => { d.candidates = []; d.next_candidate_id = id("a"); }],
    ["bad_revision", d => { d.candidates[0].revision = 1.5; }], ["unsafe_team", d => { d.candidates[0].source.team_id = "9999999999999999"; }],
  ];
  for (const [name, mutate] of changes) await t.test(name, async () => {
    const f = fixture(); f.ports.transport.teamControl = async () => { const data = { candidates: [structuredClone(f.item)], next_candidate_id: "" }; mutate(data); return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) }; };
    await assert.rejects(f.browser().readPage());
  });
  const f = fixture(); f.ports.transport.teamControl = async () => ({ status: 200, body: Buffer.alloc(128 * 1024 + 1, 32) });
  await assert.rejects(f.browser().readPage(), /directory_invalid/);
});
test("visual paging is bounded and stale menus cannot select prior pages", async () => {
  const f = fixture(), rows = Array.from({ length: 21 }, (_, i) => ({ ...f.item, candidate_id: (30 - i).toString(16).padStart(32, "0") }));
  f.ports.transport.teamControl = async request => {
    f.calls.push(request);
    const data = request.candidateId ? { candidates: rows.slice(20), next_candidate_id: "" }
      : { candidates: rows.slice(0, 20), next_candidate_id: rows[19].candidate_id };
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) };
  };
  const browser = f.browser(), first = await browser.readPage();
  await assert.rejects(browser.readPage(id("f")), /directory_invalid/);
  const next = await browser.readPage(first.nextCandidateId);
  assert.equal(next.candidates.length, 1); assert.equal(f.calls[1].candidateId, rows[19].candidate_id);
  await assert.rejects(browser.prepare(first.candidates[0].candidateId), /selection_stale/);
  // A repeated earlier row across a cursor boundary is also rejected.
  await browser.readPage();
  f.ports.transport.teamControl = async () => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data: { candidates: [rows[0]], next_candidate_id: "" } })) });
  await assert.rejects(browser.readPage(first.nextCandidateId), /directory_invalid/);
});
test("revocation across awaits, transport errors and changed candidate fail closed", async t => {
  for (const kind of ["capability", "reply", "cancel", "candidate", "http"]) await t.test(kind, async () => {
    const f = fixture(), browser = f.browser();
    if (kind === "capability") f.ports.transport.teamContextCapabilities = async () => { f.revoke(); return ["team-context/v1"]; };
    if (kind === "reply") { const send = f.ports.transport.teamControl; f.ports.transport.teamControl = async r => { const result = await send(r); f.revoke(); return result; }; }
    if (kind === "cancel") f.abort.abort(Error("stopped"));
    if (kind === "http") f.ports.transport.teamControl = async () => ({ status: 503, body: Buffer.from("original error") });
    if (kind === "candidate") { await browser.readPage(); Object.assign(f.f.candidate, { digest: "f".repeat(64) }); await assert.rejects(browser.prepare(f.item.candidate_id)); assert.equal(f.calls.length, 2); }
    else await assert.rejects(browser.readPage());
    if (kind === "capability" || kind === "cancel") assert.equal(f.calls.length, 0);
  });
});
test("current display reads historical candidate and actual original via existing Worker", async t => {
  const temp = testTemp; assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "visual-browser-")); t.after(() => rmSync(root, { recursive: true, force: true }));
  const png = originalPNG();
  // Synthetic original bytes are independently checked by the real decoder.
  const f = fixture(), width = png.readUInt32BE(16), height = png.readUInt32BE(20), actual = visualFixture(Buffer.from(png), width, height);
  Object.assign(f.f, actual);
  Object.assign(f.item, { raw_sha256: actual.candidate.raw_sha256, digest: actual.candidate.digest });
  mkdirSync(join(root, "assets")); writeFileSync(join(root, "assets", "design.png"), png);
  f.ports.physical = resolvePhysicalWorkspace(root);
  f.ports.inspect = nativeTeamVisualGalleryInspector("D:/team-scratch/team-fixed-write-win-20261002/fixed-write-worker.exe", f.ports.physical, join(root, "proof"));
  const browser = f.browser(); await browser.readPage(); const gallery = await browser.prepare(f.item.candidate_id);
  try {
    assert.deepEqual(gallery.readImage(gallery.handle, "design").bytes, png);
    assert.equal(gallery.sources.scope.session_id, "session"); assert.equal(browser.display.threadId, "current-thread");
    assert.deepEqual(f.calls.map(r => [r.action, r.runId]), [["visual_design_candidates_list", id("9")], ["visual_design_candidate_get", id("a")], ["visual_design_candidate_sources_get", id("a")]]);
    f.revoke(); assert.throws(() => gallery.readImage(gallery.handle, "design"), /stale_run/);
  } finally { gallery.dispose(); }
});
