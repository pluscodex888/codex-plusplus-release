import * as fs from 'node:fs/promises';
import { appendFileSync, mkdirSync, renameSync, statSync, unlinkSync } from 'node:fs';
import * as path from 'node:path';
import { createHash } from 'node:crypto';
import { HostApp } from '../host-app.js';
import { JsonLinesTerminalControlAuditSink } from './audit-sink.js';
import { DesktopRuntimeIpcAdapter } from './desktop-runtime-ipc-adapter.js';
import type { PipeCapabilityV1 } from './pipe-auth.js';
import { ConcreteTerminalRouteEnvelopeCodecV1 } from './terminal-route-codec.js';
import { TerminalRoutePipeTransport } from './terminal-route-transport.js';
import type {
  TerminalIpcHostApp,
  TerminalIpcHostStartupPhaseV1,
  TerminalRuntimeEventTraceV1,
} from './terminal-ipc-host-app.js';
import {
  TerminalReadinessFileV1,
  type TerminalBootstrapPolicyV1,
} from './terminal-readiness.js';
import { AnswerAuthorizationIpcClient } from './answer-authorization-ipc-client.js';
import { HostTeamVisualOriginalPublisherV1 } from '../assets/team-visual-original-publisher.js';
import { HostTeamVisualReviewServiceV1 } from './team-visual-review-service.js';
import { HostTeamVisualDecisionServiceV1 } from './team-visual-decision-service.js';
import { AnswerTerminalControlLifecycle } from './answer-terminal-control-lifecycle.js';
import type { AnswerTerminalControlExchangeDiagnosticV1 } from './answer-terminal-control-lifecycle.js';
import {
  HostAssetAgentV1,
  type HostAssetPublishDiagnosticV1,
} from '../assets/asset-agent.js';

interface BootstrapPipeV1 {
  pipePath: string;
  generation: string;
  bootstrapSecretBase64Url: string;
}

interface TerminalBootstrapV1 {
  schemaVersion: 1;
  generationId: string;
  scopeFingerprint: string;
  resourceFingerprint: string;
  readinessFile: string;
  agentInstanceId: string;
  terminalId: string;
  hostClientInstanceId: string;
  dataDir: string;
  identityPrivateKeyFile: string;
  localPolicy: TerminalBootstrapPolicyV1;
  execution: {
    cwd: string;
    approvalPolicy: 'untrusted' | 'on-failure' | 'on-request' | 'never';
    sandbox: 'read-only' | 'workspace-write' | 'danger-full-access';
    trustedOutputRoots?: string[];
  };
  routePipe: BootstrapPipeV1;
  runtimePipe: BootstrapPipeV1;
  authPipe: BootstrapPipeV1;
}

const UUID =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;
const TERMINAL_ID = /^(?:[1-9][0-9]{0,19}|[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12})$/i;
const SHA256 = /^[0-9a-f]{64}$/;

