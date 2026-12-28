import { createHash } from "node:crypto";
import { statSync } from "node:fs";
import { homedir } from "node:os";
import { isAbsolute, join, resolve } from "node:path";
import { OfficialAppServerStdioClient } from "../official-app-server-http-bridge.js";
import { OfficialAppServerResponsesAdapter, type OfficialResponsesAdapterOptions } from "../official-app-server-responses-adapter.js";
import { OfficialAppServerResponsesHttpService } from "../official-app-server-responses-http-service.js";
import { AssistantUserRequestPacer } from "../assistant-user-request-pacer.js";
import { CallbackStdioClient } from "../callback-stdio-client.js";
import { CallbackSessionRouter } from "../callback-session-router.js";
import { markUnstartedInitialization } from "../official-app-server-admission-receipt.js";

const bearerToken = process.env.SERVER_ASSISTANT_TOKEN ?? "";
delete process.env.SERVER_ASSISTANT_TOKEN;
if (!/^[A-Za-z0-9._~+\/-]{32,256}$/.test(bearerToken)) {
  throw new Error("Set SERVER_ASSISTANT_TOKEN to an unpredictable token of 32–256 characters.");
}
const port = Number(process.env.SERVER_ASSISTANT_PORT ?? 17683);
if (!Number.isInteger(port) || port < 1 || port > 65535) throw new Error("Invalid SERVER_ASSISTANT_PORT");
const executable = process.env.SERVER_ASSISTANT_CLI ?? "";
if (!isAbsolute(executable) || !statSync(executable, {throwIfNoEntry:false})?.isFile()) {
  throw new Error("Set SERVER_ASSISTANT_CLI to the absolute path of your app-server executable.");
}
const cwd = process.cwd();
const nativeHome = resolve(process.env.CODEX_HOME || join(homedir(), ".codex"));
const pacer = new AssistantUserRequestPacer(10_000);
let owner: string | undefined;

// The CLI owns its login state. Read only its public account metadata, and
// reject an account transition until this single-user process is restarted.
function endpoint(callback: boolean) {
  const Client = callback ? CallbackStdioClient : OfficialAppServerStdioClient;
  const client = new Client({executable, cwd, env:{CODEX_HOME:nativeHome}});
  let starting: Promise<void> | undefined;
  let checking: Promise<void> | undefined;
  const ensureReady = (): Promise<void> => {
    if (checking) return checking;
    checking = (async () => {
      if (client.isClosed()) throw new Error("app_server_closed_restart_required");
      starting ??= client.start().catch(error => {
        client.close();
        throw markUnstartedInitialization(error);
      });
      await starting;
      const result = await client.request("account/read", {refreshToken:false}) as {
        account?: {type?:string; email?:string; id?:string}
      };
      const account = result?.account;
      const identity = account?.id || account?.email;
      if (!identity || typeof identity !== "string") throw new Error("official_account_identity_unavailable");
      const current = createHash("sha256").update(JSON.stringify([account?.type, identity])).digest("hex");
      if (owner && owner !== current) throw new Error("official_account_changed_restart_required");
      owner = current;
      options.accountOwner = current;
    })().finally(() => { checking = undefined; });
    return checking;
  };
  const options: OfficialResponsesAdapterOptions = {
    beforeAdmission: ensureReady, beforeRequest: ensureReady,
    activeUserRequestPacer: pacer, responsesTransport: "http",
    useCliHeaders: true, disableAutomaticRetries: true, retryModelCapacity: false,
    experimentalRawEvents: true, cwd, requireCallerRegistration: callback,
    compact: {cwd, nativeHome, assertCurrent() {
      if (client.isClosed() || !owner || options.accountOwner !== owner) throw new Error("official_account_changed");
    }, disableAutomaticRetries:true,
      responsesTransport:"http", useCliHeaders:true},
  };
  return { client, adapter: new OfficialAppServerResponsesAdapter(client, options) };
}

const primary = endpoint(false);
const callbacks = endpoint(true);
const router = new CallbackSessionRouter(primary.adapter, callbacks.adapter);
const service = new OfficialAppServerResponsesHttpService({
  adapter:router, host:"127.0.0.1", port, bearerToken
});
let stopping = false;
async function stop() {
  if (stopping) return;
  stopping = true;
  primary.client.close();
  callbacks.client.close();
  await service.stop();
}
process.once("SIGINT", () => { void stop(); });
process.once("SIGTERM", () => { void stop(); });
console.log("Server Assistant listening on", await service.start());
