import test from 'node:test';
import assert from 'node:assert/strict';
import {teamReviewCorrectionPrompt} from '../src/team/team-review-correction';
import {canonicalJSON,teamBytesDigest} from '../src/team/team-context-protocol';

function saved(decision:string){
 const result={submission_id:'1'.repeat(32),result_digest:'2'.repeat(64),decision,reason:'Unchanged original assessment'};
 const terminal={modelStepId:'3'.repeat(32),resultRaw:JSON.stringify(result),responseRaw:'{"saved":true}',historyRaw:'[{"retained":true}]'};
 const control={attemptId:'original-attempt',originalModelStepId:terminal.modelStepId,originalReviewDigest:teamBytesDigest(canonicalJSON(result)),
  sourceSubmissionId:result.submission_id,sourceResultDigest:result.result_digest,responseSHA256:teamBytesDigest(terminal.responseRaw),
  historySHA256:teamBytesDigest(terminal.historyRaw),rejectionResponseRaw:'{"error":{"code":"team_source_acceptance_invalid"}}'};
 return {id:control.attemptId,reviewCorrection:{control,previous:{terminal}}} as any;
}

test('review correction derives requirement precedence without asserting a project version change',()=>{
 for(const decision of ['accept','needs_revision']){
  const attempt=saved(decision),before=JSON.stringify(attempt),prompt=teamReviewCorrectionPrompt(attempt);
  assert.match(prompt,/existing frozen inputs and the latest accepted modification task/);
  assert.match(prompt,/do not assume that a version changed/);
  assert.match(prompt,/explicitly supersedes an older requirement/);
  assert.match(prompt,/Preserve requirements that were not changed/);
  assert.doesNotMatch(prompt,/version [0-9]|README\/spec/);
  assert.match(prompt,/If the saved source report request contains the exact design BODY/);
  assert.match(prompt,/not reading before implementation or design adoption/);
  assert.match(prompt,/do not invent evidence or force acceptance/);
  assert.match(prompt,/Do not call tools/);assert.match(prompt,/One review only/);
  assert.ok(prompt.endsWith(attempt.reviewCorrection.control.rejectionResponseRaw));
  assert.ok(prompt.includes(attempt.reviewCorrection.previous.terminal.resultRaw));
  assert.equal(JSON.stringify(attempt),before);
 }
});

test('prompt correction retains exact completed response, history and rejection guards',()=>{
 for(const key of ['responseSHA256','historySHA256','originalReviewDigest']){
  const attempt=saved('accept');attempt.reviewCorrection.control[key]='0'.repeat(64);
  assert.throws(()=>teamReviewCorrectionPrompt(attempt),/team_review_correction_unverified/);
 }
 const changed=saved('accept');changed.reviewCorrection.control.rejectionResponseRaw='{"error":{"code":"unknown"}}';
 assert.throws(()=>teamReviewCorrectionPrompt(changed),/team_review_correction_unverified/);
});
