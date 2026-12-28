import assert from "node:assert/strict";
import { test } from "node:test";
import {
  isHiddenNonOfficialNavigationLabel,
  isNonOfficialNavigationProvider,
  homeNavigationBinding,
} from "../src/preload/non-official-navigation-filter";

test("911 home-only safety and explore filtering is independent of provider and historical layouts", () => {
  const binding = homeNavigationBinding("chatgpt-26.911.7940");
  assert.ok(binding);
  assert.deepEqual(binding.hiddenLabels, ["安全", "Security", "Safety", "探索", "Explore"]);
  assert.match(binding.itemSelector, /:not\(\[data-settings-panel-slug\]\)/);
  assert.match(binding.itemSelector, /:not\(\[data-codexpp\]\)/);
  for (const identity of [null, "unknown", "chatgpt-26.908.9136", "chatgpt-26.1007.9446"]) {
    assert.equal(homeNavigationBinding(identity), null);
  }
  assert.equal(isHiddenNonOfficialNavigationLabel("安全"), false);
  assert.equal(isHiddenNonOfficialNavigationLabel("探索"), false);
});

test("non-official navigation provider gate hides only the intended labels", () => {
  for (const provider of ["relay", "deepseek", "zhipu", "glm", "grok", "gemini", "qwen", "aiopentool"]) {
    assert.equal(isNonOfficialNavigationProvider(provider), true, provider);
  }
  assert.equal(isNonOfficialNavigationProvider("codex-native"), false);
  assert.equal(isNonOfficialNavigationProvider(null), false);
  assert.equal(isNonOfficialNavigationProvider(""), false);

  for (const label of ["你的 dot", "Your dot", "空间", "Spaces", "站点", "Sites", "Show Pet", "显示宠物", "钱包", "Wallet"]) {
    assert.equal(isHiddenNonOfficialNavigationLabel(label), true, label);
  }
  for (const testId of ["sidebar-spaces", "nav-sites", "show-pet-menu-item"]) {
    assert.equal(isHiddenNonOfficialNavigationLabel(testId), true, testId);
  }
  for (const label of ["设置", "帮助", "退出登录", "新聊天"]) {
    assert.equal(isHiddenNonOfficialNavigationLabel(label), false, label);
  }
});
