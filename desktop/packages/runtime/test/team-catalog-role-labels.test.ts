import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { teamModelMetadata, isolatedTeamCatalogEntry } from "../src/team/team-model-metadata";
import { createTeamModelCatalogSnapshot, restoreTeamModelCatalog, teamModelCatalogIdentity } from "../src/team/team-model-catalog-snapshot";

const role = { role_key: "assistant", default_name: "助手", role_name_override: "小林", display_name: "助手·小林" };
const metadata = { protocol: "team-context/v1", execution_enabled: false, roles: [role] };
const identity = teamModelCatalogIdentity({ siteBaseURL: "https://fixture.invalid", userID: "owner-a", authGeneration: 1, configuration: ["fixture"] })!;

test("role rename survives actual team model projection and serialized offline snapshot", () => {
  const parsed = teamModelMetadata(metadata)!;
  assert.deepEqual(parsed.roles, [role]);
  const models = [{ id: "ordinary", label: "原模型" }, { id: "team:123", label: "本人团队", team: parsed }];
  const saved = createTeamModelCatalogSnapshot(models, identity)!;
  const restored = restoreTeamModelCatalog(models.map(({id}) => ({id})), JSON.parse(JSON.stringify(saved)), identity);
  const projected = isolatedTeamCatalogEntry(restored[1].id, restored[1].label, restored[1].team, restored[1].catalogStale);
  assert.deepEqual((projected.team as Record<string, unknown>).roles, [role]);
  assert.equal(projected.catalog_stale, true);
  assert.equal(projected.supported_in_api, false);
  assert.deepEqual(restoreTeamModelCatalog(models, saved, {...identity, authGeneration: 2}), [models[0]]);
});

test("role display metadata cannot inject execution fields or be mutated after parsing", () => {
  const source = {...metadata, roles: [{...role, model: "injected", allowed_tools: ["exec"], execution_enabled: true}]};
  const parsed = teamModelMetadata(source)!;
  assert.deepEqual(parsed.roles, [role]);
  source.roles[0].display_name = "changed after parse";
  assert.equal((parsed.roles as typeof role[])[0].display_name, role.display_name);
  assert.ok(Object.isFrozen(parsed.roles));
  assert.ok(Object.isFrozen((parsed.roles as typeof role[])[0]));
});

test("invalid optional roles degrade only role labels, never ordinary catalog or base team metadata", () => {
  for (const roles of [null, {}, [null], [role, role], [{...role, display_name: "\u0000bad"}],
    [{...role, default_name: ""}], [{...role, role_name_override: 3}],
    [{...role, display_name: "x".repeat(1025)}], Array.from({length:65},(_,i)=>({...role,role_key:String(i)}))]) {
    const parsed = teamModelMetadata({...metadata, roles})!;
    assert.equal(parsed.protocol, metadata.protocol);
    assert.equal(parsed.roles, undefined);
    const rows=[{id:"ordinary"},{id:"team:123",team:parsed}];
    assert.equal(createTeamModelCatalogSnapshot(rows,identity)?.models.length,2);
  }
  assert.deepEqual(teamModelMetadata({protocol:metadata.protocol,execution_enabled:false}), {protocol:metadata.protocol,execution_enabled:false});
  assert.deepEqual(teamModelMetadata({...metadata,roles:[]})?.roles,[]);
});

test("role-only rename changes display snapshot while retaining execution and selected team identity", () => {
  const before = createTeamModelCatalogSnapshot([{id:"team:123",team:metadata}],identity)!;
  const after = createTeamModelCatalogSnapshot([{id:"team:123",team:{...metadata,roles:[{...role,role_name_override:"新名",display_name:"助手·新名"}]}}],identity)!;
  assert.notEqual(after.digest,before.digest);
  assert.equal(after.models[0].id,before.models[0].id);
  assert.equal(after.models[0].team?.execution_enabled,false);
});

test("actual New API before/after catalogs retain all three teams and renamed roles", t => {
  const path=process.env.TEAM_CATALOG_ROLE_WIRE;
  if (!path) { t.skip("explicit local server fixture only"); return; }
  const wire=JSON.parse(readFileSync(path,"utf8"));
  const convert=(rows:any[])=>rows.map(row=>({id:row.id,label:row.name,team:teamModelMetadata(row.team)}));
  const before=createTeamModelCatalogSnapshot(convert(wire.before.data),identity)!;
  const after=createTeamModelCatalogSnapshot(convert(wire.after.data),identity)!;
  const teams=after.models.filter(x=>x.kind==="team");
  assert.equal(teams.length,3);
  const changed=teams.find(x=>x.id===wire.renamed_id)!;
  assert.equal(changed.label,"接口验收团队");
  assert.equal((changed.team?.roles as any[]).find(x=>x.role_key==="assistant").display_name,"助手·接口验收");
  assert.notEqual(before.digest,after.digest);
  const restored=restoreTeamModelCatalog(after.models.map(({id})=>({id})),JSON.parse(JSON.stringify(after)),identity);
  assert.deepEqual(restored.find(x=>x.id===wire.renamed_id)?.team,changed.team);
  assert.deepEqual(after.models.filter(x=>x.kind!=="team"),before.models.filter(x=>x.kind!=="team"));
});
