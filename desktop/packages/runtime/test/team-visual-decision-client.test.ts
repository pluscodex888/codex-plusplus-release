import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { DatabaseSync } from "node:sqlite";
import { mkdtempSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { createPublicKey, generateKeyPairSync, verify } from "node:crypto";
import { TeamVisualDecisionClient, TeamVisualDecisionRecoveryClient, type TeamVisualNativeDecision } from "../src/team/team-visual-decision-client";
import { TeamVisualDecisionJournal } from "../src/team/team-visual-decision-journal";
import { existingTeamVisualDecisionIdentity } from "../src/team/team-visual-decision-identity";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { setupDecisionDisplayFixture } from "./team-visual-decision-fixture";
import { id, sha } from "./team-visual-design-sources-fixture";

async function fixture(t: TestContext, receipt = true) {
  const f = await setupDecisionDisplayFixture(t); await f.client.begin(); if (receipt) await f.client.record(f.observation());
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const dir = mkdtempSync(join(temp, "decision-journal-")), db = new DatabaseSync(join(dir, "sync.sqlite"));
  const journal = new TeamVisualDecisionJournal(db as unknown as TeamSqliteDatabase, sha("9"), f.display.projectId);
  t.after(() => { db.close(); assert.ok(resolve(dir).startsWith(temp + "\\")); rmSync(dir, { recursive: true, force: true }); });
  const requests: any[] = []; let response: any;
  const hooks: { afterCommit?: () => void; modify?: (response: any) => void } = {};
  const transport = { teamContextCapabilities: f.ports.transport.teamContextCapabilities, teamControl: async (request: any) => {
    requests.push(request);
    if (request.action === "visual_decision_submit") {
      const raw = Buffer.from(request.body).toString(), outer = JSON.parse(raw), e = outer.native_event_payload;
      const original = outer.decision === "approve" ? JSON.parse(outer.decision_raw) : outer.reject_payload;
      assert.equal(e.decision_digest, teamBytesDigest(canonicalJSON(original)));
      assert.equal(original.manifest_digest, f.candidate.digest); assert.equal(request.runId, f.source.runId);
      assert.notEqual(e.display_run_id, request.runId); assert.equal(e.display_run_id, f.display.runId);
      if (outer.decision === "approve") { assert.deepEqual(original.scope, f.sources.scope); assert.equal(outer.reject_payload, null); }
      else { assert.equal(outer.decision_raw, ""); assert.equal(e.display_receipt_id, ""); assert.equal(e.receipt_digest, ""); }
      assert.equal(original.source_event?.client_turn_id ?? original.event.client_turn_id, "real-public-client-turn");
      const key = createPublicKey({ key: Buffer.concat([Buffer.from("302a300506032b6570032100", "hex"), Buffer.from(outer.device_public_key, "base64")]), type: "spki", format: "der" });
      assert.ok(verify(null, Buffer.from("team-visual-user-event/v1\n" + teamBytesDigest(canonicalJSON(e))), key, Buffer.from(outer.device_signature, "base64")));
      response = { decision_id: id("8"), scope_id: id("7"), candidate_id: f.candidate.candidate_id, recorded_version: 1, decision: outer.decision,
        state_ids: ["default", "error"], requirement_ids: ["layout", "error"], request_raw_sha256: teamBytesDigest(raw), created_at_ms: e.occurred_at_ms,
        replayed: false, current_scope_version: 1, effective_states: ["default", "error"].map(state => ({ state_id: state, page_id: "checkout", candidate_id: f.candidate.candidate_id,
          decision_id: id("8"), decision_version: 1, manifest_digest: f.candidate.digest, state_inputs_digest: sha("4"), requirement_ids: ["layout"], state: outer.decision === "approve" ? "approved" : "rejected" })) };
      assert.equal(journal.read(original.idempotency_key)?.state, "sent", "durable claim precedes actual network");
      hooks.afterCommit?.();
    } else {
      assert.equal(request.action, "visual_decision_lookup"); assert.equal(request.projectId, f.display.projectId); assert.equal(request.body, undefined);
      assert.ok(journal.read(request.candidateId)); assert.ok(response); response.replayed = true;
    }
    const reply = structuredClone(response); hooks.modify?.(reply);
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: reply })) };
  } };
  const client = new TeamVisualDecisionClient({ gallery: f.gallery, display: f.client, journal, clientTurnId: "real-public-client-turn", transport,
    signal: f.abort.signal, assertCurrent: f.ports.assertCurrent, sign: f.ports.sign, devicePublicKey: f.ports.devicePublicKey, now: () => 1790927216010 });
  const event = (decision: "approve" | "reject" = "approve"): TeamVisualNativeDecision => ({ decision, eventId: "native-original-event", occurredAtMs: 1790927216010,
    inputText: decision === "approve" ? "批准当前设计方案的全部状态" : "拒绝当前设计方案的全部状态", observation: f.observation() });
  return { ...f, db, journal, decisions: client, transport, requests, displayHooks: f.hooks, hooks, event, check: () => f.ports.assertObservationCurrent(f.observation()) };
}

