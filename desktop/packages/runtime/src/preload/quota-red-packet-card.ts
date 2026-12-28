import { ipcRenderer } from "electron";
import { insertFunctionalRecommendationCardAtMessageEnd } from "./xiaobai-chat-guide";

const CARD_ATTR = "data-codexpp-quota-red-packet-card";
const TERMINAL_NOTICE_ATTR = "data-codexpp-quota-red-packet-terminal-notice";
const STYLE_ID = "codexpp-quota-red-packet-style";
const ACTIVATED_CHANNEL = "codexpp:quota-red-packet-activated";
const TERMINAL_CHANNEL = "codexpp:quota-red-packet-terminal";
const PENDING_STATUS_CHANNEL = "codexpp:quota-red-packet-pending-status";
const QUOTA_UPDATED_CHANNEL = "codexpp:aiopentool-benefit-relay-quota-updated";
const RECOVERY_CONTEXT_CHANNEL =
  "codexpp:quota-red-packet-recovery-context-changed";
const GUIDE_BENEFIT_RELAY_EVENT = "codexpp:guide-aiopentool-benefit-relay-selection";
const CLAIM_BASELINE_STORAGE_KEY = "codexpp.quota-red-packet-claim-baseline-v1";
// Presentation throttling is scoped to the account and the exact conversation.
// A time window in one thread must not suppress the recommendation in another
// thread, so the storage namespace is versioned when the thread dimension is
// introduced.
const PRESENTATION_STORAGE_PREFIX = "codexpp.quota-red-packet-presentation-v2";
const PRESENTATION_COMPLETED_STORAGE_PREFIX =
  "codexpp.quota-red-packet-completed-v1";
const PENDING_REVEAL_STORAGE_KEY = "codexpp.quota-red-packet-pending-reveal-v1";
const OPEN_ANIMATION_ATTR = "data-codexpp-quota-red-packet-open-animation";
const EVIDENCE_PREVIEW_ATTR =
  "data-codexpp-quota-red-packet-evidence-preview";
const EVIDENCE_READY_ATTR =
  "data-codexpp-quota-red-packet-evidence-ready";
const PRESENTATION_SHORT_WINDOW_MS = 30 * 60_000;
const PRESENTATION_SHORT_WINDOW_MAX = 2;
const PRESENTATION_LONG_WINDOW_MS = 12 * 60 * 60_000;
const PRESENTATION_LONG_WINDOW_MAX = 3;
const CARD_VISIBLE_LIFETIME_MS = 5 * 60_000;

export interface QuotaPacketLocalAnchor {
  threadId: string;
  turnId: string;
  hostId?: string;
}

export interface ActivatedPacket {
  id: string;
  statusVersion: number;
  amountMinor: number;
  currency: string;
  claimExpiresAt: string;
  localAnchor: QuotaPacketLocalAnchor;
  deliveryMode: "activation-required" | "credited-on-delivery";
  packetType: string;
  presentationScopeKey: string;
  creditedAt?: string;
}

export interface QuotaPacketPendingClaim {
  stage: "prepared" | "accepted";
  status: string | null;
  nextPollAt: string | null;
}

export interface QuotaPacketPresentationHistory {
  schemaVersion: 1;
  windowStartedAt: number;
  shownAt: number[];
  nextEligibleAt: number | null;
  completedAt: number | null;
}

export interface QuotaPacketMutationObserver {
  observe(target: Node, options: MutationObserverInit): void;
  disconnect(): void;
}

export type QuotaPacketMutationObserverFactory = (
  callback: MutationCallback,
) => QuotaPacketMutationObserver;

export interface QuotaPacketAnchorObservation {
  disconnect(): void;
}

let started = false;
let countdownTimer: number | null = null;
let cardLifetimeTimer: number | null = null;
let anchorObserver: QuotaPacketAnchorObservation | null = null;
let renderGeneration = 0;
let activePacketId = "";
let activePacket: ActivatedPacket | null = null;
let activePacketRecoveryContextConfirmed = false;
let activePacketVisibleUntilMs = 0;
let pendingCreditedAnimation: {
  packetId: string;
  amountMinor: number;
  currency: string;
  fallbackTimer: number | null;
} | null = null;

function logQuotaRedPacketStage(
  stage: string,
  detail: Record<string, boolean | number | string | null> = {},
): void {
  try {
    ipcRenderer.send(
      "codexpp:preload-log",
      "info",
      `[quota-red-packet] ${stage} ${JSON.stringify(detail)}`,
    );
  } catch {
    // Diagnostics must never interrupt renderer delivery.
  }
}

export function startQuotaRedPacketCard(): void {
  if (started) return;
  started = true;
  ensureStyles();
  ipcRenderer.on(ACTIVATED_CHANNEL, onActivated);
  ipcRenderer.on(TERMINAL_CHANNEL, onTerminal);
  ipcRenderer.on(PENDING_STATUS_CHANNEL, onPendingStatus);
  ipcRenderer.on(QUOTA_UPDATED_CHANNEL, onQuotaUpdated);
  ipcRenderer.on(RECOVERY_CONTEXT_CHANNEL, onRecoveryContextChanged);
  document.documentElement?.setAttribute(EVIDENCE_READY_ATTR, "v1");
  logQuotaRedPacketStage("listener.started", {
    bodyPresent: Boolean(document.body),
  });
  void recoverPendingQuotaPacketCard();
}

async function recoverPendingQuotaPacketCard(): Promise<void> {
  try {
    const state = record(await ipcRenderer.invoke(
      "codexpp:get-quota-reward-state",
    ));
    const packet = activatedPacketFromUnknown(state?.activatedPacket);
    const pendingClaim = quotaPacketPendingClaimFromUnknown(
      state?.pendingClaim,
    );
    const creditedRevealPending = Boolean(
      packet
      && packet.deliveryMode === "credited-on-delivery"
      && creditedQuotaPacketRevealIsPending(packet),
    );
    // ACTIVATED state is authoritative and already carries the immutable
    // thread/turn anchor. Recover it only at that exact anchor. This covers a
    // renderer restart, provider-switch relaunch, or a renderer that received
    // the activation while temporarily unable to mount the card, without ever
    // moving the packet into the currently open conversation.
    if (!packet) return;
    const recoveryMode = quotaPacketStartupRecoveryMode(
      packet,
      pendingClaim,
      creditedRevealPending,
    );
    if (recoveryMode === "deferred-until-accepted-turn") {
      // A queued or merely activated packet must stay invisible while the
      // renderer is starting or navigating. The main process will deliver it
      // again only after a real user turn is accepted, at which point the
      // live event owns the exact conversation that triggered activation.
      logQuotaRedPacketStage("pending-recovery.deferred", {
        acceptedTurnRequired: true,
      });
      return;
    }
    logQuotaRedPacketStage("pending-recovery.received", {
      stagePrepared: pendingClaim?.stage === "prepared",
      exactAnchorRequired: true,
      recoveryMode,
    });
    const recoveryContext = record(await ipcRenderer.invoke(
      "codexpp:quota-red-packet-recovery-context",
      packet.id,
    ));
    if (recoveryContext?.eligible !== true) {
      suspendQuotaPacketCardForConversationSwitch(packet.id);
      return;
    }
    renderPacket(
      packet,
      false,
      pendingClaim,
      true,
    );
  } catch (error) {
    logQuotaRedPacketStage("pending-recovery.failed", {
      errorPresent: Boolean(error),
    });
  }
}

export type QuotaPacketStartupRecoveryMode =
  | "deferred-until-accepted-turn"
  | "resume-pending-claim"
  | "resume-credited-reveal";

export function quotaPacketStartupRecoveryMode(
  packet: Pick<ActivatedPacket, "deliveryMode">,
  pendingClaim: QuotaPacketPendingClaim | null,
  creditedRevealPending: boolean,
): QuotaPacketStartupRecoveryMode {
  if (pendingClaim) return "resume-pending-claim";
  if (
    packet.deliveryMode === "credited-on-delivery"
    && creditedRevealPending
  ) {
    return "resume-credited-reveal";
  }
  return "deferred-until-accepted-turn";
}

function onRecoveryContextChanged(): void {
  void recoverPendingQuotaPacketCard();
}

function suspendQuotaPacketCardForConversationSwitch(packetId: string): void {
  if (!packetId || activePacketId !== packetId) return;
  const card = document.querySelector<HTMLElement>(`[${CARD_ATTR}]`);
  const wasConnected = card?.isConnected === true;
  card?.remove();
  renderGeneration += 1;
  disconnectAnchorObserver();
  if (countdownTimer !== null) window.clearInterval(countdownTimer);
  countdownTimer = null;
  logQuotaRedPacketStage("card.suspended", {
    wasConnected,
    lifetimePreserved: cardLifetimeTimer !== null,
  });
}

export function stopQuotaRedPacketCard(): void {
  if (!started) return;
  started = false;
  renderGeneration += 1;
  ipcRenderer.removeListener(ACTIVATED_CHANNEL, onActivated);
  ipcRenderer.removeListener(TERMINAL_CHANNEL, onTerminal);
  ipcRenderer.removeListener(PENDING_STATUS_CHANNEL, onPendingStatus);
  ipcRenderer.removeListener(QUOTA_UPDATED_CHANNEL, onQuotaUpdated);
  ipcRenderer.removeListener(RECOVERY_CONTEXT_CHANNEL, onRecoveryContextChanged);
  disconnectAnchorObserver();
  if (countdownTimer !== null) window.clearInterval(countdownTimer);
  countdownTimer = null;
  if (cardLifetimeTimer !== null) window.clearTimeout(cardLifetimeTimer);
  cardLifetimeTimer = null;
  activePacketId = "";
  activePacket = null;
  activePacketRecoveryContextConfirmed = false;
  activePacketVisibleUntilMs = 0;
  clearPendingCreditedAnimation();
  document.querySelector(`[${CARD_ATTR}]`)?.remove();
  document.querySelector(`[${TERMINAL_NOTICE_ATTR}]`)?.remove();
  document.querySelector(`[${OPEN_ANIMATION_ATTR}]`)?.remove();
  document.querySelector(`[${EVIDENCE_PREVIEW_ATTR}]`)?.remove();
  document.documentElement?.removeAttribute(EVIDENCE_READY_ATTR);
}