export function deriveTerminalScopeDataDirV1(
  baseDataDir: string,
  scopeFingerprint: string,
  hostClientInstanceId: string,
): string {
  if (
    !path.isAbsolute(baseDataDir)
    || !SHA256.test(scopeFingerprint)
    || !UUID.test(hostClientInstanceId)
  ) {
    throw new Error('Terminal IPC scope data directory is invalid');
  }
  return path.join(
    path.resolve(baseDataDir),
    'terminal-ipc-scopes',
    scopeFingerprint,
    hostClientInstanceId.toLowerCase(),
  );
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function hasExactKeys(value: Record<string, unknown>, expected: readonly string[]): boolean {
  const actual = Object.keys(value).sort();
  const wanted = [...expected].sort();
  return actual.length === wanted.length
    && actual.every((key, index) => key === wanted[index]);
}

/**
 * The launcher supplies a one-shot, ACL-protected bootstrap file. It is
 * removed immediately after reading so pipe capabilities never become durable
 * Host configuration or command-line arguments.
 */
export async function createTerminalIpcHostFromBootstrap(
  bootstrapPath: string,
): Promise<TerminalIpcHostApp> {
  return (await createTerminalIpcHostGenerationFromBootstrap(bootstrapPath)).app;
}

export async function createTerminalIpcHostGenerationFromBootstrap(
  bootstrapPath: string,
): Promise<TerminalIpcHostGenerationV1> {
  const resolved = path.resolve(bootstrapPath);
  let text: string;
  try {
    text = await fs.readFile(resolved, 'utf8');
  } finally {
    await fs.unlink(resolved).catch(() => undefined);
  }
  const bootstrap = parseBootstrap(text);
  const scopedDataDir = deriveTerminalScopeDataDirV1(
    bootstrap.dataDir,
    bootstrap.scopeFingerprint,
    bootstrap.hostClientInstanceId,
  );
  const readiness = new TerminalReadinessFileV1(bootstrap.readinessFile, {
    generationId: bootstrap.generationId,
    scopeFingerprint: bootstrap.scopeFingerprint,
    resourceFingerprint: bootstrap.resourceFingerprint,
    policy: bootstrap.localPolicy,
    routePipeGeneration: bootstrap.routePipe.generation,
    runtimePipeGeneration: bootstrap.runtimePipe.generation,
    authPipeGeneration: bootstrap.authPipe.generation,
  });
  await readiness.clear();
  let identityPrivateKey: Buffer | undefined;
  let routeCapability: PipeCapabilityV1 | undefined;
  let runtimeCapability: PipeCapabilityV1 | undefined;
  let authCapability: PipeCapabilityV1 | undefined;
  let controlLifecycle: AnswerTerminalControlLifecycle | undefined;
  try {
    identityPrivateKey = await fs.readFile(bootstrap.identityPrivateKeyFile);
    routeCapability = parseCapability(bootstrap.routePipe);
    runtimeCapability = parseCapability(bootstrap.runtimePipe);
    authCapability = parseCapability(bootstrap.authPipe);
    if (!capabilitiesAreIndependent([
      routeCapability,
      runtimeCapability,
      authCapability,
    ])) {
      throw new Error('Terminal IPC pipe capabilities must be independent');
    }
    const authorization = new AnswerAuthorizationIpcClient({
      capability: authCapability,
    });
    const transport = new TerminalRoutePipeTransport({
      capability: routeCapability,
    });
    const runtimeAdapter = new DesktopRuntimeIpcAdapter({
      capability: runtimeCapability,
      hostClientInstanceId: bootstrap.hostClientInstanceId,
    });
    controlLifecycle = new AnswerTerminalControlLifecycle({
      authorization,
      agentInstanceId: bootstrap.agentInstanceId,
      identityPrivateKey,
      createDesktopControlState: controlStateSequence => ({
        schemaVersion: 1,
        localControlPolicyRevision: bootstrap.localPolicy.revision,
        controlStateSequence,
        acceptsMobileControl: bootstrap.localPolicy.enabled,
        hostReady: transport.isConnected && runtimeAdapter.isReady,
        runtimeReady: runtimeAdapter.isReady,
        auditReady: bootstrap.localPolicy.auditState === 'ready',
        hostGenerationId: bootstrap.generationId,
        resourceFingerprint: bootstrap.resourceFingerprint,
      }),
      reportAuthoritativeControlStatus: status =>
        runtimeAdapter.reportMobileControlStatus(status),
      reportControlExchangeDiagnostic: diagnostic =>
        appendControlExchangeDiagnostic(
          path.join(scopedDataDir, 'terminal-control-lifecycle.jsonl'),
          diagnostic,
        ),
      // A transient Answer/control-ticket outage must not turn the resident
      // managed Host into a process-exit/restart loop.  The lifecycle keeps
      // retrying at a bounded, increasing cadence and exposes control only
      // after a fresh ticket/attach succeeds.
      residentRetry: true,
    });
    const binding = await controlLifecycle.prepare();
    const routeCodec = new ConcreteTerminalRouteEnvelopeCodecV1({
      // Answer's independently bound device ID is the only public route ID.
      // bootstrap.terminalId remains a legacy local policy/registration scope.
      terminalId: binding.deviceId,
      localControlPolicyRevision: bootstrap.localPolicy.revision,
      identityPrivateKey,
    });
    const assetAgent = new HostAssetAgentV1({
      dataDir: scopedDataDir,
      // Official Codex still crosses Windows APIs that are unreliable beyond
      // MAX_PATH for non-image mentions. Keep durable ledgers in the scoped
      // data directory, but materialize the file passed to turn/start under a
      // bounded local path rooted before the long scope hierarchy.
      turnAttachmentRoot: path.join(
        path.resolve(bootstrap.dataDir),
        'turn-assets-v1',
        bootstrap.scopeFingerprint.slice(0, 16),
        bootstrap.hostClientInstanceId.slice(0, 8).toLowerCase(),
      ),
      workspaceRoot: bootstrap.execution.cwd,
      trustedOutputRoots: bootstrap.execution.trustedOutputRoots,
      authorization,
      routeCodec,
      reportPublishDiagnostic: diagnostic =>
        appendAssetPublishDiagnostic(
          path.join(scopedDataDir, 'asset-publish-diagnostics.jsonl'),
          diagnostic,
        ),
    });
    const teamVisualReview = new HostTeamVisualReviewServiceV1({ runtime: runtimeAdapter, authorization,
      publisher: new HostTeamVisualOriginalPublisherV1({ authorization, routeCodec }) });
    const teamVisualDecision = new HostTeamVisualDecisionServiceV1({ runtime: runtimeAdapter, authorization,
      captureReview: input => teamVisualReview.captureDecisionReview(input) });
    const app = HostApp.create({
      mode: 'terminal_ipc',
      transport,
      runtimeAdapter,
      routeCodec,
      terminalId: binding.deviceId,
      hostClientInstanceId: bootstrap.hostClientInstanceId,
      localPolicy: bootstrap.localPolicy,
      audit: new JsonLinesTerminalControlAuditSink(
        path.join(scopedDataDir, 'terminal-control-audit.jsonl'),
      ),
      dataDir: scopedDataDir,
      execution: bootstrap.execution,
      controlLifecycle,
      assetAgent,
      teamVisualReview,
      teamVisualDecision,
      onReady: async () => {
        if (!runtimeAdapter.isReady || !transport.isConnected) {
          throw new Error('Terminal IPC Host dependencies are not ready');
        }
        await readiness.publish();
      },
      onStopped: () => readiness.clear(),
      reportStartupFailure: (
        error: unknown,
        phase: TerminalIpcHostStartupPhaseV1,
      ) => appendStartupDiagnostic(
        path.join(scopedDataDir, 'terminal-host-startup.jsonl'),
        error,
        phase,
      ),
      reportRuntimeEventTrace: (record: TerminalRuntimeEventTraceV1) => appendRuntimeEventTrace(
        path.join(scopedDataDir, 'terminal-runtime-events.jsonl'),
        record,
      ),
    });
    return {
      app,
      identity: {
        generationId: bootstrap.generationId,
        scopeFingerprint: bootstrap.scopeFingerprint,
        resourceFingerprint: bootstrap.resourceFingerprint,
        agentInstanceId: bootstrap.agentInstanceId,
        terminalId: bootstrap.terminalId,
        hostClientInstanceId: bootstrap.hostClientInstanceId,
        dataDir: path.resolve(bootstrap.dataDir),
        identityPrivateKeyFile: path.resolve(bootstrap.identityPrivateKeyFile),
        routePipePath: bootstrap.routePipe.pipePath,
        routePipeGeneration: bootstrap.routePipe.generation,
        routePipeSecretSha256: capabilitySecretSha256(bootstrap.routePipe),
        runtimePipePath: bootstrap.runtimePipe.pipePath,
        runtimePipeGeneration: bootstrap.runtimePipe.generation,
        runtimePipeSecretSha256: capabilitySecretSha256(bootstrap.runtimePipe),
        authPipePath: bootstrap.authPipe.pipePath,
        authPipeGeneration: bootstrap.authPipe.generation,
        authPipeSecretSha256: capabilitySecretSha256(bootstrap.authPipe),
      },
    };
  } catch (error) {
    appendStartupDiagnostic(
      path.join(scopedDataDir, 'terminal-host-startup.jsonl'),
      error,
    );
    await controlLifecycle?.stop().catch(() => undefined);
    routeCapability?.bootstrapSecret.fill(0);
    runtimeCapability?.bootstrapSecret.fill(0);
    authCapability?.bootstrapSecret.fill(0);
    await readiness.clear();
    throw error;
  } finally {
    identityPrivateKey?.fill(0);
  }
}

function appendStartupDiagnostic(
  filePath: string,
  error: unknown,
  startupPhase?: string,
): void {
  try {
    const candidate = (error as { code?: unknown } | null)?.code;
    const code = typeof candidate === 'string'
      && /^[A-Z][A-Z0-9_]{1,63}$/.test(candidate)
      ? candidate
      : 'TERMINAL_IPC_START_FAILED';
    mkdirSync(path.dirname(filePath), { recursive: true });
    appendFileSync(
      filePath,
      `${JSON.stringify({
        schemaVersion: 1,
        observedAtMs: Date.now(),
        phase: 'startup',
        ...(startupPhase ? { startupPhase } : {}),
        status: 'failed',
        code,
      })}\n`,
      { encoding: 'utf8', mode: 0o600, flag: 'a' },
    );
  } catch {
    // Startup diagnostics never acquire lifecycle authority or expose input.
  }
}

function appendControlExchangeDiagnostic(
  filePath: string,
  diagnostic: AnswerTerminalControlExchangeDiagnosticV1,
): void {
  try {
    mkdirSync(path.dirname(filePath), { recursive: true });
    appendFileSync(
      filePath,
      `${JSON.stringify({
        schemaVersion: 1,
        observedAtMs: Date.now(),
        kind: diagnostic.kind,
        event: diagnostic.event,
        ...(diagnostic.endpoint ? { endpoint: diagnostic.endpoint } : {}),
        ...(diagnostic.httpStatus === undefined
          ? {}
          : { httpStatus: diagnostic.httpStatus }),
      })}\n`,
      { encoding: 'utf8', mode: 0o600, flag: 'a' },
    );
  } catch {
    // Diagnostics never acquire lifecycle authority or expose input data.
  }
}

export function appendAssetPublishDiagnostic(
  filePath: string,
  diagnostic: HostAssetPublishDiagnosticV1,
): void {
  try {
    mkdirSync(path.dirname(filePath), { recursive: true });
    try {
      if (statSync(filePath).size >= 1024 * 1024) {
        const previous = `${filePath}.previous`;
        try { unlinkSync(previous); } catch {}
        renameSync(filePath, previous);
      }
    } catch {}
    appendFileSync(
      filePath,
      `${JSON.stringify({
        schemaVersion: 1,
        observedAtMs: Date.now(),
        phase: diagnostic.phase,
        status: diagnostic.status,
        ...(diagnostic.code ? { code: diagnostic.code } : {}),
        ...(diagnostic.httpStatus === undefined ? {} : { httpStatus: diagnostic.httpStatus }),
        ...(diagnostic.transportCode ? { transportCode: diagnostic.transportCode } : {}),
        ...(diagnostic.eligibilityReason
          ? { eligibilityReason: diagnostic.eligibilityReason }
          : {}),
        ...(diagnostic.inlineCandidateCount === undefined
          ? {} : { inlineCandidateCount: diagnostic.inlineCandidateCount }),
        ...(diagnostic.discoveredCandidateCount === undefined
          ? {} : { discoveredCandidateCount: diagnostic.discoveredCandidateCount }),
        ...(diagnostic.uniqueCandidateCount === undefined
          ? {} : { uniqueCandidateCount: diagnostic.uniqueCandidateCount }),
        ...(diagnostic.publishedCount === undefined
          ? {} : { publishedCount: diagnostic.publishedCount }),
        ...(diagnostic.recoveredCount === undefined
          ? {} : { recoveredCount: diagnostic.recoveredCount }),
      })}\n`,
      { encoding: 'utf8', mode: 0o600, flag: 'a' },
    );
  } catch {
    // Diagnostics are bounded, sanitized, and never acquire transfer authority.
  }
}

function capabilitySecretSha256(pipe: BootstrapPipeV1): string {
  const secret = Buffer.from(pipe.bootstrapSecretBase64Url, 'base64url');
  try {
    return createHash('sha256').update(secret).digest('hex');
  } finally {
    secret.fill(0);
  }
}

export interface TerminalIpcHostGenerationIdentityV1 {
  generationId: string;
  scopeFingerprint: string;
  resourceFingerprint: string;
  agentInstanceId: string;
  terminalId: string;
  hostClientInstanceId: string;
  dataDir: string;
  identityPrivateKeyFile: string;
  routePipePath: string;
  routePipeGeneration: string;
  routePipeSecretSha256: string;
  runtimePipePath: string;
  runtimePipeGeneration: string;
  runtimePipeSecretSha256: string;
  authPipePath: string;
  authPipeGeneration: string;
  authPipeSecretSha256: string;
}

export interface TerminalIpcHostGenerationV1 {
  app: TerminalIpcHostApp;
  identity: TerminalIpcHostGenerationIdentityV1;
}

function appendRuntimeEventTrace(
  filePath: string,
  record: TerminalRuntimeEventTraceV1,
): void {
  try {
    mkdirSync(path.dirname(filePath), { recursive: true });
    try {
      if (statSync(filePath).size >= 1024 * 1024) {
        const previous = `${filePath}.previous`;
        try { unlinkSync(previous); } catch {}
        renameSync(filePath, previous);
      }
    } catch {}
    appendFileSync(
      filePath,
      `${JSON.stringify({ schemaVersion: 1, observedAtMs: Date.now(), ...record })}\n`,
      { encoding: 'utf8', mode: 0o600, flag: 'a' },
    );
  } catch {
    // Trace records are bounded and contain no message text or asset bytes.
  }
}

function parseBootstrap(text: string): TerminalBootstrapV1 {
  const value = JSON.parse(text) as unknown;
  if (
    !isRecord(value)
    || !hasExactKeys(value, [
      'schemaVersion',
      'generationId',
      'scopeFingerprint',
      'resourceFingerprint',
      'readinessFile',
      'agentInstanceId',
      'terminalId',
      'hostClientInstanceId',
      'dataDir',
      'identityPrivateKeyFile',
      'localPolicy',
      'execution',
      'routePipe',
      'runtimePipe',
      'authPipe',
    ])
    || value.schemaVersion !== 1
    || typeof value.generationId !== 'string'
    || !UUID.test(value.generationId)
    || typeof value.scopeFingerprint !== 'string'
    || !SHA256.test(value.scopeFingerprint)
    || typeof value.resourceFingerprint !== 'string'
    || !SHA256.test(value.resourceFingerprint)
    || typeof value.readinessFile !== 'string'
    || !path.isAbsolute(value.readinessFile)
    || typeof value.agentInstanceId !== 'string'
    || !UUID.test(value.agentInstanceId)
    || typeof value.terminalId !== 'string'
    || !TERMINAL_ID.test(value.terminalId)
    || typeof value.hostClientInstanceId !== 'string'
    || !UUID.test(value.hostClientInstanceId)
    || typeof value.dataDir !== 'string'
    || !path.isAbsolute(value.dataDir)
    || typeof value.identityPrivateKeyFile !== 'string'
    || !path.isAbsolute(value.identityPrivateKeyFile)
    || !isRecord(value.localPolicy)
    || !hasExactKeys(value.localPolicy, [
      'schemaVersion',
      'revision',
      'enabled',
      'updatedAtMs',
      'updatedBy',
      'auditState',
    ])
    || value.localPolicy.schemaVersion !== 1
    || typeof value.localPolicy.revision !== 'string'
    || !/^[1-9][0-9]{0,19}$/.test(value.localPolicy.revision)
    || typeof value.localPolicy.enabled !== 'boolean'
    || typeof value.localPolicy.updatedAtMs !== 'string'
    || !/^(?:0|[1-9][0-9]{0,19})$/.test(value.localPolicy.updatedAtMs)
    || typeof value.localPolicy.updatedBy !== 'string'
    || !['user', 'migration', 'audit_fail_closed'].includes(value.localPolicy.updatedBy)
    || (value.localPolicy.auditState !== 'ready' && value.localPolicy.auditState !== 'unavailable')
    || (value.localPolicy.auditState === 'unavailable' && value.localPolicy.enabled)
    || !isRecord(value.execution)
    || !(
      hasExactKeys(value.execution, ['cwd', 'approvalPolicy', 'sandbox'])
      || hasExactKeys(value.execution, ['cwd', 'approvalPolicy', 'sandbox', 'trustedOutputRoots'])
    )
    || typeof value.execution.cwd !== 'string'
    || !path.isAbsolute(value.execution.cwd)
    || typeof value.execution.approvalPolicy !== 'string'
    || !['untrusted', 'on-failure', 'on-request', 'never'].includes(
      value.execution.approvalPolicy,
    )
    || typeof value.execution.sandbox !== 'string'
    || !['read-only', 'workspace-write', 'danger-full-access'].includes(value.execution.sandbox)
    || (
      value.execution.trustedOutputRoots !== undefined
      && (
        !Array.isArray(value.execution.trustedOutputRoots)
        || value.execution.trustedOutputRoots.length > 8
        || value.execution.trustedOutputRoots.some(root => typeof root !== 'string' || !path.isAbsolute(root))
      )
    )
    || !isRecord(value.routePipe)
    || !hasExactKeys(value.routePipe, [
      'pipePath',
      'generation',
      'bootstrapSecretBase64Url',
    ])
    || !isRecord(value.runtimePipe)
    || !hasExactKeys(value.runtimePipe, [
      'pipePath',
      'generation',
      'bootstrapSecretBase64Url',
    ])
    || !isRecord(value.authPipe)
    || !hasExactKeys(value.authPipe, [
      'pipePath',
      'generation',
      'bootstrapSecretBase64Url',
    ])
  ) {
    throw new Error('Terminal IPC bootstrap file is invalid');
  }
  return value as unknown as TerminalBootstrapV1;
}

function capabilitiesAreIndependent(
  capabilities: readonly PipeCapabilityV1[],
): boolean {
  if (
    new Set(capabilities.map(capability => capability.pipePath)).size
      !== capabilities.length
    || new Set(capabilities.map(capability =>
      capability.generation.toString(10))).size !== capabilities.length
  ) {
    return false;
  }
  for (let left = 0; left < capabilities.length; left += 1) {
    for (let right = left + 1; right < capabilities.length; right += 1) {
      if (
        Buffer.from(capabilities[left].bootstrapSecret).equals(
          Buffer.from(capabilities[right].bootstrapSecret),
        )
      ) {
        return false;
      }
    }
  }
  return true;
}

function parseCapability(value: BootstrapPipeV1): PipeCapabilityV1 {
  if (
    !value
    || typeof value.pipePath !== 'string'
    || !value.pipePath.startsWith('\\\\.\\pipe\\')
    || typeof value.generation !== 'string'
    || !/^[1-9][0-9]{0,19}$/.test(value.generation)
    || typeof value.bootstrapSecretBase64Url !== 'string'
    || !/^[A-Za-z0-9_-]{43}$/.test(value.bootstrapSecretBase64Url)
  ) {
    throw new Error('Terminal IPC pipe capability is invalid');
  }
  const secret = Buffer.from(value.bootstrapSecretBase64Url, 'base64url');
  if (secret.byteLength !== 32) throw new Error('Terminal IPC pipe capability is invalid');
  return {
    pipePath: value.pipePath,
    generation: BigInt(value.generation),
    bootstrapSecret: secret,
  };
}
