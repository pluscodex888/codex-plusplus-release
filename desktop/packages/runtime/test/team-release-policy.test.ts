import assert from "node:assert/strict";
import test from "node:test";
import { EventEmitter } from "node:events";
import { readFileSync } from "node:fs";
import { createContext, runInContext } from "node:vm";
import ts from "typescript";
import { RELEASE_TEAM_POLICY, TEAM_RELEASE_CAPABILITIES, resolveTeamReleaseGates,
  type TeamReleaseCapability, type TeamReleasePolicy } from "../src/team/team-release-policy";
import { PublicTeamTurnAdapter, REQUIRED_TEAM_CAPABILITIES, isPublicTeamModel } from "../src/team/public-team-turn-adapter";

const all = [...TEAM_RELEASE_CAPABILITIES];
const flags = ["CONTEXT", "DISPATCH", "NATIVE_SIDE", "EXECUTION"].map(name => `CODEXPP_TEAM_${name}_ENABLED`);
const trueFlags = Object.fromEntries(flags.map(name => [name, "true"]));
const candidate = (enabled: readonly TeamReleaseCapability[] = all, allowed: readonly TeamReleaseCapability[] = all): TeamReleasePolicy =>
  ({ ...RELEASE_TEAM_POLICY, allowedCapabilities: allowed, enabledCapabilities: enabled });
const bits = (gates: ReturnType<typeof resolveTeamReleaseGates>) => TEAM_RELEASE_CAPABILITIES.map(key => gates[key]);

test("catalog candidate negotiates context but inherited true flags cannot activate execution", () => {
  assert.deepEqual(RELEASE_TEAM_POLICY.allowedCapabilities, ["context"]);
  assert.deepEqual(RELEASE_TEAM_POLICY.enabledCapabilities, ["context"]);
  for (const env of [{}, trueFlags]) {
    const gates = resolveTeamReleaseGates(RELEASE_TEAM_POLICY, env, "win32");
    assert.equal(gates.policyValid, true);
    assert.deepEqual(bits(gates), [true, false, false, false]);
  }
  assert.deepEqual(bits(resolveTeamReleaseGates(RELEASE_TEAM_POLICY,
    { ...trueFlags, CODEXPP_TEAM_CONTEXT_ENABLED: "false" }, "win32")), [false, false, false, false]);
  assert.ok(Object.isFrozen(RELEASE_TEAM_POLICY) && Object.isFrozen(RELEASE_TEAM_POLICY.enabledCapabilities));
});

test("release allowance does not activate production; environment can only narrow candidate opt-in", () => {
  assert.deepEqual(bits(resolveTeamReleaseGates(candidate([]), trueFlags, "win32")), [false, false, false, false]);
  assert.deepEqual(bits(resolveTeamReleaseGates(candidate(), {}, "win32")), [true, true, true, true]);
  assert.deepEqual(bits(resolveTeamReleaseGates(candidate(), trueFlags, "win32")), [true, true, true, true]);
  for (const value of ["false", "", "1", "TRUE", "yes"]) {
    assert.deepEqual(bits(resolveTeamReleaseGates(candidate(), { CODEXPP_TEAM_CONTEXT_ENABLED: value }, "win32")), [false, false, false, false]);
  }
  assert.deepEqual(bits(resolveTeamReleaseGates(candidate(), { CODEXPP_TEAM_DISPATCH_ENABLED: "false" }, "win32")), [true, false, true, false]);
  assert.deepEqual(bits(resolveTeamReleaseGates(candidate(), { CODEXPP_TEAM_NATIVE_SIDE_ENABLED: "false" }, "win32")), [true, true, false, false]);
  assert.deepEqual(bits(resolveTeamReleaseGates(candidate(), { CODEXPP_TEAM_EXECUTION_ENABLED: "false" }, "win32")), [true, true, true, false]);
});

