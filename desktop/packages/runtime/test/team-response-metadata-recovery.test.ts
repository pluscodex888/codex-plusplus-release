import assert from 'node:assert/strict';
import {test} from 'node:test';
import {validateTeamModelSSE} from '../src/team/team-owned-provider';

const frame=(value:unknown)=>'data: '+JSON.stringify(value)+'\n\n';
const start=frame({type:'response.created',response:{id:'response-one',output:[]}});
const end=frame({type:'response.completed',response:{id:'response-one',status:'completed',output:[]}});
const metadata={type:'response.metadata',response_id:'response-one',sequence_number:1,metadata:{openai_chatgpt_moderation_metadata:{}}};
test('metadata is preserved in the source and removed only from native delivery',()=>{
 const source=start+frame(metadata)+end;
 assert.equal(validateTeamModelSSE(source,new Set()),start+end);
 assert.ok(source.includes('response.metadata'));
});
for(const [name,change] of Object.entries({different_response:{response_id:'another'},invalid_sequence:{sequence_number:-1},array_metadata:{metadata:[]},hidden_output:{output:[]}})){
 test('metadata rejects '+name,()=>assert.throws(()=>validateTeamModelSSE(start+frame({...metadata,...change})+end,new Set()),/team_model_metadata_invalid/));
}
test('metadata cannot precede response identity or follow the terminal',()=>{
 assert.throws(()=>validateTeamModelSSE(frame(metadata)+end,new Set()),/team_model_metadata_invalid/);
 assert.throws(()=>validateTeamModelSSE(start+end+frame(metadata),new Set()),/team_model_event_after_terminal/);
});
