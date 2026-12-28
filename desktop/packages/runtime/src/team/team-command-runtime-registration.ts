import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamDigest, teamIdentifier } from "./team-context-protocol";
import { teamReadId } from "./team-read-protocol";
import { typedTeamClient } from "./team-control-client";
import type { TeamControlTransport, TeamControlResponse } from "./team-control-protocol";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";
import { acceptTeamCommandRuntimeRegistration, assertTeamCommandRuntimeRegistrationFresh, parseTeamCommandRuntimeProof,
  prepareTeamCommandRuntimeProof, type TeamCommandRuntimeHostIdentity, type TeamCommandRuntimeIdentityTuple,
  type TeamCommandRuntimeProof, type TeamCommandRuntimeRegistration, type TeamCommandRuntimeScope } from "./team-command-runtime-proof";

export interface TeamCommandRuntimeTurnBinding {
  readonly accountScope: string; readonly authGeneration: string; readonly physicalId: string;
  readonly clientTurnId: string; readonly scope: TeamCommandRuntimeScope;
}
/** Only an approved, measured product candidate may implement this port.
 * assertCurrent must cover the Node/worker/runner/isolation identity as well as
 * authorization. A static_delivery candidate is not a command candidate. */
export interface TeamCommandRuntimeApprovedSource {
  readonly runtime: TeamCommandRuntimeIdentityTuple;
  readonly identity: TeamCommandRuntimeHostIdentity;
  assertCurrent(): void;
}
export interface TeamCommandRuntimeRegistrationSnapshot {
  readonly state: "disabled" | "prepared" | "registered";
  readonly proof?: TeamCommandRuntimeProof;
  readonly registration?: TeamCommandRuntimeRegistration;
}
function conflict(): never { throw Error("team_command_runtime_registration_conflict"); }
// A non-cancellable provider may settle after timeout. Keep its turn occupied
// until it settles so retries cannot launch overlapping reads/signing attempts.
const inFlightPreparations = new Map<string, symbol>();

/** One immutable choice per account/turn/branch, held in the existing workspace
 * database. Epoch, scope, auth generation and physical identity are compared,
 * never used to silently fork an old turn into another registration. */
