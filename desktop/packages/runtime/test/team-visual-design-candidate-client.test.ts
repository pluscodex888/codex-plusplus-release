import { test } from "node:test";
import assert from "node:assert/strict";
import { parse } from "protobufjs";
import { TeamVisualDesignCandidateClient, TeamVisualDesignCandidateHTTPError, type TeamVisualDesignCandidateSource } from "../src/team/team-visual-design-candidate-client";
import { TEAM_VISUAL_DESIGN_MANIFEST_LIMIT, encodeTeamControl, validateTeamControl, type TeamControlRequest, type TeamControlTransport } from "../src/team/team-control-protocol";
import { teamBytesDigest, teamJSONDigest } from "../src/team/team-context-protocol";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";

const id = (letter: string) => letter.repeat(32);
const sha = (letter: string) => letter.repeat(64);
const source: TeamVisualDesignCandidateSource = { runId: id("a"), projectId: id("b"), sessionId: "session", teamId: "7", configSnapshotDigest: sha("c"), clientInstanceId: "client", workspaceId: "workspace", workspaceEpoch: "epoch", inputSnapshotId: id("d"), goalAnchorDigest: sha("e") };
const owner: TeamOwnerScopeSnapshot = { owner: { authority: "https://fixture.invalid", answerUserId: "answer", relayUserId: "1" }, accountScope: "local-owner", generation: 1 };
function manifest() {
  return { schema: "team-visual-design-manifest/v1", scope: { user_id: 1, answer_user_id: "answer", team_id: "7", template_key: "heavy", config_snapshot_digest: source.configSnapshotDigest, project_id: source.projectId, run_id: source.runId, session_id: source.sessionId, client_instance_id: source.clientInstanceId, workspace_id: source.workspaceId, workspace_epoch: source.workspaceEpoch }, baseline_id: "baseline", revision: 1, input_snapshot_id: source.inputSnapshotId, goal_anchor_digest: source.goalAnchorDigest, requirement_ids: ["layout"], images: [{ image_id: "design", artifact_ref: `image-artifact:${id("f")}`, sha256: sha("a"), width_px: 800, height_px: 600 }], states: [{ state_id: "home", page_id: "home", requirement_ids: ["layout"], reference_image_id: "design", environment: { document: { ref: "file:env.json", sha256: sha("b") }, os_build: "Windows 中文 😀", browser_build: "fixture", font_set_sha256: sha("c"), viewport_width: 800, viewport_height: 600, dpr: 1.25, zoom: 0.9, color_profile: "sRGB", locale: "zh-CN", theme: "light" }, data_fixture: { ref: "file:data.json", sha256: sha("d") }, data_layout_contract: { ref: "file:layout.json", sha256: sha("e") }, layer_specification: { ref: "file:layers.json", sha256: sha("f") } }] };
}
const raw = " \r\n" + JSON.stringify(manifest(), null, 2).replace(/\n/g, "\r\n") + "\r\n";
function candidate(text = raw) { const value = JSON.parse(text); return { candidate_id: id("1"), run_id: source.runId, baseline_id: value.baseline_id, revision: value.revision, input_snapshot_id: source.inputSnapshotId, raw_sha256: teamBytesDigest(text), digest: teamJSONDigest(text), proof_state: "requires_trusted_source", manifest_raw: text, created_at: 1790928000 }; }
function fixture() {
  const calls: TeamControlRequest[] = [];
  let current = true;
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => { calls.push(request); return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: candidate() })) }; } };
  const client = new TeamVisualDesignCandidateClient({ transport: () => transport, ownerScope: async () => owner, assertOwnerScope: value => { assert.equal(value, owner); if (!current) throw new Error("owner_stale"); } });
  return { client, calls, transport, revoke: () => { current = false; } };
}

test("visual candidate register/read preserve raw text and existing protobuf selectors", async () => {
  const f = fixture();
  const registered = await f.client.register(source, raw);
  assert.equal(registered.manifest_raw, raw); assert.notEqual(registered.raw_sha256, registered.digest);
  assert.equal(registered.proof_state, "requires_trusted_source"); assert.equal(Object.isFrozen(registered), true);
  assert.deepEqual(await f.client.read(source, registered.candidate_id), registered);
  assert.deepEqual(f.calls.map(row => row.action), ["visual_design_candidate_register", "visual_design_candidate_get"]);
  assert.equal(Buffer.from(f.calls[0].body!).toString("utf8"), raw); assert.equal(f.calls[1].body, undefined);
  const type = parse('syntax="proto3"; message Request { uint32 protocol_version=1; string action=2; string run_id=4; string candidate_id=5; bytes body=6; }').root.lookupType("Request");
  const register = type.toObject(type.decode(encodeTeamControl(f.calls[0])), { bytes: Buffer });
  assert.equal(register.protocolVersion, 1); assert.equal(register.runId, source.runId); assert.equal(register.candidateId, undefined); assert.equal(register.body.toString("utf8"), raw);
  const read = type.toObject(type.decode(encodeTeamControl(f.calls[1])));
  assert.equal(read.runId, source.runId); assert.equal(read.candidateId, registered.candidate_id); assert.equal(read.body, undefined);
});

