/** Only the dedicated review UI may obtain this capability from its provider.
 * It exposes neither the socket, route cipher nor a general signing method.
 */
import { TEAM_VISUAL_REVIEW_ACTIONS, TEAM_VISUAL_DECISION_ACTIONS, TEAM_VISUAL_DECISION_DIRECTORY_ACTION,
  type TeamVisualReviewAction, type TeamVisualDecisionAction } from '@codex-mobile/protocol';
export { TEAM_VISUAL_REVIEW_ACTIONS, type TeamVisualReviewAction } from '@codex-mobile/protocol';

export const isTeamVisualReviewAction = (action: string): action is TeamVisualReviewAction =>
  (TEAM_VISUAL_REVIEW_ACTIONS as readonly string[]).includes(action);
export const isTeamVisualDecisionAction = (action: string): action is TeamVisualDecisionAction =>
  (TEAM_VISUAL_DECISION_ACTIONS as readonly string[]).includes(action);
export const isTeamVisualDecisionDirectoryAction = (action: string): action is typeof TEAM_VISUAL_DECISION_DIRECTORY_ACTION =>
  action === TEAM_VISUAL_DECISION_DIRECTORY_ACTION;

export class TeamVisualObservationChangedError extends Error {
  readonly code = 'team_visual_observation_changed';
  readonly retry = 'none';
  constructor(readonly dispatchOutcome: 'not_dispatched' | 'unknown') {
    super('设计稿展示已变化，请重新打开；已发送的回执需要核对，不能自动重发');
    this.name = 'TeamVisualObservationChangedError';
  }
}

export class TeamVisualRouteChangedError extends Error {
  readonly code = 'team_visual_route_changed';
  readonly retry = 'none';

  constructor(readonly dispatchOutcome: 'not_dispatched' | 'unknown') {
    super('设计稿审阅连接已失效，请重新打开设计稿；旧展示不会迁移到新连接');
    this.name = 'TeamVisualRouteChangedError';
  }
}

export interface TeamVisualRequestGuard {
  assertCurrent(): void;
  /** Must be called synchronously immediately before the actual socket send. */
  markDispatched(): void;
}

export interface TeamVisualRouteState {
  route: object | null;
  socket: object | null;
  generation: number;
  ready: boolean;
}

interface VisualTransport<Action extends string> {
  assertCurrent(): void;
  close(): void;
  /** Dedicated client closure only; never serialized or supplied by a tool. */
  send(action: Action, payload: unknown, assertObservationCurrent?: () => void, idempotencyKey?: string): Promise<unknown>;
}
export interface TeamVisualReviewTransport extends VisualTransport<TeamVisualReviewAction> {}
export interface TeamVisualDecisionTransport extends VisualTransport<TeamVisualDecisionAction> {}
export interface TeamVisualDecisionDirectoryTransport extends VisualTransport<typeof TEAM_VISUAL_DECISION_DIRECTORY_ACTION> {}

function snapshotPayload(payload: unknown): unknown {
  const seen = new Set<object>();
  let nodes = 0;
  const copy = (value: unknown, depth: number): unknown => {
    if (++nodes > 4096 || depth > 16) throw new Error('设计稿审阅参数过大');
    if (value === null || typeof value === 'boolean' || typeof value === 'string') return value;
    if (typeof value === 'number' && Number.isFinite(value)) return value;
    if (!value || typeof value !== 'object' || seen.has(value)) {
      throw new Error('设计稿审阅参数必须是完整 JSON');
    }
    const prototype = Object.getPrototypeOf(value);
    if (!Array.isArray(value) && prototype !== Object.prototype && prototype !== null) {
      throw new Error('设计稿审阅参数必须是普通 JSON 对象');
    }
    seen.add(value);
    // Read data descriptors, never invoke getters or toJSON while freezing.
    const result: Record<string, unknown> | unknown[] = Array.isArray(value) ? [] : Object.create(null);
    for (const key of Reflect.ownKeys(value)) {
      if (Array.isArray(value) && key === 'length') continue;
      if (Array.isArray(value) && (typeof key !== 'string'
        || !/^(0|[1-9]\d*)$/.test(key) || Number(key) >= value.length)) {
        throw new Error('设计稿审阅数组不得包含附加属性');
      }
      const descriptor = Object.getOwnPropertyDescriptor(value, key)!;
      if (typeof key !== 'string' || !descriptor.enumerable || !('value' in descriptor)) {
        throw new Error('设计稿审阅参数包含非 JSON 属性');
      }
      Object.defineProperty(result, key, { value: copy(descriptor.value, depth + 1), enumerable: true });
    }
    if (Array.isArray(value) && Object.keys(value).length !== value.length) {
      throw new Error('设计稿审阅数组不得包含空项或附加属性');
    }
    seen.delete(value);
    return Object.freeze(result);
  };
  return copy(payload, 0);
}

