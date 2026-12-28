import assert from "node:assert/strict";
import test from "node:test";
import { createPublicKey, generateKeyPairSync, verify } from "node:crypto";
import { existingTeamVisualDisplayIdentity } from "../src/team/team-visual-display-identity";
import { observeTeamVisualDisplay } from "../src/team/team-visual-display-reporting";
import type { TeamVisualDisplayRecord } from "../src/team/team-visual-design-window";
import type { TeamVisualDisplayReceipt } from "../src/team/team-visual-display-client";
import { visualFixture, owner } from "./team-visual-design-sources-fixture";

const message = () => Buffer.from("team-visual-display-event/v1\n" + "b".repeat(64));
const key = () => generateKeyPairSync("ed25519").privateKey.export({ format: "pem", type: "pkcs8" }) as string;
test("display signer uses the existing Ed25519 identity, rereads it and clears key buffers", async () => {
  const pem = key(), reads: Buffer[] = []; let checks = 0;
  const identity = existingTeamVisualDisplayIdentity({ assertHost() { checks++; }, readExistingKey() {
    const bytes = Buffer.from(pem); reads.push(bytes); return bytes;
  } });
  let observations = 0;
  const signature = await identity.sign(message(), () => { observations++; });
  assert.equal(signature.length, 64); assert.equal(Buffer.from(identity.devicePublicKey, "base64").length, 32);
  const publicKey = createPublicKey({ key: Buffer.concat([Buffer.from("302a300506032b6570032100", "hex"), Buffer.from(identity.devicePublicKey, "base64")]), format: "der", type: "spki" });
  assert.equal(verify(null, message(), publicKey, signature), true);
  assert.equal(verify(null, Buffer.from("another-domain"), publicKey, signature), false);
  assert.equal(reads.length, 2); assert.ok(reads.every(bytes => bytes.every(byte => byte === 0)));
  assert.ok(checks >= 4); assert.equal(observations, 3);
});
test("display signer refuses missing keys, different domains, rotated identities and stale observation", async t => {
  await t.test("missing identity is not created", () => assert.throws(() => existingTeamVisualDisplayIdentity({
    assertHost() {}, readExistingKey() { throw Object.assign(Error("ENOENT"), { code: "ENOENT" }); },
  }), /ENOENT/));
  await t.test("wrong key type is rejected and cleared", () => {
    const bytes = Buffer.from(generateKeyPairSync("ec", { namedCurve: "prime256v1" }).privateKey.export({ format: "pem", type: "pkcs8" }) as string);
    assert.throws(() => existingTeamVisualDisplayIdentity({ assertHost() {}, readExistingKey: () => bytes }), /identity_invalid/);
    assert.ok(bytes.every(byte => byte === 0));
  });
  await t.test("dedicated signing domain", async () => {
    const pem = key(), identity = existingTeamVisualDisplayIdentity({ assertHost() {}, readExistingKey: () => Buffer.from(pem) });
    for (const value of [Buffer.from("team-visual-decision/v1\n" + "b".repeat(64)), Buffer.concat([message(), Buffer.from("\n")]), Buffer.from(message().map(b => b | 128))])
      await assert.rejects(identity.sign(value, () => {}), /signing_domain_invalid/);
  });
  await t.test("rotation between begin and sign", async () => {
    let pem = key(); const identity = existingTeamVisualDisplayIdentity({ assertHost() {}, readExistingKey: () => Buffer.from(pem) });
    pem = key(); await assert.rejects(identity.sign(message(), () => {}), /identity_changed/);
  });
  await t.test("observation invalidated during identity read", async () => {
    const pem = key(); let reads = 0, valid = true;
    const identity = existingTeamVisualDisplayIdentity({ assertHost() {}, readExistingKey() { if (++reads === 2) valid = false; return Buffer.from(pem); } });
    await assert.rejects(identity.sign(message(), () => { if (!valid) throw Error("native_observation_stale"); }), /native_observation_stale/);
  });
});

