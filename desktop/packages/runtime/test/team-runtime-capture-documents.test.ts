import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { teamBytesDigest, parseTeamJSON } from "../src/team/team-context-protocol";
import { parseTeamRuntimeCaptureSpec, parseTeamRuntimeCandidateManifest, parseTeamRuntimeCapturePair } from "../src/team/team-runtime-capture-documents";

interface DocumentCase { id: string; root: "spec" | "manifest"; expected: string; raw?: string; raw_hex?: string }
interface PairCase { id: string; expected: string; spec_case?: string; manifest_case?: string;
  base_spec_case?: string; base_manifest_case?: string; mutations?: { target: string; path: string; value: string }[] }
const fixture = JSON.parse(readFileSync(resolve("packages/runtime/test/testdata/runtime-capture-documents-v1/examples.json"), "utf8")) as {
  cases: DocumentCase[]; pair_cases: PairCase[];
};
function rawCase(id: string): string { const row = fixture.cases.find(row => row.id === id); assert.equal(typeof row?.raw, "string"); return row!.raw!; }
const specRaw = () => rawCase("spec-valid"), manifestRaw = () => rawCase("manifest-valid");

test("frozen runtime capture contract: 65 original byte document cases", async t => {
  assert.equal(fixture.cases.length, 65);
  for (const row of fixture.cases) await t.test(row.id, () => {
    // In particular, invalid UTF-8 is restored from hex, never decoded with replacement.
    const raw = row.raw_hex !== undefined ? Buffer.from(row.raw_hex, "hex") : Buffer.from(row.raw!, "utf8");
    const parse = row.root === "spec" ? parseTeamRuntimeCaptureSpec : parseTeamRuntimeCandidateManifest;
    if (row.expected === "reject") assert.throws(() => parse(raw));
    else {
      assert.equal(row.expected, "accept_document"); const accepted = parse(raw);
      assert.equal(accepted.body, raw.toString("utf8")); assert.equal(accepted.sha256, teamBytesDigest(raw));
    }
  });
});

test("frozen runtime capture contract: four spec/manifest pair cases", async t => {
  assert.equal(fixture.pair_cases.length, 4);
  for (const row of fixture.pair_cases) await t.test(row.id, () => {
    const spec = rawCase(row.spec_case ?? row.base_spec_case!), initialManifest = rawCase(row.manifest_case ?? row.base_manifest_case!);
    let manifest = initialManifest;
    for (const mutation of row.mutations ?? []) {
      // Pair fixtures expressly mutate this field after individually valid raw cases.
      assert.equal(mutation.target, "manifest"); assert.equal(mutation.path, "resources[1].path");
      const value = JSON.parse(manifest); value.resources[1].path = mutation.value; manifest = JSON.stringify(value);
    }
    parseTeamRuntimeCaptureSpec(spec); parseTeamRuntimeCandidateManifest(manifest);
    if (row.expected === "reject_pair") assert.throws(() => parseTeamRuntimeCapturePair(spec, manifest));
    else { assert.equal(row.expected, "accept_document_pair"); assert.equal(parseTeamRuntimeCapturePair(spec, manifest).spec.body, spec); }
  });
});

test("raw numeric validation precedes platform conversion and leaves legacy parsing intact", () => {
  for (const token of ["1.0", "1e0", "-0", "1e9999", "9007199254740993", "1.00000000000000001"])
    assert.throws(() => parseTeamRuntimeCaptureSpec(specRaw().replace(/"dpr"\s*:\s*1/, '"dpr":' + token)));
  let token = "";
  assert.throws(() => parseTeamJSON("1e9999", undefined, raw => { token = raw; throw Error("before conversion"); }), /before conversion/);
  assert.equal(token, "1e9999"); assert.equal(parseTeamJSON("1.0"), 1); assert.equal(parseTeamJSON("1e0"), 1);
  for (const raw of [specRaw() + "{}", "\ufeff" + specRaw(), specRaw().replace(/"state_id"\s*:\s*"[^"]+"/, '"state_id":"main\\n"')])
    assert.throws(() => parseTeamRuntimeCaptureSpec(raw));
});

test("path equality preserves case and Unicode bytes without claiming physical identity", () => {
  const spec = JSON.parse(specRaw()), manifest = JSON.parse(manifestRaw());
  manifest.resources[1].path = spec.output.png_path.toUpperCase();
  parseTeamRuntimeCapturePair(JSON.stringify(spec), JSON.stringify(manifest));
  manifest.resources.push({ ...manifest.resources[1], id: "unicode-one", path: "dist/\u00e9.png", request_path: "/unicode-one.png" },
    { ...manifest.resources[1], id: "unicode-two", path: "dist/e\u0301.png", request_path: "/unicode-two.png" });
  parseTeamRuntimeCapturePair(JSON.stringify(spec), JSON.stringify(manifest));
  manifest.resources.push({ ...manifest.resources[1], id: "astral", path: "dist/\ud83d\ude00.png", request_path: "/astral.png" });
  parseTeamRuntimeCapturePair(JSON.stringify(spec), JSON.stringify(manifest));
  assert.throws(() => parseTeamRuntimeCapturePair(spec, manifest), "parsed objects cannot bypass raw checks");
});
