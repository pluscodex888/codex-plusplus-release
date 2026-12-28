import { canonicalJSON } from "./team-context-protocol";
import { teamReportCorrectionAuthority } from "./team-report-correction-grant";
import { teamTransportRecoveryAuthority } from "./team-not-forwarded-recovery";
import { teamReportSuccessorAuthority } from "./team-report-successor";

export const TEAM_ROLE_LIFETIME_SCHEMA = "team-role-lifetime/v1";
export interface TeamRoleLifetime { schema: typeof TEAM_ROLE_LIFETIME_SCHEMA; hard_deadline_at: number }
const responseSends = new WeakMap<object, number>();
const grantClocks = new WeakMap<object, { sent: number; identity: string }>();
const fail = (code: string): never => { throw Error("team_role_lifetime_" + code); };
function seconds(value: unknown, decimal: boolean): number {
  if (decimal && typeof value === "string" && /^[1-9][0-9]*$/.test(value)) value = Number(value);
  if (typeof value !== "number" || !Number.isSafeInteger(value) || value <= 0) return fail("invalid");
  return value;
}
export function teamRoleLifetime(value: unknown, decimal = false): TeamRoleLifetime | undefined {
  if (value === undefined) return undefined;
  if (!value || typeof value !== "object" || Array.isArray(value)) return fail("invalid");
  const v = value as Record<string, unknown>;
  if (Object.keys(v).sort().join(",") !== "hard_deadline_at,schema" || v.schema !== TEAM_ROLE_LIFETIME_SCHEMA) return fail("invalid");
  return { schema: TEAM_ROLE_LIFETIME_SCHEMA, hard_deadline_at: seconds(v.hard_deadline_at, decimal) };
}
export function validateTeamRoleLifetimeGrant(grant: Record<string, unknown>, decimal = false): void {
  const lifetime = teamRoleLifetime(grant.execution_lifetime, decimal);
  const correction = teamReportCorrectionAuthority(grant.report_correction);
  const transport = teamTransportRecoveryAuthority(grant.transport_recovery);
  const successor = teamReportSuccessorAuthority(grant.report_correction_successor);
  if (successor && (!correction || correction.state !== "consumed" || correction.id !== successor.correction_id
    || correction.deadline !== successor.deadline || lifetime || transport)) fail("binding_changed");
  if (Number(Boolean(correction)) + Number(Boolean(lifetime)) + Number(Boolean(transport)) > 1) fail("binding_changed");
  if (lifetime || correction || transport) seconds(grant.server_now, decimal);
  else if (grant.server_now !== undefined) fail("unexpected_clock");
}
export function verifyTeamRoleLifetimeBinding(bundle: Record<string, unknown>, grant: { execution_lifetime?: unknown }): void {
  const lifetime = teamRoleLifetime(bundle.execution_lifetime), issued = teamRoleLifetime(grant.execution_lifetime);
  if (canonicalJSON(lifetime ?? null) !== canonicalJSON(issued ?? null)
    || lifetime && bundle.deadline !== lifetime.hard_deadline_at) fail("binding_changed");
}
// Only the real transport invocation can create a clock observation. Neither
// persisted JSON nor a copied DTO contains this in-process evidence.
export function recordTeamRoleLifetimeSend(response: object, sent: number): void { responseSends.set(response, sent); }
function clockIdentity(grant: Record<string, unknown>): string {
  return canonicalJSON([grant.grant_id, grant.run_id, grant.task_id, grant.bundle_digest, grant.execution_lifetime ?? null, grant.server_now, grant.report_correction ?? null, grant.transport_recovery ?? null, grant.report_correction_successor ?? null]);
}
export function bindTeamRoleLifetimeClock(grant: Record<string, unknown>, response: object): void {
  validateTeamRoleLifetimeGrant(grant);
  if (!grant.execution_lifetime && !grant.report_correction && !grant.transport_recovery) return;
  const sent = responseSends.get(response);
  if (sent === undefined || !Number.isFinite(sent)) fail("fresh_observation_required");
  grantClocks.set(grant, { sent: sent!, identity: clockIdentity(grant) });
}
export function copyTeamRoleLifetimeClock(from: Record<string, unknown>, to: Record<string, unknown>): void {
  const clock = grantClocks.get(from);
  if (clock && clock.identity === clockIdentity(from) && clockIdentity(from) === clockIdentity(to)) grantClocks.set(to, clock);
}
/** Activation changes the transport DTO, but cannot restart its execution
 * clock. Keep the tighter of the prepare ceiling and the real activation read. */
