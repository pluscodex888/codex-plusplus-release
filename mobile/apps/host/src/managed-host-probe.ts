import { createHash } from 'node:crypto';
import { readFileSync, realpathSync } from 'node:fs';

declare const __MOBILECODEX_SOURCE_REVISION__: string | undefined;

const SHA256 = /^[0-9a-f]{64}$/;
const GIT_REVISION = /^(?!0{40}$)[0-9a-f]{40}$/;

export const MANAGED_HOST_PROBE_ARGUMENT = '--codexpp-managed-host-chain-probe';
export const MANAGED_HOST_PRODUCTION_READINESS_ARGUMENT =
  '--codexpp-managed-host-production-readiness';
export const MANAGED_HOST_ARTIFACT_SHA256_ARGUMENT = '--host-artifact-sha256';

export const MANAGED_HOST_CONTRACTS_V1 = Object.freeze({
  terminalRoutePipe: 'terminal-route-v1',
  desktopRuntimeIpc: 'desktop-runtime-ipc/v1',
  answerAuthorizationIpc: 'answer-authorization-ipc/v1',
  desktopRuntimeControl: 'desktop-runtime-control/v1',
  mobileNetworkEnvelope: 1,
} as const);

/** Evidence-backed capabilities implemented by the managed Host artifact. */
export const MANAGED_HOST_CAPABILITIES_V1 = Object.freeze({
  terminalIpcBootstrap: true,
  answerAuthorizationInjection: true,
  routePipeOpaquePassthrough: true,
  desktopRuntimeTypedFacade: true,
  desktopRuntimeCommandResultQuery: true,
  desktopRuntimeCommandResultScopeIsolation: true,
  outboundAttach: true,
  presenceHeartbeat: true,
  ticketRenewal: true,
  localPolicyFence: true,
  assetBridgeV1: true,
  threadGoalControlV1: true,
  scheduledTaskControlV1: true,
  persistentTurnQueueV1: true,
  threadReadCursorPaginationV1: true,
} as const);

export interface MobileCodexManagedHostProbeV1 {
  schemaVersion: 1;
  kind: 'mobilecodex-managed-host-probe';
  name: 'mobilecodex-host';
  version: string;
  sourceRevision: string;
  protocolVersion: 1;
  hostArtifactSha256: string;
  contracts: typeof MANAGED_HOST_CONTRACTS_V1;
  capabilities: typeof MANAGED_HOST_CAPABILITIES_V1;
}

export const MANAGED_HOST_PRODUCTION_REQUIRED_CAPABILITIES_V1 = Object.freeze([
  'answerAuthorizationInjection',
  'outboundAttach',
  'presenceHeartbeat',
  'ticketRenewal',
] as const);

export const MANAGED_HOST_PRODUCTION_BLOCKER_CONTRACTS_V1 = Object.freeze({
  answerAuthorizationInjection: Object.freeze({
    code: 'ANSWER_AUTHORIZATION_INJECTION_UNAVAILABLE',
    requiredContract: 'answer-authorization-ipc/v1',
  }),
  outboundAttach: Object.freeze({
    code: 'ANSWER_DESKTOP_TICKET_SOURCE_UNAVAILABLE',
    requiredContract: 'answer-terminal-control-desktop-ticket-source/v1',
  }),
  presenceHeartbeat: Object.freeze({
    code: 'DESKTOP_PRESENCE_HEARTBEAT_UNAVAILABLE',
    requiredContract: 'terminal-control-desktop-presence/v1',
  }),
  ticketRenewal: Object.freeze({
    code: 'DESKTOP_TICKET_RENEWAL_UNAVAILABLE',
    requiredContract: 'terminal-control-desktop-ticket-renewal/v1',
  }),
} as const);

export interface MobileCodexManagedHostProductionBlockerV1 {
  capability:
    (typeof MANAGED_HOST_PRODUCTION_REQUIRED_CAPABILITIES_V1)[number];
  code:
    (typeof MANAGED_HOST_PRODUCTION_BLOCKER_CONTRACTS_V1)[keyof
      typeof MANAGED_HOST_PRODUCTION_BLOCKER_CONTRACTS_V1]['code'];
  requiredContract:
    (typeof MANAGED_HOST_PRODUCTION_BLOCKER_CONTRACTS_V1)[keyof
      typeof MANAGED_HOST_PRODUCTION_BLOCKER_CONTRACTS_V1]['requiredContract'];
}

export interface MobileCodexManagedHostProductionReadinessV1 {
  schemaVersion: 1;
  kind: 'mobilecodex-managed-host-production-readiness';
  name: 'mobilecodex-host';
  version: string;
  sourceRevision: string;
  hostArtifactSha256: string;
  ready: boolean;
  requiredCapabilities:
    typeof MANAGED_HOST_PRODUCTION_REQUIRED_CAPABILITIES_V1;
  blockers: readonly MobileCodexManagedHostProductionBlockerV1[];
}

export interface CreateManagedHostProbeOptions {
  version: string;
  expectedHostArtifactSha256: string;
  artifactPath: string;
  sourceRevision?: string;
}

export function createManagedHostProductionReadinessV1(
  options: CreateManagedHostProbeOptions,
): MobileCodexManagedHostProductionReadinessV1 {
  const probe = createManagedHostProbeV1(options);
  const blockers = MANAGED_HOST_PRODUCTION_REQUIRED_CAPABILITIES_V1
    .filter(capability => !probe.capabilities[capability])
    .map(capability => ({
      capability,
      ...MANAGED_HOST_PRODUCTION_BLOCKER_CONTRACTS_V1[capability],
    }));
  return {
    schemaVersion: 1,
    kind: 'mobilecodex-managed-host-production-readiness',
    name: probe.name,
    version: probe.version,
    sourceRevision: probe.sourceRevision,
    hostArtifactSha256: probe.hostArtifactSha256,
    ready: blockers.length === 0,
    requiredCapabilities: MANAGED_HOST_PRODUCTION_REQUIRED_CAPABILITIES_V1,
    blockers,
  };
}

export function createManagedHostProbeV1(
  options: CreateManagedHostProbeOptions,
): MobileCodexManagedHostProbeV1 {
  if (!SHA256.test(options.expectedHostArtifactSha256)) {
    throw new Error('MANAGED_HOST_PROBE_HASH_INVALID');
  }
  const sourceRevision = options.sourceRevision ?? embeddedSourceRevision();
  if (!GIT_REVISION.test(sourceRevision)) {
    throw new Error('MANAGED_HOST_BUILD_METADATA_UNAVAILABLE');
  }
  const artifactPath = realpathSync(options.artifactPath);
  const actualSha256 = createHash('sha256')
    .update(readFileSync(artifactPath))
    .digest('hex');
  if (actualSha256 !== options.expectedHostArtifactSha256) {
    throw new Error('MANAGED_HOST_ARTIFACT_HASH_MISMATCH');
  }
  return {
    schemaVersion: 1,
    kind: 'mobilecodex-managed-host-probe',
    name: 'mobilecodex-host',
    version: options.version,
    sourceRevision,
    protocolVersion: 1,
    hostArtifactSha256: actualSha256,
    contracts: MANAGED_HOST_CONTRACTS_V1,
    capabilities: MANAGED_HOST_CAPABILITIES_V1,
  };
}

function embeddedSourceRevision(): string {
  return typeof __MOBILECODEX_SOURCE_REVISION__ === 'string'
    ? __MOBILECODEX_SOURCE_REVISION__
    : '';
}
