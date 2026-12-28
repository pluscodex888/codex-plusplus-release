import test from "node:test";
import assert from "node:assert/strict";
import { installTeamNativeConnectionFence } from "../src/team/team-native-connection-fence";

function deferred() { let resolve!:()=>void; const promise = new Promise<void>(r=>resolve=r); return {promise,resolve}; }
function fixture() {
  const ready = deferred(), called = deferred(), sent: string[] = [], failed: string[] = [], dropped: string[] = [];
  let current = true, sendError = false;
  const request = {id:"current",method:"turn/start",params:{threadId:"thread"}};
  const queue = {
    pendingRequests:new Map<string,any>(),coalescedRequestIdsByLeader:new Map(),
    requestScheduler:{dropUnsentRequest(id:string){dropped.push(id);return true;}},
    options:{sendRequest(req:any){if(sendError)throw new Error("native-send-failed"); sent.push(req.id);}},
    fail(id:string){failed.push(id);queue.pendingRequests.delete(id);},
    async dispatch(destination:any,req:any,id:string){
      called.resolve(); await ready.promise;
      const p=queue.pendingRequests.get(id);if(!p)return;
      try {p.startedAtMs=1;queue.options.sendRequest(req,p.conversationId,destination,p);}
      catch {queue.fail(id);}
    },
  };
  const connection={connection:{},internalResponseHandlers:new Map(),sendInternalRequest(){return {}},clientRequestQueue:queue};
  const fence=installTeamNativeConnectionFence(connection,{enabled:true,contract:{fingerprintId:"chatgpt-26.911.7940",contract:"team-native-mutation-fence/v1"}})!;
  const input={requestId:"current",threadId:"thread",webContentsId:7,assertCurrent(){if(!current)throw new Error("owner-changed")},timeoutMs:1000};
  const enqueue=(dispatch=true)=>{
    const destination={type:"window",sender:{id:7}};
    queue.pendingRequests.set("current",{id:"current",method:request.method,request,params:request.params,conversationId:"thread",destination,queuedAtMs:0,startedAtMs:null});
    if(dispatch)void queue.dispatch(destination,request,"current");return Promise.resolve("listener-enqueued");
  };
  return {fence,queue,connection,request,input,ready,called,sent,failed,dropped,enqueue,setCurrent(v:boolean){current=v},setSendError(){sendError=true}};
}

test("desktop listener enqueue is not send; fence holds mobile writes until ensureReady and actual dispatch",async()=>{
  const f=fixture();let done=false;
  const result=f.fence.withExclusiveThread("thread",()=>f.fence.waitForDesktopDispatch(f.input,()=>f.enqueue())).then(v=>{done=true;return v});
  await f.called.promise;
  let mobile=false;const queued=f.connection.sendInternalRequest({method:"turn/steer",params:{threadId:"thread"}}) as any;
  const observed=Promise.resolve(queued).then(()=>mobile=true);
  await Promise.resolve();assert.equal(done,false);assert.equal(mobile,false);assert.deepEqual(f.sent,[]);
  f.ready.resolve();assert.equal(await result,"listener-enqueued");await observed;assert.deepEqual(f.sent,["current"]);
  assert.ok(f.queue.pendingRequests.has("current"),"send completion is not a native ACK");
});

test("scheduler callback outside ALS reenters only its exact pending request",async()=>{
  const f=fixture(),enqueued=deferred();
  const result=f.fence.withExclusiveThread("thread",()=>f.fence.waitForDesktopDispatch(f.input,async()=>{await f.enqueue(false);enqueued.resolve();return 42}));
  await enqueued.promise;f.ready.resolve();
  await f.queue.dispatch({type:"window",sender:{id:7}},f.request,"current");assert.equal(await result,42);assert.deepEqual(f.sent,["current"]);
});

test("owner or transport change after ensureReady wait reports exact failure and prevents native send",async()=>{
  for(const change of ["owner","transport"]){const f=fixture();
    const result=f.fence.withExclusiveThread("thread",()=>f.fence.waitForDesktopDispatch(f.input,()=>f.enqueue()));
    const rejected=assert.rejects(result);await f.called.promise;
    if(change==="owner")f.setCurrent(false);else f.connection.connection={};
    f.ready.resolve();await rejected;assert.deepEqual(f.sent,[]);assert.ok(f.failed.includes("current"));assert.equal(f.queue.pendingRequests.has("current"),false);
  }
});

test("timeout removes queued request and late ensureReady cannot resurrect it",async()=>{
  const f=fixture();f.input.timeoutMs=5;
  const result=f.fence.withExclusiveThread("thread",()=>f.fence.waitForDesktopDispatch(f.input,()=>f.enqueue()));
  await assert.rejects(result,/dispatch_timeout/);assert.deepEqual(f.sent,[]);assert.deepEqual(f.dropped,["current"]);
  f.ready.resolve();await Promise.resolve();await Promise.resolve();assert.deepEqual(f.sent,[]);assert.equal(f.queue.pendingRequests.size,0);
  await f.fence.withExclusiveThread("thread",async()=>{});
});

test("cancellation before delayed listener enqueue revokes later exact request",async()=>{
  const f=fixture(),start=deferred(),entered=deferred(),abort=new AbortController();
  const result=f.fence.withExclusiveThread("thread",()=>f.fence.waitForDesktopDispatch({...f.input,signal:abort.signal},async()=>{entered.resolve();await start.promise;return f.enqueue()}));
  const rejected=assert.rejects(result);await entered.promise;abort.abort(new Error("caller-aborted"));await rejected;
  start.resolve();f.ready.resolve();await new Promise(resolve=>setImmediate(resolve));
  assert.deepEqual(f.sent,[]);assert.equal(f.queue.pendingRequests.size,0);assert.ok(f.failed.includes("current"));
});

test("native send error cannot be mistaken for successful dispatch when queue swallows failure",async()=>{
  const f=fixture();f.setSendError();f.ready.resolve();
  await assert.rejects(f.fence.withExclusiveThread("thread",()=>f.fence.waitForDesktopDispatch(f.input,()=>f.enqueue())),/native-send-failed/);
  assert.deepEqual(f.sent,[]);assert.equal(f.queue.pendingRequests.size,0);
});

test("send hook replacement refuses transaction and ordinary different thread keeps native behavior",async()=>{
  const f=fixture();f.queue.options.sendRequest({id:"ordinary"});assert.deepEqual(f.sent,["ordinary"]);
  f.queue.options.sendRequest=()=>{};
  await assert.rejects(f.fence.withExclusiveThread("thread",async()=>{}),/hook_changed/);
});