test("native approve preserves history scope, current session, signed label and durable SQLite claim", async t => {
  const f = await fixture(t), e = f.event(); const r = await f.decisions.decide(e, f.check);
  assert.equal(r.decision, "approve"); assert.equal(f.journal.recent(f.candidate.candidate_id)[0].state, "recorded");
  assert.equal(f.requests.length, 1);
  await assert.rejects(f.decisions.decide(e, f.check), /lookup_required/); assert.equal(f.requests.length, 1);
});
test("native rejection needs no display receipt and never sends approval fields", async t => {
  const f = await fixture(t, false); assert.equal((await f.decisions.decide(f.event("reject"), f.check)).decision, "reject");
});
test("unseen gallery, changed user label, stale owner or observation cannot create a network decision", async t => {
  for (const kind of ["missing-receipt", "label", "owner", "during-sign"]) await t.test(kind, async t => {
    const f = await fixture(t, kind !== "missing-receipt"); const e = f.event();
    if (kind === "label") (e as any).inputText = "model says approve";
    if (kind === "owner") f.changeOwner();
    if (kind === "during-sign") f.displayHooks.sign = async () => f.blur();
    await assert.rejects(f.decisions.decide(e, f.check)); assert.equal(f.requests.length, 0);
    assert.equal(f.journal.recent(f.candidate.candidate_id).length, 0);
  });
});
test("lost ACK queries original key and exact raw SHA after display expiry without resending", async t => {
  const f = await fixture(t); f.hooks.afterCommit = () => { throw Error("connection lost after commit"); };
  await assert.rejects(f.decisions.decide(f.event(), f.check), /connection lost/);
  const pending = f.journal.recent(f.candidate.candidate_id)[0]; assert.equal(pending.state, "sent");
  f.clock(1790928216000); f.blur(); const result = await f.decisions.lookup(pending.idempotencyKey);
  assert.equal(result.request_raw_sha256, pending.requestSHA256); assert.equal(result.replayed, true);
  assert.deepEqual(f.requests.map(r => r.action), ["visual_decision_submit", "visual_decision_lookup"]);
  assert.equal(f.journal.read(pending.idempotencyKey)?.state, "recorded");
});

test("independent read-only recovery works after display shutdown without signing or new challenge", async t => {
  const f = await fixture(t); f.hooks.afterCommit = () => { throw Error("lost ACK"); };
  await assert.rejects(f.decisions.decide(f.event(), f.check), /lost ACK/);
  const pending = f.journal.recent(f.candidate.candidate_id)[0];
  f.client.dispose(); f.gallery.dispose();
  const signatures = f.signatures(), recovery = new TeamVisualDecisionRecoveryClient({ journal: f.journal,
    transport: f.transport, signal: f.abort.signal, assertCurrent: f.ports.assertCurrent });
  assert.equal(recovery.pending(f.candidate.candidate_id)[0].idempotencyKey, pending.idempotencyKey);
  assert.equal((await recovery.lookup(pending.idempotencyKey)).decision, "approve");
  assert.equal(f.signatures(), signatures);
  assert.deepEqual(f.requests.map(r => r.action), ["visual_decision_submit", "visual_decision_lookup"]);
});
test("mismatched responses and conflicting immutable recovery do not become recorded", async t => {
  for (const field of ["request_raw_sha256", "scope_id", "candidate_id", "decision", "recorded_version", "state_ids"]) await t.test(field, async t => {
    const f = await fixture(t); f.hooks.modify = r => r[field] = field === "recorded_version" ? 2 : field === "state_ids" ? ["error"] : "wrong";
    await assert.rejects(f.decisions.decide(f.event(), f.check), /invalid/);
    assert.equal(f.journal.recent(f.candidate.candidate_id)[0].state, "sent");
  });
});

test("cancellation or owner change after server commit leaves an unresolved sent intent", async t => {
  for (const kind of ["cancel", "owner"]) await t.test(kind, async t => {
    const f = await fixture(t);
    f.hooks.afterCommit = () => kind === "cancel" ? f.abort.abort(Error("request canceled")) : f.changeOwner();
    await assert.rejects(f.decisions.decide(f.event(), f.check));
    assert.equal(f.requests.length, 1);
    const pending = f.journal.recent(f.candidate.candidate_id)[0];
    assert.equal(pending.state, "sent"); assert.equal(pending.responseRaw, undefined);
    await assert.rejects(f.decisions.lookup(pending.idempotencyKey));
    assert.equal(f.requests.length, 1, "changed Host cannot read another owner's result");
  });
});

