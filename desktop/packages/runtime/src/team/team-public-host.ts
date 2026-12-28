import { PublicTeamTurnAdapter, REQUIRED_TEAM_CAPABILITIES } from "./public-team-turn-adapter";
import type { AiOpenToolBridgeClientLike } from "../aiopentool-bridge-sidecar";
import type { TeamPublicRuntime } from "./team-public-runtime";
import type { TeamReleaseGates } from "./team-release-policy";

export interface TeamPublicHostPorts {
  readonly gates: Pick<TeamReleaseGates, "context" | "nativeSide" | "execution">;
  runtime(): Pick<TeamPublicRuntime, "prepare" | "prepareSideTurn">;
  bridge(): Pick<AiOpenToolBridgeClientLike,
    "teamAccountScope" | "isTeamAccountScopeCurrent" | "teamContextCapabilities" | "teamControl">;
}

/** Shared native-host assembly. Ports remain host-owned: request fields and
 * environment flags cannot supply prepared witnesses or enable release gates.
 * Negotiated server capabilities and the runtime's private proof still govern
 * every actual context/start send in PublicTeamTurnAdapter. */
export function createPublicTeamHostAdapter(ports: TeamPublicHostPorts): PublicTeamTurnAdapter {
  return new PublicTeamTurnAdapter({
    requiredCapabilities: () => REQUIRED_TEAM_CAPABILITIES,
    allowTrustedPreparation: () => ports.gates.context && ports.gates.nativeSide && ports.gates.execution,
    prepare: input => ports.runtime().prepare(input),
    prepareSideTurn: input => ports.runtime().prepareSideTurn(input),
    ownerScope: signal => {
      const client = ports.bridge();
      if (!client.teamAccountScope) throw new Error("team_owner_scope_unavailable");
      return client.teamAccountScope(signal);
    },
    assertOwnerScope: scope => {
      if (!ports.bridge().isTeamAccountScopeCurrent?.(scope)) throw new Error("team_owner_scope_stale");
    },
    transport: () => {
      const client = ports.bridge();
      if (!client.teamContextCapabilities || !client.teamControl) throw new Error("team_transport_unavailable");
      return { teamContextCapabilities: () => client.teamContextCapabilities!(),
        teamControl: (request, signal) => client.teamControl!(request, signal) };
    },
  });
}
