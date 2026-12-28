import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { readEffectiveTeamRolloutHistory, PC_EFFECTIVE_HISTORY_SOURCE_PIN } from "../src/team/team-effective-rollout-history";
import { readPublicTeamHistory } from "../src/team/team-public-context";
import { readTeamNativeRolloutHistory } from "../src/team/team-native-history-apply";
import { TEAM_HISTORY_BYTE_BUDGET } from "../src/team/team-context-protocol";
import type { PublicTeamBinding } from "../src/team/team-public-binding";

// Synthetic wire fixtures only; no user rollout is read or checked into Git.
const row = (type: string, payload: unknown) => JSON.stringify({ type, payload });
const event = (type: string, fields: Record<string, unknown> = {}) => row("event_msg", { type, ...fields });
const msg = (role: string, text: string) => JSON.stringify({ type: "message", role, content: [{ type: role === "assistant" ? "output_text" : "input_text", text }] });
const item = (raw: string) => '{"type":"response_item","payload":' + raw + "}";
const checkpoint = (items: string[], extra = "") => '{"type":"compacted","payload":{"message":"synthetic checkpoint","replacement_history":[' + items.join(",") + "]" + extra + "}}";
const turn = (id: string, items: string[], extra: string[] = []) => [event("task_started", { turn_id: id }), row("turn_context", { turn_id: id }), ...items.map(item), ...extra, event("task_complete", { turn_id: id })];
function fixture(t: test.TestContext) {
  const root = mkdtempSync(join(process.env.TEMP!, "effective-rollout-")), path = join(root, "rollout.jsonl");
  t.after(() => rmSync(root, { recursive: true, force: true }));
  return { path, write(rows: string[], meta = true) { writeFileSync(path, [...(meta ? [row("session_meta", { id: "thread" })] : []), ...rows].join("\n") + "\n"); },
    read: () => readTeamNativeRolloutHistory(path, "thread") };
}

test("reader pin is the PC native checkpoint source, not the older Linux implementation", () => {
  assert.equal(PC_EFFECTIVE_HISTORY_SOURCE_PIN, "bf6f0a4ec97919bf697cdc532e7b8af4ec482fc6");
});

test("ordinary legacy string content remains raw when no rollback needs boundary classification", t => {
  const f = fixture(t), raw = '{ "type":"message", "role":"user", "content":"prior" }';
  for (const rows of [[item(raw)], [checkpoint([raw])], [item(raw), event("thread_rolled_back", { num_turns: 0 })]]) {
    f.write(rows); assert.equal(f.read(), "[" + raw + "]");
  }
  f.write([item(raw), event("thread_rolled_back", { num_turns: 1 })]);
  assert.throws(f.read, /effective_reader_required/);
});

test("public and native readers share exact effective payload bytes, tool IDs, and opaque fields", t => {
  const f = fixture(t);
  const raw = ['{ "type":"message", "role":"user", "content":[{"type":"input_text","text":"中文\\nkeep"}] }',
    '{ "type":"reasoning", "id":"rs_original", "encrypted_content":"opaque==", "opaque":{"n":1e+3} }',
    '{ "type":"function_call", "id":"fc_original", "call_id":"call_same", "name":"read", "arguments":"{\\"path\\":\\"a\\"}" }',
    '{ "type":"function_call_output", "id":"fco_original", "call_id":"call_same", "output":"黄鹂" }'];
  f.write([checkpoint(raw), event("task_started", { turn_id: "current" }), item(msg("user", "excluded"))]);
  const publicRaw = readPublicTeamHistory({ rolloutPath: f.path, threadId: "thread", nativeTurnId: "current" } as PublicTeamBinding);
  assert.equal(publicRaw, "[" + raw.join(",") + "]");
  f.write([checkpoint(raw)]);
  assert.equal(f.read(), publicRaw);
});

test("more than 256 items are accepted; byte budget checks the complete final history", t => {
  const f = fixture(t), raw = Array.from({ length: 300 }, (_, n) => msg("assistant", String(n)));
  f.write(raw.map(item)); assert.equal(f.read(), "[" + raw.join(",") + "]");
  const empty = msg("assistant", "");
  const exact = msg("assistant", "x".repeat(TEAM_HISTORY_BYTE_BUDGET - Buffer.byteLength(empty) - 2));
  f.write([item(exact)]); assert.equal(Buffer.byteLength(f.read()), TEAM_HISTORY_BYTE_BUDGET);
  f.write([item(exact), item(msg("assistant", "extra"))]);
  assert.throws(f.read, error => { assert.equal((error as { code: string }).code, "team_history_too_large"); assert.equal((error as { status: number }).status, 413); return true; });
});

test("obsolete pre-compaction bytes can exceed 2 MiB without rejecting a valid complete replacement", t => {
  const f = fixture(t), kept = msg("user", "current native history");
  f.write([item(msg("assistant", "x".repeat(TEAM_HISTORY_BYTE_BUDGET + 100))), checkpoint([kept])]);
  assert.equal(f.read(), "[" + kept + "]");
});

