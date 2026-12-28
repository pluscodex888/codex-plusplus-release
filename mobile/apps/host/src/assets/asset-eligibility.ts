export const ASSET_BRIDGE_CAPABILITY_V1 = 'asset_bridge_v1';
export const ASSET_BRIDGE_RELEASE_VERSION_V1 = '1.7.1';
export const ASSET_BRIDGE_EXACT_FINGERPRINT_V1 = 'chatgpt-26.730.8199';

export interface HostAssetBridgeEligibilityV1 {
  enabled: boolean;
  reason: string;
}

export function evaluateHostAssetBridgeEligibilityV1(value: unknown): HostAssetBridgeEligibilityV1 {
  const root = record(value);
  const gate = record(root.assetBridge);
  if (gate.mobileControlEnabled !== true) return disabled('mobile-control-disabled');
  if (gate.mobileControlOnline !== true) return disabled('mobile-control-offline');
  if (gate.hostReady !== true || gate.runtimeReady !== true) return disabled('endpoint-not-ready');
  for (const field of ['mobileCapabilities', 'hostCapabilities', 'runtimeCapabilities']) {
    if (!Array.isArray(gate[field]) || !gate[field].includes(ASSET_BRIDGE_CAPABILITY_V1)) {
      return disabled('capability-not-negotiated');
    }
  }
  return { enabled: true, reason: 'eligible' };
}

function disabled(reason: string): HostAssetBridgeEligibilityV1 {
  return { enabled: false, reason };
}

function record(value: unknown): Record<string, any> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
    ? value as Record<string, any>
    : {};
}
