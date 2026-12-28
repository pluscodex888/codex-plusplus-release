import {createHash} from 'node:crypto';
import {readFileSync,lstatSync,existsSync,mkdirSync,copyFileSync,writeFileSync,statfsSync,unlinkSync} from 'node:fs';
import {resolve,relative,isAbsolute,dirname,join} from 'node:path';
const prefix='packages/installer/assets/team-page-capture/';
const names=['codexpp-multinode-proxy.exe','environment.json','host.cjs','font-set.json','security-evidence.json','browser.zip'];
export const teamCapturePayloadPaths=[...names,'manifest.json'].map(n=>prefix+n);
const hash=b=>createHash('sha256').update(b).digest('hex');
function safe(root,path) {
 const file=resolve(root,path), rel=relative(resolve(root),file);
 if(isAbsolute(rel)||rel==='..'||rel.startsWith('../')||rel.startsWith('..\\'))throw Error('Capture source outside repository');
 for(let p=file;;p=dirname(p)) {let stat;try{stat=lstatSync(p);}catch(e){if(e.code!=='ENOENT')throw e;}if(stat?.isSymbolicLink())throw Error('Capture source link');if(p===resolve(root))break;}
 return file;
}
export function stageTeamCapturePayload(root,stage) {
 const location=JSON.parse(readFileSync(safe(root,'maintenance/team-page-capture-payload-source.json'),'utf8'));
 if(location.schema==='team-page-capture-payload-source/v2' && location.enabled===false) {
  // Remove exact old generated assets when reusing a staging/core. Do not
  // inspect or change any installed customer component or Computer Use files.
  for(const path of [...teamCapturePayloadPaths,prefix+'zip-extractor.node']) {
   const file=safe(stage,path);if(existsSync(file))unlinkSync(file);
  }
  return {schema:'team-page-capture-payload/disabled',state:'not_packaged',files:[]};
 }
 if(location.schema!=='team-page-capture-payload-source/v1'||typeof location.manifest!=='string')throw Error('Invalid capture source location');
 const source=JSON.parse(readFileSync(safe(root,location.manifest),'utf8'));
 if(!['team-page-capture-component/v1','team-page-capture-component/v2'].includes(source.schema)||source.replaces_shared_proxy!==false)throw Error('Invalid capture source manifest');
 const envPath=safe(root,source.environment.path), envBytes=readFileSync(envPath), environment=JSON.parse(envBytes);
 if(typeof environment.executable_sha256!=='string'||!/^[a-f0-9]{64}$/.test(environment.executable_sha256))throw Error('Capture executable digest invalid');
 const version2=source.schema==='team-page-capture-component/v2';
 const identity=version2?source.worker.sha256:hash(envBytes);
 if(typeof identity!=='string'||!/^[a-f0-9]{64}$/.test(identity)||hash(envBytes)!==source.environment.sha256||source.install_relative_directory!=='team-page-capture/'+identity)throw Error('Capture environment mismatch');
 const material=dirname(envPath);
 const rows=[['codexpp-multinode-proxy.exe',safe(root,source.worker.path),source.worker.sha256,source.worker.bytes],
 ['environment.json',envPath,source.environment.sha256],
 ...['host.cjs','font-set.json','security-evidence.json'].map((name,i)=>[name,safe(root,relative(root,join(material,name))),environment[['host_sha256','font_set_sha256','security_evidence_sha256'][i]]]),
 ['browser.zip',safe(root,source.browser_archive.path),source.browser_archive.sha256,source.browser_archive.bytes]];
 const manifest={schema:version2?'team-page-capture-payload/v2':'team-page-capture-payload/v1',environment_sha256:hash(envBytes),browser_executable_sha256:environment.executable_sha256,files:[]};
 let budgetRoot=resolve(stage);while(!existsSync(budgetRoot))budgetRoot=dirname(budgetRoot);
 const disk=statfsSync(budgetRoot),requiredBytes=rows.reduce((sum,row)=>sum+lstatSync(row[1]).size,0)+64*1024*1024;
 if(disk.bavail*disk.bsize<requiredBytes)throw Error('team_capture_payload_space_required_'+requiredBytes);
 // Validate every input before writing the first payload file.
 const inputs=rows.map(([name,file,expected,size])=>{const bytes=readFileSync(file);if(hash(bytes)!==expected||(size!==undefined&&size!==bytes.length))throw Error('Capture source bytes differ: '+name);return {name,file,sha256:expected,size_bytes:bytes.length};});
 const dest=safe(stage,prefix);mkdirSync(dest,{recursive:true});
 for(const item of inputs) { const path=safe(stage,prefix+item.name);copyFileSync(item.file,path);if(hash(readFileSync(path))!==item.sha256)throw Error('Capture stage bytes differ');manifest.files.push({name:item.name,sha256:item.sha256,size_bytes:item.size_bytes}); }
 writeFileSync(safe(stage,prefix+'manifest.json'),JSON.stringify(manifest,null,2)+'\n');
 return manifest;
}
