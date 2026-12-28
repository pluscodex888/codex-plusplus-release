import assert from "node:assert/strict";
import { createCipheriv, createDecipheriv, randomBytes } from "node:crypto";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { isAbsolute, join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test, { type TestContext } from "node:test";
import { type WindowsDpapiTransform } from "../src/platform-credential-storage";
import { teamBytesDigest } from "../src/team/team-context-protocol";
import { TeamProtectedGrantError, TeamProtectedGrantStore, type TeamProtectedGrantBinding } from "../src/team/team-protected-grant";
import { type TeamSqliteDatabase } from "../src/team/team-workspace-lock";

const SECRET = "synthetic-team-grant-token-THIS-MUST-NOT-REACH-SQLITE";
const credential = { token: SECRET, expiresAtMs: 2_000_000_000_000 };
const binding: TeamProtectedGrantBinding = {
  accountScope: teamBytesDigest("owner-1"), authGeneration: 2,
  workspaceId: "workspace-1", workspaceEpoch: "workspace-epoch-1", physicalWorkspaceId: teamBytesDigest("physical-1"),
  projectKey: "project-1", clientInstanceId: "client-1", runId: "run-1", taskId: "task-1", threadGeneration: "generation-1",
  grantId: "grant-1", runVersion: 4, workerEpoch: 5, role: "implementer", model: "gpt-6-sol", reasoningEffort: "high",
  bundleDigest: teamBytesDigest("bundle-1"), capabilitiesDigest: teamBytesDigest("capabilities-1"),
  allowedTools: ["read_file", "apply_patch"], writePaths: ["src", "README.md"],
};

function ssdTemp(value: string): string {
  assert.ok(isAbsolute(value), "explicit D:\\team-scratch TEMP required");
  const temp = resolve(value), boundary = resolve("D:\\team-scratch").toLowerCase();
  const normalized = temp.toLowerCase();
  assert.ok(normalized === boundary || normalized.startsWith(boundary + "\\"), "TEMP must stay within D:\\team-scratch");
  return temp;
}
function disk(t: TestContext) {
  const temp = ssdTemp(process.env.TEMP ?? "");
  const root = mkdtempSync(join(temp, "grant-test-")), path = join(root, "sync.sqlite");
  const connections: TeamSqliteDatabase[] = [];
  const open = () => { const db = new DatabaseSync(path) as unknown as TeamSqliteDatabase; connections.push(db); return db; };
  t.after(() => {
    for (const db of connections) try { db.close(); } catch { /* restart test already closed it */ }
    assert.ok(resolve(root).toLowerCase().startsWith(temp.toLowerCase() + "\\"));
    rmSync(root, { recursive: true, force: true });
  });
  return { open, path };
}

test("grant test TEMP accepts reusable SSD locations without escaping D:\\team-scratch", () => {
  for (const path of ["D:\\team-scratch", "D:\\team-scratch\\temp", "D:\\team-scratch\\another-run\\temp"])
    assert.equal(ssdTemp(path), resolve(path));
  for (const path of ["", "temp", "C:\\temp", "F:\\temp", "D:\\other", "D:\\team-scratch-other", "D:\\team-scratch\\..\\outside"])
    assert.throws(() => ssdTemp(path));
});

/** Authenticated cipher test port exercises the platform wrapper; it is not DPAPI evidence. */
function cipher() {
  const key = randomBytes(32), calls: string[] = [];
  const transform: WindowsDpapiTransform = (mode, input) => {
    calls.push(mode);
    if (mode === "protect") {
      const iv = randomBytes(12), encrypt = createCipheriv("aes-256-gcm", key, iv);
      const output = Buffer.concat([encrypt.update(input), encrypt.final()]);
      return Buffer.concat([iv, encrypt.getAuthTag(), output]);
    }
    const decrypt = createDecipheriv("aes-256-gcm", key, input.subarray(0, 12));
    decrypt.setAuthTag(input.subarray(12, 28));
    return Buffer.concat([decrypt.update(input.subarray(28)), decrypt.final()]);
  };
  return { transform, calls };
}
function rejectsCode(fn: () => unknown, code: string) {
  assert.throws(fn, (error: unknown) => {
    assert.ok(error instanceof TeamProtectedGrantError);
    assert.equal(error.code, code);
    assert.equal(error.message, code);
    assert.equal(String(error.stack).includes(SECRET), false);
    return true;
  });
}

test("protected grant survives a real SQLite restart with only ciphertext and opaque facts", t => {
  const f = disk(t), crypto = cipher(), db = f.open();
  const store = new TeamProtectedGrantStore(db, { dpapiTransform: crypto.transform });
  const reference = store.protect(binding, credential);
  assert.deepEqual(Object.keys(reference).sort(), ["bindingDigest", "ref"]);
  assert.match(reference.ref, /^team-grant-v1:[a-f0-9]{64}$/);
  assert.equal(JSON.stringify(reference).includes(SECRET), false);
  const row = db.prepare("SELECT * FROM team_protected_grants").get()!;
  assert.equal(Buffer.from(row.ciphertext as Uint8Array).includes(Buffer.from(SECRET)), false);
  assert.equal(JSON.stringify(row).includes(SECRET), false);
  assert.deepEqual(Object.keys(row).sort(), ["binding_digest", "ciphertext", "ref", "revoked"]);
  db.close();
  assert.equal(readFileSync(f.path).includes(Buffer.from(SECRET)), false);
  const recovered = new TeamProtectedGrantStore(f.open(), { dpapiTransform: crypto.transform });
  assert.deepEqual(recovered.restore(reference.ref, binding), credential);
  assert.ok(crypto.calls.includes("protect") && crypto.calls.includes("unprotect"));
});

test("every authority component is required for restoration, including owner generation and tool/write scope", t => {
  const f = disk(t), crypto = cipher(), store = new TeamProtectedGrantStore(f.open(), { dpapiTransform: crypto.transform });
  const reference = store.protect(binding, credential);
  for (const key of Object.keys(binding) as (keyof TeamProtectedGrantBinding)[]) {
    const value = binding[key];
    const changed = typeof value === "number" ? value + 1 : Array.isArray(value) ? [...value, "another"]
      : typeof value === "string" && /^[a-f0-9]{64}$/.test(value) ? teamBytesDigest("other") : value + "-other";
    rejectsCode(() => store.restore(reference.ref, { ...binding, [key]: changed }), "team_protected_grant_scope_mismatch");
  }
  assert.deepEqual(store.restore(reference.ref, binding), credential);
});

test("a generation cannot replace its authority or token; same credential renewal is monotonic", t => {
  const f = disk(t), crypto = cipher(), db = f.open(), store = new TeamProtectedGrantStore(db, { dpapiTransform: crypto.transform });
  const reference = store.protect(binding, credential);
  const initial = Buffer.from(db.prepare("SELECT ciphertext FROM team_protected_grants").get()!.ciphertext as Uint8Array);
  assert.deepEqual(store.protect({ ...binding }, { ...credential }), reference);
  assert.deepEqual(Buffer.from(db.prepare("SELECT ciphertext FROM team_protected_grants").get()!.ciphertext as Uint8Array), initial);
  rejectsCode(() => store.protect({ ...binding, model: "other-model" }, credential), "team_protected_grant_scope_mismatch");
  rejectsCode(() => store.protect({ ...binding, grantId: "other-grant" }, credential), "team_protected_grant_scope_mismatch");
  rejectsCode(() => store.protect(binding, { ...credential, token: "replacement" }), "team_protected_grant_conflict");
  const renewal = { ...credential, expiresAtMs: credential.expiresAtMs + 10_000 };
  assert.deepEqual(store.protect(binding, renewal), reference);
  assert.deepEqual(store.protect(binding, credential), reference);
  assert.deepEqual(store.restore(reference.ref, binding), renewal);
  assert.equal(db.prepare("SELECT COUNT(*) AS count FROM team_protected_grants").get()!.count, 1);
});

test("revocation erases ciphertext, survives restart and cannot resurrect the generation", t => {
  const f = disk(t), crypto = cipher(), db = f.open(), store = new TeamProtectedGrantStore(db, { dpapiTransform: crypto.transform });
  const reference = store.protect(binding, credential);
  rejectsCode(() => store.revoke(reference.ref, { ...binding, authGeneration: 3 }), "team_protected_grant_scope_mismatch");
  store.revoke(reference.ref, binding); store.revoke(reference.ref, binding);
  assert.equal(db.prepare("SELECT ciphertext FROM team_protected_grants").get()!.ciphertext, null);
  db.close();
  const restart = new TeamProtectedGrantStore(f.open(), { dpapiTransform: crypto.transform });
  rejectsCode(() => restart.restore(reference.ref, binding), "team_protected_grant_revoked");
  rejectsCode(() => restart.protect(binding, credential), "team_protected_grant_revoked");
});

test("ciphertext corruption, another protector and swapped ciphertext cannot restore credentials", t => {
  const f = disk(t), crypto = cipher(), db = f.open(), store = new TeamProtectedGrantStore(db, { dpapiTransform: crypto.transform });
  const reference = store.protect(binding, credential), other = { ...binding, taskId: "task-2" };
  const reference2 = store.protect(other, credential);
  const ciphertext = Buffer.from(db.prepare("SELECT ciphertext FROM team_protected_grants WHERE ref=?").get(reference.ref)!.ciphertext as Uint8Array);
  const wrongProtector = new TeamProtectedGrantStore(db, { dpapiTransform: cipher().transform });
  rejectsCode(() => wrongProtector.restore(reference.ref, binding), "team_protected_grant_corrupt");
  db.prepare("UPDATE team_protected_grants SET ciphertext=? WHERE ref=?").run(ciphertext, reference2.ref);
  rejectsCode(() => store.restore(reference2.ref, other), "team_protected_grant_corrupt");
  ciphertext[ciphertext.length - 1] ^= 0x01;
  db.prepare("UPDATE team_protected_grants SET ciphertext=? WHERE ref=?").run(ciphertext, reference.ref);
  rejectsCode(() => store.restore(reference.ref, binding), "team_protected_grant_corrupt");
});

test("legacy plaintext/base64 values never enter unprotect or become credentials", t => {
  const f = disk(t), crypto = cipher(), db = f.open(), store = new TeamProtectedGrantStore(db, { dpapiTransform: crypto.transform });
  const reference = store.protect(binding, credential), calls = crypto.calls.length;
  for (const bytes of [Buffer.from(SECRET), Buffer.from(Buffer.from(SECRET).toString("base64")), Buffer.from("codexpp-dpapi-v1\0")]) {
    db.prepare("UPDATE team_protected_grants SET ciphertext=? WHERE ref=?").run(bytes, reference.ref);
    rejectsCode(() => store.restore(reference.ref, binding), "team_protected_grant_corrupt");
  }
  assert.equal(crypto.calls.length, calls);
});

test("failed protection is atomic and never exposes helper errors or writes plaintext", t => {
  const f = disk(t), crypto = cipher(), db = f.open();
  const failure = new TeamProtectedGrantStore(db, { dpapiTransform: () => { throw new Error(SECRET); } });
  rejectsCode(() => failure.protect(binding, credential), "team_protected_grant_protection_failed");
  assert.equal(db.prepare("SELECT COUNT(*) AS count FROM team_protected_grants").get()!.count, 0);
  const working = new TeamProtectedGrantStore(db, { dpapiTransform: crypto.transform });
  const reference = working.protect(binding, credential);
  const failedRenewal = new TeamProtectedGrantStore(db, { dpapiTransform: (mode, input) => {
    if (mode === "protect") throw new Error(SECRET);
    return crypto.transform(mode, input);
  } });
  rejectsCode(() => failedRenewal.protect(binding, { ...credential, expiresAtMs: credential.expiresAtMs + 10_000 }), "team_protected_grant_protection_failed");
  assert.deepEqual(working.restore(reference.ref, binding), credential);
  const brokenHelper = new TeamProtectedGrantStore(db, { dpapiTransform: (mode, input) => mode === "protect" ? crypto.transform(mode, input) : Buffer.from("wrong") });
  rejectsCode(() => brokenHelper.protect({ ...binding, taskId: "task-2" }, credential), "team_protected_grant_protection_failed");
  assert.equal(db.prepare("SELECT COUNT(*) AS count FROM team_protected_grants").get()!.count, 1);
});

test("malformed or incomplete bindings are rejected before encryption; input is frozen", t => {
  const f = disk(t), crypto = cipher(), db = f.open(), store = new TeamProtectedGrantStore(db, { dpapiTransform: crypto.transform });
  for (const change of [{ allowedTools: ["read_file", "read_file"] }, { writePaths: ["../outside"] }, { writePaths: ["C:/outside"] },
    { bundleDigest: "bad" }, { authGeneration: -1 }, { runVersion: 1.5 }, { model: "" }, { unknown: SECRET }, { grantId: undefined }]) {
    rejectsCode(() => store.protect({ ...binding, ...change } as TeamProtectedGrantBinding, credential), "team_protected_grant_invalid");
  }
  rejectsCode(() => store.protect(binding, { ...credential, expiresAtMs: NaN }), "team_protected_grant_invalid");
  assert.equal(crypto.calls.length, 0);
  const callerBinding = structuredClone(binding), reference = store.protect(callerBinding, credential);
  (callerBinding.allowedTools as string[]).push("extra");
  rejectsCode(() => store.restore(reference.ref, callerBinding), "team_protected_grant_scope_mismatch");
  assert.deepEqual(store.restore(reference.ref, binding), credential);
});

test("expired credentials remain only reconciliation data and separate generations never alias", t => {
  const f = disk(t), crypto = cipher(), store = new TeamProtectedGrantStore(f.open(), { dpapiTransform: crypto.transform });
  const expired = { token: SECRET, expiresAtMs: 1 }, reference = store.protect(binding, expired);
  assert.deepEqual(store.restore(reference.ref, binding), expired);
  const nextBinding = { ...binding, threadGeneration: "generation-2" }, next = store.protect(nextBinding, credential);
  assert.notEqual(next.ref, reference.ref);
  assert.deepEqual(store.restore(next.ref, nextBinding), credential);
  rejectsCode(() => store.restore(reference.ref, nextBinding), "team_protected_grant_scope_mismatch");
});

test("default Windows protection uses the installed protected CurrentUser DPAPI helper", { skip: process.platform !== "win32" }, t => {
  const f = disk(t), db = f.open(), store = new TeamProtectedGrantStore(db);
  const reference = store.protect(binding, credential);
  db.close();
  assert.equal(readFileSync(f.path).includes(Buffer.from(SECRET)), false);
  assert.deepEqual(new TeamProtectedGrantStore(f.open()).restore(reference.ref, binding), credential);
});
