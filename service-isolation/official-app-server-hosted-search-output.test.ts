import assert from "node:assert/strict";
import test from "node:test";
import { projectAppServerNotification } from "./official-app-server-responses-adapter.js";
import { OfficialToolCompatibility } from "./official-app-server-tool-compat.js";

const url = "https://www.rfc-editor.org/info/rfc2606/";
type State = Parameters<typeof projectAppServerNotification>[1];
function turn(mode?: State["searchOutput"]): State {
  return { responseId: "response", itemId: "message", turnId: "current", text: "", outputStarted: false, completed: false, searchOutput: mode };
}
const item = { type: "webSearch", id: "search", query: "RFC 2606", action: { type: "search", query: "RFC 2606", queries: null },
  results: [{ type: "text_result", url, snippet: "not a citation" }, { url }, { url: "invalid" }] };
const send = (s: State, itemValue: object, method = "item/completed", turnId = "current") =>
  projectAppServerNotification({ method, params: { turnId, item: itemValue } }, s);

test("requested results preserve native object bytes after JSON encoding, order and empty lists", () => {
  const image = { type: "image_result", image_url: "https://cdn.example.org/cover.png",
    source_website_url: url, thumbnail_url: "https://cdn.example.org/thumb.png", caption: "Cover" };
  for (const native of [[], [item.results[0], image]]) {
    for (const mode of ["action", "sources"] as const) {
      const s = turn(mode); s.includeSearchResults = true;
      const events = send(s, { ...item, results: native });
      const out = s.outputItems![0];
      assert.equal(JSON.stringify(out.results), JSON.stringify(native));
      assert.notEqual(out.results, native);
      assert.deepEqual(events.find(e=>e.type==="response.output_item.done")?.item, out);
      assert.deepEqual((out.action as Record<string,unknown>).sources,
        mode === "sources" ? (native.length ? [{type:"url",url}] : []) : undefined);
    }
  }
  const s=turn("sources");
  send(s,{...item,results:[image]});
  assert.equal(s.outputItems![0].results,undefined);
  assert.deepEqual((s.outputItems![0].action as Record<string,unknown>).sources,[{type:"url",url}]);
});

test("either ordering of the text and image content types selects the same search configuration", () => {
  const config=(types: string[]) => new OfficialToolCompatibility([{type:"web_search",search_content_types:types}]).config();
  assert.deepEqual(config(["image","text"]),config(["text","image"]));
  assert.throws(()=>config(["image","image"]),/web_search_options_unsupported/);
});

test("an unclassified native search delivers explicitly requested results once without inventing an action", () => {
  const native = { ...item, action: { type: "other" } };
  const state = turn("sources");
  assert.deepEqual(send(state, native), []);
  state.includeSearchResults = true;
  assert.deepEqual(send(state, native, "item/completed", "previous"), []);
  const events = send(state, native);
  const expected = { type: "web_search_call", id: native.id, status: "completed", results: native.results };
  assert.deepEqual(events.filter(e => e.type === "response.output_item.done").map(e => e.item), [expected]);
  assert.deepEqual(send(state, native), []);
  assert.deepEqual(state.outputItems, [expected]);
  assert.notEqual(state.outputItems[0].results, native.results);
  const invalid = turn("action");
  invalid.includeSearchResults = true;
  assert.deepEqual(send(invalid, { ...native, action: { type: "unrecognized" } }), []);
});

test("a completed standalone search returns a single Responses item with requested source URLs", () => {
  const s = turn("sources");
  const events = send(s, item);
  const expected = { type: "web_search_call", id: "search", status: "completed",
    action: { type: "search", query: "RFC 2606", queries: ["RFC 2606"], sources: [{ type: "url", url }] } };
  assert.deepEqual(events.filter(e => e.type === "response.output_item.done").map(e => e.item), [expected]);
  assert.deepEqual(send(s, item), []);
  assert.deepEqual(s.outputItems, [expected]);
});

test("only search actions backed by this turn are exposed and source lists honor include", () => {
  assert.deepEqual(send(turn(), item), []);
  const s = turn("action");
  assert.deepEqual(send(s, item, "item/completed", "old"), []);
  s.inputItemIds = new Set([item.id]);
  assert.deepEqual(send(s, item), []);
  s.inputItemIds.clear();
  assert.deepEqual(send(s, { ...item, results: null }), []);
  assert.deepEqual(send(s, { ...item, type: "reasoning" }), []);
  send(s, { ...item, action: { type: "search", queries: ["a", "b"] } });
  assert.deepEqual(s.outputItems?.[0].action, { type: "search", queries: ["a", "b"] });
});

test("keeps the original query even when the provider supplies distinct expanded searches", () => {
  const s = turn("action");
  send(s, { ...item, action: { type: "search", query: "original wording", queries: ["first expansion", "second expansion"] } });
  assert.deepEqual(s.outputItems?.[0].action, { type: "search", query: "original wording", queries: ["first expansion", "second expansion"] });
});

test("a provider's raw search item keeps its own action and identity", () => {
  const s = turn("sources");
  const raw = { type: "web_search_call", id: item.id, status: "completed", action: { type: "search", queries: ["raw"] } };
  send(s, raw, "rawResponseItem/completed");
  assert.deepEqual(send(s, item), []);
  assert.deepEqual(s.outputItems, [raw]);
  for (const [native, response] of [["openPage","open_page"], ["findInPage","find_in_page"]]) {
    const state = turn("action");
    send(state, { ...item, action: { type: native, url, pattern: "example" } });
    assert.deepEqual(state.outputItems?.[0].action, { type: response, url, ...(native === "findInPage" ? {pattern:"example"} : {}) });
  }
});
