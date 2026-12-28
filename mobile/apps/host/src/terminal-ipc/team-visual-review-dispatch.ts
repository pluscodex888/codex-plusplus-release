import type { TeamVisualReviewAction } from '@codex-mobile/protocol';
import type { TerminalCapturedRouteV1, TerminalNetworkRouteContextV1 } from './terminal-route-registry.js';

/** A per-RPC deadline is deliberately distinct from the captured route lifetime.
 * A service may retain the route, but never retain this RPC's execution right. */
export interface TeamVisualReviewDispatchV1 {
  action: TeamVisualReviewAction;
  params: Readonly<Record<string, unknown>>;
  context: Readonly<TerminalNetworkRouteContextV1>;
  route: TerminalCapturedRouteV1;
  signal: AbortSignal;
  /** Host-owned negotiated private capability; never read from public params. */
  metadataReviewReady?: boolean;
  assertCurrent(): void;
  assertLifetime(): void;
  assertHostCurrent(): void;
}
export interface TeamVisualReviewServicePortV1 {
  dispatch(input: TeamVisualReviewDispatchV1): Promise<unknown>;
  close(): void;
}
