import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { mkdtempSync, mkdirSync, writeFileSync, renameSync, rmSync, symlinkSync, readFileSync } from "node:fs";
import { resolve, join } from "node:path";
import { deflateSync } from "node:zlib";
import { TeamPreparedVisualGallery, nativeTeamVisualGalleryInspector, type TeamVisualGalleryPorts } from "../src/team/team-visual-design-gallery";
import { resolvePhysicalWorkspace } from "../src/team/team-workspace-lock";
import { visualFixture, rehash, owner } from "./team-visual-design-sources-fixture";
const worker = "D:/team-scratch/team-fixed-write-win-20261002/fixed-write-worker.exe";
function crc(bytes: Buffer) { let n = 0xffffffff; for (const b of bytes) { n ^= b; for (let i = 0; i < 8; i++) n = (n >>> 1) ^ (n & 1 ? 0xedb88320 : 0); } return (n ^ 0xffffffff) >>> 0; }
function png(width = 300, height = 2, headerOnly = false) {
  const chunk = (type: string, data: Buffer) => { const all = Buffer.concat([Buffer.from(type), data]), out = Buffer.alloc(data.length + 12); out.writeUInt32BE(data.length); all.copy(out, 4); out.writeUInt32BE(crc(all), out.length - 4); return out; };
  const head = Buffer.alloc(13); head.writeUInt32BE(width); head.writeUInt32BE(height, 4); head[8] = 8; head[9] = 6;
  return Buffer.concat([Buffer.from("89504e470d0a1a0a", "hex"), chunk("IHDR", head), chunk("IDAT", headerOnly ? Buffer.alloc(0) : deflateSync(Buffer.alloc(height * (1 + width * 4), 0))), chunk("IEND", Buffer.alloc(0))]);
}
function setup(t: TestContext, bytes = png(), width = 300, height = 2) {
  const temp = resolve(process.env.TEMP ?? ""); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "visual-gallery-")), project = join(root, "project"); mkdirSync(join(project, "assets"), { recursive: true });
  const f = visualFixture(bytes, width, height), path = join(project, "assets/design.png"); writeFileSync(path, bytes);
  const physical = resolvePhysicalWorkspace(project), abort = new AbortController(); let valid = true, epoch = true, inspectCalls = 0;
  const ports: TeamVisualGalleryPorts = { ownerScope: async () => owner, assertOwnerScope: current => { assert.equal(current, owner); if (!valid) throw Error("owner_stale"); },
    assertContext: source => { if (!epoch || source.workspaceEpoch !== "epoch") throw Error("epoch_stale"); },
    inspect: async image => { inspectCalls++; return { success: true, contentItems: [], operationFacts: { schema: "team-image-operation/v1", operation: "inspect_image", source: { path: image.path, sha256: image.sha256, size_bytes: image.size_bytes, mime_type: image.mime_type, width: image.expected_width_px, height: image.expected_height_px } } }; } };
  const handles: TeamPreparedVisualGallery[] = [];
  const prepare = async () => { const gallery = await TeamPreparedVisualGallery.prepare({ ...f, physical, signal: abort.signal, ports }); handles.push(gallery); return gallery; };
  t.after(() => { handles.forEach(v => v.dispose()); assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { ...f, root, project, path, physical, abort, ports, prepare, inspectCalls: () => inspectCalls, revoke: () => { valid = false; }, restore: () => { valid = true; }, epoch: () => { epoch = false; } };
}
test("prepared gallery retains full original bytes and copy mutation cannot change stored bytes", async t => {
  const f = setup(t), gallery = await f.prepare(), read = gallery.readImage(gallery.handle, "design");
  assert.deepEqual(read.bytes, f.bytes); assert.equal(read.width, 300); assert.equal(read.height, 2);
  read.bytes.fill(255); assert.deepEqual(gallery.readImage(gallery.handle, "design").bytes, f.bytes);
  assert.equal(gallery.candidate.proof_state, "requires_trusted_source"); assert.equal(f.inspectCalls(), 1);
});
test("prepared gallery latches first owner epoch abort handle and file replacement failure", async t => {
  for (const kind of ["owner", "epoch", "abort", "handle", "replace", "edit", "ancestor", "root"]) await t.test(kind, async child => {
    const f = setup(child), gallery = await f.prepare();
    if (kind === "owner") f.revoke(); if (kind === "epoch") f.epoch(); if (kind === "abort") f.abort.abort(Error("canceled"));
    if (kind === "replace") { renameSync(f.path, f.path + ".old"); writeFileSync(f.path, f.bytes); }
    if (kind === "edit") writeFileSync(f.path, Buffer.from(f.bytes).fill(1));
    if (kind === "ancestor") { renameSync(join(f.project, "assets"), join(f.project, "old-assets")); mkdirSync(join(f.project, "assets")); writeFileSync(f.path, f.bytes); }
    if (kind === "root") { renameSync(f.project, f.project + "-old"); mkdirSync(join(f.project, "assets"), { recursive: true }); writeFileSync(f.path, f.bytes); }
    let first: unknown; try { gallery.readImage(kind === "handle" ? "wrong" : gallery.handle, "design"); assert.fail("must reject"); } catch (error) { first = error; }
    f.restore(); assert.throws(() => gallery.readImage(gallery.handle, "design"), error => error === first);
  });
});
test("prepare rejects changed source and decoder result, never returns partial gallery", async t => {
  for (const kind of ["sha", "size", "width", "mime", "failed", "owner", "epoch", "abort", "replace"]) await t.test(kind, async child => {
    const f = setup(child), inspect = f.ports.inspect;
    f.ports.inspect = async (...args) => { const result = await inspect(...args), facts = result.operationFacts as any;
      if (kind === "sha") facts.source.sha256 = "0".repeat(64); if (kind === "size") facts.source.size_bytes++; if (kind === "width") facts.source.width++; if (kind === "mime") facts.source.mime_type = "image/jpeg";
      if (kind === "failed") result.success = false; if (kind === "owner") f.revoke(); if (kind === "epoch") f.epoch(); if (kind === "abort") f.abort.abort(Error("canceled"));
      if (kind === "replace") { renameSync(f.path, f.path + ".old"); writeFileSync(f.path, f.bytes); } return result; };
    await assert.rejects(f.prepare());
  });
});
test("compressed giant dimensions and total gallery byte budget reject before inspector", async t => {
  const giant = setup(t, png(8192, 8192, true), 8192, 8192); await assert.rejects(giant.prepare(), /budget_exceeded/); assert.equal(giant.inspectCalls(), 0);
  const total = setup(t), rows = total.sources.images as any[]; rows[0].size_bytes = 64 * 1024 * 1024;
  rows.push({ ...rows[0], image_id: "other", size_bytes: 1 }); rehash(total, m => m.images.push({ ...m.images[0], image_id: "other" }));
  await assert.rejects(total.prepare(), /budget_exceeded/); assert.equal(total.inspectCalls(), 0);
});
test("external symlink image cannot escape pinned physical workspace", async t => {
  const f = setup(t); renameSync(f.path, join(f.root, "external.png")); symlinkSync(join(f.root, "external.png"), f.path, "file");
  await assert.rejects(f.prepare(), /path_escaped/); assert.equal(f.inspectCalls(), 0);
});
test("actual existing fixed Worker decodes original PNG larger than its preview without rebuilding", async t => {
  const f = setup(t); f.ports.inspect = nativeTeamVisualGalleryInspector(worker, f.physical, join(f.root, "proof"));
  const gallery = await f.prepare(), original = gallery.readImage(gallery.handle, "design");
  assert.equal(original.width, 300); assert.equal(original.bytes.readUInt32BE(16), 300); assert.deepEqual(original.bytes, f.bytes);
});
test("actual fixed Worker refuses forged small metadata for giant compressed PNG and invalid input", async t => {
  for (const bytes of [png(8192, 8192, true), Buffer.from("not an image")]) {
    const f = setup(t, bytes); f.ports.inspect = nativeTeamVisualGalleryInspector(worker, f.physical, join(f.root, "proof")); await assert.rejects(f.prepare(), /inspection_mismatch/);
  }
});
test("actual fixed Worker decodes original user JPEG without AI generation or preview substitution", async t => {
  const bytes = readFileSync("packages/runtime/test/fixtures/team-visual-sources/original-300x2.jpg"), f = setup(t, bytes);
  // Source path extension is not used to guess the decoded MIME type.
  (f.sources.images[0] as any).mime_type = "image/jpeg";
  f.ports.inspect = nativeTeamVisualGalleryInspector(worker, f.physical, join(f.root, "proof"));
  const gallery = await f.prepare(), original = gallery.readImage(gallery.handle, "design");
  assert.equal(original.mimeType, "image/jpeg"); assert.equal(original.width, 300); assert.deepEqual(original.bytes, bytes);
});
test("gallery snapshots context and projection before owner await and rejects changed input owner", async t => {
  const f = setup(t), originalSource = { ...f.source }; f.ports.ownerScope = async () => { (f.source as any).workspaceEpoch = "mutated"; (f.sources.images[0] as any).path = "mutated.png"; return owner; };
  f.ports.assertContext = current => assert.deepEqual(current, originalSource);
  const gallery = await f.prepare(); assert.deepEqual(gallery.readImage(gallery.handle, "design").bytes, f.bytes);
  const other = setup(t); other.ports.ownerScope = async () => ({ ...owner, owner: { ...owner.owner, relayUserId: "2" } }); other.ports.assertOwnerScope = () => {};
  await assert.rejects(other.prepare(), /candidate_invalid/); assert.equal(other.inspectCalls(), 0);
});
