import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { parseImageVerificationSpec, TeamImageVerificationPolicy } from "../src/team/team-native-image-verification";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";

const directory = resolve("packages/installer/assets/windows-multinode-proxy/testdata/image-verification-v2");
test("shared New API visual scope bytes have identical Windows runtime acceptance", async t => {
  const cases = JSON.parse(readFileSync(resolve(directory, "reader-cases.json"), "utf8")) as { name: string; ok: boolean; raw: string }[];
  for (const v of cases) await t.test(v.name, () => {
    if (v.ok) assert.deepEqual(parseImageVerificationSpec(v.raw), JSON.parse(v.raw));
    else assert.throws(() => parseImageVerificationSpec(v.raw), v.name);
  });
});
test("authenticated v2 review policy retains entire original scope bytes and bound SHA", () => {
  const spec = readFileSync(resolve(directory, "spec-v2.json"), "utf8");
  assert.equal(teamBytesDigest(spec), "b9deecccb3c7acc9b8c1dfbc9572b7fad1c8d02918ded95e375996dfe75dd176");
  const binding = JSON.parse(readFileSync(resolve(directory, "../image-verification/binding.json"), "utf8"));
  binding.spec.body = spec; binding.spec.sha256 = teamBytesDigest(spec);
  const body = JSON.stringify(binding), content = { ready: true, run_id: binding.run_id, task_id: binding.task_id, workspace_epoch: binding.workspace_epoch, input_snapshot_id: binding.input_snapshot_id,
    role_snapshot: { role_key: "regression_testing", effective_model: "gpt-5.6-sol", reasoning_effort: "high" },
    inputs: [{ key: "image_verification_v2", state: "loaded", body, digest: teamBytesDigest(body) }], review_targets: [{ ...binding.target, acceptance_ids: binding.coverage_ids }] };
  const bundle = { ...content, bundle_digest: teamBytesDigest(canonicalJSON(content)) }, grant = { run_id: binding.run_id, task_id: binding.task_id, grant_id: "c".repeat(32), grant_token: "synthetic-only", client_instance_id: "client", model: "gpt-5.6-sol", reasoning_effort: "high", bundle_digest: bundle.bundle_digest };
  const policy = new TeamImageVerificationPolicy(bundle, grant, binding.workspace_epoch, binding.plan_version);
  const args = { spec_path: binding.spec.path, spec_sha256: binding.spec.sha256, submission_id: binding.target.submission_id };
  const selected = policy.select(args);
  assert.equal(selected.binding.spec.body, spec); assert.equal(selected.body, body);
  assert.deepEqual(selected.spec.visual_scope, JSON.parse(spec).visual_scope);
  selected.spec.visual_scope.states[0].implementation_paths = ["unauthorized"];
  assert.deepEqual(policy.select(args).spec.visual_scope, JSON.parse(spec).visual_scope);
  assert.throws(() => policy.select({ ...args, spec_sha256: teamBytesDigest(spec + " ") }));
});
