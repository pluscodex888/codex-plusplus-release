import { ipcRenderer } from "electron";

const LATENCY_CHANNEL = "codexpp:get-aiopentool-relay-latency";
const LATENCY_INVALIDATED_CHANNEL = "codexpp:aiopentool-relay-latency-invalidated";
const LATENCY_ATTRIBUTE = "data-codexpp-aiopentool-relay-latency";
const REFRESH_INTERVAL_MS = 2_500;

type RelayLatencyViewSnapshot = {
  active: boolean;
  available: boolean;
  oneWayMs: number | null;
  routeMode: "direct" | null;
  connectionGeneration: number | null;
  fingerprintId: string | null;
	contract: "aiopentool-relay-latency-anchor/v1" | null;
	anchor: "main-window-cache-panel-below" | null;
	layoutFingerprint: string | null;
	rttMicroseconds: number | null;
	oneWayMicroseconds: number | null;
	sampleObservedAtMs: number | null;
	sidecarPid: number | null;
	sidecarPath: string | null;
	sidecarSha256: string | null;
};

const INACTIVE_SNAPSHOT: RelayLatencyViewSnapshot = {
  active: false,
  available: false,
  oneWayMs: null,
  routeMode: null,
  connectionGeneration: null,
  fingerprintId: null,
	contract: null,
	anchor: null,
	layoutFingerprint: null,
	rttMicroseconds: null,
	oneWayMicroseconds: null,
	sampleObservedAtMs: null,
	sidecarPid: null,
	sidecarPath: null,
	sidecarSha256: null,
};

let refreshTimer: ReturnType<typeof setInterval> | null = null;
let refreshPending = false;
let lastRenderedFingerprint: string | null = null;
const onLatencyInvalidated = () => {
	document.querySelector<HTMLElement>(`[${LATENCY_ATTRIBUTE}]`)?.remove();
	lastRenderedFingerprint = null;
	void refreshAiOpenToolRelayLatencyIndicator();
};

export function startAiOpenToolRelayLatencyIndicator(): void {
  if (refreshTimer) return;
	ipcRenderer.on(LATENCY_INVALIDATED_CHANNEL, onLatencyInvalidated);
  void refreshAiOpenToolRelayLatencyIndicator();
  refreshTimer = setInterval(() => {
    void refreshAiOpenToolRelayLatencyIndicator();
  }, REFRESH_INTERVAL_MS);
}

export function stopAiOpenToolRelayLatencyIndicator(): void {
  if (refreshTimer) clearInterval(refreshTimer);
  refreshTimer = null;
	ipcRenderer.removeListener(LATENCY_INVALIDATED_CHANNEL, onLatencyInvalidated);
  document.querySelector<HTMLElement>(`[${LATENCY_ATTRIBUTE}]`)?.remove();
	lastRenderedFingerprint = null;
}

async function refreshAiOpenToolRelayLatencyIndicator(): Promise<void> {
  if (refreshPending) return;
  refreshPending = true;
  try {
    const value = await ipcRenderer.invoke(LATENCY_CHANNEL) as unknown;
    renderAiOpenToolRelayLatency(normalizeRelayLatencyViewSnapshot(value));
  } catch {
    // The renderer cannot infer the current trusted provider if IPC fails.
    // Fail closed by removing the indicator; main explicitly returns
    // active=true with no sample for the legitimate unavailable state.
    renderAiOpenToolRelayLatency(INACTIVE_SNAPSHOT);
  } finally {
    refreshPending = false;
  }
}

