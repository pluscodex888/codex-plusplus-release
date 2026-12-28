import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { generateKeyPairSync, sign, verify, createPublicKey, randomUUID } from "node:crypto";
import { mkdtempSync, mkdirSync, readFileSync, writeFileSync, renameSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { TeamVisualMobileDisplayClient, type TeamVisualMobileDisplayClientPorts } from "../src/team/team-visual-mobile-display-client";
import { TeamPreparedVisualGallery, TeamVisualMetadataGallery } from "../src/team/team-visual-design-gallery";
import { resolvePhysicalWorkspace } from "../src/team/team-workspace-lock";
import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import type { TeamControlRequest, TeamControlResponse } from "../src/team/team-control-protocol";
import type { TeamVisualMobileDisplayRecord } from "../src/team/team-visual-mobile-display-client";
import { TeamVisualMobileIPC, validateTeamVisualMobileParams } from "../src/team/team-visual-mobile-ipc";
import type { TeamVisualMobileSourceCapture } from "../src/team/team-visual-source-ipc";
import { visualFixture, rehash, owner, id, sha } from "./team-visual-design-sources-fixture";

// These fixtures exercise a Host consumer and real Node Ed25519, not Electron
// rendering, a real person, gateway device authentication or user approval.
const envelope = (data: unknown): TeamControlResponse => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) });
const instant = 1790927216000;
type GalleryInput = Parameters<typeof TeamPreparedVisualGallery.prepare>[0];
type GalleryFactory<Gallery> = (input: GalleryInput) => Promise<Gallery>;
async function setup<Gallery extends TeamPreparedVisualGallery | TeamVisualMetadataGallery = TeamPreparedVisualGallery>(t: TestContext,
  createGallery: GalleryFactory<Gallery> = TeamPreparedVisualGallery.prepare as GalleryFactory<Gallery>) {
  const temp = resolve(process.env.TEMP ?? ""); assert.match(temp, /^[DG]:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "visual-display-")); mkdirSync(join(root, "assets"));
  const f = visualFixture(), path = join(root, "assets/design.png"); writeFileSync(path, f.bytes);
  const second = { ...f.sources.images[0], image_id: "other", artifact_ref: `artifact:${id("f")}:assets/other.png`, path: "assets/other.png" };
  writeFileSync(join(root, "assets/other.png"), f.bytes);
  (f.sources.images as any[]).push(second);
  rehash(f, m => { m.images.push({ ...m.images[0], image_id: "other", artifact_ref: second.artifact_ref });
    m.requirement_ids = ["layout", "error"]; m.states = [{ state_id: "default", requirement_ids: ["layout"] }, { state_id: "error", requirement_ids: ["error", "layout"] }]; });
  const abort = new AbortController(); let validOwner = true, validSession = true, focused = true, originalsRead = true, now = instant;
  let inspections = 0, inspectionFailure: "none" | "known" | "unknown" = "none";
  const gallery = await createGallery({ ...f, physical: resolvePhysicalWorkspace(root), signal: abort.signal, ports: {
    ownerScope: async () => owner, assertOwnerScope: () => { if (!validOwner) throw Error("owner_changed"); }, assertContext: () => {},
    inspect: async image => { inspections++;
      if (inspectionFailure === "unknown") throw Error("synthetic_unknown_inspection_failure");
      if (inspectionFailure === "known") return { success: false, contentItems: [{ type: "inputText", text: JSON.stringify({
        error_code: "team_image_decode_failed", state: "failed", may_have_written: false }) }] };
      return { success: true, contentItems: [], operationFacts: { schema: "team-image-operation/v1", operation: "inspect_image", source: {
        path: image.path, sha256: image.sha256, size_bytes: image.size_bytes, mime_type: image.mime_type, width: image.expected_width_px, height: image.expected_height_px } } }; },
  } });
  const keys = generateKeyPairSync("ed25519"), publicKey = keys.publicKey.export({ type: "spki", format: "der" }).subarray(-32).toString("base64");
  const display = { runId: id("9"), projectId: f.source.projectId, teamId: f.source.teamId, threadId: "current-session", clientInstanceId: "current-client", workspaceId: f.source.workspaceId, workspaceEpoch: f.source.workspaceEpoch };
  const images = gallery.sources.images.map(v => ({ image_id: v.image_id, artifact_ref: v.artifact_ref, sha256: v.sha256,
    size_bytes: v.size_bytes, mime_type: v.mime_type, width_px: v.expected_width_px, height_px: v.expected_height_px }));
  let challenge: Record<string, any>;
  const reviewSessionId = randomUUID(), presentationId = randomUUID(), commandId = randomUUID();
  let current: TeamVisualMobileDisplayRecord = { reviewSessionId, presentationId, displayGeneration: 1,
    images: images.map((v, i) => ({ imageId: v.image_id, decodedWidth: v.width_px, decodedHeight: v.height_px, displayEventId: "mobile-event-" + i, displayedAtMs: instant + i })) };
  const requests: TeamControlRequest[] = []; let signatures = 0;
  const hooks: { challenge?: (p: Record<string, any>) => void; response?: (action: string, response: TeamControlResponse) => TeamControlResponse;
    sign?: () => Promise<void>; send?: (request: TeamControlRequest, signal?: AbortSignal) => Promise<void>; capability?: () => Promise<void> } = {};
  const ports: TeamVisualMobileDisplayClientPorts = { reviewSessionId, presentationId, commandId, expiresAtMs: instant + 290000,
    assertOriginalsRead: () => { if (!originalsRead) throw Error("originals_not_read"); }, gallery, display, owner, signal: abort.signal, devicePublicKey: publicKey,
    now: () => now, assertCurrent: () => { if (!validOwner) throw Error("owner_changed"); if (!validSession) throw Error("session_changed"); },
    assertObservationCurrent: record => { if (!focused || canonicalJSON(record) !== canonicalJSON(current)) throw Error("native_observation_changed"); },
    sign: async (message, check) => { await hooks.sign?.(); check(); signatures++; return sign(null, message, keys.privateKey); },
    transport: { teamContextCapabilities: async () => { await hooks.capability?.(); return ["team-context/v1"]; }, teamControl: async (request, signal) => {
      requests.push({ ...request, body: request.body && Uint8Array.from(request.body) }); await hooks.send?.(request, signal);
      let result: TeamControlResponse;
      if (request.action === "visual_display_challenge_create") {
        const body = JSON.parse(Buffer.from(request.body!).toString());
        challenge = { schema: "team-visual-display-challenge/v1", challenge_id: id("6"), scope_id: id("7"), candidate_id: f.candidate.candidate_id,
          source_run_id: f.source.runId, display_run_id: display.runId, project_id: display.projectId, session_id: display.threadId,
          client_instance_id: display.clientInstanceId, workspace_id: display.workspaceId, workspace_epoch: display.workspaceEpoch,
          baseline_id: f.candidate.baseline_id, revision: f.candidate.revision, manifest_raw_sha256: f.candidate.raw_sha256, manifest_digest: f.candidate.digest,
          state_ids: ["default", "error"], requirement_ids: ["layout", "error"], images, gallery_digest: teamBytesDigest("team-visual-review-gallery/v1\n" + canonicalJSON(images)),
          device_binding_digest: sha("5"), surface_kind: "windows_mobile", surface_binding_ref: body.surface_binding_ref,
          expected_decision_version: 0, nonce: Buffer.alloc(32, 9).toString("base64url"), issued_at_ms: instant, expires_at_ms: instant + 300000 };
        hooks.challenge?.(challenge); const raw = canonicalJSON(challenge);
        result = envelope({ challenge_id: challenge.challenge_id, challenge_raw: raw, challenge_digest: teamBytesDigest(raw), expires_at_ms: challenge.expires_at_ms, replayed: false });
      } else {
        assert.equal(request.action, "visual_display_receipt_record"); const body = JSON.parse(Buffer.from(request.body!).toString()), p = body.display_payload;
        assert.equal(body.schema, "team-visual-display-proof/v1"); assert.equal(typeof p, "object"); assert.equal(body.device_public_key, publicKey);
        assert.equal(verify(null, Buffer.from("team-visual-display-event/v1\n" + teamBytesDigest(canonicalJSON(p))), keys.publicKey, Buffer.from(body.device_signature, "base64")), true);
        result = envelope({ display_receipt_id: p.display_receipt_id, challenge_id: p.challenge_id, receipt_digest: teamBytesDigest(canonicalJSON(p)),
          manifest_digest: p.manifest_digest, gallery_digest: p.gallery_digest, replayed: requests.filter(v => v.action === request.action).length > 1 });
      }
      return hooks.response?.(request.action, result) ?? result;
    } } };
  const client = new TeamVisualMobileDisplayClient(ports);
  t.after(() => { client.dispose(); gallery.dispose(); assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { ...f, client, gallery, ports, requests, hooks, path, abort, display, observation: () => structuredClone(current),
    mutate: (fn: (record: TeamVisualMobileDisplayRecord) => void) => fn(current), signatures: () => signatures,
    missingOriginal: () => { originalsRead = false; }, completeOriginals: () => { originalsRead = true; },
    inspections: () => inspections, failInspection: (unexpected = false) => { inspectionFailure = unexpected ? "unknown" : "known"; }, root, reviewSessionId, presentationId, commandId,
    blur: () => { focused = false; client.dispose(); }, changeOwner: () => { validOwner = false; }, changeSession: () => { validSession = false; }, clock: (value: number) => { now = value; } };
}

test("mobile display main hint never reads identity for ordinary or unavailable threads and only reads an existing key", async () => {
  const { runInNewContext } = await import("node:vm"), ts = await import("typescript");
  const raw = readFileSync("packages/runtime/src/main.ts", "utf8"), ast = ts.createSourceFile("main.ts", raw, ts.ScriptTarget.Latest, true);
  const declaration = ast.statements.find(n => ts.isFunctionDeclaration(n) && n.name?.text === "currentTeamVisualMobileReviewAvailable"); assert.ok(declaration);
  let ready = false, keyReads = 0, validations = 0, keyAvailable = true;
  const context = { TEAM_VISUAL_MOBILE_DISPLAY_IPC_ENABLED: true, TEAM_VISUAL_SOURCE_IPC_ENABLED: true, TEAM_CONTEXT_TRANSPORT_ENABLED: true,
    publicTeamRuntime: { visualReviewAvailable: (id: string) => id === "team" && ready }, currentTeamActiveSourceGuard: () => ({ isActive: () => true }),
    currentOfficialClientRuntimeFingerprintSelection: () => ({ mode: "exact", rule: { id: "chatgpt-26.911.7940" } }),
    WINDOWS_TEAM_SCHEMA_FINGERPRINT: { fingerprintId: "chatgpt-26.911.7940" }, getActiveAgentProvider: () => "relay",
    isAiOpenToolBenefitRelayConfig: () => true, getAgentProviderConfigForBridge: () => ({}), MOBILE_CONTROL_IDENTITY_PRIVATE_KEY_FILE: "synthetic-existing-key",
    validateMobileControlIdentityPrivateKeyFile: () => { validations++; if (!keyAvailable) throw Error("missing key"); },
    readFileSync: () => { keyReads++; return Buffer.from("synthetic"); },
    existingTeamVisualDisplayIdentity: (ports: { readExistingKey(): Buffer }) => { ports.readExistingKey(); return {}; } };
  const compiled = ts.transpileModule(declaration.getText(ast), { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS } }).outputText;
  const hint = runInNewContext(compiled + '\ncurrentTeamVisualMobileReviewAvailable', context) as (id: string) => boolean;
  assert.equal(hint("ordinary"), false); assert.equal(hint("team"), false); assert.equal(keyReads, 0);
  ready = true; assert.equal(hint("team"), true); assert.equal(keyReads, 1); assert.equal(validations, 1);
  keyAvailable = false; assert.equal(hint("team"), false); assert.equal(keyReads, 1);
  context.TEAM_VISUAL_MOBILE_DISPLAY_IPC_ENABLED = false; assert.equal(hint("team"), false); assert.equal(validations, 2);
});

