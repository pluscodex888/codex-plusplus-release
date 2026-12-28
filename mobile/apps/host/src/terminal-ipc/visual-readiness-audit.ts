import { createHash } from 'node:crypto';
import type { TerminalNetworkRouteContextV1 } from './terminal-route-registry.js';

export const VISUAL_READINESS_AUDIT_FLAGS = [
  'threadRead', 'teamVisualSourceIpcV1', 'teamVisualMobileDisplayIpcV1',
  'teamVisualMetadataReviewIpcV1', 'teamVisualMobileDecisionIpcV1',
  'teamVisualMobileDecisionDirectoryIpcV1', 'teamVisualReviewV1',
  'teamVisualDecisionsV1', 'teamVisualDecisionDirectoryV1',
] as const;
type Flags = Record<typeof VISUAL_READINESS_AUDIT_FLAGS[number], boolean | null>;
export type VisualReadinessAuditActionV1 = 'host.get_status' | 'thread.read';
export interface VisualReadinessAuditV1 {
  schema: 'terminal-visual-readiness-observation/v1';
  action: VisualReadinessAuditActionV1;
  source: 'runtime_read';
  stage: 'host_processed_before_response';
  observedAtMs: number;
  fenceCheckedAtMs: number;
  routeScopeSHA256: string;
  runtimeInstanceSHA256: string;
  appServerInstanceSHA256: string;
  hostFenceCurrent: true;
  routeFenceCurrent: true;
  capabilities?: Flags;
  thread?: {
    threadSHA256: string;
    found: boolean;
    reviewAvailable: boolean;
    decisionAvailable: boolean;
    projectSHA256: string | null;
  };
}
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$(?![\s\S])/i;
const HEX32 = /^[0-9a-f]{32}$(?![\s\S])/;
const SHA = /^[0-9a-f]{64}$(?![\s\S])/;
const hash = (value: string) => createHash('sha256').update(value).digest('hex');
const plain = (value: unknown): value is Record<string, unknown> => value !== null && typeof value === 'object'
  && !Array.isArray(value) && (Object.getPrototypeOf(value) === Object.prototype || Object.getPrototypeOf(value) === null);
function value(object: unknown, key: string): unknown {
  if (!plain(object)) throw Error('invalid observation');
  const d = Object.getOwnPropertyDescriptor(object, key);
  if (d && !Object.hasOwn(d, 'value')) throw Error('invalid observation');
  return d?.value;
}
function keys(object: unknown, expected: readonly string[]): void {
  if (!plain(object) || Object.keys(object).sort().join(',') !== [...expected].sort().join(',')) throw Error('invalid observation');
}
function id(object: unknown, key: string): string {
  const v = value(object, key);
  if (typeof v !== 'string' || !UUID.test(v)) throw Error('invalid observation');
  return v;
}
function millis(v: unknown): v is number { return typeof v === 'number' && Number.isSafeInteger(v) && v >= 0; }

/** A request-local diagnostic accumulator. It has no transport, signer or
 * authorization operation. Missing/invalid observations never throw to callers. */
export class VisualReadinessAuditCollectorV1 {
  private observation: VisualReadinessAuditV1 | undefined;
  private readonly routeScopeSHA256: string;
  constructor(private readonly action: VisualReadinessAuditActionV1,
    context: TerminalNetworkRouteContextV1, private readonly current: () => boolean,
    private readonly now: () => number) {
    this.routeScopeSHA256 = hash(JSON.stringify([
      context.terminalId, context.routeSessionId, context.routeConnectionId,
      context.mobileClientInstanceId, context.desktopBindId, context.connectionEpoch,
      context.ownershipRevision, context.localControlPolicyRevision,
      context.authorizationProfile, context.routeAuthorizationExpiresAtMs,
    ]));
  }
  private base(runtime: string, appServer: string): VisualReadinessAuditV1 {
    if (!this.current()) throw Error('stale observation');
    const at = this.now(); if (!millis(at)) throw Error('invalid observation');
    return { schema: 'terminal-visual-readiness-observation/v1', action: this.action,
      source: 'runtime_read', stage: 'host_processed_before_response', observedAtMs: at, fenceCheckedAtMs: at,
      routeScopeSHA256: this.routeScopeSHA256, runtimeInstanceSHA256: hash(runtime), appServerInstanceSHA256: hash(appServer),
      hostFenceCurrent: true, routeFenceCurrent: true };
  }
  status(capabilities: unknown, snapshot: unknown, publicCapabilities: unknown): void {
    this.observation = undefined;
    try {
      if (this.action !== 'host.get_status' || value(capabilities, 'contract') !== 'desktop-runtime-control/v1'
        || value(capabilities, 'apiVersion') !== 1 || value(capabilities, 'hostId') !== 'local'
        || value(capabilities, 'sharedAppServer') !== true || value(snapshot, 'hostId') !== 'local') return;
      const observation = this.base(id(snapshot, 'runtimeInstanceId'), id(snapshot, 'appServerInstanceId'));
      const flags = {} as Flags;
      for (const key of VISUAL_READINESS_AUDIT_FLAGS) {
        const v = value(key === 'teamVisualReviewV1' || key === 'teamVisualDecisionsV1'
          || key === 'teamVisualDecisionDirectoryV1' ? publicCapabilities : capabilities, key);
        if (v !== undefined && typeof v !== 'boolean') return;
        flags[key] = v === undefined ? null : v as boolean;
      }
      observation.capabilities = flags;
      this.observation = observation;
    } catch { this.observation = undefined; }
  }
  thread(params: unknown, result: unknown): void {
    this.observation = undefined;
    try {
      if (this.action !== 'thread.read') return;
      const threadId = value(params, 'threadId');
      if (typeof threadId !== 'string' || !threadId || Buffer.byteLength(threadId) > 256) return;
      const observation = this.base(id(params, 'expectedRuntimeInstanceId'), id(params, 'expectedAppServerInstanceId'));
      const thread = value(result, 'thread');
      const projected = { threadSHA256: hash(threadId), found: thread !== null,
        reviewAvailable: false, decisionAvailable: false, projectSHA256: null as string | null };
      if (thread !== null) {
        if (value(thread, 'threadId') !== threadId) return;
        const review = value(thread, 'teamVisualReview'), decision = value(thread, 'teamVisualDecisions');
        if (review !== undefined) {
          keys(review, ['schema', 'available']);
          if (value(review, 'schema') !== 'team-visual-review-availability/v1' || value(review, 'available') !== true) return;
          projected.reviewAvailable = true;
        }
        if (decision !== undefined) {
          keys(decision, ['schema', 'available', 'projectId']);
          const project = value(decision, 'projectId');
          if (value(decision, 'schema') !== 'team-visual-decision-availability/v1' || value(decision, 'available') !== true
            || typeof project !== 'string' || !HEX32.test(project)) return;
          projected.decisionAvailable = true; projected.projectSHA256 = hash(project);
        }
      }
      observation.thread = projected; this.observation = observation;
    } catch { this.observation = undefined; }
  }
  finish(): VisualReadinessAuditV1 | undefined {
    try {
      if (!this.observation || !this.current()) return undefined;
      return sanitizeVisualReadinessAuditV1({ ...this.observation, fenceCheckedAtMs: this.now() }, this.action);
    } catch { return undefined; }
  }
}

