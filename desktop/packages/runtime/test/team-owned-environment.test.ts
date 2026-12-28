import test from "node:test";
import assert from "node:assert/strict";
import { teamOwnedEnvironment } from "../src/team/team-owned-app-server";

test("owned environment fixes loopback proxy exclusion without inheriting proxy or credential settings", () => {
  const source = { Path: "fixture-path", TEMP: "D:\\team-scratch\\temp", HTTP_PROXY: "http://secret-proxy",
    https_proxy: "http://other-proxy", ALL_PROXY: "socks://proxy", NO_PROXY: "*", no_proxy: "external.example",
    OPENAI_API_KEY: "secret", CODEX_HOME: "other-account" };
  const before = { ...source };
  assert.deepEqual(teamOwnedEnvironment(source), { Path: source.Path, TEMP: source.TEMP, NO_PROXY: "127.0.0.1,localhost,::1" });
  assert.deepEqual(source, before);
  assert.deepEqual(teamOwnedEnvironment({}), { NO_PROXY: "127.0.0.1,localhost,::1" });
});