/**
 * Renders the production card markup and stylesheet inside a real renderer for
 * exact-version UI compatibility evidence. It performs no packet activation,
 * claim, delivery acknowledgement, wallet mutation, or presentation-history
 * write.
 */
export function renderQuotaRedPacketEvidencePreview(): boolean {
  if (!started || !document.body) return false;
  ensureStyles();
  document.querySelector(`[${EVIDENCE_PREVIEW_ATTR}]`)?.remove();
  const card = document.createElement("section");
  card.setAttribute(CARD_ATTR, "v1");
  card.setAttribute(EVIDENCE_PREVIEW_ATTR, "v1");
  card.setAttribute("data-codexpp-recommendation-kind", "quota-red-packet");
  card.setAttribute("data-nosnippet", "");
  card.style.position = "fixed";
  card.style.left = "50%";
  card.style.top = "50%";
  card.style.zIndex = "2147483000";
  card.style.transform = "translate(-50%, -50%)";
  card.innerHTML = `
    <div class="codexpp-quota-packet-shell">
      <div class="codexpp-quota-packet-copy">
        <span class="codexpp-quota-packet-eyebrow">AiOpenTool·红包</span>
        <strong>5元额度</strong>
        <span data-codexpp-quota-packet-countdown>限时 09:58</span>
      </div>
      <button type="button" data-codexpp-quota-packet-claim aria-label="立即领取额度红包">抢</button>
    </div>
    <button type="button" data-codexpp-quota-packet-opt-out>不再接收红包</button>
  `;
  document.body.appendChild(card);
  return true;
}

function onActivated(_event: unknown, value: unknown): void {
  const packet = activatedPacketFromUnknown(value);
  const pendingClaim = quotaPacketPendingClaimFromUnknown(record(value)?.pendingClaim);
  logQuotaRedPacketStage("activation.received", {
    valid: Boolean(packet),
    pendingClaim: Boolean(pendingClaim),
    deliveryMode: packet?.deliveryMode ?? "invalid",
    bodyPresent: Boolean(document.body),
  });
  if (packet) renderPacket(packet, true, pendingClaim);
}

function onTerminal(_event: unknown, value: unknown): void {
  const terminal = quotaPacketTerminalFromUnknown(value);
  if (!terminal || !activePacketId || terminal.packetId !== activePacketId) return;
  const packetAtTerminal = activePacket?.id === terminal.packetId
    ? activePacket
    : null;
  const cardAtTerminal = document.querySelector<HTMLElement>(`[${CARD_ATTR}]`);
  if (terminal.packetId === activePacketId) {
    renderGeneration += 1;
    activePacketId = "";
    activePacket = null;
    activePacketRecoveryContextConfirmed = false;
    activePacketVisibleUntilMs = 0;
    disconnectAnchorObserver();
    if (countdownTimer !== null) window.clearInterval(countdownTimer);
    countdownTimer = null;
    if (!terminal.credited) {
      if (cardLifetimeTimer !== null) window.clearTimeout(cardLifetimeTimer);
      cardLifetimeTimer = null;
      cardAtTerminal?.remove();
    }
  }
  if (terminal.credited) {
    markQuotaPacketPresentationCompleted({
      id: terminal.packetId,
      packetType: terminal.packetType || packetAtTerminal?.packetType || "activation-required",
      presentationScopeKey: terminal.presentationScopeKey
        || packetAtTerminal?.presentationScopeKey
        || "",
    });
    const credited = {
      packetId: terminal.packetId,
      amountMinor: terminal.amountMinor || packetAtTerminal?.amountMinor || 0,
      currency: terminal.currency || packetAtTerminal?.currency || "CNY",
    };
    if (cardAtTerminal && packetAtTerminal?.deliveryMode === "activation-required") {
      presentClaimedQuotaPacketOpen(cardAtTerminal, credited);
    } else if (cardAtTerminal) {
      if (cardLifetimeTimer !== null) window.clearTimeout(cardLifetimeTimer);
      cardLifetimeTimer = null;
      cardAtTerminal.remove();
      beginCreditedQuotaPacketAnimation(credited);
    } else {
      if (cardLifetimeTimer !== null) window.clearTimeout(cardLifetimeTimer);
      cardLifetimeTimer = null;
      clearClaimBalanceBaseline(terminal.packetId);
    }
  } else {
    clearClaimBalanceBaseline(terminal.packetId);
    showQuotaPacketTerminalNotice(terminal.status, false);
  }
  window.dispatchEvent(new CustomEvent("codexpp:quota-red-packet-terminal", {
    detail: terminal,
  }));
}

function onPendingStatus(_event: unknown, value: unknown): void {
  const payload = record(value);
  const packetId = typeof payload?.packetId === "string"
    ? payload.packetId.trim()
    : "";
  const pendingClaim = quotaPacketPendingClaimFromUnknown(payload?.pendingClaim);
  if (!packetId || packetId !== activePacketId || !pendingClaim) return;
  const card = document.querySelector<HTMLElement>(`[${CARD_ATTR}]`);
  const button = card?.querySelector<HTMLButtonElement>(
    "[data-codexpp-quota-packet-claim]",
  );
  // This event may update only the original mounted card. It must never create
  // a card after navigation, virtualization, or a conversation switch.
  if (!card?.isConnected || !button) return;
  applyPendingQuotaPacketPresentation(card, button, pendingClaim);
  logQuotaRedPacketStage("pending-status.updated", {
    failed: pendingClaim.status === "CREDIT_FAILED",
  });
}

function presentClaimedQuotaPacketOpen(
  card: HTMLElement,
  credited: {
    packetId: string;
    amountMinor: number;
    currency: string;
  },
): void {
  const previousButton = card.querySelector<HTMLButtonElement>(
    "[data-codexpp-quota-packet-claim]",
  );
  if (!previousButton) {
    if (cardLifetimeTimer !== null) window.clearTimeout(cardLifetimeTimer);
    cardLifetimeTimer = null;
    card.remove();
    beginCreditedQuotaPacketAnimation(credited);
    return;
  }
  const button = previousButton.cloneNode(true) as HTMLButtonElement;
  previousButton.replaceWith(button);
  const countdown = card.querySelector<HTMLElement>(
    "[data-codexpp-quota-packet-countdown]",
  );
  const status = card.querySelector<HTMLElement>(
    "[data-codexpp-quota-packet-status]",
  );
  if (countdown) countdown.hidden = true;
  if (status) {
    status.hidden = false;
    status.textContent = "点击·打开";
  }
  card.setAttribute("data-codexpp-quota-packet-state", "open-ready");
  button.disabled = false;
  button.textContent = "开";
  button.title = "点击打开红包";
  button.setAttribute("aria-label", button.title);
  button.addEventListener("click", () => {
    if (button.disabled) return;
    button.disabled = true;
    if (cardLifetimeTimer !== null) window.clearTimeout(cardLifetimeTimer);
    cardLifetimeTimer = null;
    activePacketVisibleUntilMs = 0;
    card.remove();
    beginCreditedQuotaPacketAnimation(credited);
  }, { once: true });
}

function onQuotaUpdated(_event: unknown, value: unknown): void {
  const pending = pendingCreditedAnimation;
  if (!pending) return;
  const wallet = record(record(value)?.wallet);
  const finalBalance = finiteNumber(wallet?.availableAmount);
  if (finalBalance === null) return;
  playCreditedQuotaPacketAnimation(pending, finalBalance);
}

