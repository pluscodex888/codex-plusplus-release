import { OfficialAppServerStdioClient, type OfficialStdioObservation } from "./official-app-server-http-bridge.js";

type Json = Record<string, unknown>;
const object = (value: unknown): value is Json => value !== null && typeof value === "object" && !Array.isArray(value);

/** The installed subscription profile supplies credentials and networking.
 * Its configured desktop integrations do not implement remote caller tools. */
export class CallbackStdioClient extends OfficialAppServerStdioClient {
  override async request(method: string, params: Json = {}, observation?: OfficialStdioObservation): Promise<unknown> {
    if (method !== "thread/start") return super.request(method, params, observation);
    const read = await super.request("config/read", {includeLayers:false, cwd:params.cwd});
    if (!object(read) || !object(read.config)) throw new Error("official_app_server_callback_config_unavailable");
    const config = {...(object(params.config) ? params.config : {})};
    for (const group of ["mcp_servers","plugins"]) {
      const registered = read.config[group];
      if (registered == null) continue;
      if (!object(registered)) throw new Error("official_app_server_callback_config_invalid");
      config[group] = Object.fromEntries(Object.keys(registered).map(name => [name, {enabled:false}]));
    }
    return super.request(method, {...params, config, environments:[], approvalPolicy:"never", sandbox:"read-only"}, observation);
  }
}
