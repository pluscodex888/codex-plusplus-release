import test from "node:test";
import assert from "node:assert/strict";
import { OfficialAppServerResponsesAdapter } from "./official-app-server-responses-adapter.js";

test("quota adopts login completed after startup and rejects subsequent identity changes", async () => {
  let loggedIn = false;
  let switched = false;
  const calls: string[] = [];
  let readyCalls = 0;
  const options: ConstructorParameters<typeof OfficialAppServerResponsesAdapter>[1] = {
    beforeRequest: async () => { readyCalls++; },
    compact: { nativeHome: ".", cwd: ".", assertCurrent: () => {
      if (!loggedIn || switched) throw new Error("official_account_changed");
      options.accountOwner = "new-login-owner";
    } },
  };
  const adapter = new OfficialAppServerResponsesAdapter({
    subscribe: () => () => {},
    request: async method => {
      calls.push(method);
      if (method === "account/read") return { account: { type: "chatgpt", planType: "pro" } };
      if (method === "account/rateLimits/read") return { rateLimits: { primary: { usedPercent: 7 } } };
      throw new Error("unexpected RPC: " + method);
    },
  }, options);
  await assert.rejects(adapter.readAccountInfo("quota"), /official_account_changed/);
  assert.deepEqual(calls, []);
  loggedIn = true;
  const quota = await adapter.readAccountInfo("quota") as any;
  assert.equal(quota.account.owner, "new-login-owner");
  assert.equal(quota.rate_limit.primary_window.used_percent, 7);
  assert.deepEqual(calls, ["account/read", "account/rateLimits/read"]);
  switched = true;
  await assert.rejects(adapter.readAccountInfo("quota"), /official_account_changed/);
  assert.equal(calls.length, 2);
  assert.equal(readyCalls, 3);
});

test("native readiness failure prevents every dispatch path", async () => {
  let attempts = 0;
  const adapter = new OfficialAppServerResponsesAdapter({
    subscribe: () => () => {},
    request: async () => { throw new Error("unexpected native dispatch"); },
  }, { beforeRequest: async () => { attempts++; throw new Error("not logged in"); } });
  await assert.rejects(adapter.start({}), /not logged in/);
  await assert.rejects(adapter.compactHistory({}), /not logged in/);
  await assert.rejects(adapter.compactSession("session"), /not logged in/);
  await assert.rejects(adapter.readAccountInfo("quota"), /not logged in/);
  assert.equal(attempts, 4);
});

test("idle account rebind replaces native transport and drops old mappings", async () => {
  const calls: string[] = [];
  const transport = (owner: string) => ({
    subscribe: () => () => {},
    request: async (method: string) => {
      calls.push(`${owner}:${method}`);
      if (method === "account/read") return { account: { type: "chatgpt", planType: "pro", email: `${owner}@example.test` } };
      if (method === "model/list") return { data: [{ id: "gpt-6-astra", displayName: "GPT-6 Astra", isDefault: true }] };
      throw new Error("unexpected RPC: " + method);
    },
  });
  const adapter = new OfficialAppServerResponsesAdapter(transport("old"), {
    accountOwner: "old-owner",
    beforeRequest: async () => {},
  });
  assert.equal(adapter.isIdle(), true);
  adapter.replaceTransport(transport("new"));
  assert.equal(adapter.isIdle(), true);
  const result = await adapter.readAccountInfo("models") as any;
  assert.equal(result.account.owner, "old-owner");
  assert.deepEqual(calls, ["new:account/read", "new:model/list"]);
});