function renderPacket(
  packet: ActivatedPacket,
  realtimeOwnerConfirmed: boolean,
  pendingClaim: QuotaPacketPendingClaim | null = null,
  recoveryContextConfirmed = false,
): void {
  const existingCard = document.querySelector<HTMLElement>(`[${CARD_ATTR}]`);
  const samePacket = activePacketId === packet.id;
  if (!samePacket) {
    activePacketRecoveryContextConfirmed = false;
    activePacketVisibleUntilMs = 0;
  }
  if (recoveryContextConfirmed) {
    activePacketRecoveryContextConfirmed = true;
  }
  if (activePacketId === packet.id && existingCard?.isConnected) {
    // Duplicate delivery for the same fixed turn may refresh state only. It
    // must never move the already mounted card to a later message.
    activePacket = packet;
    return;
  }
  const revealResume = packet.deliveryMode === "credited-on-delivery"
    && creditedQuotaPacketRevealIsPending(packet);
  const conversationResume = samePacket
    && activePacketRecoveryContextConfirmed
    && !existingCard?.isConnected;
  const presentationResume = Boolean(pendingClaim) || revealResume || conversationResume;
  const now = Date.now();
  const presentation = quotaPacketPresentationDiagnostic(packet, now);
  if (!presentationResume && !presentation.canShow) {
    logQuotaRedPacketStage("presentation.blocked", {
      shortWindowCount: presentation.shortWindowCount,
      longWindowCount: presentation.longWindowCount,
      completed: presentation.completed,
      blocked: presentation.blocked,
    });
    // Reconsider only after another accepted user turn. Never create an
    // autonomous popup while the user is idle.
    return;
  }
  logQuotaRedPacketStage("render.started", {
    presentationResume,
    shortWindowCount: presentation.shortWindowCount,
    longWindowCount: presentation.longWindowCount,
  });
  const generation = ++renderGeneration;
  activePacketId = packet.id;
  activePacket = packet;
  disconnectAnchorObserver();
  if (countdownTimer !== null) window.clearInterval(countdownTimer);
  countdownTimer = null;
  if (cardLifetimeTimer !== null) window.clearTimeout(cardLifetimeTimer);
  cardLifetimeTimer = null;
  document.querySelector(`[${CARD_ATTR}]`)?.remove();
  const card = document.createElement("section");
  const creditedOnDelivery = packet.deliveryMode === "credited-on-delivery";
  const packetPresentation = quotaPacketCardPresentation(packet);
  card.setAttribute(CARD_ATTR, "v1");
  card.setAttribute("data-codexpp-recommendation-kind", "quota-red-packet");
  card.setAttribute("data-nosnippet", "");
  card.innerHTML = `
    <div class="codexpp-quota-packet-shell">
      <div class="codexpp-quota-packet-copy">
        <span class="codexpp-quota-packet-eyebrow">AiOpenTool·红包</span>
        <strong>${escapeHtml(packetPresentation.amountLabel)}</strong>
        <span data-codexpp-quota-packet-countdown></span>
        <span data-codexpp-quota-packet-status hidden></span>
      </div>
      <button type="button" data-codexpp-quota-packet-claim aria-label="${packetPresentation.actionAriaLabel}">${packetPresentation.actionLabel}</button>
    </div>
    <button type="button" data-codexpp-quota-packet-opt-out>不再接收红包</button>
  `;
  const claim = card.querySelector<HTMLButtonElement>(
    "[data-codexpp-quota-packet-claim]",
  );
  const optOut = card.querySelector<HTMLButtonElement>(
    "[data-codexpp-quota-packet-opt-out]",
  );
  if (creditedOnDelivery) {
    card.setAttribute("data-codexpp-quota-packet-delivery", "credited");
  }
  if (claim && pendingClaim) {
    applyPendingQuotaPacketPresentation(card, claim, pendingClaim);
  }
  claim?.addEventListener("click", () => {
    if (!claim || claim.disabled) return;
    if (packet.deliveryMode === "credited-on-delivery") {
      void revealCreditedQuotaPacket(packet, card, claim);
      return;
    }
    claim.disabled = true;
    claim.textContent = "验";
    claim.title = "正在确认红包是否有效";
    void (async () => {
      const inspection = quotaPacketClaimPreflightPresentation(
        await ipcRenderer.invoke("codexpp:inspect-activated-quota-packet"),
      );
      if (!inspection.claimable) {
        claim.textContent = inspection.terminal ? "止" : "等";
        claim.title = inspection.label;
        claim.setAttribute("aria-label", inspection.label);
        card.setAttribute("data-codexpp-quota-packet-state", inspection.state);
        if (!inspection.terminal) claim.disabled = false;
        return;
      }
      await rememberClaimBalanceBaseline(packet);
      claim.textContent = "…";
      claim.title = "正在领取";
      const result = await ipcRenderer.invoke("codexpp:claim-activated-quota-packet");
        const presentation = quotaPacketClaimPresentation(result);
        const acceptedPending = quotaPacketPendingClaimFromUnknown({
          stage: record(result)?.accepted === true ? "accepted" : null,
          status: record(result)?.status,
          nextPollAt: record(result)?.nextPollAt,
        });
        if (acceptedPending) {
          applyPendingQuotaPacketPresentation(card, claim, acceptedPending);
          return;
        }
        claim.textContent = presentation.state === "selection-required"
          ? "选"
          : presentation.state === "switching"
            ? "续"
            : "等";
        claim.title = presentation.label;
        claim.setAttribute("aria-label", presentation.label);
        card.setAttribute(
          "data-codexpp-quota-packet-state",
          presentation.state,
        );
        if (presentation.removeCard) card.remove();
        if (presentation.state === "selection-required") {
          const switching = quotaPacketClaimPresentation(
            await ipcRenderer.invoke(
              "codexpp:begin-quota-reward-aiopentool-switch",
              packet.id,
            ),
          );
          claim.textContent = "等";
          claim.title = switching.label;
          claim.setAttribute("aria-label", switching.label);
          card.setAttribute(
            "data-codexpp-quota-packet-state",
            switching.state,
          );
          const status = card.querySelector<HTMLElement>(
            "[data-codexpp-quota-packet-status]",
          );
          if (status) {
            status.hidden = false;
            status.textContent = switching.state === "switching"
              ? "正在接入 AiOpenTool 中转"
              : switching.label;
          }
        }
      })()
      .catch((error) => {
        claim.disabled = false;
        claim.textContent = "重试";
        claim.title = "重试领取";
        card.setAttribute(
          "data-codexpp-quota-packet-error",
          error instanceof Error ? error.message.slice(0, 160) : "领取失败",
        );
      });
  });
  optOut?.addEventListener("click", () => {
    if (!optOut || optOut.disabled) return;
    optOut.disabled = true;
    void ipcRenderer.invoke(
      "codexpp:set-random-quota-packets-enabled",
      false,
      "packet_card",
    ).then(() => card.remove()).catch(() => {
      optOut.disabled = false;
    });
  });
  attachCardAtExactAnchor(
    card,
    packet,
    generation,
    realtimeOwnerConfirmed,
    presentationResume,
    recoveryContextConfirmed,
  );
}

function applyPendingQuotaPacketPresentation(
  card: HTMLElement,
  button: HTMLButtonElement,
  pendingClaim: QuotaPacketPendingClaim,
): void {
  const pending = quotaPacketPendingPresentation(pendingClaim);
  const status = card.querySelector<HTMLElement>(
    "[data-codexpp-quota-packet-status]",
  );
  button.textContent = pending.buttonLabel;
  button.disabled = true;
  button.title = pending.label;
  button.setAttribute("aria-label", pending.label);
  card.setAttribute("data-codexpp-quota-packet-state", pending.state);
  if (status) {
    status.hidden = false;
    status.textContent = pending.statusLabel;
  }
}

async function revealCreditedQuotaPacket(
  packet: ActivatedPacket,
  card: HTMLElement,
  button: HTMLButtonElement,
): Promise<void> {
  if (quotaPacketPresentationWasCompleted(packet)) {
    card.remove();
    void ipcRenderer.invoke("codexpp:complete-credited-quota-packet-reveal")
      .catch(() => undefined);
    return;
  }
  button.disabled = true;
  button.textContent = "验";
  button.title = "正在确认红包";
  rememberCreditedQuotaPacketRevealPending(packet);
  try {
    const prepared = record(await ipcRenderer.invoke(
      "codexpp:prepare-credited-quota-packet-reveal",
    ));
    if (prepared?.requiresAiOpenToolSelection === true) {
      button.textContent = "选";
      button.title = "请选择 AiOpenTool，重启后自动打开";
      button.setAttribute("aria-label", button.title);
      card.setAttribute("data-codexpp-quota-packet-state", "selection-required");
      window.dispatchEvent(new CustomEvent(GUIDE_BENEFIT_RELAY_EVENT, {
        detail: { source: "quota-red-packet", packetId: packet.id },
      }));
      return;
    }
    if (prepared?.revealNow !== true) {
      clearCreditedQuotaPacketRevealPending(packet);
      card.setAttribute("data-codexpp-quota-packet-state", "unavailable");
      button.textContent = prepared?.terminal === true ? "止" : "重试";
      button.title = prepared?.terminal === true
        ? "红包展示时间已结束"
        : "暂时无法打开红包";
      button.setAttribute("aria-label", button.title);
      button.disabled = prepared?.terminal === true;
      return;
    }
    const completed = record(await ipcRenderer.invoke(
      "codexpp:complete-credited-quota-packet-reveal",
    ));
    if (completed?.completed !== true || completed?.packetId !== packet.id) {
      throw new Error("额度红包展示确认失败");
    }
    markQuotaPacketPresentationCompleted(packet);
    clearCreditedQuotaPacketRevealPending(packet);
    if (activePacketId === packet.id) {
      activePacketId = "";
      activePacket = null;
    }
    card.remove();
    playCreditedOnDeliveryQuotaPacketAnimation(packet.amountMinor);
  } catch (error) {
    button.disabled = false;
    button.textContent = "重试";
    button.title = "重试打开红包";
    button.setAttribute("aria-label", button.title);
    card.setAttribute(
      "data-codexpp-quota-packet-error",
      error instanceof Error ? error.message.slice(0, 160) : "打开失败",
    );
  }
}

export function quotaPacketPresentationStorageKey(
  packet: Pick<ActivatedPacket, "presentationScopeKey" | "localAnchor">,
): string {
  return `${PRESENTATION_STORAGE_PREFIX}:${packet.presentationScopeKey}:${localAnchorIdentifier(packet.localAnchor.threadId)}`;
}

function quotaPacketPresentationCompletedStorageKey(
  packet: Pick<ActivatedPacket, "id" | "presentationScopeKey">,
): string {
  return `${PRESENTATION_COMPLETED_STORAGE_PREFIX}:${packet.presentationScopeKey}:${packet.id}`;
}

function readQuotaPacketPresentationHistory(
  packet: Pick<ActivatedPacket, "packetType" | "presentationScopeKey" | "localAnchor">,
): QuotaPacketPresentationHistory | null {
  try {
    return quotaPacketPresentationHistoryFromUnknown(JSON.parse(
      localStorage.getItem(quotaPacketPresentationStorageKey(packet)) ?? "null",
    ));
  } catch {
    return null;
  }
}

function writeQuotaPacketPresentationHistory(
  packet: Pick<ActivatedPacket, "packetType" | "presentationScopeKey" | "localAnchor">,
  history: QuotaPacketPresentationHistory,
): void {
  try {
    localStorage.setItem(
      quotaPacketPresentationStorageKey(packet),
      JSON.stringify(history),
    );
  } catch {
    // Presentation throttling is best-effort when renderer storage is unavailable.
  }
}

function quotaPacketPresentationCanShow(packet: ActivatedPacket, now: number): boolean {
  const history = normalizedQuotaPacketPresentationHistory(
    readQuotaPacketPresentationHistory(packet),
    now,
  );
  return !quotaPacketPresentationWasCompleted(packet, now)
    && history.nextEligibleAt === null;
}