export class TeamCommandRuntimeRegistrationJournal {
  readonly binding: TeamCommandRuntimeTurnBinding;
  readonly idempotencyKey: string;
  private readonly turnKey: string;
  private readonly bindingRaw: string;
  constructor(private readonly db: TeamSqliteDatabase, binding: TeamCommandRuntimeTurnBinding) {
    teamDigest(binding.accountScope); teamDigest(binding.physicalId);
    teamIdentifier(binding.authGeneration); teamIdentifier(binding.clientTurnId);
    if (typeof binding.scope.team_id !== "string") conflict();
    teamReadId(binding.scope.team_id);
    for (const name of ["client_instance_id", "workspace_id", "workspace_epoch", "project_key", "session_id", "branch_id"] as const) teamIdentifier(binding.scope[name]);
    this.bindingRaw = canonicalJSON(binding);
    const frozen = parseTeamJSON(this.bindingRaw) as unknown as TeamCommandRuntimeTurnBinding;
    Object.freeze(frozen.scope); this.binding = Object.freeze(frozen);
    this.turnKey = teamBytesDigest(canonicalJSON([binding.accountScope, binding.clientTurnId, binding.scope.branch_id]));
    this.idempotencyKey = "command-runtime:" + this.turnKey;
    db.exec(`CREATE TABLE IF NOT EXISTS team_command_runtime_proofs (
      turn_key TEXT PRIMARY KEY, binding_raw TEXT NOT NULL,
      state TEXT NOT NULL CHECK(state IN ('disabled','prepared','registered')),
      proof_raw TEXT, proof_sha256 TEXT, response_raw TEXT, response_sha256 TEXT)`);
  }
  /** Historical read: no renewal or claim of current execution authority. */
  read(): TeamCommandRuntimeRegistrationSnapshot | undefined {
    const row = this.db.prepare("SELECT * FROM team_command_runtime_proofs WHERE turn_key=?").get(this.turnKey);
    if (!row) return;
    if (row.state === "disabled") {
      // Disabled is not an authorization lease. Keep its immutable off choice
      // across auth refresh while still rejecting scope/physical substitution.
      const previous = parseTeamJSON(String(row.binding_raw)) as TeamCommandRuntimeTurnBinding;
      if (canonicalJSON({ ...previous, authGeneration: this.binding.authGeneration }) !== this.bindingRaw) conflict();
      if (row.proof_raw !== null || row.response_raw !== null || row.proof_sha256 !== null || row.response_sha256 !== null) conflict();
      return Object.freeze({ state: "disabled" });
    }
    if (row.binding_raw !== this.bindingRaw) conflict();
    if (typeof row.proof_raw !== "string" || teamBytesDigest(row.proof_raw) !== row.proof_sha256) conflict();
    const proof = parseTeamCommandRuntimeProof(row.proof_raw);
    if (proof.request.idempotency_key !== this.idempotencyKey || canonicalJSON(proof.request.scope) !== canonicalJSON(this.binding.scope)) conflict();
    if (row.state === "prepared") {
      if (row.response_raw !== null || row.response_sha256 !== null) conflict();
      return Object.freeze({ state: "prepared", proof });
    }
    if (row.state !== "registered" || typeof row.response_raw !== "string" || teamBytesDigest(row.response_raw) !== row.response_sha256) conflict();
    const registration = acceptTeamCommandRuntimeRegistration({ status: 200, body: Buffer.from(row.response_raw) }, proof);
    return Object.freeze({ state: "registered", proof, registration });
  }
  freezeDisabled(): TeamCommandRuntimeRegistrationSnapshot {
    return sqliteTransaction(this.db, () => {
      const old = this.read(); if (old) return old;
      this.db.prepare("INSERT INTO team_command_runtime_proofs VALUES(?,?,'disabled',NULL,NULL,NULL,NULL)").run(this.turnKey, this.bindingRaw);
      return this.read()!;
    });
  }
  freezeProof(proof: TeamCommandRuntimeProof): TeamCommandRuntimeRegistrationSnapshot {
    // Parse stored bytes independently; never trust a structurally forged proof.
    const checked = parseTeamCommandRuntimeProof(proof.rawBody);
    if (checked.request.idempotency_key !== this.idempotencyKey || canonicalJSON(checked.request.scope) !== canonicalJSON(this.binding.scope)) conflict();
    return sqliteTransaction(this.db, () => {
      const old = this.read(); if (old) return old;
      this.db.prepare("INSERT INTO team_command_runtime_proofs VALUES(?,?,'prepared',?,?,NULL,NULL)")
        .run(this.turnKey, this.bindingRaw, checked.rawBody, teamBytesDigest(checked.rawBody));
      return this.read()!;
    });
  }
  accept(response: TeamControlResponse): TeamCommandRuntimeRegistrationSnapshot {
    return sqliteTransaction(this.db, () => {
      const old = this.read(); if (!old?.proof) conflict();
      const receipt = acceptTeamCommandRuntimeRegistration(response, old.proof, old.registration);
      if (old.registration) {
        if (canonicalJSON(old.registration) !== canonicalJSON(receipt)) conflict();
        return old;
      }
      const raw = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(response.body);
      this.db.prepare("UPDATE team_command_runtime_proofs SET state='registered',response_raw=?,response_sha256=? WHERE turn_key=? AND state='prepared'")
        .run(raw, teamBytesDigest(raw), this.turnKey);
      return this.read()!;
    });
  }
}

/** At most one original-body method-82 attempt per preparation, with a fixed
 * 15-second budget spanning source, signing, discovery and send. Unknown outcomes stay prepared;
 * callers may explicitly retry this same durable request, never re-sign it. */
