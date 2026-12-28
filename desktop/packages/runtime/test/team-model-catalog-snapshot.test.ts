import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { runInNewContext } from "node:vm";
import ts from "typescript";
import { createTeamModelCatalogSnapshot, readTeamModelCatalogSnapshot, restoreTeamModelCatalog, teamModelCatalogIdentity } from "../src/team/team-model-catalog-snapshot";
import { isolatedTeamCatalogEntry, teamModelMetadata } from "../src/team/team-model-metadata";

const clone = <T>(value: T): T => JSON.parse(JSON.stringify(value));
const metadata = { protocol: "team-context/v1", template_key: "standard", template_revision: 2,
  execution_config_revision: 3, catalog_revision: 4, catalog_digest: "a".repeat(64), snapshot_id: 11,
  snapshot_digest: "b".repeat(64), execution_enabled: false };
const models = [{ id: "gpt-6-astra" }, { id: "team:123", label: "我的精英团队", kind: "team" as const, team: metadata }];
const owner = { siteBaseURL: "https://answer.example", userID: "user-1", authGeneration: 7, configuration: ["bridge-v2", "https://relay.example"] };
const identity = teamModelCatalogIdentity(owner)!;

test("actual server rename survives real main normalizer writer loader and menu projection", t => {
  const path = process.env.TEAM_CATALOG_ROLE_WIRE;
  if (!path) { t.skip("explicit server wire fixture only"); return; }
  const wire = JSON.parse(readFileSync(path, "utf8"));
  for (const bridge of [true, false]) {
    const h = harness();
    const rows = h.context.normalizeModelList(wire.after.data);
    const saved = bridge
      ? h.context.saveAiOpenToolBridgeRelayState(h.auth, rows, wire.renamed_id)
      : h.context.saveAiOpenToolBenefitRelayState(h.auth, { apiKey: "fixture-key", apiBaseURL: "https://api.example", model: wire.renamed_id, availableModels: rows });
    assert.equal(saved.availableModels.filter((x: any) => x.kind === "team").length, 3);
    h.restart();
    const restored = h.context.getAiOpenToolBenefitRelayConfig(h.state());
    const selected = restored.availableModels.find((x: any) => x.id === wire.renamed_id);
    assert.equal(selected.label, "接口验收团队");
    assert.equal(selected.team.roles.find((x: any) => x.role_key === "assistant").display_name, "助手·接口验收");
    const menu = h.context.bridgeModelCatalogEntry(restored, selected);
    assert.equal(menu.display_name, "接口验收团队");
    assert.equal(menu.team.roles.find((x: any) => x.role_key === "assistant").display_name, "助手·接口验收");
    assert.equal(menu.catalog_stale, true);
    assert.equal(menu.supported_in_api, false);
  }
});

test("snapshot roundtrip retains server revisions and display name as stale discovery, with no execution authority", () => {
  const snapshot = createTeamModelCatalogSnapshot(models, identity)!;
  assert.equal(snapshot.displayOnly, true);
  const restored = restoreTeamModelCatalog(models.map(({ id }) => ({ id })), clone(snapshot), identity);
  assert.deepEqual(restored, [models[0], { ...models[1], catalogStale: true }]);
  const projected = isolatedTeamCatalogEntry(restored[1].id, restored[1].label, restored[1].team, restored[1].catalogStale);
  assert.equal(projected.catalog_stale, true);
  assert.equal(projected.supported_in_api, false);
  assert.deepEqual(projected.supported_endpoint_types, []);
  assert.deepEqual(projected.team, metadata);
  assert.equal("configuration" in snapshot.identity, false);
  assert.equal(JSON.stringify(snapshot).includes(owner.userID), false);
});

test("same-ID rename, disable and revision updates change the digest without changing the selected ID", () => {
  const before = createTeamModelCatalogSnapshot(models, identity)!;
  for (const next of [
    { ...models[1], label: "新团队名" },
    { ...models[1], team: { ...metadata, execution_enabled: true } },
    { ...models[1], team: { ...metadata, catalog_revision: 5 } },
    { ...models[1], team: { ...metadata, execution_config_revision: 4, snapshot_id: 12, snapshot_digest: "c".repeat(64) } },
  ]) {
    const after = createTeamModelCatalogSnapshot([models[0], next], identity)!;
    assert.notEqual(after.digest, before.digest);
    assert.equal(readTeamModelCatalogSnapshot(clone(after), identity)?.models[1].id, "team:123");
  }
});