test("all sixteen capability subsets remain valid, with execution prerequisites enforced", () => {
  for (let mask = 0; mask < 16; mask++) {
    const subset = all.filter((_, index) => mask & (1 << index));
    const gates = resolveTeamReleaseGates(candidate(subset, subset), trueFlags, "win32");
    assert.equal(gates.policyValid, true, String(mask));
    assert.deepEqual(bits(gates), [!!(mask & 1), (mask & 3) === 3, (mask & 5) === 5, mask === 15], String(mask));
  }
  for (const platform of ["linux", "darwin", "unknown"]) {
    assert.deepEqual(bits(resolveTeamReleaseGates(candidate(), trueFlags, platform)), [false, false, false, false]);
  }
});

test("unknown schema, capability, source and malformed release policies fail closed", () => {
  const invalid = [null, [], {}, { ...candidate(), schema: "team-release-policy/v2" },
    { ...candidate(), source: "user/config.json" }, { ...candidate(), source: "" },
    { ...candidate(), version: "" }, { ...candidate(), platform: "linux" },
    { ...candidate(), allowedCapabilities: [...all, "unknown"] },
    { ...candidate(), enabledCapabilities: ["unknown"] },
    { ...candidate(), enabledCapabilities: ["context", "context"] },
    { ...candidate(), enabledCapabilities: true }, candidate(all, ["context"]),
    { ...candidate(), futureBypass: true }];
  for (const policy of invalid) {
    const gates = resolveTeamReleaseGates(policy, trueFlags, "win32");
    assert.equal(gates.policyValid, false, JSON.stringify(policy));
    assert.deepEqual(bits(gates), [false, false, false, false]);
  }
});

const source = readFileSync(new URL("../src/main.ts", import.meta.url), "utf8");
const tree = ts.createSourceFile("main.ts", source, ts.ScriptTarget.Latest, true);
const compile = (code: string) => ts.transpileModule(code, {
  compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.None },
}).outputText;
const declaration = (name: string) => {
  const node = tree.statements.find((item): item is ts.FunctionDeclaration => ts.isFunctionDeclaration(item) && item.name?.text === name);
  assert.ok(node, name); return node.getText(tree);
};

test("actual main gates and both native fence entry points consume the release policy", () => {
  const names = ["TEAM_CONTEXT_TRANSPORT_ENABLED", "TEAM_DISPATCH_TRANSPORT_ENABLED", "TEAM_NATIVE_SIDE_ENABLED", "TEAM_EXECUTION_ENABLED"];
  const declarations = tree.statements.filter(ts.isVariableStatement).filter(node => node.declarationList.declarations.some(item => names.includes(item.name.getText(tree))));
  assert.equal(declarations.length, 4);
  const code = compile(declarations.map(item => item.getText(tree)).join("\n") + "\n"
    + declaration("installCurrentTeamNativeConnectionFence") + "\n" + declaration("installTeamNativeFenceForWindow"));
  for (const policy of [RELEASE_TEAM_POLICY, candidate()]) {
    const gates = resolveTeamReleaseGates(policy, {}, "win32");
    const connection = {}; let installed = 0;
    const context = createContext({ CURRENT_TEAM_RELEASE_GATES: gates,
      // A closed legacy environment must not defeat an approved release opt-in.
      process: { env: {} },
      currentOfficialClientRuntimeFingerprintSelection: () => ({ mode: "exact", rule: { id: "chatgpt-26.911.7940", teamNativeMutation: { fingerprintId: "chatgpt-26.911.7940" } } }),
      installTeamNativeConnectionFence: (value: object) => { assert.equal(value, connection); installed++; },
      asRecord: (value: unknown) => value,
      getCodexWindowServices: () => ({ getContextForWebContents: () => ({ appServerConnectionRegistry: { getMaybeConnection: () => connection } }) }),
      diagnostic: () => assert.fail("unexpected native fence error"), caughtErrorMessage: String,
      connection,
    });
    runInContext(code, context);
    assert.deepEqual(Array.from(runInContext(`[${names.join(",")}]`, context)), bits(gates));
    runInContext("installCurrentTeamNativeConnectionFence(connection); installTeamNativeFenceForWindow({});", context);
    assert.equal(installed, gates.context ? 2 : 0);
  }
});

