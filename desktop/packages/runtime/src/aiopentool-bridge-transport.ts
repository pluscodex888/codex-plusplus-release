import WebSocket from "ws";
export type AiOpenToolBridgeTransportMode = "direct";
export type AiOpenToolBridgeSidecarRoute = { route: "direct" };
export interface AiOpenToolBridgeTransport {
  readonly mode: AiOpenToolBridgeTransportMode;
  readonly sidecarRoute?: AiOpenToolBridgeSidecarRoute;
  fetch(input: URL, init?: RequestInit): Promise<Response>;
  createWebSocket(url: URL): WebSocket;
  close(): void;
}

// Keep authentication in the bridge client. Use only the host's native direct transport.
export function createDirectAiOpenToolBridgeTransport(): AiOpenToolBridgeTransport {
  return {
    mode: "direct",
    sidecarRoute: {route: "direct"},
    fetch: (url, init) => globalThis.fetch(url, init),
    createWebSocket: url => new WebSocket(url),
    close: () => undefined,
  };
}
