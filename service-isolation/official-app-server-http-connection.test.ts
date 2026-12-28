import { testToken, testAuthorization, authenticatedFetch as fetch } from "./test-http-auth.js";
import test from "node:test";
import assert from "node:assert/strict";
import { Agent, request } from "node:http";
import { OfficialAppServerResponsesAdapter } from "./official-app-server-responses-adapter.js";
import { OfficialAppServerResponsesHttpService } from "./official-app-server-responses-http-service.js";

test("private HTTP edge closes completed responses even with a pooling caller", async () => {
  const adapter = new OfficialAppServerResponsesAdapter({
    request: async () => { throw new Error("no native request expected"); },
    subscribe: () => () => {},
  });
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter });
  const base = await service.start();
  const agent = new Agent({ keepAlive: true, maxSockets: 1 });
  const observedSockets = new Set<unknown>();
  const call = (path: string, body?: string) => new Promise<{status?: number; connection?: string; body: string}>((resolve, reject) => {
    const req = request(base + path, { agent, method: body === undefined ? "GET" : "POST",
      headers: { authorization:testAuthorization, "content-type": "application/json" } }, res => {
      const chunks: Buffer[] = [];
      res.on("data", b => chunks.push(b));
      res.on("error", reject);
      res.on("end", () => resolve({status: res.statusCode, connection: res.headers.connection, body: Buffer.concat(chunks).toString()}));
    });
    req.once("socket", socket => observedSockets.add(socket));
    req.once("error", reject);
    req.end(body);
  });
  try {
    for (let i = 0; i < 12; i++) {
      const result = i % 3 === 0 ? await call("/health") : i % 3 === 1 ? await call("/missing")
        : await call("/codexpp/server-assistant/sessions/sync", "{");
      assert.equal(result.connection, "close", "completed sockets must not return to the caller's idle pool");
      assert.equal(result.status, i % 3 === 0 ? 200 : 400);
      assert.doesNotThrow(() => JSON.parse(result.body));
    }
    assert.equal(observedSockets.size, 12);
  } finally {
    agent.destroy();
    await service.stop();
  }
});
