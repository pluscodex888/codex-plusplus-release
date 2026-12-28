import type { TeamDynamicTool } from "./team-owned-provider";
export const TEAM_TASK_FILE_TOOL:TeamDynamicTool={type:"function",name:"team_verify_task_files",logicalName:"verify_task_files",
  description:"Read all files bound to an accepted task-file policy and measure their raw SHA-256 and fixed UTF-8 assertions. Copy policy_digest from that frozen task_file_policy input's digest field, never from its key suffix. No writes, scripts, shell or network. Facts do not imply semantic or project acceptance.",
  inputSchema:{type:"object",properties:{policy_digest:{type:"string",pattern:"^[a-f0-9]{64}$"},spec_path:{type:"string"},spec_sha256:{type:"string",pattern:"^[a-f0-9]{64}$"},submission_id:{type:"string",pattern:"^[a-f0-9]{32}$"}},
    required:["policy_digest","spec_path","spec_sha256","submission_id"],additionalProperties:false}};
const descriptor=Object.freeze({schema:"team-task-file-verification/v1",policy:"team-task-file-policy/v1",read_only:true,
  kinds:["sha256","utf8_exact","utf8_contains"],max_spec_bytes:32768,max_files:8,max_checks:32,max_file_bytes:65536,max_total_file_bytes:131072,max_result_bytes:262144});
/** This fixed reader is part of the trusted Windows runtime, not a Worker mode. */
export function teamTaskFileCapabilities(tools:readonly TeamDynamicTool[]){return process.platform==="win32"&&tools.some(tool=>tool.logicalName==="verify_task_files")?{task_file_verification:descriptor}:{};}