export async function prepareTeamCommandRuntimeRegistration(input: {
  journal: TeamCommandRuntimeRegistrationJournal; transport: TeamControlTransport;
  signal: AbortSignal; assertCurrent(): void; now(): number; contextAlreadyFrozen: boolean;
  source?(signal: AbortSignal): Promise<TeamCommandRuntimeApprovedSource | undefined>;
}): Promise<TeamCommandRuntimeRegistration | undefined> {
  const key = input.journal.idempotencyKey + ":" + teamBytesDigest(canonicalJSON(input.journal.binding.scope));
  if (inFlightPreparations.has(key)) throw Error("team_command_runtime_registration_pending");
  const token = Symbol(); inFlightPreparations.set(key, token);
  const deadline = new AbortController(), signal = AbortSignal.any([input.signal, deadline.signal]);
  const deadlineAt = performance.now() + 15_000;
  let currentSource: TeamCommandRuntimeApprovedSource | undefined;
  let frozenProof: TeamCommandRuntimeProof | undefined;
  const assertDeadline = () => {
    if (performance.now() >= deadlineAt) deadline.abort(Error("team_command_runtime_registration_timeout"));
    signal.throwIfAborted();
  };
  const check = () => {
    assertDeadline(); input.assertCurrent(); currentSource?.assertCurrent();
    if (currentSource && frozenProof) {
      currentSource.identity.assertCurrent();
      if (canonicalJSON(currentSource.runtime) !== canonicalJSON(frozenProof.request.runtime)
        || currentSource.identity.deviceId !== frozenProof.request.device_id
        || currentSource.identity.devicePublicKey !== frozenProof.request.device_public_key)
        throw Error("team_command_runtime_registration_source_changed");
    }
    assertDeadline();
  };
  const execute = async () => {
  check();
  let snapshot = input.journal.read();
  if (snapshot && snapshot.state !== "disabled") {
    // Recovery reuses the original request bytes, but they cannot establish
    // that today's product/identity still matches the recorded runtime.
    frozenProof = snapshot.proof;
    if (snapshot.registration) assertTeamCommandRuntimeRegistrationFresh(snapshot.registration, input.now());
    if (!input.source) throw Error("team_command_runtime_registration_source_unavailable");
    currentSource = await input.source(signal); check();
    if (!currentSource) throw Error("team_command_runtime_registration_source_unavailable");
  }
  if (!snapshot) {
    // An old context may already have committed a disabled command surface.
    // It cannot be upgraded by introducing a registration after the freeze.
    if (input.contextAlreadyFrozen || !input.source) snapshot = input.journal.freezeDisabled();
    else {
      const source = currentSource = await input.source(signal); check();
      if (!source) snapshot = input.journal.freezeDisabled();
      else {
        check();
        const observed = input.now();
        const proof = await prepareTeamCommandRuntimeProof({ idempotency_key: input.journal.idempotencyKey,
          scope: input.journal.binding.scope, runtime: source.runtime, observed_at_ms: observed,
          proof_expires_at_ms: observed + 300_000 }, source.identity, { now: input.now, check });
        check(); snapshot = input.journal.freezeProof(proof); frozenProof = snapshot.proof;
      }
    }
  }
  check();
  if (snapshot.state === "disabled") return;
  if (!snapshot.registration) {
    const request = snapshot.proof!;
    const transport: TeamControlTransport = {
      teamContextCapabilities: () => input.transport.teamContextCapabilities(),
      teamControl: (request, signal) => { check(); return input.transport.teamControl(request, signal); },
    };
    const response = await typedTeamClient(transport)("command_runtime_register", Buffer.from(request.rawBody), {}, signal);
    check(); snapshot = input.journal.accept(response);
  }
  check();
  assertTeamCommandRuntimeRegistrationFresh(snapshot.registration!, input.now());
  return snapshot.registration;
  };
  let abort: (() => void) | undefined;
  const timeout = setTimeout(() => deadline.abort(Error("team_command_runtime_registration_timeout")), 15_000);
  try {
    const canceled = new Promise<never>((_, reject) => {
      abort = () => reject(signal.reason); signal.addEventListener("abort", abort, { once: true });
      if (signal.aborted) abort();
    });
    const execution = execute();
    const release = () => { if (inFlightPreparations.get(key) === token) inFlightPreparations.delete(key); };
    void execution.then(release, release);
    return await Promise.race([execution, canceled]);
  } finally { clearTimeout(timeout); if (abort) signal.removeEventListener("abort", abort); }
}
