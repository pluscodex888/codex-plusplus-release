import type { Session } from "electron";

/** Extra browser-broker API denials for this dedicated private session.
 * They complement the kernel renderer token/WFP gates, not replace them. */
export function denyTeamRuntimeDeviceAccess(session: Pick<Session, "setDevicePermissionHandler" | "setDisplayMediaRequestHandler">): void {
  session.setDevicePermissionHandler(() => false);
  session.setDisplayMediaRequestHandler((_request, callback) => callback({}));
}
