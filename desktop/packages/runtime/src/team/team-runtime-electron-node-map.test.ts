import { strict as assert } from "node:assert";
import { test } from "node:test";
import { TeamRuntimeElectronTarget } from "./team-runtime-electron-target";

// Exercise the actual production command guard with an owned debugger port.
// No Electron module import, browser process, renderer or network is started.
function target(reply: (method: string, params: any) => any) {
  const owner: any = Object.create(TeamRuntimeElectronTarget.prototype);
  Object.assign(owner, { input: { signal: new AbortController().signal, deadline: Date.now() + 5000,
    viewport: { width: 64, height: 48, dpr: 1 }, environment: { locale: "en-US", timezone: "UTC", colorScheme: "light" } },
    commandCount: 0, nodes: new Set(), backendNodes: new Set(), waiting: new Set(), sessionID: "owned",
    contents: { isDestroyed: () => false, debugger: { sendCommand: async (m: string, p: any, s: string) => { assert.equal(s, "owned"); return reply(m, p); } } } });
  return owner as TeamRuntimeElectronTarget;
}
const params = { computedStyles: ["color"], includeDOMRects: true, includePaintOrder: true };
const snapshot = { documents: [{ nodes: { backendNodeId: [1, 3, 11] } }] };

test("text-node mapping admits only current owned snapshot nodes", async () => {
  const calls: string[] = [];
  const owner = target((m, p) => { calls.push(m); if (m === "DOMSnapshot.captureSnapshot") return snapshot;
    if (m === "DOM.pushNodesByBackendIdsToFrontend") { assert.deepEqual(p, { backendNodeIds: [11] }); return { nodeIds: [41] }; }
    assert.equal(m, "CSS.getPlatformFontsForNode"); assert.deepEqual(p, { nodeId: 41 }); return { fonts: [] }; });
  await assert.rejects(owner.command("DOM.pushNodesByBackendIdsToFrontend", { backendNodeIds: [11] }), /read_parameters/);
  await owner.command("DOMSnapshot.captureSnapshot", params);
  await owner.command("DOM.pushNodesByBackendIdsToFrontend", { backendNodeIds: [11] });
  await owner.command("CSS.getPlatformFontsForNode", { nodeId: 41 });
  await assert.rejects(owner.command("CSS.getPlatformFontsForNode", { nodeId: 42 }), /read_parameters/);
  assert.deepEqual(calls, ["DOMSnapshot.captureSnapshot", "DOM.pushNodesByBackendIdsToFrontend", "CSS.getPlatformFontsForNode"]);
});

test("text-node mapping rejects malformed requests and replies", async t => {
  for (const value of [[], [11, 11], [999], [0], [1.5], ["11"], Array(20001).fill(11)]) await t.test("request " + JSON.stringify(value).slice(0, 50), async () => {
    let maps = 0; const owner = target(m => { if (m === "DOMSnapshot.captureSnapshot") return snapshot; maps++; return { nodeIds: [41] }; });
    await owner.command("DOMSnapshot.captureSnapshot", params);
    await assert.rejects(owner.command("DOM.pushNodesByBackendIdsToFrontend", { backendNodeIds: value }), /read_parameters/);
    assert.equal(maps, 0);
  });
  for (const value of [[], [0], [null], [1.5], ["41"], [41, 42]]) await t.test("reply " + JSON.stringify(value), async () => {
    const owner = target(m => m === "DOMSnapshot.captureSnapshot" ? snapshot : { nodeIds: value });
    await owner.command("DOMSnapshot.captureSnapshot", params);
    await assert.rejects(owner.command("DOM.pushNodesByBackendIdsToFrontend", { backendNodeIds: [11] }), /node_identity/);
  });
  const owner = target(() => ({ documents: [{ nodes: { backendNodeId: [1, 1] } }] }));
  await assert.rejects(owner.command("DOMSnapshot.captureSnapshot", params), /node_identity/);
});