test("mobile display signs only the dedicated windows_mobile observation and retains historical source", async t => {
  const f = await setup(t), c = await f.client.begin();
  assert.equal(c.payload.surface_kind, "windows_mobile"); assert.equal(c.payload.surface_binding_ref, f.reviewSessionId);
  assert.equal(c.payload.source_run_id, f.source.runId); assert.equal(c.payload.display_run_id, id("9"));
  const request = JSON.parse(Buffer.from(f.requests[0].body!).toString()); assert.equal(request.idempotency_key, f.commandId);
  const receipt = await f.client.record(f.observation()); assert.equal(f.signatures(), 1); assert.equal(receipt.challenge_id, c.challenge_id);
  const proof = JSON.parse(Buffer.from(f.requests[1].body!).toString()); assert.equal(proof.display_payload.presentation_id, f.presentationId);
  assert.equal(proof.display_payload.surface_kind, "windows_mobile"); assert.equal(proof.display_payload.surface_binding_ref, f.reviewSessionId);
  assert.equal("approval" in proof.display_payload, false); assert.equal("parentWindowId" in proof.display_payload, false);
  assert.deepEqual(await f.client.record(f.observation()), receipt); assert.equal(f.requests.length, 2);
});

test("mobile metadata opens a rejectable challenge without original files and requires prepared originals plus read coverage for a receipt", async t => {
  const f = await setup(t, async input => {
    renameSync(join(input.physical.canonicalRoot, "assets"), join(input.physical.canonicalRoot, "unavailable-assets"));
    return TeamVisualMetadataGallery.create(input);
  });
  assert.equal(f.inspections(), 0);
  const challenge = await f.client.begin();
  assert.equal(challenge.payload.surface_kind, "windows_mobile"); assert.equal(challenge.payload.surface_binding_ref, f.reviewSessionId);
  assert.equal(challenge.payload.source_run_id, f.source.runId); assert.equal(challenge.payload.display_run_id, f.display.runId);
  assert.deepEqual(f.client.decisionContext(false), { challenge });
  assert.throws(() => f.client.decisionContext(true)); await assert.rejects(f.client.record(f.observation()));
  assert.equal(f.inspections(), 0); assert.equal(f.signatures(), 0); assert.equal(f.requests.length, 1);
  renameSync(join(f.root, "unavailable-assets"), join(f.root, "assets"));
  const prepared = await f.gallery.prepareOriginals(); assert.ok(prepared instanceof TeamPreparedVisualGallery);
  assert.equal(f.inspections(), 2); assert.equal(await f.gallery.prepareOriginals(), prepared); assert.equal(f.inspections(), 2);
  f.missingOriginal(); await assert.rejects(f.client.record(f.observation()), /originals_not_read/);
  assert.equal(f.signatures(), 0); assert.equal(f.requests.length, 1);
  f.completeOriginals(); const receipt = await f.client.record(f.observation());
  assert.equal(receipt.challenge_id, challenge.challenge_id); assert.equal(f.signatures(), 1); assert.equal(f.requests.length, 2);
  assert.equal(f.client.decisionContext(true).receipt, receipt);
  assert.deepEqual(f.client.decisionContext(false), { challenge });
});