test("visual candidate controls enforce exact selectors and raw byte budget", () => {
  const register: TeamControlRequest = { action: "visual_design_candidate_register", runId: source.runId, body: Buffer.alloc(TEAM_VISUAL_DESIGN_MANIFEST_LIMIT, 32) };
  validateTeamControl(register);
  for (const extra of [{ body: Buffer.alloc(TEAM_VISUAL_DESIGN_MANIFEST_LIMIT + 1) }, { body: undefined }, { candidateId: id("1") }, { projectId: source.projectId }, { taskId: id("1") }, { artifactId: id("1") }, { contextReceiptId: id("1") }, { bridgeId: "f685c4fe-a8e6-417b-ad17-39e5cf268b91" }, { afterSequence: "1" }, { runId: "" }]) assert.throws(() => validateTeamControl({ ...register, ...extra }));
  const read: TeamControlRequest = { action: "visual_design_candidate_get", runId: source.runId, candidateId: id("1") };
  validateTeamControl(read);
  for (const extra of [{ body: Buffer.from(" ") }, { candidateId: "" }, { projectId: source.projectId }, { taskId: id("1") }, { runId: "" }]) assert.throws(() => validateTeamControl({ ...read, ...extra }));
});

test("visual candidate rejects malformed input or every mismatched trusted identity before dispatch", async t => {
  const mutations: Record<string, (value: ReturnType<typeof manifest>) => void> = {
    owner: value => { value.scope.user_id = 2; }, answer: value => { value.scope.answer_user_id = "other"; }, template: value => { value.scope.template_key = "light"; },
    ...Object.fromEntries(["team_id", "config_snapshot_digest", "project_id", "run_id", "session_id", "client_instance_id", "workspace_id", "workspace_epoch"].map(key => [key, (value: ReturnType<typeof manifest>) => { (value.scope as Record<string, unknown>)[key] = "other"; }])),
    snapshot: value => { value.input_snapshot_id = id("2"); }, goal: value => { value.goal_anchor_digest = sha("2"); }, unsafeRevision: value => { value.revision = 9007199254740992; },
  };
  for (const [name, mutate] of Object.entries(mutations)) await t.test(name, async () => { const f = fixture(), value = manifest(); mutate(value); await assert.rejects(f.client.register(source, JSON.stringify(value)), /invalid/); assert.equal(f.calls.length, 0); });
  for (const [name, text] of Object.entries({ duplicate: raw.replace('"revision": 1', '"revision": 1, "revision": 1'), surrogate: raw.replace("Windows 中文 😀", "Windows \\ud800"), literalSurrogate: raw.replace("Windows 中文 😀", "Windows \ud800"), bom: "\ufeff" + raw, oversized: raw + " ".repeat(65536), wrongTop: raw.replace('"schema":', '"approved": true, "schema":') })) await t.test(name, async () => { const f = fixture(); await assert.rejects(f.client.register(source, text), /invalid/); assert.equal(f.calls.length, 0); });
});

test("visual candidate rejects tampered response, IDs and manufactured approval", async t => {
  const mutations: Record<string, (value: ReturnType<typeof candidate>) => void> = {
    candidate: value => { value.candidate_id = id("2"); }, run: value => { value.run_id = id("2"); }, baseline: value => { value.baseline_id = "other"; }, revision: value => { value.revision = 2; }, snapshot: value => { value.input_snapshot_id = id("2"); }, rawDigest: value => { value.raw_sha256 = sha("2"); }, jcsDigest: value => { value.digest = sha("2"); }, proof: value => { value.proof_state = "approved"; }, time: value => { value.created_at = 0; }, approvedField: value => { (value as unknown as Record<string, unknown>).approved = true; },
    rehashedWrongScope: value => { const altered = manifest(); altered.scope.workspace_epoch = "other"; const text = JSON.stringify(altered); Object.assign(value, candidate(text)); },
    rehashedWrongGoal: value => { const altered = manifest(); altered.goal_anchor_digest = sha("2"); Object.assign(value, candidate(JSON.stringify(altered))); },
  };
  for (const [name, mutate] of Object.entries(mutations)) await t.test(name, async () => { const f = fixture(), value = candidate(); mutate(value); f.transport.teamControl = async () => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data: value })) }); await assert.rejects(f.client.read(source, id("1")), /invalid/); });
  await t.test("register raw normalization", async () => { const f = fixture(); f.transport.teamControl = async () => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data: candidate(JSON.stringify(manifest())) })) }); await assert.rejects(f.client.register(source, raw), /invalid/); });
  for (const [name, body] of Object.entries({ invalidUTF8: Buffer.from([0xff]), duplicate: Buffer.from('{"success":true,"success":true,"data":{}}'), wrongEnvelope: Buffer.from(JSON.stringify({ success: true, data: candidate(), approved: true })) })) await t.test(name, async () => { const f = fixture(); f.transport.teamControl = async () => ({ status: 200, body }); await assert.rejects(f.client.read(source, id("1")), /invalid/); });
});

