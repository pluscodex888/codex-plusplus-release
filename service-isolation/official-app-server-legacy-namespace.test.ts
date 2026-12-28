import test from "node:test";
import assert from "node:assert/strict";
import { officialInputHistory, restoreHistoricalToolIdentity } from "./official-app-server-history.js";
import { buildOfficialAppServerPlan } from "./official-app-server-responses-adapter.js";
const alias = "client_ns_0d5a011050205b392ce2";
const tool = { type: "function", name: "spawn_agent", description: "Original\r\ntext", parameters: { type: "object", properties: { literal: { default: alias } } } };
const catalog = { type: "additional_tools", tools: [{ type: "namespace", name: alias, description: "Unchanged description", tools: [tool] }] };
const call = { type: "function_call", name: "spawn_agent", namespace: alias, call_id: "original-call", arguments: JSON.stringify({ literal: alias }) };
const receipt = { type: "function_call_output", call_id: "original-call", output: JSON.stringify(catalog) };
const user = { type: "message", role: "user", content: [{ type: "input_text", text: "Continue" }] };
test("legacy namespace restoration changes only exact protocol identities in generation and compaction", () => {
  const source = [catalog, call, receipt, user], before = structuredClone(source);
  const expected = [{ ...catalog, tools: [{ ...catalog.tools[0], name: "collaboration" }] }, { ...call, namespace: "collaboration" }, receipt, user];
  assert.deepEqual(officialInputHistory(source), expected);
  const plan = buildOfficialAppServerPlan({ input: source }, "existing-thread", { nativeRawToolCatalog: true });
  assert.deepEqual(plan.historyItems, expected.slice(0, -1));
  assert.deepEqual(source, before);
  assert.equal((plan.historyItems![0].tools as any[])[0].tools[0], tool);
  assert.equal(restoreHistoricalToolIdentity(receipt), receipt);
});
test("restoration handles tool-search declarations, is idempotent, and preserves unrelated caller data", () => {
  const result = restoreHistoricalToolIdentity({ ...catalog, type: "tool_search_output", call_id: "search" });
  assert.equal((result.tools as any[])[0].name, "collaboration");
  assert.equal(restoreHistoricalToolIdentity(result), result);
  for (const item of [user, receipt, { ...call, namespace: "client_ns_unknown" }, { type: "additional_tools", tools: [{ ...tool, name: alias }] }, { ...user, content: JSON.stringify(catalog) }]) {
    assert.equal(restoreHistoricalToolIdentity(item), item);
  }
});
