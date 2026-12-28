import test from "node:test";
import assert from "node:assert/strict";
import {FloatingPanelPresentation} from "../src/preload/channel-floating-panel";
import {validChannelPanelAction} from "../src/channel-panel-contract";
test("one three-second display per visit; refresh cannot extend it; manual reopen stays open",t=>{
 t.mock.timers.enable({apis:["setTimeout"]});const events:boolean[]=[];const panel=new FloatingPanelPresentation(v=>events.push(v));
 panel.enter("draft");t.mock.timers.tick(2999);for(let i=0;i<100;i++)panel.enter("draft");assert.equal(panel.expanded,true);
 t.mock.timers.tick(1);assert.equal(panel.expanded,false);assert.deepEqual(events,[true,false]);
 panel.toggle();t.mock.timers.tick(10000);panel.enter("draft");assert.equal(panel.expanded,true);
 panel.enter("session-a");t.mock.timers.tick(2000);panel.enter("session-b");t.mock.timers.tick(1000);assert.equal(panel.expanded,true);
 t.mock.timers.tick(2000);assert.equal(panel.expanded,false);panel.enter("session-a");assert.equal(panel.expanded,true);panel.dispose();
});
test("opening help cancels auto-collapse and disposal clears the timer",t=>{
 t.mock.timers.enable({apis:["setTimeout"]});let calls=0;const panel=new FloatingPanelPresentation(()=>calls++);
 panel.enter("a");t.mock.timers.tick(1000);panel.expand();t.mock.timers.tick(5000);assert.equal(panel.expanded,true);
 panel.enter("b");panel.dispose();const before=calls;t.mock.timers.tick(5000);assert.equal(calls,before);
});
test("routing actions reject draft, stale intent, another session and unknown fields",()=>{
 const state={intent:4,session_id:"a"};const valid={intent:4,sessionId:"a",action:"choose",channel:"vip1"};assert.equal(validChannelPanelAction(valid,state),true);
 for(const value of [{...valid,intent:3},{...valid,sessionId:"b"},{...valid,channel:"admin"},{...valid,owner:"other"},{...valid,action:"retry"},null])assert.equal(validChannelPanelAction(value,state),false);
 assert.equal(validChannelPanelAction({intent:4,sessionId:"a",action:"retry"},state),true);
 assert.equal(validChannelPanelAction({intent:4,sessionId:null,action:"retry"},{intent:4,session_id:null}),false);
 assert.equal(validChannelPanelAction({intent:4,sessionId:null,action:"prefer",channel:"vip2"},{intent:4,session_id:null}),true);
 assert.equal(validChannelPanelAction({intent:3,sessionId:null,action:"prefer",channel:"vip2"},{intent:4,session_id:null}),false);
 assert.equal(validChannelPanelAction({intent:4,sessionId:null,action:"choose",channel:"vip2"},{intent:4,session_id:null}),false);
});

test("one available channel starts collapsed and late eligibility does not close manually opened help",t=>{
 t.mock.timers.enable({apis:["setTimeout"]});const events:boolean[]=[];const panel=new FloatingPanelPresentation(value=>events.push(value));
 panel.enter("only",true);assert.equal(panel.expanded,false);t.mock.timers.tick(3000);assert.deepEqual(events,[false]);
 panel.toggle();panel.enter("only",true);assert.equal(panel.expanded,true);
 panel.enter("pending");assert.equal(panel.expanded,true);panel.enter("pending",true);assert.equal(panel.expanded,false);
 panel.enter("manual");panel.expand();panel.enter("manual",true);assert.equal(panel.expanded,true);panel.dispose();
});
