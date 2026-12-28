import {lstatSync,readFileSync} from 'node:fs';
import {dirname,isAbsolute,join,parse,resolve} from 'node:path';
import {createHash} from 'node:crypto';

// Release-owned immutable identities, never project/model/environment input.
export const TEAM_CAPTURE_INSTALLATION=Object.freeze({
  environmentSHA256:'cdd8cedfc293dc8ef39e33dc15af0430b9d93aaa6061a4d923b8ee178cc0da2e',
  workerSHA256:'15715a02634c8ccac779f27c7d8386cc065af4a276a5b95299cbe79a08ce1cd5',
  workerBytes:18998864,
});
const invalid=()=>{throw Error('team_runtime_capture_component_invalid');};
const hash=(bytes:Buffer)=>createHash('sha256').update(bytes).digest('hex');
function noLinks(path:string) {
  const root=parse(path).root;
  for(let current=path;current!==root;current=dirname(current)) {
    if(lstatSync(current).isSymbolicLink()) invalid();
  }
}
function pinned(path:string,digest:string,limit:number) {
  noLinks(path);const s=lstatSync(path);
  if(!s.isFile() || s.size<1 || s.size>limit || hash(readFileSync(path))!==digest) invalid();
}
export function selectTeamRuntimeCaptureWorker(sharedWorker:string):string {
  if(!isAbsolute(sharedWorker)) return invalid();
  const base=join(dirname(resolve(sharedWorker)),'team-page-capture');
  try {
    const stat=lstatSync(base);
    if(!stat.isDirectory() || stat.isSymbolicLink()) return invalid();
    noLinks(base);
  } catch(e) {
    if((e as NodeJS.ErrnoException).code==='ENOENT') return sharedWorker;
    throw e;
  }
  // Each worker embeds the pinned environment identity. A worker-only update
  // gets a separate immutable directory and leaves older clients usable.
  const root=join(base,TEAM_CAPTURE_INSTALLATION.workerSHA256);
  try {
    const stat=lstatSync(root);
    if(!stat.isDirectory() || stat.isSymbolicLink()) return invalid();
  } catch(e) {
    if((e as NodeJS.ErrnoException).code==='ENOENT') return sharedWorker;
    throw e;
  }
  const worker=join(root,'codexpp-multinode-proxy.exe');
  pinned(worker,TEAM_CAPTURE_INSTALLATION.workerSHA256,TEAM_CAPTURE_INSTALLATION.workerBytes);
  pinned(join(root,'team-runtime-capture','environment.json'),TEAM_CAPTURE_INSTALLATION.environmentSHA256,16384);
  return worker;
}
