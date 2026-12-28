import test from "node:test";
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { basename, dirname, join } from "node:path";
import { assertTeamOwnedRoleHomeCapacity, teamOwnedRoleHome } from "../src/team/team-owned-role-home";
import { TeamOwnedRoleExecutor } from "../src/team/team-owned-role-executor";
import { TeamPublicRuntime } from "../src/team/team-public-runtime";

const account = join("D:/team-scratch", "owner");
test("role home preserves full digest identity within the original account directory", () => {
  const tuple = ["run", "task", "generation"] as const;
  const home = teamOwnedRoleHome(account, ...tuple), name = basename(home);
  assert.equal(dirname(home), join(account, "roles"));
  assert.match(name, /^[a-z2-7]{52}$/);
  const alphabet = "abcdefghijklmnopqrstuvwxyz234567";
  const bits = [...name].map(char => alphabet.indexOf(char).toString(2).padStart(5, "0")).join("");
  assert.equal(bits.slice(256), "0000");
  const decoded = Buffer.from(Array.from({ length: 32 }, (_, index) => Number.parseInt(bits.slice(index * 8, index * 8 + 8), 2)));
  assert.deepEqual(decoded, createHash("sha256").update(JSON.stringify(tuple)).digest());
  for (let i = 0; i < tuple.length; i++) {
    const changed: string[] = [...tuple]; changed[i] += "-other";
    assert.notEqual(teamOwnedRoleHome(account, changed[0], changed[1], changed[2]), home);
  }
  assert.notEqual(teamOwnedRoleHome(join(account, "other-owner"), ...tuple), home);
});

test("Windows capacity accounts for the entire configured account root", () => {
  const root = "D:\\" + "a".repeat(224 - 3 - 1 - "roles".length - 1 - 52);
  assert.equal(teamOwnedRoleHome(root, "run", "task", "generation").length, 224);
  assert.doesNotThrow(() => assertTeamOwnedRoleHomeCapacity(root, "win32"));
  assert.throws(() => assertTeamOwnedRoleHomeCapacity(root + "x", "win32"), (error: any) => error.code === "team_owned_home_path_too_long");
  assert.doesNotThrow(() => assertTeamOwnedRoleHomeCapacity(root + "x", "linux"));
});

test("new grant eligibility checks home capacity while prior attempts retain recovery priority", () => {
  let existing = false, journalReads = 0;
  const executor = new TeamOwnedRoleExecutor({ accountHome: "D:\\" + "a".repeat(230), assertScope() {},
    workspace: { store: { roleExecutionJournal() { journalReads++; return { attempts: { find() { return existing ? {} : undefined; } } }; } }, clientInstanceId: "client" },
    binding: { ownerScope: { generation: 0 } },
  } as any);
  assert.throws(() => executor.assertTaskCanStart({ id: "run", version: 1, worker_epoch: 1 }, { id: "task", role_key: "main_program" }), (error: any) => error.code === "team_owned_home_path_too_long");
  existing = true;
  assert.throws(() => executor.assertTaskCanStart({ id: "run", version: 1, worker_epoch: 1 }, { id: "task", role_key: "main_program" }), /team_role_attempt_recovery_required/);
  assert.equal(journalReads, 2);
});

test("public preparation preserves recovery and checks capacity before a new session or planner", async () => {
  async function prepare(localAppData: string, recoveryError?: Error) {
    const events: string[] = [], scope = { accountScope: "a".repeat(64), generation: 1 };
    const unexpected = () => { throw new Error("unexpected paid call or database open"); };
    const runtime = new TeamPublicRuntime({ localAppData, assertScope() {}, authGeneration: () => "1",
      bindings: { async resolve() { return { threadId: "thread", clientTurnId: "turn", physical: {}, ownerScope: scope }; } },
      readCapabilities: async () => ({ status: 200, body: JSON.stringify({ success: true, data: {
        context_execution: { protocol: "team-context/v1", enabled: true }, default_budget: {
          configured: true, source: "server_default", policy_version: "b".repeat(64), max_model_steps: 12, max_cost_quota: 50000,
        },
      } }) }),
      transport: () => ({ teamControl: unexpected }), forward: unexpected, openDatabase: unexpected,
      createWorkspaceRegistry: () => ({
        async recoverCompletedReports() { events.push("reports"); },
        async recoverUnstartedGrant() { events.push("grants"); if (recoveryError) throw recoveryError; },
        open() { events.push("new-session"); throw new Error("short-root-admitted"); },
      }),
    } as any);
    let error: any;
    try { await runtime.prepare({ request: { model: "team:11" }, ownerScope: scope, signal: new AbortController().signal } as any); }
    catch (caught) { error = caught; }
    return { events, error };
  }
  const long = "D:/team-scratch/" + "long".repeat(60), blocked = await prepare(long);
  assert.deepEqual(blocked.events, ["reports", "grants"]);
  assert.equal(blocked.error.code, "team_owned_home_path_too_long");
  const recovery = new Error("original-recovery-failure"), failedRecovery = await prepare(long, recovery);
  assert.equal(failedRecovery.error, recovery);
  assert.deepEqual(failedRecovery.events, ["reports", "grants"]);
  const short = await prepare("D:/team-scratch/tlive-123456");
  assert.deepEqual(short.events, ["reports", "grants", "new-session"]);
  assert.equal(short.error.message, "short-root-admitted");
});
