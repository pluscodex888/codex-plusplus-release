import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { captureBinding, captureResult } from "../src/team/team-runtime-capture-contract";
import { teamOwnedToolResultPayload } from "../src/team/team-owned-tool-dispatcher";

test("original Go text evidence remains opaque, SHA-bound capture facts across TS", { skip: !process.env.TEAM_RUNTIME_TEXT_WIRE_CASE }, async t => {
  const f = JSON.parse(readFileSync(process.env.TEAM_RUNTIME_TEXT_WIRE_CASE!, "utf8"));
  assert.equal(f.scope, "synthetic-cross-consumer-no-browser");
  const b = captureBinding(f.binding_body, f.candidate_body);
  assert.equal(teamBytesDigest(f.binding_body), f.binding_digest);
  const parse = (r: unknown) => captureResult(r, b, f.binding_digest, f.execution);
  const r = parse(f.result), evidence = JSON.parse(f.evidence_body);
  assert.equal(evidence.font_provenance, "inconclusive");
  assert.equal(evidence.visual_acceptance, "not_evaluated");
  assert.equal(evidence.text_observation.font_provenance, "inconclusive");
  assert.equal(evidence.text_observation.visual_acceptance, "not_evaluated");
  assert.ok(evidence.text_observation.text_runs.length && evidence.text_observation.gaps.length);
  assert.equal(r.facts.evidence.raw_sha256, teamBytesDigest(f.evidence_body));
  assert.equal(r.facts.evidence.raw_sha256, f.evidence_sha256);
  assert.equal(r.facts.evidence.size_bytes, Buffer.byteLength(f.evidence_body));
  assert.equal(r.artifacts[1].digest, f.evidence_sha256);
  const payload = teamOwnedToolResultPayload({ success: r.success, operationFacts: r.facts, artifacts: r.artifacts, contentItems: [] });
  assert.equal(canonicalJSON(payload), f.result_canonical);
  assert.equal(teamBytesDigest(canonicalJSON(payload)), f.result_digest);
  assert.equal(r.facts.coverage.capture, "complete");
  assert.equal(r.facts.coverage.layout, "observed");
  assert.equal(r.facts.coverage.function, "not_run");
  assert.equal(Object.hasOwn(r, "acceptance_ids"), false);
  assert.equal(Object.hasOwn(r.facts, "test_outcome"), false);
  const forged = JSON.parse(f.evidence_body);
  forged.font_provenance = "complete"; forged.visual_acceptance = "passed";
  assert.notEqual(teamBytesDigest(JSON.stringify(forged)), r.facts.evidence.raw_sha256);
  const mutations: Record<string, (x: any) => void> = {
    "outer-font-field": x => x.facts.font_provenance = "inconclusive",
    "outer-visual-field": x => x.facts.visual_acceptance = "passed",
    "acceptance-ids": x => x.acceptance_ids = ["visual"],
    "test-outcome": x => x.test_outcome = "pass",
    "layout-pass": x => x.facts.coverage.layout = "passed",
    "evidence-ref-only-rehash": x => x.facts.evidence.raw_sha256 = teamBytesDigest(JSON.stringify(forged)),
  };
  for (const [name, mutate] of Object.entries(mutations)) await t.test(name, () => {
    const bad = structuredClone(f.result); mutate(bad); assert.throws(() => parse(bad));
  });
});