test("owner, site, generation, source and relay configuration mismatches reject cached teams", () => {
  const snapshot = createTeamModelCatalogSnapshot(models, identity)!;
  for (const current of [undefined,
    teamModelCatalogIdentity({ ...owner, userID: "user-2" }),
    teamModelCatalogIdentity({ ...owner, siteBaseURL: "https://other.example" }),
    teamModelCatalogIdentity({ ...owner, authGeneration: 8 }),
    teamModelCatalogIdentity({ ...owner, configuration: ["another-profile"] }),
    { ...identity, source: "custom" } as never,
  ]) {
    assert.equal(readTeamModelCatalogSnapshot(snapshot, current), undefined);
    assert.deepEqual(restoreTeamModelCatalog(models, snapshot, current), [models[0]]);
  }
  for (const authGeneration of [0, -1, NaN, 1.2, Number.MAX_SAFE_INTEGER + 1]) {
    assert.equal(teamModelCatalogIdentity({ ...owner, authGeneration }), undefined);
  }
});

test("legacy ordinary catalogs retain exact IDs, order and extra fields without a snapshot or authorization", () => {
  const ordinary = [{ id: "custom-new-model", label: "Custom", pool: "vip" }, { id: "gpt-6-astra" }];
  assert.deepEqual(restoreTeamModelCatalog(ordinary, undefined, undefined), ordinary);
  assert.equal(createTeamModelCatalogSnapshot(ordinary, identity), undefined);
  assert.deepEqual(restoreTeamModelCatalog([...ordinary, { id: "team:123" }], undefined, identity), ordinary);
});

test("invalid team metadata is omitted; unknown fields and physical-model capabilities are never persisted", () => {
  for (const bad of [null, {}, { ...metadata, protocol: "unknown" }, { ...metadata, execution_enabled: "true" },
    { ...metadata, catalog_revision: -1 }, { ...metadata, template_revision: 1.5 },
    { ...metadata, execution_config_revision: Number.MAX_SAFE_INTEGER + 1 },
    { ...metadata, snapshot_id: Number.MAX_SAFE_INTEGER + 1 }, { ...metadata, snapshot_id: "9223372036854775808" },
    { ...metadata, snapshot_id: {} }, { ...metadata, catalog_digest: "bad" },
    { ...metadata, snapshot_digest: "x".repeat(64) }, { ...metadata, template_key: "x".repeat(257) },
  ]) {
    assert.equal(createTeamModelCatalogSnapshot([models[0], { ...models[1], team: bad }], identity), undefined);
  }
  const snapshot = createTeamModelCatalogSnapshot([{ ...models[1], contextWindow: 9999, team: { ...metadata,
    snapshot_id: "9223372036854775807", grant: "secret", tools: ["shell"], unknown: { nested: true } } }], identity)!;
  assert.equal(snapshot.models[0].team?.snapshot_id, "9223372036854775807");
  assert.equal(JSON.stringify(snapshot).includes("secret"), false);
  assert.equal(JSON.stringify(snapshot).includes("contextWindow"), false);
});

test("snapshot schema, digest, duplicate IDs, row counts and text limits fail closed", () => {
  const snapshot = createTeamModelCatalogSnapshot(models, identity)!;
  for (const bad of [null, { ...snapshot, schemaVersion: 2 }, { ...snapshot, displayOnly: false },
    { ...snapshot, digest: "c".repeat(64) }, { ...snapshot, models: [...snapshot.models, snapshot.models[1]] },
    { ...snapshot, models: [models[0], { ...models[1], label: "tampered" }] },
    { ...snapshot, models: Array(1025).fill(models[1]) },
  ]) assert.equal(readTeamModelCatalogSnapshot(bad, identity), undefined);
  assert.equal(createTeamModelCatalogSnapshot(Array(1025).fill(models[1]), identity), undefined);
  assert.equal(createTeamModelCatalogSnapshot(Array.from({ length: 1024 }, (_, index) => ({
    ...models[1], id: `team:${index + 1}`, label: "团".repeat(341),
  })), identity), undefined, "the byte ceiling also applies below the row limit");
  for (const label of ["x".repeat(1025), "invalid\u0000label"]) {
    assert.equal(createTeamModelCatalogSnapshot([{ ...models[1], label }], identity), undefined);
  }
});

const source = readFileSync("packages/runtime/src/main.ts", "utf8");
const ast = ts.createSourceFile("main.ts", source, ts.ScriptTarget.Latest, true);
const declarations = ["modelFromRecordLike", "normalizeModelList", "normalizeAiOpenToolBenefitRelayModels", "selectAiOpenToolBenefitRelayModel",
  "aiOpenToolRelayCatalogIdentity", "assertAiOpenToolRelayCatalogAuth", "aiOpenToolRelayModelsFromState", "invalidateAiOpenToolRelayCatalogSnapshot",
  "clearAiOpenToolBenefitRelayModelCatalogFromState", "getAiOpenToolBenefitRelayConfig", "saveAiOpenToolBenefitRelayState", "saveAiOpenToolBridgeRelayState", "bridgeModelCatalogEntry"];