test("mobile metadata keeps challenge rejection available after original hash or inspection failure without signing a display", async t => {
  for (const kind of ["bytes", "inspection"] as const) await t.test(kind, async t => {
    const f = await setup(t, TeamVisualMetadataGallery.create), challenge = await f.client.begin();
    if (kind === "bytes") { const changed = Buffer.from(f.bytes); changed[0] ^= 1; writeFileSync(f.path, changed); }
    else f.failInspection();
    await assert.rejects(f.gallery.prepareOriginals());
    assert.equal(f.inspections(), kind === "bytes" ? 0 : 1);
    assert.doesNotThrow(() => f.gallery.assertCurrent(f.gallery.handle));
    assert.throws(() => f.gallery.assertOriginalsCurrent());
    assert.deepEqual(f.client.decisionContext(false), { challenge }); assert.equal(await f.client.begin(), challenge);
    await assert.rejects(f.client.record(f.observation())); await assert.rejects(f.client.retryReceipt());
    assert.throws(() => f.client.decisionContext(true));
    assert.deepEqual(f.client.decisionContext(false), { challenge });
    assert.equal(f.signatures(), 0); assert.equal(f.requests.length, 1);
  });
});

test("mobile metadata closes the reject capability after an unknown inspection exception", async t => {
  const f = await setup(t, TeamVisualMetadataGallery.create); await f.client.begin(); f.failInspection(true);
  await assert.rejects(f.gallery.prepareOriginals(), /synthetic_unknown_inspection_failure/);
  assert.equal(f.inspections(), 1); assert.throws(() => f.gallery.assertCurrent(f.gallery.handle));
  assert.throws(() => f.client.decisionContext(false)); assert.throws(() => f.client.decisionContext(true));
  await assert.rejects(f.client.begin()); await assert.rejects(f.client.record(f.observation())); await assert.rejects(f.client.retryReceipt());
  assert.equal(f.signatures(), 0); assert.equal(f.requests.length, 1);
});

