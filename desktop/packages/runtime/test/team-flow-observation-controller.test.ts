import test from "node:test";
import assert from "node:assert/strict";
import { TeamFlowObservationController, renderTeamFlowObservations, teamSidePanelVisibility } from "../src/preload/team-flow-observation-controller";
import { TEAM_FLOW_OBSERVATIONS_SCHEMA, type TeamFlowObservationsPage, type TeamFlowObservationsRequest } from "../src/team/team-flow-observation-contract";
import type { TeamSideHistoryPage } from "../src/team/team-side-history-contract";

const tick = () => new Promise<void>(resolve => setImmediate(resolve));
function page(threadId: string, reason = "team_original_unknown"): TeamFlowObservationsPage {
  return { schema: TEAM_FLOW_OBSERVATIONS_SCHEMA, threadId, authorization: "none", source: "existing_runtime",
    observedAtMs: 1000, truncated: false, runs: [{ runId: "a".repeat(32), items: [{ checkId: "b".repeat(64),
      state: "unknown", stepId: "c".repeat(32), requestDigest: "d".repeat(64), claimDeadlineAtMs: 9000,
      reason, resumeCondition: "reconcile_original_model_facts_without_resend" }] }] };
}
function history(threadId: string, populated = true): TeamSideHistoryPage {
  return { threadId, olderThan: null, items: populated ? [{ id: "message", sequence: 1, nativeTurnId: "original",
    userMessageId: "user", assistantMessageId: "assistant", state: "completed", input: [], reply: "original reply" }] : [] };
}
function fixture() {
  const requests: Array<{ request: TeamFlowObservationsRequest; resolve(page: TeamFlowObservationsPage | null): void; reject(error: Error): void }> = [];
  const presentations: Array<TeamFlowObservationsPage | null> = [];
  let visible: TeamFlowObservationsPage | null = null, clock = 0;
  const controller = new TeamFlowObservationController(request => new Promise((resolve, reject) => requests.push({ request, resolve, reject })),
    value => { visible = value; presentations.push(value); }, () => clock);
  return { controller, requests, presentations, get visible() { return visible; },
    poll: (now: number, visible = true) => { clock = now; return controller.poll(now, visible); } };
}

test("select reads only the exact selected thread and same-thread selection does not duplicate work", async () => {
  const f = fixture(); f.controller.select("thread-one");
  assert.equal(f.requests.length, 1); assert.deepEqual(f.requests[0].request, { threadId: "thread-one" });
  f.controller.select("thread-one"); assert.equal(f.requests.length, 1);
  f.requests[0].resolve(page("thread-one")); await tick();
  assert.equal(f.visible?.threadId, "thread-one"); assert.equal(f.visible?.authorization, "none");
  f.controller.select(""); assert.equal(f.visible, null); assert.equal(f.requests.length, 1);
  await f.poll(30000); assert.equal(f.requests.length, 1); f.controller.dispose();
});

test("navigation drops an old thread response after the current thread has rendered", async () => {
  const f = fixture(); f.controller.select("old"); f.controller.select("current");
  f.requests[1].resolve(page("current")); await tick();
  f.requests[0].resolve(page("old")); await tick();
  assert.equal(f.visible?.threadId, "current"); f.controller.dispose();
});

test("same-thread account or source reset immediately clears and fences the original response", async () => {
  const f = fixture(); f.controller.select("thread"); f.requests[0].resolve(page("thread")); await tick();
  const old = f.controller.refresh(); assert.equal(f.requests.length, 2);
  f.controller.reset(); assert.equal(f.visible, null); f.controller.select("thread");
  f.requests[1].resolve(page("thread", "team_old_account")); await old;
  assert.equal(f.visible, null, "same native thread is not the same account/source epoch");
  f.requests[2].resolve(page("thread", "team_current_account")); await tick();
  assert.equal((f.visible as TeamFlowObservationsPage | null)?.runs[0].items[0].reason, "team_current_account"); f.controller.dispose();
});

test("manual refresh and poll are single-flight while a new selection epoch may replace the old request", async () => {
  const f = fixture(); f.controller.select("thread"); await f.controller.refresh(); await f.poll(60000);
  assert.equal(f.requests.length, 1, "manual clicks and timer ticks cannot stack behind the initial read");
  f.requests[0].resolve(page("thread")); await tick();
  const refreshed = f.controller.refresh(); await f.controller.refresh(); await f.poll(120000);
  assert.equal(f.requests.length, 2, "same-epoch reads remain exclusive");
  f.controller.reset(); f.controller.select("thread"); assert.equal(f.requests.length, 3);
  f.requests[1].resolve(page("thread", "team_old_request")); await refreshed;
  assert.equal(f.visible, null);
  await f.controller.refresh(); await f.poll(180000);
  assert.equal(f.requests.length, 3, "the old finally cannot clear the newer epoch's inflight fence");
  f.requests[2].resolve(page("thread", "team_current_request")); await tick();
  assert.equal((f.visible as TeamFlowObservationsPage | null)?.runs[0].items[0].reason, "team_current_request"); f.controller.dispose();
});

