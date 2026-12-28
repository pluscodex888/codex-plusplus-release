import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { mkdtempSync, mkdirSync, writeFileSync, readFileSync, existsSync, rmSync, symlinkSync } from "node:fs";
import { join, resolve } from "node:path";
import { deflateSync } from "node:zlib";
import { randomUUID } from "node:crypto";
import { execFileSync } from "node:child_process";
import { DatabaseSync } from "node:sqlite";
import { TeamNativeImageTools, TEAM_IMAGE_TOOLS, parseTeamImageToolArgs } from "../src/team/team-native-image-tools";
import { TeamOwnedTools, teamOwnedToolsForWorker } from "../src/team/team-owned-tools";
import { TeamContextStore } from "../src/team/team-context-store";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { teamBytesDigest, canonicalJSON } from "../src/team/team-context-protocol";
import { TeamProviderHistory } from "../src/team/team-provider-history";
import { TeamPreToolGate, type TeamToolAuthority } from "../src/team/team-pre-tool-gate";
import { TeamOwnedToolDispatcher } from "../src/team/team-owned-tool-dispatcher";
import { OwnedTeamAppServer } from "../src/team/team-owned-app-server";

const worker = "D:\\team-scratch\\pc-image-tools-20261001\\image-tools-worker.exe";
// Test artifacts must stay on the registered SSD build volume. CI shells can
// expose C:\\Windows\\TEMP, which is not an acceptable project test root.
const testTemp = resolve(process.env.CODEX_TEST_TEMP_ROOT ?? "D:\\team-scratch\\runtime-test-temp");
mkdirSync(testTemp, { recursive: true });
function crc(bytes: Buffer) { let n = 0xffffffff; for (const b of bytes) { n ^= b; for (let i = 0; i < 8; i++) n = (n >>> 1) ^ (n & 1 ? 0xedb88320 : 0); } return (n ^ 0xffffffff) >>> 0; }
function png(w = 7, h = 5) { const chunk = (type: string, data: Buffer) => { const raw = Buffer.concat([Buffer.from(type), data]), out = Buffer.alloc(data.length + 12); out.writeUInt32BE(data.length); raw.copy(out, 4); out.writeUInt32BE(crc(raw), out.length - 4); return out; };
  const head = Buffer.alloc(13); head.writeUInt32BE(w); head.writeUInt32BE(h, 4); head[8] = 8; head[9] = 6;
  const pixels = Buffer.alloc(h * (1 + 4 * w)); for (let y = 0; y < h; y++) for (let x = 0; x < w; x++) { const i = y * (1 + w * 4) + 1 + x * 4; pixels[i] = x; pixels[i + 1] = y; pixels[i + 2] = 31; pixels[i + 3] = (x + y) % 2 ? 127 : 255; }
  return Buffer.concat([Buffer.from("89504e470d0a1a0a", "hex"), chunk("IHDR", head), chunk("IDAT", deflateSync(pixels)), chunk("IEND", Buffer.alloc(0))]);
}
function fixture(t: TestContext) { const temp = testTemp; assert.match(temp, /^D:\\team-scratch\\/i); const root = mkdtempSync(join(temp, "image-tools-")), project = join(root, "project"); mkdirSync(join(project, "assets"), { recursive: true });
  const bytes = png(); writeFileSync(join(project, "source.png"), bytes); const physical = resolvePhysicalWorkspace(project); const port = new TeamNativeImageTools(worker, physical, join(root, "proof"));
  t.after(async () => { await port.stop(); assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  const args = { path: "source.png", source_sha256: teamBytesDigest(bytes), output_path: "assets/crop.png", rect: { x: 2, y: 1, width: 3, height: 2 } };
  return { root, project, physical, port, bytes, args, signal: new AbortController().signal, roots: [join(project, "assets")] };
}

test("capabilities keep old Worker and arbitrary shell unavailable", () => {
  assert.equal(teamOwnedToolsForWorker().some(t => t.logicalName === "inspect_image"), false);
  assert.equal(teamOwnedToolsForWorker("D:\\team-scratch\\pc-image-role-20261001\\image-test-worker.exe").some(t => t.logicalName === "inspect_image"), false);
  const tools = teamOwnedToolsForWorker(worker); assert.ok(tools.some(t => t.logicalName === "inspect_image")); assert.ok(tools.some(t => t.logicalName === "crop_image")); assert.equal(tools.some(t => t.logicalName === "exec_command"), false);
});
test("strict tool schemas deny paths, arbitrary execution, fractions and output overwrite", () => {
  for (const path of ["../outside.png", "https://x/a.png", "C:/x.png", ".git/a.png", "a\\x.png", "CON.png"]) assert.throws(() => parseTeamImageToolArgs("inspect_image", { path }), /invalid/);
  assert.throws(() => parseTeamImageToolArgs("inspect_image", { path: "a.png", command: "cmd" }), /invalid/);
  const good = { path: "a.png", source_sha256: "a".repeat(64), output_path: "b.png", rect: { x: 0, y: 0, width: 1, height: 1 } };
  assert.throws(() => parseTeamImageToolArgs("crop_image", { ...good, rect: { ...good.rect, x: .5 } }), /invalid/);
  assert.throws(() => parseTeamImageToolArgs("crop_image", { ...good, output_path: "A.PNG" }), /invalid/);
});
test("real fixed Worker inspect/crop has complete image and file facts; repeated proof does not republish", async t => {
  const f = fixture(t); const inspected = await f.port.execute("inspect_image", { path: "source.png" }, "a".repeat(64), [], f.signal, () => {}, () => {});
  const info = inspected.operationFacts as any; assert.equal(info.source.sha256, teamBytesDigest(f.bytes)); assert.equal(info.source.alpha_min, 127); assert.equal(info.source.has_transparency, true); assert.equal(info.preview.source_sha256, info.source.sha256);
  assert.equal((inspected.contentItems[1] as any).type, "inputImage"); assert.match((inspected.contentItems[1] as any).imageUrl, /^data:image\/png;base64,/);
  const result = await f.port.execute("crop_image", f.args, "b".repeat(64), f.roots, f.signal, () => {}, () => {}), fact = result.operationFacts as any;
  const output = readFileSync(join(f.project, f.args.output_path)); assert.equal(fact.output.sha256, teamBytesDigest(output)); assert.equal(fact.preview.source_sha256, fact.output.sha256); assert.equal(fact.output.source_sha256, info.source.sha256);
  assert.deepEqual(await f.port.execute("crop_image", f.args, "b".repeat(64), f.roots, f.signal, () => {}, () => {}), result);
  writeFileSync(join(f.project, f.args.output_path), "external edit"); await assert.rejects(f.port.execute("crop_image", f.args, "b".repeat(64), f.roots, f.signal, () => {}, () => {}), /commit_unknown/);
});
test("budget and changed authorization refuse crop at ready before any output", async t => {
  const f = fixture(t); await assert.rejects(f.port.execute("crop_image", f.args, "c".repeat(64), f.roots, f.signal, () => {}, () => { throw Error("team_history_too_large"); }), /history_too_large/); assert.equal(existsSync(join(f.project, f.args.output_path)), false);
  let checks = 0; await assert.rejects(f.port.execute("crop_image", f.args, "d".repeat(64), f.roots, f.signal, () => { if (++checks > 1) throw Error("owner changed"); }, () => {}), /owner changed/); assert.equal(existsSync(join(f.project, f.args.output_path)), false);
});
test("pre-ready image decode and SHA failures return a verified failure without writes or budget reservation", async t => {
  const f = fixture(t); writeFileSync(join(f.project, "invalid.png"), "not a PNG"); let reservations = 0;
  for (const [tool, args, code] of [["inspect_image", { path: "invalid.png" }, "team_image_format_unsupported"], ["inspect_image", { path: "source.png", expected_sha256: "0".repeat(64) }, "team_image_source_changed"], ["crop_image", { ...f.args, source_sha256: "0".repeat(64) }, "team_image_crop_invalid"]] as const) {
    const result = await f.port.execute(tool, args, teamBytesDigest(JSON.stringify(args)), f.roots, f.signal, () => {}, () => { reservations++; });
    assert.deepEqual(result, { success: false, contentItems: [{ type: "inputText", text: JSON.stringify({ error_code: code, state: "failed", may_have_written: false }) }] });
  }
  assert.equal(reservations, 0); assert.equal(existsSync(join(f.project, f.args.output_path)), false);
});
test("failed image frames require unique pre-ready framing, clean exit and unchanged authority", async t => {
  const f = fixture(t), template = await f.port.execute("crop_image", { ...f.args, output_path: "assets/template.png" }, "f".repeat(64), f.roots, f.signal, () => {}, () => {});
  const facts = structuredClone(template.operationFacts) as any; facts.output.path = f.args.output_path;
  writeFileSync(join(f.root, "ready.json"), JSON.stringify({ fact: facts, preview_base64: (template.contentItems[1] as any).imageUrl.split(",")[1] }));
  const source = `package main
import("bufio";"encoding/json";"os";"path/filepath";"time")
func main(){var c map[string]interface{};json.NewDecoder(bufio.NewReader(os.Stdin)).Decode(&c);k:=c["operation_key"].(string);mode:=k[0];e:=json.NewEncoder(os.Stdout);f:=map[string]interface{}{"version":1,"primitive":"windows-team-image-operation/v1","operation_key":k,"state":"failed","error_code":"team_image_crop_invalid"}
if mode=='8'{p,_:=os.Executable();b,_:=os.ReadFile(filepath.Join(filepath.Dir(p),"ready.json"));var r map[string]interface{};json.Unmarshal(b,&r);r["version"]=1;r["primitive"]=f["primitive"];r["operation_key"]=k;r["phase"]="ready";e.Encode(r);bufio.NewReader(os.Stdin).ReadString('\\n')}
if mode=='4'{f["fact"]=map[string]interface{}{"bad":true}};if mode=='5'{f["state"]="unknown"};if mode=='6'{f["operation_key"]="wrong"};if mode=='9'{f["error_code"]="team_image_crop_commit_unknown"}
e.Encode(f);if mode=='1'{os.Exit(7)};if mode=='2'{os.Stdout.WriteString(" ")};if mode=='3'{e.Encode(f)};if mode=='7'{time.Sleep(5*time.Second)};if mode=='a'{os.Stderr.WriteString("unexpected stderr")}}
`;
  const goFile = join(f.root, "fixture.go"), fakeWorker = join(f.root, "fixture.exe"); writeFileSync(goFile, source);
  execFileSync("go", ["build", "-o", fakeWorker, goFile], { windowsHide: true, cwd: f.root, env: { ...process.env, GOTOOLCHAIN: "go1.22.3", GOTMPDIR: testTemp, GOCACHE: "F:\\go-cache\\build", GOMODCACHE: "F:\\go-cache\\modules", GOPATH: "D:\\team-scratch\\go" } });
  const port = new TeamNativeImageTools(fakeWorker, f.physical, join(f.root, "fake-proof")); t.after(() => port.stop());
  for (const mode of ["1", "2", "3", "4", "5", "6", "8", "9", "a"]) await t.test(mode, () => assert.rejects(port.execute("crop_image", f.args, mode.repeat(64), f.roots, f.signal, () => {}, () => {})));
  await t.test("cancel", async () => { const cancel = new AbortController(); const timer = setTimeout(() => cancel.abort(Error("fixture canceled")), 30); try { await assert.rejects(port.execute("crop_image", f.args, "7".repeat(64), f.roots, cancel.signal, () => {}, () => {}), /canceled/); } finally { clearTimeout(timer); } });
  await t.test("authority", async () => { let checks = 0; await assert.rejects(port.execute("crop_image", f.args, "b".repeat(64), f.roots, f.signal, () => { if (++checks > 1) throw Error("owner changed"); }, () => {}), /owner changed/); });
  assert.equal(existsSync(join(f.project, f.args.output_path)), false);
});
test("source symlink, SHA mismatch, wrong workspace and missing output grant never publish", async t => {
  const f = fixture(t); symlinkSync(join(f.project, "source.png"), join(f.project, "alias.png"), "file");
  await assert.rejects(f.port.execute("inspect_image", { path: "alias.png" }, "1".repeat(64), [], f.signal, () => {}, () => {}));
  assert.equal((await f.port.execute("crop_image", { ...f.args, source_sha256: "0".repeat(64) }, "2".repeat(64), f.roots, f.signal, () => {}, () => {})).success, false);
  await assert.rejects(f.port.execute("crop_image", f.args, "3".repeat(64), [], f.signal, () => {}, () => {}), /commit_unknown/);
  const wrong = new TeamNativeImageTools(worker, { ...f.physical, physicalId: "0".repeat(64) }, join(f.root, "wrong")); await assert.rejects(wrong.execute("inspect_image", { path: "source.png" }, "4".repeat(64), [], f.signal, () => {}, () => {}), /workspace_changed/);
  assert.equal(existsSync(join(f.project, f.args.output_path)), false);
});
test("full history image budget refuses overflow and never shortens persisted prefix", () => {
  let saved: string | undefined; const history = new TeamProviderHistory({ scope: "fixture" }, JSON.stringify([{ type: "message", role: "user", content: "x".repeat(2 * 1024 * 1024 - 9000) }]), { readProviderHistory: () => saved, saveProviderHistory: (_id, old, next) => { assert.equal(old, saved); saved = next; } });
  assert.throws(() => history.assertImageReplyBudget("call", [{ type: "inputImage", imageUrl: "data:image/png;base64," + "a".repeat(2000) }]), /history_too_large/); assert.equal(saved, undefined);
});
test("multiple same-turn image replies reserve cumulatively across reopen; native HTTP absorbs each exactly once", () => {
  let saved: string | undefined; const journal = { readProviderHistory: () => saved, saveProviderHistory: (_id: string, old: string | undefined, next: string) => { assert.equal(old, saved); saved = next; } }, binding = { scope: "multiple-images" };
  const prefix = JSON.stringify([{ type: "message", role: "user", content: "x".repeat(2 * 1024 * 1024 - 150000) }]);
  let history = new TeamProviderHistory(binding, prefix, journal); const nativeUser = '{"type":"message","role":"user","content":"new input"}', calls = ["call_a", "call_b"].map(call_id => JSON.stringify({ type: "function_call", call_id, name: "team_crop_image", arguments: "{}" }));
  history.prepare([nativeUser], "step"); history.complete("step", calls);
  const reply = [{ type: "inputImage", imageUrl: "data:image/png;base64," + "a".repeat(90000) }]; history.assertImageReplyBudget("call_a", reply); const frozen = saved;
  history.assertImageReplyBudget("call_a", reply); assert.equal(saved, frozen, "same call reservation must be idempotent");
  history = new TeamProviderHistory(binding, prefix, journal); assert.throws(() => history.assertImageReplyBudget("call_b", reply), /history_too_large/); assert.equal(saved, frozen);
  assert.throws(() => history.assertImageReplyBudget("call_a", [{ type: "inputText", text: "changed" }]), /reply_changed/);
  const output = JSON.stringify({ type: "function_call_output", call_id: "call_a", output: [{ type: "input_image", image_url: (reply[0] as any).imageUrl, detail: "original" }] });
  history.prepare([nativeUser, ...calls, output], "step2"); assert.deepEqual(JSON.parse(saved!).imageReplies, {}); assert.ok(saved!.includes("call_a"));
});
test("concurrent real Worker crop ready events share the durable image budget before writing", async t => {
  const f = fixture(t); let saved: string | undefined;
  const history = new TeamProviderHistory({ scope: "concurrent-crops" }, JSON.stringify([{ type: "message", role: "user", content: "x".repeat(2 * 1024 * 1024 - 12000) }]), {
    readProviderHistory: () => saved, saveProviderHistory: (_id, old, next) => { assert.equal(old, saved); saved = next; } });
  const results = await Promise.allSettled(["a", "b"].map(letter => f.port.execute("crop_image", { ...f.args, output_path: `assets/${letter}.png` }, letter.repeat(64), f.roots, f.signal, () => {}, result => history.assertImageReplyBudget("call_" + letter, result.contentItems))));
  assert.equal(results.filter(v => v.status === "fulfilled").length, 1); assert.equal(results.filter(v => v.status === "rejected" && /team_history_too_large/.test(String(v.reason))).length, 1);
  assert.equal(["a", "b"].filter(letter => existsSync(join(f.project, `assets/${letter}.png`))).length, 1); assert.equal(Object.keys(JSON.parse(saved!).imageReplies).length, 1);
});
test("native image output must retain frozen facts and image before absorbing its reservation", async t => {
  const text = '{"schema":"team-image-operation/v1","proof":"frozen"}', image = "data:image/png;base64,AAAA";
  const expected = [{ type: "input_text", text }, { type: "input_image", image_url: image, detail: "auto" }];
  for (const [name, output] of Object.entries({ missing: [expected[0]], replaced: [expected[0], { ...expected[1], image_url: "data:image/png;base64,BBBB" }], facts: [{ ...expected[0], text: "changed" }, expected[1]], reordered: [...expected].reverse() })) await t.test(name, () => {
    let saved: string | undefined; const binding = { scope: name }, journal = { readProviderHistory: () => saved, saveProviderHistory: (_id: string, old: string | undefined, next: string) => { assert.equal(old, saved); saved = next; } };
    let history = new TeamProviderHistory(binding, "[]", journal); const call = '{"type":"function_call","call_id":"call_image","name":"team_inspect_image","arguments":"{}"}';
    history.prepare([], "step"); history.complete("step", [call]); history.assertImageReplyBudget("call_image", [{ type: "inputText", text }, { type: "inputImage", imageUrl: image }]); const frozen = saved;
    assert.throws(() => history.prepare([call, JSON.stringify({ type: "function_call_output", call_id: "call_image", output })], "next"), /team_image_reply_changed/);
    assert.equal(saved, frozen, "rejection must preserve the reservation and previously committed history");
    history = new TeamProviderHistory(binding, "[]", journal);
    history.prepare([call, JSON.stringify({ type: "function_call_output", call_id: "call_image", id: "native-output-id", output: expected, metadata: { native: true } })], "next");
    assert.deepEqual(JSON.parse(saved!).imageReplies, {}, "normal native detail and generated metadata may vary");
  });
});
test("real SQLite lost result ACK reopens and resends only frozen facts, never the crop", t => sqliteImageResultRecovery(t));
test("real SQLite lost failed result ACK reopens without reexecuting the invalid crop", t => sqliteImageResultRecovery(t, true));
async function sqliteImageResultRecovery(t: TestContext, knownFailure = false) {
  const f = fixture(t), file = join(f.root, "recovery.sqlite"), registration = { accountScope: "a".repeat(64), workspaceId: "workspace", workspaceEpoch: "epoch", projectKey: "project", physical: f.physical };
  const open = () => new TeamContextStore(new DatabaseSync(file) as unknown as TeamSqliteDatabase, registration, { externalWriterCASVerified: false, read: () => null, compareAndReplace: () => "unknown", inspectCommit: () => "unknown" });
  let store = open(), calls = 0, lost = true; const reports: string[] = [], grant = { run_id: "a".repeat(32), task_id: "b".repeat(32), grant_id: "c".repeat(32), grant_token: "synthetic-only", client_instance_id: "client", model: "gpt-5.6-sol", reasoning_effort: "high", bundle_digest: "d".repeat(64) };
  const auth: TeamToolAuthority = { ownerScope: registration.accountScope, authGeneration: "generation", executionId: grant.run_id, workspaceEpoch: "epoch", grantId: grant.grant_id, grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 60000, frozen: false, allowedTools: ["crop_image"], allowedEffects: ["write"], canonicalWriteRoots: f.roots, allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false };
  const make = () => { const gate = new TeamPreToolGate(() => auth, store, () => {}), handlers = new TeamOwnedTools(f.project, () => auth, () => { throw Error("no shell"); }, f.signal, process.execPath, worker, op => gate.assertAuthorized(op), { physical: f.physical, proofDirectory: join(f.root, "proof"), assertReplyBudget() {} });
    return new TeamOwnedToolDispatcher({ grant, gate, journal: store, assertOwnerScope() {}, toolAliases: { team_crop_image: "crop_image" }, operation: (c, k) => handlers.operation(c, k), execute: c => { calls++; return handlers.execute(c); }, transport: { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async r => {
      const raw = Buffer.from(r.body!).toString(), body = JSON.parse(raw); if (r.action === "operation_result") { reports.push(raw); if (lost) return { status: 503, body: Buffer.from('{"success":false}') }; }
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, ...(r.action === "operation_admit" ? { data: { operation_id: "e".repeat(32), operation_key: body.operation_key, state: "admitted" } } : {}) })) };
    } } }); };
  const call = { threadId: "thread", turnId: "turn", callId: "crop", tool: "team_crop_image", args: knownFailure ? { ...f.args, source_sha256: "0".repeat(64) } : f.args };
  try {
    await assert.rejects(make().execute(call), /result_pending/); const before = knownFailure ? undefined : readFileSync(join(f.project, f.args.output_path)); assert.equal(calls, 1); assert.equal(store.pendingOutbox().length, 1);
    store.close(); store = open(); lost = false; const recovered = make(), pending = store.pendingOutbox()[0]; await recovered.deliverResult(pending.eventId, pending.payload);
    assert.equal(store.pendingOutbox().length, 0); assert.equal(reports[0], reports[1]); assert.equal(reports[1].includes("base64"), false);
    await assert.rejects(recovered.execute(call), /existing operation must be reconciled/); assert.equal(calls, 1);
    if (knownFailure) { assert.equal(existsSync(join(f.project, f.args.output_path)), false); assert.equal(JSON.parse(reports[0]).state, "failed"); assert.equal(JSON.parse(reports[0]).result.artifacts, undefined); assert.equal(JSON.parse(reports[0]).result.operationFacts, undefined); }
    else assert.deepEqual(readFileSync(join(f.project, f.args.output_path)), before);
  } finally { store.close(); }
}

