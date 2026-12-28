import {createHash,randomUUID} from 'node:crypto';
import {existsSync,lstatSync,statSync,realpathSync,readFileSync,mkdirSync,copyFileSync,writeFileSync,renameSync,readdirSync} from 'node:fs';
import {basename,dirname,join,resolve,relative,isAbsolute} from 'node:path';
import {extract} from '@electron-internal/extract-zip';

const required=['browser.zip','codexpp-multinode-proxy.exe','environment.json','font-set.json','host.cjs','security-evidence.json'];
const sha=(bytes:Buffer)=>createHash('sha256').update(bytes).digest('hex');
const digest=(value:unknown)=>typeof value==='string'&&/^[a-f0-9]{64}$/.test(value);
function local(path:string) {
 const full=resolve(path);
 if(process.platform==='win32'&&!/^[a-z]:\\/i.test(full))throw Error('team_capture_component_network_root');
 return full;
}
function physical(path:string,create=false) {
 let ancestor=local(path);const missing:string[]=[];
 while(create&&!entryExists(ancestor)){missing.unshift(basename(ancestor));const parent=dirname(ancestor);if(parent===ancestor)throw Error('team_capture_component_root');ancestor=parent;}
 const resolved=join(local(realpathSync.native(ancestor)),...missing);
 if(create)mkdirSync(resolved,{recursive:true});
 return local(realpathSync.native(resolved));
}
function noLinks(file:string,root:string) {
 const rel=relative(root,file);
 if(rel==='..'||rel.startsWith('..\\')||rel.startsWith('../')||isAbsolute(rel))throw Error('team_capture_component_path');
 for(let p=resolve(file);;p=dirname(p)) {if(lstatSync(p).isSymbolicLink())throw Error('team_capture_component_link');if(p===root)break;}
}
function entryExists(path:string) {
 try{lstatSync(path);return true;}catch(error){if((error as NodeJS.ErrnoException).code==='ENOENT')return false;throw error;}
}
function exact(file:string,hash:string,root:string,size?:number) {
 noLinks(file,root);const stat=lstatSync(file);
 if(!stat.isFile()||size!==undefined&&stat.size!==size||sha(readFileSync(file))!==hash)throw Error('team_capture_component_bytes');
}
/** Additive component transaction. The caller owns the protected root/mutation
 * fence. Resolve customer redirection once; never delete data or revive an old
 * execution owner. Incomplete component entries are retained, not followed. */
export async function installTeamCaptureComponent(assetRoot:string,resourceRoot:string) {
 local(assetRoot);local(resourceRoot);
 if(!entryExists(assetRoot))return {state:'not_packaged' as const};
 assetRoot=physical(assetRoot);
 const path=join(assetRoot,'manifest.json');
 if(!entryExists(path))return {state:'not_packaged' as const};
 noLinks(path,assetRoot);const manifest=JSON.parse(readFileSync(path,'utf8'));
 if(!['team-page-capture-payload/v1','team-page-capture-payload/v2'].includes(manifest.schema)||!digest(manifest.environment_sha256)||!digest(manifest.browser_executable_sha256)
  ||!Array.isArray(manifest.files)||manifest.files.length!==required.length
  ||manifest.files.map((f:any)=>f.name).sort().join(',')!==required.join(','))throw Error('team_capture_component_manifest');
 for(const f of manifest.files) {
  if(!digest(f.sha256)||!Number.isSafeInteger(f.size_bytes)||f.size_bytes<1||f.size_bytes>512*1024*1024)throw Error('team_capture_component_manifest');
  exact(join(assetRoot,f.name),f.sha256,assetRoot,f.size_bytes);
 }
 const env=JSON.parse(readFileSync(join(assetRoot,'environment.json'),'utf8'));
 const file=(name:string)=>manifest.files.find((f:any)=>f.name===name);
 if(file('environment.json').sha256!==manifest.environment_sha256||env.executable_sha256!==manifest.browser_executable_sha256
  ||env.host_sha256!==file('host.cjs').sha256||env.font_set_sha256!==file('font-set.json').sha256
  ||env.security_evidence_sha256!==file('security-evidence.json').sha256)throw Error('team_capture_component_binding');
 resourceRoot=physical(resourceRoot,true);
 const componentIdentity=manifest.schema==='team-page-capture-payload/v2'?file('codexpp-multinode-proxy.exe').sha256:manifest.environment_sha256;
 const base=physical(join(resourceRoot,'team-page-capture'),true),target=join(base,componentIdentity);
 const baseIdentity=statSync(base);
 const guard=()=>{
  const current=statSync(base);
  if(physical(base)!==base||current.dev!==baseIdentity.dev||current.ino!==baseIdentity.ino)throw Error('team_capture_component_transaction_changed');
 };
 const verify=(dir:string)=>{
  for(const f of manifest.files.filter((f:any)=>f.name!=='browser.zip'))exact(join(dir,f.name==='codexpp-multinode-proxy.exe'?f.name:'team-runtime-capture/'+f.name),f.sha256,dir,f.size_bytes);
  exact(join(dir,'team-runtime-capture/browser/electron.exe'),manifest.browser_executable_sha256,dir);
 };
 const reusable=()=>{if(!entryExists(target))return false;try{verify(target);return true;}catch{return false;}};
 if(reusable())return {state:'reused' as const,target};
 guard();const stage=join(base,'.staging-'+randomUUID());mkdirSync(stage);
 let retainedPrevious:string|undefined;
 try {
  const runtime=join(stage,'team-runtime-capture'),browser=join(runtime,'browser');mkdirSync(browser,{recursive:true});
  await extract(join(assetRoot,'browser.zip'),{dir:resolve(browser)});
  // Extract only the packaged, hash-verified official dependency; reject links
  // before any component becomes selectable.
  guard();
  const inspect=(dir:string)=>{for(const entry of readdirSync(dir,{withFileTypes:true})){const p=join(dir,entry.name);noLinks(p,stage);if(entry.isDirectory())inspect(p);else if(!entry.isFile())throw Error('team_capture_component_entry');}};
  inspect(browser);
  for(const f of manifest.files.filter((f:any)=>f.name!=='browser.zip'))copyFileSync(join(assetRoot,f.name),join(f.name==='codexpp-multinode-proxy.exe'?stage:runtime,f.name));
  verify(stage);guard();
  // A concurrent winner is reusable only after checking its exact component.
  if(reusable())return {state:'reused' as const,target,retainedStage:stage};
  if(entryExists(target)) {
   retainedPrevious=join(base,'.retained-'+randomUUID());
   renameSync(target,retainedPrevious);
  }
  guard();renameSync(stage,target);return {state:'installed' as const,target,retainedPrevious};
 }catch(error){
  // Do not follow a concurrently retargeted physical root to write diagnostics.
  try {guard();noLinks(stage,base);writeFileSync(join(stage,'INSTALL-FAILURE.json'),JSON.stringify({schema:'team-capture-install-failure/v1',state:'failed',error:'component_install_failed',retainedStage:stage,retainedPrevious})+'\n');}catch{}
  throw error;
 }
}
