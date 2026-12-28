import assert from "node:assert/strict";
import test from "node:test";
import { OfficialToolCompatibility } from "./official-app-server-tool-compat.js";
import { OfficialCallerToolRegistration } from "./official-caller-tool-registration.js";
import { buildOfficialAppServerPlan } from "./official-app-server-responses-adapter.js";

const fn = (name: string) => ({ type: "function", name, parameters: { type: "object", properties: {} } });
const tools = [
  { type: "custom", name: "exec" }, fn("wait"), fn("request_user_input"),
  { type: "namespace", name: "collaboration", tools: [fn("wait")] },
];

test("wrapping custom history omits custom item IDs and preserves the caller's receipt link", () => {
  const compat = new OfficialToolCompatibility(tools, { registerCallerCallbacks: true });
  for (const offset of [19, 20, 158]) {
    const call_id = "call_parcel_" + offset;
    const input = "a line\nwith \"quotes\"";
    const call = { type: "custom_tool_call", id: offset === 158 ? call_id : "ctc_" + call_id, call_id, name: "exec", input, status: "completed" };
    const output = [{ type: "input_text", text: call.id }];
    const receipt = { type: "custom_tool_call_output", id: "ctco_parcel_" + offset, call_id, output };
    const history = [...Array.from({ length: offset }, () => ({ type: "message", role: "user", content: "hello" })), call, receipt];
    const saved = structuredClone(history);
    const [wrapped, result] = compat.nativeHistory(history).slice(offset) as Record<string, unknown>[];
    assert.equal(wrapped.type, "function_call");
    assert.equal(wrapped.call_id, call_id);
    assert.deepEqual(JSON.parse(String(wrapped.arguments)), { input });
    assert.equal(Object.hasOwn(wrapped, "id"), false);
    assert.deepEqual(result, { type: "function_call_output", call_id, output });
    assert.deepEqual(history, saved);
    assert.deepEqual(new OfficialToolCompatibility(tools, { preserveRawCustom: true }).nativeHistory(history), history);
    const providerPair = [{ ...call, id: "fc_existing" }, { ...receipt, id: "fco_existing" }];
    assert.deepEqual((compat.nativeHistory(providerPair) as Record<string, unknown>[]).map(i => i.id), ["fc_existing", "fco_existing"]);
  }
});

test("a caller desktop namespace travels with the flat callbacks and returns to its declaring client", () => {
  const group = { type: "namespace", name: "mcp__codex_app", tools: [
    "automation_update", "load_workspace_dependencies", "navigate_to_codex_page", "open_in_codex", "read_thread_terminal",
  ].map(fn) };
  const catalog = [...tools, group, { type: "web_search" }];
  assert(OfficialCallerToolRegistration.supports(catalog));
  const compat = new OfficialToolCompatibility(catalog, { registerCallerCallbacks: true });
  const registration = compat.callerRegistration!;
  const alias = [...compat.namespaces].find(([,name]) => name === group.name)?.[0];
  assert(alias);
  assert.notEqual(alias, group.name);
  assert(registration.directNamespaces(true).includes(alias));
  assert(!registration.directNamespaces(true).includes(group.name));
  for (const { name } of group.tools) {
    const call = { type: "function_call", namespace: group.name, name, call_id: "id-" + name, arguments: "{}" };
    const receipt = { type: "function_call_output", namespace: group.name, name, call_id: call.call_id, output: "ok" };
    const [nativeCall, nativeReceipt] = compat.nativeHistory([call, receipt]);
    assert.deepEqual(nativeCall, { ...call, namespace: alias });
    assert.deepEqual(nativeReceipt, { ...receipt, namespace: alias });
    assert(registration.owns(alias, name));
    assert(!registration.owns(group.name, name));
    assert.deepEqual(compat.clientItem(nativeCall as Record<string, unknown>), call);
    assert.deepEqual(compat.clientEvents([{ type: "response.output_item.done", item: nativeCall }]),
      [{ type: "response.output_item.done", item: call }]);
  }
  assert(!registration.owns(alias, "undeclared"));
  assert(!OfficialCallerToolRegistration.supports([...tools, { ...group, name: "mcp__unknown" }]));
  assert(!OfficialCallerToolRegistration.supports([...tools, { ...group, tools: [{ type: "custom", name: "exec" }] }]));
  assert.throws(() => new OfficialToolCompatibility([...catalog, group], { registerCallerCallbacks: true }),
    { message: "official_app_server_caller_tool_collision" });
});