test("visual candidate owner and cancellation fences cover negotiation, dispatch and return", async t => {
  for (const when of ["before", "negotiation", "return"]) await t.test(when, async () => { const f = fixture(); if (when === "before") f.revoke(); if (when === "negotiation") f.transport.teamContextCapabilities = async () => { f.revoke(); return ["team-context/v1"]; }; if (when === "return") { const call = f.transport.teamControl; f.transport.teamControl = async (...args) => { const response = await call(...args); f.revoke(); return response; }; } await assert.rejects(f.client.register(source, raw), /owner_stale/); assert.equal(f.calls.length, when === "return" ? 1 : 0); });
  for (const when of ["before", "negotiation", "return"]) await t.test(`abort ${when}`, async () => { const f = fixture(), controller = new AbortController(); const abort = () => controller.abort(new Error("canceled")); if (when === "before") abort(); if (when === "negotiation") f.transport.teamContextCapabilities = async () => { abort(); return ["team-context/v1"]; }; if (when === "return") { const call = f.transport.teamControl; f.transport.teamControl = async (...args) => { const response = await call(...args); abort(); return response; }; } await assert.rejects(f.client.register(source, raw, controller.signal), /canceled/); assert.equal(f.calls.length, when === "return" ? 1 : 0); });
});

test("visual candidate snapshots caller identity and keeps historical scope", async () => {
  const f = fixture(), mutable = { ...source };
  f.transport.teamContextCapabilities = async () => { mutable.runId = id("2"); mutable.inputSnapshotId = id("3"); return ["team-context/v1"]; };
  const result = await f.client.read(mutable, id("1"));
  assert.equal(result.input_snapshot_id, source.inputSnapshotId); assert.equal(f.calls[0].runId, source.runId);
});

test("visual candidate authenticated account conversion rejects aliases and out-of-range IDs", async t => {
  for (const relayUserId of ["01", "1e0", "0", "-1", "2147483648", "9007199254740993"]) await t.test(relayUserId, async () => {
    let calls = 0;
    const client = new TeamVisualDesignCandidateClient({ transport: () => { calls++; throw new Error("must not acquire transport"); }, ownerScope: async () => ({ ...owner, owner: { ...owner.owner, relayUserId } }), assertOwnerScope() {} });
    await assert.rejects(client.register(source, raw), /invalid/); assert.equal(calls, 0);
  });
});

test("visual candidate team ID follows NA safe-integer decimal string bounds", async t => {
  for (const teamId of ["1", "9007199254740991"]) await t.test(`accepted ${teamId}`, async () => {
    const f = fixture(), value = manifest(); value.scope.team_id = teamId;
    const text = JSON.stringify(value);
    f.transport.teamControl = async () => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data: candidate(text) })) });
    assert.equal((await f.client.register({ ...source, teamId }, text)).manifest_raw, text);
  });
  for (const teamId of ["0", "01", "1e0", "9007199254740992", "9223372036854775807"]) await t.test(`rejected ${teamId}`, async () => {
    const f = fixture(); await assert.rejects(f.client.register({ ...source, teamId }, raw), /invalid/); assert.equal(f.calls.length, 0);
  });
});

test("visual candidate preserves failed HTTP status/body with no retry or grant", async () => {
  const f = fixture(), body = Buffer.from('{"success":false,"error":{"code":"team_visual_design_conflict","message":"原版本已改变"}}');
  let calls = 0; f.transport.teamControl = async () => { calls++; return { status: 409, body }; };
  await assert.rejects(f.client.register(source, raw), error => { assert.ok(error instanceof TeamVisualDesignCandidateHTTPError); assert.equal(error.status, 409); assert.deepEqual(Buffer.from(error.body), body); return true; });
  assert.equal(calls, 1);
  f.transport.teamContextCapabilities = async () => [];
  await assert.rejects(f.client.read(source, id("1")), /not_negotiated/); assert.equal(calls, 1);
});