test("a surviving checkpoint stops boundary interpretation of obsolete legacy history", t => {
  const f = fixture(t), kept = msg("user", "native checkpoint base");
  f.write([item('{"type":"message","role":"user","content":"old legacy string"}'),
    ...turn("kept", [kept], [checkpoint([kept])]), ...turn("removed", [msg("user", "remove")]), event("thread_rolled_back", { num_turns: 1 })]);
  assert.equal(f.read(), "[" + kept + "]");
});

test("latest surviving checkpoint replaces earlier history and keeps its own suffix", t => {
  const f = fixture(t), one = msg("user", "one"), two = msg("user", "two"), tail = msg("assistant", "tail");
  f.write([...turn("one", [one], [checkpoint([one])]), ...turn("two", [two], [checkpoint([one, two])]), item(tail)]);
  assert.equal(f.read(), "[" + [one, two, tail].join(",") + "]");
});

test("rollback ignores a newer discarded checkpoint and replays the older checkpoint's original suffix", t => {
  const f = fixture(t), first = msg("user", "first"), firstAnswer = msg("assistant", "first answer"), second = msg("user", "second"), later = msg("user", "third");
  const original = [first, firstAnswer];
  f.write([...turn("one", original, [checkpoint(original)]), ...turn("two", [second], [checkpoint([msg("user", "discarded compressed second")])]), event("thread_rolled_back", { num_turns: 1 }), ...turn("three", [later])]);
  assert.equal(f.read(), "[" + [...original, later].join(",") + "]");
});

test("rollback skips context-only segments without consuming an extra user turn", t => {
  const f = fixture(t), initial = msg("developer", "persistent"), a = msg("user", "a"), b = msg("user", "b");
  f.write([item(initial), ...turn("a", [a], [checkpoint([initial, a])]), ...turn("b", [b]),
    ...turn("context-only", [msg("user", "<environment_context>ctx</environment_context>")], [checkpoint([msg("user", "bad checkpoint")])]), event("thread_rolled_back", { num_turns: 1 })]);
  assert.equal(f.read(), "[" + [initial, a].join(",") + "]");
});

test("incomplete and aborted turns, repeated rollback, zero, and excessive counts preserve initial context", t => {
  const f = fixture(t), initial = msg("developer", "persistent"), a = msg("user", "a"), b = msg("user", "b");
  f.write([item(initial), ...turn("a", [a]), event("task_started", { turn_id: "b" }), item(b), checkpoint([initial, a, b]),
    event("turn_aborted", { turn_id: "b" }), event("thread_rolled_back", { num_turns: 1 }), event("thread_rolled_back", { num_turns: 0 })]);
  assert.equal(f.read(), "[" + [initial, a].join(",") + "]");
  f.write([item(initial), ...turn("a", [a]), ...turn("b", [b]), event("thread_rolled_back", { num_turns: 1 }), event("thread_rolled_back", { num_turns: 1 })]);
  assert.equal(f.read(), "[" + initial + "]");
  f.write([item(initial), ...turn("a", [a]), event("thread_rolled_back", { num_turns: 99 })]);
  assert.equal(f.read(), "[" + initial + "]");
  f.write([item(initial), event("thread_rolled_back", { num_turns: 1 })]);
  assert.equal(f.read(), "[" + initial + "]");
});

test("rollback removes per-turn contextual fragments but retains earlier work", t => {
  const f = fixture(t), a = msg("user", "a"), answer = msg("assistant", "answer"), b = msg("user", "b");
  const contexts = [msg("developer", "<model_switch>different model</model_switch>"), msg("user", "# AGENTS.md instructions for synthetic\n</INSTRUCTIONS>"),
    msg("user", "<skill>skill</skill>"), msg("user", "<external_context>opaque</external_context>"), msg("user", '<hook_prompt hook_run_id="h1">hook</hook_prompt>')];
  f.write([...turn("a", [a, answer]), ...turn("b", [...contexts, b]), event("thread_rolled_back", { num_turns: 1 })]);
  assert.equal(f.read(), "[" + [a, answer].join(",") + "]");
});

test("hook XML entities are decoded before deciding whether a message is contextual", t => {
  const f = fixture(t), original = msg("user", "original");
  for (const hook of ['<hook_prompt hook_run_id="&#32;">empty id</hook_prompt>', '<hook_prompt hook_run_id="valid">bad &missing;</hook_prompt>']) {
    f.write([item(original), item(msg("user", hook)), event("thread_rolled_back", { num_turns: 1 })]);
    assert.equal(f.read(), "[" + original + "]", "invalid hook is a real user boundary");
  }
  const hook = msg("user", '<hook_prompt hook_run_id="h&amp;1">a &lt;b&gt;</hook_prompt>');
  f.write([item(original), item(hook), item(msg("user", "remove")), event("thread_rolled_back", { num_turns: 1 })]);
  assert.equal(f.read(), "[" + original + "]", "valid contextual hook preceding removed turn is also removed");
});