test("registration distinguishes same-name calls by owner in history and in the caller response", () => {
  const original = structuredClone(tools);
  const compat = new OfficialToolCompatibility(tools, { registerCallerCallbacks: true });
  const reg = compat.callerRegistration!;
  for (const [namespace, name] of [["caller_tools", "wait"], ["caller_collaboration", "wait"]]) {
    assert(reg.owns(namespace, name));
  }
  assert(!reg.owns("caller_collaboration", "request_user_input"));
  assert(!reg.owns(undefined, "wait"));
  const calls = [
    { type: "function_call", name: "wait", call_id: "a", arguments: "{}" },
    { type: "function_call", name: "wait", namespace: "collaboration", call_id: "b", arguments: "{}" },
    { type: "custom_tool_call", name: "exec", input: "中文\n", call_id: "c" },
  ];
  const native = compat.nativeHistory(calls) as Record<string, unknown>[];
  assert.deepEqual(native.map(c => c.namespace), ["caller_tools", "caller_collaboration", "caller_tools"]);
  assert.deepEqual(native.map(c => compat.clientItem(c)), calls);
  const unrelated = { ...native[2], namespace: "other" };
  assert.strictEqual(compat.clientItem(unrelated), unrelated);
  const receipts = [
    { type: "custom_tool_call_output", call_id: "c", output: "OK" },
    { type: "function_call_output", call_id: "b", name: "wait", namespace: "collaboration", output: "DONE" },
  ];
  assert.deepEqual(compat.nativeHistory([...calls, ...receipts]).slice(-2), [
    { ...receipts[0], type: "function_call_output" }, { ...receipts[1], namespace: "caller_collaboration" },
  ]);
  assert.deepEqual(tools, original);
});

test("duplicate registrations fail within the same owner", () => {
  for (const duplicate of [fn("wait"), tools[3]]) {
    assert.throws(() => new OfficialToolCompatibility([...tools, duplicate], { registerCallerCallbacks: true }),
      { message: "official_app_server_caller_tool_collision" });
  }
});

test("a client declaring the callback pair in its own namespace retains both calls", () => {
  for (const owner of ["client_tasks", "caller_tools"]) {
    const group = { type: "namespace", name: owner, tools: [fn("wait"), fn("request_user_input")] };
    const plan = buildOfficialAppServerPlan({ input: "test", tools: [group] });
    const compat = plan.toolCompatibility!;
    assert.deepEqual(compat.callerRegistration!.tools, [group]);
    assert.deepEqual(compat.callerRegistration!.directNamespaces(false), [owner]);
    for (const { name } of group.tools) {
      const call = { type: "function_call", name, namespace: owner, call_id: name, arguments: "{}" };
      assert(compat.callerRegistration!.owns(owner, name));
      assert(!compat.callerRegistration!.owns(undefined, name));
      assert.deepEqual(compat.nativeHistory([call]), [call]);
      assert.deepEqual(compat.clientItem(call), call);
    }
    for (const name of ["functions", "collaboration", "mcp__tasks"]) {
      assert(!OfficialCallerToolRegistration.supports([{ ...group, name }]));
    }
  }
});

test("restored custom call ids are removed when the item is presented as a function call", () => {
  const group = { type: "namespace", name: "client_tasks", tools: [fn("wait"), fn("request_user_input")] };
  const call = { type: "function_call", id: "ctc_call_legacy", name: "wait", namespace: "client_tasks", call_id: "call-legacy", arguments: "{}" };
  const receipt = { type: "function_call_output", id: "ctco_call_legacy", name: "wait", namespace: "client_tasks", call_id: "call-legacy", output: "done" };
  const plan = buildOfficialAppServerPlan({ tools: [group], input: [{ type: "message", role: "user", content: "start" }, call, receipt] });
  assert.equal(Object.hasOwn(plan.historyItems?.[1] ?? {}, "id"), false);
  assert.equal(Object.hasOwn(plan.historyItems?.[2] ?? {}, "id"), false);
  assert.equal(plan.historyItems?.[1]?.call_id, "call-legacy");
  assert.equal(plan.historyItems?.[2]?.call_id, "call-legacy");
});

test("an explicitly owned callback pair keeps its owner alongside hosted search", () => {
  const group = { type: "namespace", name: "client_tasks", tools: [fn("wait"), fn("request_user_input")] };
  for (const [search, mode] of [
    [{ type: "web_search", external_web_access: false }, "cached"],
    [{ type: "web_search_preview" }, "live"],
  ] as const) {
    for (const catalog of [[group, search], [search, group]]) {
      const compat = new OfficialToolCompatibility(catalog, { registerCallerCallbacks: true });
      assert.equal(compat.callerRegistration?.explicitNamespace, group.name);
      assert.deepEqual(compat.callerRegistration?.tools, [group]);
      assert.deepEqual(compat.callerRegistration?.directNamespaces(compat.webSearch), ["web", group.name]);
      assert.equal(compat.config().web_search, mode);
      assert.equal(compat.callerRegistration?.owns("web", "wait"), false);
    }
  }
  assert.equal(OfficialCallerToolRegistration.supports([group, fn("wait"), { type: "web_search" }]), false);
  assert.equal(OfficialCallerToolRegistration.supports([{ ...group, name: "functions" }, { type: "web_search" }]), false);
});

