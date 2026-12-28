import type { AiOpenToolBridgeClientLike } from "../aiopentool-bridge-sidecar";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";

export interface TeamActiveSource {
  source: string;
  provider: string;
  benefitRelay: boolean;
}

/** A team-only lease. It never clears credentials, histories or the ordinary bridge. */
export class TeamActiveSourceGuard {
  private epoch = 0;
  private controller = new AbortController();
  private cached?: { client: AiOpenToolBridgeClientLike; epoch: number; guarded: AiOpenToolBridgeClientLike };
  constructor(private readonly read: () => TeamActiveSource) {}

  invalidate(): void {
    this.epoch++;
    this.controller.abort(new Error("team_model_source_changed"));
    this.controller = new AbortController();
    this.cached = undefined;
  }
  isActive(): boolean {
    const state = this.read();
    const active = state.source === "aiopentool-benefit" && state.provider === "relay" && state.benefitRelay;
    if (!active && this.cached) this.invalidate();
    return active;
  }
  assertActive(): void {
    if (!this.isActive()) throw new Error("team_aiopentool_required");
  }
  wrap(client: AiOpenToolBridgeClientLike): AiOpenToolBridgeClientLike {
    this.assertActive();
    if (this.cached?.client === client && this.cached.epoch === this.epoch) return this.cached.guarded;
    if (this.cached) this.invalidate();
    const epoch = this.epoch, signal = this.controller.signal;
    const assertCurrent = () => {
      this.assertActive();
      if (epoch !== this.epoch || signal.aborted) throw new Error("team_model_source_changed");
    };
    const scopes = new WeakMap<TeamOwnerScopeSnapshot, TeamOwnerScopeSnapshot>();
    const originals = new WeakMap<TeamOwnerScopeSnapshot, TeamOwnerScopeSnapshot>();
    const combine = (other?: AbortSignal | null) => other ? AbortSignal.any([signal, other]) : signal;
    const guarded = new Proxy(client, {
      get: (target, key) => {
        if (key === "isTeamAccountScopeCurrent") return (scope: TeamOwnerScopeSnapshot) => {
          try { assertCurrent(); } catch { return false; }
          const original = originals.get(scope);
          return !!original && target.isTeamAccountScopeCurrent?.(original) === true;
        };
        const value = Reflect.get(target, key, target);
        if (typeof value !== "function") return value;
        if (!["teamAccountScope", "teamRead", "teamContextCapabilities", "teamControl", "teamDispatch", "fetch"].includes(String(key))) return value.bind(target);
        return async (...args: unknown[]) => {
          assertCurrent();
          if (key === "teamAccountScope") args[0] = combine(args[0] as AbortSignal | undefined);
          if (key === "teamRead") args[2] = combine(args[2] as AbortSignal | undefined);
          if (key === "teamControl" || key === "teamDispatch") args[1] = combine(args[1] as AbortSignal | undefined);
          if (key === "fetch") {
            const init = args[1] as RequestInit;
            args[1] = { ...init, signal: combine(init?.signal) };
          }
          const result = await value.apply(target, args);
          try { assertCurrent(); }
          catch (error) {
            if (result instanceof Response) void result.body?.cancel().catch(() => {});
            throw error;
          }
          if (key !== "teamAccountScope") return result;
          const original = result as TeamOwnerScopeSnapshot;
          let scope = scopes.get(original);
          if (!scope) {
            scope = Object.freeze({ ...original });
            scopes.set(original, scope); originals.set(scope, original);
          }
          return scope;
        };
      },
    });
    this.cached = { client, epoch, guarded };
    return guarded;
  }
}
