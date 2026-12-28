import test from 'node:test';
import assert from 'node:assert/strict';
import {copyFileSync,mkdirSync,mkdtempSync,readFileSync,writeFileSync,renameSync,symlinkSync} from 'node:fs';
import {join,resolve} from 'node:path';
import {TEAM_CAPTURE_INSTALLATION as pins,selectTeamRuntimeCaptureWorker} from '../src/team/team-runtime-capture-installation';
import {TeamNativeRuntimeCapture} from '../src/team/team-native-runtime-capture';

const candidate='maintenance/release-2.10.4-20261118/sign-round1/signed-components/15715a02634c8ccac779f27c7d8386cc065af4a276a5b95299cbe79a08ce1cd5';
const environment='maintenance/team-capture-viewport-adoption-20261117/environment/environment.json';
function fixture(install=false) {
  const temp=resolve(process.env.TEMP!);assert.match(temp,/^D:\\team-scratch\\/i);
  const root=mkdtempSync(join(temp,'capture-select-')),shared=join(root,'codexpp-multinode-proxy.exe');
  writeFileSync(shared,'ordinary gateway sentinel');
  const component=join(root,'team-page-capture',pins.workerSHA256),worker=join(component,'codexpp-multinode-proxy.exe');
  if(install) {
    mkdirSync(join(component,'team-runtime-capture'),{recursive:true});
    copyFileSync(join(candidate,'codexpp-multinode-proxy.exe'),worker);
    copyFileSync(environment,join(component,'team-runtime-capture','environment.json'));
  }
  return {root,shared,component,worker};
}
test('absent component preserves legacy path and ordinary gateway bytes',()=>{
  const f=fixture();assert.equal(selectTeamRuntimeCaptureWorker(f.shared),f.shared);
  assert.equal(readFileSync(f.shared,'utf8'),'ordinary gateway sentinel');
});
test('fixed registered component is selected without executing the ordinary gateway',()=>{
  const f=fixture(true);assert.equal(selectTeamRuntimeCaptureWorker(f.shared),f.worker);
  const legacy=join(f.root,'team-page-capture',pins.environmentSHA256);mkdirSync(legacy);
  writeFileSync(join(legacy,'codexpp-multinode-proxy.exe'),'retained legacy component');
  assert.equal(selectTeamRuntimeCaptureWorker(f.shared),f.worker);
  assert.equal(readFileSync(join(legacy,'codexpp-multinode-proxy.exe'),'utf8'),'retained legacy component');
  assert.equal(readFileSync(f.shared,'utf8'),'ordinary gateway sentinel');
});
test('corrupted program is rejected without falling back to the proxy',()=>{
  const f=fixture(true);writeFileSync(f.worker,'wrong image');
  assert.throws(()=>selectTeamRuntimeCaptureWorker(f.shared),/component_invalid/);
});
test('changed environment is rejected without falling back to the proxy',()=>{
  const f=fixture(true);writeFileSync(join(f.component,'team-runtime-capture','environment.json'),'{}');
  assert.throws(()=>selectTeamRuntimeCaptureWorker(f.shared),/component_invalid/);
});
test('component parent junction is refused even when expected version is missing',()=>{
  const f=fixture(),other=join(f.root,'other');mkdirSync(other);
  symlinkSync(other,join(f.root,'team-page-capture'),'junction');
  assert.throws(()=>selectTeamRuntimeCaptureWorker(f.shared),/component_invalid/);
});
test('a selected execution and reconciliation cannot silently switch components',async()=>{
  const f=fixture(true),native=new TeamNativeRuntimeCapture(f.shared,{} as any,join(f.root,'proof'));
  renameSync(f.component,f.component+'.retired');
  assert.throws(()=>native.reconcile({} as any,'',{} as any,[],()=>{}),/component_changed/);
  await assert.rejects(native.execute({} as any,{},'',{} as any,[],new AbortController().signal,()=>{},()=>{},Date.now()+1000),/component_changed/);
});
