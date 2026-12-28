import { canonicalJSON, teamBytesDigest } from "./team-context-protocol";
import { verifyTeamRoleBundle, type TeamModelGrant } from "./team-owned-provider";
import { parseTeamTaskFileArgs, parseTeamTaskFileSpec, taskFileExact, taskFileID, taskFileIdentifier, taskFileInvalid, taskFileJSON, taskFileSHA,
  type TeamTaskFilePolicyDocument, type TeamTaskFileSpec } from "./team-task-file-contract";
import { verificationPath } from "./team-native-image-verification";

export interface SelectedTeamTaskFilePolicy { body: string; digest: string; policy: TeamTaskFilePolicyDocument; spec: TeamTaskFileSpec }
/** A valid selector for one frozen policy used the wrong digest. No operation
 * has been admitted. The model must issue its own corrected call. */
export class TeamTaskFilePolicyDigestRejected extends Error {
  constructor(readonly expectedPolicyDigest: string) { super("team_task_file_policy_digest_mismatch"); }
}
export function parseTeamTaskFilePolicy(body: string, digest: string): SelectedTeamTaskFilePolicy {
  if (!taskFileSHA(digest) || teamBytesDigest(body) !== digest) taskFileInvalid();
  const p = taskFileExact(taskFileJSON(body, 131072), "schema,authority,mode,project_id,run_id,task_id,plan_version,workspace_epoch,input_snapshot_id,spec_origin,spec,target,files,source_coverage,reviewer_coverage");
  taskFileExact(p.spec_origin, "input_key,input_ref,context_receipt_id"); taskFileExact(p.spec, "path,sha256,body");
  taskFileExact(p.target, "task_id,submission_id,result_digest,source_bundle_digest"); verificationPath(p.spec.path);
  if (p.schema !== "team-task-file-policy/v1" || p.authority !== "accepted_plan" || p.mode !== "review"
    || ![p.project_id,p.run_id,p.task_id,p.input_snapshot_id,p.spec_origin.context_receipt_id,p.target.task_id,p.target.submission_id].every(taskFileID)
    || p.target.task_id === p.task_id || !Number.isSafeInteger(p.plan_version) || p.plan_version < 1 || !taskFileIdentifier(p.workspace_epoch)
    || !taskFileSHA(p.target.result_digest) || !taskFileSHA(p.target.source_bundle_digest) || !taskFileSHA(p.spec.sha256)
    || p.spec_origin.input_key !== "file_verification_spec" || p.spec_origin.input_ref !== "file:" + p.spec.path
    || typeof p.spec.body !== "string" || teamBytesDigest(p.spec.body) !== p.spec.sha256 || !p.spec.path.endsWith(".json")) taskFileInvalid();
  const spec = parseTeamTaskFileSpec(p.spec.body);
  if (!Array.isArray(p.files) || p.files.length !== spec.files.length) taskFileInvalid();
  for (let i=0;i<p.files.length;i++) {
    const f = taskFileExact(p.files[i], "file_id,path,source_artifact_ref,source_operation_id,source_sha256");
    if (f.file_id !== spec.files[i].file_id || f.path !== spec.files[i].path || !taskFileID(f.source_operation_id)
      || f.source_artifact_ref !== "artifact:" + f.source_operation_id + ":" + f.path || !taskFileSHA(f.source_sha256)) taskFileInvalid();
  }
  // A reviewer's own accepted rule need not also be a source acceptance rule.
  // Explicit empty source coverage carries no authority over the source task.
  if (!Array.isArray(p.source_coverage) || !Array.isArray(p.reviewer_coverage)
    || !p.source_coverage.length && !p.reviewer_coverage.length) taskFileInvalid();
  for (const [rows,target] of [[p.source_coverage,p.target.task_id],[p.reviewer_coverage,p.task_id]] as const) {
    if (rows.length > 32) taskFileInvalid();
    const seen = new Set<string>();
    for (const row of rows) {
      taskFileExact(row, "task_id,acceptance_id,coverage_id,check_ids"); const c = spec.coverage.find(item=>item.coverage_id===row.coverage_id);
      if (row.task_id !== target || !taskFileIdentifier(row.acceptance_id) || seen.has(row.acceptance_id) || !c || !Array.isArray(row.check_ids)
        || new Set(row.check_ids).size !== row.check_ids.length || canonicalJSON([...row.check_ids].sort()) !== canonicalJSON([...c.check_ids].sort())) taskFileInvalid();
      seen.add(row.acceptance_id);
    }
  }
  return { body, digest, policy: p as TeamTaskFilePolicyDocument, spec };
}
export class TeamTaskFilePolicy {
  private readonly inputs = new Map<string,{body:string;digest:string}>();
  constructor(bundle: Record<string,unknown>, grant: TeamModelGrant, epoch: string, version: number) {
    verifyTeamRoleBundle(bundle,grant);
    if (!Array.isArray(bundle.allowed_tools) || !bundle.allowed_tools.includes("verify_task_files") || !Array.isArray(bundle.inputs)
      || !Array.isArray(bundle.review_targets) || !Array.isArray(bundle.acceptance_ids) || !taskFileSHA(bundle.input_digest)) taskFileInvalid();
    for (const input of bundle.inputs as any[]) {
      if (typeof input?.key !== "string" || !input.key.startsWith("task_file_policy_")) continue;
      const selected=parseTeamTaskFilePolicy(input.body,input.digest),p=selected.policy;
      if (input.state !== "loaded" || input.version !== input.digest || input.source !== p.spec_origin.input_ref
        || input.key !== "task_file_policy_"+teamBytesDigest(p.target.task_id+"\0"+p.spec_origin.input_ref)
        || p.run_id!==grant.run_id || p.task_id!==grant.task_id || p.project_id!==bundle.project_id || p.plan_version!==version
        || p.workspace_epoch!==epoch || p.input_snapshot_id!==bundle.input_snapshot_id
        || p.reviewer_coverage.some(row=>!(bundle.acceptance_ids as unknown[]).includes(row.acceptance_id))) taskFileInvalid();
      const target=(bundle.review_targets as any[]).filter(t=>t.submission_id===p.target.submission_id && t.task_id===p.target.task_id);
      if(target.length!==1 || target[0].result_digest!==p.target.result_digest
        || target[0].source_bundle_digest !== undefined && target[0].source_bundle_digest!==p.target.source_bundle_digest) taskFileInvalid();
      const original=(bundle.inputs as any[]).filter(v=>v.key===p.spec_origin.input_key && v.source===p.spec_origin.input_ref);
      if(original.length>1 || original.length===1 && (original[0].state!=="loaded" || original[0].body!==p.spec.body || original[0].digest!==p.spec.sha256)) taskFileInvalid();
      if(this.inputs.has(input.digest))taskFileInvalid();this.inputs.set(input.digest,{body:input.body,digest:input.digest});
    }
    if(!this.inputs.size)taskFileInvalid();
  }
  select(value: unknown): SelectedTeamTaskFilePolicy {
    const args=parseTeamTaskFileArgs(value), input=this.inputs.get(args.policy_digest);
    if(!input){
      const matches=[...this.inputs.values()].filter(candidate=>{const p=parseTeamTaskFilePolicy(candidate.body,candidate.digest).policy;
        return args.spec_path===p.spec.path&&args.spec_sha256===p.spec.sha256&&args.submission_id===p.target.submission_id;});
      if(matches.length===1)throw new TeamTaskFilePolicyDigestRejected(matches[0].digest);
      taskFileInvalid();
    }
    const selected=parseTeamTaskFilePolicy(input!.body,input!.digest),p=selected.policy;
    if(args.spec_path!==p.spec.path || args.spec_sha256!==p.spec.sha256 || args.submission_id!==p.target.submission_id)taskFileInvalid();
    return selected;
  }
}
