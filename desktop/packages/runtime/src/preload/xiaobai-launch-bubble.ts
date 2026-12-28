import { ipcRenderer } from "electron";

const XIAOBAI_LAUNCH_BUBBLE_CHANNEL = "codexpp:xiaobai-launch-bubble";
const XIAOBAI_LAUNCH_BUBBLE_STYLE_ID = "codexpp-xiaobai-launch-bubble-style";
const XIAOBAI_LAUNCH_BUBBLE_HOST_ATTR = "data-codexpp-xiaobai-launch-bubble-host";

let subscribed = false;

export function subscribeXiaobaiLaunchBubble(): void {
  if (subscribed) return;
  subscribed = true;
  ipcRenderer.on(XIAOBAI_LAUNCH_BUBBLE_CHANNEL, (_event, payload: { message?: unknown; durationMs?: unknown } = {}) => {
    const message = typeof payload?.message === "string" && payload.message.trim()
      ? payload.message.trim()
      : "引导正在启动，请等待。";
    const durationMs = typeof payload?.durationMs === "number" && Number.isFinite(payload.durationMs)
      ? Math.max(1200, Math.trunc(payload.durationMs))
      : 5000;
    showXiaobaiLaunchBubble(message, durationMs);
  });
}

export function showXiaobaiLaunchBubble(message: string, durationMs = 5000): void {
  ensureXiaobaiLaunchBubbleStyles();
  const host = ensureXiaobaiLaunchBubbleHost();
  const bubble = document.createElement("div");
  bubble.className = "codexpp-xiaobai-launch-bubble";

  const dots = document.createElement("div");
  dots.className = "codexpp-xiaobai-launch-bubble-dots";
  for (let index = 0; index < 3; index += 1) {
    const dot = document.createElement("span");
    dot.style.animationDelay = `${index * 140}ms`;
    dots.appendChild(dot);
  }
  bubble.appendChild(dots);

  const text = document.createElement("div");
  text.className = "codexpp-xiaobai-launch-bubble-text";
  text.textContent = message;
  bubble.appendChild(text);

  host.appendChild(bubble);
  requestAnimationFrame(() => bubble.classList.add("is-visible"));

  window.setTimeout(() => {
    bubble.classList.remove("is-visible");
    window.setTimeout(() => {
      bubble.remove();
      if (host.childElementCount === 0) host.remove();
    }, 240);
  }, durationMs);
}

function ensureXiaobaiLaunchBubbleHost(): HTMLElement {
  let host = document.querySelector<HTMLElement>(`[${XIAOBAI_LAUNCH_BUBBLE_HOST_ATTR}]`);
  if (host) return host;
  host = document.createElement("div");
  host.setAttribute(XIAOBAI_LAUNCH_BUBBLE_HOST_ATTR, "true");
  host.className = "codexpp-xiaobai-launch-bubble-host";
  document.body.appendChild(host);
  return host;
}

function ensureXiaobaiLaunchBubbleStyles(): void {
  if (document.getElementById(XIAOBAI_LAUNCH_BUBBLE_STYLE_ID)) return;
  const style = document.createElement("style");
  style.id = XIAOBAI_LAUNCH_BUBBLE_STYLE_ID;
  style.textContent = `
    .codexpp-xiaobai-launch-bubble-host {
      position: fixed;
      right: 20px;
      bottom: 20px;
      z-index: 10000;
      display: flex;
      flex-direction: column;
      align-items: flex-end;
      gap: 8px;
      pointer-events: none;
    }
    .codexpp-xiaobai-launch-bubble {
      min-width: 228px;
      max-width: min(420px, calc(100vw - 32px));
      display: flex;
      align-items: center;
      gap: 10px;
      padding: 11px 14px;
      border-radius: 14px;
      border: 1px solid rgba(37, 99, 235, 0.18);
      background: rgba(255, 255, 255, 0.96);
      color: #111827;
      box-shadow: 0 14px 38px rgba(15, 23, 42, 0.16);
      backdrop-filter: blur(10px);
      opacity: 0;
      transform: translateY(10px) scale(0.98);
      transition: opacity 200ms ease, transform 200ms ease;
    }
    .codexpp-xiaobai-launch-bubble.is-visible {
      opacity: 1;
      transform: translateY(0) scale(1);
    }
    .codexpp-xiaobai-launch-bubble-dots {
      display: inline-flex;
      align-items: center;
      gap: 4px;
      flex: 0 0 auto;
    }
    .codexpp-xiaobai-launch-bubble-dots span {
      width: 7px;
      height: 7px;
      border-radius: 999px;
      background: #2563eb;
      opacity: 0.28;
      animation: codexpp-xiaobai-launch-bubble-dot 900ms ease-in-out infinite;
    }
    .codexpp-xiaobai-launch-bubble-text {
      font-size: 13px;
      font-weight: 600;
      line-height: 1.45;
      letter-spacing: 0;
    }
    @keyframes codexpp-xiaobai-launch-bubble-dot {
      0%, 100% { opacity: 0.28; transform: translateY(0); }
      50% { opacity: 1; transform: translateY(-1px); }
    }
  `;
  document.head.appendChild(style);
}
