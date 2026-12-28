import assert from "node:assert/strict";
import test from "node:test";
import { OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS } from "../src/official-client-runtime-fingerprints";
import { enhancedSettingsBinding, currentSettingsMount, currentSettingsContentHost, currentProfileActionLabel, isCurrentProfileMenu } from "../src/preload/enhanced-settings-layout";

const id = "chatgpt-26.1007.9446";
const oldUi = "chatgpt-26.911.7940";
test("901, 911 and 1007 use independent UI bindings; older identities retain legacy behavior", () => {
  assert.equal(enhancedSettingsBinding(id)?.position, "before-personal");
  assert.equal(enhancedSettingsBinding(oldUi)?.position, "before-personal");
  assert.notEqual(enhancedSettingsBinding(oldUi)?.bindingId, enhancedSettingsBinding(id)?.bindingId);
  const legacy901 = [
    "chatgpt-26.901.1978",
    "chatgpt-26.901.5280",
    "chatgpt-26.901.6511",
  ] as const;
  for (const fingerprintId of legacy901) {
    const legacy = enhancedSettingsBinding(fingerprintId);
    assert.equal(legacy?.legacyLayout, "back-to-app-groups", fingerprintId);
    assert.equal(legacy?.modelAccessRoute?.ready, "bound-settings-mount", fingerprintId);
    assert.notEqual(legacy?.bindingId, enhancedSettingsBinding(oldUi)?.bindingId, fingerprintId);
  }
  for (const rule of OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS.filter(rule => rule.id !== id && rule.id !== oldUi && !legacy901.includes(rule.id as typeof legacy901[number]))) {
    assert.equal(enhancedSettingsBinding(rule.id), null, rule.id);
  }
  assert.equal(enhancedSettingsBinding(null), null);
  assert.equal(enhancedSettingsBinding("unknown"), null);
});

test("1007 uses the native section scroll container, not the full-width app shell", () => {
  const container = {};
  const section = { parentElement: container };
  const general = { closest: () => section };
  const navigation = { querySelector: () => general, contains: (node: unknown) => node === container };
  const doc = { querySelector: () => navigation } as unknown as Document;
  const mount = currentSettingsMount(id, doc);
  assert.equal(mount?.container, container);
  assert.equal(mount?.section, section);
  assert.equal(currentSettingsMount(oldUi, doc)?.container, container);
  assert.equal(currentSettingsMount("chatgpt-26.908.9136", doc), null);
  assert.equal(currentSettingsMount(id, { querySelector: () => null } as unknown as Document), null);
});

function item(label: string, trailing = "") {
  return { textContent: label + trailing, querySelector: () => ({ textContent: label }) } as unknown as HTMLElement;
}

test("1007 content stays independent of shell depth and cannot mount over the sidebar", () => {
  const container = {};
  const section = { parentElement: container };
  const navigation = { querySelector: () => ({ closest: () => section }), contains: (node: unknown) => node === container };
  let content = { contains: () => false };
  const doc = { querySelector: (selector: string) => selector === 'nav.sidebar-navigation' ? navigation : content } as unknown as Document;
  assert.equal(currentSettingsContentHost(id, doc), content);
  assert.equal(currentSettingsContentHost(oldUi, doc), content);
  assert.equal(currentSettingsContentHost('chatgpt-26.908.9136', doc), null);
  content = { contains: () => true };
  assert.equal(currentSettingsContentHost(id, doc), null);
});
function menu(labels: HTMLElement[], semantic = true) {
  return { matches: () => semantic, querySelectorAll: () => labels, getAttribute: () => null } as unknown as HTMLElement;
}
test("911 non-official sparse profile menu is tied to its native trigger when Help is absent", () => {
  const nativeItem = (label: string, shortcut = "") => ({
    textContent: label + shortcut,
    querySelector: (selector: string) => selector === "div.flex.w-full.min-w-0 > span.flex-1" ? { textContent: label } : null,
  }) as unknown as HTMLElement;
  const sparse = menu([nativeItem("OpenAI"), nativeItem("显示宠物", "Alt+Win+P"), nativeItem("设置", "Ctrl+,")]);
  let validTrigger = true;
  Object.assign(sparse, {
    getAttribute: (name: string) => name === "aria-labelledby" ? "native-profile-trigger" : null,
    ownerDocument: { getElementById: (value: string) => value === "native-profile-trigger" ? {
      matches: (selector: string) => validTrigger && selector === enhancedSettingsBinding(oldUi)?.profileTriggerSelector,
    } : null },
  });
  assert.equal(isCurrentProfileMenu(sparse, oldUi), true);
  assert.equal(isCurrentProfileMenu(sparse, id), false);
  validTrigger = false;
  assert.equal(isCurrentProfileMenu(sparse, oldUi), false);
  assert.equal(currentProfileActionLabel(nativeItem("显示宠物", "Alt+Win+P"), oldUi), "显示宠物");
  assert.equal(currentProfileActionLabel(nativeItem("显示宠物", "Alt+Win+P"), id), "显示宠物Alt+Win+P");
});
test("1007 sparse account portal works without logout and ignores shortcut text", () => {
  const pet = item("Show Pet", "Alt+Win+P");
  const sparse = menu([item("OpenAI"), pet, item("设置", "Ctrl+,"), item("帮助")]);
  assert.equal(currentProfileActionLabel(pet, id), "Show Pet");
  assert.equal(isCurrentProfileMenu(sparse, id), true);
  assert.equal(isCurrentProfileMenu(sparse, oldUi), true);
  assert.equal(isCurrentProfileMenu(sparse, "chatgpt-26.908.9136"), false);
  assert.equal(isCurrentProfileMenu(menu([item("设置"), item("帮助")], false), id), false);
  assert.equal(isCurrentProfileMenu(menu([item("常规"), item("外观"), item("设置")]), id), false);
  assert.equal(isCurrentProfileMenu(menu([item("Help"), item("New features")]), id), false);
});
