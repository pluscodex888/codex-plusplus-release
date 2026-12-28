import { randomBytes as fixtureBytes } from "node:crypto";
import assert from "node:assert/strict";
import { createHash, createHmac } from "node:crypto";
import test from "node:test";
import { initializationRejection, markUnstartedInitialization } from "./official-app-server-admission-receipt.js";

const token = fixtureBytes(32).toString("hex");
const nonce = fixtureBytes(16).toString("hex");
const path = "/codexpp/server-assistant/sessions/sync";
const raw = Buffer.from(JSON.stringify({ fixture: "原文😀\nactual completed receipt" }));
const failed = () => markUnstartedInitialization(Object.assign(new Error("official_app_server_exited"), { statusCode: 502 }));

test("only the actual local initialization boundary produces a request-bound receipt", () => {
  const output = initializationRejection(failed(), raw, nonce, token, path)!;
  assert.equal(output.status, 502);
  const error = output.body.error as any, r = error.server_assistant.admission_receipt;
  assert.equal(error.code, "official_app_server_exited");
  assert.equal(r.request_sha256, createHash("sha256").update(raw).digest("hex"));
  assert.equal(r.nonce, nonce); assert.equal(r.phase, "initialization"); assert.equal(r.generation_outcome, "not_started");
  const message = [r.schema,r.nonce,r.request_sha256,r.method,r.path,r.phase,r.generation_outcome,String(r.status),r.code].join("\n");
  assert.equal(r.signature, createHmac("sha256", token).update(message).digest("hex"));
  assert.ok(!JSON.stringify(output).includes(token));
});

test("an ordinary exited error and a forged JSON outcome remain unknown", () => {
  for (const error of [new Error("official_app_server_exited"), Object.assign(new Error("official_app_server_exited"), { generation_outcome: "not_started" }), { code: "official_app_server_exited", generation_outcome: "not_started" }]) {
    assert.equal(initializationRejection(error, raw, nonce, token, path), undefined);
  }
});

test("old callers and absent configuration cannot emit trusted rejection proof", () => {
  for (const value of [undefined, "", "0", [nonce], nonce.toUpperCase()]) assert.equal(initializationRejection(failed(), raw, value, token, path), undefined);
  for (const key of [undefined, "", "short"]) assert.equal(initializationRejection(failed(), raw, nonce, key, path), undefined);
});

test("explicit cancellation is never converted into retry permission", () => {
  const abort = new AbortController();abort.abort();
  assert.equal(initializationRejection(failed(), raw, nonce, token, path, abort.signal), undefined);
  const canceled = Object.assign(new Error("canceled"), { name: "AbortError" });
  assert.equal(markUnstartedInitialization(canceled), canceled);
  assert.equal(initializationRejection(markUnstartedInitialization(canceled), raw, nonce, token, path), undefined);
});

test("each nonce, body and endpoint has its own proof", () => {
  const signature = (bytes: Buffer, n: string, p: string) => ((initializationRejection(failed(), bytes, n, token, p)!.body.error as any).server_assistant.admission_receipt.signature);
  assert.notEqual(signature(raw, nonce, path), signature(Buffer.from("other"), nonce, path));
  assert.notEqual(signature(raw, nonce, path), signature(raw, fixtureBytes(16).toString("hex"), path));
  assert.notEqual(signature(raw, nonce, path), signature(raw, nonce, "/v1/responses"));
  assert.equal(initializationRejection(failed(), raw, nonce, token, "/unrecognized"), undefined);
});

test("original errors survive as causes while configured credentials cannot leak", () => {
  const source = Object.assign(new Error(`spawn fixture failed ${token} https://fixture:${token}@localhost:7890`), { code: "ENOENT", statusCode: 502 });
  const marked = markUnstartedInitialization(source);
  assert.equal(marked.cause, source);
  const error = initializationRejection(marked, raw, nonce, token, path)!.body.error as any;
  assert.equal(error.code, "ENOENT"); assert.match(error.message, /spawn fixture failed/);
  assert.ok(!JSON.stringify(error).includes(token)); assert.ok(!JSON.stringify(error).includes("fixture:"));
});
