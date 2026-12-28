import { openSync, closeSync, readSync, fstatSync, lstatSync, statSync, realpathSync } from "node:fs";
import { join, relative, isAbsolute } from "node:path";
import { createHash } from "node:crypto";
import { resolvePhysicalWorkspace, type PhysicalWorkspace } from "./team-workspace-lock";
import { canonicalJSON, teamBytesDigest } from "./team-context-protocol";
import { verificationPath } from "./team-native-image-verification";
import { TASK_FILE_LIMITS, taskFileExact, taskFileInvalid, type TeamTaskFileSpec, type TeamTaskFileSource,
  type TeamTaskFileObservation, type TeamTaskFileFacts, type TeamTaskFileAdmission } from "./team-task-file-contract";
import type { SelectedTeamTaskFilePolicy } from "./team-task-file-policy";

export class TeamTaskFileMeasurementError extends Error {
  constructor(readonly code: "canceled" | "root_changed" | "file_changed" | "read_failed" | "budget_exceeded" | "execution_unknown") { super(code); }
}
const fail = (code: TeamTaskFileMeasurementError["code"]): never => { throw new TeamTaskFileMeasurementError(code); };
const sha = (bytes: Uint8Array) => createHash("sha256").update(bytes).digest("hex");
export function evaluateTeamTaskFiles(spec: TeamTaskFileSpec, sources: TeamTaskFileSource[], files: TeamTaskFileObservation[]): Pick<TeamTaskFileFacts,"checks"|"status"> {
  if (files.length!==spec.files.length || sources.length!==files.length)taskFileInvalid();
  const data=new Map<string,{raw:Buffer;sourceMatches:boolean}>();let total=0;
  for(let i=0;i<files.length;i++){
    const f=files[i];if(f.file_id!==spec.files[i].file_id || f.path!==spec.files[i].path || sources[i].file_id!==f.file_id || sources[i].path!==f.path)taskFileInvalid();
    if(f.state==="loaded"){
      taskFileExact(f,"file_id,path,state,raw_base64,byte_count,sha256");
      if(typeof f.raw_base64!=="string" || !Number.isSafeInteger(f.byte_count) || f.byte_count<0 || f.byte_count>TASK_FILE_LIMITS.file)taskFileInvalid();
      const raw=Buffer.from(f.raw_base64,"base64");total+=raw.length;
      if(raw.toString("base64")!==f.raw_base64 || raw.length!==f.byte_count || sha(raw)!==f.sha256 || total>TASK_FILE_LIMITS.total)taskFileInvalid();
      data.set(f.file_id,{raw,sourceMatches:f.sha256===sources[i].source_sha256});
    }else{
      taskFileExact(f,"file_id,path,state,error_code");
      if(!["missing","too_large"].includes(f.state)||f.error_code!=="file_"+f.state)taskFileInvalid();
    }
  }
  const checks:TeamTaskFileFacts["checks"]=spec.checks.map(c=>{
    const d=data.get(c.file_id);let pass=Boolean(d?.sourceMatches);
    if(d && pass){
      if(c.kind==="sha256")pass=sha(d.raw)===c.expected_sha256;
      else {try{const text=new TextDecoder("utf8",{fatal:true,ignoreBOM:true}).decode(d.raw);pass=c.kind==="utf8_exact"?text===c.expected_text:text.includes(c.expected_text);}catch{pass=false;}}
    }
    return{check_id:c.check_id,status:pass?"pass":"fail"};
  });
  return{checks,status:checks.every(c=>c.status==="pass")?"pass":"fail"};
}

/** Reads raw bytes under a pinned physical root. Every successful/missing/large
 * observation retains a validator through the final facts boundary. */