test("mobile metadata rejects approval after displayed originals change while retaining the live reject challenge", async t => {
  const f = await setup(t, TeamVisualMetadataGallery.create), challenge = await f.client.begin();
  await f.gallery.prepareOriginals(); await f.client.record(f.observation());
  assert.ok(f.client.decisionContext(true).receipt);
  writeFileSync(f.path, Buffer.concat([f.bytes, Buffer.from("changed")]));
  assert.throws(() => f.client.decisionContext(true)); await assert.rejects(f.client.record(f.observation()));
  assert.deepEqual(f.client.decisionContext(false), { challenge }); assert.equal(await f.client.begin(), challenge);
  assert.equal(f.signatures(), 1); assert.equal(f.requests.length, 2);
});

test("mobile metadata challenge rejection still expires with owner, route, source TTL and cancellation", async t => {
  for (const kind of ["owner", "route", "expiry", "abort"] as const) await t.test(kind, async t => {
    const f = await setup(t, TeamVisualMetadataGallery.create); await f.client.begin();
    if (kind === "owner") f.changeOwner(); if (kind === "route") f.changeSession();
    if (kind === "expiry") f.clock(f.ports.expiresAtMs); if (kind === "abort") f.abort.abort();
    assert.throws(() => f.client.decisionContext(false)); await assert.rejects(f.client.begin());
    assert.equal(f.inspections(), 0); assert.equal(f.signatures(), 0); assert.equal(f.requests.length, 1);
  });
});