test("release opt-in cannot replace server negotiation or prepared local capability proof", async () => {
  for (const protocol of [[], ["team-context/v1"]]) {
    const gates = resolveTeamReleaseGates(candidate(), {}, "win32");
    let capabilities = 0, prepares = 0, sends = 0;
    const adapter = new PublicTeamTurnAdapter({
      requiredCapabilities: () => REQUIRED_TEAM_CAPABILITIES,
      allowTrustedPreparation: () => gates.context && gates.nativeSide && gates.execution,
      transport: () => ({ teamContextCapabilities: async () => { capabilities++; return protocol; },
        teamControl: async () => { sends++; throw new Error("must not send without proof"); } }),
      ownerScope: async () => ({ accountScope: "a".repeat(64), generation: 1,
        owner: { authority: "https://fixture.invalid", answerUserId: "fixture", relayUserId: "1" } }),
      assertOwnerScope: () => {},
      prepare: async () => { prepares++; return { context: { action: "project_adopt", body: Buffer.from("{}") }, startBody: () => Buffer.from("{}") }; },
    });
    const response = await adapter.handle({ request: { model: "team:fixture", stream: true }, rawBody: "{}", compact: false, signal: new AbortController().signal });
    assert.ok(response);
    assert.equal(response.status, protocol.length ? 503 : 409);
    assert.equal((await response.json() as { error: { code: string } }).error.code,
      protocol.length ? "team_runtime_capabilities_missing" : "team_protocol_not_negotiated");
    assert.equal(capabilities, 1); assert.equal(prepares, protocol.length ? 1 : 0); assert.equal(sends, 0);
  }
});

test("actual main Responses entry preserves ordinary user model selection in closed and opted-in candidates", async () => {
  const code = compile(declaration("handleCodexModelBridgeRequest"));
  for (const policy of [RELEASE_TEAM_POLICY, candidate()]) {
    const requests: unknown[] = [];
    let body = "";
    const context = createContext({ URL, Buffer, AbortController, DOMException,
      CURRENT_TEAM_RELEASE_GATES: resolveTeamReleaseGates(policy, {}, "win32"),
      CODEXPP_MODEL_BRIDGE_URL: "http://127.0.0.1", isCodexPlusPlusHttpApiPath: () => false,
      readRequestBody: async () => body, asRecord: (value: unknown) => value, isPublicTeamModel,
      currentTeamActiveSourceGuard: () => assert.fail("ordinary selection must not enter team source guard"),
      publicTeamTurnAdapter: { handle: () => assert.fail("ordinary selection must not enter team runtime") },
      randomUUID: () => "controlled-request", getActiveAgentProvider: () => "codex-native",
      captureProviderWireBytes: () => undefined, currentCacheHitScope: () => ({}), stringValue: (value: unknown) => value,
      chatCompletionReasoningEffortFromResponsesRequest: () => undefined, log: () => {}, diagnostic: () => {},
      proxyCodexResponseRequest: async (request: unknown, _headers: unknown, res: { end: () => void }) => { requests.push(request); res.end(); },
    });
    const handle = runInContext(code + "\nhandleCodexModelBridgeRequest", context);
    for (const model of ["gpt-6-astra", "glm-5.3-flash", "gpt-6-astra"]) {
      const request = { model, input: "user-selected prompt", stream: false };
      body = JSON.stringify(request);
      const req = Object.assign(new EventEmitter(), { method: "POST", url: "/v1/responses", headers: {} });
      const res = Object.assign(new EventEmitter(), { writableEnded: false, statusCode: 200, end() { this.writableEnded = true; } });
      await handle(req, res);
      assert.equal(JSON.stringify(requests.at(-1)), body);
      assert.equal(res.writableEnded, true);
    }
    assert.equal(requests.length, 3);
  }
});