test("initial null, foreign-thread and failed reads hide diagnostics without establishing polling eligibility", async t => {
  for (const kind of ["null", "foreign", "failure"] as const) await t.test(kind, async () => {
    const f = fixture(); f.controller.select("thread");
    if (kind === "failure") f.requests[0].reject(Error("private transport detail must not become a visible status"));
    else f.requests[0].resolve(kind === "null" ? null : page("foreign"));
    await tick(); assert.equal(f.visible, null);
    await f.poll(120000); assert.equal(f.requests.length, 1); f.controller.dispose();
  });
});

test("known-team transient failures hide stale facts but retain bounded same-epoch recovery eligibility", async () => {
  const f = fixture(); f.controller.select("thread"); f.requests[0].resolve(page("thread")); await tick();
  const failed = f.poll(30000); f.requests[1].reject(Error("temporary read failure")); await failed;
  assert.equal(f.visible, null);
  await f.poll(59999); await f.poll(60000, false); assert.equal(f.requests.length, 2);
  const missing = f.poll(60000); assert.equal(f.requests.length, 3); f.requests[2].resolve(null); await missing;
  assert.equal(f.visible, null);
  const recovered = f.poll(90000); assert.equal(f.requests.length, 4);
  f.requests[3].resolve(page("thread", "team_recovered_observation")); await recovered;
  assert.equal((f.visible as TeamFlowObservationsPage | null)?.runs[0].items[0].reason, "team_recovered_observation");
  f.controller.reset(); f.controller.select("thread"); f.requests[4].resolve(null); await tick();
  await f.poll(180000); assert.equal(f.requests.length, 5, "source/account reset cannot inherit the former team's polling eligibility");
  f.controller.dispose();
});

test("poll is visible-only, starts no earlier than 30 seconds and never overlaps another poll", async () => {
  const f = fixture(); f.controller.select("thread");
  await f.poll(0); assert.equal(f.requests.length, 1);
  f.requests[0].resolve(page("thread")); await tick();
  await f.poll(29999); assert.equal(f.requests.length, 1);
  await f.poll(30000, false); assert.equal(f.requests.length, 1);
  const first = f.poll(30000); assert.equal(f.requests.length, 2);
  await f.poll(90000); assert.equal(f.requests.length, 2, "a stalled observation never accumulates additional reads");
  f.requests[1].resolve(page("thread", "team_polled")); await first;
  // The cadence uses original request start, not report/response timestamps.
  const second = f.poll(90000); assert.equal(f.requests.length, 3);
  f.requests[2].resolve(page("thread")); await second;
  await f.poll(119999); assert.equal(f.requests.length, 3);
  f.controller.dispose();
});

test("an empty run list is hidden and is not a reason to poll", async () => {
  const f = fixture(); f.controller.select("thread");
  f.requests[0].resolve({ ...page("thread"), runs: [] }); await tick();
  assert.equal(teamSidePanelVisibility("thread", null, f.visible).flow, false);
  await f.poll(90000); assert.equal(f.requests.length, 1); f.controller.dispose();
});

test("dispose clears presentation and makes late replies, timer ticks and refresh inert", async () => {
  const f = fixture(); f.controller.select("thread"); f.requests[0].resolve(page("thread")); await tick();
  const pending = f.poll(30000); assert.equal(f.requests.length, 2);
  f.controller.dispose(); assert.equal(f.visible, null);
  const afterDispose = f.presentations.length;
  f.requests[1].resolve(page("thread", "team_late_after_dispose")); await pending;
  f.controller.select("other"); f.controller.reset(); await f.controller.refresh(); await f.poll(90000); f.controller.dispose();
  assert.equal(f.requests.length, 2); assert.equal(f.visible, null);
  assert.equal(f.presentations.length, afterDispose, "disposed callbacks cannot render again");
});

test("side-history and flow visibility are independent and require the exact visible thread", () => {
  assert.deepEqual(teamSidePanelVisibility("thread", history("thread", false), page("thread")), { history: false, flow: true });
  assert.deepEqual(teamSidePanelVisibility("thread", history("thread"), null), { history: true, flow: false });
  assert.deepEqual(teamSidePanelVisibility("thread", null, page("thread")), { history: false, flow: true });
  assert.deepEqual(teamSidePanelVisibility("thread", history("thread"), page("thread")), { history: true, flow: true });
  assert.deepEqual(teamSidePanelVisibility("thread", history("foreign"), page("foreign")), { history: false, flow: false });
  assert.deepEqual(teamSidePanelVisibility("", history("thread"), page("thread")), { history: false, flow: false });
  assert.deepEqual(teamSidePanelVisibility("thread", history("thread", false), { ...page("thread"), runs: [{ items: [] }] }), { history: false, flow: false });
  assert.deepEqual(teamSidePanelVisibility("thread", null, { ...page("thread"), runs: [{ lastError: "team_flow_unavailable", items: [] }] }), { history: false, flow: true });
});