test("adding hosted search to the two legacy callbacks retains the caller's registration", () => {
  const wait = fn("wait"), ask = fn("request_user_input");
  for (const [search, mode] of [
    [{ type: "web_search", external_web_access: false }, "cached"],
    [{ type: "web_search_preview" }, "live"],
  ] as const) {
    for (const catalog of [[search, wait, ask], [wait, search, ask], [wait, ask, search]]) {
      const plan = buildOfficialAppServerPlan({ input: "test", tools: catalog });
      const registration = plan.toolCompatibility?.callerRegistration;
      assert.ok(registration);
      assert.deepEqual(registration.directNamespaces(true), ["web", "caller_tools"]);
      assert.equal(plan.toolCompatibility?.config().web_search, mode);
      for (const name of ["wait", "request_user_input"]) {
        const call = { type: "function_call", call_id: name + "-1", name, arguments: "{}" };
        const registered = registration.toNative(call);
        assert.equal(registered.namespace, "caller_tools");
        assert.deepEqual(registration.toCaller(registered), call);
        assert.equal(registration.owns("web", name), false);
      }
    }
  }
});

test("standard CLI passes cache-only search through without enabling live access", () => {
  const cached = { type: "web_search", external_web_access: false };
  const live = { type: "web_search", external_web_access: true };
  for (const [searchTools, expected] of [
    [[cached], "cached"], [[...tools, cached], "cached"], [[cached, cached], "cached"],
    [[live], "live"], [[{ type: "web_search" }], "live"], [[{ type: "web_search_preview" }], "live"],
  ] as const) {
    const plan = buildOfficialAppServerPlan({ input: "test", tools: [...searchTools] });
    assert.equal((plan.threadStart?.params.config as Record<string, unknown>).web_search, expected);
  }
  for (const searchTools of [[cached, live], [live, cached], [{ ...cached, external_web_access: "false" }],
    [{ ...cached, type: "web_search_preview" }]]) {
    assert.throws(() => buildOfficialAppServerPlan({ input: "test", tools: searchTools }),
      { message: "official_app_server_web_search_options_unsupported" });
  }
});

test("registration is limited to the caller contract and the standard CLI", () => {
  assert.equal(OfficialCallerToolRegistration.supports(tools.slice(0, 2)), false);
  assert.equal(OfficialCallerToolRegistration.supports([...tools, { type: "image_generation" }]), false);
  assert.equal(new OfficialToolCompatibility(tools).callerRegistration, undefined);
  assert.equal(new OfficialToolCompatibility(tools, { registerCallerCallbacks: true, preserveRawCustom: true }).callerRegistration, undefined);
  const withoutSearch = new OfficialToolCompatibility(tools, { registerCallerCallbacks: true });
  assert.equal(withoutSearch.config().web_search, "disabled");
  assert.deepEqual(withoutSearch.callerRegistration!.directNamespaces(false), ["caller_tools", "caller_collaboration"]);
});

test("the two caller callbacks alone register together through the standard plan", () => {
  const pair = [fn("request_user_input"), fn("wait")];
  const plan = buildOfficialAppServerPlan({ input: "test", tools: pair });
  assert.deepEqual(plan.dynamicTools?.map(t => t.name), ["caller_tools"]);
  const members = plan.dynamicTools?.[0].tools;
  assert(Array.isArray(members));
  assert.deepEqual(members.map(t => t.name), pair.map(t => t.name));
  const config = plan.threadStart?.params.config;
  assert(config && typeof config === "object" && "features" in config && "web_search" in config);
  const features = config.features;
  assert(features && typeof features === "object" && "shell_tool" in features && "code_mode" in features);
  assert.equal(features.shell_tool, false);
  assert.deepEqual(features.code_mode, { enabled: true, direct_only_tool_namespaces: ["caller_tools"] });
  assert.equal(config.web_search, "disabled");
  assert.deepEqual(plan.threadStart?.params.environments, []);
  const compat = plan.toolCompatibility!;
  for (const { name } of pair) {
    const call = { type: "function_call", name, call_id: "sample-" + name, arguments: "{}" };
    const [registered] = compat.nativeHistory([call]) as Record<string, unknown>[];
    assert.equal(registered.namespace, "caller_tools");
    assert.deepEqual(compat.clientItem(registered), call);
  }
  assert(!OfficialCallerToolRegistration.supports([...pair, fn("unrelated")]));
});
