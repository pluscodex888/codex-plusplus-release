/** Release-owned opt-in. This source travels through the canonical runtime
 * build and package mapping; it is not read from installed/user configuration.
 * Permission to stage a capability and permission to enable it are separate.
 * Neither is evidence of negotiated server or certified local capabilities. */
export const TEAM_RELEASE_CAPABILITIES = Object.freeze(["context", "dispatch", "nativeSide", "execution"] as const);
export type TeamReleaseCapability = typeof TEAM_RELEASE_CAPABILITIES[number];
export const TEAM_RELEASE_POLICY_SOURCE = "packages/runtime/src/team/team-release-policy.ts";
export interface TeamReleasePolicy {
  readonly schema: "team-release-policy/v1";
  readonly version: string;
  readonly source: typeof TEAM_RELEASE_POLICY_SOURCE;
  readonly platform: "win32";
  readonly allowedCapabilities: readonly TeamReleaseCapability[];
  readonly enabledCapabilities: readonly TeamReleaseCapability[];
}

// Stage protocol negotiation for the owned team catalog independently of work.
// Dispatch, native side execution and model execution remain release-closed,
// even when inherited legacy environment flags ask to enable them. The server
// must independently allow catalog reads; negotiation is not execution consent.
export const RELEASE_TEAM_POLICY: TeamReleasePolicy = Object.freeze({
  schema: "team-release-policy/v1",
  version: "windows-team-catalog-staged-v1",
  source: TEAM_RELEASE_POLICY_SOURCE,
  platform: "win32",
  allowedCapabilities: Object.freeze(["context"] as const),
  enabledCapabilities: Object.freeze(["context"] as const),
});

export interface TeamReleaseGates {
  readonly policyValid: boolean;
  readonly policyVersion: string | null;
  readonly context: boolean;
  readonly dispatch: boolean;
  readonly nativeSide: boolean;
  readonly execution: boolean;
}
const ENVIRONMENT_FLAGS: Readonly<Record<TeamReleaseCapability, string>> = Object.freeze({
  context: "CODEXPP_TEAM_CONTEXT_ENABLED",
  dispatch: "CODEXPP_TEAM_DISPATCH_ENABLED",
  nativeSide: "CODEXPP_TEAM_NATIVE_SIDE_ENABLED",
  execution: "CODEXPP_TEAM_EXECUTION_ENABLED",
});
function capabilityList(value: unknown): value is TeamReleaseCapability[] {
  return Array.isArray(value) && new Set(value).size === value.length
    && value.every(item => TEAM_RELEASE_CAPABILITIES.includes(item));
}
function isReleasePolicy(value: unknown): value is TeamReleasePolicy {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const policy = value as Record<string, unknown>;
  const allowed = policy.allowedCapabilities, enabled = policy.enabledCapabilities;
  const fields = ["schema", "version", "source", "platform", "allowedCapabilities", "enabledCapabilities"];
  return Object.keys(policy).length === fields.length && fields.every(field => Object.hasOwn(policy, field))
    && policy.schema === "team-release-policy/v1"
    && typeof policy.version === "string" && /^[a-z][a-z0-9.-]{0,63}$/.test(policy.version)
    && policy.source === TEAM_RELEASE_POLICY_SOURCE && policy.platform === "win32"
    && capabilityList(allowed) && capabilityList(enabled)
    && enabled.every(capability => allowed.includes(capability));
}

export function resolveTeamReleaseGates(
  policy: unknown,
  environment: Readonly<Record<string, string | undefined>>,
  platform: string,
): TeamReleaseGates {
  if (!isReleasePolicy(policy)) return Object.freeze({ policyValid: false, policyVersion: null,
    context: false, dispatch: false, nativeSide: false, execution: false });
  const enabled = (capability: TeamReleaseCapability) => {
    const flag = environment[ENVIRONMENT_FLAGS[capability]];
    return platform === policy.platform && policy.allowedCapabilities.includes(capability)
      && policy.enabledCapabilities.includes(capability) && (flag === undefined || flag === "true");
  };
  const context = enabled("context");
  const dispatch = context && enabled("dispatch");
  const nativeSide = context && enabled("nativeSide");
  const execution = dispatch && nativeSide && enabled("execution");
  return Object.freeze({ policyValid: true, policyVersion: policy.version, context, dispatch, nativeSide, execution });
}

// Resolve once before the main module installs native hooks. User model/source
// choices remain per-request; these gates never select or rewrite a model.
export const CURRENT_TEAM_RELEASE_GATES = resolveTeamReleaseGates(RELEASE_TEAM_POLICY, process.env, process.platform);