test("first-turn rollback removes only same-turn model/effort fragments and preserves raw siblings", t => {
  const f = fixture(t);
  const retainedFragment = '{ "type":"input_text", "text":"keep", "opaque":{"n":1e+3} }';
  const raw = '{ "type":"message", "role":"developer", "opaque":"original", "content":[' + JSON.stringify({ type: "input_text", text: "<model_switch>drop</model_switch>" }) + "," + retainedFragment + '], "internal_chat_message_metadata_passthrough":{"turn_id":"one"} }';
  const user = JSON.stringify({ type: "message", role: "user", content: [{ type: "input_text", text: "a" }], internal_chat_message_metadata_passthrough: { turn_id: "one" } });
  f.write([item(raw), ...turn("one", [user]), event("thread_rolled_back", { num_turns: 1 })]);
  const expected = raw.replace('[' + JSON.stringify({ type: "input_text", text: "<model_switch>drop</model_switch>" }) + "," + retainedFragment + ']', '[' + retainedFragment + ']');
  assert.equal(f.read(), "[" + expected + "]");
});

test("agent-message and structured inter-agent assistant messages count as user boundaries", t => {
  const f = fixture(t), user = msg("user", "retained"), comm = { author: "/root", recipient: "/root/worker", content: "do work", trigger_turn: false };
  for (const injected of [JSON.stringify({ type: "agent_message", author: "/root", recipient: "/root/worker", content: [{ type: "input_text", text: "task" }] }), msg("assistant", JSON.stringify(comm))]) {
    f.write([...turn("one", [user]), ...turn("two", [injected]), event("thread_rolled_back", { num_turns: 1 })]);
    assert.equal(f.read(), "[" + user + "]");
  }
});

test("dedicated inter-agent rows use pinned model-input mapping with encrypted payload and ID intact", t => {
  const f = fixture(t);
  f.write([row("inter_agent_communication", { id: "msg_original", author: "/root", recipient: "/root/worker", content: "", trigger_turn: true, encrypted_content: "opaque==", internal_chat_message_metadata_passthrough: { turn_id: "turn" } })]);
  assert.deepEqual(JSON.parse(f.read()), [{ type: "agent_message", id: "msg_original", author: "/root", recipient: "/root/worker", content: [
    { type: "input_text", text: "Message Type: NEW_TASK\nTask name: /root/worker\nSender: /root\nPayload:\n" }, { type: "encrypted_content", encrypted_content: "opaque==" }], internal_chat_message_metadata_passthrough: { turn_id: "turn" } }]);
  const converted = f.read().slice(1, -1);
  // Native record_items also appends both persisted entries if both exist.
  f.write([row("inter_agent_communication", { id: "msg_original", author: "/root", recipient: "/root/worker", content: "", trigger_turn: true, encrypted_content: "opaque==", internal_chat_message_metadata_passthrough: { turn_id: "turn" } }), item(converted)]);
  assert.equal(f.read(), "[" + converted + "," + converted + "]");
  f.write([row("inter_agent_communication", { author: "/root", recipient: "/root/worker", content: "x", trigger_turn: false, unknown_opaque: "cannot discard" })]);
  assert.throws(f.read, /effective_reader_required/);
});

test("unproven legacy checkpoints reject clearly, while obsolete ones behind a complete modern checkpoint do not block", t => {
  const f = fixture(t), kept = msg("user", "kept"), legacy = row("compacted", { message: "legacy summary only" });
  f.write([legacy]); assert.throws(f.read, /effective_reader_required/);
  f.write([legacy, checkpoint([kept])]); assert.equal(f.read(), "[" + kept + "]");
  f.write([checkpoint([kept], ',"replacement_history_metadata":[]')]); assert.throws(f.read, /checkpoint_invalid/);
  f.write([row("compacted", { replacement_history: [] })]); assert.throws(f.read, /checkpoint_invalid/);
  f.write([row("compacted", { message: "bad", replacement_history_metadata: [] })]); assert.throws(f.read, /checkpoint_invalid/);
});

test("wrong/missing/duplicate thread identity, malformed UTF8, partial lines and missing current turn fail closed", t => {
  const f = fixture(t);
  f.write([item(msg("assistant", "not a thread"))], false); assert.throws(f.read, /identity_mismatch/);
  f.write([row("session_meta", { id: "thread" })]); assert.throws(f.read, /identity_mismatch/);
  f.write([row("session_meta", { id: "another", session_id: "thread" })], false); assert.throws(f.read, /identity_mismatch/);
  f.write([]); assert.throws(() => readTeamNativeRolloutHistory(f.path, "other"), /identity_mismatch/);
  assert.throws(() => readEffectiveTeamRolloutHistory({ path: f.path, threadId: "thread", beforeNativeTurnId: "absent", errorScope: "public" }), /boundary_missing/);
  writeFileSync(f.path, row("session_meta", { id: "thread" })); assert.throws(f.read, /write_in_progress/);
  writeFileSync(f.path, Buffer.from([0xff, 0x0a])); assert.throws(f.read, /invalid_utf8/);
  for (const num_turns of [-1, 1.5, "1", 2 ** 32]) { f.write([event("thread_rolled_back", { num_turns })]); assert.throws(f.read, /rollback_invalid/); }
});
