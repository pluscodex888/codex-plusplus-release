import test from "node:test";
import assert from "node:assert/strict";
import { officialInputHistory, restoreHistoricalNamespaceDescriptions } from "./official-app-server-history.js";
import { buildOfficialAppServerPlan } from "./official-app-server-responses-adapter.js";

const child = { type: "function", name: "capability_probe", description: "Original child description",
  parameters: { type: "object", properties: { literal: { default: { type: "namespace", name: "data", tools: [] } } } } };
const catalog = { type: "namespace", name: "functions", tools: [child] };
const user = { type: "message", role: "user", content: [{ type: "input_text", text: "Continue existing conversation" }] };

test("H27 generation and compact history supply the official empty namespace default without mutating retained history", () => {
  const source = [{ type: "additional_tools", tools: [catalog] }, user];
  const before = structuredClone(source);
  const plan = buildOfficialAppServerPlan({ input: source }, "existing-thread", { nativeRawToolCatalog: true });
  const expected = { ...source[0], tools: [{ ...catalog, description: "" }] };
  assert.deepEqual(plan.historyInject?.params.items, [expected]);
  assert.deepEqual(officialInputHistory(source), [expected, user]);
  assert.deepEqual(source, before);
  assert.equal((plan.historyItems![0].tools as any[])[0].tools[0], child);
});

test("tool search receipts use the same default, preserve nested descriptions, and are idempotent", () => {
  const nested = { type: "namespace", name: "plugin", description: "Original namespace description", tools: [catalog] };
  const receipt = { type: "tool_search_output", call_id: "original-call", execution: "client", status: "completed", tools: [nested] };
  const result = restoreHistoricalNamespaceDescriptions(receipt);
  assert.deepEqual(result, { ...receipt, tools: [{ ...nested, tools: [{ ...catalog, description: "" }] }] });
  assert.equal(restoreHistoricalNamespaceDescriptions(result), result);
  assert.equal(Object.hasOwn(catalog, "description"), false);
});

test("present values and arbitrary tool payloads are never rewritten", () => {
  for (const description of ["Original exact text\r\n", "", null, 42]) {
    const item = { type: "additional_tools", tools: [{ ...catalog, description }] };
    assert.equal(restoreHistoricalNamespaceDescriptions(item), item);
  }
  for (const item of [user, { type: "function_call", name: "exec", arguments: JSON.stringify(catalog) },
    { type: "function_call_output", call_id: "id", output: [catalog] },
    { type: "message", role: "user", tools: [catalog], content: JSON.stringify(catalog) },
    { type: "additional_tools", tools: [child] }]) {
    assert.equal(restoreHistoricalNamespaceDescriptions(item), item);
  }
});