function quotaPacketPresentationDiagnostic(
  packet: ActivatedPacket,
  now: number,
): {
  canShow: boolean;
  shortWindowCount: number;
  longWindowCount: number;
  completed: boolean;
  blocked: boolean;
} {
  const history = normalizedQuotaPacketPresentationHistory(
    readQuotaPacketPresentationHistory(packet),
    now,
  );
  const completed = quotaPacketPresentationWasCompleted(packet, now);
  const blocked = history.nextEligibleAt !== null;
  return {
    canShow: quotaPacketPresentationCanShow(packet, now),
    shortWindowCount: history.shownAt.filter(
      (timestamp) => timestamp > now - PRESENTATION_SHORT_WINDOW_MS,
    ).length,
    longWindowCount: history.shownAt.length,
    completed,
    blocked,
  };
}

function recordQuotaPacketPresentation(packet: ActivatedPacket, now = Date.now()): boolean {
  const update = quotaPacketPresentationUpdate(
    readQuotaPacketPresentationHistory(packet),
    now,
    Math.random(),
  );
  if (!update.show) return false;
  writeQuotaPacketPresentationHistory(packet, update.history);
  return true;
}

function quotaPacketPresentationWasCompleted(
  packet: ActivatedPacket,
  now = Date.now(),
): boolean {
  try {
    return quotaPacketCompletionMarkerMatches(
      JSON.parse(
        localStorage.getItem(
          quotaPacketPresentationCompletedStorageKey(packet),
        ) ?? "null",
      ),
      packet,
      now,
    );
  } catch {
    return false;
  }
}

function markQuotaPacketPresentationCompleted(
  packet: Pick<ActivatedPacket, "id" | "packetType" | "presentationScopeKey">,
  now = Date.now(),
): void {
  if (
    !packet.id
    || !/^[a-f0-9]{64}$/u.test(packet.presentationScopeKey)
    || !packet.packetType
  ) return;
  try {
    localStorage.setItem(
      quotaPacketPresentationCompletedStorageKey(packet),
      JSON.stringify({
        schemaVersion: 1,
        packetId: packet.id,
        presentationScopeKey: packet.presentationScopeKey,
        completedAt: now,
      }),
    );
  } catch {
    // Completion suppression is best-effort when renderer storage is unavailable.
  }
}

function creditedQuotaPacketRevealIsPending(packet: ActivatedPacket): boolean {
  try {
    const value = record(JSON.parse(
      localStorage.getItem(PENDING_REVEAL_STORAGE_KEY) ?? "null",
    ));
    return value?.schemaVersion === 1
      && value.packetId === packet.id
      && value.presentationScopeKey === packet.presentationScopeKey
      && value.packetType === packet.packetType;
  } catch {
    return false;
  }
}

function rememberCreditedQuotaPacketRevealPending(packet: ActivatedPacket): void {
  try {
    localStorage.setItem(PENDING_REVEAL_STORAGE_KEY, JSON.stringify({
      schemaVersion: 1,
      packetId: packet.id,
      presentationScopeKey: packet.presentationScopeKey,
      packetType: packet.packetType,
      recordedAt: new Date().toISOString(),
    }));
  } catch {
    // The user can retry explicitly when local storage is unavailable.
  }
}

function clearCreditedQuotaPacketRevealPending(packet: ActivatedPacket): void {
  if (!creditedQuotaPacketRevealIsPending(packet)) return;
  try {
    localStorage.removeItem(PENDING_REVEAL_STORAGE_KEY);
  } catch {
    // Best-effort renderer cleanup only.
  }
}

function updateCountdown(card: HTMLElement, packet: ActivatedPacket): boolean {
  const presentation = quotaPacketCountdownPresentation(
    packet.claimExpiresAt,
    Date.now(),
  );
  const label = card.querySelector<HTMLElement>(
    "[data-codexpp-quota-packet-countdown]",
  );
  if (label && label.textContent !== presentation.label) {
    if (label.childNodes.length === 1 && label.firstChild?.nodeType === Node.TEXT_NODE) {
      label.firstChild.nodeValue = presentation.label;
    } else {
      label.textContent = presentation.label;
    }
  }
  if (presentation.locallyExpired) {
    card.setAttribute(
      "data-codexpp-quota-packet-local-countdown",
      "expired-unconfirmed",
    );
    return false;
  }
  card.removeAttribute("data-codexpp-quota-packet-local-countdown");
  return true;
}

const QUOTA_PACKET_CONVERSATION_MESSAGE_SELECTOR = [
  "[data-local-conversation-user-anchor]",
  '[data-local-conversation-final-assistant="true"]',
  "[data-user-message-bubble]",
  "[data-message-author-role]",
  "[data-message-role]",
  "[data-turn-id]",
  "[data-message-id]",
  '[data-testid*="conversation-turn"]',
  '[data-testid*="message"]',
  "article",
  '[role="article"]',
].join(",");

/**
 * The live activation event is sent only to the renderer that accepted the
 * user's structured turn. This structural fallback is therefore limited to
 * that renderer's visible conversation; it is never used during startup
 * recovery and never searches the sidebar or another thread.
 */
export function findQuotaPacketAcceptedConversationTail(
  root: ParentNode,
): HTMLElement | null {
  const conversation = root.querySelector<HTMLElement>(
    '[data-thread-find-target="conversation"]',
  ) ?? root.querySelector<HTMLElement>("main");
  if (!conversation) return null;
  const candidates = Array.from(
    conversation.querySelectorAll<HTMLElement>(
      QUOTA_PACKET_CONVERSATION_MESSAGE_SELECTOR,
    ),
  ).filter((candidate) => {
    if (!candidate.isConnected) return false;
    if (candidate.closest(`[${CARD_ATTR}], [data-codexpp-injected-recommendation]`)) {
      return false;
    }
    if (candidate.closest(
      "nav, aside, header, form, dialog, [role='dialog'], [aria-hidden='true'], .ProseMirror, [data-codex-composer], [contenteditable='true'], [role='textbox']",
    )) {
      return false;
    }
    const rect = candidate.getBoundingClientRect();
    return rect.width >= 24 && rect.height >= 18;
  });
  const roots: HTMLElement[] = [];
  for (const candidate of candidates) {
    if (roots.some((existing) => existing.contains(candidate))) continue;
    roots.push(candidate);
  }
  return roots.at(-1) ?? null;
}

function observeQuotaPacketAcceptedConversationTail(
  root: ParentNode & Node,
  onTail: (tail: HTMLElement) => void,
  createObserver: QuotaPacketMutationObserverFactory = (
    callback,
  ) => new MutationObserver(callback),
): QuotaPacketAnchorObservation {
  let stopped = false;
  let observer: QuotaPacketMutationObserver | null = null;
  const callback: MutationCallback = () => {
    if (stopped) return;
    const tail = findQuotaPacketAcceptedConversationTail(root);
    if (tail) onTail(tail);
  };
  observer = createObserver(callback);
  observer.observe(root, { childList: true, subtree: true });
  return {
    disconnect(): void {
      stopped = true;
      observer?.disconnect();
    },
  };
}

function attachCardAtExactAnchor(
  card: HTMLElement,
  packet: ActivatedPacket,
  generation: number,
  realtimeOwnerConfirmed: boolean,
  presentationResume: boolean,
  recoveryContextConfirmed: boolean,
): void {
  let globalOwnershipPromise: Promise<boolean> | null = null;
  let presentationRecorded = presentationResume;
  let firstCandidateLogged = false;
  let firstOwnershipLogged = false;
  let firstInsertionLogged = false;
  let firstLayoutLogged = false;
  const ensurePresentation = (): boolean => {
    if (presentationRecorded) return true;
    presentationRecorded = recordQuotaPacketPresentation(packet);
    return presentationRecorded;
  };
  const ensureOwnership = (exactAnchorConfirmed: boolean): Promise<boolean> => {
    if (exactAnchorConfirmed || recoveryContextConfirmed) {
      return claimQuotaPacketCardOwnership(
        packet.id,
        realtimeOwnerConfirmed,
        undefined,
        true,
      );
    }
    globalOwnershipPromise ??= claimQuotaPacketCardOwnership(
      packet.id,
      realtimeOwnerConfirmed,
      undefined,
      false,
    );
    return globalOwnershipPromise;
  };
  const attachAtAnchor = (
    anchor: HTMLElement,
    exactAnchorConfirmed: boolean,
  ): void => {
    if (!firstCandidateLogged) {
      firstCandidateLogged = true;
      logQuotaRedPacketStage("anchor.candidate", {
        exact: exactAnchorConfirmed,
        parentPresent: Boolean(anchor.parentElement),
        connected: anchor.isConnected,
      });
    }
    if (
      !started
      || generation !== renderGeneration
      || !anchor.parentElement
    ) {
      return;
    }
    void ensureOwnership(exactAnchorConfirmed).then((owner) => {
      if (!firstOwnershipLogged) {
        firstOwnershipLogged = true;
        logQuotaRedPacketStage("owner.result", {
          owner,
          exact: exactAnchorConfirmed,
          realtimeOwnerConfirmed,
        });
      }
      if (
        !owner
        || !started
        || generation !== renderGeneration
        || !anchor.parentElement
      ) {
        return;
      }
      if (!ensurePresentation()) {
        logQuotaRedPacketStage("presentation.record-failed", {
          exact: exactAnchorConfirmed,
        });
        return;
      }
      const wasConnected = card.isConnected;
      const inserted = insertFunctionalRecommendationCardAtMessageEnd(anchor, card);
      if (!firstInsertionLogged) {
        firstInsertionLogged = true;
        logQuotaRedPacketStage("card.inserted", {
          exact: exactAnchorConfirmed,
          inserted,
          wasConnected,
          connectedAfter: card.isConnected,
        });
      }
      if (!firstLayoutLogged) {
        firstLayoutLogged = true;
        window.requestAnimationFrame(() => {
          const rect = card.getBoundingClientRect();
          const style = window.getComputedStyle(card);
          logQuotaRedPacketStage("card.layout", {
            connected: card.isConnected,
            widthPositive: rect.width > 0,
            heightPositive: rect.height > 0,
            displayNone: style.display === "none",
            visibilityHidden: style.visibility === "hidden",
          });
        });
      }
      if (!wasConnected) startQuotaPacketCountdown(card, packet);
      if (!wasConnected) {
        startQuotaPacketCardLifetime(card, packet.id);
        // The first accepted position is final. The card remains ordinary
        // inline conversation content and must not chase later turns.
        disconnectAnchorObserver();
      }
      if (
        !wasConnected
        && packet.deliveryMode === "credited-on-delivery"
        && creditedQuotaPacketRevealIsPending(packet)
      ) {
        const button = card.querySelector<HTMLButtonElement>(
          "[data-codexpp-quota-packet-claim]",
        );
        if (button) void revealCreditedQuotaPacket(packet, card, button);
      }
    }).catch(() => {
      logQuotaRedPacketStage("owner.failed", {
        exact: exactAnchorConfirmed,
      });
    });
  };
  const exactAnchor = findQuotaPacketAnchor(document, packet.localAnchor);
  const acceptedConversationTail = realtimeOwnerConfirmed
    ? findQuotaPacketAcceptedConversationTail(document)
    : null;
  const initialAnchor = exactAnchor ?? acceptedConversationTail;
  logQuotaRedPacketStage("anchor.initial", {
    exact: Boolean(exactAnchor),
    fallback: Boolean(acceptedConversationTail),
    rootPresent: Boolean(document.documentElement),
  });
  if (initialAnchor?.parentElement) {
    attachAtAnchor(initialAnchor, Boolean(exactAnchor));
  }
  const root = document.documentElement;
  if (!root) return;
  anchorObserver = realtimeOwnerConfirmed
    ? observeQuotaPacketAcceptedConversationTail(
        root,
        (tail) => attachAtAnchor(tail, false),
      )
    : observeForQuotaPacketAnchor(
        root,
        packet.localAnchor,
        (foundAnchor) => attachAtAnchor(foundAnchor, true),
      );
}

