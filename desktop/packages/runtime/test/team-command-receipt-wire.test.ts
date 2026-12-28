import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { readTeamToolResultReceipt, teamToolReplyWithReceipt } from "../src/team/team-tool-result-receipt";
import { teamJSONDigest } from "../src/team/team-context-protocol";

// Produced by the actual NewAPI HTTP controller and SQL operation journal.
// Source history, gateway/runtime identity and process facts are local fixtures;
// the response itself is not authored or normalized by this client test.
const wire = JSON.parse(readFileSync(resolve("maintenance/team-project-command-20261106/receipt-contract/server-command-receipt.json"), "utf8"));
const response = JSON.parse(wire.response), receipt = response.command_test_receipt;

test("actual server command receipt is accepted without inventing a generic acknowledgement", () => {
  assert.equal(response.operation_receipt,undefined);
  const parsed=readTeamToolResultReceipt(wire.response,wire.identity,wire.payload);
  assert.deepEqual(parsed,receipt);assert.equal(parsed?.schema,"team-command-test-receipt/v1");
  const reply=teamToolReplyWithReceipt({success:true,contentItems:[]},parsed);
  assert.deepEqual(JSON.parse((reply.contentItems[0] as any).text).receipt,receipt);
});

test("every command receipt field is bound; mixed, generic and foreign-tool receipts are rejected",()=>{
  for(const key of Object.keys(receipt)) {
    const changed={...response,command_test_receipt:{...receipt,[key]:"changed"}};
    assert.throws(()=>readTeamToolResultReceipt(JSON.stringify(changed),wire.identity,wire.payload),/receipt_invalid/,key);
  }
  for(const r of [null,[],false,{...receipt,extra:"unexpected"}])
    assert.throws(()=>readTeamToolResultReceipt(JSON.stringify({...response,command_test_receipt:r}),wire.identity,wire.payload),/receipt_invalid/);
  assert.throws(()=>readTeamToolResultReceipt(JSON.stringify({...response,operation_receipt:{}}),wire.identity,wire.payload),/receipt_invalid/);
  assert.throws(()=>readTeamToolResultReceipt(JSON.stringify({success:true,operation_receipt:{}}),wire.identity,wire.payload),/receipt_invalid/);
  assert.throws(()=>readTeamToolResultReceipt(wire.response,{...wire.identity,tool_name:"read_file"},wire.payload),/receipt_invalid/);
  assert.equal(readTeamToolResultReceipt('{"success":true}',wire.identity,wire.payload),undefined);
  const changed=JSON.parse(wire.payload);changed.result.facts.source_sha256="0".repeat(64);
  assert.throws(()=>readTeamToolResultReceipt(wire.response,wire.identity,JSON.stringify(changed)),/receipt_invalid/);
});

test("command verdict and recorded operation state remain separate",()=>{
  // Mutation cases below test rejection/semantic boundaries, not fresh server
  // execution. The immutable pass fixture above remains the actual wire proof.
  for(const status of ["pass","fail","unknown"]) {
    const body=JSON.parse(wire.payload),r={...receipt};
    body.result.facts.status=status;body.result.success=status!=="unknown";body.state=status==="unknown"?"unknown":"completed";
    r.status=status;r.state=body.state;r.result_digest=teamJSONDigest(JSON.stringify(body.result));
    const raw=JSON.stringify({success:true,command_test_receipt:r}),payload=JSON.stringify(body);
    assert.equal((readTeamToolResultReceipt(raw,wire.identity,payload) as any).status,status);
    body.result.success=!body.result.success;r.result_digest=teamJSONDigest(JSON.stringify(body.result));
    assert.throws(()=>readTeamToolResultReceipt(JSON.stringify({success:true,command_test_receipt:r}),wire.identity,JSON.stringify(body)),/receipt_invalid/);
  }
});