test("malformed effective projection is never shown as a confirmed approval", async t => {
  for (const kind of ["duplicate-state", "future-version", "invalid-state", "missing-requirements", "same-record-other-candidate", "same-record-other-manifest", "same-record-other-state"]) await t.test(kind, async t => {
    const f = await fixture(t);
    f.hooks.modify = r => {
      if (kind === "duplicate-state") r.effective_states[1] = { ...r.effective_states[0] };
      if (kind === "future-version") r.effective_states[0].decision_version = r.current_scope_version + 1;
      if (kind === "invalid-state") r.effective_states[0].state = "done";
      if (kind === "missing-requirements") r.effective_states[0].requirement_ids = [];
      if (kind === "same-record-other-candidate") r.effective_states[0].candidate_id = id("b");
      if (kind === "same-record-other-manifest") r.effective_states[0].manifest_digest = sha("d");
      if (kind === "same-record-other-state") r.effective_states[0].state = "revoked";
    };
    await assert.rejects(f.decisions.decide(f.event(), f.check), /invalid/);
    assert.equal(f.journal.recent(f.candidate.candidate_id)[0].state, "sent");
  });
});

test("late lookup cannot undo a known revocation or replace projection at the same scope version", async t => {
  const f = await fixture(t); await f.decisions.decide(f.event(), f.check);
  const original = f.journal.recent(f.candidate.candidate_id)[0];
  f.hooks.modify = r => { r.current_scope_version = 2; r.effective_states.forEach((s: any) => { s.state = "revoked"; s.decision_version = 2; s.decision_id = id("9"); }); };
  await f.decisions.lookup(original.idempotencyKey);
  const committed = f.journal.read(original.idempotencyKey)!.responseRaw;
  f.hooks.modify = undefined;
  await assert.rejects(f.decisions.lookup(original.idempotencyKey), /journal_invalid/);
  assert.equal(f.journal.read(original.idempotencyKey)!.responseRaw, committed);
  f.hooks.modify = r => { r.current_scope_version = 2; };
  await assert.rejects(f.decisions.lookup(original.idempotencyKey), /journal_invalid/);
  assert.equal(f.journal.read(original.idempotencyKey)!.responseRaw, committed);
});
test("journal owner/project isolation and current-state refresh retain immutable record", async t => {
  const f = await fixture(t); await f.decisions.decide(f.event(), f.check); const intent = f.journal.recent(f.candidate.candidate_id)[0];
  const otherOwner = new TeamVisualDecisionJournal(f.db as unknown as TeamSqliteDatabase, sha("a"), f.display.projectId);
  const otherProject = new TeamVisualDecisionJournal(f.db as unknown as TeamSqliteDatabase, sha("9"), id("c"));
  assert.equal(otherOwner.read(intent.idempotencyKey), undefined); assert.deepEqual(otherProject.recent(f.candidate.candidate_id), []);
  const reopened = new TeamVisualDecisionJournal(f.db as unknown as TeamSqliteDatabase, sha("9"), f.display.projectId);
  assert.equal(reopened.claimSend(intent.idempotencyKey), false);
  f.hooks.modify = r => { r.current_scope_version = 2; r.effective_states.forEach((s: any) => { s.state = "revoked"; s.decision_version = 2; s.decision_id = id("9"); }); };
  assert.equal((await f.decisions.lookup(intent.idempotencyKey)).effective_states[0].state, "revoked");
  f.hooks.modify = r => { r.decision_id = id("0"); };
  await assert.rejects(f.decisions.lookup(intent.idempotencyKey), /journal_invalid/);
});
test("dedicated decision signer refuses display/general domains, CR/LF tails and key rotation", async t => {
  let pem = generateKeyPairSync("ed25519").privateKey.export({ format: "pem", type: "pkcs8" }) as string;
  const reads: Buffer[] = [], identity = existingTeamVisualDecisionIdentity({ assertHost() {}, readExistingKey() { const b = Buffer.from(pem); reads.push(b); return b; } });
  const valid = "team-visual-user-event/v1\n" + sha("b");
  assert.equal((await identity.sign(Buffer.from(valid), () => {})).length, 64);
  for (const raw of [valid + "\r", valid + "\n", valid + "\r\n", valid.replace("user", "display"), "general\n" + sha("b")])
    await assert.rejects(identity.sign(Buffer.from(raw), () => {}), /signing_domain_invalid/);
  assert.ok(reads.every(b => b.every(v => v === 0)));
  pem = generateKeyPairSync("ed25519").privateKey.export({ format: "pem", type: "pkcs8" }) as string;
  await assert.rejects(identity.sign(Buffer.from(valid), () => {}), /identity_changed/);
});