function nativeFixture() {
  const f = visualFixture();
  const images = ["a", "b"].map(imageId => ({ imageId, sha256: f.sources.images[0].sha256,
    mimeType: "image/png", width: 800, height: 600 }));
  const presented = images.map(image => ({ imageId: image.imageId, sha256: image.sha256, width: image.width,
    height: image.height, displayEventId: "event-" + image.imageId, generation: 1, presentedAt: "2026-10-02T10:00:00.000Z" }));
  let record: TeamVisualDisplayRecord = { schema: "team-visual-gallery-display/v1", capability: "display_only", approval: "not_approved",
    displayId: "host-presentation", galleryHandle: "host-gallery", candidateId: f.candidate.candidate_id, rawSHA256: f.candidate.raw_sha256,
    digest: f.candidate.digest, scope: f.sources.scope, owner: { accountScope: owner.accountScope, generation: owner.generation },
    parentWindowId: 1, parentWebContentsId: 1, windowId: 2, webContentsId: 2, currentImageId: "a", nativeSelections: [], selectionCount: 0,
    selectionsTruncated: false, status: "display_ready", displayGeneration: 1, images, presentedImages: presented.slice(0, 1) };
  let listener: ((value: TeamVisualDisplayRecord) => void) | undefined, close!: () => void;
  const viewer = { closed: new Promise<void>(r => close = r), observe(callback: (value: TeamVisualDisplayRecord) => void) {
    listener = callback; callback(structuredClone(record)); return () => { listener = undefined; };
  }, assertObservationCurrent(value: TeamVisualDisplayRecord) { assert.equal(record.status, "display_ready"); assert.deepEqual(value, record); } };
  return { viewer, close, emit(change: Partial<TeamVisualDisplayRecord>) { record = { ...record, ...change }; listener?.(structuredClone(record)); },
    full() { record = { ...record, presentedImages: presented }; listener?.(structuredClone(record)); } };
}
const receipt = { display_receipt_id: "historical-display-only" } as TeamVisualDisplayReceipt;
test("native reporting waits for every image, attempts once and preserves committed display receipts", async () => {
  const f = nativeFixture(); let calls = 0, invalidated = 0, disposed = 0; const reports: unknown[] = [];
  observeTeamVisualDisplay(f.viewer, { async record() { calls++; return receipt; }, invalidateObservation() { invalidated++; }, dispose() { disposed++; } }, r => reports.push(r));
  assert.equal(calls, 0); f.full(); await Promise.resolve();
  assert.equal(calls, 1); assert.deepEqual(reports, [{ receipt }]);
  f.emit({ status: "suspended", displayGeneration: 2 }); assert.equal(invalidated, 1);
  f.emit({ status: "display_ready" }); f.full(); assert.equal(calls, 1);
  assert.deepEqual(reports, [{ receipt }], "blur does not claim a committed receipt was rolled back");
  f.close(); await Promise.resolve(); assert.equal(disposed, 1);
});
test("blur aborts an in-flight report without looping or closing the read-only viewer", async () => {
  const f = nativeFixture(); let reject!: (e: Error) => void, calls = 0, disposed = 0; const reports: unknown[] = [];
  const stop = observeTeamVisualDisplay(f.viewer, { record() { calls++; return new Promise<TeamVisualDisplayReceipt>((_, r) => reject = r); },
    invalidateObservation() { reject(Error("native_display_canceled")); }, dispose() { disposed++; } }, r => reports.push(r));
  f.full(); f.emit({ status: "suspended", displayGeneration: 2, presentedImages: [] }); await Promise.resolve();
  assert.equal(calls, 1); assert.match(String((reports[0] as { error: unknown }).error), /native_display_canceled/);
  f.emit({ status: "display_ready" }); f.full(); assert.equal(calls, 1);
  assert.equal(disposed, 0); stop(); f.close(); await Promise.resolve(); assert.equal(disposed, 1);
});
