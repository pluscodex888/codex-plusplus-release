import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, writeFileSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { TeamPublicBindingRegistry, type PublicTeamNativeIntent } from "../src/team/team-public-binding";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import type { TeamSystemPauseResumeProof } from "../src/team/team-handoff-ack-recovery";

function fixture(t: { after(fn: () => void): void }) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^G:\\team-scratch(?:\\|$)/i);
  const root = mkdtempSync(join(temp, "original-resume-binding-"));
  t.after(() => { assert.ok(root.startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  const cwd = join(root, "workspace"), home = join(root, "home"); mkdirSync(cwd); mkdirSync(home);
  const threadId = "original-thread", path = join(home, "rollout.jsonl");
  writeFileSync(path, JSON.stringify({ type: "session_meta", payload: { id: threadId, cwd } }) + "\n");
  const owner = { accountScope: "a".repeat(64) } as TeamOwnerScopeSnapshot;
  let identity = {}, active = true, currentOwner = owner;
  const registry = new TeamPublicBindingRegistry({ nativeHome: home, resolveRollout: async () => path,
    currentBridge: () => ({ identity, scope: async () => currentOwner, assertScope(scope) { if (!active || scope !== currentOwner) throw new Error("owner_stale"); } }) });
  const intent: PublicTeamNativeIntent = { requestId: "native-request", threadId, model: "team:7", cwd,
    input: [{ type: "text", text: "恢复原任务", text_elements: [] }] };
  return { registry, owner, intent, switchBridge: () => { identity = {}; }, logout: () => { active = false; },
    rotateOwner: () => { currentOwner = { ...owner }; },
    resolve: () => registry.resolve(intent.model, { session_id: threadId }, owner) };
}

test("ordinary continuation text and lookalike input fields never authorize original run resume", async t => {
  const f = fixture(t);
  f.registry.capture({ ...f.intent, originalRunResume: { runId: "b".repeat(32) } } as PublicTeamNativeIntent);
  f.registry.acceptStarted(f.intent.threadId, f.intent.requestId, "ordinary-native-turn");
  assert.equal((await f.resolve()).originalRunResume, undefined);
});

test("exact system-pause permission is copied only through the one-use original resume control",async t=>{
  const f=fixture(t),runId="b".repeat(32),stopRaw=canonicalJSON({run_id:runId,thread_id:f.intent.threadId,reason:"pause",at_ms:1234});
  const proof:TeamSystemPauseResumeProof={schema:"team-system-pause-resume/v1",runId,threadId:f.intent.threadId,commitId:"old-commit",contextReceiptId:"old-receipt",
    stopRaw,stopDigest:teamBytesDigest(stopRaw),stopEventSequence:0,evidenceDigest:"c".repeat(64),runVersion:2,workerEpoch:2,authorizedEventSequence:38};
  f.registry.capture({...f.intent,originalRunResume:{runId,systemPauseResume:proof}} as PublicTeamNativeIntent);
  f.registry.acceptStarted(f.intent.threadId,f.intent.requestId,"ordinary-native");assert.equal((await f.resolve()).originalRunResume,undefined);
  const expected=structuredClone(proof),control=f.registry.originalRunResumeControl(f.intent,runId,f.owner,undefined,proof);
  proof.evidenceDigest="d".repeat(64);f.registry.capture(f.intent,undefined,control);f.registry.acceptStarted(f.intent.threadId,f.intent.requestId,"explicit-resume");
  const binding=await f.resolve();assert.deepEqual(binding.originalRunResume?.systemPauseResume,expected);assert.ok(Object.isFrozen(binding.originalRunResume?.systemPauseResume));
  assert.throws(()=>f.registry.capture(f.intent,undefined,control),/control_changed/);
  assert.throws(()=>f.registry.originalRunResumeControl(f.intent,runId,f.owner,undefined,{...expected,threadId:"other"}),/control_invalid/);
});

test("explicit control binds exact native request and waits for its actual started receipt before HTTP binding", async t => {
  const f = fixture(t), runId = "b".repeat(32);
  const control = f.registry.originalRunResumeControl(f.intent, runId, f.owner);
  let checked = 0;
  f.registry.capture(f.intent, () => { checked++; }, control);
  f.registry.acceptStarted(f.intent.threadId, "different-request", "wrong-native-turn");
  const pending = f.resolve();
  f.registry.acceptStarted(f.intent.threadId, f.intent.requestId, "current-native-turn");
  const binding = await pending;
  assert.deepEqual(binding.originalRunResume, { runId }); assert.equal(binding.nativeTurnId, "current-native-turn");
  assert.equal(binding.requestId, f.intent.requestId); assert.equal(binding.threadId, f.intent.threadId);
  assert.ok(Object.isFrozen(binding.originalRunResume)); binding.assertNativeCapability!(); assert.equal(checked, 1);
  assert.throws(() => f.registry.capture(f.intent, undefined, control), /control_changed/);
});
test("report correction observation is copied into the one-use trusted control, never read from native input", async t => {
  const f = fixture(t), reportRejection = { reportDigest: "c".repeat(64), status: 422 as const,
    bodyRaw: '{"error":{"code":"team_role_evidence_required"}}' };
  const original = structuredClone(reportRejection);
  const control = f.registry.originalRunResumeControl(f.intent, "b".repeat(32), f.owner,
    { reportCorrectionAttemptId: "original-attempt", reportRejection });
  reportRejection.bodyRaw = "changed after admission";
  f.registry.capture(f.intent, undefined, control); f.registry.acceptStarted(f.intent.threadId, f.intent.requestId, "correction-consumer");
  const binding = await f.resolve();
  assert.deepEqual(binding.originalRunResume, { runId: "b".repeat(32), reportCorrectionAttemptId: "original-attempt", reportRejection: original });
  assert.throws(() => f.registry.capture(f.intent, undefined, control), /control_changed/);
});

test("report successor receipt crosses only the one-use trusted binding and stays distinct from old correction", async t => {
  const f=fixture(t),runId="b".repeat(32),proof='{"boundary":"synthetic"}';
  const receipt={proof,result:{schema:"team-report-correction-not-forwarded-reconciliation/v1",run_id:runId,evidence_digest:teamBytesDigest(proof)}};
  const original=structuredClone(receipt);
  const control=f.registry.originalRunResumeControl(f.intent,runId,f.owner,{reportCorrectionAttemptId:"original-attempt",reportSuccessorReceipt:receipt,completionBoundary:"source_handoff_ack"});
  receipt.proof="changed";receipt.result.run_id="changed";
  f.registry.capture(f.intent,undefined,control);f.registry.acceptStarted(f.intent.threadId,f.intent.requestId,"successor-consumer");
  const binding=await f.resolve();assert.deepEqual(binding.originalRunResume?.reportSuccessorReceipt,original);
  assert.equal(binding.originalRunResume?.reportCorrectionCompletionBoundary,"source_handoff_ack");
  assert.throws(()=>f.registry.capture(f.intent,undefined,control),/control_changed/);
  assert.throws(()=>f.registry.originalRunResumeControl(f.intent,runId,f.owner,{reportCorrectionAttemptId:"original-attempt",reportSuccessorReceipt:receipt}),/successor_control_invalid/);
});

test("original control rejects any request thread model input or cwd replacement and consumes the permission", t => {
  const f = fixture(t);
  for (const changed of [ { requestId: "replacement" }, { threadId: "replacement" }, { model: "team:8" },
    { input: [{ type: "text", text: "new user supplement" }] }, { cwd: join(f.intent.cwd!, "other") } ]) {
    const control = f.registry.originalRunResumeControl(f.intent, "b".repeat(32), f.owner);
    assert.throws(() => f.registry.capture({ ...f.intent, ...changed }, undefined, control), /control_changed/);
    assert.throws(() => f.registry.capture(f.intent, undefined, control), /control_changed/);
  }
});

test("original control fails closed on bridge and owner changes without clearing a newer user turn", async t => {
  const f = fixture(t), control = f.registry.originalRunResumeControl(f.intent, "b".repeat(32), f.owner);
  f.switchBridge(); assert.throws(() => f.registry.capture(f.intent, undefined, control), /control_changed/);
  const rotated = f.registry.originalRunResumeControl(f.intent, "b".repeat(32), f.owner);
  f.rotateOwner(); assert.throws(() => f.registry.capture(f.intent, undefined, rotated), /owner_stale/);
  f.registry.capture({ ...f.intent, requestId: "new-user-request" });
  f.registry.discard(f.intent.threadId, f.intent.requestId);
  assert.equal(f.registry.capturedRequestId(f.intent.threadId), "new-user-request");
  f.registry.discard(f.intent.threadId, "new-user-request"); assert.equal(f.registry.capturedRequestId(f.intent.threadId), undefined);
});
