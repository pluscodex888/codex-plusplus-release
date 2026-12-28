import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { TeamVisualDesignSourcesClient } from "../src/team/team-visual-design-sources-client";
import { validateTeamControl, type TeamControlTransport, type TeamControlRequest } from "../src/team/team-control-protocol";
import { visualFixture, rehash, owner, id, sha } from "./team-visual-design-sources-fixture";
function setup() {
  const f = visualFixture(), calls: TeamControlRequest[] = [];
  let valid = true;
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => { calls.push(request); return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: f.sources })) }; } };
  const client = new TeamVisualDesignSourcesClient({ transport: () => transport, ownerScope: async () => owner, assertOwnerScope: current => { assert.equal(current, owner); if (!valid) throw Error("owner_stale"); } });
  return { ...f, calls, transport, client, revoke() { valid = false; } };
}
test("sources exact read preserves original candidate and historical producer tuple", async () => {
  const f = setup(), result = await f.client.read(f.source, f.candidate);
  assert.deepEqual(result, f.sources); assert.ok(Object.isFrozen(result.images[0].producer));
  assert.deepEqual(f.calls, [{ action: "visual_design_candidate_sources_get", runId: f.source.runId, candidateId: f.candidate.candidate_id, body: undefined }]);
  validateTeamControl(f.calls[0]);
  for (const extra of [{ body: Buffer.from("{}") }, { runId: "" }, { candidateId: "" }, { projectId: id("3") }, { taskId: id("3") }, { artifactId: id("3") }, { afterSequence: "1" }]) assert.throws(() => validateTeamControl({ ...f.calls[0], ...extra }));
});
test("sources accepts each strict producer union and rejects cross-kind fields", async t => {
  for (const kind of ["images", "crop", "local_inspection"]) await t.test(kind, async () => {
    const f = setup(), row = f.sources.images[0] as any;
    if (kind === "images") {
      delete row.producer.operation_id; delete row.producer.request_digest; delete row.producer.result_digest;
      Object.assign(row.producer, { kind, model_step_id: id("9"), response_digest: sha("9"), source_kind: "base64", source_digest: row.sha256, local_commit_id: "image-commit" });
      row.artifact_ref = `image-artifact:${id("9")}`; rehash(f, m => { m.images[0].artifact_ref = row.artifact_ref; });
    } else row.producer.kind = kind;
    assert.equal((await f.client.read(f.source, f.candidate)).images[0].producer.kind, kind);
    row.producer[kind === "images" ? "operation_id" : "model_step_id"] = "";
    await assert.rejects(f.client.read(f.source, f.candidate), /invalid/);
  });
});
test("sources rejects corrupt identity, omission, order, bytes, path and producer fields", async t => {
  const changes: Record<string, (f: ReturnType<typeof setup>) => void> = {
    candidate: f => (f.sources as any).candidate_id = id("9"), raw: f => (f.sources as any).manifest_raw_sha256 = sha("9"), digest: f => (f.sources as any).manifest_digest = sha("9"),
    snapshot: f => (f.sources as any).input_snapshot_id = id("9"), goal: f => (f.sources as any).goal_anchor_digest = sha("9"), owner: f => (f.sources.scope as any).user_id = 2,
    missing: f => (f.sources as any).images = [], image: f => (f.sources.images[0] as any).image_id = "other", imageSHA: f => (f.sources.images[0] as any).sha256 = sha("a"),
    width: f => (f.sources.images[0] as any).expected_width_px = 801, size: f => (f.sources.images[0] as any).size_bytes = 0,
    path: f => (f.sources.images[0] as any).path = "../other.png", ref: f => (f.sources.images[0] as any).artifact_ref = `artifact:${id("9")}:assets/design.png`,
    mime: f => (f.sources.images[0] as any).mime_type = "image/svg+xml", unsafe: f => (f.sources.images[0].producer as any).plan_version = 9007199254740992,
    producerKind: f => (f.sources.images[0].producer as any).kind = "unknown", producerSHA: f => (f.sources.images[0].producer as any).result_digest = "bad",
    missingTuple: f => delete (f.sources.images[0].producer as any).grant_id, injectedApproval: f => (f.sources as any).approved = true,
    candidateProof: f => (f.candidate as any).proof_state = "approved", candidateRaw: f => (f.candidate as any).manifest_raw += " ",
  };
  for (const [name, change] of Object.entries(changes)) await t.test(name, async () => { const f = setup(); change(f); await assert.rejects(f.client.read(f.source, f.candidate)); });
  await t.test("image order", async () => { const f = setup(); const other = { ...f.sources.images[0], image_id: "second" }; (f.sources as any).images.push(other); rehash(f, m => m.images.push({ ...m.images[0], image_id: "second" })); (f.sources as any).images.reverse(); await assert.rejects(f.client.read(f.source, f.candidate), /invalid/); });
});
test("sources owner cancellation and freeze fences span every await", async t => {
  for (const mode of ["owner", "abort"]) for (const moment of ["before", "negotiate", "response"]) await t.test(`${mode} ${moment}`, async () => {
    const f = setup(), abort = new AbortController(), change = () => mode === "owner" ? f.revoke() : abort.abort(Error("canceled"));
    if (moment === "before") change();
    if (moment === "negotiate") f.transport.teamContextCapabilities = async () => { change(); return ["team-context/v1"]; };
    if (moment === "response") { const call = f.transport.teamControl; f.transport.teamControl = async (...args) => { const result = await call(...args); change(); return result; }; }
    await assert.rejects(f.client.read(f.source, f.candidate, abort.signal), /owner_stale|canceled/); assert.equal(f.calls.length, moment === "response" ? 1 : 0);
  });
  const f = setup(); f.transport.teamContextCapabilities = async () => { (f.source as any).runId = id("9"); (f.candidate as any).candidate_id = id("9"); return ["team-context/v1"]; };
  assert.equal((await f.client.read(f.source, f.candidate)).candidate_id, id("1"));
});
test("sources rejects duplicate keys fractional integer tokens invalid UTF8 and preserves HTTP errors", async t => {
  for (const [name, body] of Object.entries({ duplicate: Buffer.from('{"success":true,"success":true,"data":{}}'), utf8: Buffer.from([255]), fractional: Buffer.from(JSON.stringify({ success: true, data: setup().sources }).replace('"plan_version":2', '"plan_version":2.00000000000000000001')) })) await t.test(name, async () => { const f = setup(); f.transport.teamControl = async () => ({ status: 200, body }); await assert.rejects(f.client.read(f.source, f.candidate)); });
  const f = setup(); let calls = 0; f.transport.teamControl = async () => { calls++; return { status: 409, body: Buffer.from("original failure") }; };
  await assert.rejects(f.client.read(f.source, f.candidate), (error: any) => error.status === 409 && Buffer.from(error.body).toString() === "original failure"); assert.equal(calls, 1);
});
test("sources consumes exact service golden projections for all three producer kinds", async () => {
  for (const name of ["sources-crop-local-inspection.json", "sources-images.json"]) {
    const data = JSON.parse(readFileSync(`packages/runtime/test/fixtures/team-visual-sources/${name}`, "utf8"));
    const manifest = JSON.parse(data.candidate.manifest_raw), s = manifest.scope;
    const f = setup();
    const actualOwner = { ...owner, owner: { ...owner.owner, answerUserId: s.answer_user_id, relayUserId: String(s.user_id) } };
    const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async () => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data: data.sources })) }) };
    const client = new TeamVisualDesignSourcesClient({ transport: () => transport, ownerScope: async () => actualOwner, assertOwnerScope: current => assert.equal(current, actualOwner) });
    const result = await client.read({ ...f.source, runId: s.run_id, projectId: s.project_id, sessionId: s.session_id, teamId: s.team_id, configSnapshotDigest: s.config_snapshot_digest,
      clientInstanceId: s.client_instance_id, workspaceId: s.workspace_id, workspaceEpoch: s.workspace_epoch, inputSnapshotId: manifest.input_snapshot_id, goalAnchorDigest: manifest.goal_anchor_digest }, data.candidate);
    assert.deepEqual(result, data.sources);
  }
});