test("mobile display rejects plain objects and prototype-forged metadata or prepared galleries", async t => {
  const f = await setup(t, TeamVisualMetadataGallery.create);
  const imitation = { handle: f.gallery.handle, candidate: f.gallery.candidate, sources: f.gallery.sources,
    assertCurrent() {}, assertOriginalsCurrent() {}, dispose() {} };
  for (const gallery of [imitation, Object.assign(Object.create(TeamVisualMetadataGallery.prototype), imitation),
    Object.assign(Object.create(TeamPreparedVisualGallery.prototype), imitation)]) {
    assert.throws(() => { const client = new TeamVisualMobileDisplayClient({ ...f.ports, gallery }); client.dispose(); });
  }
  assert.equal(f.inspections(), 0); assert.equal(f.signatures(), 0); assert.equal(f.requests.length, 0);
});

test("mobile display strictly rejects wrong challenge provenance, mobile surface, gallery and raw JSON", async t => {
  const changes: Record<string, (c: any) => void> = { desktop: c => c.surface_kind = "windows_desktop", linux: c => c.surface_kind = "linux_mobile",
    binding: c => c.surface_binding_ref = randomUUID(), source: c => c.source_run_id = id("0"), current: c => c.display_run_id = id("0"),
    gallery: c => c.images.pop(), sha: c => c.manifest_digest = sha("0"), unknown: c => c.extra = true, null: c => c.nonce = null,
    fraction: c => c.expected_decision_version = 0.5, expiry: c => c.expires_at_ms++, future: c => { c.issued_at_ms += 60001; c.expires_at_ms += 60001; } };
  for (const [name, change] of Object.entries(changes)) await t.test(name, async t => { const f = await setup(t); f.hooks.challenge = change; await assert.rejects(f.client.begin()); assert.equal(f.signatures(), 0); });
  for (const kind of ["duplicate", "fraction", "oversize", "utf8"]) await t.test(kind, async t => {
    const f = await setup(t); f.hooks.response = (_, response) => {
      if (kind === "oversize") return { status: 200, body: Buffer.alloc(140000) };
      if (kind === "utf8") return { status: 200, body: Buffer.from([255]) };
      if (kind === "duplicate") return { ...response, body: Buffer.from(Buffer.from(response.body).toString().replace('"success":true', '"success":true,"success":true')) };
      const data = JSON.parse(Buffer.from(response.body).toString()); data.data.challenge_raw = data.data.challenge_raw.replace('"expected_decision_version":0', '"expected_decision_version":0.00000000000000001'); data.data.challenge_digest = teamBytesDigest(data.data.challenge_raw); return envelope(data.data);
    }; await assert.rejects(f.client.begin());
  });
});