export function createTeamVisualReviewTransport(options: {
  readState: () => TeamVisualRouteState;
  isCurrentOwner: () => boolean;
  send: (action: TeamVisualReviewAction, payload: unknown, guard: TeamVisualRequestGuard) => Promise<unknown>;
}): TeamVisualReviewTransport {
  return createVisualTransport({ ...options, isAllowed: isTeamVisualReviewAction });
}

/** Separate capability: an old review transport cannot submit decisions. */
export function createTeamVisualDecisionTransport(options: {
  readState: () => TeamVisualRouteState;
  isCurrentOwner: () => boolean;
  send: (action: TeamVisualDecisionAction, payload: unknown, guard: TeamVisualRequestGuard, idempotencyKey?: string) => Promise<unknown>;
}): TeamVisualDecisionTransport {
  return createVisualTransport({ ...options, isAllowed: isTeamVisualDecisionAction });
}

export function createTeamVisualDecisionDirectoryTransport(options: {
  readState: () => TeamVisualRouteState;
  isCurrentOwner: () => boolean;
  send: (action: typeof TEAM_VISUAL_DECISION_DIRECTORY_ACTION, payload: unknown, guard: TeamVisualRequestGuard) => Promise<unknown>;
}): TeamVisualDecisionDirectoryTransport {
  return createVisualTransport({ ...options, isAllowed: isTeamVisualDecisionDirectoryAction });
}

function createVisualTransport<Action extends string>(options: {
  readState: () => TeamVisualRouteState;
  isCurrentOwner: () => boolean;
  isAllowed: (action: string) => boolean;
  send: (action: Action, payload: unknown, guard: TeamVisualRequestGuard, idempotencyKey?: string) => Promise<unknown>;
}): VisualTransport<Action> {
  const captured = { ...options.readState() };
  let closed = false;
  const assertCurrent = (dispatched = false) => {
    const current = options.readState();
    if (closed || !options.isCurrentOwner() || !captured.ready || !current.ready
      || !captured.route || !captured.socket
      || current.route !== captured.route || current.socket !== captured.socket
      || current.generation !== captured.generation) {
      // Failure is latched; A -> B -> A or background -> foreground never revives it.
      closed = true;
      throw new TeamVisualRouteChangedError(dispatched ? 'unknown' : 'not_dispatched');
    }
  };
  assertCurrent();
  return Object.freeze({
    assertCurrent: () => assertCurrent(),
    close: () => { closed = true; },
    async send(action: Action, payload: unknown, assertObservationCurrent?: () => void, idempotencyKey?: string): Promise<unknown> {
      let dispatched = false;
      // An invalid observation permanently cancels this request, not the owned
      // route needed to reject a design or look up an already-sent command.
      let observationInvalid = false;
      const check = () => {
        assertCurrent(dispatched);
        if (observationInvalid) throw new TeamVisualObservationChangedError(dispatched ? 'unknown' : 'not_dispatched');
        try { assertObservationCurrent?.(); }
        catch {
          observationInvalid = true;
          throw new TeamVisualObservationChangedError(dispatched ? 'unknown' : 'not_dispatched');
        }
      };
      // First validation is synchronous, before snapshot work/journal/await.
      check();
      if (!options.isAllowed(action)) {
        throw new Error('设计稿审阅不支持此操作');
      }
      const frozenPayload = snapshotPayload(payload);
      const guard: TeamVisualRequestGuard = Object.freeze({
        assertCurrent: check,
        markDispatched: () => { check(); dispatched = true; },
      });
      try {
        const result = await options.send(action, frozenPayload, guard, idempotencyKey);
        guard.assertCurrent();
        return result;
      } catch (error) {
        guard.assertCurrent();
        throw error;
      }
    },
  });
}
