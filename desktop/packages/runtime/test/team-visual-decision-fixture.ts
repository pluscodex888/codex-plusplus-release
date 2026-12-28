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
export async function setupDecisionDisplayFixture(t: TestContext) {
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