function sse(item: any) { return [{ type: "response.created", response: { id: "r", status: "in_progress", output: [] } }, { type: "response.output_item.added", output_index: 0, item }, { type: "response.output_item.done", output_index: 0, item }, { type: "response.completed", response: { id: "r", status: "completed", output: [item], usage: { input_tokens: 1, output_tokens: 1, total_tokens: 2 } } }].map(e => `event: ${e.type}\ndata: ${JSON.stringify(e)}\n\n`).join(""); }
test("actual pinned native lead-art loop receives both image tools, full call/result IDs, and image content on next request", { timeout: 30000 }, t => nativeImageLoop(t));
test("actual pinned native loop can correct a verified failed image argument on its next request", { timeout: 30000 }, t => nativeImageLoop(t, true));
async function nativeImageLoop(t: TestContext, knownFailure = false) {
  const f = fixture(t), store = new TeamContextStore(new DatabaseSync(join(f.root, "journal.sqlite")) as unknown as TeamSqliteDatabase,
    { accountScope: "a".repeat(64), workspaceId: "workspace", workspaceEpoch: "epoch", projectKey: "project", physical: f.physical }, { externalWriterCASVerified: false, read: () => null, compareAndReplace: () => "unknown", inspectCommit: () => "unknown" });
  const bundle = { ready: true, run_id: "a".repeat(32), task_id: "b".repeat(32), contract: { version: "team-lead-art/v1" }, role_snapshot: { role_key: "lead_art", effective_model: "gpt-5.6-sol", reasoning_effort: "high" } }, bd = teamBytesDigest(canonicalJSON(bundle));
  const grant = { run_id: bundle.run_id, task_id: bundle.task_id, grant_id: "c".repeat(32), grant_token: "synthetic-local-only", client_instance_id: "client", model: "gpt-5.6-sol", reasoning_effort: "high", bundle_digest: bd };
  const history = new TeamProviderHistory({ owner: "owner", run: grant.run_id, task: grant.task_id, generation: "images" }, "[]", store);
  const auth: TeamToolAuthority = { ownerScope: "a".repeat(64), authGeneration: "login", executionId: grant.run_id, workspaceEpoch: "epoch", grantId: grant.grant_id, grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 60000, frozen: false, allowedTools: ["inspect_image", "crop_image"], allowedEffects: ["read", "write"], canonicalWriteRoots: f.roots, allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false };
  let runtime!: OwnedTeamAppServer; const gate = new TeamPreToolGate(() => auth, store, () => {}), controls: any[] = [], requests: any[] = [];
  const handler = new TeamOwnedTools(f.project, () => auth, () => runtime, f.signal, process.execPath, worker, op => gate.assertAuthorized(op), { physical: f.physical, proofDirectory: join(f.root, "native-proof"), assertReplyBudget: (id, reply) => history.assertImageReplyBudget(id, reply.contentItems) });
  const dispatcher = new TeamOwnedToolDispatcher({ grant, gate, journal: store, assertOwnerScope() {}, toolAliases: { team_inspect_image: "inspect_image", team_crop_image: "crop_image" }, operation: (call, id) => handler.operation(call, id), execute: call => handler.execute(call),
    transport: { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => { const body = JSON.parse(Buffer.from(request.body!).toString()); controls.push({ action: request.action, body }); return { status: 200, body: Buffer.from(JSON.stringify({ success: true, ...(request.action === "operation_admit" ? { data: { operation_id: String(controls.length).repeat(32), operation_key: body.operation_key, state: "admitted" } } : {}) })) }; } } });
  let done!: () => void, fail!: (e: unknown) => void; const terminal = new Promise<void>((r, j) => { done = r; fail = j; });
  runtime = new OwnedTeamAppServer({ executable: "D:\\test\\9117940\\app\\resources\\codexpp-codex-original.exe", accountHome: join(f.root, "home"), cwd: f.project, assertOwnerScope() {}, historyJournal: store, toolDispatcher: dispatcher,
    provider: { grant, tools: TEAM_IMAGE_TOOLS, history, assertAuthority() {}, nextStepIdempotencyKey: randomUUID, forward: async raw => {
      const request = JSON.parse(raw); requests.push(request); assert.deepEqual(request.tools.map((v: any) => v.name), ["team_inspect_image", "team_crop_image"]);
      const n = requests.length - (knownFailure ? 1 : 0), item = n === 0 ? { type: "function_call", id: "fc_bad_crop", call_id: "call_bad_crop", name: "team_crop_image", arguments: JSON.stringify({ ...f.args, source_sha256: "0".repeat(64) }) }
        : n === 1 ? { type: "function_call", id: "fc_inspect", call_id: "call_inspect", name: "team_inspect_image", arguments: JSON.stringify({ path: "source.png" }) }
        : n === 2 ? { type: "function_call", id: "fc_crop", call_id: "call_crop", name: "team_crop_image", arguments: JSON.stringify(f.args) }
          : { type: "message", id: "msg_done", role: "assistant", content: [{ type: "output_text", text: "IMAGE_TOOL_LOOP_DONE", annotations: [] }] };
      return new Response(sse(item), { headers: { "Content-Type": "text/event-stream", "X-AiOpenTool-Team-Step-Id": String(n).repeat(32) } });
    } }, onFailure: fail, onNotification: (method, p) => { if (method === "turn/completed") (p.turn as any).status === "completed" ? done() : fail(Error("native failed")); } });
  try {
    await runtime.start(); const thread = await runtime.createRoleThread({ ...bundle, bundle_digest: bd }, "[]"); await runtime.startTurn(thread, "Use the actual supplied image tools then finish."); await terminal;
    const offset = knownFailure ? 1 : 0; assert.equal(requests.length, 3 + offset);
    for (const [index, call] of [[1, "call_inspect"], [2, "call_crop"]] as const) { const output = requests[index + offset].input.filter((v: any) => v.type === "function_call_output" && v.call_id === call); assert.equal(output.length, 1); assert.ok(Array.isArray(output[0].output)); const image = output[0].output.find((v: any) => v.type === "input_image"); assert.match(image?.image_url, /^data:image\/png;base64,/); const facts = JSON.parse(output[0].output.find((v: any) => v.type === "input_text").text); assert.equal(teamBytesDigest(Buffer.from(image.image_url.split(",")[1], "base64")), facts.preview.sha256); }
    assert.ok(history.markNativeTerminal().includes("call_crop")); const results = controls.filter(v => v.action === "operation_result"); assert.equal(results.length, 2 + offset); assert.equal(results[offset].body.result.facts.schema, "team-image-operation/v1"); assert.equal(JSON.stringify(results).includes("base64"), false); assert.equal(results[1 + offset].body.result.artifacts[0].digest, teamBytesDigest(readFileSync(join(f.project, f.args.output_path))));
    if (knownFailure) { assert.equal(results[0].body.state, "failed"); assert.equal(results[0].body.result.success, false); assert.equal(results[0].body.result.facts, undefined); assert.equal(results[0].body.result.artifacts, undefined); const failed = requests[1].input.find((v: any) => v.type === "function_call_output" && v.call_id === "call_bad_crop"); assert.match(JSON.stringify(failed.output), /team_image_crop_invalid/); assert.equal(JSON.stringify(failed.output).includes("input_image"), false); }
  } finally { await handler.stopNativeFileBrokers(); const exit = await runtime.stop(); store.close();
    writeFileSync(join(testTemp, "native-loop-" + (process.env.IMAGE_TOOL_RUN_LABEL ?? "r1") + (knownFailure ? "-known-failure" : "") + ".json"), JSON.stringify({ requests, controls, exit, externalModelCalls: 0 }, null, 2));
  }
}