// Component rendering only: this deliberately does not claim Electron or an
// installed official DOM has been exercised.
class ElementFixture {
  readonly children: ElementFixture[] = [];
  readonly style = { cssText: "" };
  private text = "";
  constructor(readonly tag: string) {}
  get textContent(): string { return this.text + this.children.map(child => child.textContent).join(""); }
  set textContent(value: string) { this.text = value; this.children.length = 0; }
  append(...children: ElementFixture[]): void { this.children.push(...children); }
  appendChild(child: ElementFixture): ElementFixture { this.children.push(child); return child; }
  replaceChildren(...children: ElementFixture[]): void { this.text = ""; this.children.splice(0, this.children.length, ...children); }
}

test("flow rendering preserves side-history siblings, uses fixed status text and exposes no recovery controls or raw errors", () => {
  const doc = { createElement: (tag: string) => new ElementFixture(tag) } as unknown as Document;
  const parent = new ElementFixture("section"), side = new ElementFixture("div"), flow = new ElementFixture("div");
  side.textContent = "original side-history reply"; parent.append(side, flow);
  const shown = page("thread", "PRIVATE_REASON_MARKER");
  shown.truncated = true;
  shown.runs[0].items.push({ ...shown.runs[0].items[0], checkId: "e".repeat(64), state: "deferred", claimDeadlineAtMs: null,
    resumeCondition: "reconcile_original_claim_before_explicit_resume" });
  shown.runs.push({ items: [], lastError: "PRIVATE_UPSTREAM_ERROR_MARKER" });
  renderTeamFlowObservations(doc, flow as unknown as HTMLElement, shown);
  assert.equal(side.textContent, "original side-history reply"); assert.equal(parent.children.length, 2);
  assert.ok(flow.textContent.includes("团队核查结果未知")); assert.ok(flow.textContent.includes("团队核查待对账"));
  assert.ok(flow.textContent.includes("原核查期限")); assert.ok(flow.textContent.includes("仅显示部分核查记录"));
  assert.ok(!flow.textContent.includes("PRIVATE_"));
  assert.ok(!flow.textContent.includes(shown.runs[0].items[0].resumeCondition));
  const tags = (element: ElementFixture): string[] => [element.tag, ...element.children.flatMap(tags)];
  assert.ok(!tags(flow).some(tag => ["button", "input", "a", "form"].includes(tag)), "diagnostics grant no recovery action");
  renderTeamFlowObservations(doc, flow as unknown as HTMLElement, null);
  assert.equal(flow.textContent, ""); assert.equal(side.textContent, "original side-history reply");
});

test("flow discovery context availability", async t => {
  await t.test("initial null is discovered by an exact-thread notice; a fresh empty snapshot removes polling eligibility", async () => {
    const f = fixture(); f.controller.select("thread"); f.requests[0].resolve(null); await tick();
    await f.poll(30000); assert.equal(f.requests.length, 1);
    f.controller.available("foreign"); assert.equal(f.requests.length, 1);
    f.controller.available("thread"); assert.equal(f.requests.length, 2);
    f.requests[1].resolve(page("thread")); await tick();
    const empty = f.poll(60000); assert.equal(f.requests.length, 3);
    f.requests[2].resolve({ ...page("thread"), runs: [] }); await empty;
    await f.poll(90000); assert.equal(f.requests.length, 3, "fresh absence differs from a transient failed read");
    f.controller.available("thread"); assert.equal(f.requests.length, 4);
    f.requests[3].resolve(page("thread")); await tick();
    assert.equal(f.visible?.runs.length, 1); f.controller.dispose();
  });

  await t.test("a burst of notices during the initial null read is coalesced into exactly one follow-up", async () => {
    const f = fixture(); f.controller.select("thread");
    for (let n = 0; n < 5; n++) f.controller.available("thread");
    assert.equal(f.requests.length, 1, "discovery cannot overlap an inflight read");
    f.requests[0].resolve(null); await tick(); assert.equal(f.requests.length, 2);
    assert.deepEqual(f.requests[1].request, { threadId: "thread" });
    f.requests[1].resolve(page("thread")); await tick();
    assert.equal(f.requests.length, 2); assert.equal(f.visible?.threadId, "thread"); f.controller.dispose();
  });

  await t.test("queued discovery belongs to its source epoch and cannot survive reset or disposal", async () => {
    const f = fixture(); f.controller.select("thread"); f.controller.available("thread");
    f.controller.reset(); f.controller.select("thread");
    f.requests[0].resolve(page("thread", "team_old_source")); await tick();
    assert.equal(f.requests.length, 2); assert.equal(f.visible, null);
    f.controller.available("foreign"); f.controller.available("thread"); f.controller.dispose();
    f.requests[1].resolve(null); await tick();
    f.controller.available("thread"); await f.poll(90000);
    assert.equal(f.requests.length, 2); assert.equal(f.visible, null);
  });

});