export function normalizeRelayLatencyViewSnapshot(value: unknown): RelayLatencyViewSnapshot {
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    return INACTIVE_SNAPSHOT;
  }
  const record = value as Record<string, unknown>;
  const active = record.active === true;
	if (!active) return INACTIVE_SNAPSHOT;
  const oneWayMs = typeof record.oneWayMs === "number" &&
    Number.isFinite(record.oneWayMs) && record.oneWayMs >= 0
    ? record.oneWayMs
    : null;
	const routeMode = record.routeMode === "direct"
		? record.routeMode
		: null;
	const connectionGeneration = Number.isSafeInteger(record.connectionGeneration) &&
		Number(record.connectionGeneration) >= 1
		? Number(record.connectionGeneration)
		: null;
	const fingerprintId = typeof record.fingerprintId === "string" &&
		record.fingerprintId.length >= 1 && record.fingerprintId.length <= 80
		? record.fingerprintId
		: null;
	const contract = record.contract === "aiopentool-relay-latency-anchor/v1" ? record.contract : null;
	const anchor = record.anchor === "main-window-cache-panel-below" ? record.anchor : null;
	const layoutFingerprint = typeof record.layoutFingerprint === "string" &&
		/^chatgpt-26\.[0-9]+\.[0-9]+-main-shell-v1$/.test(record.layoutFingerprint)
		? record.layoutFingerprint : null;
	if (
		fingerprintId === null || contract === null || anchor === null || layoutFingerprint === null
		|| layoutFingerprint !== `${fingerprintId}-main-shell-v1`
	) {
		return INACTIVE_SNAPSHOT;
	}
	const rttMicroseconds = Number.isSafeInteger(record.rttMicroseconds) && Number(record.rttMicroseconds) >= 0
		? Number(record.rttMicroseconds) : null;
	const oneWayMicroseconds = Number.isSafeInteger(record.oneWayMicroseconds) &&
		rttMicroseconds !== null && Number(record.oneWayMicroseconds) === Math.floor(rttMicroseconds / 2)
		? Number(record.oneWayMicroseconds) : null;
	const sampleObservedAtMs = Number.isSafeInteger(record.sampleObservedAtMs) && Number(record.sampleObservedAtMs) >= 1
		? Number(record.sampleObservedAtMs) : null;
	const sidecarPid = Number.isSafeInteger(record.sidecarPid) && Number(record.sidecarPid) >= 1
		? Number(record.sidecarPid) : null;
	const sidecarPath = typeof record.sidecarPath === "string" && record.sidecarPath.length <= 1_024
		? record.sidecarPath : null;
	const sidecarSha256 = typeof record.sidecarSha256 === "string" && /^[0-9a-f]{64}$/.test(record.sidecarSha256)
		? record.sidecarSha256 : null;
  return {
    active,
    available: record.available === true && oneWayMs !== null &&
		routeMode !== null && connectionGeneration !== null && rttMicroseconds !== null &&
		oneWayMicroseconds !== null && sampleObservedAtMs !== null && sidecarPid !== null &&
		sidecarPath !== null && fingerprintId !== null &&
		contract !== null && anchor !== null,
    oneWayMs,
		routeMode,
	connectionGeneration,
	fingerprintId,
	contract,
	anchor,
	layoutFingerprint,
	rttMicroseconds,
	oneWayMicroseconds,
	sampleObservedAtMs,
	sidecarPid,
	sidecarPath,
	sidecarSha256,
  };
}

