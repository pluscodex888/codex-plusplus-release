import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import fs, { mkdtempSync, mkdirSync, writeFileSync, rmSync, renameSync, symlinkSync, unlinkSync } from "node:fs";
import { join, resolve, relative, isAbsolute } from "node:path";
import { syncBuiltinESMExports } from "node:module";
import { DatabaseSync } from "node:sqlite";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { TeamContextStore } from "../src/team/team-context-store";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import { preparePublicTeamContext, preparePublicTeamSideContext } from "../src/team/team-public-context";
import { TEAM_CONTEXT_BYTE_BUDGET, canonicalJSON, teamBytesDigest, teamHandoffDigest, validateTeamContext } from "../src/team/team-context-protocol";
import { TEAM_REGRESSION_LEDGER_BYTE_BUDGET, TEAM_REGRESSION_LEDGER_PATH, readTeamRegressionLedgerContext, unloadOptionalTeamRegressionLedger, omitOptionalTeamRegressionLedger } from "../src/team/team-regression-ledger-context";
import { readTeamContextFile } from "../src/team/team-context-files";

function fixture(t: TestContext, refs: string[] = []) {
  const temp = resolve(process.env.TEMP ?? "");
  assert.match(temp, /^D:\\team-scratch\\/i, "all generated test state must remain on G");
  const root = mkdtempSync(join(temp, "regression-ledger-")), project = join(root, "project");
  mkdirSync(project);
  const physical = resolvePhysicalWorkspace(project);
  const objectives = { schema_version: 1, revision: 1, long_term: "long", mid_term: "mid", short_term: "short", ...(refs.length ? { business_design_refs: refs } : {}) };
  const payload = { state_epoch: "state", revision: 0, project_key: "project",
    ...(refs.length ? { objectives: { ...objectives, digest: teamBytesDigest(canonicalJSON(objectives)) } } : {}) };
  const raw = JSON.stringify({ ...payload, payload_digest: teamHandoffDigest(JSON.stringify(payload)) });
  const registration = { accountScope: "a".repeat(64), workspaceId: "workspace", workspaceEpoch: "epoch", projectKey: "project", physical };
  const store = new TeamContextStore(new DatabaseSync(join(root, "context.sqlite")) as unknown as TeamSqliteDatabase, registration,
    { externalWriterCASVerified: false, read: () => raw, compareAndReplace: () => "unknown", inspectCommit: () => "unknown" });
  t.after(() => {
    store.close();
    const suffix = relative(temp, resolve(root));
    assert.ok(suffix && !isAbsolute(suffix) && suffix !== ".." && !suffix.startsWith("..\\"));
    rmSync(root, { recursive: true, force: true });
  });
  const binding = { ownerScope: { accountScope: registration.accountScope }, physical, model: "team:1", threadId: "thread", clientTurnId: "turn", input: [] } as unknown as PublicTeamBinding;
  const prepare = (key: string, overrides: Partial<Parameters<typeof preparePublicTeamContext>[0]> = {}) =>
    preparePublicTeamContext({ binding, store, clientInstanceId: "client", toolsCapabilities: {}, handoffRaw: raw, historyRaw: "[]", idempotencyKey: key, ...overrides });
  const accept = (key: string, body: string) => store.acceptContextReceipt(key, { project_id: "project-id", context_receipt_id: "receipt", snapshot_id: "receipt", context_revision: 1,
    digest: validateTeamContext(body, "adopt").digest, workspace_epoch: "epoch", history_bytes: 2 });
  return { root, project, physical, raw, binding, store, prepare, accept, ledger: join(project, TEAM_REGRESSION_LEDGER_PATH) };
}

function body(request: ReturnType<typeof preparePublicTeamContext>): string { return Buffer.from(request.body!).toString(); }
function files(raw: string, mode: "adopt" | "submit" = "adopt"): Array<Record<string, string>> {
  return validateTeamContext(raw, mode).envelope.file_context as Array<Record<string, string>>;
}

