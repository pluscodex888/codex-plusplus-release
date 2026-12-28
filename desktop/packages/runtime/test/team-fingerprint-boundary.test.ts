import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { EventEmitter } from "node:events";
import { createHash } from "node:crypto";
import { createContext, runInContext } from "node:vm";
import ts from "typescript";
import { DESKTOP_RUNTIME_INJECTION_POINT_IDS, OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS,
  PROVISIONAL_DESKTOP_RUNTIME_REQUIRED_FACTS_V1, resolveOfficialClientRuntimeFingerprint,
  isDesktopRuntimeBridgeCompatible, isDesktopRuntimeBridgeRuntimeCompatible } from "../src/official-client-runtime-fingerprints";
import { createDesktopRuntimeProvisionalCompatibilityV1 } from "../../installer/src/desktop-runtime-provisional-compatibility";
import { installTeamNativeConnectionFence, getTeamNativeConnectionFence } from "../src/team/team-native-connection-fence";
import { isPublicTeamModel } from "../src/team/public-team-turn-adapter";

// Execute the production entry declarations, without booting a second Electron client.
const source = readFileSync(new URL("../src/main.ts", import.meta.url), "utf8");
const tree = ts.createSourceFile("main.ts", source, ts.ScriptTarget.Latest, true);
const compile = (name: string) => {
  const node = tree.statements.find((n): n is ts.FunctionDeclaration => ts.isFunctionDeclaration(n) && n.name?.text === name);
  assert.ok(node, name);
  return ts.transpileModule(node.getText(tree), { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.None } }).outputText + `\n${name}`;
};
const fenceCode = compile("installCurrentTeamNativeConnectionFence");
const bridgeCode = compile("handleCodexModelBridgeRequest");
const rule = OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS.find(r => r.id === "chatgpt-26.911.7940")!;
const exactEvidence = { platform: "win32", managedRootMatches: true, executableName: rule.executableName,
  codexVersion: rule.outerVersion, installerCodexVersion: rule.outerVersion, internalVersion: rule.internalVersion,
  originalAsarFileSha256: rule.originalAsarFileSha256 };
const futureEvidence = { ...exactEvidence, codexVersion: "27.1.1.0", installerCodexVersion: "27.1.1.0",
  internalVersion: "27.1.1", originalAsarFileSha256: "a".repeat(64) };