const executable = ts.transpileModule(declarations.map(name => {
  const fn = ast.statements.find(node => ts.isFunctionDeclaration(node) && node.name?.text === name);
  assert.ok(fn, name); return fn.getText(ast);
}).join("\n"), { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS } }).outputText;

function harness() {
  const auth = { ...owner, accessToken: "fixture-access", syncedAt: "2026-10-04T00:00:00Z" };
  let state: any = { codexPlusPlus: { aiOpenToolAuth: clone(auth) } }, writes = 0;
  let bridgeURL = "https://relay.example";
  const context: any = {
    createTeamModelCatalogSnapshot, readTeamModelCatalogSnapshot, restoreTeamModelCatalog, teamModelCatalogIdentity, teamModelMetadata, isolatedTeamCatalogEntry,
    readState: () => clone(state), writeState: (next: any) => { state = clone(next); writes++; },
    aiOpenToolAuthStateFromPersistedState: (root: any) => root.codexPlusPlus?.aiOpenToolAuth ?? null,
    aiOpenToolBridgeHasStoredAuthorization: (root: any) => Boolean(root.codexPlusPlus?.aiOpenToolAuth),
    aiOpenToolBridgeBaseURL: () => bridgeURL,
    normalizeAnswerSiteBaseURL: (value: any) => value,
    cleanOptionalString: (value: any) => typeof value === "string" && value.trim() ? value.trim() : undefined,
    stringValue: (value: any) => typeof value === "string" ? value : undefined,
    asRecord: (value: any) => value && typeof value === "object" && !Array.isArray(value) ? value : undefined,
    isPublicTeamModel: (value: any) => typeof value === "string" && value.trim().toLowerCase().startsWith("team:"),
    looksLikeProviderModel: () => true,
    normalizeAgentProviderConfig: (_provider: string, value: any) => ({ ...value,
      availableModels: context.normalizeAiOpenToolBenefitRelayModels(value.availableModels) }),
    normalizeAiOpenToolMembershipLevel: () => "vip",
    encryptUserCacheSecret: (value: string) => `encrypted:${value}`,
    decryptUserCacheSecret: (value?: string) => value?.replace(/^encrypted:/, ""),
    DEFAULT_ANSWER_SITE_BASE_URL: "https://answer.example", AI_OPEN_TOOL_BENEFIT_RELAY_SOURCE: "aiopentool-benefit",
    AI_OPEN_TOOL_BENEFIT_RELAY_LABEL: "AiOpenTool",
  };
  runInNewContext(executable, context);
  return { auth, context, state: () => state, writes: () => writes, restart: () => { state = clone(state); }, changeBridge: () => { bridgeURL = "https://changed.example"; } };
}

for (const bridge of [true, false]) {
  test(`${bridge ? "bridge" : "benefit"} real writer/load functions persist metadata across serialized reload and keep ordinary IDs`, () => {
    const h = harness();
    const save = (rows = models) => bridge
      ? h.context.saveAiOpenToolBridgeRelayState(h.auth, rows, "team:123")
      : h.context.saveAiOpenToolBenefitRelayState(h.auth, { apiKey: "fixture-key", apiBaseURL: "https://api.example", model: "team:123", availableModels: rows });
    const result = save();
    assert.equal(h.writes(), 1);
    assert.equal(result.availableModels[1].label, models[1].label);
    assert.equal(result.availableModels[1].catalogStale, undefined);
    assert.deepEqual(h.state().codexPlusPlus.aiOpenToolBenefitRelay.availableModels, ["gpt-6-astra", "team:123"]);
    h.restart();
    const restored = h.context.getAiOpenToolBenefitRelayConfig();
    assert.equal(restored.model, "team:123");
    assert.equal(restored.availableModels[1].catalogStale, true);
    assert.deepEqual(clone(restored.availableModels[1].team), metadata);
    assert.equal(restored.availableModels[1].label, models[1].label);
    const projected = h.context.bridgeModelCatalogEntry(restored, restored.availableModels[1]);
    assert.equal(projected.catalog_stale, true);
    assert.equal(projected.supported_in_api, false);
    assert.equal(h.context.modelFromRecordLike(projected).catalogStale, true);
    const previousDigest = h.state().codexPlusPlus.aiOpenToolBenefitRelay.catalogSnapshot.digest;
    save([models[0], { ...models[1], label: "改名", team: { ...metadata, catalog_revision: 5 } }]);
    assert.notEqual(h.state().codexPlusPlus.aiOpenToolBenefitRelay.catalogSnapshot.digest, previousDigest);
    assert.equal(h.context.getAiOpenToolBenefitRelayConfig().availableModels[1].label, "改名");
  });
}

