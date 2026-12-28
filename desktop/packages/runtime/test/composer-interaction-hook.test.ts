import assert from "node:assert/strict";
import test from "node:test";
import { ComposerVisitGate, installComposerInteractionHook, readComposerPresentationKey } from "../src/preload/composer-interaction-hook";

test("version-bound session attributes replace the legacy DOM mapping",()=>{
  const id="local:11111111-2222-4333-8444-555555555555";
  const doc={querySelectorAll(selector:string){assert.equal(selector,'[data-new-selected="true"][data-new-thread]');return [{getAttribute(attribute:string){assert.equal(attribute,"data-new-thread");return id;}}];}} as unknown as Document;
  assert.equal(readComposerPresentationKey(doc,{editorSelector:".NewEditor[contenteditable='true']",selectedAttribute:"data-new-selected",threadIdAttribute:"data-new-thread",selectedValue:"true",threadIdPrefix:"local:"}),id);
});

test("one presentation per visit survives arbitrary elapsed time and repeated clicks", () => {
  const gate = new ComposerVisitGate();
  assert.equal(gate.accept("new", 0), 1);
  for (let i = 1; i <= 10_000; i++) assert.equal(gate.accept("new", i * 1000), null);
});
test("different conversations have independent debounce and returning is a new visit", () => {
  const gate = new ComposerVisitGate();
  assert.equal(gate.accept("thread-a", 0), 1);
  assert.equal(gate.accept("thread-b", 1), 2);
  assert.equal(gate.accept("thread-a", 2), null);
  assert.equal(gate.accept("thread-a", 5000), 3);
  assert.equal(gate.accept("thread-a", 60000), null);
});
test("leaving to a non-composer page arms a new visit without presenting anything", () => {
  const gate = new ComposerVisitGate();
  gate.accept("new", 0);
  gate.observe("settings");
  assert.equal(gate.accept("new", 5000), 3);
});
test("no page identity does not become a fabricated conversation", () => {
  assert.equal(new ComposerVisitGate().accept("", 10000), null);
});

test("in-memory routing uses exact selected thread IDs instead of the unchanged URL", () => {
  let rows: { getAttribute: () => string }[] = [];
  const doc = { location: { href: "app://-/index.html" }, querySelectorAll: () => rows } as unknown as Document;
  assert.equal(readComposerPresentationKey(doc), "draft:app://-/index.html");
  const id = "local:01a06ca7-5678-7493-a4b7-11530a4d7075";
  rows = [{ getAttribute: () => id }];
  assert.equal(readComposerPresentationKey(doc), id);
  rows.push({ getAttribute: () => id });
  assert.equal(readComposerPresentationKey(doc), id);
  rows.push({ getAttribute: () => "local:01a06ca7-5678-7493-a4b7-11530a4d7076" });
  assert.equal(readComposerPresentationKey(doc), "");
  rows = [{ getAttribute: () => "a title is not an ID" }];
  assert.equal(readComposerPresentationKey(doc), "");
});

test("duplicate selected copies resolve one thread without hiding an invalid or conflicting copy", () => {
  const a = "local:01a15460-94b2-7870-85f8-f4351f7cc7c8";
  const b = "local:01a15460-94b2-7870-85f8-f4351f7cc7c9";
  let ids = [a, a, a];
  const doc = { querySelectorAll: () => ids.map(id => ({getAttribute: () => id})) } as unknown as Document;
  assert.equal(readComposerPresentationKey(doc), a);
  ids = [a, b, a];
  assert.equal(readComposerPresentationKey(doc), "");
  ids = [a, "", a];
  assert.equal(readComposerPresentationKey(doc), "");
  ids = [a, "cloud:" + a.slice(6)];
  assert.equal(readComposerPresentationKey(doc), "");
  ids = [a, a];
  assert.equal(readComposerPresentationKey(doc), a);
});

test("a retained client-new-thread row key resolves the actual conversation after first send", () => {
  const id = "01a1a434-c9bc-72d2-9172-674072025f8b";
  const binding = {editorSelector:".ProseMirror", selectedAttribute:"data-active", selectedValue:"true" as const,
    threadIdAttribute:"data-key", threadIdPrefix:"local:" as const, resolvedThreadIdAttribute:"data-resolved"};
  let resolved: string | null = id;
  const row = {getAttribute:(attribute:string)=>attribute === "data-resolved" ? resolved : "local:client-new-thread:temporary"};
  const doc = {querySelectorAll:()=>[row]} as unknown as Document;
  assert.equal(readComposerPresentationKey(doc,binding),`local:${id}`);
  resolved = "client-new-thread:temporary";
  assert.equal(readComposerPresentationKey(doc,binding),"");
  resolved = null;
  assert.equal(readComposerPresentationKey(doc,binding),"", "never guess an alias from cached requests");
});

test("resolved identities deduplicate aliases but reject two real conversations", () => {
  const a="01a1a434-c9bc-72d2-9172-674072025f8b", b="01a1a434-c9bc-72d2-9172-674072025f8c";
  const binding={editorSelector:".ProseMirror", selectedAttribute:"data-active", selectedValue:"true" as const,
    threadIdAttribute:"data-key", threadIdPrefix:"local:" as const, resolvedThreadIdAttribute:"data-resolved"};
  let ids=[a,a];
  const doc={querySelectorAll:()=>ids.map((id,i)=>({getAttribute:(name:string)=>name==="data-resolved"?id:`local:client-new-thread:${i}`}))} as unknown as Document;
  assert.equal(readComposerPresentationKey(doc,binding),`local:${a}`);
  ids=[a,b];assert.equal(readComposerPresentationKey(doc,binding),"");
});

test("event bridge rejects auto-focus, synthetic input, IME, held keys, and non-composer controls", () => {
  const listeners = new Map<string, (event: Event) => void>();
  let page = "new";
  let now = 0;
  class Target {
    constructor(readonly editor: boolean) {}
    closest(selector: string) { return selector.includes("ProseMirror") && this.editor ? this : null; }
  }
  const doc = {
    defaultView: { Element: Target, performance: { now: () => now } },
    addEventListener: (type: string, callback: (event: Event) => void) => listeners.set(type, callback),
    removeEventListener: (type: string) => listeners.delete(type),
  } as unknown as Document;
  const accepted: unknown[] = [];
  const dispose = installComposerInteractionHook(doc, event => accepted.push(event), () => page);
  assert.equal(installComposerInteractionHook(doc, () => assert.fail("duplicate listener"), () => page), dispose);
  assert.equal(listeners.has("focusin"), false);
  const send = (type: string, extra = {}) => listeners.get(type)?.({type, target: new Target(true), isTrusted: true, button: 0, isPrimary: true, key: "Enter", ...extra} as unknown as Event);
  send("pointerdown", {isTrusted:false});
  send("pointerdown", {button:2});
  send("pointerdown", {target:new Target(false)});
  send("keydown", {isComposing:true});
  send("keydown", {repeat:true});
  send("keydown", {shiftKey:true});
  assert.equal(accepted.length, 0);
  send("pointerdown");
  for (let i=0;i<100;i++) { now += 1000; send("pointerdown"); send("keydown"); }
  assert.equal(accepted.length, 1);
  page = "thread-b"; send("keydown");
  assert.equal(accepted.length, 2);
  dispose(); assert.equal(listeners.size, 0);
});
