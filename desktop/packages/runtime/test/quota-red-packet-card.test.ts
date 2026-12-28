import assert from "node:assert/strict";
import test from "node:test";
import {
  activatedPacketFromUnknown,
  claimQuotaPacketCardOwnership,
  findQuotaPacketAnchor,
  observeForQuotaPacketAnchor,
  quotaPacketAnchorSelectors,
  quotaPacketClaimPreflightPresentation,
  quotaPacketClaimPresentation,
  quotaPacketCardPresentation,
  quotaPacketCompletionMarkerMatches,
  quotaPacketCountdownPresentation,
  quotaPacketPendingClaimFromUnknown,
  quotaPacketPendingPresentation,
  quotaPacketPresentationHistoryFromUnknown,
  quotaPacketPresentationStorageKey,
  quotaPacketPresentationUpdate,
  quotaPacketStartupRecoveryMode,
  quotaRewardBalanceAnimationFrames,
  quotaRewardDeltaAnimationFrames,
} from "../src/preload/quota-red-packet-card";

test("activated quota packets require an exact local thread and turn anchor", () => {
  const base = {
    id: "packet-1",
    statusVersion: 3,
    amountMinor: 500,
    currency: "CNY",
    claimExpiresAt: "2030-01-01T00:00:00.000Z",
    deliveryMode: "activation-required",
    packetType: "activation-required",
    presentationScopeKey: "a".repeat(64),
  };
  assert.equal(activatedPacketFromUnknown(base), null);
  assert.equal(activatedPacketFromUnknown({
    ...base,
    localAnchor: { threadId: "thread-1" },
  }), null);
  assert.equal(activatedPacketFromUnknown({
    ...base,
    localAnchor: { threadId: "thread-1", turnId: "turn-2\n" },
  }), null);

  assert.deepEqual(activatedPacketFromUnknown({
    ...base,
    localAnchor: {
      threadId: " thread-1 ",
      turnId: " turn-2 ",
      hostId: " host-3 ",
    },
  }), {
    ...base,
    localAnchor: {
      threadId: "thread-1",
      turnId: "turn-2",
      hostId: "host-3",
    },
  });
});

test("credited-on-delivery packets require a credited timestamp and scoped presentation", () => {
  const base = {
    id: "packet-credited-1",
    statusVersion: 4,
    amountMinor: 300,
    currency: "CNY",
    claimExpiresAt: "2030-01-01T00:00:00.000Z",
    deliveryMode: "credited-on-delivery",
    packetType: "random-credit",
    presentationScopeKey: "b".repeat(64),
    localAnchor: { threadId: "thread-1", turnId: "turn-1" },
  };
  assert.equal(activatedPacketFromUnknown(base), null);
  assert.deepEqual(activatedPacketFromUnknown({
    ...base,
    creditedAt: "2029-12-31T23:00:00.000Z",
  }), {
    ...base,
    creditedAt: "2029-12-31T23:00:00.000Z",
  });
  assert.equal(activatedPacketFromUnknown({
    ...base,
    creditedAt: "2029-12-31T23:00:00.000Z",
    presentationScopeKey: "",
  }), null);
});

test("quota packet presentation allows at most two in 30 minutes and three in 12 hours", () => {
  const first = quotaPacketPresentationUpdate(null, 1_000, 0);
  assert.equal(first.show, true);
  assert.deepEqual(first.history.shownAt, [1_000]);
  assert.equal(first.history.nextEligibleAt, null);
  const second = quotaPacketPresentationUpdate(first.history, 2_000, 1);
  assert.equal(second.show, true);
  assert.deepEqual(second.history.shownAt, [1_000, 2_000]);
  assert.equal(second.history.nextEligibleAt, 1_801_000);
  assert.equal(quotaPacketPresentationUpdate(second.history, 1_800_999, 0).show, false);
  const third = quotaPacketPresentationUpdate(second.history, 1_801_000, 0);
  assert.equal(third.show, true);
  assert.deepEqual(third.history.shownAt, [1_000, 2_000, 1_801_000]);
  assert.equal(third.history.nextEligibleAt, 43_201_000);
  assert.equal(quotaPacketPresentationUpdate(third.history, 43_200_999, 0).show, false);
  const fourth = quotaPacketPresentationUpdate(third.history, 43_201_000, 0);
  assert.equal(fourth.show, true);
  assert.deepEqual(fourth.history.shownAt, [2_000, 1_801_000, 43_201_000]);
  assert.notEqual(quotaPacketPresentationHistoryFromUnknown(third.history), null);
  assert.equal(quotaPacketPresentationHistoryFromUnknown({
    ...third.history,
    shownAt: [1_000, 2_000, 3_000, 4_000],
  }), null);
  const legacyCompleted = { ...first.history, completedAt: 10_000 };
  assert.equal(quotaPacketPresentationUpdate(legacyCompleted, 1_900_000, 0).show, true);
  assert.equal(
    quotaPacketPresentationUpdate(legacyCompleted, 10_000 + 12 * 60 * 60_000, 0).show,
    true,
  );
});

