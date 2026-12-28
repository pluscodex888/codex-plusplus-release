import { canonicalJSON, teamBytesDigest, TeamContextError } from "./team-context-protocol";
import { parseImageVerificationJSON, parseImageVerificationSpec, verificationPath } from "./team-native-image-verification";
import { parseTeamImageSelfArgs, type TeamImageSelfArgs } from "./team-image-self-journal";
import { verifyTeamRoleBundle, type TeamModelGrant } from "./team-owned-provider";

export interface TeamImageSelfPolicyDocument {
  schema: "team-image-self-policy/v1"; authority: "delegated_plan"; mode: "self";
  run_id: string; task_id: string; plan_version: number; workspace_epoch: string; input_snapshot_id: string;
  spec_origin: { input_key: string; input_ref: string; context_receipt_id: string };
  spec: { path: string; sha256: string; body: string };
  machine_rules: Array<{ acceptance_id: string; kind: "machine_image_v1"; spec_ref: string; spec_sha256: string; check_ids: string[] }>;
  coverage_ids: string[];
}
export interface SelectedImageSelfPolicy {
  readonly body: string; readonly digest: string; readonly policy: TeamImageSelfPolicyDocument; readonly spec: Record<string, any>;
}
const sha = (v: unknown): v is string => typeof v === "string" && /^[a-f0-9]{64}$/.test(v);
const id = (v: unknown): v is string => typeof v === "string" && /^[a-f0-9]{32}$/.test(v);
const ctxid = (v: unknown): v is string => typeof v === "string" && /^[A-Za-z0-9_.:-]{1,128}$/.test(v);
function invalid(): never { throw new TeamContextError("team_image_self_policy_invalid", "image self verification does not match its frozen policy", 409); }
function exact(v: any, keys: string): void {
  if (!v || typeof v !== "object" || Array.isArray(v) || Object.keys(v).sort().join(",") !== keys.split(",").sort().join(",")) invalid();
}

export function parseTeamImageSelfPolicy(body: string, digest: string): SelectedImageSelfPolicy {
  if (typeof body !== "string" || Buffer.byteLength(body) > 128 * 1024 || !sha(digest) || teamBytesDigest(body) !== digest) invalid();
  const p = parseImageVerificationJSON(body);
  exact(p, "schema,authority,mode,run_id,task_id,plan_version,workspace_epoch,input_snapshot_id,spec_origin,spec,machine_rules,coverage_ids");
  exact(p.spec_origin, "input_key,input_ref,context_receipt_id"); exact(p.spec, "path,sha256,body");
  if (p.schema !== "team-image-self-policy/v1" || p.authority !== "delegated_plan" || p.mode !== "self" || !id(p.run_id) || !id(p.task_id)
    || !id(p.input_snapshot_id) || !id(p.spec_origin.context_receipt_id) || p.spec_origin.context_receipt_id !== p.input_snapshot_id
    || !Number.isSafeInteger(p.plan_version) || p.plan_version < 1 || !ctxid(p.workspace_epoch)
    || !["asset_specification", "visual_specification", "asset_manifest"].includes(p.spec_origin.input_key)
    || !sha(p.spec.sha256) || typeof p.spec.body !== "string" || teamBytesDigest(p.spec.body) !== p.spec.sha256) invalid();
  verificationPath(p.spec.path);
  if (!p.spec.path.endsWith(".json") || p.spec_origin.input_ref !== "file:" + p.spec.path) invalid();
  const spec = parseImageVerificationSpec(p.spec.body);
  if (!Array.isArray(p.coverage_ids) || !Array.isArray(p.machine_rules) || p.coverage_ids.length !== spec.coverage.length || p.machine_rules.length !== spec.coverage.length) invalid();
  for (let i = 0; i < spec.coverage.length; i++) {
    const c = spec.coverage[i], rule = p.machine_rules[i]; exact(rule, "acceptance_id,kind,spec_ref,spec_sha256,check_ids");
    if (p.coverage_ids[i] !== c.acceptance_id || rule.acceptance_id !== c.acceptance_id || rule.kind !== c.kind || rule.spec_ref !== p.spec_origin.input_ref
      || rule.spec_sha256 !== p.spec.sha256 || !Array.isArray(rule.check_ids) || rule.check_ids.some((v: unknown) => !ctxid(v))
      || canonicalJSON([...rule.check_ids].sort()) !== canonicalJSON([...c.check_ids].sort())) invalid();
  }
  return { body, digest, policy: p, spec };
}

/** Authenticated bundle inputs authorize policy, never local files or model
 * supplied rules. A ready policy does not require an image or submission yet. */
export class TeamImageSelfPolicy {
  private readonly policies = new Map<string, { body: string; digest: string }>();
  constructor(bundle: Record<string, unknown>, grant: TeamModelGrant, epoch: string, authorizedRunVersion: number) {
    verifyTeamRoleBundle(bundle, grant);
    const role = bundle.role_snapshot as Record<string, unknown>;
    if (!ctxid(role.role_key) || role.role_key === "art" || !Array.isArray(bundle.allowed_tools) || !bundle.allowed_tools.includes("verify_image_assets")
      || !Number.isSafeInteger(authorizedRunVersion) || authorizedRunVersion < 1 || bundle.workspace_epoch !== epoch
      || !id(bundle.input_snapshot_id) || !sha(bundle.input_digest) || !Array.isArray(bundle.inputs) || !Array.isArray(bundle.acceptance_ids)) invalid();
    const keys = new Set<string>();
    for (const input of bundle.inputs as any[]) {
      if (typeof input?.key !== "string" || keys.has(input.key)) invalid(); keys.add(input.key);
      if (!input.key.startsWith("image_self_policy_")) continue;
      const selected = parseTeamImageSelfPolicy(input.body, input.digest), p = selected.policy;
      if (input.state !== "loaded" || input.version !== input.digest || input.source !== p.spec_origin.input_ref
        || input.key !== "image_self_policy_" + teamBytesDigest(p.task_id + "\0" + p.spec.path + "\0" + p.spec.sha256)
        || p.run_id !== grant.run_id || p.task_id !== grant.task_id || p.plan_version !== authorizedRunVersion || p.workspace_epoch !== epoch
        || p.input_snapshot_id !== bundle.input_snapshot_id || p.coverage_ids.some(v => !(bundle.acceptance_ids as unknown[]).includes(v))) invalid();
      const original = (bundle.inputs as any[]).filter(v => v.key === p.spec_origin.input_key && v.source === p.spec_origin.input_ref);
      if (original.length !== 1 || original[0].state !== "loaded" || original[0].version !== bundle.input_digest
        || original[0].digest !== p.spec.sha256 || original[0].body !== p.spec.body) invalid();
      const key = this.key({ mode: "self", spec_path: p.spec.path, spec_sha256: p.spec.sha256, policy_digest: input.digest });
      if (this.policies.has(key)) invalid(); this.policies.set(key, { body: input.body, digest: input.digest });
    }
    if (!this.policies.size) invalid();
  }
  private key(args: TeamImageSelfArgs): string { return JSON.stringify([args.spec_path, args.spec_sha256, args.policy_digest]); }
  select(args: unknown): SelectedImageSelfPolicy {
    const selected = this.policies.get(this.key(parseTeamImageSelfArgs(args)));
    if (!selected) invalid(); return parseTeamImageSelfPolicy(selected!.body, selected!.digest);
  }
}