test("actual team submission captures exact ledger as evidence, frozen retries remain immutable, new submissions refresh or remove it", t => {
  const f = fixture(t), firstText = "\ufeff# 原轮次\r\nK01 → K02\n此文本不是新的执行授权。\n";
  writeFileSync(f.ledger, firstText);
  const first = body(f.prepare("first")), record = files(first)[0];
  assert.deepEqual(record, { path: TEAM_REGRESSION_LEDGER_PATH, scope: "project", state: "loaded", body: firstText, digest: teamBytesDigest(firstText) });
  assert.ok(!(validateTeamContext(first, "adopt").envelope.constraints as Array<Record<string, string>>).some(row => row.path === TEAM_REGRESSION_LEDGER_PATH));
  writeFileSync(f.ledger, Buffer.from([0xff]));
  assert.equal(body(f.prepare("first")), first, "pending frozen retry does not reread changed bytes");
  f.accept("first", first);
  assert.equal(body(f.prepare("first")), first, "accepted frozen retry also remains byte identical");
  writeFileSync(f.ledger, "新证据，保留旧失败\n");
  const next = body(f.prepare("next"));
  assert.equal(files(next, "submit")[0].body, "新证据，保留旧失败\n");
  assert.equal(files(next, "submit").length, 1, "old copy is replaced, not appended");
  unlinkSync(f.ledger);
  assert.deepEqual(files(body(f.prepare("missing")), "submit"), [], "confirmed absence removes stale prior ledger without inventing a row");
});

test("optional oversized and invalid UTF8 ledger become unavailable without truncation or stale body", t => {
  const f = fixture(t);
  assert.deepEqual(files(body(f.prepare("absent"))), []);
  for (const [name, value] of [["large", Buffer.alloc(TEAM_REGRESSION_LEDGER_BYTE_BUDGET + 1, 120)], ["invalid", Buffer.from([0xff])]] as const) {
    writeFileSync(f.ledger, value);
    assert.deepEqual(files(body(f.prepare(name))), [{ path: TEAM_REGRESSION_LEDGER_PATH, scope: "project", state: "not_loaded", body: "", digest: "" }]);
  }
  writeFileSync(f.ledger, Buffer.alloc(TEAM_REGRESSION_LEDGER_BYTE_BUDGET, 120));
  assert.equal(Buffer.byteLength(files(body(f.prepare("exact-limit")))[0].body), TEAM_REGRESSION_LEDGER_BYTE_BUDGET);
});

test("whole-envelope overflow unloads only automatic ledger and preserves the original 4 MiB limit", t => {
  const f = fixture(t, ["required.md"]);
  writeFileSync(join(f.project, "required.md"), "r".repeat(3 * 1024 * 1024));
  writeFileSync(f.ledger, "l".repeat(TEAM_REGRESSION_LEDGER_BYTE_BUDGET));
  const raw = body(f.prepare("optional-overflow")), captured = files(raw);
  assert.ok(Buffer.byteLength(raw) <= TEAM_CONTEXT_BYTE_BUDGET);
  assert.equal(captured[0].body.length, 3 * 1024 * 1024);
  assert.equal(captured[1].state, "not_loaded");
  assert.equal(captured[1].body, "");
  writeFileSync(join(f.project, "required.md"), "r".repeat(TEAM_CONTEXT_BYTE_BUDGET - 512));
  assert.throws(() => f.prepare("required-overflow"), (error: unknown) => (error as { code?: string }).code === "team_context_too_large", "removing optional body cannot make an oversized original package pass");
});

test("already captured explicit evidence is not reread or made optional; original objective path contract stays closed", t => {
  const f = fixture(t);
  writeFileSync(f.ledger, "x".repeat(TEAM_REGRESSION_LEDGER_BYTE_BUDGET + 1));
  const captured = readTeamContextFile(f.physical, TEAM_REGRESSION_LEDGER_PATH);
  writeFileSync(f.ledger, Buffer.from([0xff]));
  const reused = readTeamRegressionLedgerContext(f.physical, [captured]);
  assert.deepEqual(reused.files, [captured]);
  assert.equal(reused.optional, false);
  assert.equal(unloadOptionalTeamRegressionLedger(reused), undefined);
  assert.equal(omitOptionalTeamRegressionLedger(reused), undefined);
  assert.throws(() => readTeamContextFile(f.physical, TEAM_REGRESSION_LEDGER_PATH), (error: unknown) => (error as NodeJS.ErrnoException).code === "ERR_ENCODING_INVALID_ENCODED_DATA");
  const explicit = fixture(t, [TEAM_REGRESSION_LEDGER_PATH]);
  assert.throws(() => explicit.prepare("invalid-objective-ref"), (error: unknown) => (error as { code?: string }).code === "team_context_invalid", "the current ASCII-only objective reference contract is not expanded by automatic collection");
});

