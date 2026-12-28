import {
  OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS,
} from "../official-client-runtime-fingerprints";

export type NonOfficialBalanceSidebarLayout = "account-popover-menu-v1";

export function accountPopoverMaximumWidth(
  viewportWidth: number,
): number {
  const width = Number.isFinite(viewportWidth) ? Math.max(0, viewportWidth) : 0;
  // 26.803 widened the left account popover to roughly 500px. Keep the
  // detector bounded, but derive that bound from the renderer viewport so a
  // valid wide popover is not rejected by the former hard 460px ceiling.
  return Math.min(640, Math.max(460, width * 0.72));
}

const SUPPORTED_FINGERPRINT_IDS = new Set<string>(
  OFFICIAL_CLIENT_RUNTIME_FINGERPRINTS.map(fingerprint => fingerprint.id),
);

export function selectNonOfficialBalanceSidebarLayout(
  _fingerprintId: unknown,
): NonOfficialBalanceSidebarLayout {
  // This renderer-only account-menu placement is discovered from the live
  // DOM. Fingerprints remain diagnostic input, but must never hide the wallet
  // while runtime identity is still loading or a newer client is observed.
  return "account-popover-menu-v1";
}

export function nonOfficialBalanceSidebarSupportedFingerprintIds(): string[] {
  return [...SUPPORTED_FINGERPRINT_IDS].sort();
}