test("quota packet presentation throttling is isolated by conversation", () => {
  const scope = "a".repeat(64);
  const firstThread = {
    presentationScopeKey: scope,
    localAnchor: { threadId: "thread-1", turnId: "turn-1" },
  };
  const secondThread = {
    presentationScopeKey: scope,
    localAnchor: { threadId: "thread-2", turnId: "turn-2" },
  };
  assert.notEqual(
    quotaPacketPresentationStorageKey(firstThread),
    quotaPacketPresentationStorageKey(secondThread),
  );
  const shownInFirst = quotaPacketPresentationUpdate(null, 1_000, 0);
  const secondInFirst = quotaPacketPresentationUpdate(shownInFirst.history, 2_000, 0);
  const blockedInFirst = quotaPacketPresentationUpdate(secondInFirst.history, 3_000, 0);
  assert.equal(secondInFirst.show, true);
  assert.equal(blockedInFirst.show, false);
  const shownInSecond = quotaPacketPresentationUpdate(null, 2_000, 0);
  assert.equal(shownInSecond.show, true);
  assert.deepEqual(shownInSecond.history.shownAt, [2_000]);
});

test("quota packet completion markers are isolated by packet id and scope", () => {
  const scope = "a".repeat(64);
  const marker = {
    schemaVersion: 1,
    packetId: "packet-1",
    presentationScopeKey: scope,
    completedAt: 10_000,
  };
  assert.equal(quotaPacketCompletionMarkerMatches(
    marker,
    { id: "packet-1", presentationScopeKey: scope },
    10_001,
  ), true);
  assert.equal(quotaPacketCompletionMarkerMatches(
    marker,
    { id: "packet-2", presentationScopeKey: scope },
    10_001,
  ), false);
  assert.equal(quotaPacketCompletionMarkerMatches(
    marker,
    { id: "packet-1", presentationScopeKey: "b".repeat(64) },
    10_001,
  ), false);
});

test("credited-on-delivery animation reveals only the granted delta", () => {
  assert.deepEqual(quotaRewardDeltaAnimationFrames(500), [0, 1, 2, 3, 4, 5]);
  assert.deepEqual(quotaRewardDeltaAnimationFrames(50), [0, 0.5]);
});

test("credited-on-delivery card keeps the approved amount and claim presentation", () => {
  assert.deepEqual(quotaPacketCardPresentation({
    amountMinor: 500,
    deliveryMode: "credited-on-delivery",
  }), {
    amountLabel: "5元额度",
    actionLabel: "抢",
    actionAriaLabel: "立即领取额度红包",
  });
  assert.deepEqual(quotaPacketCardPresentation({
    amountMinor: 500,
    deliveryMode: "activation-required",
  }), {
    amountLabel: "5元额度",
    actionLabel: "抢",
    actionAriaLabel: "立即领取额度红包",
  });
});

