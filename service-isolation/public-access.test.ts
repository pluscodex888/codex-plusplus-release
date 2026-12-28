import assert from "node:assert/strict";
import { randomBytes } from "node:crypto";
import test from "node:test";
import { OfficialAppServerResponsesHttpService } from "./official-app-server-responses-http-service.js";
import { OfficialAppServerResponsesAdapter } from "./official-app-server-responses-adapter.js";
import { OfficialAppServerStdioClient } from "./official-app-server-http-bridge.js";

function makeAdapter() {
  return new OfficialAppServerResponsesAdapter({
    async request() { throw new Error("Authentication must precede any RPC"); },
    subscribe() { return () => {}; }
  });
}

test("rejects missing and weak credentials and non-local listeners before startup", () => {
  for (const token of ["", "short", " ".repeat(40)]) {
    assert.throws(() => new OfficialAppServerResponsesHttpService({ adapter: makeAdapter(), bearerToken: token }), /token_required/);
  }
  assert.throws(() => new OfficialAppServerResponsesHttpService({
    adapter: makeAdapter(), bearerToken: randomBytes(32).toString("hex"), host: "0.0.0.0"
  }), /loopback_required/);
});

test("health, account, Responses and control endpoints require local authentication", async () => {
  const bearerToken = randomBytes(32).toString("hex");
  const service = new OfficialAppServerResponsesHttpService({ adapter: makeAdapter(), bearerToken });
  const url = await service.start();
  try {
    assert.equal(new URL(url).hostname, "127.0.0.1");
    const authorization = "Bearer " + bearerToken;
    for (const route of ["/health", "/codexpp/server-assistant/account/models", "/codexpp/server-assistant/account/quota", "/v1/responses", "/control/compact"]) {
      for (const headers of [{}, { authorization: "Bearer " + randomBytes(32).toString("hex") },
        { authorization, origin: "https://example.org" }]) {
        const method = route.startsWith("/v1/") || route.startsWith("/control/") ? "POST" : "GET";
        const response = await fetch(url + route, { headers, method });
        assert.equal(response.status, route.includes("/account/") ? 403 : 404);
        assert.ok(!(await response.text()).includes(bearerToken));
      }
    }
    const health = await fetch(url + "/health", { headers: { authorization } });
    assert.equal(health.status, 200);
    assert.equal((await health.json()).ok, true);
  } finally { await service.stop(); }
});

test("the stdio child receives the public client identity and no service bearer", async () => {
  const fake = [
    'if (process.env.SERVER_ASSISTANT_TOKEN) process.exit(9);',
    'require("node:readline").createInterface({input:process.stdin}).on("line", line=>{',
    ' const msg=JSON.parse(line); if (msg.id===undefined) return;',
    ' if (msg.method==="initialize" && msg.params.clientInfo.name!=="server-assistant") process.exit(10);',
    ' console.log(JSON.stringify({id:msg.id,result:{accepted:true}}));',
    '});'
  ].join("\n");
  const client = new OfficialAppServerStdioClient({
    executable:process.execPath, cwd:process.cwd(), spawnArgs:["-e",fake],
    env:{ SERVER_ASSISTANT_TOKEN:randomBytes(32).toString("hex") }
  });
  try {
    await client.start();
    assert.deepEqual(await client.request("account/read", { refreshToken:false }), { accepted:true });
  } finally { client.close(); }
});
