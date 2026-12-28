import test from "node:test";
import assert from "node:assert/strict";
import { AssistantUserRequestPacer, isActiveUserRequest } from "./assistant-user-request-pacer.js";
import { OfficialAppServerResponsesAdapter } from "./official-app-server-responses-adapter.js";

test("only active user input counts; tool, agent and compact continuations bypass", () => {
  for (const input of ["hello", [{role:"user",content:"hello"}], [{role:"user",content:"hello"},{role:"developer",content:"context"}], [{type:"input_text",text:"hello"}]]) assert.equal(isActiveUserRequest({input}),true);
  for (const input of [[{role:"user",content:"old"},{type:"function_call_output",call_id:"c",output:"result"}],[{type:"custom_tool_call_output",call_id:"c",output:"result"},{role:"developer",content:"context"}],[{type:"tool_search_output"}],[{type:"compaction",encrypted_content:"opaque"}],[{type:"compaction_trigger"}],[{type:"agent_message"}],[{role:"assistant",content:"continue"}]]) assert.equal(isActiveUserRequest({input}),false);
  assert.equal(isActiveUserRequest({input:"old",tool_output:{call_id:"c",output:"result"}}),false);
  const child={thread_id:"child",session_id:"parent","x-codex-parent-thread-id":"parent","x-openai-subagent":"collab_spawn"};
  assert.equal(isActiveUserRequest({input:"internal child task",client_metadata:child}),false);
  for(const change of [{thread_id:"parent"},{session_id:"different"},{"x-openai-subagent":undefined}])
    assert.equal(isActiveUserRequest({input:"active user",client_metadata:{...child,...change}}),true);
});

test("global 10000ms starts, independent in-flight work, cancellation and no catch-up burst", async t => {
  t.mock.timers.enable({apis:["setTimeout"]});
  let now=0, release!:()=>void;
  const sent:number[]=[], observations:any[]=[];
  const pacer=new AssistantUserRequestPacer(10_000,d=>observations.push(d),()=>now);
  const first=pacer.run(()=>{sent.push(now);return new Promise<void>(r=>release=r);});
  const controller=new AbortController();
  const canceled=pacer.run(async()=>{throw Error("canceled request dispatched");},controller.signal);
  const rejection=assert.rejects(canceled);controller.abort();await rejection;
  const second=pacer.run(async()=>{sent.push(now);});
  const third=pacer.run(async()=>{sent.push(now);});
  now=9999;t.mock.timers.tick(9999);assert.deepEqual(sent,[0]);
  now=10050;t.mock.timers.tick(51);await second;assert.deepEqual(sent,[0,10050]);
  now=20049;t.mock.timers.tick(9999);assert.deepEqual(sent,[0,10050]);
  now=20050;t.mock.timers.tick(1);await third;assert.deepEqual(sent,[0,10050,20050]);
  release();await first;
  assert.deepEqual(observations.filter(x=>x.event==="active_user_request_dispatched").map(x=>x.gapMs),[null,10050,10000]);
});

test("adapter paces user turns across sessions while a tool continuation proceeds immediately", async t => {
  t.mock.timers.enable({apis:["setTimeout"]});let now=0, threads=0, turns=0;
  const starts:{at:number,input:unknown}[]=[];
  const transport={
    async request(method:string,params:any={}) {
      if(method==="thread/start")return {thread:{id:"thread-"+(++threads)}};
      if(method==="turn/start"){starts.push({at:now,input:params.input});return {turn:{id:"turn-"+(++turns)}};}
      return {};
    },
    subscribe(){return ()=>{};},
  };
  const adapter=new OfficialAppServerResponsesAdapter(transport,{activeUserRequestPacer:new AssistantUserRequestPacer(10_000,undefined,()=>now)});
  const handles:any[]=[];
  const request=(session:string,input:unknown)=>({model:"synthetic",metadata:{session_id:session},input});
  try {
    handles.push(await adapter.start(request("a","first")));
    const waiting=adapter.start(request("b","second"));
    for(let i=0;i<30;i++)await Promise.resolve();
    assert.equal(starts.length,1);
    handles.push(await adapter.start(request("tools",[
      {role:"user",content:"old"},
      {type:"function_call",call_id:"call-1",name:"shell",arguments:"{}"},
      {type:"function_call_output",call_id:"call-1",output:"real synthetic receipt"},
    ])));
    assert.equal(starts.length,2);assert.equal(starts[1].at,0);
    handles.push(await adapter.start({...request("parent","internal child task"),client_metadata:{thread_id:"child",session_id:"parent","x-codex-parent-thread-id":"parent","x-openai-subagent":"collab_spawn"}}));
    assert.equal(starts.length,3);assert.equal(starts[2].at,0);
    now=10000;t.mock.timers.tick(10000);handles.push(await waiting);
    assert.equal(starts[3].at,10000);
  }finally{for(const h of handles)h.close();}
});