function renderAiOpenToolRelayLatency(snapshot: RelayLatencyViewSnapshot): void {
  let indicator = document.querySelector<HTMLElement>(`[${LATENCY_ATTRIBUTE}]`);
  if (!snapshot.active) {
    indicator?.remove();
		lastRenderedFingerprint = null;
    return;
  }
	const renderFingerprint = [
		snapshot.available ? "available" : "unavailable",
		snapshot.oneWayMs === null ? "" : String(Math.round(snapshot.oneWayMs)),
		snapshot.routeMode ?? "",
		snapshot.connectionGeneration ?? "",
		snapshot.fingerprintId ?? "",
		snapshot.contract ?? "",
		snapshot.anchor ?? "",
		snapshot.layoutFingerprint ?? "",
		snapshot.rttMicroseconds ?? "",
		snapshot.oneWayMicroseconds ?? "",
		snapshot.sampleObservedAtMs ?? "",
		snapshot.sidecarPid ?? "",
	].join("|");
	if (indicator) positionAiOpenToolRelayLatencyIndicator(indicator);
	// Polling a stable sample must not rewrite the DOM every 2.5 seconds. Those
	// writes wake every full-document MutationObserver in the official shell.
	if (indicator && lastRenderedFingerprint === renderFingerprint) return;
  if (!indicator) {
    indicator = document.createElement("span");
    indicator.setAttribute(LATENCY_ATTRIBUTE, "");
    indicator.setAttribute("aria-live", "polite");
    indicator.title = "AiOpenTool 中转 WebSocket Ping/Pong 单程估算（RTT/2）";
    Object.assign(indicator.style, {
      position: "fixed",
      right: "max(14px, env(safe-area-inset-right))",
      top: "auto",
      bottom: "max(12px, env(safe-area-inset-bottom))",
      zIndex: "20",
      pointerEvents: "none",
      userSelect: "none",
      fontFamily: "var(--font-sans, system-ui, sans-serif)",
      fontSize: "11px",
      lineHeight: "14px",
      fontVariantNumeric: "tabular-nums",
      color: "var(--text-tertiary, rgba(128, 128, 128, 0.88))",
      display: "flex",
      flexDirection: "column",
      alignItems: "center",
      gap: "0",
      minWidth: "36px",
      padding: "2px 4px",
      textShadow: "0 1px 2px var(--background, rgba(0, 0, 0, 0.45))",
    });
    document.body.appendChild(indicator);
  }
  indicator.dataset.state = snapshot.available ? "available" : "unavailable";
	if (snapshot.fingerprintId) {
		indicator.setAttribute("data-codexpp-official-fingerprint-id", snapshot.fingerprintId);
	} else {
		indicator.removeAttribute("data-codexpp-official-fingerprint-id");
	}
	indicator.setAttribute("data-codexpp-relay-latency-contract", snapshot.contract!);
	indicator.setAttribute("data-codexpp-relay-latency-anchor", snapshot.anchor!);
	indicator.setAttribute("data-codexpp-relay-layout-fingerprint", snapshot.layoutFingerprint!);
	if (snapshot.available && snapshot.routeMode && snapshot.connectionGeneration !== null) {
		indicator.setAttribute("data-codexpp-relay-route-mode", snapshot.routeMode);
		indicator.setAttribute(
			"data-codexpp-relay-connection-generation",
			String(snapshot.connectionGeneration),
		);
		indicator.setAttribute("data-codexpp-relay-rtt-microseconds", String(snapshot.rttMicroseconds));
		indicator.setAttribute("data-codexpp-relay-one-way-microseconds", String(snapshot.oneWayMicroseconds));
		indicator.setAttribute("data-codexpp-relay-sample-observed-at-ms", String(snapshot.sampleObservedAtMs));
		indicator.setAttribute("data-codexpp-relay-sidecar-pid", String(snapshot.sidecarPid));
	} else {
		indicator.removeAttribute("data-codexpp-relay-route-mode");
		indicator.removeAttribute("data-codexpp-relay-connection-generation");
		indicator.removeAttribute("data-codexpp-relay-rtt-microseconds");
		indicator.removeAttribute("data-codexpp-relay-one-way-microseconds");
		indicator.removeAttribute("data-codexpp-relay-sample-observed-at-ms");
		indicator.removeAttribute("data-codexpp-relay-sidecar-pid");
	}
	lastRenderedFingerprint = renderFingerprint;
	const latencyText = snapshot.available && snapshot.oneWayMs !== null
		? `${Math.round(snapshot.oneWayMs)} ms`
		: "—";
	indicator.replaceChildren();
	const icon = document.createElement("span");
	icon.textContent = "⚡";
	icon.setAttribute("aria-hidden", "true");
	const value = document.createElement("span");
	value.textContent = latencyText;
	indicator.append(icon, value);
	indicator.setAttribute("aria-label", `延时 ${latencyText}`);
	positionAiOpenToolRelayLatencyIndicator(indicator);
}

function positionAiOpenToolRelayLatencyIndicator(indicator: HTMLElement): void {
	const win = document.defaultView;
	const cacheRoot = document.getElementById("codexpp-cache-hit-floating-panel-v1");
	const cacheHandle = cacheRoot?.querySelector<HTMLElement>(".ch-handle");
	const anchor = cacheHandle ?? cacheRoot;
	const rect = anchor?.getBoundingClientRect();
	if (!win || !rect || rect.height <= 0 || rect.bottom <= 0) {
		indicator.style.top = "auto";
		indicator.style.bottom = "max(12px, env(safe-area-inset-bottom))";
		return;
	}
	const bottomInset = 12;
	const desiredTop = Math.min(
		Math.max(bottomInset, rect.bottom + 8),
		Math.max(bottomInset, win.innerHeight - indicator.offsetHeight - bottomInset),
	);
	indicator.style.bottom = "auto";
	indicator.style.top = `${Math.round(desiredTop)}px`;
}