/** Sink revalidates the exact fixed shape. No raw field or future arbitrary
 * diagnostic payload can enter the audit merely through a TypeScript cast. */
export function sanitizeVisualReadinessAuditV1(input: unknown, action: string): VisualReadinessAuditV1 | undefined {
  try {
    if (action !== 'host.get_status' && action !== 'thread.read') return undefined;
    const branch = action === 'host.get_status' ? 'capabilities' : 'thread';
    keys(input, ['schema', 'action', 'source', 'stage', 'observedAtMs', 'fenceCheckedAtMs', 'routeScopeSHA256',
      'runtimeInstanceSHA256', 'appServerInstanceSHA256', 'hostFenceCurrent', 'routeFenceCurrent', branch]);
    if (value(input, 'schema') !== 'terminal-visual-readiness-observation/v1' || value(input, 'action') !== action
      || value(input, 'source') !== 'runtime_read' || value(input, 'stage') !== 'host_processed_before_response'
      || value(input, 'hostFenceCurrent') !== true || value(input, 'routeFenceCurrent') !== true) return undefined;
    const at = value(input, 'observedAtMs'), checked = value(input, 'fenceCheckedAtMs');
    if (!millis(at) || !millis(checked) || checked < at) return undefined;
    for (const k of ['routeScopeSHA256', 'runtimeInstanceSHA256', 'appServerInstanceSHA256']) {
      const v = value(input, k); if (typeof v !== 'string' || !SHA.test(v)) return undefined;
    }
    const details = value(input, branch);
    if (branch === 'capabilities') {
      keys(details, VISUAL_READINESS_AUDIT_FLAGS);
      for (const k of VISUAL_READINESS_AUDIT_FLAGS) {
        const v = value(details, k); if (v !== null && typeof v !== 'boolean') return undefined;
      }
    } else {
      keys(details, ['threadSHA256', 'found', 'reviewAvailable', 'decisionAvailable', 'projectSHA256']);
      const thread = value(details, 'threadSHA256'), project = value(details, 'projectSHA256');
      if (typeof thread !== 'string' || !SHA.test(thread) || (project !== null && (typeof project !== 'string' || !SHA.test(project)))) return undefined;
      for (const k of ['found', 'reviewAvailable', 'decisionAvailable']) if (typeof value(details, k) !== 'boolean') return undefined;
      if ((!value(details, 'found') && (value(details, 'reviewAvailable') || value(details, 'decisionAvailable') || project !== null))
        || (value(details, 'decisionAvailable') !== (project !== null))) return undefined;
    }
    // Copy only the validated data descriptors: JSON.stringify(input) could
    // invoke a non-enumerable toJSON supplied by an internal erroneous caller.
    const fixed = Object.fromEntries(['schema', 'action', 'source', 'stage', 'observedAtMs', 'fenceCheckedAtMs',
      'routeScopeSHA256', 'runtimeInstanceSHA256', 'appServerInstanceSHA256', 'hostFenceCurrent', 'routeFenceCurrent']
      .map(k => [k, value(input, k)]));
    fixed[branch] = Object.fromEntries((branch === 'capabilities' ? [...VISUAL_READINESS_AUDIT_FLAGS]
      : ['threadSHA256', 'found', 'reviewAvailable', 'decisionAvailable', 'projectSHA256']).map(k => [k, value(details, k)]));
    const encoded = JSON.stringify(fixed);
    if (Buffer.byteLength(encoded) > 2048) return undefined;
    return JSON.parse(encoded) as VisualReadinessAuditV1;
  } catch { return undefined; }
}
