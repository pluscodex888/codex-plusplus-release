import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, readFileSync, writeFileSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import test, { type TestContext } from "node:test";
import { WindowsNativeTeamImageArtifactFile } from "../src/team/team-native-image-artifact-file";
import { resolvePhysicalWorkspace } from "../src/team/team-workspace-lock";
import { teamBytesDigest } from "../src/team/team-context-protocol";

const worker = "D:\\team-scratch\\pc-image-role-20261001\\image-test-worker.exe";
const bytes = Buffer.concat([Buffer.from([137,80,78,71,13,10,26,10]), Buffer.alloc(2 * 1024 * 1024 + 1, 7)]);
function fixture(t: TestContext) {
  const tmp = resolve(process.env.TEMP ?? ""); assert.match(tmp, /^D:\\team-scratch(?:\\|$)/i);
  const root = mkdtempSync(join(tmp, "native-image-")), project = join(root, "project"), proof = join(root, "proof");
  mkdirSync(join(project, "assets"), { recursive: true });
  const physical = resolvePhysicalWorkspace(project), port = new WindowsNativeTeamImageArtifactFile(worker, physical, proof);
  port.assertAvailable();
  t.after(() => { assert.ok(resolve(root).startsWith(tmp + "\\")); rmSync(root, { recursive: true, force: true }); });
  const artifactId = "a".repeat(32), input = { artifactId, commitId: "image-" + artifactId, bytes, sha256: teamBytesDigest(bytes), mimeType: "image/png", writePaths: ["assets"] };
  return { root, project, port, input, signal: new AbortController().signal };
}
test("TS host invokes real worker: complete binary commit/proof/readback and same-ID recovery", async t => {
  const f = fixture(t), planned = f.port.plan(f.input), fact = await f.port.commit(f.input, f.signal, () => {});
  assert.deepEqual(fact, planned); assert.ok(fact.sizeBytes > 2 * 1024 * 1024);
  assert.deepEqual(readFileSync(join(f.project, fact.path)), bytes);
  await f.port.verify(fact, f.signal, () => {});
  assert.deepEqual(await f.port.commit(f.input, f.signal, () => {}), fact);
  writeFileSync(join(f.project, fact.path), Buffer.from("external edit"));
  await assert.rejects(f.port.verify(fact, f.signal, () => {}), /unconfirmed/);
});
test("real worker refuses unrelated file, outside write path and owner revoked at ready", async t => {
  const f = fixture(t), plan = f.port.plan(f.input);
  writeFileSync(join(f.project, plan.path), bytes);
  await assert.rejects(f.port.commit(f.input, f.signal, () => {}), /unconfirmed/);
  await assert.rejects(f.port.commit({ ...f.input, writePaths: ["../outside"] }, f.signal, () => {}), /project_path_invalid/);
  const alternate = { ...f.input, artifactId: "b".repeat(32), commitId: "image-" + "b".repeat(32) }; let checks = 0;
  await assert.rejects(f.port.commit(alternate, f.signal, () => { if (++checks >= 4) throw Error("owner revoked"); }), /owner revoked/);
  assert.throws(() => readFileSync(join(f.project, f.port.plan(alternate).path)), /ENOENT/);
});