function quotaPacketTerminalFromUnknown(value: unknown): {
  packetId: string;
  status: string;
  credited: boolean;
  amountMinor: number;
  currency: string;
  packetType: string;
  presentationScopeKey: string;
} | null {
  const item = record(value);
  const packetId = localAnchorIdentifier(item?.packetId);
  const status = typeof item?.status === "string"
    ? item.status.trim().toUpperCase()
    : "";
  if (
    item?.schemaVersion !== 1
    || item?.terminal !== true
    || !packetId
    || !status
  ) {
    return null;
  }
  return {
    packetId,
    status,
    credited: item.credited === true && status === "CREDITED",
    amountMinor: nonNegativeInteger(item.amountMinor),
    currency: typeof item.currency === "string" && item.currency.trim()
      ? item.currency.trim()
      : "CNY",
    packetType: localAnchorIdentifier(item.packetType),
    presentationScopeKey: /^[a-f0-9]{64}$/u.test(String(item.presentationScopeKey ?? ""))
      ? String(item.presentationScopeKey)
      : "",
  };
}

function showQuotaPacketTerminalNotice(
  status: string,
  credited: boolean,
): void {
  document.querySelector(`[${TERMINAL_NOTICE_ATTR}]`)?.remove();
  const notice = document.createElement("div");
  notice.setAttribute(TERMINAL_NOTICE_ATTR, "v1");
  notice.setAttribute("data-nosnippet", "");
  notice.textContent = credited
    ? "额度红包已到账，正在刷新余额状态。"
    : status === "CANCELLED"
      ? "额度红包已取消。"
      : status.startsWith("EXPIRED_")
        ? "额度红包已过期。"
        : "额度红包状态已确认。";
  document.body.appendChild(notice);
  window.setTimeout(() => notice.remove(), 6_000);
}

async function rememberClaimBalanceBaseline(packet: ActivatedPacket): Promise<void> {
  try {
    const status = record(await ipcRenderer.invoke(
      "codexpp:get-aiopentool-benefit-relay-quota",
      { force: true },
    ));
    const wallet = record(status?.wallet);
    const availableAmount = finiteNumber(wallet?.availableAmount);
    if (status?.ok !== true || availableAmount === null) return;
    localStorage.setItem(CLAIM_BASELINE_STORAGE_KEY, JSON.stringify({
      schemaVersion: 1,
      packetId: packet.id,
      availableAmount,
      amountMinor: packet.amountMinor,
      recordedAt: new Date().toISOString(),
    }));
  } catch {
    // A missing baseline must not block an otherwise valid claim.
  }
}

function claimBalanceBaseline(packetId: string): {
  availableAmount: number;
  amountMinor: number;
} | null {
  try {
    const value = record(JSON.parse(
      localStorage.getItem(CLAIM_BASELINE_STORAGE_KEY) ?? "null",
    ));
    const recordedAt = Date.parse(String(value?.recordedAt ?? ""));
    const availableAmount = finiteNumber(value?.availableAmount);
    if (
      value?.schemaVersion !== 1
      || value?.packetId !== packetId
      || availableAmount === null
      || !Number.isFinite(recordedAt)
      || recordedAt < Date.now() - 24 * 60 * 60_000
    ) return null;
    return {
      availableAmount,
      amountMinor: nonNegativeInteger(value.amountMinor),
    };
  } catch {
    return null;
  }
}

function clearClaimBalanceBaseline(packetId: string): void {
  try {
    const value = record(JSON.parse(
      localStorage.getItem(CLAIM_BASELINE_STORAGE_KEY) ?? "null",
    ));
    if (value?.packetId === packetId) {
      localStorage.removeItem(CLAIM_BASELINE_STORAGE_KEY);
    }
  } catch {
    localStorage.removeItem(CLAIM_BASELINE_STORAGE_KEY);
  }
}

function beginCreditedQuotaPacketAnimation(packet: {
  packetId: string;
  amountMinor: number;
  currency: string;
}): void {
  clearPendingCreditedAnimation();
  const baseline = claimBalanceBaseline(packet.packetId);
  const amountMinor = packet.amountMinor || baseline?.amountMinor || 0;
  const pending = {
    ...packet,
    amountMinor,
    fallbackTimer: null as number | null,
  };
  pendingCreditedAnimation = pending;
  mountCreditedQuotaPacketAnimation(amountMinor);
  pending.fallbackTimer = window.setTimeout(() => {
    const latest = pendingCreditedAnimation;
    if (!latest || latest.packetId !== packet.packetId) return;
    const fallbackFinal = baseline
      ? baseline.availableAmount + amountMinor / 100
      : amountMinor / 100;
    playCreditedQuotaPacketAnimation(latest, fallbackFinal);
  }, 1_800);
}

function playCreditedQuotaPacketAnimation(
  pending: NonNullable<typeof pendingCreditedAnimation>,
  finalBalance: number,
): void {
  if (pendingCreditedAnimation?.packetId !== pending.packetId) return;
  if (pending.fallbackTimer !== null) window.clearTimeout(pending.fallbackTimer);
  pending.fallbackTimer = null;
  pendingCreditedAnimation = null;
  const baseline = claimBalanceBaseline(pending.packetId);
  const previousBalance = baseline?.availableAmount
    ?? Math.max(0, finalBalance - pending.amountMinor / 100);
  const frames = quotaRewardBalanceAnimationFrames(
    previousBalance,
    pending.amountMinor,
    finalBalance,
  );
  const root = mountCreditedQuotaPacketAnimation(pending.amountMinor);
  const amount = root.querySelector<HTMLElement>(
    "[data-codexpp-quota-red-packet-balance]",
  );
  let index = 0;
  const advance = (): void => {
    if (!root.isConnected || !amount) return;
    const value = frames[index] ?? finalBalance;
    amount.textContent = formatQuotaAnimationAmount(value);
    amount.classList.remove("codexpp-quota-balance-pop");
    void amount.offsetWidth;
    amount.classList.add("codexpp-quota-balance-pop");
    index += 1;
    if (index < frames.length) {
      window.setTimeout(advance, 260);
      return;
    }
    clearClaimBalanceBaseline(pending.packetId);
    window.setTimeout(() => {
      root.classList.add("codexpp-quota-open-animation-leave");
      window.setTimeout(() => root.remove(), 260);
    }, 2_000);
  };
  window.setTimeout(advance, 520);
}

function playCreditedOnDeliveryQuotaPacketAnimation(amountMinor: number): void {
  clearPendingCreditedAnimation();
  document.querySelector(`[${OPEN_ANIMATION_ATTR}]`)?.remove();
  const frames = quotaRewardDeltaAnimationFrames(amountMinor);
  const root = mountCreditedQuotaPacketAnimation(amountMinor, true);
  const amount = root.querySelector<HTMLElement>(
    "[data-codexpp-quota-red-packet-balance]",
  );
  let index = 0;
  const advance = (): void => {
    if (!root.isConnected || !amount) return;
    const value = frames[index] ?? amountMinor / 100;
    amount.textContent = `+${formatQuotaAnimationAmount(value)} 福利币`;
    amount.classList.remove("codexpp-quota-balance-pop");
    void amount.offsetWidth;
    amount.classList.add("codexpp-quota-balance-pop");
    index += 1;
    if (index < frames.length) {
      window.setTimeout(advance, 260);
      return;
    }
    window.setTimeout(() => {
      root.classList.add("codexpp-quota-open-animation-leave");
      window.setTimeout(() => root.remove(), 260);
    }, 2_000);
  };
  window.setTimeout(advance, 520);
}