test("mobile display rejects mismatched receipt replies and backend failure without emitting success", async t => {
  for (const field of ["display_receipt_id", "challenge_id", "receipt_digest", "manifest_digest", "gallery_digest", "replayed", "extra", "rejected"]) await t.test(field, async t => {
    const f = await setup(t); await f.client.begin();
    f.hooks.response = (action, response) => {
      if (action !== "visual_display_receipt_record") return response;
      if (field === "rejected") return { status: 409, body: Buffer.from('{"private":"not surfaced"}') };
      const body = JSON.parse(Buffer.from(response.body).toString()); body.data[field] = field === "replayed" ? null : "wrong";
      return envelope(body.data);
    };
    await assert.rejects(f.client.record(f.observation())); assert.equal(f.signatures(), 1);
  });
});

test("mobile display requires complete original-read coverage and exact distinct mobile image events", async t => {
  const cases: Record<string, (r: TeamVisualMobileDisplayRecord) => void> = { partial: r => r.images.pop(), duplicate: r => r.images[1].displayEventId = r.images[0].displayEventId,
    wrong_image: r => r.images[0].imageId = "other-image", wrong_size: r => r.images[0].decodedWidth++, generation: r => r.displayGeneration++,
    presentation: r => r.presentationId = randomUUID(), review: r => r.reviewSessionId = randomUUID(), before: r => r.images[0].displayedAtMs = instant - 1,
    future: r => r.images[0].displayedAtMs = instant + 60001, native: r => Object.assign(r, { parentWindowId: 1 }) };
  for (const [name, mutate] of Object.entries(cases)) await t.test(name, async t => { const f = await setup(t); await f.client.begin(); f.mutate(mutate); await assert.rejects(f.client.record(f.observation())); assert.equal(f.signatures(), 0); });
  const f = await setup(t); await f.client.begin(); f.missingOriginal(); await assert.rejects(f.client.record(f.observation()), /originals_not_read/); assert.equal(f.signatures(), 0);
});

test("mobile display owner, original bytes, shorter source expiry and cancellation fence every async signature", async t => {
  for (const kind of ["owner", "file", "expiry", "abort", "route"]) await t.test(kind, async t => {
    const f = await setup(t); await f.client.begin(); f.hooks.sign = async () => {
      if (kind === "owner") f.changeOwner(); if (kind === "file") writeFileSync(f.path, Buffer.from("changed"));
      if (kind === "expiry") f.clock(instant + 290000); if (kind === "abort") f.abort.abort(); if (kind === "route") f.changeSession();
    };
    await assert.rejects(f.client.record(f.observation())); assert.equal(f.signatures(), 0); assert.equal(f.requests.length, 1);
  });
});

export async function ipcSetup(t: TestContext, metadata = false) {
  const f = await setup<TeamPreparedVisualGallery | TeamVisualMetadataGallery>(t, metadata ? TeamVisualMetadataGallery.create : TeamPreparedVisualGallery.prepare),
    scope = { expectedRuntimeInstanceId: randomUUID(), expectedAppServerInstanceId: randomUUID(), threadId: f.display.threadId, leaseId: randomUUID(), galleryId: f.gallery.handle };
  const guard = { identity: {}, assertCurrent: () => f.ports.assertCurrent(), assertCallCurrent() {} };
  let captures = 0;
  const capture: TeamVisualMobileSourceCapture = { gallery: f.gallery, display: f.display, owner, transport: f.ports.transport, expiresAtMs: f.ports.expiresAtMs,
    signal: f.abort.signal, assertCurrent: () => { f.ports.assertCurrent(); f.gallery.assertCurrent(f.gallery.handle); },
    assertOriginalsRead: () => { f.ports.assertOriginalsRead(); if (TeamVisualMetadataGallery.is(f.gallery)) f.gallery.assertOriginalsCurrent(); },
    close: () => { f.abort.abort(); f.gallery.dispose(); } };
  const ipc = new TeamVisualMobileIPC({ now: f.ports.now, source: { captureMobileSource: (p, g) => { assert.deepEqual(p, scope); assert.equal(g.identity, guard.identity); captures++; return capture; } },
    identity: () => ({ devicePublicKey: f.ports.devicePublicKey, sign: f.ports.sign }) }); t.after(() => ipc.dispose());
  const open = { ...scope, commandId: f.commandId, reviewSessionId: f.reviewSessionId, presentationId: f.presentationId };
  const displayed = { ...scope, commandId: randomUUID(), reviewSessionId: f.reviewSessionId, displayGeneration: 1, images: f.observation().images };
  return { f, ipc, guard, scope, open, displayed, captures: () => captures };
}

