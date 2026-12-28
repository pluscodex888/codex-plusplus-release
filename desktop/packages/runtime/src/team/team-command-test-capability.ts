import { canonicalJSON } from "./team-context-protocol";
import { TEAM_COMMAND_TEST_BUDGET } from "./team-command-test-contract";
import { assertTeamCommandRuntimeExecutionTarget, type TeamCommandRuntimeExecutionTarget } from "./team-command-runtime-provider";
import { TeamCommandRuntimeRegistrationJournal, type TeamCommandRuntimeTurnBinding } from "./team-command-runtime-registration";
import type { TeamDynamicTool } from "./team-owned-provider";

export const TEAM_COMMAND_TEST_TOOL: TeamDynamicTool = Object.freeze({
  type: "function", name: "team_command_test_v1", logicalName: "command_test_v1",
  description: "Run the registered fixed Node JSON-function tests for one acknowledged independent source submission and its frozen specification. This does not run shell commands or install dependencies. Use the loaded command test policy and exact specification identity.",
  inputSchema: { type: "object", properties: {
    policy_digest: { type: "string", pattern: "^[a-f0-9]{64}$" },
    spec_path: { type: "string", minLength: 1, maxLength: 4096 },
    spec_sha256: { type: "string", pattern: "^[a-f0-9]{64}$" },
    submission_id: { type: "string", pattern: "^[a-f0-9]{32}$" },
  }, required: ["policy_digest", "spec_path", "spec_sha256", "submission_id"], additionalProperties: false },
});

export type TeamCommandTestLocalScope = Omit<TeamCommandRuntimeTurnBinding, "authGeneration">;
export interface TeamCommandTestCapability {
  readonly target: TeamCommandRuntimeExecutionTarget;
  readonly descriptor: Readonly<{
    schema: "team-command-test-capability/v1"; registration_id: string;
    runner_profile: "node-json-function/v1";
    runtime: TeamCommandRuntimeExecutionTarget["registration"]["runtime"];
    budget: typeof TEAM_COMMAND_TEST_BUDGET;
  }>;
  assertCurrent(): void;
}
const capabilities = new WeakMap<TeamCommandTestCapability, string>();
const invalid = (): never => { throw Error("team_command_test_capability_unavailable"); };
function localScope(binding: TeamCommandRuntimeTurnBinding): TeamCommandTestLocalScope {
  const { authGeneration: _generation, ...scope } = binding; return scope;
}

/** The same authenticated turn journal must own this exact measured target's
 * registration. Neither a copied descriptor nor a current target from another
 * account/turn/workspace can open the product tool list. */
export function prepareTeamCommandTestCapability(input: {
  target: TeamCommandRuntimeExecutionTarget;
  journal: TeamCommandRuntimeRegistrationJournal;
  currentBinding(): TeamCommandRuntimeTurnBinding;
  assertCurrent(): void;
}): TeamCommandTestCapability {
  const { target, journal } = input;
  if (!(journal instanceof TeamCommandRuntimeRegistrationJournal)) invalid();
  const originalBinding = canonicalJSON(input.currentBinding());
  const registration = canonicalJSON(target.registration);
  const check = () => {
    input.assertCurrent(); assertTeamCommandRuntimeExecutionTarget(target);
    if (canonicalJSON(input.currentBinding()) !== originalBinding || canonicalJSON(journal.binding) !== originalBinding) invalid();
    const saved = journal.read();
    if (saved?.state !== "registered" || canonicalJSON(saved.registration) !== registration
      || canonicalJSON(target.registration.scope) !== canonicalJSON(journal.binding.scope)
      || target.registration.runtime.platform !== "windows") invalid();
    input.assertCurrent();
  };
  check();
  const capability: TeamCommandTestCapability = Object.freeze({ target,
    descriptor: Object.freeze({ schema: "team-command-test-capability/v1", registration_id: target.registration.registration_id,
      runner_profile: target.registration.runner_profile, runtime: target.registration.runtime, budget: TEAM_COMMAND_TEST_BUDGET }),
    assertCurrent: check });
  capabilities.set(capability, canonicalJSON(localScope(journal.binding)));
  return capability;
}

export function assertTeamCommandTestCapability(capability: TeamCommandTestCapability, expected?: TeamCommandTestLocalScope): void {
  const scope = capabilities.get(capability);
  if (!scope || expected && canonicalJSON(expected) !== scope) invalid();
  capability.assertCurrent();
}