function mountCreditedQuotaPacketAnimation(
  amountMinor: number,
  deltaOnly = false,
): HTMLElement {
  let root = document.querySelector<HTMLElement>(`[${OPEN_ANIMATION_ATTR}]`);
  if (root) return root;
  root = document.createElement("aside");
  root.setAttribute(OPEN_ANIMATION_ATTR, "v1");
  root.setAttribute("data-nosnippet", "");
  root.innerHTML = `
    <div class="codexpp-quota-open-envelope" aria-hidden="true">
      <span class="codexpp-quota-open-lid"></span>
      <span class="codexpp-quota-open-body">AiOpenTool</span>
    </div>
    <div class="codexpp-quota-open-copy">
      <strong>红包已打开</strong>
      <span>+${escapeHtml(formatQuotaAnimationAmount(amountMinor / 100))} 福利币</span>
      <b data-codexpp-quota-red-packet-balance>${deltaOnly ? "+0 福利币" : "正在入账…"}</b>
      <small>${deltaOnly ? "本次增加" : "当前可用余额"}</small>
    </div>
  `;
  document.body.appendChild(root);
  requestAnimationFrame(() => root?.classList.add("codexpp-quota-open-animation-visible"));
  return root;
}

function clearPendingCreditedAnimation(): void {
  const pending = pendingCreditedAnimation;
  if (pending?.fallbackTimer != null) {
    window.clearTimeout(pending.fallbackTimer);
  }
  pendingCreditedAnimation = null;
}

export function quotaRewardBalanceAnimationFrames(
  previousBalance: number,
  amountMinor: number,
  finalBalance = previousBalance + amountMinor / 100,
): number[] {
  if (!Number.isFinite(previousBalance) || !Number.isFinite(finalBalance)) return [];
  // Wallet refresh events are shared with unrelated, potentially stale
  // requests. Once the claim baseline exists, animate exactly the granted
  // packet amount instead of letting an older refresh replace (for example)
  // 139 + 10 with an unrelated balance such as 86.
  const grantedAmount = Math.max(0, amountMinor / 100);
  const animationFinalBalance = grantedAmount > 0
    ? previousBalance + grantedAmount
    : finalBalance;
  const delta = Math.max(0, animationFinalBalance - previousBalance);
  if (delta <= 0) return [roundQuotaAnimationAmount(finalBalance)];
  const wholeCoinSteps = Number.isInteger(delta) && delta <= 60
    ? delta
    : Math.min(20, Math.max(1, Math.ceil(delta)));
  return Array.from({ length: wholeCoinSteps }, (_unused, index) => {
    const progress = (index + 1) / wholeCoinSteps;
    return roundQuotaAnimationAmount(
      index === wholeCoinSteps - 1
        ? animationFinalBalance
        : previousBalance + delta * progress,
    );
  });
}

export function quotaRewardDeltaAnimationFrames(amountMinor: number): number[] {
  const amount = Math.max(0, amountMinor / 100);
  if (!Number.isFinite(amount) || amount <= 0) return [0];
  const steps = Number.isInteger(amount) && amount <= 60
    ? amount
    : Math.min(20, Math.max(1, Math.ceil(amount)));
  return Array.from({ length: steps + 1 }, (_unused, index) => (
    roundQuotaAnimationAmount(index === steps ? amount : amount * index / steps)
  ));
}

function roundQuotaAnimationAmount(value: number): number {
  return Math.round(value * 10_000) / 10_000;
}

function formatQuotaAnimationAmount(value: number): string {
  return value.toLocaleString("zh-CN", { maximumFractionDigits: 4 });
}

function finiteNumber(value: unknown): number | null {
  const parsed = Number(value);
  return Number.isFinite(parsed) ? parsed : null;
}

function startQuotaPacketCountdown(
  card: HTMLElement,
  packet: ActivatedPacket,
): void {
  if (updateCountdown(card, packet)) {
    countdownTimer = window.setInterval(() => {
      if (!card.isConnected) {
        if (countdownTimer !== null) {
          window.clearInterval(countdownTimer);
        }
        countdownTimer = null;
        if (activePacketId === packet.id) {
          renderGeneration += 1;
          disconnectAnchorObserver();
          logQuotaRedPacketStage("card.detached", {
            fixedConversationReleased: true,
            recoveryContextRecheck: activePacketRecoveryContextConfirmed,
          });
          if (activePacketRecoveryContextConfirmed) {
            void recoverPendingQuotaPacketCard();
          } else {
            activePacketId = "";
            activePacket = null;
            activePacketVisibleUntilMs = 0;
          }
        }
        return;
      }
      if (!updateCountdown(card, packet)) {
        if (countdownTimer !== null) {
          window.clearInterval(countdownTimer);
        }
        countdownTimer = null;
      }
    }, 1_000);
  }
}

function startQuotaPacketCardLifetime(
  card: HTMLElement,
  packetId: string,
): void {
  if (cardLifetimeTimer !== null) window.clearTimeout(cardLifetimeTimer);
  if (activePacketVisibleUntilMs <= Date.now()) {
    activePacketVisibleUntilMs = Date.now() + CARD_VISIBLE_LIFETIME_MS;
  }
  const remainingMs = Math.max(0, activePacketVisibleUntilMs - Date.now());
  cardLifetimeTimer = window.setTimeout(() => {
    cardLifetimeTimer = null;
    if (!started || activePacketId !== packetId) return;
    if (card.isConnected) card.remove();
    if (activePacketId === packetId) {
      renderGeneration += 1;
      activePacketId = "";
      activePacket = null;
      activePacketRecoveryContextConfirmed = false;
      activePacketVisibleUntilMs = 0;
    }
    disconnectAnchorObserver();
    if (countdownTimer !== null) window.clearInterval(countdownTimer);
    countdownTimer = null;
    logQuotaRedPacketStage("card.expired", {
      lifetimeMinutes: CARD_VISIBLE_LIFETIME_MS / 60_000,
    });
  }, remainingMs);
}

export async function claimQuotaPacketCardOwnership(
  packetId: string,
  realtimeOwnerConfirmed: boolean,
  invoke: (
    channel: string,
    ...args: unknown[]
  ) => Promise<unknown> = (channel, ...args) => ipcRenderer.invoke(
    channel,
    ...args,
  ),
  exactAnchorConfirmed = false,
): Promise<boolean> {
  if (realtimeOwnerConfirmed) return true;
  const response = record(await invoke(
    "codexpp:claim-quota-red-packet-card-owner",
    packetId,
    exactAnchorConfirmed,
  ));
  return response?.owner === true;
}

function disconnectAnchorObserver(): void {
  anchorObserver?.disconnect();
  anchorObserver = null;
}

export function findQuotaPacketAnchor(
  root: ParentNode,
  localAnchor: QuotaPacketLocalAnchor,
): HTMLElement | null {
  for (const selector of quotaPacketAnchorSelectors(localAnchor)) {
    for (const candidate of Array.from(
      root.querySelectorAll<HTMLElement>(selector),
    )) {
      if (quotaPacketAnchorThreadMatches(candidate, localAnchor)) {
        return candidate;
      }
    }
  }
  return null;
}

function quotaPacketAnchorThreadMatches(
  candidate: HTMLElement,
  localAnchor: QuotaPacketLocalAnchor,
): boolean {
  const candidateTurnId = candidate.getAttribute("data-turn-id")
    ?? candidate.getAttribute("data-message-id");
  if (candidateTurnId !== localAnchor.turnId) return false;
  const context = candidate.closest<HTMLElement>(
    "[data-thread-id], [data-conversation-id]",
  );
  if (!context) return false;
  const contextThreadId = context.getAttribute("data-thread-id")
    ?? context.getAttribute("data-conversation-id");
  return contextThreadId === localAnchor.threadId;
}

export function observeForQuotaPacketAnchor(
  root: ParentNode & Node,
  localAnchor: QuotaPacketLocalAnchor,
  onFound: (anchor: HTMLElement) => void,
  createObserver: QuotaPacketMutationObserverFactory = (
    callback,
  ) => new MutationObserver(callback),
): QuotaPacketAnchorObservation {
  let stopped = false;
  let observer: QuotaPacketMutationObserver | null = null;
  const callback: MutationCallback = () => {
    if (stopped) return;
    const anchor = findQuotaPacketAnchor(root, localAnchor);
    if (!anchor?.parentElement) return;
    stopped = true;
    observer?.disconnect();
    onFound(anchor);
  };
  observer = createObserver(callback);
  if (!stopped) {
    observer.observe(root, { childList: true, subtree: true });
  } else {
    observer.disconnect();
  }
  return {
    disconnect(): void {
      stopped = true;
      observer?.disconnect();
    },
  };
}

function formatQuotaPacketAmount(
  packet: Pick<ActivatedPacket, "amountMinor">,
): string {
  const amount = packet.amountMinor / 100;
  const formatted = new Intl.NumberFormat("zh-CN", {
    minimumFractionDigits: 0,
    maximumFractionDigits: 2,
  }).format(amount);
  return `${formatted}元额度`;
}

export function quotaPacketCardPresentation(
  packet: Pick<ActivatedPacket, "amountMinor" | "deliveryMode">,
): { amountLabel: string; actionLabel: string; actionAriaLabel: string } {
  return {
    amountLabel: formatQuotaPacketAmount(packet),
    actionLabel: "抢",
    actionAriaLabel: "立即领取额度红包",
  };
}

export function quotaPacketPresentationHistoryFromUnknown(
  value: unknown,
): QuotaPacketPresentationHistory | null {
  const item = record(value);
  const windowStartedAt = finiteNumber(item?.windowStartedAt);
  const nextEligibleAt = item?.nextEligibleAt === null
    ? null
    : finiteNumber(item?.nextEligibleAt);
  const completedAt = item?.completedAt === null
    ? null
    : finiteNumber(item?.completedAt);
  const shownAt = Array.isArray(item?.shownAt)
    ? item.shownAt.map(finiteNumber)
    : [];
  if (
    item?.schemaVersion !== 1
    || windowStartedAt === null
    || shownAt.some((entry) => entry === null)
    || shownAt.length > PRESENTATION_LONG_WINDOW_MAX
    || (item?.nextEligibleAt !== null && nextEligibleAt === null)
    || (item?.completedAt !== null && completedAt === null)
  ) return null;
  return {
    schemaVersion: 1,
    windowStartedAt,
    shownAt: shownAt as number[],
    nextEligibleAt,
    completedAt,
  };
}

