import assert from "node:assert/strict";
import test from "node:test";
import { readTeamProjectFile } from "../src/team/team-project-file-reader";
import { teamBytesDigest } from "../src/team/team-context-protocol";

for (const mode of ["revoked", "aborted", "truncated", "corrupt", "noncanonical", "size-changed", "deadline"] as const)
test("bounded file read rejects " + mode + " without returning mixed data", async t => {
  const bytes = Buffer.alloc(524288, 65), digest = teamBytesDigest(bytes), abort = new AbortController();
  let count = 0, revoked = false;
  if (mode === "deadline") t.mock.timers.enable({ apis: ["Date"], now: 1000 });
  await assert.rejects(readTeamProjectFile({ path: "D:/synthetic.txt", nodeExecutable: "D:/node.exe", signal: abort.signal,
    assertActive() { if (revoked) throw Error("revoked"); }, execute: async (_argv, timeout) => {
      assert.ok(timeout > 0 && timeout <= 30000); ++count;
      if (mode === "revoked") revoked = true;
      if (mode === "aborted") abort.abort(Error("aborted"));
      if (mode === "deadline") t.mock.timers.tick(30001);
      const part = bytes.subarray((count - 1) * 262144, count * 262144);
      const chunk = mode === "corrupt" ? Buffer.alloc(part.length, 66).toString("base64") : part.toString("base64");
      return { exitCode: 0, stdout: mode === "truncated" ? '{"size":' : JSON.stringify({ size: mode === "size-changed" && count === 2 ? 524289 : bytes.length,
        digest, offset: (count - 1) * 262144, chunk: mode === "noncanonical" ? " " + chunk : chunk }) };
    } }), mode === "revoked" ? /revoked/ : mode === "aborted" ? /aborted/ : mode === "size-changed" ? /changed_during_read/ : mode === "deadline" ? /read_timeout/ : /read_invalid/);
  assert.equal(count, ["corrupt", "size-changed"].includes(mode) ? 2 : 1);
});