export function bindTeamRoleActivationClock(prepared: Record<string, unknown>, active: Record<string, unknown>, response: object): void {
  const before = teamTransportRecoveryAuthority(prepared.transport_recovery), after = teamTransportRecoveryAuthority(active.transport_recovery);
  const clock = grantClocks.get(prepared);
  if (!before || !after || before.state !== "prepared" || after.state !== "active" || !clock
    || clock.identity !== clockIdentity(prepared) || Number(active.server_now) < Number(prepared.server_now)) fail("binding_changed");
  for (const key of ["grant_id", "run_id", "task_id", "bundle_digest", "expires_at"])
    if (prepared[key] !== active[key]) fail("binding_changed");
  const {state: _bs, new_client_canonical_digest: _bd, ...oldAuthority} = before!;
  const {state: _as, new_client_canonical_digest: _ad, ...newAuthority} = after!;
  if (canonicalJSON(oldAuthority) !== canonicalJSON(newAuthority)) fail("binding_changed");
  bindTeamRoleLifetimeClock(active, response);
  const observed = grantClocks.get(active)!;
  const oldEnd = clock!.sent + Math.max(0, Number(before!.deadline) - seconds(prepared.server_now, false) - 1) * 1000;
  const remaining = Math.max(0, Number(after!.deadline) - seconds(active.server_now, false) - 1) * 1000;
  grantClocks.set(active, {sent: Math.min(observed.sent, oldEnd - remaining), identity: observed.identity});
}
/** Immutable execution ceiling, independent of renewable lease and wall clock.
 * The one-second margin includes integer server clock rounding. */
export class TeamRoleDeadline {
  readonly signal: AbortSignal;
  private readonly controller = new AbortController();
  private end: number;
  private timer?: ReturnType<typeof setTimeout>;
  private readonly cancel: () => void;
  private readonly lifetime: TeamRoleLifetime;
  constructor(private readonly source: Record<string, unknown>, private readonly parent: AbortSignal) {
    const correction = teamReportCorrectionAuthority(source.report_correction);
    const transport = teamTransportRecoveryAuthority(source.transport_recovery);
    this.lifetime = teamRoleLifetime(source.execution_lifetime)
      ?? (correction || transport ? { schema: TEAM_ROLE_LIFETIME_SCHEMA, hard_deadline_at: (correction ?? transport)!.deadline } : fail("missing"));
    this.end = this.observedEnd(source); this.signal = this.controller.signal;
    this.cancel = () => this.controller.abort(parent.reason ?? Error("team_role_canceled"));
    parent.addEventListener("abort", this.cancel, { once: true });
    if (parent.aborted) this.cancel();
    this.arm();
  }
  private observedEnd(grant: Record<string, unknown>): number {
    validateTeamRoleLifetimeGrant(grant);
    const clock = grantClocks.get(grant);
    if (!clock || clock.identity !== clockIdentity(grant)) return fail("fresh_observation_required");
    const remaining = Math.max(0, this.lifetime.hard_deadline_at - seconds(grant.server_now, false) - 1);
    return clock.sent + remaining * 1000;
  }
  renew(grant: Record<string, unknown>): void {
    if (canonicalJSON(teamRoleLifetime(grant.execution_lifetime) ?? null) !== canonicalJSON(this.lifetime)) fail("binding_changed");
    for (const key of ["grant_id", "run_id", "task_id", "bundle_digest"]) if (grant[key] !== this.source[key]) fail("binding_changed");
    this.check(); this.end = Math.min(this.end, this.observedEnd(grant)); this.arm(); this.check();
  }
  check(): void {
    if (performance.now() >= this.end) this.controller.abort(Error("team_role_lifetime_expired"));
    this.signal.throwIfAborted();
  }
  private arm(): void {
    if (this.timer) clearTimeout(this.timer);
    if (this.signal.aborted) return;
    const left = this.end - performance.now();
    if (left <= 0) this.controller.abort(Error("team_role_lifetime_expired"));
    else this.timer = setTimeout(() => this.arm(), Math.min(left, 2_147_483_647));
  }
  async wait<T>(operation: Promise<T>): Promise<T> {
    // The caller still owns and joins the original operation during cleanup.
    void operation.catch(() => {}); this.check();
    let reject!: (reason: unknown) => void;
    const canceled = () => reject(this.signal.reason);
    try {
      return await Promise.race([operation, new Promise<never>((_, no) => {
        reject = no; this.signal.addEventListener("abort", canceled, { once: true });
        if (this.signal.aborted) canceled();
      })]);
    } finally { this.signal.removeEventListener("abort", canceled); }
  }
  dispose(): void { if (this.timer) clearTimeout(this.timer); this.parent.removeEventListener("abort", this.cancel); }
}
