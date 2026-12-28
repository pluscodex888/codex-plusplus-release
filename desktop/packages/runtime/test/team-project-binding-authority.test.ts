import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { DatabaseSync } from "node:sqlite";
import { existsSync, mkdirSync, mkdtempSync, renameSync, symlinkSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { resolvePhysicalWorkspace, teamContextPaths, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { teamBytesDigest } from "../src/team/team-context-protocol";
import type { TeamControlTransport } from "../src/team/team-control-protocol";

function fixture(t: TestContext) {
  const temp=resolve(process.env.TEMP!);assert.match(temp,/^D:\\team-scratch\\/i);
  const root=mkdtempSync(join(temp,"binding-authority-")),workspace=join(root,"workspace"),localAppData=join(root,"appdata");mkdirSync(workspace);
  const physical=resolvePhysicalWorkspace(workspace),accountScope=teamBytesDigest("binding-owner"),projectId="1".repeat(32);
  const openDatabase=(path:string)=>new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  const registry=new TeamPublicWorkspaceRegistry({localAppData,accountScope,openDatabase,createFile(){throw Error("binding must not create HANDOFF");}});
  t.after(()=>registry.close()); // Retain isolated files; no unrecorded cleanup.
  function journal() {
    const file=join(dirname(dirname(teamContextPaths(localAppData,accountScope,"registry").workspaceRoot)),"registry.sqlite");
    const db=new DatabaseSync(file);let workspaceId:string;
    try { workspaceId=String(db.prepare("SELECT workspace_id FROM team_workspace_registry WHERE physical_id=?").get(physical.physicalId)!.workspace_id); } finally { db.close(); }
    return new DatabaseSync(teamContextPaths(localAppData,accountScope,workspaceId).databasePath);
  }
  async function bind(afterRequest:()=>void=()=>{},assertCurrent:()=>void=()=>{},signal=new AbortController().signal) {
    const transport:TeamControlTransport={teamContextCapabilities:async()=>["team-project-metadata/v1"],teamControl:async request=>{
      const raw=JSON.parse(Buffer.from(request.body!).toString());afterRequest();
      return {status:200,body:Buffer.from(JSON.stringify({success:true,data:{project_id:projectId,team_id:"11",project_key:raw.project_key}}))};
    }};
    return registry.bindRegisteredProject({physical,teamId:"11",projectId,transport,assertCurrent,signal});
  }
  return {root,workspace,physical,registry,journal,bind,projectId};
}

test("binding aliases share one physical project without creating execution authority",async t=>{
  const f=fixture(t);await f.bind();
  const alias=join(f.root,"alias");assert.ok(resolve(alias).startsWith(f.root+"\\"));symlinkSync(f.workspace,alias,"junction");
  const physical=resolvePhysicalWorkspace(alias);assert.equal(physical.physicalId,f.physical.physicalId);
  assert.deepEqual(f.registry.registeredProjectForWorkspace(physical),f.registry.registeredProjectForWorkspace(f.physical));
  assert.equal(f.registry.registeredProjectForWorkspace(physical)?.projectId,f.projectId);
  assert.equal(existsSync(join(f.workspace,".aiopentool")),false);
});

test("late binding reply cannot attach after the physical folder was replaced",async t=>{
  const f=fixture(t);
  await assert.rejects(f.bind(()=>{
    const retained=join(f.root,"retained-original");
    assert.ok(resolve(f.workspace).startsWith(f.root+"\\") && resolve(retained).startsWith(f.root+"\\"));
    renameSync(f.workspace,retained);mkdirSync(f.workspace);
    assert.notEqual(resolvePhysicalWorkspace(f.workspace).physicalId,f.physical.physicalId);
  }),/workspace_identity_changed/);
  const db=f.journal();try {assert.equal(db.prepare("SELECT state FROM team_registered_project_selection").get()!.state,"prepared");} finally {db.close();}
  assert.equal(f.registry.registeredProjectForWorkspace(resolvePhysicalWorkspace(f.workspace)),undefined);
});

for(const change of ["owner","receipt","scope"] as const) test(`bound lookup refuses inconsistent ${change} authority`,async t=>{
  const f=fixture(t);await f.bind();const db=f.journal();
  try {
    if(change==="owner")db.prepare("UPDATE team_workspace SET account_scope=?").run(teamBytesDigest("different-owner"));
    if(change==="receipt")db.prepare("UPDATE team_registered_project_selection SET receipt_raw=json_set(receipt_raw,'$.project_id',?)").run("2".repeat(32));
    if(change==="scope")db.prepare("UPDATE team_registered_project_selection SET scope=?").run(teamBytesDigest("different-scope"));
  } finally {db.close();}
  assert.equal(f.registry.registeredProjectForWorkspace(f.physical),undefined);
});

test("account switch while binding leaves a pending record, never a usable selection",async t=>{
  const f=fixture(t);let current=true;
  await assert.rejects(f.bind(()=>{current=false;},()=>{if(!current)throw Error("account changed");}),/account changed/);
  assert.equal(f.registry.registeredProjectForWorkspace(f.physical),undefined);
});

test("stale physical identity cannot read a bound selection through another folder",async t=>{
  const f=fixture(t);await f.bind();const other=join(f.root,"other");mkdirSync(other);
  assert.equal(f.registry.registeredProjectForWorkspace({...f.physical,canonicalRoot:other}),undefined);
});