function probe() {
  return { schemaVersion: 1, analyzer: "desktop-runtime-ast-object-graph-call-edges-v1", points: Object.fromEntries(
    DESKTOP_RUNTIME_INJECTION_POINT_IDS.map(id => [id, { predicateId: `${id}.ast-object-graph-call-edges-v1`,
      matchCount: 1, predicatePassed: true,
      observedFacts: [...PROVISIONAL_DESKTOP_RUNTIME_REQUIRED_FACTS_V1[id]].sort((a, b) => Buffer.compare(Buffer.from(a), Buffer.from(b))) }])) };
}
function attest(value: ReturnType<typeof probe>) {
  return createDesktopRuntimeProvisionalCompatibilityV1({ probe: value, outerVersion: futureEvidence.codexVersion,
    internalVersion: futureEvidence.internalVersion, executableName: futureEvidence.executableName,
    originalAsarFileSha256: futureEvidence.originalAsarFileSha256 });
}
function canonical(value: any): string {
  if (Array.isArray(value)) return `[${value.map(canonical).join(",")}]`;
  if (value && typeof value === "object") return `{${Object.keys(value).sort().map(k => `${JSON.stringify(k)}:${canonical(value[k])}`).join(",")}}`;
  return JSON.stringify(value);
}
function seal(proof: any) {
  proof.semanticCapabilitySetSha256 = createHash("sha256").update(canonical(proof.points)).digest("hex");
  delete proof.attestationSha256;
  proof.attestationSha256 = createHash("sha256").update(canonical(proof)).digest("hex");
  return proof;
}
function runtimeProof() {
  // Runtime mappings include version-specific predicates. The installer baseline
  // probe is tested separately; do not mistake its generic predicates for these.
  const proof = JSON.parse(JSON.stringify(attest(probe())));
  const selected = resolveOfficialClientRuntimeFingerprint(futureEvidence)!;
  for (const id of DESKTOP_RUNTIME_INJECTION_POINT_IDS)
    proof.points[id].predicateId = selected.rule.desktopRuntimeBridge.injectionPoints[id].predicateId;
  return seal(proof);
}
function connection() {
  const calls: unknown[][] = [], result = { ordinary: true };
  return { calls, result, internalResponseHandlers: new Map(),
    sendInternalRequest(...args: unknown[]) { calls.push(args); return result; },
    clientRequestQueue: { pendingRequests: new Map(), dispatch(...args: unknown[]) { calls.push(args); return result; } } };
}
function install(selection: unknown, c: ReturnType<typeof connection>, throws = false) {
  const diagnostics: unknown[][] = [];
  const ctx = createContext({ CURRENT_TEAM_RELEASE_GATES: { context: true },
    currentOfficialClientRuntimeFingerprintSelection: () => { if (throws) throw Error("fixture missing identity"); return selection; },
    installTeamNativeConnectionFence, diagnostic: (...args: unknown[]) => diagnostics.push(args), caughtErrorMessage: String });
  runInContext(fenceCode, ctx)(c);
  return diagnostics;
}
async function ordinaryBridge() {
  const request = { model: "gpt-6.1-sol", input: "ordinary unchanged", stream: false };
  const body = JSON.stringify(request), calls: unknown[] = [];
  const ctx = createContext({ URL, Buffer, AbortController, DOMException,
    CURRENT_TEAM_RELEASE_GATES: { context: true, nativeSide: true, execution: true, dispatch: true },
    CODEXPP_MODEL_BRIDGE_URL: "http://127.0.0.1", isCodexPlusPlusHttpApiPath: () => false,
    readRequestBody: async () => body, asRecord: (v: unknown) => v, isPublicTeamModel,
    currentTeamActiveSourceGuard: () => assert.fail("ordinary request entered team guard"),
    publicTeamTurnAdapter: { handle: () => assert.fail("ordinary request entered team execution") },
    randomUUID: () => "fixture-request", getActiveAgentProvider: () => "codex-native",
    captureProviderWireBytes: () => undefined, currentCacheHitScope: () => ({}), stringValue: (v: unknown) => v,
    chatCompletionReasoningEffortFromResponsesRequest: () => undefined, log: () => {}, diagnostic: () => {},
    proxyCodexResponseRequest: async (value: unknown, _headers: unknown, res: { end: (value: string) => void }) => {
      calls.push(value); res.end("ordinary-response");
    } });
  const req = Object.assign(new EventEmitter(), { method: "POST", url: "/v1/responses", headers: {} });
  const res = Object.assign(new EventEmitter(), { writableEnded: false, statusCode: 200, body: "",
    end(value: string) { this.body = value; this.writableEnded = true; } });
  await runInContext(bridgeCode, ctx)(req, res);
  assert.equal(calls.length, 1); assert.equal(JSON.stringify(calls[0]), body);
  assert.equal(res.body, "ordinary-response"); assert.equal(res.writableEnded, true);
}
async function assertClosed(selection: unknown, throws = false, missingHook = false) {
  const c = connection();
  if (missingHook) (c.clientRequestQueue as any).dispatch = undefined;
  const originalInternal = c.sendInternalRequest, originalQueue = c.clientRequestQueue.dispatch;
  const diagnostics = install(selection, c, throws);
  assert.equal(getTeamNativeConnectionFence(c), undefined);
  assert.equal(c.sendInternalRequest, originalInternal); assert.equal(c.clientRequestQueue.dispatch, originalQueue);
  const req = { method: "turn/start", params: { threadId: "ordinary-thread" } };
  assert.equal(c.sendInternalRequest(req), c.result); assert.equal(c.calls[0][0], req);
  if (originalQueue) assert.equal(c.clientRequestQueue.dispatch({}, req), c.result);
  assert.equal(diagnostics.length, throws ? 1 : 0);
  await ordinaryBridge();
}

test("registered exact identity installs the real team fence; ordinary bridge still forwards", async () => {
  const selected = resolveOfficialClientRuntimeFingerprint(exactEvidence);
  assert.equal(selected?.mode, "exact"); const c = connection(); install(selected, c);
  assert.ok(getTeamNativeConnectionFence(c)); await ordinaryBridge();
});
test("every bounded injection point rejects zero and multiple matches without closing ordinary routes", async t => {
  for (const id of DESKTOP_RUNTIME_INJECTION_POINT_IDS) for (const count of [0, 2]) {
    await t.test(`${id}: ${count} matches`, async () => {
      const value = probe(); value.points[id].matchCount = count;
      assert.equal(attest(value), null);
      // A corrupt persisted proof must also be rejected by the runtime consumer.
      const proof = runtimeProof();
      assert.equal(resolveOfficialClientRuntimeFingerprint({ ...futureEvidence, provisionalDesktopRuntimeCompatibility: proof })?.mode, "provisional-compatible");
      proof.points[id].matchCount = count;
      const selected = resolveOfficialClientRuntimeFingerprint({ ...futureEvidence, provisionalDesktopRuntimeCompatibility: seal(proof) });
      assert.equal(selected?.mode, "nearest-compatible");
      assert.equal(isDesktopRuntimeBridgeCompatible(selected), false);
      assert.equal(isDesktopRuntimeBridgeRuntimeCompatible(selected), true);
      await assertClosed(selected);
    });
  }
});
test("valid provisional proof is not promoted to exact team mutation permission", async () => {
  const proof = runtimeProof();
  const selected = resolveOfficialClientRuntimeFingerprint({ ...futureEvidence, provisionalDesktopRuntimeCompatibility: proof });
  assert.equal(selected?.mode, "provisional-compatible"); await assertClosed(selected);
});
test("missing identity, mismatched contract, missing hook and selector exception stay local", async () => {
  const exact = resolveOfficialClientRuntimeFingerprint(exactEvidence)!;
  await assertClosed(null);
  await assertClosed({ ...exact, rule: { ...exact.rule, teamNativeMutation: { ...exact.rule.teamNativeMutation, fingerprintId: "unknown" } } });
  await assertClosed(exact, false, true);
  await assertClosed(null, true);
});