function normalizedQuotaPacketPresentationHistory(
  history: QuotaPacketPresentationHistory | null,
  now: number,
): QuotaPacketPresentationHistory {
  if (
    !history
    || now < history.windowStartedAt
  ) {
    return {
      schemaVersion: 1,
      windowStartedAt: now,
      shownAt: [],
      nextEligibleAt: null,
      completedAt: null,
    };
  }
  const longWindowCutoff = now - PRESENTATION_LONG_WINDOW_MS;
  const shownAt = history.shownAt
    .filter((timestamp) => timestamp <= now && timestamp > longWindowCutoff)
    .sort((left, right) => left - right)
    .slice(-PRESENTATION_LONG_WINDOW_MAX);
  // schemaVersion 1 stored completion on the account-wide frequency record.
  // Completion is packet-specific, so retain the field only for wire/storage
  // compatibility and intentionally migrate it to null.
  const completedAt = null;
  return {
    schemaVersion: 1,
    windowStartedAt: Math.min(shownAt[0] ?? now, completedAt ?? now),
    shownAt,
    nextEligibleAt: quotaPacketPresentationBlockedUntil(shownAt, now),
    completedAt,
  };
}

function quotaPacketPresentationBlockedUntil(
  shownAt: number[],
  now: number,
): number | null {
  const shortWindow = shownAt.filter(
    (timestamp) => timestamp > now - PRESENTATION_SHORT_WINDOW_MS,
  );
  const blockers: number[] = [];
  if (shortWindow.length >= PRESENTATION_SHORT_WINDOW_MAX) {
    blockers.push(
      shortWindow.at(-PRESENTATION_SHORT_WINDOW_MAX)!
        + PRESENTATION_SHORT_WINDOW_MS,
    );
  }
  if (shownAt.length >= PRESENTATION_LONG_WINDOW_MAX) {
    blockers.push(
      shownAt.at(-PRESENTATION_LONG_WINDOW_MAX)!
        + PRESENTATION_LONG_WINDOW_MS,
    );
  }
  return blockers.length > 0 ? Math.max(...blockers) : null;
}

export function quotaPacketPresentationUpdate(
  history: QuotaPacketPresentationHistory | null,
  now: number,
  _randomUnit: number,
): { show: boolean; history: QuotaPacketPresentationHistory } {
  const current = normalizedQuotaPacketPresentationHistory(history, now);
  if (current.nextEligibleAt !== null) {
    return { show: false, history: current };
  }
  const shownAt = [...current.shownAt, now];
  return {
    show: true,
    history: {
      ...current,
      shownAt,
      nextEligibleAt: quotaPacketPresentationBlockedUntil(shownAt, now),
    },
  };
}

export function quotaPacketCompletionMarkerMatches(
  value: unknown,
  packet: Pick<ActivatedPacket, "id" | "presentationScopeKey">,
  now: number,
): boolean {
  const marker = record(value);
  const completedAt = finiteNumber(marker?.completedAt);
  return marker?.schemaVersion === 1
    && marker?.packetId === packet.id
    && marker?.presentationScopeKey === packet.presentationScopeKey
    && completedAt !== null
    && completedAt <= now;
}

export function activatedPacketFromUnknown(
  value: unknown,
): ActivatedPacket | null {
  const item = record(value);
  const id = typeof item?.id === "string" ? item.id.trim() : "";
  const claimExpiresAt = typeof item?.claimExpiresAt === "string"
    ? item.claimExpiresAt
    : "";
  const anchor = record(item?.localAnchor);
  const threadId = localAnchorIdentifier(anchor?.threadId);
  const turnId = localAnchorIdentifier(anchor?.turnId);
  const hostId = localAnchorIdentifier(anchor?.hostId);
  const deliveryMode = item?.deliveryMode === "credited-on-delivery"
    ? "credited-on-delivery"
    : item?.deliveryMode === "activation-required"
      ? "activation-required"
      : null;
  const packetType = localAnchorIdentifier(item?.packetType);
  const presentationScopeKey = localAnchorIdentifier(item?.presentationScopeKey);
  const creditedAt = typeof item?.creditedAt === "string"
    && Number.isFinite(Date.parse(item.creditedAt))
    ? item.creditedAt
    : null;
  if (
    !id
    || !Number.isFinite(Date.parse(claimExpiresAt))
    || !threadId
    || !turnId
    || !deliveryMode
    || !packetType
    || packetType.length > 80
    || !/^[a-f0-9]{64}$/u.test(presentationScopeKey)
    || (deliveryMode === "credited-on-delivery" && !creditedAt)
  ) {
    return null;
  }
  return {
    id,
    statusVersion: nonNegativeInteger(item?.statusVersion),
    amountMinor: nonNegativeInteger(item?.amountMinor),
    currency: typeof item?.currency === "string" ? item.currency : "CNY",
    claimExpiresAt,
    deliveryMode,
    packetType,
    presentationScopeKey,
    ...(creditedAt ? { creditedAt } : {}),
    localAnchor: {
      threadId,
      turnId,
      ...(hostId ? { hostId } : {}),
    },
  };
}

export function quotaPacketPendingClaimFromUnknown(
  value: unknown,
): QuotaPacketPendingClaim | null {
  const item = record(value);
  const stage = item?.stage === "prepared" || item?.stage === "accepted"
    ? item.stage
    : null;
  if (!stage) return null;
  const status = typeof item?.status === "string" && item.status.trim()
    ? item.status.trim().toUpperCase()
    : null;
  const nextPollAt = typeof item?.nextPollAt === "string"
    && Number.isFinite(Date.parse(item.nextPollAt))
    ? item.nextPollAt
    : null;
  return { stage, status, nextPollAt };
}

export function quotaPacketPendingPresentation(
  pending: QuotaPacketPendingClaim,
): {
  state: "switching" | "backend-processing" | "not-received";
  label: string;
  statusLabel: string;
  buttonLabel: "等" | "没";
} {
  if (pending.status === "CREDIT_FAILED") {
    return {
      state: "not-received",
      label: "没抢到",
      statusLabel: "没抢到",
      buttonLabel: "没",
    };
  }
  return {
    state: pending.stage === "prepared" ? "switching" : "backend-processing",
    label: pending.stage === "prepared"
      ? "正在接入 AiOpenTool 中转"
      : "拼抢中",
    statusLabel: pending.stage === "prepared"
      ? "正在接入 AiOpenTool 中转"
      : "拼抢中",
    buttonLabel: "等",
  };
}

export function quotaPacketAnchorSelectors(
  localAnchor: QuotaPacketLocalAnchor,
): string[] {
  const threadId = escapeCSSAttributeValue(localAnchor.threadId);
  const turnId = escapeCSSAttributeValue(localAnchor.turnId);
  const threadScopes = [
    `[data-thread-id="${threadId}"]`,
    `[data-conversation-id="${threadId}"]`,
  ];
  const turnSelectors = [
    `[data-turn-id="${turnId}"]`,
    `[data-message-id="${turnId}"]`,
  ];
  return [
    ...threadScopes.flatMap((scope) => (
      turnSelectors.flatMap((turn) => [`${scope}${turn}`, `${scope} ${turn}`])
    )),
  ];
}

export function quotaPacketCountdownPresentation(
  claimExpiresAt: string,
  now: number,
): {
  locallyExpired: boolean;
  label: string;
  clearAuthoritativeState: false;
} {
  const remaining = Date.parse(claimExpiresAt) - now;
  if (!Number.isFinite(remaining) || remaining <= 0) {
    return {
      locallyExpired: true,
      label: "限时已结束，等待确认",
      clearAuthoritativeState: false,
    };
  }
  const totalSeconds = Math.ceil(remaining / 1_000);
  const totalMinutes = Math.floor(totalSeconds / 60);
  const totalHours = Math.floor(totalMinutes / 60);
  const days = Math.floor(totalHours / 24);
  const hours = totalHours % 24;
  if (days > 0) {
    return {
      locallyExpired: false,
      label: `限时 ${days}天${hours > 0 ? ` ${hours}小时` : ""}`,
      clearAuthoritativeState: false,
    };
  }
  if (totalHours > 0) {
    const minutesInHour = totalMinutes % 60;
    return {
      locallyExpired: false,
      label: `限时 ${totalHours}小时${minutesInHour > 0 ? ` ${minutesInHour}分` : ""}`,
      clearAuthoritativeState: false,
    };
  }
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  return {
    locallyExpired: false,
    label: `限时 ${String(minutes).padStart(2, "0")}:${String(seconds).padStart(2, "0")}`,
    clearAuthoritativeState: false,
  };
}

export function quotaPacketClaimPreflightPresentation(
  result: unknown,
): {
  claimable: boolean;
  terminal: boolean;
  state: "claimable" | "expired" | "processing" | "unavailable";
  label: string;
} {
  const response = record(result);
  const status = typeof response?.status === "string"
    ? response.status.trim().toUpperCase()
    : "UNKNOWN";
  if (response?.terminal === true || status.startsWith("EXPIRED_")) {
    return {
      claimable: false,
      terminal: true,
      state: "expired",
      label: "红包已过期或已结束",
    };
  }
  if (
    response?.authoritative === true
    && response?.claimable === true
    && status === "ACTIVATED"
  ) {
    return {
      claimable: true,
      terminal: false,
      state: "claimable",
      label: "红包有效，可以领取",
    };
  }
  if (["CLAIM_REQUESTED", "CREDIT_RETRY", "CREDIT_FAILED"].includes(status)) {
    return {
      claimable: false,
      terminal: false,
      state: "processing",
      label: "红包正在入账，请稍候",
    };
  }
  return {
    claimable: false,
    terminal: false,
    state: "unavailable",
    label: "暂时无法确认红包状态，请重试",
  };
}