export function measureTeamTaskFiles(options: { physical:PhysicalWorkspace; selected:SelectedTeamTaskFilePolicy; admission:TeamTaskFileAdmission;
  signal:AbortSignal; assertAuthority():void; afterRead?(path:string):void }):TeamTaskFileFacts {
  const {physical,selected,admission,signal}=options;const validators:Array<()=>void>=[];const started=Date.now();
  const guard=()=>{
    if(signal.aborted)fail("canceled");if(Date.now()-started>30000)fail("execution_unknown");
    try{const now=resolvePhysicalWorkspace(physical.canonicalRoot);if(now.physicalId!==physical.physicalId || now.canonicalRoot!==physical.canonicalRoot)fail("root_changed");}
    catch{fail("root_changed");}
    try{options.assertAuthority();}catch{fail(signal.aborted?"canceled":"execution_unknown");}
  };
  const within=(name:string)=>{const suffix=relative(physical.canonicalRoot,name);if(isAbsolute(suffix)||suffix===".."||suffix.startsWith("..\\")||suffix.startsWith("../"))fail("root_changed");};
  const read=(name:string,budget:number):{state:"loaded";raw:Buffer}|{state:"missing"|"too_large"}=>{
    verificationPath(name);guard();const pieces=name.split("/");const parents:Array<()=>void>=[];let fd:number|undefined;
    const checkParents=()=>{guard();for(const check of parents)check();};
    try{
      for(let i=0;i<pieces.length;i++){
        const filename=join(physical.canonicalRoot,...pieces.slice(0,i+1));let entry;
        try{entry=lstatSync(filename,{bigint:true});}catch(error){
          if((error as NodeJS.ErrnoException).code!=="ENOENT")throw error;
          const absent=()=>{checkParents();try{lstatSync(filename);}catch(again){if((again as NodeJS.ErrnoException).code==="ENOENT")return;throw again;}fail("file_changed");};
          absent();validators.push(absent);return{state:"missing"};
        }
        const resolved=realpathSync.native(filename);within(resolved);const before=statSync(filename,{bigint:true});
        if(i<pieces.length-1){
          if(!before.isDirectory())fail("read_failed");
          parents.push(()=>{const current=lstatSync(filename,{bigint:true}),target=statSync(filename,{bigint:true});
            if(current.dev!==entry.dev||current.ino!==entry.ino||target.dev!==before.dev||target.ino!==before.ino||!target.isDirectory()||realpathSync.native(filename)!==resolved)fail("file_changed");});continue;
        }
        if(!before.isFile())fail("read_failed");
        const stable=()=>{checkParents();const current=lstatSync(filename,{bigint:true}),target=statSync(filename,{bigint:true});
          if(current.dev!==entry.dev||current.ino!==entry.ino||target.dev!==before.dev||target.ino!==before.ino||!target.isFile()
            ||target.size!==before.size||target.mtimeNs!==before.mtimeNs||target.ctimeNs!==before.ctimeNs||realpathSync.native(filename)!==resolved)fail("file_changed");};
        if(before.size>BigInt(budget)){stable();validators.push(stable);return{state:"too_large"};}
        fd=openSync(resolved,"r");const opened=fstatSync(fd,{bigint:true});
        if(opened.dev!==before.dev||opened.ino!==before.ino||!opened.isFile())fail("file_changed");
        const bytes=Buffer.alloc(budget+1);let total=0;
        for(;;){guard();const n=readSync(fd,bytes,total,bytes.length-total,total);if(!n)break;total+=n;if(total>budget)fail("file_changed");}
        const after=fstatSync(fd,{bigint:true});if(after.size!==BigInt(total)||after.size!==before.size||after.mtimeNs!==before.mtimeNs||after.ctimeNs!==before.ctimeNs)fail("file_changed");
        stable();validators.push(stable);options.afterRead?.(name);return{state:"loaded",raw:bytes.subarray(0,total)};
      }
      return fail("read_failed");
    }catch(error){if(error instanceof TeamTaskFileMeasurementError)throw error;guard();return fail(fd===undefined?"read_failed":"file_changed");}
    finally{if(fd!==undefined)closeSync(fd);}
  };
  guard();
  const rawSpec=read(selected.policy.spec.path,TASK_FILE_LIMITS.spec);
  if(rawSpec.state!=="loaded" || sha(rawSpec.raw)!==selected.policy.spec.sha256 || !rawSpec.raw.equals(Buffer.from(selected.policy.spec.body)))fail("file_changed");
  const files:TeamTaskFileObservation[]=[];let total=0;
  for(const file of selected.spec.files){const observation=read(file.path,TASK_FILE_LIMITS.file);
    if(observation.state==="loaded"){total+=observation.raw.length;if(total>TASK_FILE_LIMITS.total)fail("budget_exceeded");
      files.push({...file,state:"loaded",raw_base64:observation.raw.toString("base64"),byte_count:observation.raw.length,sha256:sha(observation.raw)});
    }else files.push({...file,state:observation.state,error_code:observation.state==="missing"?"file_missing":"file_too_large"});
  }
  for(const check of validators){try{check();}catch(error){if(error instanceof TeamTaskFileMeasurementError)throw error;fail("file_changed");}}
  guard();const outcome=evaluateTeamTaskFiles(selected.spec,admission.binding.files,files);
  const facts:TeamTaskFileFacts={schema:"team-task-file-verification/v1",operation_id:admission.operationId,binding_digest:admission.bindingSHA256,
    policy_digest:selected.digest,spec_sha256:selected.policy.spec.sha256,files,...outcome};
  if(Buffer.byteLength(canonicalJSON({success:true,facts}))>TASK_FILE_LIMITS.result)fail("budget_exceeded");return facts;
}