test("mobile IPC derives source fields privately and lost ACK retries only exact original signed bytes", async t => {
  const { f, ipc, guard, open, displayed, captures } = await ipcSetup(t);
  const result = await ipc.call("team.visual_mobile.open", open, guard); assert.equal(result.schema, "team-visual-review-open/v1");
  if (result.schema !== "team-visual-review-open/v1") throw Error("shape");
  assert.equal(result.expiresAtMs, f.ports.expiresAtMs); assert.equal(result.presentationId, f.presentationId); assert.equal(result.approval, "not_approved");
  assert.deepEqual(await ipc.call("team.visual_mobile.open", open, guard), result); assert.equal(captures(), 1); assert.equal(f.requests.length, 1);
  await assert.rejects(ipc.call("team.visual_mobile.open", { ...open, commandId: randomUUID() }, guard));
  let lost = false; f.hooks.response = (action, response) => { if (action === "visual_display_receipt_record" && !lost) { lost = true; throw Error("ACK lost after commit"); } return response; };
  await assert.rejects(ipc.call("team.visual_mobile.displayed", displayed, guard), /ACK lost/);
  const firstRaw = Buffer.from(f.requests[1].body!);
  const receipt = await ipc.call("team.visual_mobile.displayed", displayed, guard); assert.equal(receipt.schema, "team-visual-review-receipt/v1");
  assert.deepEqual(Buffer.from(f.requests[2].body!), firstRaw); assert.equal(f.signatures(), 1);
  assert.deepEqual(await ipc.call("team.visual_mobile.displayed", displayed, guard), receipt); assert.equal(f.requests.length, 3);
  await assert.rejects(ipc.call("team.visual_mobile.displayed", { ...displayed, commandId: randomUUID() }, guard));
  await assert.rejects(ipc.call("team.visual_mobile.displayed", displayed, { ...guard, identity: {} }));
});

test("mobile IPC strict snapshots reject signing fields/getters and close aborts busy receipt without a rollback claim", async t => {
  const { f, ipc, guard, scope, open, displayed } = await ipcSetup(t);
  for (const extra of [{ surfaceKind: "windows_desktop" }, { publicKey: "fake" }, { path: "C:/private" }, { owner: "foreign" }]) await assert.rejects(ipc.call("team.visual_mobile.open", { ...open, ...extra }, guard));
  const getter = { ...open }; Object.defineProperty(getter, "commandId", { get() { throw Error("executed getter"); } });
  assert.throws(() => validateTeamVisualMobileParams("team.visual_mobile.open", getter), /INVALID_INPUT/); assert.equal(f.requests.length, 0);
  await ipc.call("team.visual_mobile.open", open, guard);
  let entered!: () => void, release!: () => void; const wait = new Promise<void>(r => { release = r; }), ready = new Promise<void>(r => { entered = r; });
  f.hooks.sign = async () => { entered(); await wait; };
  const pending = ipc.call("team.visual_mobile.displayed", displayed, guard), rejected = assert.rejects(pending); await ready;
  const close = await ipc.call("team.visual_mobile.close", { ...scope, reviewSessionId: f.reviewSessionId }, guard); assert.equal(close.schema, "team-visual-review-close/v1");
  release(); await rejected; assert.equal(f.signatures(), 0); assert.equal(f.requests.length, 1);
  await assert.rejects(ipc.call("team.visual_mobile.displayed", displayed, guard));
});