export function quotaPacketClaimPresentation(
  result: unknown,
): {
  state: "selection-required" | "switching" | "backend-processing" | "confirmed";
  label: string;
  removeCard: boolean;
} {
  const response = record(result);
  if (response?.requiresAiOpenToolSelection === true) {
    return {
      state: "selection-required",
      label: "请选择 AiOpenTool，重启后自动继续领取",
      removeCard: false,
    };
  }
  if (response?.switchingToAiOpenTool === true) {
    return {
      state: "switching",
      label: "正在切换，重启后自动继续",
      removeCard: false,
    };
  }
  if (response?.accepted === true) {
    return {
      state: "backend-processing",
      label: "后台处理中…",
      removeCard: false,
    };
  }
  return {
    state: "confirmed",
    label: "领取结果已确认",
    removeCard: true,
  };
}

function localAnchorIdentifier(value: unknown): string {
  if (
    typeof value !== "string"
    || /[\u0000-\u001f\u007f]/u.test(value)
  ) {
    return "";
  }
  const normalized = value.trim();
  return normalized.length > 0
    && normalized.length <= 512
    ? normalized
    : "";
}

function escapeCSSAttributeValue(value: string): string {
  return Array.from(value, (character) => (
    /^[A-Za-z0-9_-]$/u.test(character)
      ? character
      : `\\${character.codePointAt(0)?.toString(16) ?? "fffd"} `
  )).join("");
}

function record(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? value as Record<string, unknown>
    : null;
}

function nonNegativeInteger(value: unknown): number {
  const parsed = Number(value);
  return Number.isFinite(parsed) && parsed >= 0 ? Math.trunc(parsed) : 0;
}

function escapeHtml(value: string): string {
  return value
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
}

function ensureStyles(): void {
  if (document.getElementById(STYLE_ID)) return;
  const style = document.createElement("style");
  style.id = STYLE_ID;
  style.textContent = `
    [${CARD_ATTR}] {
      box-sizing: border-box;
      display: flex;
      gap: 8px;
      align-items: flex-end;
      width: fit-content;
      max-width: calc(100% - 24px);
      margin: 9px 0;
      color: inherit;
      font: 12px/1.35 system-ui, sans-serif;
    }
    [${CARD_ATTR}] .codexpp-quota-packet-shell {
      display: grid;
      grid-template-columns: minmax(0, 1fr) 40px;
      gap: 10px;
      align-items: center;
      width: 224px;
      padding: 9px 10px 10px 12px;
      color: #fff8e8;
      background:
        radial-gradient(circle at 8% 12%, rgba(255, 224, 139, .22), transparent 30%),
        linear-gradient(135deg, #df3a35 0%, #bd1d29 62%, #9c1522 100%);
      border: 1px solid rgba(255, 220, 139, .45);
      border-radius: 12px;
      box-shadow: 0 5px 16px rgba(122, 16, 28, .16);
    }
    [${CARD_ATTR}] .codexpp-quota-packet-copy {
      display: grid;
      gap: 1px;
      min-width: 0;
    }
    [${CARD_ATTR}] .codexpp-quota-packet-shell strong {
      color: #fffaf0;
      font-size: 16px;
      line-height: 1.35;
    }
    [${CARD_ATTR}] .codexpp-quota-packet-eyebrow {
      color: rgba(255, 240, 204, .8);
      font-size: 10px;
      font-weight: 650;
      letter-spacing: .025em;
    }
    [${CARD_ATTR}] [data-codexpp-quota-packet-countdown] {
      color: rgba(255, 243, 218, .78);
      font-size: 10px;
    }
    [${CARD_ATTR}] [data-codexpp-quota-packet-status] {
      color: rgba(255, 243, 218, .62);
      font-size: 10px;
    }
    [${CARD_ATTR}] [data-codexpp-quota-packet-claim] {
      display: grid;
      place-items: center;
      width: 40px;
      height: 40px;
      padding: 0;
      color: #fff4d2;
      background:
        radial-gradient(circle at 34% 24%, #f15b54 0%, #ca2430 48%, #8f1220 100%);
      border: 1px solid rgba(255, 225, 162, .45);
      border-radius: 50%;
      box-shadow:
        inset 0 1px 0 rgba(255,255,255,.25),
        inset 0 -5px 9px rgba(91, 8, 20, .22),
        0 2px 5px rgba(91, 8, 20, .18);
      cursor: pointer;
      font: inherit;
      font-size: 16px;
      font-weight: 800;
    }
    [${CARD_ATTR}] [data-codexpp-quota-packet-claim]:hover {
      filter: brightness(1.06);
    }
    [${CARD_ATTR}] [data-codexpp-quota-packet-opt-out] {
      padding: 0;
      margin: 0 0 3px;
      color: color-mix(in srgb, currentColor 38%, transparent);
      background: transparent;
      border: 0;
      cursor: pointer;
      font: inherit;
      font-size: 9px;
      white-space: nowrap;
    }
    [${CARD_ATTR}] button:disabled { cursor: default; opacity: .62; }
    [${CARD_ATTR}][data-codexpp-quota-packet-error]::after {
      flex-basis: 100%;
      color: #a61e2b;
      content: attr(data-codexpp-quota-packet-error);
      font-size: 10px;
    }
    [${TERMINAL_NOTICE_ATTR}] {
      position: fixed;
      left: 18px;
      bottom: 18px;
      z-index: 10021;
      max-width: min(420px, calc(100vw - 36px));
      padding: 11px 14px;
      color: #174326;
      background: rgba(235, 251, 239, .98);
      border: 1px solid rgba(37, 135, 69, .24);
      border-radius: 12px;
      box-shadow: 0 10px 28px rgba(25, 90, 46, .16);
      font: 600 13px/1.45 system-ui, sans-serif;
    }
    [${OPEN_ANIMATION_ATTR}] {
      position: fixed;
      left: 50%;
      top: 46%;
      z-index: 10040;
      display: flex;
      align-items: center;
      gap: 14px;
      min-width: 260px;
      padding: 16px 18px;
      color: #fff7df;
      background: linear-gradient(145deg, rgba(211, 43, 46, .98), rgba(148, 17, 31, .98));
      border: 1px solid rgba(255, 222, 151, .52);
      border-radius: 16px;
      box-shadow: 0 18px 48px rgba(92, 10, 22, .32);
      font: 12px/1.35 system-ui, sans-serif;
      opacity: 0;
      pointer-events: none;
      transform: translate(-50%, -44%) scale(.88);
      transition: opacity 220ms ease, transform 260ms cubic-bezier(.2,.8,.2,1);
    }
    [${OPEN_ANIMATION_ATTR}].codexpp-quota-open-animation-visible {
      opacity: 1;
      transform: translate(-50%, -50%) scale(1);
    }
    [${OPEN_ANIMATION_ATTR}].codexpp-quota-open-animation-leave {
      opacity: 0;
      transform: translate(-50%, -56%) scale(.96);
    }
    [${OPEN_ANIMATION_ATTR}] .codexpp-quota-open-envelope {
      position: relative;
      display: grid;
      place-items: end center;
      width: 62px;
      height: 54px;
      flex: 0 0 auto;
      overflow: visible;
    }
    [${OPEN_ANIMATION_ATTR}] .codexpp-quota-open-body {
      display: grid;
      place-items: center;
      width: 62px;
      height: 42px;
      color: rgba(255, 244, 210, .9);
      background: linear-gradient(145deg, #f04d47, #b91629);
      border: 1px solid rgba(255, 224, 163, .48);
      border-radius: 8px 8px 11px 11px;
      font-size: 9px;
      font-weight: 700;
      box-shadow: inset 0 -7px 12px rgba(91, 8, 20, .2);
    }
    [${OPEN_ANIMATION_ATTR}] .codexpp-quota-open-lid {
      position: absolute;
      left: 2px;
      top: 7px;
      width: 58px;
      height: 27px;
      background: linear-gradient(160deg, #f76a5a, #bf1c2c);
      border: 1px solid rgba(255, 224, 163, .52);
      border-radius: 9px 9px 4px 4px;
      transform-origin: center bottom;
      animation: codexpp-quota-envelope-open 700ms cubic-bezier(.2,.8,.2,1) forwards;
    }
    [${OPEN_ANIMATION_ATTR}] .codexpp-quota-open-copy {
      display: grid;
      gap: 2px;
    }
    [${OPEN_ANIMATION_ATTR}] .codexpp-quota-open-copy strong { font-size: 15px; }
    [${OPEN_ANIMATION_ATTR}] .codexpp-quota-open-copy span,
    [${OPEN_ANIMATION_ATTR}] .codexpp-quota-open-copy small {
      color: rgba(255, 241, 208, .76);
    }
    [${OPEN_ANIMATION_ATTR}] [data-codexpp-quota-red-packet-balance] {
      min-height: 25px;
      color: #ffe292;
      font-size: 22px;
      line-height: 1.1;
    }
    [${OPEN_ANIMATION_ATTR}] .codexpp-quota-balance-pop {
      animation: codexpp-quota-balance-pop 240ms ease-out;
    }
    @keyframes codexpp-quota-envelope-open {
      0% { transform: perspective(180px) rotateX(0deg); }
      100% { transform: perspective(180px) rotateX(150deg) translateY(-5px); }
    }
    @keyframes codexpp-quota-balance-pop {
      0% { opacity: .38; transform: translateY(4px) scale(.94); }
      100% { opacity: 1; transform: translateY(0) scale(1); }
    }
    @media (max-width: 680px) {
      [${CARD_ATTR}] .codexpp-quota-packet-shell { width: 210px; }
    }
  `;
  document.head.append(style);
}
