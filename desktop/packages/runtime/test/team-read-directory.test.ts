import assert from "node:assert/strict";
import test from "node:test";
import { TeamDirectoryStore, TeamReadUpstreamError, parseTeamDirectory, parseTeamInstance,
  parseTeamReadCapabilities, teamDirectoryScopeKey, type TeamDirectoryScope } from "../src/team/team-directory";

const role = { id: 9, role_key: "assistant", name: "协调助手", description: "", default_model: "gpt-6-astra",
  default_reasoning_effort: "high", base_role: true, model_changeable: false, sort_order: 0 };
const instance = { id: 3, template_id: 1, template_key: "coding", name: "开发团队", description: "目录配置",
  roles: [{ ...role, effective_model: "gpt-6-astra" }] };
const template = { id: 1, template_key: "coding", name: "开发", description: "", enabled: true, roles: [role] };
const response = (data: unknown) => ({ status: 200, body: JSON.stringify({ success: true, message: "", data }) });
const listing = () => parseTeamDirectory(response({ instances: [instance], templates: [template] }));
const scope: TeamDirectoryScope = { serverBaseUrl: "https://gateway.example/api", sourceId: "aiopentool-benefit",
  ownerId: "owner-1", authGeneration: "1" };

test("parse existing instance/template/role metadata without inventing execution authority", () => {
  const directory = listing();
  assert.equal(directory.instances[0].id, "3");
  assert.equal(directory.instances[0].roles[0].effectiveModel, "gpt-6-astra");
  assert.equal(directory.instances[0].roles[0].modelChangeable, false);
  assert.equal(directory.templates[0].templateKey, "coding");
  assert.equal("executionEnabled" in directory.instances[0], false);
  assert.equal("model" in directory.instances[0], false);
  assert.equal(Object.isFrozen(directory.instances[0].roles), true);
  assert.deepEqual(parseTeamDirectory(response({ instances: [], templates: [] })), { instances: [], templates: [] });
});

test("read capability parses an explicit execution flag without granting runtime execution", () => {
  assert.deepEqual(parseTeamReadCapabilities(response({ protocol: "team-read/v1", read_enabled: true, execution_enabled: false })),
    { protocol: "team-read/v1", readEnabled: true, executionEnabled: false });
  assert.equal(parseTeamReadCapabilities(response({protocol:"team-read/v1",read_enabled:true,execution_enabled:true})).executionEnabled,true);
  for (const data of [{ capabilities: ["team-read/v1"] }, { protocol: "team-read/v1", read_enabled: true },
    { protocol: "team-read/v1", read_enabled: true, execution_enabled: "true" },
    { protocol: "team-context-v1", read_enabled: true, execution_enabled: false }]) {
    assert.throws(() => parseTeamReadCapabilities(response(data)));
  }
});

test("instance read checks exact requested ID and preserves override without changing the default", () => {
  const parsed = parseTeamInstance(response({ ...instance, roles: [{ ...role, model_override: "glm-5.3", effective_model: "glm-5.3" }] }), "3");
  assert.equal(parsed.roles[0].defaultModel, "gpt-6-astra");
  assert.equal(parsed.roles[0].modelOverride, "glm-5.3");
  assert.throws(() => parseTeamInstance(response(instance), "4"), /identity/);
});

test("invalid and ambiguous directory data cannot become an empty or successful catalog", () => {
  for (const data of [{ instances: null, templates: [] }, { instances: [instance, instance], templates: [] },
    { instances: [{ ...instance, roles: [instance.roles[0], instance.roles[0]] }], templates: [] },
    { instances: [{ ...instance, id: 9007199254740992 }], templates: [] },
    { instances: [{ ...instance, roles: [{ ...instance.roles[0], model_changeable: "false" }] }], templates: [] }]) {
    assert.throws(() => parseTeamDirectory(response(data)));
  }
  assert.throws(() => parseTeamDirectory({ status: 200, body: '{"success":true,' }), /complete JSON/);
  assert.throws(() => parseTeamDirectory({ status: 200, body: JSON.stringify({ success: false, message: "配置不可用" }) }),
    (error: unknown) => error instanceof TeamReadUpstreamError && error.message === "配置不可用");
});

test("preserve structured business status/code/message/request/retryability and unstructured auth errors", () => {
  const body = JSON.stringify({ error: { code: "team_read_busy", message: "read queue busy", request_id: "server-request-1", retryable: true } });
  assert.throws(() => parseTeamDirectory({ status: 429, body }), (error: unknown) => {
    assert.ok(error instanceof TeamReadUpstreamError);
    assert.equal(error.status, 429); assert.equal(error.code, "team_read_busy");
    assert.equal(error.message, "read queue busy"); assert.equal(error.requestId, "server-request-1");
    assert.equal(error.retryable, true); assert.equal(error.body, body); return true;
  });
  assert.throws(() => parseTeamDirectory({ status: 401, body: "unauthorized" }),
    (error: unknown) => error instanceof TeamReadUpstreamError && error.status === 401 && error.code === undefined);
});

test("directory scope includes server, source, exact owner and authorization generation without credentials", () => {
  const key = teamDirectoryScopeKey(scope);
  assert.equal(key, teamDirectoryScopeKey({ ...scope, serverBaseUrl: scope.serverBaseUrl + "/" }));
  for (const changed of [{ ownerId: "owner-2" }, { sourceId: "native" }, { authGeneration: "2" },
    { serverBaseUrl: "https://gateway.example/other-api" }, { serverBaseUrl: "https://another.example/api" }]) {
    assert.notEqual(key, teamDirectoryScopeKey({ ...scope, ...changed }));
  }
  assert.throws(() => teamDirectoryScopeKey({ ...scope, serverBaseUrl: "https://secret@gateway.example" }));
  assert.throws(() => teamDirectoryScopeKey({ ...scope, authGeneration: "0" }));
});

test("account/source switch and logout prevent late catalog commits including same-owner relogin", () => {
  const store = new TeamDirectoryStore();
  store.activate(scope);
  const ticket = store.beginRefresh(scope);
  assert.equal(store.commit(ticket, listing()), true);
  assert.equal(store.commit(ticket, parseTeamDirectory(response({ instances: [], templates: [] }))), false);
  assert.equal(store.read(scope)?.instances.length, 1);
  const other = { ...scope, ownerId: "owner-2" };
  store.activate(other);
  assert.equal(store.read(scope), undefined);
  assert.equal(store.read(other), undefined);
  assert.equal(store.commit(ticket, listing()), false);
  assert.throws(() => store.beginRefresh(scope), /not active/);
  store.activate(scope);
  const beforeLogout = store.beginRefresh(scope);
  store.invalidate();
  store.activate(scope);
  assert.equal(store.commit(beforeLogout, listing()), false);
  assert.equal(store.read(scope), undefined);
});

test("out-of-order refresh cannot overwrite newer directory and auth generation invalidates old work", () => {
  const store = new TeamDirectoryStore();
  store.activate(scope);
  const old = store.beginRefresh(scope);
  const current = store.beginRefresh(scope);
  const empty = parseTeamDirectory(response({ instances: [], templates: [] }));
  assert.equal(store.commit(current, empty), true);
  assert.equal(store.commit(old, listing()), false);
  assert.equal(store.read(scope)?.instances.length, 0);
  const nextGeneration = { ...scope, authGeneration: "2" };
  store.activate(nextGeneration);
  assert.equal(store.commit(current, listing()), false);
  assert.equal(store.read(scope), undefined);
});
