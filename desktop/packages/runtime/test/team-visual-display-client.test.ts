import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { generateKeyPairSync, sign, verify, createPublicKey } from "node:crypto";
import { mkdtempSync, mkdirSync, readFileSync, writeFileSync, renameSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { TeamVisualDisplayClient, type TeamVisualDisplayClientPorts } from "../src/team/team-visual-display-client";
import { TeamPreparedVisualGallery } from "../src/team/team-visual-design-gallery";
import { resolvePhysicalWorkspace } from "../src/team/team-workspace-lock";
import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import type { TeamControlRequest, TeamControlResponse } from "../src/team/team-control-protocol";
import type { TeamVisualDisplayRecord } from "../src/team/team-visual-design-window";
import { visualFixture, rehash, owner, id, sha } from "./team-visual-design-sources-fixture";

// These fixtures exercise a Host consumer and real Node Ed25519, not Electron
// rendering, a real person, gateway device authentication or user approval.
const envelope = (data: unknown): TeamControlResponse => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) });
const instant = 1790927216000;
async function setup(t: TestContext) {
  const temp = resolve(process.env.TEMP ?? ""); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "visual-display-")); mkdirSync(join(root, "assets"));
  const f = visualFixture(), path = join(root, "assets/design.png"); writeFileSync(path, f.bytes);
  const second = { ...f.sources.images[0], image_id: "other", artifact_ref: `artifact:${id("f")}:assets/other.png`, path: "assets/other.png" };
  writeFileSync(join(root, "assets/other.png"), f.bytes);
  (f.sources.images as any[]).push(second);
  rehash(f, m => { m.images.push({ ...m.images[0], image_id: "other", artifact_ref: second.artifact_ref });
    m.requirement_ids = ["layout", "error"]; m.states = [{ state_id: "default", requirement_ids: ["layout"] }, { state_id: "error", requirement_ids: ["error", "layout"] }]; });
  const abort = new AbortController(); let validOwner = true, validSession = true, focused = true, now = instant;
  const gallery = await TeamPreparedVisualGallery.prepare({ ...f, physical: resolvePhysicalWorkspace(root), signal: abort.signal, ports: {
    ownerScope: async () => owner, assertOwnerScope: () => { if (!validOwner) throw Error("owner_changed"); }, assertContext: () => {},
    inspect: async image => ({ success: true, contentItems: [], operationFacts: { schema: "team-image-operation/v1", operation: "inspect_image", source: {
      path: image.path, sha256: image.sha256, size_bytes: image.size_bytes, mime_type: image.mime_type, width: image.expected_width_px, height: image.expected_height_px } } }),
  } });
  const keys = generateKeyPairSync("ed25519"), publicKey = keys.publicKey.export({ type: "spki", format: "der" }).subarray(-32).toString("base64");
  const display = { runId: id("9"), projectId: f.source.projectId, teamId: f.source.teamId, threadId: "current-session", clientInstanceId: "current-client", workspaceId: f.source.workspaceId, workspaceEpoch: f.source.workspaceEpoch };
  const images = gallery.sources.images.map(v => ({ image_id: v.image_id, artifact_ref: v.artifact_ref, sha256: v.sha256,
    size_bytes: v.size_bytes, mime_type: v.mime_type, width_px: v.expected_width_px, height_px: v.expected_height_px }));
  let challenge: Record<string, any>;
  let current: TeamVisualDisplayRecord = { schema: "team-visual-gallery-display/v1", capability: "display_only", approval: "not_approved",
    displayId: "native-presentation", galleryHandle: gallery.handle, candidateId: f.candidate.candidate_id,
    rawSHA256: f.candidate.raw_sha256, digest: f.candidate.digest, scope: f.sources.scope, owner: { accountScope: owner.accountScope, generation: owner.generation },
    parentWindowId: 1, parentWebContentsId: 2, windowId: 3, webContentsId: 4, status: "display_ready", currentImageId: "other",
    images: images.map(v => ({ imageId: v.image_id, sha256: v.sha256, mimeType: v.mime_type, width: v.width_px, height: v.height_px })), displayGeneration: 1,
    presentedImages: images.map((v, i) => ({ imageId: v.image_id, sha256: v.sha256, width: v.width_px, height: v.height_px, displayEventId: "native-event-" + i, generation: 1, presentedAt: new Date(instant + i).toISOString() })),
    nativeSelections: [], selectionCount: 1, selectionsTruncated: false };
  const requests: TeamControlRequest[] = []; let signatures = 0;
  const hooks: { challenge?: (p: Record<string, any>) => void; response?: (action: string, response: TeamControlResponse) => TeamControlResponse;
    sign?: () => Promise<void>; send?: (request: TeamControlRequest, signal?: AbortSignal) => Promise<void>; capability?: () => Promise<void> } = {};
  const ports: TeamVisualDisplayClientPorts = { gallery, display, owner, signal: abort.signal, devicePublicKey: publicKey,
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
          device_binding_digest: sha("5"), surface_kind: "windows_desktop", surface_binding_ref: body.surface_binding_ref,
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
  const client = new TeamVisualDisplayClient(ports);
  t.after(() => { client.dispose(); gallery.dispose(); assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { ...f, client, gallery, ports, requests, hooks, path, abort, display, observation: () => structuredClone(current),
    mutate: (fn: (record: TeamVisualDisplayRecord) => void) => fn(current), signatures: () => signatures,
    blur: () => { focused = false; client.invalidateObservation(); }, changeOwner: () => { validOwner = false; }, changeSession: () => { validSession = false; }, clock: (value: number) => { now = value; } };
}

test("NA public synthetic signing vector has exact JCS, gallery/device domains and real Ed25519 signature", () => {
  const vector = JSON.parse(readFileSync(resolve(__dirname, "fixtures/team-visual-display-signing-vector.json"), "utf8"));
  const c = vector.challenge_response, payload = vector.display_proof_request.display_payload;
  assert.equal(canonicalJSON(parseTeamJSON(c.challenge_raw)), c.challenge_raw); assert.equal(teamBytesDigest(c.challenge_raw), c.challenge_digest);
  const cp = JSON.parse(c.challenge_raw); assert.equal(teamBytesDigest("team-visual-review-gallery/v1\n" + canonicalJSON(cp.images)), cp.gallery_digest);
  const s = vector.device_source, g = s.Gateway, d = s.Device;
  const binding = { user_id: g.UserID, answer_user_id: g.AnswerUserID, bridge_session_id: g.BridgeSessionID, bridge_connection_id: g.BridgeConnectionID,
    device_id: d.DeviceID, auth_version: d.AuthVersion, ownership_revision: d.OwnershipRevision, credential_version: d.CredentialVersion,
    public_key_sha256: d.PublicKeySHA256, terminal_gateway_id: d.TerminalGatewayID, tunnel_generation: d.TunnelGeneration, desktop_bind_id: d.DesktopBindID, connection_epoch: d.ConnectionEpoch };
  assert.equal(teamBytesDigest("team-visual-device-binding/v1\n" + canonicalJSON(binding)), cp.device_binding_digest);
  const digest = teamBytesDigest(canonicalJSON(payload)); assert.equal(digest, vector.receipt_response.receipt_digest);
  const message = Buffer.from("team-visual-display-event/v1\n" + digest);
  // JSON evidence describes the literal domain delimiter; the actual signature uses LF.
  assert.equal(vector.signing_message.replace("\\n", "\n"), message.toString());
  const raw = Buffer.from(vector.display_proof_request.device_public_key, "base64");
  assert.equal(teamBytesDigest(raw), d.PublicKeySHA256);
  const key = createPublicKey({ key: Buffer.concat([Buffer.from("302a300506032b6570032100", "hex"), raw]), type: "spki", format: "der" });
  assert.equal(verify(null, message, key, Buffer.from(vector.display_proof_request.device_signature, "base64")), true);
  assert.equal(verify(null, Buffer.concat([message, Buffer.from("\n")]), key, Buffer.from(vector.display_proof_request.device_signature, "base64")), false);
});

test("display uses historical source and current display separately and sends the complete observed gallery", async t => {
  const f = await setup(t), c = await f.client.begin(); const request = f.requests[0];
  assert.equal(request.runId, f.source.runId); assert.notEqual(request.runId, f.display.runId);
  const body = JSON.parse(Buffer.from(request.body!).toString()); assert.equal(body.display_run_id, f.display.runId);
  assert.deepEqual(body.state_ids, ["default", "error"]); assert.deepEqual(c.payload.requirement_ids, ["layout", "error"]);
  const receipt = await f.client.record(f.observation()); assert.equal(receipt.challenge_id, c.challenge_id); assert.equal(receipt.replayed, false);
  const proofRequest = f.requests[1]; assert.equal(proofRequest.runId, undefined); assert.equal(proofRequest.candidateId, c.challenge_id);
  const proof = JSON.parse(Buffer.from(proofRequest.body!).toString()); assert.equal(proof.display_payload.images.length, 2);
  assert.equal(proof.display_payload.presentation_id, "native-presentation"); assert.equal(proof.display_payload.displayed_at_ms, instant + 1);
  assert.equal(f.signatures(), 1); assert.equal((receipt as any).approved, undefined);
  assert.deepEqual(await f.client.record(f.observation()), receipt); assert.equal(f.requests.length, 2);
});

test("decision availability is a read-only challenge hint and cannot renew expiry or revive disposed reporting", async t => {
  await t.test("missing challenge and exact expiry never initiate network or signing", async child => {
    const f = await setup(child);
    assert.equal(f.client.decisionAvailable(), false); assert.equal(f.requests.length, 0); assert.equal(f.signatures(), 0);
    const challenge = await f.client.begin();
    assert.equal(f.client.decisionAvailable(), true);
    f.clock(challenge.expires_at_ms - 1); assert.equal(f.client.decisionAvailable(), true);
    f.clock(challenge.expires_at_ms); assert.equal(f.client.decisionAvailable(), false);
    assert.equal(f.client.decisionAvailable(), false); assert.equal(f.requests.length, 1); assert.equal(f.signatures(), 0);
    await assert.rejects(f.client.begin(), /expired/);
    assert.equal(f.requests.length, 1, "availability cannot create a replacement challenge");
    f.gallery.assertCurrent(f.gallery.handle);
  });
  await t.test("explicit disposal keeps viewing separate and permanently denies decisions", async child => {
    const f = await setup(child); await f.client.begin(); assert.equal(f.client.decisionAvailable(), true);
    f.client.dispose(); assert.equal(f.client.decisionAvailable(), false);
    f.clock(instant + 1); assert.equal(f.client.decisionAvailable(), false);
    assert.equal(f.requests.length, 1); assert.equal(f.signatures(), 0); f.gallery.assertCurrent(f.gallery.handle);
  });
  await t.test("invalidating an already recorded display never revives its decision availability", async child => {
    const f = await setup(child); await f.client.begin(); await f.client.record(f.observation());
    assert.equal(f.client.decisionAvailable(), true);
    f.blur(); assert.equal(f.client.decisionAvailable(), false);
    assert.equal(f.requests.length, 2); assert.equal(f.signatures(), 1); f.gallery.assertCurrent(f.gallery.handle);
  });
});

test("challenge strict shape, identities, JCS and lease fail before signing", async t => {
  const mutations: Record<string, (p: any) => void> = { unknown: p => p.extra = true, missing: p => delete p.nonce, null: p => p.scope_id = null,
    original_run: p => p.source_run_id = id("8"), display_run: p => p.display_run_id = id("8"), session: p => p.session_id = "wrong",
    epoch: p => p.workspace_epoch = "wrong", rawsha: p => p.manifest_raw_sha256 = sha("0"), gallery: p => p.images.pop(),
    image_unknown: p => p.images[0].url = "https://else.invalid", states: p => p.state_ids.reverse(), requirements: p => p.requirement_ids.pop(),
    clock: p => { p.issued_at_ms += 60001; p.expires_at_ms += 60001; }, expiry: p => p.expires_at_ms++, nonce: p => p.nonce = "x",
    version: p => p.expected_decision_version = Number.MAX_SAFE_INTEGER + 1 };
  for (const [name, mutate] of Object.entries(mutations)) await t.test(name, async child => {
    const f = await setup(child); f.hooks.challenge = mutate; await assert.rejects(f.client.begin()); assert.equal(f.signatures(), 0);
  });
  for (const kind of ["duplicate", "noncanonical", "echo", "invalid_utf8", "oversize"]) await t.test(kind, async child => {
    const f = await setup(child); f.hooks.response = (_, response) => {
      if (kind === "invalid_utf8") return { status: 200, body: Buffer.from([255]) };
      if (kind === "oversize") return { status: 200, body: Buffer.alloc(140000) };
      const e = JSON.parse(Buffer.from(response.body).toString());
      if (kind === "duplicate") return { status: 200, body: Buffer.from(JSON.stringify(e).replace('"success":true', '"success":true,"success":true')) };
      if (kind === "noncanonical") { e.data.challenge_raw += " "; e.data.challenge_digest = teamBytesDigest(e.data.challenge_raw); }
      if (kind === "echo") e.data.expires_at_ms++;
      return { status: 200, body: Buffer.from(JSON.stringify(e)) };
    }; await assert.rejects(f.client.begin());
  });
});

test("receipt rejects partial, duplicate, stale or substituted native observations", async t => {
  const mutations: Record<string, (r: TeamVisualDisplayRecord) => void> = { partial: r => (r.presentedImages as any[]).pop(),
    duplicate: r => (r.presentedImages[1] as any).displayEventId = r.presentedImages[0].displayEventId,
    generation: r => r.displayGeneration++, hash: r => (r.presentedImages[0] as any).sha256 = sha("0"), size: r => (r.presentedImages[0] as any).width++,
    owner: r => r.owner.generation++, surface: r => r.galleryHandle = "foreign", manifest: r => r.digest = sha("0"),
    suspended: r => r.status = "suspended", failure: r => r.firstFailure = "image-decode-failed", before_challenge: r => (r.presentedImages[0] as any).presentedAt = new Date(instant - 1).toISOString() };
  for (const [name, mutate] of Object.entries(mutations)) await t.test(name, async child => {
    const f = await setup(child); await f.client.begin(); f.mutate(mutate);
    await assert.rejects(f.client.record(f.observation())); assert.equal(f.signatures(), 0); assert.equal(f.requests.length, 1);
  });
});

test("owner, session, original bytes, expiry, abort and focus are rechecked across awaits", async t => {
  for (const kind of ["owner", "session", "file", "expiry", "abort", "focus", "generation"]) await t.test(kind, async child => {
    const f = await setup(child); await f.client.begin();
    f.hooks.sign = async () => {
      if (kind === "owner") f.changeOwner(); if (kind === "session") f.changeSession();
      if (kind === "file") { renameSync(f.path, f.path + ".old"); writeFileSync(f.path, f.bytes); }
      if (kind === "expiry") f.clock(instant + 300000); if (kind === "abort") f.abort.abort(Error("canceled"));
      if (kind === "focus") f.blur(); if (kind === "generation") f.mutate(r => r.displayGeneration++);
    };
    await assert.rejects(f.client.record(f.observation())); assert.equal(f.requests.length, 1); assert.equal(f.signatures(), 0);
  });
  await t.test("native invalidation aborts in-flight HTTP without disposing the viewer gallery", async child => {
    const f = await setup(child); await f.client.begin();
    f.hooks.send = async (_, signal) => new Promise((_resolve, reject) => {
      signal!.addEventListener("abort", () => reject(signal!.reason), { once: true }); queueMicrotask(f.blur);
    });
    await assert.rejects(f.client.record(f.observation()), /disposed/); f.gallery.assertCurrent(f.gallery.handle);
    await assert.rejects(f.client.retryReceipt(), /disposed/);
  });
});

test("explicit receipt retry preserves exact signed bytes and never signs or creates a challenge again", async t => {
  const f = await setup(t); await f.client.begin(); let first = true;
  f.hooks.send = async request => { if (request.action === "visual_display_receipt_record" && first) { first = false; throw Error("response_lost"); } };
  await assert.rejects(f.client.record(f.observation()), /response_lost/); assert.equal(f.requests.length, 2);
  await assert.rejects(f.client.record(f.observation()), /retry_required/);
  const receipt = await f.client.retryReceipt(); assert.equal(receipt.replayed, true);
  assert.deepEqual(f.requests[1].body, f.requests[2].body); assert.equal(f.signatures(), 1);
  assert.equal(f.requests.filter(v => v.action === "visual_display_challenge_create").length, 1);
});

test("begin retries only its original idempotent request and rejects owner change during capabilities", async t => {
  const f = await setup(t); let first = true;
  f.hooks.send = async () => { if (first) { first = false; throw Error("response_lost"); } };
  await assert.rejects(f.client.begin(), /response_lost/); await f.client.begin(); assert.deepEqual(f.requests[0].body, f.requests[1].body);
  const other = await setup(t); other.hooks.capability = async () => other.changeOwner(); await assert.rejects(other.client.begin(), /owner_changed/); assert.equal(other.requests.length, 0);
});

test("receipt rejects mismatched identities, digest, extra/null fields, malformed encoding and wrong signature", async t => {
  for (const field of ["display_receipt_id", "challenge_id", "receipt_digest", "manifest_digest", "gallery_digest", "replayed", "extra"]) await t.test(field, async child => {
    const f = await setup(child); await f.client.begin(); f.hooks.response = (_, response) => {
      const e = JSON.parse(Buffer.from(response.body).toString()); e.data[field] = field === "replayed" ? null : "incorrect";
      return { status: 200, body: Buffer.from(JSON.stringify(e)) };
    }; await assert.rejects(f.client.record(f.observation()), /display_/);
  });
  await t.test("signer returns a different key", async child => {
    const f = await setup(child), other = generateKeyPairSync("ed25519"); f.ports.sign = async message => sign(null, message, other.privateKey);
    const client = new TeamVisualDisplayClient(f.ports); child.after(() => client.dispose()); await client.begin();
    await assert.rejects(client.record(f.observation()), /signature_invalid/);
  });
});
