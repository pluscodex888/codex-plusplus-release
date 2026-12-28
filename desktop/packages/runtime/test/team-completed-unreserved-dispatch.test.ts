import assert from 'node:assert/strict';
import test from 'node:test';
import {TeamPublicRunSession} from '../src/team/team-public-run-session';

// Exercise the actual outer dispatcher before I/O: a new authorization route
// must be reachable, but must not revive ordinary expired waits or other roles.
function fixture(options: {permit?:string; active?:boolean; attempted?:boolean; otherWait?:boolean; stoppedRun?:string; stoppedError?:boolean; revoked?:boolean}={}) {
  let stoppedChecks=0, reads=0;
  const session:any=Object.create(TeamPublicRunSession.prototype);
  const control={attemptId:'attempt',activeResume:options.active??true,activeResumePermit:options.permit??'a'.repeat(64),completedResponse:{}};
  const waits=[{attemptId:'attempt',requestKey:'request',authorityExpiresAtMs:1,nextCheckAt:Date.now()+60000}];
  if(options.otherWait)waits.push({...waits[0],attemptId:'other'});
  Object.assign(session,{runId:'run',authorizationAbort:new AbortController(),completedResponseAttempted:options.attempted??false,
    originalDeadlineAt:1,grantGeneration:'generation',call:async()=>{reads++;throw Error('read_boundary');},
    options:{assertScope:()=>{},authGeneration:()=> 'generation',acceptedRun:{roleCompletedResponseRecovery:control},
      binding:{ownerScope:{generation:'generation'},threadId:'thread'},roleExecutor:{budgetWaits:()=>waits},
      workspace:{clientInstanceId:'client',assertWriteOwnership:()=>{},store:{authRevoked:()=>options.revoked??false,
        handoffAckRecoveryJournal:()=>({pending:()=>[]}),roleExecutionJournal:()=>({attempts:{assertActiveCompletedResponseStopped:()=>{
          stoppedChecks++;if(options.stoppedError)throw Error('not_stopped');return {seed:{runId:options.stoppedRun??'run'},budgetWait:{requestKey:'request'}};
        }}})}}}});
  return {advance:()=>session.advanceBounded('run',new AbortController().signal,false),counts:()=>({stoppedChecks,reads})};
}
test('exact stopped request with fresh authorization permit reaches read boundary',async()=>{
  const f=fixture();await assert.rejects(f.advance(),/read_boundary/);assert.deepEqual(f.counts(),{stoppedChecks:1,reads:1});
});
for(const [name,options] of [
  ['malformed permit',{permit:'bad'}],['ordinary wait',{active:false}],['already attempted',{attempted:true}],['unrelated expired wait',{otherWait:true}],
] as const)test(name+' retains expiry guard',async()=>{const f=fixture(options);await assert.rejects(f.advance(),/team_role_grant_expired/);assert.equal(f.counts().reads,0);});
test('stopped-state validation is mandatory',async()=>{const f=fixture({stoppedError:true});await assert.rejects(f.advance(),/not_stopped/);assert.equal(f.counts().reads,0);});
test('different original run is rejected',async()=>{const f=fixture({stoppedRun:'other'});await assert.rejects(f.advance(),/team_completed_response_scope_changed/);assert.equal(f.counts().reads,0);});
test('account revocation still wins',async()=>{const f=fixture({revoked:true});await assert.rejects(f.advance(),/team_grant_request_revoked/);assert.equal(f.counts().reads,0);});