test("anchor selectors are exact, allow-listed, and escape selector injection", () => {
  assert.deepEqual(
    quotaPacketAnchorSelectors({
      threadId: "thread-1",
      turnId: "turn-2",
    }),
    [
      '[data-thread-id="thread-1"][data-turn-id="turn-2"]',
      '[data-thread-id="thread-1"] [data-turn-id="turn-2"]',
      '[data-thread-id="thread-1"][data-message-id="turn-2"]',
      '[data-thread-id="thread-1"] [data-message-id="turn-2"]',
      '[data-conversation-id="thread-1"][data-turn-id="turn-2"]',
      '[data-conversation-id="thread-1"] [data-turn-id="turn-2"]',
      '[data-conversation-id="thread-1"][data-message-id="turn-2"]',
      '[data-conversation-id="thread-1"] [data-message-id="turn-2"]',
    ],
  );

  const injected = quotaPacketAnchorSelectors({
    threadId: 'thread"] main, [data-thread-id="other',
    turnId: 'turn"] body',
  });
  assert.equal(injected.length, 8);
  for (const selector of injected) {
    assert.doesNotMatch(selector, /\*=|aria-label|data-testid|role=/);
    assert.doesNotMatch(selector, /\]\s+main,|\]\s+body/);
    assert.match(
      selector,
      /^\[data-(?:thread|conversation)-id="/,
    );
    assert.match(selector, /\[data-(?:turn|message)-id="/);
  }
});

test("missing exact anchors wait for DOM mutation without a latest-message fallback", () => {
  const candidates: HTMLElement[] = [];
  const root = {
    querySelectorAll: () => candidates,
  } as unknown as ParentNode & Node;
  const wrongThread = quotaPacketCandidate("thread-other", "turn-2");
  candidates.push(wrongThread);
  assert.equal(
    findQuotaPacketAnchor(root, {
      threadId: "thread-1",
      turnId: "turn-2",
    }),
    null,
  );
  candidates.length = 0;

  let mutationCallback: MutationCallback | null = null;
  let observedTarget: Node | null = null;
  let observedOptions: MutationObserverInit | null = null;
  let disconnectCount = 0;
  const found: HTMLElement[] = [];
  const observation = observeForQuotaPacketAnchor(
    root,
    { threadId: "thread-1", turnId: "turn-2" },
    (anchor) => found.push(anchor),
    (callback) => {
      mutationCallback = callback;
      return {
        observe(target, options) {
          observedTarget = target;
          observedOptions = options;
        },
        disconnect() {
          disconnectCount += 1;
        },
      };
    },
  );
  assert.equal(observedTarget, root);
  assert.deepEqual(observedOptions, { childList: true, subtree: true });
  assert.deepEqual(found, []);

  const exact = quotaPacketCandidate("thread-1", "turn-2");
  candidates.push(exact);
  assert.ok(mutationCallback);
  (mutationCallback as MutationCallback)(
    [],
    {} as MutationObserver,
  );
  assert.deepEqual(found, [exact]);
  assert.equal(disconnectCount, 1);

  (mutationCallback as MutationCallback)(
    [],
    {} as MutationObserver,
  );
  assert.deepEqual(found, [exact]);
  observation.disconnect();
  assert.equal(disconnectCount, 2);
});

test("recovery claims the single card owner while live delivery is already owned", async () => {
  const calls: Array<{ channel: string; args: unknown[] }> = [];
  const invoke = async (
    channel: string,
    ...args: unknown[]
  ): Promise<unknown> => {
    calls.push({ channel, args });
    return { owner: true };
  };
  assert.equal(
    await claimQuotaPacketCardOwnership("packet-1", false, invoke),
    true,
  );
  assert.deepEqual(calls, [{
    channel: "codexpp:claim-quota-red-packet-card-owner",
    args: ["packet-1", false],
  }]);

  calls.length = 0;
  assert.equal(
    await claimQuotaPacketCardOwnership("packet-1", false, invoke, true),
    true,
  );
  assert.deepEqual(calls, [{
    channel: "codexpp:claim-quota-red-packet-card-owner",
    args: ["packet-1", true],
  }]);

  calls.length = 0;
  assert.equal(
    await claimQuotaPacketCardOwnership("packet-1", true, invoke),
    true,
  );
  assert.deepEqual(calls, []);

  assert.equal(
    await claimQuotaPacketCardOwnership(
      "packet-1",
      false,
      async () => ({ owner: false }),
    ),
    false,
  );
  assert.equal(
    await claimQuotaPacketCardOwnership(
      "packet-1",
      false,
      async () => ({ ok: true }),
    ),
    false,
  );
});

test("recovered pending claims stay disabled and show processing state", () => {
  assert.deepEqual(
    quotaPacketPendingClaimFromUnknown({
      stage: "prepared",
      status: null,
      nextPollAt: null,
    }),
    { stage: "prepared", status: null, nextPollAt: null },
  );
  assert.deepEqual(
    quotaPacketPendingPresentation({
      stage: "prepared",
      status: null,
      nextPollAt: null,
    }),
    {
      state: "switching",
      label: "正在接入 AiOpenTool 中转",
      statusLabel: "正在接入 AiOpenTool 中转",
      buttonLabel: "等",
    },
  );
  assert.deepEqual(
    quotaPacketPendingPresentation({
      stage: "accepted",
      status: "CREDIT_FAILED",
      nextPollAt: "2030-01-01T00:00:00.000Z",
    }),
    {
      state: "not-received",
      label: "没抢到",
      statusLabel: "没抢到",
      buttonLabel: "没",
    },
  );
  assert.equal(
    quotaPacketPendingClaimFromUnknown({ stage: "unknown" }),
    null,
  );
});

test("local countdown expiry is only a non-terminal presentation", () => {
  assert.deepEqual(
    quotaPacketCountdownPresentation(
      "1970-01-01T00:01:01.000Z",
      0,
    ),
    {
      locallyExpired: false,
      label: "限时 01:01",
      clearAuthoritativeState: false,
    },
  );
  assert.deepEqual(
    quotaPacketCountdownPresentation(
      "1970-01-01T13:23:47.000Z",
      0,
    ),
    {
      locallyExpired: false,
      label: "限时 13小时 23分",
      clearAuthoritativeState: false,
    },
  );
  assert.deepEqual(
    quotaPacketCountdownPresentation(
      "1970-01-02T01:00:00.000Z",
      0,
    ),
    {
      locallyExpired: false,
      label: "限时 1天 1小时",
      clearAuthoritativeState: false,
    },
  );
  assert.deepEqual(
    quotaPacketCountdownPresentation(
      "1970-01-01T00:01:01.000Z",
      61_000,
    ),
    {
      locallyExpired: true,
      label: "限时已结束，等待确认",
      clearAuthoritativeState: false,
    },
  );
});

test("claim preflight requires an authoritative active packet", () => {
  assert.deepEqual(
    quotaPacketClaimPreflightPresentation({
      authoritative: true,
      claimable: true,
      terminal: false,
      status: "ACTIVATED",
    }),
    {
      claimable: true,
      terminal: false,
      state: "claimable",
      label: "红包有效，可以领取",
    },
  );
  assert.deepEqual(
    quotaPacketClaimPreflightPresentation({
      authoritative: true,
      terminal: true,
      status: "EXPIRED_UNCLAIMED",
    }),
    {
      claimable: false,
      terminal: true,
      state: "expired",
      label: "红包已过期或已结束",
    },
  );
  assert.equal(
    quotaPacketClaimPreflightPresentation({ status: "CREDIT_RETRY" }).state,
    "processing",
  );
  assert.equal(quotaPacketClaimPreflightPresentation(null).state, "unavailable");
});

test("credited balance animation counts each welfare coin for a five coin packet", () => {
  assert.deepEqual(
    quotaRewardBalanceAnimationFrames(100, 500, 105),
    [101, 102, 103, 104, 105],
  );
  assert.deepEqual(
    quotaRewardBalanceAnimationFrames(72.5, 50, 73),
    [73],
  );
  assert.deepEqual(
    quotaRewardBalanceAnimationFrames(139, 1_000, 86),
    [140, 141, 142, 143, 144, 145, 146, 147, 148, 149],
  );
  assert.deepEqual(
    quotaRewardBalanceAnimationFrames(139, 1_000, 200),
    [140, 141, 142, 143, 144, 145, 146, 147, 148, 149],
  );
});

test("startup never mounts an unclaimed packet before a user turn", () => {
  const packet = { deliveryMode: "activation-required" } as const;
  assert.equal(
    quotaPacketStartupRecoveryMode(packet, null, false),
    "deferred-until-accepted-turn",
  );
  assert.equal(
    quotaPacketStartupRecoveryMode(
      packet,
      { stage: "prepared", status: null, nextPollAt: null },
      false,
    ),
    "resume-pending-claim",
  );
  assert.equal(
    quotaPacketStartupRecoveryMode(
      { deliveryMode: "credited-on-delivery" },
      null,
      true,
    ),
    "resume-credited-reveal",
  );
  assert.equal(
    quotaPacketStartupRecoveryMode(
      { deliveryMode: "credited-on-delivery" },
      null,
      false,
    ),
    "deferred-until-accepted-turn",
  );
});

test("an accepted claim remains visible as backend processing", () => {
  assert.deepEqual(
    quotaPacketClaimPresentation({
      ok: true,
      requiresAiOpenToolSelection: true,
    }),
    {
      state: "selection-required",
      label: "请选择 AiOpenTool，重启后自动继续领取",
      removeCard: false,
    },
  );
  assert.deepEqual(
    quotaPacketClaimPresentation({ ok: true, accepted: true }),
    {
      state: "backend-processing",
      label: "后台处理中…",
      removeCard: false,
    },
  );
  assert.deepEqual(
    quotaPacketClaimPresentation({
      ok: true,
      accepted: true,
      switchingToAiOpenTool: true,
    }),
    {
      state: "switching",
      label: "正在切换，重启后自动继续",
      removeCard: false,
    },
  );
  assert.deepEqual(
    quotaPacketClaimPresentation({ ok: true, accepted: false }),
    {
      state: "confirmed",
      label: "领取结果已确认",
      removeCard: true,
    },
  );
});

function quotaPacketCandidate(
  threadId: string | null,
  turnId: string | null,
): HTMLElement {
  const threadContext = threadId === null
    ? null
    : {
        getAttribute(name: string) {
          return name === "data-thread-id" ? threadId : null;
        },
      };
  return {
    parentElement: {},
    getAttribute(name: string) {
      return name === "data-turn-id" ? turnId : null;
    },
    closest() {
      return threadContext;
    },
  } as unknown as HTMLElement;
}