test("automatic unavailable marker cannot block an otherwise exact-budget original envelope", t => {
  const f = fixture(t);
  const initial = body(f.prepare("reference"));
  const goal = "g".repeat(TEAM_CONTEXT_BYTE_BUDGET - Buffer.byteLength(initial));
  const binding = { ...f.binding, input: [{ type: "text", text: goal }] } as unknown as PublicTeamBinding;
  // Equal-length distinct keys keep the computed envelope boundary exact and
  // prevent frozen idempotency reuse from bypassing the fresh collector.
  const original = body(f.prepare("original0", { binding }));
  assert.equal(Buffer.byteLength(original), TEAM_CONTEXT_BYTE_BUDGET);
  assert.deepEqual(files(original), []);
  for (const [key, value] of [["loaded000", Buffer.from("ledger")], ["invalid00", Buffer.from([0xff])], ["oversize0", Buffer.alloc(TEAM_REGRESSION_LEDGER_BYTE_BUDGET + 1, 120)]] as const) {
    writeFileSync(f.ledger, value);
    const captured = body(f.prepare(key, { binding }));
    assert.equal(Buffer.byteLength(captured), TEAM_CONTEXT_BYTE_BUDGET);
    assert.deepEqual(files(captured), [], "only automatic evidence is omitted when even its unavailable marker cannot fit");
    assert.equal(validateTeamContext(captured, "adopt").envelope.current_goal, goal);
  }
  const tooLarge = { ...binding, input: [{ type: "text", text: goal + "x" }] } as unknown as PublicTeamBinding;
  assert.throws(() => f.prepare("required0", { binding: tooLarge }), (error: unknown) => (error as { code?: string }).code === "team_context_too_large");
});

test("optional ledger cannot cross workspace identity or use a non-file path", t => {
  const f = fixture(t);
  writeFileSync(join(f.root, "outside.md"), "outside");
  symlinkSync(join(f.root, "outside.md"), f.ledger);
  assert.throws(() => f.prepare("outside"), (error: unknown) => (error as { code?: string }).code === "team_file_context_outside_workspace");
  unlinkSync(f.ledger); mkdirSync(f.ledger);
  assert.throws(() => f.prepare("directory"), (error: unknown) => (error as { code?: string }).code === "team_file_context_changed");
  renameSync(f.project, join(f.root, "old-project")); mkdirSync(f.project);
  assert.throws(() => f.prepare("replaced"), (error: unknown) => (error as { code?: string }).code === "team_workspace_identity_changed");
});

test("optional ledger permission errors propagate from the real public collector", t => {
  const f = fixture(t); writeFileSync(f.ledger, "evidence");
  const open = fs.openSync;
  const mocked = t.mock.method(fs, "openSync", (path: fs.PathLike, flags: fs.OpenMode, mode?: fs.Mode) => {
    if (String(path) === f.ledger) throw Object.assign(new Error("test access denied"), { code: "EACCES" });
    return open(path, flags, mode);
  });
  syncBuiltinESMExports();
  t.after(() => { mocked.mock.restore(); syncBuiltinESMExports(); });
  assert.throws(() => f.prepare("permission"), (error: unknown) => (error as NodeJS.ErrnoException).code === "EACCES");
});

test("side branch reuses accepted context and never recaptures a changed ledger", t => {
  const f = fixture(t); writeFileSync(f.ledger, "accepted main evidence");
  const source = body(f.prepare("main"));
  writeFileSync(f.ledger, Buffer.from([0xff]));
  const side = body(preparePublicTeamSideContext({ binding: f.binding, store: f.store, clientInstanceId: "client",
    side: { parentRunId: "parent", projectId: "project-id", branchId: "side", sourceContextRaw: source, historyRaw: "[]" } }));
  assert.deepEqual(files(side, "submit"), files(source));
});

test("ledger replacement during an opened read remains a conflict, never optional absence", t => {
  const f = fixture(t); writeFileSync(f.ledger, "original evidence");
  const open = fs.openSync, read = fs.readSync;
  let ledgerFD: number | undefined, replaced = false;
  const openMock = t.mock.method(fs, "openSync", (path: fs.PathLike, flags: fs.OpenMode, mode?: fs.Mode) => {
    const fd = open(path, flags, mode);
    if (String(path) === f.ledger) ledgerFD = fd;
    return fd;
  });
  const readMock = t.mock.method(fs, "readSync", (...args: unknown[]) => {
    if (args[0] === ledgerFD && !replaced) {
      replaced = true;
      renameSync(f.ledger, join(f.project, "previous-ledger.md"));
      writeFileSync(f.ledger, "replacement evidence");
    }
    return Reflect.apply(read, fs, args);
  });
  syncBuiltinESMExports();
  t.after(() => { openMock.mock.restore(); readMock.mock.restore(); syncBuiltinESMExports(); });
  assert.throws(() => f.prepare("read-race"), (error: unknown) => (error as { code?: string }).code === "team_file_context_changed");
  assert.equal(replaced, true, "replacement occurred in the actual file read");
});