test("real load rejects another owner or generation and another bridge/config; invalidation preserves selection facts", () => {
  for (const change of [
    (h: ReturnType<typeof harness>) => { h.state().codexPlusPlus.aiOpenToolAuth.userID = "other"; },
    (h: ReturnType<typeof harness>) => { h.state().codexPlusPlus.aiOpenToolAuth.authGeneration++; },
    (h: ReturnType<typeof harness>) => { h.state().codexPlusPlus.aiOpenToolBenefitRelay.bridgeBaseURL = "https://other.example"; },
    (h: ReturnType<typeof harness>) => h.changeBridge(),
  ]) {
    const h = harness(); h.context.saveAiOpenToolBridgeRelayState(h.auth, models, "team:123");
    h.state().agentConnectors = { relay: { relaySource: "aiopentool-benefit", availableModels: clone(models) } };
    change(h);
    assert.deepEqual(clone(h.context.getAiOpenToolBenefitRelayConfig().availableModels), [models[0]]);
    assert.equal(h.context.invalidateAiOpenToolRelayCatalogSnapshot(h.state()), true);
    assert.equal(h.state().codexPlusPlus.aiOpenToolBenefitRelay.catalogSnapshot, undefined);
    assert.equal(h.state().codexPlusPlus.aiOpenToolBenefitRelay.model, "team:123");
    assert.deepEqual(clone(h.state().agentConnectors.relay.availableModels), [models[0]]);
  }
});

test("late old-owner/generation saves and signed-out saves cannot overwrite the current catalog", () => {
  for (const mutate of [(auth: any) => { auth.userID = "old"; }, (auth: any) => { auth.authGeneration--; },
    (auth: any) => { delete auth.authGeneration; auth.accessToken = "old-token"; }]) {
    const h = harness(); h.context.saveAiOpenToolBridgeRelayState(h.auth, models);
    const old = clone(h.auth); mutate(old);
    assert.throws(() => h.context.saveAiOpenToolBridgeRelayState(old, [{ id: "team:old" }]), /authorization is stale/);
    assert.equal(h.writes(), 1);
    assert.equal(h.state().codexPlusPlus.aiOpenToolBenefitRelay.catalogSnapshot.models[1].id, "team:123");
  }
  const h = harness(); delete h.state().codexPlusPlus.aiOpenToolAuth;
  assert.throws(() => h.context.saveAiOpenToolBridgeRelayState(h.auth, models), /authorization is stale/);
  assert.equal(h.writes(), 0);
});

test("initial login without an assigned caller generation binds the current authenticated token; sign-out cannot restore it", () => {
  const h = harness(); const initial: any = clone(h.auth); delete initial.authGeneration;
  h.context.saveAiOpenToolBridgeRelayState(initial, models);
  assert.equal(h.state().codexPlusPlus.aiOpenToolBenefitRelay.catalogSnapshot.identity.authGeneration, owner.authGeneration);
  delete h.state().codexPlusPlus.aiOpenToolAuth;
  assert.equal(h.context.getAiOpenToolBenefitRelayConfig(), null);
  assert.equal(h.context.invalidateAiOpenToolRelayCatalogSnapshot(h.state()), true);
});

test("clear removes snapshot even if legacy IDs are empty, and malformed metadata cannot survive writer/reload", () => {
  const h = harness(); h.context.saveAiOpenToolBridgeRelayState(h.auth, models, "team:123");
  h.state().codexPlusPlus.aiOpenToolBenefitRelay.availableModels = [];
  const cleared = h.context.clearAiOpenToolBenefitRelayModelCatalogFromState(h.state());
  assert.equal(cleared.changed, true);
  assert.equal(cleared.state.codexPlusPlus.aiOpenToolBenefitRelay.catalogSnapshot, undefined);
  assert.equal(cleared.state.codexPlusPlus.aiOpenToolBenefitRelay.model, "team:123");
  h.context.saveAiOpenToolBridgeRelayState(h.auth, [models[0], { ...models[1], team: { ...metadata, snapshot_id: {} } }]);
  assert.deepEqual(clone(h.context.getAiOpenToolBenefitRelayConfig().availableModels), [models[0]]);
});
