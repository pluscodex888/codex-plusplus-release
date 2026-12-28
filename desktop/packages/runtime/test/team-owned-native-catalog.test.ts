import test from "node:test";
import assert from "node:assert/strict";
import { teamOwnedNativeCatalog, OWNED_NATIVE_HISTORY_SCHEDULING_LIMIT as limit } from "../src/team/team-owned-native-catalog";

test("private scheduling catalog changes only three native limits and preserves model instructions", () => {
  const original = { models: [{ slug: "physical-model", base_instructions: '中文 { keep [ \\"text\\" ] } 🧪',
    context_window: 200000, max_context_window: 400000, auto_compact_token_limit: 180000,
    supported_reasoning_levels: [{ effort: "low", description: "unchanged" }], supports_parallel_tool_calls: true,
    model_messages: { instructions_template: "exact\n{{ personality }}" }, opaque: { preserve: true } }], extra: "retained" };
  for (const raw of [JSON.stringify(original), JSON.stringify(original, null, 2), JSON.stringify(original, null, 2).replace(/\n/g, "\r\n")]) {
    const result = JSON.parse(teamOwnedNativeCatalog(Buffer.concat([Buffer.from([0, 255, 0]), Buffer.from(raw), Buffer.from([0, 255])])));
    assert.deepEqual(result, { ...original, models: original.models.map(row => ({ ...row, context_window: limit, max_context_window: limit, auto_compact_token_limit: limit })) });
  }
});

test("missing, truncated, ambiguous and malformed native catalogs fail locally", () => {
  const one = '{"models":[{"slug":"one"}]}';
  for (const raw of ["unrelated", one.slice(0, -1), one + "\0" + one, '{"models":[]}', '{"models":[null]}', '{"models":[{"slug":42}]}']) {
    assert.throws(() => teamOwnedNativeCatalog(Buffer.from(raw)), /team_owned_native_catalog_unverified/);
  }
});

test("binary catalog extraction rejects invalid UTF-8 instead of changing instructions", () => {
  const bytes = Buffer.concat([Buffer.from('{"models":[{"slug":"one","base_instructions":"'), Buffer.from([0xff]), Buffer.from('"}]}')]);
  assert.throws(() => teamOwnedNativeCatalog(bytes), /team_owned_native_catalog_unverified/);
});
